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

// service.go 是本插件的全局入口：创建运行、取消、继续、重试、回答、确认。
//
// 运行态只有一份（三张表），这里只持有「正在跑的调度协程」的内存句柄——
// 用来取消与避免同一运行被调度两次；重启后内存句柄为空，运行按 interrupted
// 处理，等人工继续（规格 9.6）。

// engineRegistry 持有正在跑的调度协程。
var engineRegistry = struct {
	sync.Mutex
	runs map[string]*runHandle
}{runs: map[string]*runHandle{}}

// runHandle 是一次运行的内存句柄。
type runHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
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

// PrepareStartup 在服务启动时调用：把 running 的运行标 interrupted。
//
// 规格 9.6：进程重启时 running 的运行标 interrupted，不自动续跑。启动恢复
// 只扫 chat / group，workflow / workflow_node 天然被跳过。
func PrepareStartup() {
	startupOnce.Do(func() {
		n, err := markRunningRunsInterrupted()
		if err != nil {
			slog.Warn("workflow: mark interrupted runs failed", "err", err)
		}
		if n > 0 {
			slog.Info("workflow: marked runs interrupted after restart", "count", n)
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

	// 运行前校验：结构 + 配置缺失。
	if issues := checkGraphConfig(wf.Graph); len(issues) > 0 {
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
		Status:       RunPending,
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
	h := &runHandle{cancel: cancel, done: make(chan struct{})}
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
		ok, err := setRunStatusIf(run.ID, []RunStatus{RunPending, RunInterrupted, RunWaitingInput, RunRunning}, running, runUpdate{})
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
		executeRun(ctx, run)
	}()
}

// StartRunWithInput 给一条还在「待开始」的运行填上本次输入并启动调度。
//
// 手动运行现在建出来先停在 pending：初始输入（节点里 {{input}} 的来源）改在
// 运行会话里填——从画布点「运行」还是从新建会话里选流程，都落到同一个输入
// 入口。填完（或明确点「不填，直接开始」传空串）才真正开始跑。定时触发的
// 运行不走这里（创建时就带着任务提示词直接 StartRun）。
func StartRunWithInput(runID, input string) error {
	run, err := getRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotFound
	}
	if run.Status != RunPending {
		return &GraphError{Status: 409, Msg: "run already started"}
	}
	if strings.TrimSpace(input) != "" {
		in := strings.TrimSpace(input)
		if err := updateRun(run.ID, runUpdate{Input: &in}); err != nil {
			return err
		}
		run.Input = in
	}
	StartRun(run)
	return nil
}

// leaveWait 在运行重新进入调度前清掉等待锚点（active 计时从这一刻续上）。
func resumeClock(run *Run) {
	leaveWait(&run.State, clockNow())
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
func executeRun(ctx context.Context, run *Run) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	projectPath := runProjectPath(run)
	e := newEngine(run, projectPath, run.SessionID)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()

	res := e.drive(ctx, run)

	// 暂停：取消前先把运行状态置成 paused；取消则落 cancelled。
	paused := false
	if ctx.Err() != nil {
		if latest, _ := getRun(run.ID); latest != nil && latest.Status == RunPaused {
			paused = true
			res = runResult{status: RunPaused}
		} else if !res.status.IsTerminal() {
			res = runResult{status: RunCancelled}
		}
	}
	if paused {
		// 在跑节点回到 pending，等「继续」时重新执行；被取消的旧结果不写失败。
		for _, id := range e.abortedNodes {
			run.State.NodeStatuses[id] = NodePending
		}
		for id, st := range run.State.NodeStatuses {
			if st == NodeRunning || st == NodeWaitingInput {
				run.State.NodeStatuses[id] = NodePending
			}
		}
		resetRunningNodesPending(run.ID)
		run.Status = RunPaused
		e.persistProgress(run, &run.State)
		e.streamRunEnd(run, "运行已暂停")
		return
	}
	if ctx.Err() != nil {
		// 取消：被中止的在跑节点按失败落账（与原先逐节点写回的结果一致）。
		for _, id := range e.abortedNodes {
			run.State.NodeStatuses[id] = NodeFailed
		}
		// 账本里还留着 waiting_input 的节点也要收尾（见 failOpenNodesInState）。
		failOpenNodesInState(&run.State)
		markRunningNodesFailed(run.ID, reasonCancelled)
	}

	e.persistProgress(run, &run.State)
	switch res.status {
	case RunCancelled:
		e.streamRunEnd(run, "运行已取消")
	case RunFailed:
		msg := res.errMsg
		if msg == "" {
			msg = "运行失败"
		}
		e.streamRunEnd(run, "运行失败 · "+msg)
		res.errMsg = msg
	case RunSucceeded:
		e.streamRunEnd(run, fmt.Sprintf("运行完成 · %d 个节点执行 · %d 步跳过",
			run.DoneNodes-run.SkippedNodes, run.SkippedNodes))
	case RunWaitingInput:
		// 等待态不结束；状态由 AnswerQuestion / SubmitHandoff 推进。
		reason := "等你回答"
		e.streamRunEnd(run, reason+" · "+run.CurrentNode)
		finishWaitingRun(run, res.status, reason)
		return
	}
	stopWaitTimeout(run.ID)
	finishEngineRun(run, res)
	notifyTaskSettled(run, res)
}

// finishWaitingRun 把运行落成等待态（不算终态、不发 done）。
func finishWaitingRun(run *Run, status RunStatus, reason string) {
	up := runUpdate{Status: &status, WaitReason: &reason, State: &run.State}
	if err := updateRun(run.ID, up); err != nil {
		slog.Warn("workflow: mark waiting failed", "run", run.ID, "err", err)
	}
	run.Status = status
	run.WaitReason = reason
	scheduleWaitTimeout(run)
}

// notifyTaskSettled 定时运行时回写执行记录（规格 7.4）。
func notifyTaskSettled(run *Run, res runResult) {
	if run.Trigger != TriggerCron {
		return
	}
	status := "completed"
	if res.status == RunFailed {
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
	if run.Status == RunWaitingInput || run.Status == RunPaused {
		// 等待/暂停态没有调度协程：直接落 cancelled 并发一次 done；同时取消可能
		// 正在进行的节点追问。
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		// 账本里还没收尾的节点一并标 failed：不然账本仍留着 waiting_input，
		// SubmitHandoff 的 waitingNodeID 认它为「运行停在别的节点」，之后在这条
		// 运行的任何节点会话点交接卡都会被永久拒绝。
		ok, setErr := setRunStatusIf(run.ID, []RunStatus{RunWaitingInput, RunInterrupted, RunPending, RunPaused}, RunCancelled,
			runUpdate{State: stateWithOpenNodesFailed(&run.State)})
		if setErr != nil {
			return setErr
		}
		if ok {
			markRunningNodesFailed(run.ID, reasonCancelled)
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
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunPending, RunRunning, RunInterrupted, RunPaused}, RunCancelled,
		runUpdate{State: stateWithOpenNodesFailed(&run.State)})
	if err != nil {
		return err
	}
	if ok {
		markRunningNodesFailed(run.ID, reasonCancelled)
		emitSystem(runProjectPath(run), run.SessionID, "运行已取消")
		emitRunDone(run.SessionID)
		notifyTaskSettled(run, runResult{status: RunCancelled})
	}
	return nil
}

// stateWithOpenNodesFailed 返回一份「还没收尾的节点标成 failed」的账本副本
// （nil 输入返回 nil；不改调用方手里那份）。
func stateWithOpenNodesFailed(state *RunState) *RunState {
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
	if !failOpenNodesInState(&cp) {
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

// PauseRun 暂停一次运行：停调度、取消在跑节点会话，节点回 pending，可再继续。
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
	// 等待态 / 还没起调度：直接改状态即可（等待态保留等待节点，继续时回到等待）。
	if run.Status != RunRunning {
		if run.Status == RunWaitingInput {
			stopWaitTimeout(run.ID)
		}
		var ok bool
		ok, err = setRunStatusIf(run.ID, []RunStatus{RunPending, RunWaitingInput, RunInterrupted}, RunPaused, runUpdate{})
		if err != nil {
			return err
		}
		if ok {
			emitSystem(runProjectPath(run), run.SessionID, "运行已暂停")
		}
		return nil
	}
	// 先落 paused，再取消调度：executeRun 据此把结局判成暂停而不是取消。
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunRunning}, RunPaused, runUpdate{})
	if err != nil {
		return err
	}
	if !ok {
		return &GraphError{Status: 409, Msg: "run status changed"}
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
	// 没有调度协程（例如刚重启）：直接复位在跑节点。
	resetRunningNodesPending(run.ID)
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
// 永远停在 waiting_input 之类的非终态，画布「有未结束运行就只读」的判断
// 永远成立，那个流程从此编不了。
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
	backend := backendForAgent(row.AgentID)
	if backend == "" {
		return errRunError("专家不存在："+row.AgentID, nodeID)
	}
	nodeSess := row.SessionID
	timeoutSec := DefaultTimeoutSec
	if n := nodeByID(run.Snapshot, nodeID); n != nil && n.TimeoutSec > 0 {
		timeoutSec = n.TimeoutSec
	}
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

// ResumeRun 继续一次中断/等待中的运行（规格 9.6）。
//
// 只重跑还没有结论的节点（pending / interrupted / running）；已成功的复用产出；
// 边计数与返工计数保留。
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
	// 从等待态暂停的运行：继续时回到原来的等待态，而不是把等待节点当跳过。
	if run.Status == RunPaused {
		waitingInput := false
		for _, id := range newNodeIndex(run.Snapshot).nodeID {
			if run.State.NodeStatuses[id] == NodeWaitingInput {
				waitingInput = true
			}
		}
		if waitingInput {
			target := RunWaitingInput
			reason := "等你回答"
			if _, err := setRunStatusIf(run.ID, []RunStatus{RunPaused}, target, runUpdate{WaitReason: &reason, State: &run.State}); err != nil {
				return nil, err
			}
			run.Status = target
			run.WaitReason = reason
			emitSystem(runProjectPath(run), run.SessionID, "运行已继续")
			scheduleWaitTimeout(run)
			return run, nil
		}
	}
	// 把没跑完的节点回 pending（已成功 / 已跳过 / 已失败 / 正等用户回答的保留）。
	// 这些节点续原会话，走短提示词。
	//
	// 判据是「还没有结论、也不在等人」：pending、重启中断的 interrupted、账本里
	// 还写着 running（节点执行到一半进程被重启）以及空值都算。以前按白名单列举，
	// 漏了 NodeRunning —— 重启后点「继续」时账本里节点仍是 running，就绪判定
	// （只认 pending）找不到任何就绪节点，整条运行会被判成「调度卡住：没有任何
	// 节点可以推进」。
	var reset []string
	for _, id := range newNodeIndex(run.Snapshot).nodeID {
		switch run.State.NodeStatuses[id] {
		case NodeSucceeded, NodeSkipped, NodeFailed, NodeWaitingInput:
			// 已有结论（或正等用户回答）：不动它。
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
	if _, err := resetNodesPendingByIteration(run.ID, targets); err != nil {
		slog.Warn("workflow: reset nodes failed", "run", run.ID, "err", err)
	}
	// 暂停态先自己抢成 running 再交给 startRun：StartRun 的源状态闸门不再收
	// RunPaused（「暂停中不该被普通启动拉起」），继续走的是这里这条显式路径。
	// 状态与账本一次写掉：整批恢复只有一条 workflow_run_update。
	if run.Status == RunPaused {
		ok, serr := setRunStatusIf(run.ID, []RunStatus{RunPaused}, RunRunning, runUpdate{State: &run.State})
		if serr != nil {
			return nil, serr
		}
		if !ok {
			return nil, &GraphError{Status: 409, Msg: "run status changed"}
		}
		run.Status = RunRunning
		startRun(run, true)
		return run, nil
	}
	if err := updateRun(run.ID, runUpdate{State: &run.State}); err != nil {
		return nil, err
	}
	StartRun(run)
	return run, nil
}

// AnswerQuestion 回答节点的提问（规格 9.5），也是「不点交接卡、在会话里接着聊」
// 走的路：节点回到 pending 再跑一轮（同一条会话、短提示词），AI 改完再出一张
// 交接卡。reason 按节点这一轮有没有交出交接卡区分（"chat" / "answer"）。
func AnswerQuestion(runID, nodeID, answer string) (*Run, error) {
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if run.Status != RunWaitingInput {
		return nil, &GraphError{Status: 409, Msg: "run is not waiting for an answer"}
	}
	if run.State.NodeStatuses[nodeID] != NodeWaitingInput {
		return nil, errRunError("node is not waiting for an answer", nodeID)
	}
	if strings.TrimSpace(answer) == "" {
		return nil, &GraphError{Status: 400, Msg: "answer is empty"}
	}
	if row, _ := latestNodeWithSession(runID, nodeID); row != nil && row.SessionID != "" {
		emitNodeUser(runProjectPath(run), run.SessionID, row.SessionID, answer)
	} else {
		emitUser(runProjectPath(run), run.SessionID, answer)
	}
	// 把节点当前轮标记回 pending，人工补充进下一轮提示词；下一轮用短提示词续原会话。
	// 节点这一轮交出过交接卡 → 用户是在对交接内容提意见（"chat"）；否则是回答提问。
	reason := "answer"
	if row, _ := latestNodeWithSession(runID, nodeID); row != nil && row.MessageID > 0 && row.SessionID != "" {
		if handoffFromMessage(row.SessionID, row.MessageID) != nil {
			reason = "chat"
		}
	}
	appendManual(run, nodeID, answer)
	markResume(run, nodeID, reason)
	run.State.NodeStatuses[nodeID] = NodePending
	run.State.ensure()
	if err := updateRun(run.ID, runUpdate{State: &run.State}); err != nil {
		return nil, err
	}
	StartRun(run)
	return run, nil
}

// RetryHandoff 重新生成一张交接卡：只在交互式运行因「交接卡解析失败」失败时用。
//
// 复用失败那一步的节点会话，发一条短提示让模型只基于已有结果补交合法交接卡
// （不重跑任务、不重复工具步骤）。新的一轮执行记一条新记录；成功后按正常出边
// 往下走，仍失败就保持失败状态并显示新的原因。
func RetryHandoff(runID, nodeID, execID string) (*Run, error) { //nolint:gocyclo,gocognit // 一串校验 + 条件抢运行，拆开会打断先后顺序
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if engineRegistryHas(run.ID) || run.Status == RunRunning {
		return nil, &GraphError{Status: 409, Msg: "运行还在跑，等它跑完再重试"}
	}
	if run.Status != RunFailed {
		return nil, &GraphError{Status: 409, Msg: "只有失败的运行才能重新生成交接卡"}
	}
	if run.Unattended {
		return nil, &GraphError{Status: 409, Msg: "无人值守运行会自动重试交接卡，不支持手动重新生成"}
	}
	var row *RunNode
	if strings.TrimSpace(execID) != "" {
		row, err = nodeWithSessionByExec(runID, nodeID, strings.TrimSpace(execID))
	} else {
		row, err = latestNodeWithSession(runID, nodeID)
	}
	if err != nil {
		return nil, err
	}
	if row == nil || row.SessionID == "" {
		return nil, errRunError("该节点还没有可用的会话，无法重新生成交接卡", nodeID)
	}
	if latest, lerr := latestNodeWithSession(runID, nodeID); lerr == nil && latest != nil && latest.ID != row.ID {
		return nil, errRunError("只能对最新一次失败重新生成交接卡", nodeID)
	}
	if !nodeSessionAlive(row.SessionID) ||
		(store.GetExternalSessionID(row.SessionID) == "" && !builtinSessionCanResume(row.SessionID)) {
		// 会话不可续时引擎会退回完整任务书重跑整步，可能重复有副作用的工具步骤；
		// 这里直接拒绝，让用户重新运行这一步。
		return nil, errRunError("节点会话已不可续，无法只补交交接卡，请重新运行这一步", nodeID)
	}
	if row.Status != NodeFailed || row.FailureKind != FailureKindHandoffParse {
		return nil, errRunError("这一步不是交接卡解析失败，不能重新生成交接卡", nodeID)
	}
	n := nodeByID(run.Snapshot, nodeID)
	if n == nil {
		return nil, errNotFound
	}
	run.State.ensure()
	if run.State.NodeStatuses[nodeID] != NodeFailed {
		return nil, errRunError("这一步已经不在失败状态，请刷新后再试", nodeID)
	}

	handoffMu.Lock()
	defer handoffMu.Unlock()

	// 失败原因写进短提示词（去掉统一前缀，只留具体原因）。
	detail := strings.TrimPrefix(row.Error, "交接卡解析失败：")
	if strings.TrimSpace(detail) == "" {
		detail = "上一条回复没有交出可用的交接卡"
	}
	state := &run.State
	state.NodeStatuses[nodeID] = NodePending
	idx := newNodeIndex(run.Snapshot)
	for _, edge := range idx.out[nodeID] {
		delete(state.Verdicts, edge.ID)
	}
	// 覆盖写入：Manual 之前可能留着用户回答 / 上游变化说明，不能当成解析原因。
	state.Manual[nodeID] = detail
	markResume(run, nodeID, resumeReasonHandoffRepair)

	// 下游若已经跑过（成功 / 失败）或被跳过，这一步重新交出交接卡后要让它们
	// 重新执行一遍，拿到新的上游产出；清掉它们的出边判定，并标进这一波重跑。
	state.RerunWave = map[string]bool{nodeID: true}
	seen := map[string]bool{}
	frontier := make([]string, 0, len(idx.out[nodeID]))
	for _, edge := range idx.out[nodeID] {
		if !idx.isCycleEdge(edge) {
			frontier = append(frontier, edge.To)
		}
	}
	for len(frontier) > 0 {
		id := frontier[0]
		frontier = frontier[1:]
		if seen[id] || id == nodeID {
			continue
		}
		seen[id] = true
		state.RerunWave[id] = true
		state.NodeStatuses[id] = NodePending
		for _, edge := range idx.out[id] {
			delete(state.Verdicts, edge.ID)
		}
		state.Rerun[id] = true
		delete(state.Resume, id)
		delete(state.Manual, id)
		for _, edge := range idx.out[id] {
			if !idx.isCycleEdge(edge) {
				frontier = append(frontier, edge.To)
			}
		}
	}

	// 运行从失败拉回运行中（状态条件更新当闸门）：抢不到说明状态已被别人改走。
	ok, serr := setRunStatusIf(run.ID, []RunStatus{RunFailed}, RunRunning,
		runUpdate{Error: strPtr(""), FinishedAt: strPtr(""), WaitReason: strPtr(""), State: state})
	if serr != nil {
		slog.Warn("workflow: revive run for handoff retry failed", "run", run.ID, "err", serr)
		return nil, &GraphError{Status: 500, Msg: "重新生成交接卡失败，请重试"}
	}
	if !ok {
		return nil, &GraphError{Status: 409, Msg: "运行状态变了，请刷新后再试"}
	}
	run.Status = RunRunning
	run.Error = ""
	run.FinishedAt = ""
	run.WaitReason = ""
	stopWaitTimeout(run.ID)
	resumeClock(run)
	emitSystem(runProjectPath(run), run.SessionID, fmt.Sprintf("重新生成「%s」的交接卡", n.Name))
	StartRun(run)
	return run, nil
}

// SubmitHandoff 处理交接卡上的「提交到下一步」。
//
// 两种情形：
//   - 这条运行正停在这一步（节点与运行都是 waiting_input）→ 这一步成功，产出 = 卡里
//     的交接内容、走向 = 卡里的 routes，按出边往下走（原有行为）；
//   - 没停在这一步（这一步早已成功，运行已往下走 / 跑完 / 失败）→ **从这一步重跑**：
//     这一步记成新的一轮（旧记录原样保留），被新走向走通的下游全部回成待执行、
//     轮次 +1，重跑沿用它们各自原来的会话（发一句「上游的交接内容变了」的短提示词）。
//     运行状态拉回运行中（已跑完的也复活），跑完再落终态。
//
// 旧交接卡仍可点（用户口径）：同一条节点会话里的任意一张 handoff 卡都能提交，
// 点哪张取哪张；先提交的那张生效。
//
// 顺序是**先抢运行、再结算卡片**：抢不到（别人先提交、运行还在跑、正停在别的
// 节点）就回拒绝原因、卡片保持可点；抢到之后结算与账本改完，任何一步失败都
// 不会再留下「卡已提交、运行没动」的半成品（见 handoffMu）。
//
// 返回空串表示接受；非空串是拒绝原因（给用户看，调用方回 409 且不落结算行）。
func SubmitHandoff(sessionID, cardID string) string { //nolint:gocyclo // 一串顺序拒绝理由 + 两条提交分支，拆开会打断先抢后结算的顺序
	// 串行化：同一个进程里两次提交（两个标签页 / 双击 / 两个节点会话）不能同时
	// 读同一份 run.State 再各自写回去——后写的会把先写的那次重跑重置覆盖掉。
	handoffMu.Lock()
	defer handoffMu.Unlock()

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

	// 运行还在跑（调度协程活着）：不能抢同一份账本。
	if engineRegistryHas(run.ID) || run.Status == RunRunning {
		return "运行还在跑，等它跑完再提交"
	}
	// 运行里有节点停在「等你回答」：只有那一步自己的卡能提交；停在别的节点、
	// 或暂停/中断时留下的等待节点，都等它跑完再说，别把两条线搅在一起。
	if waitingNode := waitingNodeID(run); waitingNode != "" && (waitingNode != loc.nodeID || run.Status != RunWaitingInput) {
		return "运行正停在别的节点，等它跑完再提交"
	}
	if run.Status == RunPaused {
		return "运行已暂停，先点「继续」再提交"
	}

	waiting := run.Status == RunWaitingInput && run.State.NodeStatuses[loc.nodeID] == NodeWaitingInput
	if waiting {
		return submitHandoffWhileWaiting(run, loc.nodeID, *n, content, routes, sessionID, cardID)
	}
	// 从这一步重跑：先判清楚走向（一条都没命中就拒绝，别把运行拉到一半又失败）。
	taken, gerr := evaluateEdges(idx, loc.nodeID, edgeSignal{
		success: true,
		routes:  filterHandoffRoutes(routeLabelsFor(idx, loc.nodeID), routes),
	})
	if gerr != nil {
		return gerr.Msg
	}
	// 走通的边里有回边且已经到上限：这一步重跑会立刻把运行判失败，拒绝更稳。
	for _, edge := range taken {
		if idx.isBackEdge(edge) && run.State.EdgeCounts[edge.ID] >= edge.MaxLoops {
			return fmt.Sprintf("这条线（%s）的循环次数已到上限，改不了走向了", edgeLabel(edge))
		}
	}
	return submitHandoffRerun(run, loc.nodeID, *n, content, taken, sessionID, cardID)
}

// handoffMu 串行化 SubmitHandoff（先抢运行、再结算卡片的那一段）。
var handoffMu sync.Mutex

// waitingNodeID 返回运行里停在「等你回答」的节点 id（没有就空串）。
func waitingNodeID(run *Run) string {
	for _, id := range newNodeIndex(run.Snapshot).nodeID {
		if run.State.NodeStatuses[id] == NodeWaitingInput {
			return id
		}
	}
	return ""
}

// edgeLabel 是一条边给人看的名字：边上写的 label，没有就用边 id。
func edgeLabel(edge *Edge) string {
	if edge.Label != "" {
		return edge.Label
	}
	return edge.ID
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
// 抢到运行（waiting_input→running 的 setRunStatusIf 成功，或 rerun 的串行化闸门）。
func settleSubmittedCard(sessionID, cardID string) {
	answers := []model.CardAnswer{{ID: handoffSubmitAnswer, Selected: []string{handoffSubmitAnswer}}}
	if _, err := cardsettle.SettleCardAnswer(sessionID, cardID, cardkit.TagHandoff, "交接", answers, "settled"); err != nil {
		slog.Warn("workflow: settle handoff card failed", "session", sessionID, "card", cardID, "err", err)
		return
	}
	cardsettle.BroadcastCardUpdate(sessionID, cardID, cardkit.TagHandoff, "交接", "settled", answers)
}

// submitHandoffWhileWaiting 是「运行正停在这一步」的提交：这一步成功、判定出边。
//
// 先写者闸门是 setRunStatusIf(waiting_input → running)：抢到的那一次才继续。
func submitHandoffWhileWaiting(run *Run, nodeID string, n Node, content string, routes []string, sessionID, cardID string) string { //nolint:gocyclo // 先写者闸门 + 逐条出边判定 + 落库广播，是一条线性流程
	// 先写者闸门：把运行从 waiting_input 抢成 running 的那一个才继续。
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunWaitingInput}, RunRunning, runUpdate{WaitReason: strPtr("")})
	if err != nil {
		slog.Warn("workflow: claim handoff failed", "run", run.ID, "err", err)
		return "提交失败，请重试"
	}
	if !ok {
		return "这张交接卡已经提交过了"
	}
	run.Status = RunRunning
	run.WaitReason = ""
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
			`UPDATE workflow_run_nodes SET status = 'succeeded', output = ?, error = '', finished_at = ? WHERE id = ? AND exec_seq = ? AND status = 'waiting_input'`,
			content, now(), row.ID, row.ExecSeq,
		); werr != nil {
			slog.Warn("workflow: mark node handed off failed", "node_row", row.ID, "err", werr)
		}
	}
	state.NodeStatuses[nodeID] = NodeSucceeded
	e.countNode(state, nodeID)

	out := nodeOutcome{Status: NodeSucceeded, Output: content, Routes: filterHandoffRoutes(e.routeLabels(nodeID), routes)}

	// 判定出边（有出边时）或直接判结束（终点节点）；没命中任何出边时 takeEdges
	// 内部把节点改判失败，之后再看整条运行是否该结束。
	end, res := false, runResult{}
	if hasOutbound(idx, nodeID) {
		end, res = e.takeEdges(run, state, n, row, out)
	}
	// 之后与调度循环的空转一拍同口径：没有就绪节点时才做级联跳过 → 判结束 →
	// 报卡住（上游失败后剩下 pending 的节点永远就绪不了）。**就绪判定不能省**：
	// stuckOnPending 会把所有 pending 节点无条件标成 skipped，漏了它的话，交接卡
	// 提交后下游一步都不会跑、运行直接判成功——卡片上的「下一步」也因此永远没有
	// 会话可点。有就绪节点时直接落库后交给 StartRun，跳过/收尾由调度自己按
	// stepIdle 的顺序做。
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
		// 终态（循环超限 / 没有命中出边且没有别的分支完成等）：直接落库并广播
		// （与 executeRun 的收尾一致：先写一行系统小结，再落终态）。
		e.persistProgress(run, state)
		switch res.status {
		case RunFailed:
			msg := res.errMsg
			if msg == "" {
				msg = "运行失败"
			}
			e.streamRunEnd(run, "运行失败 · "+msg)
			res.errMsg = msg
		case RunSucceeded:
			e.streamRunEnd(run, fmt.Sprintf("运行完成 · %d 个节点执行 · %d 步跳过",
				run.DoneNodes-run.SkippedNodes, run.SkippedNodes))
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

// submitHandoffRerun 是「从这一步重跑」的提交（运行已不在等这一步）。
//
// 调用方已持有 handoffMu（同进程内串行）并确认运行不在跑、不在别的节点等待；
// 这里先把运行改回 running 当作闸门，抢不到（状态已被别人改走）就拒绝，抢到才
// 结算卡片、写节点行与账本。
func submitHandoffRerun(run *Run, nodeID string, n Node, content string, taken []*Edge, sessionID, cardID string) string { //nolint:gocyclo // 重跑一串副作用（重置、结算、落账、广播），拆开看不出先后顺序
	// 运行状态拉回运行中（已跑完 / 失败 / 取消的也能复活）。源状态把 running
	// 排除在外：同时有别人启动了调度，这次就抢不到。
	ok, err := setRunStatusIf(run.ID,
		[]RunStatus{RunSucceeded, RunFailed, RunCancelled, RunInterrupted},
		RunRunning, runUpdate{Error: strPtr(""), FinishedAt: strPtr(""), WaitReason: strPtr("")})
	if err != nil {
		slog.Warn("workflow: revive run for rerun failed", "run", run.ID, "err", err)
		return "提交失败，请重试"
	}
	if !ok {
		return "运行状态变了，请刷新后再试"
	}
	run.Status = RunRunning
	run.Error = ""
	run.FinishedAt = ""
	run.WaitReason = ""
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

	// 这一步记成新的一轮：旧记录原样保留，新插入一条（轮次 +1，产出 = 新交接内容，
	// origin = "rerun" 让时间线认出这是重跑的起点）。
	newIter := state.Rounds[nodeID] + 1
	state.Rounds[nodeID] = newIter
	state.NodeStatuses[nodeID] = NodeSucceeded
	row := &RunNode{
		RunID:      run.ID,
		NodeID:     nodeID,
		NodeName:   n.Name,
		NodeType:   string(n.Type),
		AgentID:    n.AgentID,
		Model:      n.Model,
		Iteration:  newIter,
		Status:     NodeSucceeded,
		Output:     content,
		StartedAt:  now(),
		FinishedAt: now(),
		Origin:     nodeOriginRerun,
	}
	if prev, perr := latestNodeWithSession(run.ID, nodeID); perr == nil && prev != nil {
		row.SessionID = prev.SessionID
		row.Attempt = prev.Attempt
		// MessageID 留 0：新一轮的交接内容来自用户刚点的这张卡，不是上一轮那条
		// 助手消息（AnswerQuestion 靠 MessageID 认「这一步交出过交接卡」）。
	}
	if err := insertRunNode(row); err != nil {
		// 已经结算了卡片、也把运行拉回了 running：这一步失败只能把运行落回失败，
		// 别留一条没人驱动的僵尸 running（否则只能手动取消）。
		slog.Warn("workflow: insert rerun node row failed", "run", run.ID, "node", nodeID, "err", err)
		res := runResult{status: RunFailed, errMsg: "从这一步重跑失败：写节点记录失败"}
		finishEngineRun(run, res)
		notifyTaskSettled(run, res)
		return ""
	}
	e.countNode(state, nodeID)
	e.sys(run, fmt.Sprintf("从「%s」重新往下跑", n.Name))

	// 走通的边：这一步上一轮的出边判定先全清掉（没走到的不能留着 true），再记
	// 这一次走通的（回边按循环机制处理；超限已在调用方拦下）。
	for _, edge := range idx.out[nodeID] {
		delete(state.Verdicts, edge.ID)
	}
	for _, edge := range taken {
		if err := e.takeEdge(run, state, n, edge); err != nil {
			slog.Warn("workflow: rerun take edge failed", "run", run.ID, "edge", edge.ID, "err", err)
		}
	}
	// 走通的前行边的下游（递归到终点）全部回成待执行、轮次 +1；沿用原来的会话。
	seen := map[string]bool{}
	var frontier []string
	for _, edge := range taken {
		// 环里的边不往下游展开（走一圈回来的是上游，不是「被重跑的下游」）。
		if !idx.isCycleEdge(edge) {
			frontier = append(frontier, edge.To)
		}
	}
	var downstream []string
	for len(frontier) > 0 {
		id := frontier[0]
		frontier = frontier[1:]
		if seen[id] || id == nodeID {
			continue
		}
		seen[id] = true
		downstream = append(downstream, id)
		for _, edge := range idx.out[id] {
			if idx.isCycleEdge(edge) {
				continue
			}
			frontier = append(frontier, edge.To)
		}
	}
	// 这一波重跑涉及的全部节点：起点 + 被重置的下游。Rerun 节点的就绪判定只看
	// 来自这一波的入边（见 rerunReady）。
	state.RerunWave = map[string]bool{nodeID: true}
	for _, id := range downstream {
		state.RerunWave[id] = true
		state.Rounds[id]++
		state.NodeStatuses[id] = NodePending
		// 这一轮重新判：它的出边判定清掉。
		for _, edge := range idx.out[id] {
			delete(state.Verdicts, edge.ID)
		}
		// 轮次 > 0 时引擎只等回边，重跑走的是前行边：打上重跑标记。
		state.Rerun[id] = true
		// 下游沿用原来的会话：短提示词「上游的交接内容变了」。
		appendManual(run, id, rerunNote(n.Name, content))
		markResume(run, id, "rerun")
	}

	if err := updateRun(run.ID, runUpdate{State: state}); err != nil {
		slog.Warn("workflow: persist rerun state failed", "run", run.ID, "err", err)
		res := runResult{status: RunFailed, errMsg: "从这一步重跑失败：保存运行状态失败"}
		finishEngineRun(run, res)
		notifyTaskSettled(run, res)
		return ""
	}
	e.persistProgress(run, state)
	StartRun(run)
	return ""
}

// nodeOriginRerun 是 workflow_run_nodes.origin 的取值：用户点交接卡「从节点
// 重跑」时引擎手工补的那一行（时间线靠它认出重跑的起点）。
const nodeOriginRerun = "rerun"

// rerunNote 是重跑下游时附进它短提示词的「上游变了」说明。
func rerunNote(upstreamName, content string) string {
	return fmt.Sprintf("上游「%s」的交接内容（最新）：\n%s", upstreamName, clipText(content, maxRerunNoteChars))
}

// maxRerunNoteChars 是重跑说明里上游交接内容的字数上限。
const maxRerunNoteChars = 4000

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
	for _, n := range g.Nodes {
		switch n.Type {
		case NodeTypeAgent:
			if strings.TrimSpace(n.AgentID) == "" {
				issues = append(issues, Issue{NodeID: n.ID, Message: fmt.Sprintf("节点「%s」还没有选择专家", n.Name)})
			}
			if strings.TrimSpace(n.Prompt) == "" {
				issues = append(issues, Issue{NodeID: n.ID, Message: fmt.Sprintf("节点「%s」的提示词是空的", n.Name)})
			}
			if agent := model.GetAgent(n.AgentID); n.AgentID != "" && model.AgentSetLoaded() && agent == nil {
				issues = append(issues, Issue{NodeID: n.ID, Message: "专家不存在：" + n.AgentID})
			} else if agent != nil && n.Model != "" && !modelAvailableForAgent(n.AgentID, agent, n.Model) {
				issues = append(issues, Issue{NodeID: n.ID, Message: "模型不在该专家的可用列表里：" + n.Model})
			}
		default:
			// 老图里可能还留着已删除的节点类型（如 script）：运行前就拦住，
			// 给一句可读的原因，别让它跑到执行时才报「专家不存在：」。
			issues = append(issues, Issue{NodeID: n.ID, Message: fmt.Sprintf("未知的节点类型：%q", n.Type)})
		}
	}
	return issues
}
