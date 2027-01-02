package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/cardkit"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// service.go 是本插件的全局入口：创建运行、取消、暂停、继续、节点暂停 / 继续
// / 启动交接、回答。
//
// 运行态只有一份（三张表），这里只持有「正在跑的调度协程」的内存句柄——
// 用来取消与避免同一运行被调度两次；重启后内存句柄为空，运行按 paused 处理，
// 等人工继续（规格 9.6）。

// engineRegistry 持有正在跑的调度协程。
var engineRegistry = struct {
	sync.Mutex
	runs map[string]*runHandle
}{runs: map[string]*runHandle{}}

// runHandle 是一次运行的内存句柄。
type runHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	// cmds 是往调度协程送命令的通道（运行中 / 部分暂停时，回答、提交交接卡、
	// 现在交接、单节点继续由引擎自己改账本）。见 engine.handleCommand。
	cmds chan runCommand
}

// runUnattended 是运行级「无人值守」模式的内存现取值（run id → 当前值）。
//
// 运行中随时可切换（SetRunUnattended 自己 getRun 拿到的是一份新的 *Run，
// 而调度协程持有的是启动那一刻的 *Run 指针），所以「这一刻是不是无人值守」
// 必须有一份内存里共享的值，引擎每次判断都现取（见 currentRunUnattended），
// 不能把启动时的值缓存进 engine。
var runUnattended = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// rememberRunUnattended 登记一次运行的无人值守模式（已有内存值时以内存为准：
// 别让启动前那次 getRun 拿到的旧值盖掉运行中刚切换的新值）。
func rememberRunUnattended(runID string, on bool) {
	runUnattended.Lock()
	if _, ok := runUnattended.m[runID]; !ok {
		runUnattended.m[runID] = on
	}
	runUnattended.Unlock()
}

// setRunUnattendedMemory 直接改写内存里的当前值（SetRunUnattended 用）。
func setRunUnattendedMemory(runID string, on bool) {
	runUnattended.Lock()
	runUnattended.m[runID] = on
	runUnattended.Unlock()
}

// forgetRunUnattended 在调度协程收尾后清掉内存值（运行已不在跑）。
func forgetRunUnattended(runID string) {
	runUnattended.Lock()
	delete(runUnattended.m, runID)
	runUnattended.Unlock()
}

// currentRunUnattended 返回这次运行此刻是不是无人值守。
//
// 内存里登记过就用它（运行中切换立即生效）；没登记过（引擎单测直接构造
// *Run、进程刚重启还没起调度）就按这份 *Run 自己的值。
func currentRunUnattended(run *Run) bool {
	if run == nil {
		return false
	}
	runUnattended.Lock()
	v, ok := runUnattended.m[run.ID]
	runUnattended.Unlock()
	if ok {
		return v
	}
	return run.Unattended
}

// startupOnce 让发布恢复只跑一次。
var startupOnce sync.Once

// PrepareStartup 在服务启动时调用：把 running 的运行标 paused（wait_reason = restart）。
//
// 规格 9.6：进程重启时 running 的运行与节点都标 paused，不自动续跑。启动恢复
// 只扫 chat / group，workflow / workflow_node 天然被跳过。
func PrepareStartup() {
	startupOnce.Do(func() {
		n, err := markRunningRunsPaused()
		if err != nil {
			slog.Warn("workflow: mark paused runs failed", "err", err)
		}
		if n > 0 {
			slog.Info("workflow: marked runs paused after restart", "count", n)
		}
	})
}

// StartParams 创建一个运行的输入。
type StartParams struct {
	ProjectPath string
	WorkflowID  string
	Input       string
	Trigger     string
	TriggerRef  string
}

// CreateRun 校验、快照、建运行会话与节点记录，返回运行。
//
// 只做到「运行已创建、会话已建」，不启动调度——启动由 StartRun 负责，这样
// HTTP 层可以先返回 runId 再异步跑，定时触发也能复用同一段。
func CreateRun(p StartParams) (*Run, error) {
	wf, err := getWorkflow(p.WorkflowID)
	if err != nil {
		return nil, err
	}
	if wf == nil {
		return nil, fmt.Errorf("workflow not found")
	}
	if strings.TrimSpace(p.Trigger) == "" {
		p.Trigger = TriggerManual
	}

	// 运行前校验：结构 + 配置缺失 + 变量引用。
	if issues := checkWorkflow(wf.Graph); len(issues) > 0 {
		return nil, errInvalidGraph(issues...)
	}

	projectID, err := store.ProjectIDForPath(p.ProjectPath)
	if err != nil {
		return nil, err
	}
	// 全局流程（project_id=0，含应用自带的工作流）哪个项目都能运行——与
	// routes.go loadOwnedWorkflow 的读取口径一致。
	if wf.ProjectID != projectID && wf.ProjectID != 0 {
		return nil, &GraphError{Status: 403, Msg: "workflow belongs to another project"}
	}

	run := &Run{
		ID:           newID("wfr"),
		ProjectPath:  p.ProjectPath,
		WorkflowID:   wf.ID,
		WorkflowName: wf.Name,
		ProjectID:    projectID,
		Snapshot:     wf.Graph,
		State:        RunState{},
		Input:        p.Input,
		Status:       RunRunning,
		Trigger:      p.Trigger,
		TriggerRef:   p.TriggerRef,
		TotalNodes:   len(wf.Graph.Nodes),
		// 定时触发的运行默认就是无人值守：没人旁边盯着，审批/提问/流转确认
		// 都不该停下来等。手动运行默认交互式，执行中可以临时打开。
		Unattended: p.Trigger == TriggerCron,
	}
	run.State.ensure()
	startRunClock(&run.State)

	// 运行会话：可见的那条 timeline。标题先给一个占位名（流程名，同项目重名加序号），
	// 它是 placeholder 级——运行开始后用户填的第一段输入会像单聊会话那样自动起名
	// （本地先按输入文字起，AI 改名再覆盖）。流程本身的名称不动。
	title := nextWorkflowRunTitle(projectID, wf.Name)
	// 定时触发（trigger=cron）的运行会话是**隐藏**的（session_type
	// workflow_cron，不在会话列表白名单里）：它是从任务详情点进来的那条执行
	// 会话，不该在会话列表里每次定时跑完就多一行。手动运行仍是可见的 workflow。
	sessionType := store.SessionTypeWorkflow
	if p.Trigger == TriggerCron {
		sessionType = store.SessionTypeWorkflowCron
	}
	sessID, err := service.CreateSession(p.ProjectPath, "workflow", title, "", "", "workflow", sessionType)
	if err != nil {
		return nil, fmt.Errorf("create run session: %w", err)
	}
	run.SessionID = sessID
	run.StartedAt = now()
	if err := insertRun(run); err != nil {
		return nil, err
	}
	return run, nil
}

// nextWorkflowRunTitle 返回一条新运行会话的标题：流程名本身；同项目里已经有同名
// 的运行会话时按「名字 2」「名字 3」往后排（取当前用到的最大序号 + 1，删掉的
// 序号不重用）。
func nextWorkflowRunTitle(projectID int64, name string) string {
	if !dbReady() || name == "" {
		return name
	}
	taken := workflowSessionTitles(projectID, nil)
	return nextTitleIn(name, taken)
}

// workflowSessionTitles 读同项目里可见的运行会话标题（exclude 里的会话 id 不算），
// 用来给新标题/改名后的标题判重。
func workflowSessionTitles(projectID int64, exclude map[string]bool) map[string]bool {
	out := map[string]bool{}
	rows, err := readDB().Query(
		`SELECT id, title FROM chat_sessions
		  WHERE project_id = ? AND archived = 0 AND session_type IN ('workflow', 'workflow_cron')`,
		projectID,
	)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, title string
		if rows.Scan(&id, &title) == nil && !exclude[id] {
			out[title] = true
		}
	}
	if err := rows.Err(); err != nil {
		slog.Warn("workflow: read run session titles", "err", err)
	}
	return out
}

// nextTitleIn 在 taken 里给 base 找一个没被占用的标题：base 没被占就用 base，
// 否则用「base 2」「base 3」…（取已占用的最大序号 + 1）。
func nextTitleIn(base string, taken map[string]bool) string {
	if base == "" || !taken[base] {
		return base
	}
	prefix := base + " "
	maxN := 1
	for title := range taken {
		if !strings.HasPrefix(title, prefix) {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(title, prefix)); err == nil && n > maxN {
			maxN = n
		}
	}
	return base + " " + strconv.Itoa(maxN+1)
}

