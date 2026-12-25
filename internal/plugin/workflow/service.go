package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"clawbench/internal/ai"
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

	// 运行会话：可见的那条 timeline。
	title := fmt.Sprintf("%s · 第 %d 次", wf.Name, countRuns(wf.ID)+1)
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

// countRuns 返回某流程已有的运行次数（标题「第 N 次」用）。
func countRuns(workflowID string) int {
	var n int
	if err := readDB().QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE workflow_id = ?`, workflowID).Scan(&n); err != nil {
		return 0
	}
	return n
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
	}
	stopWaitTimeout(run.ID)
	resumeClock(run)
	running := RunRunning
	if _, err := setRunStatusIf(run.ID, []RunStatus{RunPending, RunInterrupted, RunWaitingInput, RunWaitingApproval, RunPaused}, running, runUpdate{}); err != nil {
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
			if st == NodeRunning || st == NodeWaitingInput || st == NodeWaitingApproval {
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
	case RunWaitingInput, RunWaitingApproval:
		// 等待态不结束；状态由 handleAnswer/confirm 推进。
		reason := "等你回答"
		if res.status == RunWaitingApproval {
			reason = "待你确认"
		}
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
	if run.Status == RunWaitingInput || run.Status == RunWaitingApproval || run.Status == RunPaused {
		// 等待/暂停态没有调度协程：直接落 cancelled 并发一次 done；同时取消可能
		// 正在进行的节点追问。
		for _, sid := range mustAllNodeSessions(run.ID) {
			service.CancelSession(sid)
		}
		ok, setErr := setRunStatusIf(run.ID, []RunStatus{RunWaitingInput, RunWaitingApproval, RunInterrupted, RunPending, RunPaused}, RunCancelled, runUpdate{})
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
//   - 打开 → 审批自动通过、节点提问跳过、流转不确认；
//   - 关闭 → 回到交互式，下一次流转前会停下来问（已经停着的确认卡不变）。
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
		emitSystem(runProjectPath(run), run.SessionID, "已切到无人值守：审批自动通过、不再提问、流转不确认")
	} else {
		emitSystem(runProjectPath(run), run.SessionID, "已切回交互式：每次流转前会停下来等你确认")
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
		if run.Status == RunWaitingInput || run.Status == RunWaitingApproval {
			stopWaitTimeout(run.ID)
		}
		var ok bool
		ok, err = setRunStatusIf(run.ID, []RunStatus{RunPending, RunWaitingInput, RunWaitingApproval, RunInterrupted}, RunPaused, runUpdate{})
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
		var waitingInput, waitingApproval bool
		for _, id := range newNodeIndex(run.Snapshot).nodeID {
			switch run.State.NodeStatuses[id] {
			case NodeWaitingInput:
				waitingInput = true
			case NodeWaitingApproval:
				waitingApproval = true
			}
		}
		if waitingInput || waitingApproval {
			target := RunWaitingInput
			reason := "等你回答"
			if waitingApproval {
				target = RunWaitingApproval
				reason = "待你确认"
			}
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

// RetryNode 重跑单个节点（规格 12.6「重跑这一步」）。
//
// 仅对成功/失败/跳过/中断的节点有效；节点及其下游回到 pending，然后继续运行。
func RetryNode(runID, nodeID string) (*Run, error) {
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if run.Status.IsTerminal() && run.Status != RunSucceeded && run.Status != RunFailed {
		return nil, &GraphError{Status: 409, Msg: "run is not runnable"}
	}
	idx := newNodeIndex(run.Snapshot)
	if _, ok := idx.byID[nodeID]; !ok {
		return nil, errRunError(404, "node not found", nodeID)
	}
	// 取消还在跑的旧执行。
	for _, n := range mustNodesWithSession(run.ID) {
		if n.NodeID == nodeID {
			service.CancelSession(n.SessionID)
		}
	}
	desc := descendants(idx, nodeID)
	desc = append(desc, nodeID)
	for _, id := range desc {
		run.State.NodeStatuses[id] = NodePending
		// 手动重跑是**新的一次执行**：新开一条节点会话 + 完整任务书（带着上一个
		// 节点的产出与本次输入重新开始）。不置续跑标记，decideLaunch 自然不复用。
		// 下游的入边判定要清掉，否则旧判定会让下游立刻「就绪」。
		for _, edge := range idx.in[id] {
			delete(run.State.Verdicts, edge.ID)
		}
	}
	run.State.ensure()
	run.Status = RunRunning
	if err := updateRun(run.ID, runUpdate{State: &run.State}); err != nil {
		return nil, err
	}
	// 清掉终端态，让调度可以重新开始。
	if _, err := writeExec(`UPDATE workflow_runs SET status = 'running', finished_at = '', error = '' WHERE id = ?`, run.ID); err != nil {
		return nil, err
	}
	StartRun(run)
	return run, nil
}

// descendants 返回 nodeID 的所有后代（不含自身）。
func descendants(idx *graphIndex, nodeID string) []string {
	seen := map[string]bool{nodeID: true}
	var out []string
	queue := []string{nodeID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, edge := range idx.out[cur] {
			if !seen[edge.To] {
				seen[edge.To] = true
				out = append(out, edge.To)
				queue = append(queue, edge.To)
			}
		}
	}
	return out
}

// AnswerQuestion 回答节点的提问（规格 9.5）。
//
// 答案只写运行会话（作为用户消息）；续跑时新起一轮，提示词里带上「原问题 +
// 你的回答 + 继续完成这一步」。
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
	appendManual(run, nodeID, answer)
	markResume(run, nodeID, "answer")
	run.State.NodeStatuses[nodeID] = NodePending
	run.State.ensure()
	if err := updateRun(run.ID, runUpdate{State: &run.State}); err != nil {
		return nil, err
	}
	StartRun(run)
	return run, nil
}

// ConfirmNode 处理确认点（规格 9.5）。
//
// 三种动作：approve（放行）、reject（打回上游重做）、abort（中止）。
// 打回退到哪一步也由用户当场选（rejectTo 必须是本节点的上游专家节点）：
// 图里不再有「打回目标」和「最多返工次数」两个配置项，想打回几次就几次。
func ConfirmNode(runID, nodeID, action, comment, rejectTo string, attachments []model.FileEntry) (*Run, error) {
	run, err := loadApprovalRun(runID, nodeID, action)
	if err != nil {
		return nil, err
	}
	if action == "reject" {
		if strings.TrimSpace(comment) == "" {
			return nil, &GraphError{Status: 400, Msg: "reject requires a comment"}
		}
		if err := validateRejectTarget(run.Snapshot, nodeID, rejectTo); err != nil {
			return nil, err
		}
	}

	writeConfirmResult(run, nodeID, action, comment, rejectTo)
	run.State.ensure()

	switch action {
	case "abort":
		// 先落卡片结果，再走取消（取消会发 done）。
		if err := CancelRun(runID); err != nil {
			return nil, err
		}
		return run, nil
	case "approve":
		resumeAfterApproval(run, nodeID)
	case "reject":
		applyReject(run, nodeID, rejectTo, comment)
	}

	run.State.ensure()
	if err := updateRun(run.ID, runUpdate{State: &run.State}); err != nil {
		return nil, err
	}
	StartRun(run)
	return run, nil
}

// validateRejectTarget 校验用户当场选的打回目标：必须是确认节点的上游专家节点。
//
// 与图校验同一口径（打回只能把流程送回前面的专家步骤重做），只是判定时机从
// 「保存图」挪到了「点打回」——目标现在由用户当场选。
func validateRejectTarget(g Graph, nodeID, targetID string) error {
	if strings.TrimSpace(targetID) == "" {
		return &GraphError{Status: 400, Msg: "reject requires a target step"}
	}
	idx := newNodeIndex(g)
	target, ok := idx.byID[targetID]
	if !ok {
		return &GraphError{Status: 400, Msg: "reject target does not exist: " + targetID}
	}
	if !idx.isAncestor(targetID, nodeID) {
		return &GraphError{Status: 400, Msg: "reject target must be upstream: " + targetID}
	}
	if target.Type != NodeTypeAgent {
		return &GraphError{Status: 400, Msg: "reject target must be an agent step: " + targetID}
	}
	return nil
}

// loadApprovalRun 读出运行并校验「这个运行/节点确实停在确认点、动作合法」。
func loadApprovalRun(runID, nodeID, action string) (*Run, error) {
	run, err := getRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errNotFound
	}
	if run.Status != RunWaitingApproval {
		return nil, &GraphError{Status: 409, Msg: "run is not waiting for approval"}
	}
	if run.State.NodeStatuses[nodeID] != NodeWaitingApproval {
		return nil, errRunError(409, "node is not waiting for approval", nodeID)
	}
	if err := validateConfirmAction(run, nodeID, action); err != nil {
		return nil, err
	}
	return run, nil
}

// validateConfirmAction 校验动作本身与它的必填项。
func validateConfirmAction(_ *Run, _ string, action string) error {
	switch action {
	case "approve", "reject", "abort":
		return nil
	default:
		return &GraphError{Status: 400, Msg: "unknown action: " + action}
	}
}

// applyReject 打回：把用户选的目标及其后代重置为待跑，并把意见带给它。
func applyReject(run *Run, nodeID, target, comment string) {
	emitUser(runProjectPath(run), run.SessionID, comment)
	resetForRework(run, nodeID, target, comment)
}

// resumeAfterApproval 放行：节点成功，判定它的出边并走通（可能激活下游）。
func resumeAfterApproval(run *Run, nodeID string) {
	idx := newNodeIndex(run.Snapshot)
	state := &run.State
	state.ensure()
	n, ok := idx.byID[nodeID]
	if !ok {
		return
	}
	status := RunRunning
	state.NodeStatuses[nodeID] = NodeSucceeded
	if err := updateRun(run.ID, runUpdate{Status: &status, WaitReason: strPtr(""), State: state}); err != nil {
		slog.Warn("workflow: resume after approval failed", "run", run.ID, "err", err)
	}
	run.Status = RunRunning

	e := newEngine(run, runProjectPath(run), run.SessionID)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	e.countNode(state, nodeID)

	// 放行后节点记录也要从 waiting_approval 变成 succeeded。
	if row, err := latestRunNode(run.ID, nodeID, state.Rounds[nodeID]); err == nil && row != nil {
		if _, err := writeExec(
			`UPDATE workflow_run_nodes SET status = 'succeeded', finished_at = ? WHERE id = ? AND exec_seq = ? AND status = 'waiting_approval'`,
			now(), row.ID, row.ExecSeq,
		); err != nil {
			slog.Warn("workflow: mark node approved failed", "err", err)
		}
	}

	// 路由值在进确认点时存在账本里；放行时取出来判定出边，用完清掉。
	routes := run.State.Routes[nodeID]
	delete(run.State.Routes, nodeID)
	out := nodeOutcome{Status: NodeSucceeded, Routes: routes}
	if !hasOutbound(idx, nodeID) {
		if res, end := e.tryEnd(state); end && e.terminal == nil {
			e.terminal = &res
		}
		return
	}
	if end, res := e.takeEdges(run, state, *n, nil, out); end && e.terminal == nil {
		e.terminal = &res
	}
}

// resetForRework 把打回目标及其所有后代重新置为待跑（规格 8.5）。
//
// 做了四件事：取消这些节点的旧会话；节点记录标 stale 并重置 pending；清掉
// 这些节点**出边**的判定（否则上一轮走过的旁支这次仍算「走了」，两条分支
// 会同时跑）；把人工意见拼进目标节点的下一轮提示词。边计数不动——回边预算
// 与返工无关。
func resetForRework(run *Run, confirmNodeID, target, comment string) {
	idx := newNodeIndex(run.Snapshot)
	state := &run.State
	state.ensure()
	ids := append([]string{target}, descendants(idx, target)...)

	// 确认节点本身既不在 target 子树里（它在上游方向），也要回到 pending。
	ids = append(ids, confirmNodeID)

	// 取消仍在跑的旧会话（只针对要重置的子树 + 确认节点）。
	reset := map[string]bool{}
	for _, id := range ids {
		reset[id] = true
	}
	for _, n := range mustNodesWithSession(run.ID) {
		if reset[n.NodeID] {
			service.CancelSession(n.SessionID)
		}
	}

	// 旧记录按**每个节点自己的轮次**标 stale：打回目标与确认节点常常不在同一轮
	// （回边进入过的节点轮次更高），拿目标的轮次一刀切会把确认节点那一轮的
	// 记录漏掉，那条 waiting_approval 记录就永久留在结构视图里显示「待你确认」。
	for _, id := range ids {
		if it, ok := state.Rounds[id]; ok {
			_ = markNodesStale(run.ID, []string{id}, it)
			_ = resetNodesPending(run.ID, []string{id}, it)
		}
	}
	for _, id := range ids {
		state.NodeStatuses[id] = NodePending
		delete(state.Routes, id)
		for _, edge := range idx.out[id] {
			delete(state.Verdicts, edge.ID)
		}
	}
	if note := comment; note != "" {
		appendManual(run, target, note)
	}
	if run.Status != RunRunning {
		run.Status = RunRunning
	}
	if err := writeExec1(`UPDATE workflow_runs SET status = 'running', finished_at = '', error = '', wait_reason = '' WHERE id = ?`, run.ID); err != nil {
		slog.Warn("workflow: clear run terminal state failed", "run", run.ID, "err", err)
	}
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
