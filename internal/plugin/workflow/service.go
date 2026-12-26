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

	// 运行会话：可见的那条 timeline。标题就是流程名本身，同一条流程跑多次重名时
	// 才加序号（「流程名 2」「流程名 3」…）——不带「第 N 次」这种固定序号，
	// 流程改名后标题直接换成新流程名，不会留下旧的次数。
	title := nextWorkflowRunTitle(projectID, wf.Name)
	sessID, err := service.CreateSessionWithLockedTitle(p.ProjectPath, "workflow", title, "", "", "workflow", store.SessionTypeWorkflow)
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
		  WHERE project_id = ? AND archived = 0 AND session_type = 'workflow'`,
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
func StartRun(run *Run) {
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
	if !emitInputOnce(run) {
		if strings.TrimSpace(run.Input) == "" {
			emitSystem(runProjectPath(run), run.SessionID, "运行开始")
		} else {
			emitSystem(runProjectPath(run), run.SessionID, fmt.Sprintf("运行开始 · 输入「%s」", clipText(run.Input, 200)))
			emitUser(runProjectPath(run), run.SessionID, run.Input)
		}
		// 带输入的运行开跑前按这段输入给流程起名——唯一的触发点（手动运行、
		// 定时运行、直接带输入创建都走 StartRun）。名字还是占位才改，已是
		// auto/custom 或应用自带的流程由 ScheduleAutoRenameAfterFirstRun 自己跳过。
		if strings.TrimSpace(run.Input) != "" {
			if wf, werr := getWorkflow(run.WorkflowID); werr == nil && wf != nil {
				ScheduleAutoRenameAfterFirstRun(wf, run.Input)
			}
		}
	}
	stopWaitTimeout(run.ID)
	resumeClock(run)
	running := RunRunning
	if _, err := setRunStatusIf(run.ID, []RunStatus{RunPending, RunInterrupted, RunWaitingInput, RunPaused}, running, runUpdate{}); err != nil {
		slog.Warn("workflow: mark running failed", "run", run.ID, "err", err)
	}
	run.Status = running

	go func() {
		defer close(h.done)
		defer func() {
			engineRegistry.Lock()
			delete(engineRegistry.runs, run.ID)
			engineRegistry.Unlock()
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
		markRunningNodesFailed(run.ID)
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
		return &GraphError{Status: 409, Msg: "run already finished"}
	}
	if run.Status == RunWaitingInput || run.Status == RunPaused {
		// 等待/暂停态没有调度协程：直接落 cancelled 并发一次 done；同时取消可能
		// 正在进行的节点追问。
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		ok, setErr := setRunStatusIf(run.ID, []RunStatus{RunWaitingInput, RunInterrupted, RunPending, RunPaused}, RunCancelled, runUpdate{})
		if setErr != nil {
			return setErr
		}
		if ok {
			markRunningNodesFailed(run.ID)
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
	ok, err := setRunStatusIf(run.ID, []RunStatus{RunPending, RunRunning, RunInterrupted, RunPaused}, RunCancelled, runUpdate{})
	if err != nil {
		return err
	}
	if ok {
		markRunningNodesFailed(run.ID)
		emitSystem(runProjectPath(run), run.SessionID, "运行已取消")
		emitRunDone(run.SessionID)
		notifyTaskSettled(run, runResult{status: RunCancelled})
	}
	return nil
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
		return &GraphError{Status: 409, Msg: "run already finished"}
	}
	if run.Unattended == on {
		return nil
	}
	if err := updateRun(runID, runUpdate{Unattended: &on}); err != nil {
		return err
	}
	run.Unattended = on
	if on {
		emitSystem(runProjectPath(run), run.SessionID, "已切到无人值守：审批自动通过、不再提问、交接卡自动提交")
	} else {
		emitSystem(runProjectPath(run), run.SessionID, "已切回交互式：开着「交接前问我」的步骤会停下来等你点「提交到下一步」")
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
		return &GraphError{Status: 409, Msg: "run already finished"}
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
// 取该节点最新一次执行的会话。
//
// 附件与单聊同一套：files 走模型可读的附件前缀（filePaths / 引用 / URL），
// 与单聊一样写进用户消息并交给后端；`#skill` 引用也在这一侧展开，否则节点
// 会话里选技能等于没选。
func ChatWithNode(runID, nodeID, message string, files []model.FileEntry) error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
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
	row, err := latestNodeWithSession(runID, nodeID)
	if err != nil {
		return err
	}
	if row == nil || row.SessionID == "" {
		return errRunError(409, "该节点还没有可对话的会话", nodeID)
	}
	backend := backendForAgent(row.AgentID)
	if backend == "" {
		return errRunError(409, "专家不存在："+row.AgentID, nodeID)
	}
	nodeSess := row.SessionID
	timeoutSec := DefaultTimeoutSec
	if n := nodeByID(run.Snapshot, nodeID); n != nil && n.TimeoutSec > 0 {
		timeoutSec = n.TimeoutSec
	}
	claimed, created := service.TryClaimSessionRun(nodeSess)
	if !created {
		return errRunError(409, "节点会话正忙，请稍后再试", nodeID)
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
// 只重跑 pending / interrupted / stale 的节点；已成功的复用产出；边计数与
// 返工计数保留。
func ResumeRun(runID string) (*Run, error) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if run.Status.IsTerminal() {
		return nil, &GraphError{Status: 409, Msg: "run already finished"}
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
	// 把没跑完的节点回 pending（成功/跳过的保留）。这些节点续原会话，走短提示词。
	var reset []string
	for _, id := range newNodeIndex(run.Snapshot).nodeID {
		switch run.State.NodeStatuses[id] {
		case NodePending, NodeInterrupted, NodeStale, "":
			reset = append(reset, id)
			run.State.NodeStatuses[id] = NodePending
			markResume(run, id, "restart")
		}
	}
	// 每个节点按**自己的轮次**把记录回 pending：各节点轮次常常不同（回边只把
	// 目标那一支的轮次 +1），拿一个统一的轮次会把轮次低的节点漏掉。
	for _, id := range reset {
		if it, ok := run.State.Rounds[id]; ok {
			if err := resetNodesPending(run.ID, []string{id}, it); err != nil {
				slog.Warn("workflow: reset nodes failed", "run", run.ID, "err", err)
			}
		}
	}
	run.State.ensure()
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
		return nil, errRunError(409, "node is not waiting for an answer", nodeID)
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

// SubmitHandoff 处理交接卡上的「提交到下一步」：这一步的产出就是卡里的交接
// 内容、走向就是卡里的 routes，节点随之收尾并判定出边。
//
// 旧交接卡仍可点（用户口径）：同一条节点会话里的任意一张 handoff 卡都能提交，
// 点哪张取哪张；先提交的那张生效（节点离开等待态后其余的提交会被拒绝）。
//
// 返回 false 表示这次提交不被接受（没有在等交接的执行、卡不是交接卡、或别人
// 先提交了）——调用方应当回 409，不要落结算行。
func SubmitHandoff(sessionID, cardID string) bool {
	runID, nodeID, ok := findWaitingNodeForSession(sessionID)
	if !ok {
		return false
	}
	run, err := getRun(runID)
	if err != nil || run == nil {
		return false
	}
	if run.Status != RunWaitingInput || run.State.NodeStatuses[nodeID] != NodeWaitingInput {
		return false
	}
	block, ok := cardsettle.FindCardBlock(sessionID, cardID)
	if !ok || block.Name != cardkit.TagHandoff {
		return false
	}
	content := strings.TrimSpace(strInput(block.Input, "handoff"))
	if content == "" {
		return false
	}
	routes := stringList(block.Input["routes"])

	state := &run.State
	state.ensure()
	idx := newNodeIndex(run.Snapshot)
	n, ok := idx.byID[nodeID]
	if !ok {
		return false
	}

	// 先写者闸门：把运行从 waiting_input 抢成 running 的那一个才继续（并发双击 /
	// 两个标签页提交只有一次生效）。
	ok, err = setRunStatusIf(run.ID, []RunStatus{RunWaitingInput}, RunRunning, runUpdate{WaitReason: strPtr("")})
	if err != nil {
		slog.Warn("workflow: claim handoff failed", "run", run.ID, "err", err)
		return false
	}
	if !ok {
		return false
	}
	run.Status = RunRunning
	run.WaitReason = ""
	stopWaitTimeout(run.ID)
	resumeClock(run)
	// 用户点的是这张卡：把它记成已提交（刷新后仍是「已提交」）。
	settleHandoffCard(&handoffInfo{SessionID: sessionID, CardID: cardID})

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
		end, res = e.takeEdges(run, state, *n, row, out)
	}
	// 之后与调度循环的空转一拍同口径：级联跳过 → 判结束 → 报卡住（上游失败后
	// 剩下 pending 的节点永远就绪不了）。
	if !end {
		for e.markSkippable(state) {
			if r, done := e.tryEnd(state); done {
				end, res = true, r
				break
			}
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
	if end {
		// 终态（循环超限 / 没有命中出边且没有别的分支完成等）：直接落库并广播
		//（与 executeRun 的收尾一致：先写一行系统小结，再落终态）。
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
		return true
	}
	e.persistProgress(run, state)
	StartRun(run)
	return true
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