// firstRunInput 返回某流程第一次运行时用户填的输入（自动命名优先参考它）。
//
// 按 started_at 升序、同一秒按插入顺序（rowid）取第一条非空的 input：用户
// 第一次点「运行」时在「传给流程的输入」里写的那段话，就是他要这个流程做的事。
// 没跑过、或每次都留空时返回 ""，调用方退回用流程定义命名。
func firstRunInput(workflowID string) string {
	if !dbReady() {
		return ""
	}
	var input string
	err := readDB().QueryRow(
		`SELECT input FROM workflow_runs
		  WHERE workflow_id = ? AND TRIM(input) != ''
		  ORDER BY started_at ASC, rowid ASC LIMIT 1`,
		workflowID,
	).Scan(&input)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(input)
}

// StartRun 启动调度协程。同一运行重复调用是空操作（返回当前是否在跑）。
func StartRun(run *Run) { startRun(run, false) }

// startRun 是 StartRun 的实现。alreadyRunning 为 true 表示调用方已经把状态
// 条件地抢成了 running（ResumeRun 用它把状态与账本一次写掉、只广播一条），
// 这里不再写一次状态。
func startRun(run *Run, alreadyRunning bool) {
	if run == nil || run.SessionID == "" {
		return
	}
	engineRegistry.Lock()
	if _, ok := engineRegistry.runs[run.ID]; ok {
		engineRegistry.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &runHandle{cancel: cancel, done: make(chan struct{}), cmds: make(chan runCommand)}
	engineRegistry.runs[run.ID] = h
	engineRegistry.Unlock()

	// 写「运行开始」与用户输入，标 running。人工放行 / 打回后重新进调度时
	// 再写一遍「运行开始」只会刷屏，所以只在首次启动（还没写过输入）时写。
	// 状态闸门必须走在前面：从「调用方决定启动」到「协程真的起来」之间，用户
	// 可能已经点了取消 / 暂停（CancelRun / PauseRun 看到 registry 里还没有句柄，
	// 会走「没有调度协程」那条分支把状态落成 cancelled / paused）。这里把状态
	// 抢成 running 抢不到，就说明那条路已经走过了——不能再起调度，否则一条已
	// 取消的运行又会被跑一遍。
	//
	// RunPaused 不在可启动源状态里：暂停的运行只能走 ResumeRun，它先自己把
	// paused 抢成 running（那条路还要重置未完成节点），再由这里接手。
	running := RunRunning
	if !alreadyRunning {
		ok, err := setRunStatusIf(run.ID, []RunStatus{RunRunning}, running, runUpdate{})
		if err != nil {
			slog.Warn("workflow: mark running failed", "run", run.ID, "err", err)
		} else if !ok {
			slog.Info("workflow: run left its startable state, not starting it", "run", run.ID)
			engineRegistry.Lock()
			delete(engineRegistry.runs, run.ID)
			engineRegistry.Unlock()
			cancel()
			return
		}
	}
	run.Status = running
	rememberRunUnattended(run.ID, run.Unattended)

	if !emitInputOnce(run) {
		if strings.TrimSpace(run.Input) == "" {
			emitSystem(runProjectPath(run), run.SessionID, "运行开始")
		} else {
			emitSystem(runProjectPath(run), run.SessionID, fmt.Sprintf("运行开始 · 输入「%s」", clipText(run.Input, 200)))
			emitUser(runProjectPath(run), run.SessionID, run.Input)
		}
	}
	stopWaitTimeout(run.ID)
	resumeClock(run)

	go func() {
		defer close(h.done)
		defer func() {
			engineRegistry.Lock()
			delete(engineRegistry.runs, run.ID)
			engineRegistry.Unlock()
			forgetRunUnattended(run.ID)
		}()
		executeRun(ctx, run, h.cmds)
	}()
}

// leaveWait 在运行重新进入调度前清掉等待锚点（active 计时从这一刻续上）。
func resumeClock(run *Run) {
	leaveWait(&run.State, clockNow())
}

// resetClock 在用户主动点「继续」（整条运行 / 单节点）时把累计的非等待时长清零：
// 点继续算新一段授权，重新给满总时长上限。不清零的话，一次超时之后再点继续，
// 只会把剩下的节点放出来跑一个、随即又被超时按回暂停（看起来像「跑完一步又停」）。
func resetClock(run *Run) {
	run.State.ensure()
	run.State.ActiveSec = 0
	run.State.WaitStartedAt = ""
	run.State.ActiveStartedAt = clockNow().UTC().Format(time.RFC3339)
}

// emitInputOnce 报告本次运行的输入是否已经写过（写过的返回 true）。
//
// 用账本而不是内存标记：进程重启后「继续」也不能重复写一遍输入。
func emitInputOnce(run *Run) bool {
	run.State.ensure()
	if run.State.InputEmitted {
		return true
	}
	run.State.InputEmitted = true
	if err := updateRun(run.ID, runUpdate{State: &run.State}); err != nil {
		slog.Warn("workflow: persist input-emitted flag failed", "run", run.ID, "err", err)
	}
	return false
}

// executeRun 是调度协程主体。
func executeRun(ctx context.Context, run *Run, cmds chan runCommand) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	projectPath := runProjectPath(run)
	e := newEngine(run, projectPath, run.SessionID)
	e.cmds = cmds
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()

	res := e.drive(ctx, run)

	// 服务正在关闭（重启打断）：这次运行不是用户取消的，按「已暂停 · 服务
	// 重启中断」（wait_reason = restart）收尾，重启后 restart_resume.go 才能
	// 识别出来自动续跑。终态（已跑完）不覆盖。**有节点原本就停在等用户处理
	// （部分暂停）时不改成 restart**：那是等人，不是被打断，重启后不该自动拉起来。
	paused := false
	restartPause := false
	if service.IsShuttingDown() && !res.status.IsTerminal() && !hasWaitingNode(e, run) {
		paused = true
		restartPause = true
		res = runResult{status: RunPaused, waitReason: WaitReasonRestart}
	} else if ctx.Err() != nil {
		// 暂停：取消前先把运行状态置成 paused；取消则落 cancelled。
		if latest, _ := getRun(run.ID); latest != nil && latest.Status == RunPaused {
			paused = true
			res = runResult{status: RunPaused, waitReason: WaitReasonManual}
		} else if !res.status.IsTerminal() {
			res = runResult{status: RunCancelled}
		}
	}
	if paused {
		// 正在跑的节点落「已暂停」并写原因（已暂停的节点不动：原因不能丢）。
		for _, id := range e.abortedNodes {
			run.State.NodeStatuses[id] = NodePaused
		}
		for id, st := range run.State.NodeStatuses {
			if st == NodeRunning {
				run.State.NodeStatuses[id] = NodePaused
			}
		}
		nodeReason := reasonStoppedByUser
		if restartPause {
			nodeReason = reasonRestart
		}
		markRunningNodesPaused(run.ID, nodeReason)
		run.Status = RunPaused
		e.persistProgress(run, &run.State)
		e.streamRunEnd(run, "运行已暂停")
		stopWaitTimeout(run.ID)
		finishPausedRun(run, res.waitReason, "")
		return
	}
	if ctx.Err() != nil {
		// 取消：被中止的节点与还没收尾的节点统一落 paused（原因「已取消」）。
		for _, id := range e.abortedNodes {
			run.State.NodeStatuses[id] = NodePaused
		}
		closeOpenNodes(&run.State)
		markRunningNodesPaused(run.ID, reasonCancelled)
	}

	e.persistProgress(run, &run.State)
	switch res.status {
	case RunCancelled:
		e.streamRunEnd(run, "运行已取消")
	case RunSucceeded:
		e.streamRunEnd(run, fmt.Sprintf("运行完成 · %d 个节点执行 · %d 步跳过",
			run.DoneNodes-run.SkippedNodes, run.SkippedNodes))
	case RunPaused:
		// 已暂停不是终态：等你处理 / 等你继续，不结束、不发 done。
		reason := res.errMsg
		if reason == "" {
			e.streamRunEnd(run, "运行已暂停 · 已暂停，等你处理")
		} else {
			e.streamRunEnd(run, "运行已暂停 · "+pauseReasonMessage(reason))
		}
		finishPausedRun(run, res.waitReason, reason)
		return
	}
	stopWaitTimeout(run.ID)
	finishEngineRun(run, res)
	notifyTaskSettled(run, res)
}

// hasWaitingNode 报告这次中断里是否本来就「有节点停在等用户处理」（部分暂停）。
// 判据看节点的暂停原因：只有「服务重启中断」（reasonRestart）是这次关停造成的，
// 其它原因（asked / no_handoff / 手动终止…）都是关停前就在等人，这类运行不该
// 被当成被打断的自动续跑。
func hasWaitingNode(e *engine, run *Run) bool {
	for id, st := range run.State.NodeStatuses {
		if st != NodePaused {
			continue
		}
		row, err := latestRunNode(run.ID, id, run.State.Rounds[id])
		if err != nil || row == nil || row.Error != reasonRestart {
			return true
		}
	}
	return false
}

// finishPausedRun 把运行落成暂停态（不算终态、不发 done）。
//
// waitReason 是暂停来源：manual（用户点了暂停）/ restart（服务重启打断）/
// node（某个节点停住等你处理）。
//
// reason 是这次暂停的原因（原因代码，见 runner.go 的 reason*；空串表示没什么
// 可说的，比如用户主动点的暂停）。error 列**只表示「现在为什么停着」**，不是
// 历史流水：每次落暂停都按这次的原因重写，空就清掉，不能留着上一次的旧话。
func finishPausedRun(run *Run, waitReason, reason string) {
	if waitReason == "" {
		waitReason = WaitReasonNode
	}
	status := RunPaused
	up := runUpdate{Status: &status, WaitReason: &waitReason, State: &run.State, Error: &reason}
	if err := updateRun(run.ID, up); err != nil {
		slog.Warn("workflow: mark paused failed", "run", run.ID, "err", err)
	}
	run.Status = status
	run.WaitReason = waitReason
	run.Error = reason
	scheduleWaitTimeout(run)
}

// notifyTaskSettled 定时运行时回写执行记录（规格 7.4）。
func notifyTaskSettled(run *Run, res runResult) {
	if run.Trigger != TriggerCron {
		return
	}
	status := "completed"
	if res.status == RunCancelled {
		status = "failed"
	}
	service.SettleWorkflowTaskRun(run.ID, status, res.errMsg)
}

// runProjectPath 取运行所属项目的路径。
func runProjectPath(run *Run) string {
	if run.ProjectPath != "" {
		return run.ProjectPath
	}
	p, ok, err := store.ProjectPathForID(run.ProjectID)
	if err != nil || !ok {
		return ""
	}
	return p
}

// CancelRun 取消一次运行：先停调度，再逐个取消节点会话。
func CancelRun(runID string) error {
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	if run.Status.IsTerminal() {
		return &GraphError{Status: 409, Msg: errRunAlreadyFinished}
	}
	if run.Status == RunCancelled {
		// 已经取消过（取消是可继续的停着态）：再点一次取消是空操作。走条件
		// 更新，别让并发的「继续」被这条取消静默盖成成功。
		_, serr := setRunStatusIf(run.ID, []RunStatus{RunCancelled}, RunCancelled, runUpdate{})
		return serr
	}
	if run.Status == RunPaused {
		// 暂停态没有调度协程：直接落 cancelled 并发一次 done；同时取消可能
		// 正在进行的节点追问。
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		ok, setErr := setRunStatusIf(run.ID, []RunStatus{RunPaused}, RunCancelled,
			runUpdate{State: stateWithOpenNodesPaused(&run.State), Error: strPtr(""), WaitReason: strPtr(""), FinishedAt: strPtr(now())})
		if setErr != nil {
			return setErr
		}
		if ok {
			markRunningNodesPaused(run.ID, reasonCancelled)
			emitSystem(runProjectPath(run), run.SessionID, "运行已取消")
			emitRunDone(run.SessionID)
			notifyTaskSettled(run, runResult{status: RunCancelled})
		}
		return nil
	}

	engineRegistry.Lock()
	h := engineRegistry.runs[run.ID]
	engineRegistry.Unlock()
	if h != nil {
		// 先停调度，再取消节点会话（会话的 ctx 是调度 ctx 的子）。
		h.cancel()
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		<-h.done
		return nil
	}
	// 没有调度协程（重启后）：直接把未结束节点会话取消并落 cancelled。
	for _, n := range mustNodesWithSession(run.ID) {
		service.CancelSession(n.SessionID)
	}
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunRunning, RunPaused}, RunCancelled,
		runUpdate{State: stateWithOpenNodesPaused(&run.State), Error: strPtr(""), WaitReason: strPtr(""), FinishedAt: strPtr(now())})
	if err != nil {
		return err
	}
	if ok {
		markRunningNodesPaused(run.ID, reasonCancelled)
		emitSystem(runProjectPath(run), run.SessionID, "运行已取消")
		emitRunDone(run.SessionID)
		notifyTaskSettled(run, runResult{status: RunCancelled})
	}
	return nil
}

// stateWithOpenNodesPaused 返回一份「还没收尾的节点标成 paused」的账本副本
// （nil 输入返回 nil；不改调用方手里那份）。
func stateWithOpenNodesPaused(state *RunState) *RunState {
	if state == nil {
		return nil
	}
	cp := *state
	if state.NodeStatuses != nil {
		statuses := make(map[string]NodeStatus, len(state.NodeStatuses))
		for id, st := range state.NodeStatuses {
			statuses[id] = st
		}
		cp.NodeStatuses = statuses
	}
	if !closeOpenNodes(&cp) {
		return state
	}
	return &cp
}

func mustNodesWithSession(runID string) []*RunNode {
	nodes, err := nodesWithSession(runID)
	if err != nil {
		slog.Warn("workflow: list session nodes failed", "run", runID, "err", err)
		return nil
	}
	return nodes
}

func mustAllNodeSessions(runID string) []string {
	sids, err := allNodeSessions(runID)
	if err != nil {
		slog.Warn("workflow: list all node sessions failed", "run", runID, "err", err)
		return nil
	}
	return sids
}

// SetRunUnattended 打开 / 关闭某次运行的「无人值守」模式。
//
// 这是运行级的开关，**只管这一次运行**：不写回流程配置，也不改运行级以外
// 的任何东西（画布上的「自动同意审批」是另一回事，两者是「或」的关系）。
// 运行中可以随时切换，立即生效：
//   - 打开 → 审批自动通过、节点提问跳过、交接卡自动提交；
//   - 关闭 → 回到交互式，开着「交接前问我」的节点写出交接卡后会停下来等用户点。
//
// 定时触发的运行建出来就是无人值守；手动运行默认交互式。
func SetRunUnattended(runID string, on bool) error {
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	if run.Status.IsTerminal() {
		return &GraphError{Status: 409, Msg: errRunAlreadyFinished}
	}
	if run.Unattended == on {
		setRunUnattendedMemory(runID, on)
		return nil
	}
	if err := updateRun(runID, runUpdate{Unattended: &on}); err != nil {
		return err
	}
	run.Unattended = on
	// 内存里的现取值同步改掉：正在跑的调度协程每次判断都现取它（见
	// currentRunUnattended），「运行中切模式立即生效」靠的就是这一步。
	setRunUnattendedMemory(runID, on)
	if on {
		emitSystem(runProjectPath(run), run.SessionID, "已打开无人值守：审批自动通过、不再提问、交接卡自动提交")
	} else {
		emitSystem(runProjectPath(run), run.SessionID, "已关闭无人值守：开着「交接前问我」的步骤会停下来等你点「提交到下一步」")
	}
	return nil
}

// PauseRun 暂停一次运行（整条运行暂停）：停调度、取消在跑节点会话，正在跑的
// 节点落「已暂停 · 你点的」，已经 paused 的节点原样不动（原因不能丢）。
func PauseRun(runID string) error {
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	if run.Status.IsTerminal() {
		return &GraphError{Status: 409, Msg: errRunAlreadyFinished}
	}
	if run.Status == RunPaused {
		// 暂停态下可能正在节点会话里追问：停止按钮要能打断这次追问。
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		return nil
	}
	// 还没起调度 / 没有调度协程：直接改状态与 wait_reason，节点状态不变。
	// 已取消的运行本来就是停着的（只是不显示等待样式）：再点暂停是空操作，
	// 同样走条件更新，避免和并发的「继续」打架。
	if run.Status == RunCancelled {
		_, serr := setRunStatusIf(run.ID, []RunStatus{RunCancelled}, RunCancelled, runUpdate{})
		return serr
	}
	// 先落 paused（wait_reason = manual），再取消调度：executeRun 据此把结局
	// 判成暂停而不是取消。
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunRunning}, RunPaused, runUpdate{WaitReason: strPtr(WaitReasonManual), Error: strPtr("")})
	if err != nil {
		return err
	}
	if !ok {
		return &GraphError{Status: 409, Msg: errRunStatusChanged}
	}
	engineRegistry.Lock()
	h := engineRegistry.runs[run.ID]
	engineRegistry.Unlock()
	if h != nil {
		h.cancel()
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		<-h.done
		return nil
	}
	// 没有调度协程（例如刚重启）：只把 running 的节点落 paused（原因保留）。
	markRunningNodesPaused(run.ID, reasonStoppedByUser)
	emitSystem(runProjectPath(run), run.SessionID, "运行已暂停")
	return nil
}

// cancelRunsForWorkflow 取消某流程所有未结束的运行（删除流程前调用）。
func cancelRunsForWorkflow(workflowID string) {
	ids, err := activeRunIDsForWorkflow(workflowID)
	if err != nil {
		slog.Warn("workflow: list active runs failed", "workflow", workflowID, "err", err)
		return
	}
	for _, id := range ids {
		if err := CancelRun(id); err != nil {
			slog.Warn("workflow: cancel run before delete failed", "run", id, "err", err)
		}
	}
}

// cancelRunsForSession 取消某条运行会话对应的未结束运行（会话归档/删除时调用）。
//
// 会话看不到之后，它对应的运行再也收不到回答，也点不到取消；不结束它就会
// 永远停在 paused 之类的非终态，画布「有未结束运行就只读」的判断永远成立，
// 那个流程从此编不了。
func cancelRunsForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	ids, err := activeRunIDsForSession(sessionID)
	if err != nil {
		slog.Warn("workflow: list active runs for session failed", "session", sessionID, "err", err)
		return
	}
	for _, id := range ids {
		if err := CancelRun(id); err != nil {
			slog.Warn("workflow: cancel run for hidden session failed", "run", id, "err", err)
		}
	}
}

// ChatWithNode 在节点自己的会话里发一条消息（像单聊一样追问该步骤的智能体）。
//
// **不暂停整条运行**：追问只在它自己那条节点会话里跑，跟别的节点互不干扰；
// 要停整条运行由状态条上的「暂停」负责（docs/plans/
// 2026-12-24-workflow-node-session-and-unattended-design.md 第 5.3 节）。
// 取该节点某一次执行的会话：execID 非空就按那条执行记录（workflow_run_nodes.id）
// 定位——点开较早那次执行发消息不能写进最新那条会话；空则回落该节点最新一次执行。
//
// 附件与单聊同一套：files 走模型可读的附件前缀（filePaths / 引用 / URL），
// 与单聊一样写进用户消息并交给后端；`#skill` 引用也在这一侧展开，否则节点
// 会话里选技能等于没选。
func ChatWithNode(runID, nodeID, message string, files []model.FileEntry, execID string) error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	message = strings.TrimSpace(message)
	if message == "" && len(files) == 0 {
		return &GraphError{Status: 400, Msg: "message is empty"}
	}
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	var row *RunNode
	if strings.TrimSpace(execID) != "" {
		row, err = nodeWithSessionByExec(runID, nodeID, strings.TrimSpace(execID))
	} else {
		row, err = latestNodeWithSession(runID, nodeID)
	}
	if err != nil {
		return err
	}
	if row == nil || row.SessionID == "" {
		return errRunError("该节点还没有可对话的会话", nodeID)
	}
	// 已完成的步骤会话锁住：要改只能重新运行（新的运行、新的会话）。
	if row.Status == NodeSucceeded {
		return errRunError("这一步已经交接，要改请重新运行", nodeID)
	}
	backend := backendForAgent(row.AgentID)
	if backend == "" {
		return errRunError("专家不存在："+row.AgentID, nodeID)
	}
	nodeSess := row.SessionID
	timeoutSec := nodeTimeoutSec(run, nodeID)
	claimed, created := service.TryClaimSessionRun(nodeSess)
	if !created {
		return errRunError("节点会话正忙，请稍后再试", nodeID)
	}
	defer service.FinishClaimedSessionRun(claimed, nodeSess)
	// 超时挂在 claim 出来的 ctx 上（与 handler 的交互路径同一做法）：这样
	// CancelSession 取消 runner ctx 时这一轮也会被中断，而不是只靠 userStop。
	ctx, cancel := context.WithTimeout(claimed, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	fileDir := service.ResolveFileDir(runProjectPath(run))
	effort, modeID := "", ""
	if n := nodeByID(run.Snapshot, nodeID); n != nil {
		effort, modeID = n.ThinkingEffort, n.ModeID
	}
	// 模型 / 思考深度 / 模式与节点轮同一条规则：会话里用户改过就优先。
	modelID, effort, modeID := row.Model, effort, modeID
	if n := nodeByID(run.Snapshot, nodeID); n != nil {
		modelID, effort, modeID = nodeTurnConfig(nodeSess, *n)
	} else if v := service.GetSessionModel(nodeSess); v != "" {
		modelID = v
	}
	// 与单聊同一套组装：附件前缀 + 显式 #skill 引用。节点轮次的提示词是引擎
	// 自己拼的，追问这条是「用户自己说话」，所以必须走和单聊一样的拼装，否则
	// 选中的技能、附上的文件对模型等于不存在。
	prompt := nodeUserPrompt(message, files, runProjectPath(run), nodeSess)
	var opts []service.ChatRequestOption
	if promptMsgID := emitNodeUserFiles(runProjectPath(run), run.SessionID, nodeSess, message, files); promptMsgID > 0 {
		opts = append(opts, service.WithCurrentMessageID(promptMsgID))
	}
	if len(files) > 0 {
		opts = append(opts, service.WithTurnFiles(files))
	}
	// hasAttachments 与单聊 / 队列同一口径：只有真正的文件 / 目录 / URL 算
	// 「带附件」，quote / item 不算（后者走提示词前缀，不触发媒体规则注入）。
	req := service.BuildChatRequest(prompt, nodeSess, runProjectPath(run), backend, row.AgentID, modelID, effort, modeID, fileDir, model.HasAttachmentEntries(files), opts...)
	service.ApplyNodeResumeOverrides(&req, nodeSess, row.AgentID)
	res := service.RunTurn(service.TurnSpec{
		Ctx:               ctx,
		Mode:              service.ModeInteractive,
		ProjectPath:       runProjectPath(run),
		BackendName:       backend,
		SessionID:         nodeSess,
		AgentID:           row.AgentID,
		TimelineSessionID: run.SessionID,
		PersistSessionID:  nodeSess,
		SpeakerID:         nodeSess,
		DrainOnFinalize:   true,
		ChatReq:           req,
		FileDir:           fileDir,
	})
	emitNodeFinalize(run.SessionID, res.MsgID)
	return nil
}

// ResumeRun 继续一次暂停中的运行（规格 9.6）。
//
// 把 paused 的节点按各自的原因选提示词（被打断的那几类发续跑短提示词；没写卡 /
// 卡写坏 / 走向没命中发催卡提示），其余还没结论的节点回 pending；已成功 / 已跳过
// 的复用产出，边计数保留。
func ResumeRun(runID string) (*Run, error) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if run.Status.IsTerminal() {
		return nil, &GraphError{Status: 409, Msg: errRunAlreadyFinished}
	}
	// 运行会话已归档 / 已删除：不能续跑（消息会写进一条用户看不见的会话）。
	if info := store.GetSessionFullInfoAny(run.SessionID); info != nil && (info.Archived || info.Deleted) {
		return nil, &GraphError{Status: 409, Msg: "这次运行所在的会话已归档，不能继续"}
	}
	// 把没跑完的节点回 pending（已成功 / 已跳过的保留）。paused 的节点按它的
	// 暂停原因选续跑提示词；其余（pending、账本里还写着 running、空值）走续跑短提示词。
	var reset []string
	for _, id := range newNodeIndex(run.Snapshot).nodeID {
		switch run.State.NodeStatuses[id] {
		case NodeSucceeded, NodeSkipped:
			// 已有结论：不动它。
		case NodePaused:
			row, rerr := latestRunNode(run.ID, id, run.State.Rounds[id])
			if rerr != nil {
				slog.Warn("workflow: read paused node failed", "run", run.ID, "node", id, "err", rerr)
			}
			errMsg := ""
			if row != nil {
				errMsg = row.Error
			}
			markResumeForPauseReason(run, id, errMsg)
			reset = append(reset, id)
			run.State.NodeStatuses[id] = NodePending
		default:
			reset = append(reset, id)
			run.State.NodeStatuses[id] = NodePending
			markResume(run, id, "restart")
		}
	}
	// 每个节点按**自己的轮次**把记录回 pending：各节点轮次常常不同（回边只把
	// 目标那一支的轮次 +1），拿一个统一的轮次会把轮次低的节点漏掉。整批只广播
	// 一次（逐节点调会发 N 条 workflow_run_update）。
	run.State.ensure()
	targets := make([]nodeIteration, 0, len(reset))
	for _, id := range reset {
		// Rounds 里没有这个节点时按第 0 轮（默认轮次）处理：漏掉它的话那一步的
		// 记录永远不会被重置，账本写着 pending 而记录还停在 running。
		targets = append(targets, nodeIteration{nodeID: id, iteration: run.State.Rounds[id]})
	}
	// 暂停 / 取消态先自己抢成 running 再交给 startRun：StartRun 的源状态闸门
	// 不再收 RunPaused（「暂停中不该被普通启动拉起」），继续走的是这里这条显式
	// 路径。状态与账本一次写掉：整批恢复只有一条 workflow_run_update。
	// **先抢闸门、再改节点行**：抢不到（并发的另一个继续 / 提交交接卡先赢了）
	// 直接 409，不能已经把节点行改成 pending 却把运行留在停着态。
	// 用户主动点「继续」：累计计时清零，重新给满总时长上限。
	resetClock(run)
	ok, serr := setRunStatusIf(run.ID, []RunStatus{RunPaused, RunCancelled}, RunRunning, runUpdate{State: &run.State, WaitReason: strPtr(""), Error: strPtr(""), FinishedAt: strPtr("")})
	if serr != nil {
		return nil, serr
	}
	if !ok {
		return nil, &GraphError{Status: 409, Msg: errRunStatusChanged}
	}
	if _, err := resetNodesPendingByIteration(run.ID, targets); err != nil {
		slog.Warn("workflow: reset nodes failed", "run", run.ID, "err", err)
	}
	run.Status = RunRunning
	run.FinishedAt = ""
	run.WaitReason = ""
	run.Error = ""
	stopWaitTimeout(run.ID)
	startRun(run, true)
	return run, nil
}

// 续跑短提示词的两类（RunState.Resume 的值）：
//   - "restart"：被打断（用户叫停 / 超时 / 进程退出 / 服务重启）→ 发续跑短提示词；
//   - "nudge"：没写卡 / 卡写坏 / 走向没命中 / 等你回答 / 等你确认 → 发催卡提示。
const (
	resumeReasonNudge = "nudge"
	// resumeReasonAnswer 是用户回答了提问（Resume 的值）。
	resumeReasonAnswer = "answer"
	// resumeReasonChat 是用户对交接内容接着聊（Resume 的值）。
	resumeReasonChat = "chat"
)

// errRunStatusChanged 是条件更新运行状态没抢到时的 409 文案。
const errRunStatusChanged = "run status changed"

// resumeReasonForPause 按暂停原因（节点 error 列的代码）选续跑提示词，并返回
// 要带进提示词的细节（交接卡格式不对的具体原因，中文短句）。
func resumeReasonForPause(errMsg string) (reason, detail string) {
	code, rawDetail := splitReason(errMsg)
	switch code {
	case reasonHandoffParse:
		return resumeReasonNudge, handoffParseDetailText(rawDetail)
	case reasonNoHandoff, reasonNoEdge, reasonAsked, reasonHandoffConfirm, reasonNoAgent:
		return resumeReasonNudge, ""
	case reasonCancelled:
		// 取消的运行点「继续」：节点是被叫停的，发续跑短提示词接着做。
		return "restart", ""
	default:
		// 被打断的那几类（stopped_by_user / timeout / process_exit / restart）
		// 以及其它未知原因：发续跑短提示词。
		return "restart", ""
	}
}

// markResumeForPauseReason 按暂停原因给节点打上续跑标记（顺带把解析细节放进
// ResumeDetail，启动时随原因一起消费——不能塞进 Manual，那会被拼成「人工补充」）。
func markResumeForPauseReason(run *Run, nodeID, errMsg string) {
	reason, detail := resumeReasonForPause(errMsg)
	run.State.ensure()
	if detail != "" {
		run.State.ResumeDetail[nodeID] = detail
	} else {
		delete(run.State.ResumeDetail, nodeID)
	}
	markResume(run, nodeID, reason)
}

// AnswerQuestion 回答节点的提问（规格 9.5），也是「不点交接卡、在会话里接着聊」
// 走的路：节点回到 pending 再跑一轮（同一条会话、短提示词），AI 改完再出一张
// 交接卡。reason 按节点这一轮有没有交出交接卡区分（"chat" / "answer"）。
func AnswerQuestion(runID, nodeID, answer string) (*Run, error) { //nolint:gocyclo // 校验 + 两条续跑路径（部分暂停走调度协程 / 已暂停改库重启），顺序分支多
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if !run.Status.IsResumable() && run.Status != RunRunning {
		return nil, &GraphError{Status: 409, Msg: "run is not waiting for an answer"}
	}
	if strings.TrimSpace(answer) == "" {
		return nil, &GraphError{Status: 400, Msg: "answer is empty"}
	}
	if run.State.NodeStatuses[nodeID] != NodePaused {
		return nil, errRunError("node is not waiting for an answer", nodeID)
	}
	// 运行还在跑（部分暂停：别的分支在跑、这一步停住等你）：账本在引擎手里，
	// 把回答送进调度协程由它改账本、下一拍拉起这一步。
	if run.Status == RunRunning {
		if handled, err := sendRunCommand(run.ID, runCommand{kind: cmdAnswer, nodeID: nodeID, answer: answer}); handled {
			if err != nil {
				return nil, err
			}
			return getRun(run.ID)
		}
		return nil, &GraphError{Status: 409, Msg: "run is not waiting for an answer"}
	}
	// 状态刚落到 paused、调度协程还没删登记：这时改库再 startRun 会被空操作挡掉。
	if engineRegistryHas(run.ID) {
		return nil, &GraphError{Status: 409, Msg: errRunStateChanging}
	}
	if row, _ := latestNodeWithSession(runID, nodeID); row != nil && row.SessionID != "" {
		emitNodeUser(runProjectPath(run), run.SessionID, row.SessionID, answer)
	} else {
		emitUser(runProjectPath(run), run.SessionID, answer)
	}
	// 把节点当前轮标记回 pending，人工补充进下一轮提示词；下一轮用短提示词续原会话。
	// 节点这一轮交出过交接卡 → 用户是在对交接内容提意见（"chat"）；否则是回答提问。
	reason := resumeReasonAnswer
	if row, _ := latestNodeWithSession(runID, nodeID); row != nil && row.MessageID > 0 && row.SessionID != "" {
		if handoffFromMessage(row.SessionID, row.MessageID) != nil {
			reason = resumeReasonChat
		}
	}
	appendManual(run, nodeID, answer)
	markResume(run, nodeID, reason)
	run.State.NodeStatuses[nodeID] = NodePending
	run.State.ensure()
	// 用户主动接着跑（回答提问）：累计计时清零，重新给满总时长上限。
	resetClock(run)
	ok, serr := setRunStatusIf(run.ID, []RunStatus{RunPaused, RunCancelled}, RunRunning,
		runUpdate{State: &run.State, WaitReason: strPtr(""), Error: strPtr(""), FinishedAt: strPtr("")})
	if serr != nil {
		return nil, serr
	}
	if !ok {
		return nil, &GraphError{Status: 409, Msg: errRunStatusChanged}
	}
	run.Status = RunRunning
	run.WaitReason = ""
	run.Error = ""
	run.FinishedAt = ""
	stopWaitTimeout(run.ID)
	startRun(run, true)
	return run, nil
}

// SubmitHandoff 处理交接卡上的「提交到下一步」。
//
// 只有「运行停在这一步（运行与节点都是 paused）」时能提交：这一步成功，产出 =
// 卡里的交接内容、走向 = 卡里的 routes，按出边往下走，运行继续跑到完成或下一个
// 暂停点。运行还在跑 / 已结束、这一步不在暂停状态一律拒绝（没有「重跑」：要重来
// 就新建一次运行）。
//
// 旧交接卡仍可点（用户口径）：同一条节点会话里的任意一张 handoff 卡都能提交，
// 点哪张取哪张；先提交的那张生效。
//
// 顺序是**先抢运行、再结算卡片**：抢不到（别人先提交、运行还在跑）就回拒绝原因、
// 卡片保持可点；抢到之后结算与账本改完，任何一步失败都不会再留下「卡已提交、运行
// 没动」的半成品（见 handoffMu）。
//
// 返回空串表示接受；非空串是拒绝原因（给用户看，调用方回 409 且不落结算行）。
func SubmitHandoff(sessionID, cardID string) string { //nolint:gocyclo // 一串顺序拒绝理由，拆开会打断先抢后结算的顺序
	// 串行化：同一个进程里两次提交（两个标签页 / 双击 / 两个节点会话）不能同时
	// 读同一份 run.State 再各自写回去。
	handoffMu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			handoffMu.Unlock()
		}
	}()

	loc, ok := findRunNodeForSession(sessionID)
	if !ok {
		return "这张交接卡已经不对应任何运行了"
	}
	run, err := getRun(loc.runID)
	if err != nil || run == nil {
		return "这张交接卡已经不对应任何运行了"
	}
	block, ok := cardsettle.FindCardBlock(sessionID, cardID)
	if !ok || block.Name != cardkit.TagHandoff {
		return "这张卡不是交接卡"
	}
	content := strings.TrimSpace(strInput(block.Input, "handoff"))
	if content == "" {
		return "这张交接卡里没有交接内容"
	}
	routes := stringList(block.Input["routes"])
	if _, has := cardsettle.GetCardSettlement(sessionID, cardID); has {
		return "这张交接卡已经提交过了"
	}

	idx := newNodeIndex(run.Snapshot)
	n, ok := idx.byID[loc.nodeID]
	if !ok {
		return "这张交接卡已经不对应任何运行了"
	}

	if run.Status.IsTerminal() {
		return "这次运行已经结束，要改请重新运行"
	}
	if run.State.NodeStatuses[loc.nodeID] != NodePaused {
		return "这一步不在暂停状态，不能提交交接卡"
	}
	// 运行还在跑（部分暂停：别的分支在跑、这一步停住等你）：把提交送进调度
	// 协程，由引擎自己改账本、判定出边（账本只由它写）。等回复时先放锁——别让
	// 一条慢命令把其它运行 / 其它节点的交接提交也堵住。
	if run.Status == RunRunning {
		handoffMu.Unlock()
		unlocked = true
		if handled, err := sendRunCommand(run.ID, runCommand{
			kind: cmdSubmitHandoff, nodeID: loc.nodeID, content: content, routes: routes,
			sessionID: sessionID, cardID: cardID,
		}); handled {
			if err != nil {
				return err.Error()
			}
			return ""
		}
		return "运行还在跑，等它跑完再提交"
	}
	if !run.Status.IsResumable() {
		return "这次运行已经结束，要改请重新运行"
	}
	// 状态刚落到 paused、调度协程还没来得及删登记（executeRun 收尾与 defer 之间
	// 的窗口）：这时走 paused 路径会抢到 running 却被 startRun 空操作挡掉，
	// 运行就永远停在 running 没人调度。回可重试的拒绝。
	if engineRegistryHas(run.ID) {
		return errRunStateChanging
	}
	return submitHandoffPaused(run, loc.nodeID, *n, content, routes, sessionID, cardID)
}

// handoffMu 串行化 SubmitHandoff（先抢运行、再结算卡片的那一段）。
var handoffMu sync.Mutex

// sendRunCommand 把一条命令送进活着的调度协程，等它的结果（发送与等回复各
// 最多 5 秒，最坏 10 秒）。
// 返回 false 表示没有活着的调度协程（调用方走「停着」那套逻辑）。
func sendRunCommand(runID string, cmd runCommand) (handled bool, err error) {
	engineRegistry.Lock()
	h := engineRegistry.runs[runID]
	engineRegistry.Unlock()
	if h == nil || h.cmds == nil {
		return false, nil
	}
	reply := make(chan cmdResult, 1)
	cmd.reply = reply
	select {
	case h.cmds <- cmd:
	case <-h.done:
		// 调度协程刚收尾（登记还没来得及删）：立刻返回，不白等 5 秒。
		return true, &GraphError{Status: 409, Msg: errRunStateChanged}
	case <-time.After(5 * time.Second):
		return true, &GraphError{Status: 409, Msg: errRunStateChanged}
	}
	select {
	case res := <-reply:
		return true, res.err
	case <-h.done:
		return true, &GraphError{Status: 409, Msg: errRunStateChanged}
	case <-time.After(5 * time.Second):
		return true, &GraphError{Status: 409, Msg: errRunStateChanged}
	}
}

// engineRegistryHas 报告这条运行有没有活着的调度协程。
//
// 两个方向都有瞬时窗口：StartRun 先登记再改状态（刚点开始时状态还没变），
// executeRun 先落终态、defer 才删登记（刚跑完的瞬间）。都是可重试的拒绝。
func engineRegistryHas(runID string) bool {
	engineRegistry.Lock()
	_, live := engineRegistry.runs[runID]
	engineRegistry.Unlock()
	return live
}

// sessionLoc 是一条节点会话对应的「哪条运行的哪一步」。
type sessionLoc struct {
	runID  string
	nodeID string
}

// findRunNodeForSession 找这条节点会话最近一次执行所属的运行与节点。
//
// 节点会话是一次执行的延续（回答提问、接着聊、重启后继续都落在同一条会话），
// 所以按它找得到最近那条记录就找到了这次运行。
func findRunNodeForSession(sessionID string) (sessionLoc, bool) {
	if sessionID == "" || !dbReady() {
		return sessionLoc{}, false
	}
	var loc sessionLoc
	err := readDB().QueryRow(
		`SELECT n.run_id, n.node_id
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE n.session_id = ?
		  ORDER BY n.started_at DESC, n.iteration DESC, n.exec_seq DESC, n.rowid DESC LIMIT 1`,
		sessionID,
	).Scan(&loc.runID, &loc.nodeID)
	if err != nil {
		return sessionLoc{}, false
	}
	return loc, true
}

// settleSubmittedCard 把用户点的这张交接卡记成已提交并广播。调用方必须已经
// 抢到运行（paused→running 的 setRunStatusIf 成功）。
func settleSubmittedCard(sessionID, cardID string) {
	answers := []model.CardAnswer{{ID: handoffSubmitAnswer, Selected: []string{handoffSubmitAnswer}}}
	if _, err := cardsettle.SettleCardAnswer(sessionID, cardID, cardkit.TagHandoff, "交接", answers, "settled"); err != nil {
		slog.Warn("workflow: settle handoff card failed", "session", sessionID, "card", cardID, "err", err)
		return
	}
	cardsettle.BroadcastCardUpdate(sessionID, cardID, cardkit.TagHandoff, "交接", "settled", answers)
}

// submitHandoffPaused 是「运行正停在这一步」的提交：这一步成功、判定出边。
//
// 先写者闸门是 setRunStatusIf(paused → running)：抢到的那一次才继续。
func submitHandoffPaused(run *Run, nodeID string, n Node, content string, routes []string, sessionID, cardID string) string { //nolint:gocyclo // 先写者闸门 + 逐条出边判定 + 落库广播，是一条线性流程
	// 先写者闸门：把运行从 paused 抢成 running 的那一个才继续。
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunPaused, RunCancelled}, RunRunning, runUpdate{WaitReason: strPtr(""), Error: strPtr(""), FinishedAt: strPtr("")})
	if err != nil {
		slog.Warn("workflow: claim handoff failed", "run", run.ID, "err", err)
		return "提交失败，请重试"
	}
	if !ok {
		return "这张交接卡已经提交过了"
	}
	run.Status = RunRunning
	run.WaitReason = ""
	run.Error = ""
	run.FinishedAt = ""
	stopWaitTimeout(run.ID)
	resumeClock(run)
	settleSubmittedCard(sessionID, cardID)

	state := &run.State
	state.ensure()
	idx := newNodeIndex(run.Snapshot)
	e := newEngine(run, runProjectPath(run), run.SessionID)
	e.mu.Lock()
	e.state = state
	e.mu.Unlock()

	// 节点记录：产出 = 交接内容，状态 succeeded。
	var row *RunNode
	if latest, rerr := latestRunNode(run.ID, nodeID, state.Rounds[nodeID]); rerr == nil && latest != nil {
		row = latest
		if _, werr := writeExec(
			`UPDATE workflow_run_nodes SET status = 'succeeded', output = ?, error = '', finished_at = ? WHERE id = ? AND exec_seq = ? AND status = 'paused'`,
			content, now(), row.ID, row.ExecSeq,
		); werr != nil {
			slog.Warn("workflow: mark node handed off failed", "node_row", row.ID, "err", werr)
		}
	}
	state.NodeStatuses[nodeID] = NodeSucceeded
	e.countNode(state, nodeID)

	out := nodeOutcome{Status: NodeSucceeded, Output: content, Routes: filterHandoffRoutes(e.routeLabels(nodeID), routes)}

	// 判定出边（有出边时）；没命中任何出边时 takeEdges 把节点落回 paused 并写原因。
	end, res := false, runResult{}
	if hasOutbound(idx, nodeID) {
		end, res = e.takeEdges(run, state, n, row, out)
	}
	// 之后与调度循环的空转一拍同口径：没有就绪节点时才做级联跳过 → 判结束 →
	// 报卡住（成环等异常）。**就绪判定不能省**：漏了它的话，交接卡提交后下游
	// 一步都不会跑、运行直接判成功——卡片上的「下一步」也因此永远没有会话可点。
	// 有就绪节点时直接落库后交给 StartRun，跳过/收尾由调度自己按 stepIdle 的顺序做。
	if !end && len(e.pickReady(e.view(state), state)) == 0 {
		for e.markSkippable(state) {
			if r, done := e.tryEnd(state); done {
				end, res = true, r
				break
			}
		}
		if !end {
			if r, done := e.tryEnd(state); done {
				end, res = true, r
			} else {
				status, msg := e.stuckOnPending(state)
				end, res = true, runResult{status: status, errMsg: msg}
			}
		}
	}
	if end {
		// 终态 / 暂停：直接落库并广播（与 executeRun 的收尾一致）。
		e.persistProgress(run, state)
		switch res.status {
		case RunSucceeded:
			e.streamRunEnd(run, fmt.Sprintf("运行完成 · %d 个节点执行 · %d 步跳过",
				run.DoneNodes-run.SkippedNodes, run.SkippedNodes))
		case RunPaused:
			reason := res.errMsg
			if reason == "" {
				reason = "已暂停，等你处理"
			}
			e.streamRunEnd(run, "运行已暂停 · "+pauseReasonMessage(reason))
			finishPausedRun(run, res.waitReason, res.errMsg)
			return ""
		default:
			e.streamRunEnd(run, "运行已取消")
		}
		stopWaitTimeout(run.ID)
		finishEngineRun(run, res)
		notifyTaskSettled(run, res)
		return ""
	}
	e.persistProgress(run, state)
	StartRun(run)
	return ""
}

// StopNode 单节点暂停：中断这条节点会话当前那一轮，引擎把这次收尾记成「已暂停
// （你点的）」。别的节点 / 分支不受影响。
func StopNode(runID, nodeID, execID string) error {
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	row, err := findNodeExecRow(runID, nodeID, execID)
	if err != nil {
		return err
	}
	if row == nil || row.SessionID == "" {
		return errRunError("该节点还没有可暂停的会话", nodeID)
	}
	if row.Status != NodeRunning {
		return errRunError("这一步没有在执行中，不用暂停", nodeID)
	}
	service.CancelSession(row.SessionID)
	return nil
}

// ResumeNode 单节点继续：按该节点暂停的原因选续跑短提示词或催卡提示，跑在原来
// 那条会话上（同一运行、同一步）。
//
// 运行已经在跑（别的分支还在执行）时不做：引擎手里有一份内存账本，这里改库会
// 被它覆盖。
func ResumeNode(runID, nodeID, execID string) error {
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	if run.Status.IsTerminal() {
		return &GraphError{Status: 409, Msg: errRunAlreadyFinished}
	}
	row, err := findNodeExecRow(runID, nodeID, execID)
	if err != nil {
		return err
	}
	if row == nil || row.SessionID == "" {
		return errRunError("该节点还没有可继续的会话", nodeID)
	}
	if row.Status != NodePaused {
		return errRunError("这一步不在暂停状态，不能继续", nodeID)
	}
	if run.State.NodeStatuses[nodeID] != NodePaused {
		return errRunError("这一步不在暂停状态，请刷新后再试", nodeID)
	}
	// 运行还在跑（部分暂停：别的分支在跑）：送进调度协程，由引擎把这一步放回
	// pending、下一拍拉起。
	if run.Status == RunRunning {
		if handled, serr := sendRunCommand(run.ID, runCommand{kind: cmdResumeNode, nodeID: nodeID}); handled {
			return serr
		}
		return &GraphError{Status: 409, Msg: "运行还在跑，等它跑完再继续"}
	}
	// 状态刚落到 paused、调度协程还没删登记：这时改库再 startRun 会被空操作挡掉。
	if engineRegistryHas(run.ID) {
		return &GraphError{Status: 409, Msg: errRunStateChanging}
	}
	idx := newNodeIndex(run.Snapshot)
	if _, ok := idx.byID[nodeID]; !ok {
		return errNotFound
	}
	run.State.ensure()
	markResumeForPauseReason(run, nodeID, row.Error)
	run.State.NodeStatuses[nodeID] = NodePending
	// 用户主动点「继续」：累计计时清零，重新给满总时长上限。
	resetClock(run)
	ok, serr := setRunStatusIf(run.ID, []RunStatus{RunPaused, RunCancelled}, RunRunning,
		runUpdate{State: &run.State, WaitReason: strPtr(""), Error: strPtr(""), FinishedAt: strPtr("")})
	if serr != nil {
		return serr
	}
	if !ok {
		return &GraphError{Status: 409, Msg: errRunStatusChanged}
	}
	run.Status = RunRunning
	run.WaitReason = ""
	run.Error = ""
	run.FinishedAt = ""
	stopWaitTimeout(run.ID)
	emitSystem(runProjectPath(run), run.SessionID, fmt.Sprintf("继续「%s」", nodeByName(run.Snapshot, nodeID)))
	startRun(run, true)
	return nil
}

// StartHandoff 「启动交接」：在这条节点会话里固定发一句催卡提示跑一轮。
// 出卡 → 走提交（等价于点交接卡上的「提交到下一步」）；没出卡 → 留在已暂停并
// 写原因（还没写出交接卡 / 交接卡格式不对：…），可以再点。
func StartHandoff(runID, nodeID, execID string) error { //nolint:gocyclo // 一串校验 + 跑一轮 + 按结果分流
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	if run.Status.IsTerminal() {
		return &GraphError{Status: 409, Msg: errRunAlreadyFinished}
	}
	row, err := findNodeExecRow(runID, nodeID, execID)
	if err != nil {
		return err
	}
	if row == nil || row.SessionID == "" {
		return errRunError("该节点还没有可用的会话，无法启动交接", nodeID)
	}
	if row.Status != NodePaused {
		return errRunError("这一步不在暂停状态，不能启动交接", nodeID)
	}
	// 账本（state_json.nodeStatuses）才是「这一步现在停没停」的权威：同一步被后续
	// 轮次跑成功后，早先那条 paused 的执行记录还留在表里（历史行）。只按记录行判
	// 会放行一次注定被 SubmitHandoff 拒绝的催卡轮（白跑一轮、还冲掉原暂停原因）。
	if run.State.NodeStatuses[nodeID] != NodePaused {
		return errRunError("这一步不在暂停状态，不能启动交接", nodeID)
	}
	// 运行还在跑（部分暂停：别的分支在跑）：送进调度协程，引擎按暂停原因选催卡
	// 提示词，把这一步放回 pending 让调度拉起（与单节点继续同一条路）。
	if run.Status == RunRunning {
		if handled, serr := sendRunCommand(run.ID, runCommand{kind: cmdStartHandoff, nodeID: nodeID}); handled {
			return serr
		}
		return &GraphError{Status: 409, Msg: "运行还在跑，等它跑完再启动交接"}
	}
	// 状态刚落到 paused、调度协程还没删登记：这时跑完一轮再提交会被空操作挡掉。
	if engineRegistryHas(run.ID) {
		return &GraphError{Status: 409, Msg: errRunStateChanging}
	}
	backend := backendForAgent(row.AgentID)
	if backend == "" {
		return errRunError("专家不存在："+row.AgentID, nodeID)
	}
	nodeSess := row.SessionID
	timeoutSec := nodeTimeoutSec(run, nodeID)
	claimed, created := service.TryClaimSessionRun(nodeSess)
	if !created {
		return errRunError("节点会话正忙，请稍后再试", nodeID)
	}
	defer service.FinishClaimedSessionRun(claimed, nodeSess)
	ctx, cancel := context.WithTimeout(claimed, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	// 催卡提示：上一轮是「格式不对」时带上具体原因。
	nudge := handoffNudgeText()
	if code, rawDetail := splitReason(row.Error); code == reasonHandoffParse {
		detail := handoffParseDetailText(rawDetail)
		if detail == "" {
			detail = "上一条回复没有交出可用的交接卡"
		}
		nudge = handoffRepairNudgeText(detail)
	}
	fileDir := service.ResolveFileDir(runProjectPath(run))
	modelID, effort, modeID := row.Model, "", ""
	if n := nodeByID(run.Snapshot, nodeID); n != nil {
		modelID, effort, modeID = nodeTurnConfig(nodeSess, *n)
	}
	promptMsgID := emitNodeUser(runProjectPath(run), run.SessionID, nodeSess, nudge)
	var opts []service.ChatRequestOption
	if promptMsgID > 0 {
		opts = append(opts, service.WithCurrentMessageID(promptMsgID))
	}
	req := service.BuildChatRequest(nudge, nodeSess, runProjectPath(run), backend, row.AgentID, modelID, effort, modeID, fileDir, false, opts...)
	service.ApplyNodeResumeOverrides(&req, nodeSess, row.AgentID)
	res := service.RunTurn(service.TurnSpec{
		Ctx:                    ctx,
		Mode:                   service.ModeInteractive,
		ProjectPath:            runProjectPath(run),
		BackendName:            backend,
		SessionID:              nodeSess,
		AgentID:                row.AgentID,
		TimelineSessionID:      run.SessionID,
		PersistSessionID:       nodeSess,
		SpeakerID:              nodeSess,
		SuppressRecommendation: true,
		DrainOnFinalize:        true,
		ChatReq:                req,
		FileDir:                fileDir,
	})
	emitNodeFinalize(run.SessionID, res.MsgID)

	// 按这一轮的结局写节点原因（都是 paused，只是原因不同）。
	failReason := ""
	switch {
	case res.CancelReason != "":
		failReason = reasonStoppedByUser
	case res.Err != "":
		failReason = reasonFromTurnErr(res.Err)
	case !res.ReceivedTerminal || res.AbnormalReason != "":
		failReason = reasonProcessExit
	}
	if failReason == "" {
		h, pf := handoffFromMessageDetailed(nodeSess, res.MsgID)
		switch {
		case h != nil:
			// 出卡了：走与「提交到下一步」同一条路（节点成功、判出边、往下走）。
			if reason := SubmitHandoff(nodeSess, h.CardID); reason != "" {
				// 提交被拒（运行状态已经变了等）：这不是这一轮的暂停原因，不能写进
				// error 列——那会把原来那句暂停原因冲掉，界面就把它当成「为什么
				// 暂停」显示。只留一句系统说明，原暂停原因保持不动。
				emitSystem(runProjectPath(run), run.SessionID, "没能提交交接卡："+reason)
				return nil
			}
			return nil
		case pf != nil:
			failReason = handoffParseReason(pf.Code)
		default:
			failReason = reasonNoHandoff
		}
	}
	if _, werr := writeExec(
		`UPDATE workflow_run_nodes SET error = ? WHERE id = ? AND exec_seq = ?`,
		failReason, row.ID, row.ExecSeq,
	); werr != nil {
		slog.Warn("workflow: update node pause reason failed", "node_row", row.ID, "err", werr)
	}
	return nil
}

// findNodeExecRow 定位节点的一次执行记录：execID 非空按它，否则取该节点最新一次
// 带会话的记录。
func findNodeExecRow(runID, nodeID, execID string) (*RunNode, error) {
	if strings.TrimSpace(execID) != "" {
		return nodeWithSessionByExec(runID, nodeID, strings.TrimSpace(execID))
	}
	return latestNodeWithSession(runID, nodeID)
}

// nodeByName 返回节点名（缺省用 id）。
func nodeByName(g Graph, nodeID string) string {
	if n := nodeByID(g, nodeID); n != nil && n.Name != "" {
		return n.Name
	}
	return nodeID
}

// strPtr 返回字符串指针（runUpdate 用）。
func strPtr(s string) *string { return &s }

// appendManual 记录人工补充（拼进下一轮提示词）。
//
// 落库：写的是 run.State.Manual（state_json），不再是 Run 的内存字段——
// 不落库的话服务一重启就丢，续跑时提示词里就没有了。
func appendManual(run *Run, nodeID, text string) {
	run.State.ensure()
	if prev := run.State.Manual[nodeID]; prev != "" {
		run.State.Manual[nodeID] = prev + "\n\n" + text
		return
	}
	run.State.Manual[nodeID] = text
}

// markResume 标记某节点的下一次启动是「接着说」（短提示词）。
// reason 见 RunState.Resume 的注释。
func markResume(run *Run, nodeID, reason string) {
	run.State.ensure()
	run.State.Resume[nodeID] = reason
}

// nodeByID 从快照找节点。
func nodeByID(g Graph, id string) *Node {
	for i := range g.Nodes {
		if g.Nodes[i].ID == id {
			return &g.Nodes[i]
		}
	}
	return nil
}

// nodeTimeoutSec 返回某节点在这条运行里的单步超时（秒）：节点填了用节点的，
// 没填用流程默认（Graph.DefaultTimeoutSec），再没填 1800。
func nodeTimeoutSec(run *Run, nodeID string) int {
	n := Node{}
	if got := nodeByID(run.Snapshot, nodeID); got != nil {
		n = *got
	}
	return run.Snapshot.effectiveTimeoutSec(n)
}

// modelAvailableForAgent 判断模型能否在该智能体上运行。
//
// 智能体自带的模型列表（agent.Models）是冷启动就能用的口径；ACP 运行时才发现的
// 模型在能力注册表里。两者任一认它即可——注册表没有条目（能力未提取）时只能信
// 智能体自己的列表，不能因此把合法模型判成缺失。
func modelAvailableForAgent(agentID string, agent *model.Agent, modelID string) bool {
	for _, m := range agent.Models {
		if m.ID == modelID {
			return true
		}
	}
	return ai.GetAgentCapabilityRegistry().IsModelAvailable(agentID, modelID)
}

// checkGraphConfig 校验「运行前」的配置缺失（规格 8.7）。
func checkGraphConfig(g Graph) []Issue {
	var issues []Issue
	add := func(nodeID, format string, args ...any) {
		issues = append(issues, Issue{NodeID: nodeID, Kind: IssueKindConfig, Message: fmt.Sprintf(format, args...)})
	}
	for _, n := range g.Nodes {
		// 节点一律写「名称（id）」：用户认名称，排查认 id。
		self := nodeRef(g, n.ID)
		switch n.Type {
		case NodeTypeAgent:
			if strings.TrimSpace(n.AgentID) == "" {
				add(n.ID, "节点%s还没有选择专家", self)
			}
			if strings.TrimSpace(n.Prompt) == "" {
				add(n.ID, "节点%s的提示词是空的", self)
			}
			if agent := model.GetAgent(n.AgentID); n.AgentID != "" && model.AgentSetLoaded() && agent == nil {
				add(n.ID, "节点%s选的专家不存在：%s", self, n.AgentID)
			} else if agent != nil && n.Model != "" && !modelAvailableForAgent(n.AgentID, agent, n.Model) {
				add(n.ID, "节点%s选的模型不在该专家的可用列表里：%s", self, n.Model)
			}
		default:
			// 老图里可能还留着已删除的节点类型（如 script）：运行前就拦住，
			// 给一句可读的原因，别让它跑到执行时才报「专家不存在：」。
			add(n.ID, "节点%s的节点类型未知：%q", self, n.Type)
		}
	}
	return issues
}

// checkWorkflow 是「这条流程能不能运行」的唯一判定：结构 + 配置缺失 + 变量引用。
//
// 保存不再拦这些问题（半成品也能存），所有入口都以这份清单为准：列表/详情的
// issues、GET /{id}/check、CreateRun（手动运行与定时触发）。
func checkWorkflow(g Graph) []Issue {
	issues := validateGraph(g)
	for i := range issues {
		if issues[i].Kind == "" {
			issues[i].Kind = IssueKindStructure
		}
	}
	issues = append(issues, checkGraphConfig(g)...)
	issues = append(issues, checkGraphVariables(g)...)
	return issues
}

// WorkflowUnrunnableReason 报告一条流程当前能不能运行：空串 = 能跑，非空是
// 第一条待处理问题（给用户看）。定时任务绑定流程前靠它拒绝半成品。
func WorkflowUnrunnableReason(workflowID string) string {
	if !dbReady() {
		return ""
	}
	wf, err := getWorkflow(workflowID)
	if err != nil || wf == nil {
		return ""
	}
	if issues := checkWorkflow(wf.Graph); len(issues) > 0 {
		return issues[0].Message
	}
	return ""
}
