package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// engine.go 是调度循环（规格 9.2）。一次运行只有一个调度者，节点之间不互相
// 调度；运行态读写的唯一来源是 workflow_runs + workflow_run_nodes。
//
// 调度器本身在一条协程里跑（drive），但节点执行在别的协程里（execute 那一步）；
// 所有账本改动都在 drive 协程里做——执行协程只把 nodeOutcome 丢进结果 channel。
// 所以阻塞调用（exec/stream/db 写入）都在 drive 里，账本因此不需要额外加锁。

// engine 是一次运行的调度器。
type engine struct {
	runID        string
	projectPath  string
	runSessionID string
	idx          *graphIndex

	// nodeByID 是快照节点（值拷贝，改动不影响图本身）。
	nodeByID map[string]Node

	// cancel / execute 是接缝：生产走 service 的会话入口，测试可以换假实现。
	execute func(ctx context.Context, st nodeStart) nodeOutcome

	// unattended 是「这次运行此刻是不是无人值守」的现取值（运行中可随时切换，
	// 见 service.SetRunUnattended）：不能把启动那一刻的值缓存进 engine，否则
	// 运行中切了模式，调度循环后面几处判定还按旧值走。
	unattended func() bool

	// 并发上限（规格 9.7 默认 3）。测试可以直接改。
	concurrency int

	// running 是在跑的节点（node id → 记录），jobs 收它们的结局。
	// 两者只在 drive 协程里读写。
	running map[string]*RunNode
	jobs    chan nodeJob
	// cmds 是外部送进调度协程的命令通道（运行中 = 部分暂停时，回答 / 提交交接卡 /
	// 现在交接 / 单节点继续不能直接改库——账本只由 drive 协程写，所以发到这里由
	// 引擎自己处理）。nil = 不走命令通道（测试直接 newEngine 时）。
	cmds chan runCommand

	// terminal 记录调度期间已经定下的终态结论（循环超限这类），收尾后照它返回。
	terminal *runResult
	// aborted 表示调度 ctx 被取消（暂停/终止）：在跑的节点不再写回失败，
	// 留给调用方按暂停/取消收尾。
	aborted      bool
	abortedNodes []string

	// mu 保护下面这些只在调度协程里读写的字段。
	mu    sync.Mutex
	state *runState
}

// runState 是调度期间的账本（与 state_json 一一对应）。
type runState = RunState

// newEngine 为一次运行建调度器。
func newEngine(run *Run, projectPath, runSessionID string) *engine {
	idx := newNodeIndex(run.Snapshot)
	e := &engine{
		runID:        run.ID,
		projectPath:  projectPath,
		runSessionID: runSessionID,
		idx:          idx,
		nodeByID:     make(map[string]Node, len(run.Snapshot.Nodes)),
		concurrency:  effectiveConcurrency(run.Snapshot),
		running:      map[string]*RunNode{},
		jobs:         make(chan nodeJob),
	}
	for _, n := range run.Snapshot.Nodes {
		e.nodeByID[n.ID] = n
	}
	e.execute = e.runAgentNode
	e.unattended = func() bool { return currentRunUnattended(run) }
	return e
}

// effectiveConcurrency 返回这条流程同时执行的节点数上限：流程级填了用流程的，
// 没填用全局设置（设置 → 工作流 → 同时执行的步骤数）。
func effectiveConcurrency(g Graph) int {
	if g.Concurrency > 0 {
		return g.Concurrency
	}
	return settings().Concurrency
}

// unattendedNow 返回这次运行此刻是不是无人值守（运行中切换立即生效）。
//
// 测试可以直接换 e.unattended；生产走 currentRunUnattended（内存现取值）。
func (e *engine) unattendedNow(run *Run) bool {
	if e.unattended != nil {
		return e.unattended()
	}
	return currentRunUnattended(run)
}

// modeRun 返回一份「模式取此刻值」的 *Run 副本（给 needsHandoffConfirm /
// appendNoAskNote 这类只读 run.Unattended 的纯函数用）。
func (e *engine) modeRun(run *Run) *Run {
	if run == nil {
		return nil
	}
	c := *run
	c.Unattended = e.unattendedNow(run)
	return &c
}

// runResult 是调度循环的结局（落库前的中间态）。
type runResult struct {
	status RunStatus
	// waitReason 是运行 paused 时的来源（manual / restart / node）。
	waitReason string
	errMsg     string
}

// drive 从 pending/running 状态把运行推到终态或等待态。
//
// 返回的 status 是运行的新状态；调用方负责最终落库与 done 广播。
func (e *engine) drive(ctx context.Context, run *Run) runResult {
	state := e.bindState(run)
	e.resetPending(state)

	for {
		if ctx.Err() != nil {
			// 取消/暂停：停止启动，等在跑的收尾（落 paused，不写回失败），由调用方决定结局。
			e.aborted = true
			e.drainRunning(run, state)
			e.persistProgress(run, state)
			return runResult{status: RunCancelled}
		}
		if e.terminal != nil {
			return *e.terminal
		}
		if res, stop := e.step(ctx, run, state); stop {
			return res
		}
	}
}

// bindState 把账本挂回 run 上，并返回引擎持有指针。
//
// newEngine 早于 LoadState 时 run.State 还是空的，之后任何路径替换了
// run.State 都必须让引擎读到同一份。
func (e *engine) bindState(run *Run) *runState {
	e.mu.Lock()
	if e.state != nil && &run.State != e.state {
		run.State = *e.state
	}
	e.state = &run.State
	e.mu.Unlock()
	run.State.ensure()
	return &run.State
}

// resetPending 补齐账本：全新运行时全部置 pending；继续时保留已有结论
// （规格 9.6 只重跑 pending/interrupted，已成功/已跳过的不能重跑）。
func (e *engine) resetPending(state *runState) {
	for _, id := range e.idx.nodeID {
		if _, ok := state.NodeStatuses[id]; !ok || state.NodeStatuses[id] == "" {
			state.NodeStatuses[id] = NodePending
		}
		if _, ok := state.Rounds[id]; !ok {
			state.Rounds[id] = 0
		}
	}
}

// step 跑一拍调度。返回 (结局, 是否停止)：停止为 true 时 drive 直接返回结局。
func (e *engine) step(ctx context.Context, run *Run, state *runState) (runResult, bool) {
	view := e.view(state)
	next := e.pickReady(view, state)
	if len(next) == 0 {
		return e.stepIdle(ctx, run, state)
	}
	// 补位：最多起 concurrency - 在跑数 个节点。
	for _, nodeID := range next {
		if len(e.running) >= e.limit() {
			break
		}
		e.launch(ctx, run, state, nodeID)
	}
	// 等任意一个结束，推进账本。没有在跑的（launch 因写记录失败直接收尾）
	// 就回到循环顶部重新算就绪。
	if len(e.running) > 0 && e.collectOne(ctx, run, state) {
		if ctx.Err() != nil {
			// 取消入口统一在循环顶部处理。
			return runResult{}, false
		}
		return e.stopResult(state), true
	}
	return runResult{}, false
}

// stepIdle 在没有就绪节点时推进：等在跑的收尾、级联跳过、判结束或报卡住。
func (e *engine) stepIdle(ctx context.Context, run *Run, state *runState) (runResult, bool) {
	if len(e.running) > 0 {
		e.collectOne(ctx, run, state)
		return runResult{}, false
	}
	if e.markSkippable(state) {
		e.persistProgress(run, state)
		return runResult{}, false
	}
	if res, end := e.tryEnd(state); end {
		return res, true
	}
	// 无就绪、无在跑、还有 paused：调度停在这里，运行落 paused（等你处理）。
	// pending 的节点不能被判跳过——它们只是等那个暂停的上游。
	if res, end := e.pauseResult(state); end {
		return res, true
	}
	// 还有节点 pending 却没有就绪的——依赖成环等异常。
	if res, msg := e.stuckOnPending(state); msg != "" {
		r := runResult{status: res, errMsg: msg}
		if res == RunPaused {
			r.waitReason = WaitReasonNode
		}
		return r, true
	}
	return runResult{}, false
}

// pauseResult 报告运行是否停在「有节点 paused、其余都结束」上（等你处理）。
func (e *engine) pauseResult(state *runState) (runResult, bool) {
	for _, id := range e.idx.nodeID {
		if state.NodeStatuses[id] != NodePaused {
			continue
		}
		msg := ""
		if row, err := latestRunNode(e.runID, id, state.Rounds[id]); err == nil && row != nil {
			msg = row.Error
		}
		return runResult{status: RunPaused, waitReason: WaitReasonNode, errMsg: msg}, true
	}
	return runResult{}, false
}

// stopResult 把「调度已停」翻译成运行状态：看账本里有没有停在 paused 的节点
// （已经 drain 完在跑的）。
func (e *engine) stopResult(state *runState) runResult {
	if res, ok := e.pauseResult(state); ok {
		return res
	}
	if e.terminal != nil {
		// 调度期间已定下的终态（循环超限等）：收尾不改它。
		return *e.terminal
	}
	if res, end := e.tryEnd(state); end {
		return res
	}
	return runResult{status: RunPaused, waitReason: WaitReasonNode}
}

// nodeJob 是一次在跑的节点执行（drive 协程与执行协程之间只传这个）。
type nodeJob struct {
	n    Node
	iter int
	// row 是这次执行的节点记录；nil 表示连记录都没写进去（直接按暂停收尾）。
	row *RunNode
	out nodeOutcome
	// finished 只在启动失败时预填：行上已经标了 paused，但仍要经 finishNode
	// 落账本。
	finished bool
}

// launch 起一个节点的执行协程。
//
// 「写节点记录 + 替换提示词」放在 drive 协程里同步做（要读账本、写库）；只有
// 真正执行丢进协程。写记录失败就直接作为失败结局塞回结果 channel，不另开协程。
func (e *engine) launch(ctx context.Context, run *Run, state *runState, nodeID string) {
	n := e.nodeByID[nodeID]
	iter := state.Rounds[nodeID]

	// 这次启动是「新的一次执行」还是「接回同一次执行」：由续跑标记决定（回答
	// 提问 / 接着聊 / 重启后继续 = 同一次；循环回边 = 新的一次）。
	d := e.decideLaunch(state, nodeID)

	var row *RunNode
	if d.row != nil {
		// 同一次执行的延续：复用那一条节点记录，不另起一行、不再写「第 N 步」
		// 分隔行（那条在首次启动时已经写过了）。
		ok, rerr := resumeRunNode(d.row.ID, d.row.ExecSeq)
		if rerr == nil && ok {
			row = d.row
			row.Status = NodeRunning
			row.FinishedAt = ""
			state.NodeStatuses[nodeID] = NodeRunning
		} else {
			slog.Warn("workflow: resume node row failed, starting fresh",
				"run", e.runID, "node", nodeID, "row", d.row.ID, "err", rerr)
			d = launchDecision{}
		}
	}
	if row == nil {
		e.streamStepStart(run, n)
		var err error
		row, err = e.startNodeRow(n, iter, state)
		if err != nil {
			// 连节点记录都写不进去：这一步落「已暂停」并写原因。
			slog.Error("workflow: start node row failed", "run", e.runID, "node", nodeID, "err", err)
			e.pauseNodeNow(n, iter, nil, withDetail(reasonRecordFailed, err.Error()))
			return
		}
	}

	prompt, perr := e.nodePromptFor(run, n, state, d)
	if perr != nil {
		// 变量引用不存在：落「已暂停」并写原因，不静默替换。
		e.pauseNodeNow(n, iter, row, withDetail(reasonPromptVar, perr.Error()))
		return
	}
	// 人工补充是「喂给这一次启动」的一次性输入：拼进提示词后就没有了，下一次
	// 执行（循环下一轮）不该再读到它。
	delete(run.State.Manual, n.ID)
	if err := updateRunNodePrompt(row.ID, row.ExecSeq, prompt); err != nil {
		slog.Warn("workflow: write node prompt failed", "node_row", row.ID, "err", err)
	}

	st := e.newNodeStart(run, n, row, iter, prompt, d)
	e.running[nodeID] = row
	// 把「节点 running」的账本立刻落库并广播：只写节点行不够——前端读的是
	// state_json 里的 nodeStatuses（阶段条、画布节点都按它画状态），不落库的话
	// 这一步在界面上还是 pending 的灰点，直到节点跑完才有下一次写库。
	e.persistProgress(run, state)
	// 先完成所有会改账本的写入，再放协程：协程只把结局塞回 channel。
	go func() {
		e.jobs <- nodeJob{n: n, iter: iter, row: row, out: e.execute(ctx, st)}
	}()
}

// newNodeStart 组装一次节点执行的启动参数。
//
// 交互相关的两轴在这里一次算清：Interactive 决定执行模式（取消原因、错误
// 本地化等），Unattended 是运行级无人值守，AskAllowed 是「这一轮能不能提问」
// （运行级交互 AND 节点开关）。
func (e *engine) newNodeStart(run *Run, n Node, row *RunNode, iter int, prompt string, d launchDecision) nodeStart {
	unattended := e.unattendedNow(run)
	return nodeStart{
		RunID:        e.runID,
		RunNodeID:    row.ID,
		ExecSeq:      row.ExecSeq,
		Node:         n,
		Iteration:    iter,
		RunSessionID: e.runSessionID,
		WorkflowName: run.WorkflowName,
		ProjectPath:  e.projectPath,
		Prompt:       prompt,
		// 这次执行要接着用的节点会话（空 = 新开一条）。
		NodeSessionID: d.sessionID,
		// 交互模式下节点提问就会停下来等人；无人值守不问。
		Interactive: !unattended,
		// AskAllowed 是「这个节点这一轮能不能提问」：运行级交互 AND 节点开关。
		// 与 Interactive 分开：Interactive 决定执行模式，节点开关只决定提问算不算
		// 等待。
		AskAllowed:  !unattended && nodeAllowsQuestion(n),
		Unattended:  unattended,
		AutoApprove: run.Snapshot.AutoApprove || unattended,
		// 单步超时：节点填了用节点的，没填用流程默认（再没填 1800）。
		TimeoutSec: e.idx.graph.effectiveTimeoutSec(n),
	}
}

// pauseNodeNow 把一个「还没开始执行就停住」的结局投回 jobs channel（落 paused）。
//
// row 可以为 nil（连节点记录都没写进去时）；调用方此时还没有把节点放进
// e.running，所以这里也不登记。
func (e *engine) pauseNodeNow(n Node, iter int, row *RunNode, msg string) {
	go func() {
		e.jobs <- nodeJob{
			n: n, iter: iter, row: row, finished: true,
			out: nodeOutcome{Status: NodePaused, Error: msg},
		}
	}()
}

// collectOne 等一个执行结束并推进账本，返回运行是否该停（终态 / 等待）。
//
// 只阻塞在结果 channel 与 ctx 上：节点执行自己有超时，取消由 ctx 唤醒。
func (e *engine) collectOne(ctx context.Context, run *Run, state *runState) bool {
	for {
		select {
		case <-ctx.Done():
			return true
		case cmd := <-e.cmds:
			// 运行中（部分暂停）的四个动作：由引擎自己改账本，然后回到调度循环
			// 重新算就绪（刚被放回 pending 的节点下一拍就会被拉起）。
			e.handleCommand(ctx, run, state, cmd)
			return false
		case job := <-e.jobs:
			delete(e.running, job.n.ID)
			return e.commit(run, state, job)
		}
	}
}

// commit 把一次执行结局写进账本，返回运行是否该停（终态）。
//
// 节点落 paused 不让调度停：还有就绪节点就继续启动，有在跑的继续等它收尾；
// 只有「无就绪、无在跑、还有 paused」时才在 stepIdle 里返回 RunPaused。
func (e *engine) commit(run *Run, state *runState, job nodeJob) bool {
	// 写回前核对 exec_seq：被替换的旧执行一律丢弃。
	if !job.finished {
		if !e.writeBack(run, state, job) {
			return false
		}
	}

	paused, res, end := e.finishNode(run, state, job.n, job.iter, job.row, job.out)
	if end {
		// 第一个终态结论（例如循环超限）定下这次运行的结局，后续收尾不改它。
		e.terminal = &res
	}
	if !paused && !end {
		e.markSkippable(state)
	}
	e.persistProgress(run, state)
	if end {
		// 运行该结束：不再启动新节点，等在跑的收尾。
		e.drainRunning(run, state)
		return true
	}
	return false
}

// writeBack 条件写回节点记录；返回 false 表示旧执行晚到、应丢弃。
func (e *engine) writeBack(run *Run, state *runState, job nodeJob) bool {
	written, err := writeBackNode(job.row.ID, job.row.ExecSeq, job.out.Status, job.out.Output, job.out.Error, job.out.MsgID)
	if err != nil {
		slog.Warn("workflow: write back node failed", "node_row", job.row.ID, "err", err)
	}
	if !written {
		// 旧执行晚到：不更新账本、不广播。
		e.persistProgress(run, state)
	}
	return written
}

// drainRunning 等在跑的节点全部收尾（账本照常推进，但不再启动新的）。
func (e *engine) drainRunning(run *Run, state *runState) {
	for len(e.running) > 0 {
		job := <-e.jobs
		delete(e.running, job.n.ID)
		if e.aborted {
			// 暂停/终止：记下被中止的节点，落 paused（不写失败）；由调用方按
			// 暂停 / 取消收尾。
			e.abortedNodes = append(e.abortedNodes, job.n.ID)
			state.NodeStatuses[job.n.ID] = NodePaused
			continue
		}
		if !job.finished && !e.writeBack(run, state, job) {
			continue
		}
		_, res, end := e.finishNode(run, state, job.n, job.iter, job.row, job.out)
		e.persistProgress(run, state)
		if end && e.terminal == nil {
			// 收尾阶段才出现的终态结论（例如并行的另一条回边也超限）。
			e.terminal = &res
		}
	}
}

// limit 返回实际生效的并发上限（≤0 按 1 处理，避免死循环）。
func (e *engine) limit() int {
	if e.concurrency <= 0 {
		return 1
	}
	return e.concurrency
}

// finishNode 在写回成功后更新账本、判定出边。
//
// 返回 (节点是否落 paused, 终态结论, 运行是否该结束)。只有「已完成」的节点才判
// 出边；没交接的结局（NodePaused）只是写原因、进暂停，不判出边。
func (e *engine) finishNode(run *Run, state *runState, n Node, iter int, row *RunNode, out nodeOutcome) (bool, runResult, bool) {
	state.NodeStatuses[n.ID] = out.Status
	state.Rounds[n.ID] = iter

	if out.Status != NodeSucceeded {
		// 没交接：落 paused + 写原因（原因由 runner 给；没给就补一句兜底）。
		reason := out.Error
		if reason == "" {
			reason = reasonNoHandoff
		}
		// 这一轮没出卡：清掉「出卡即提交」的标记，别留到下一次（下一次该按
		// 「交接前问我」的开关走）。
		delete(state.AutoSubmitHandoff, n.ID)
		return true, e.enterPaused(run, state, n, row, reason), false
	}
	e.countNode(state, n.ID)

	// 交接卡（handoff）：这一步的产出就是卡里的交接内容，走向就是卡里的 routes
	// （一个数组，可一次命中多条线）。节点开着「交接前问我」且是交互式时，停在
	// 「已暂停 · 等你确认交接」等用户点「提交到下一步」；否则自动算已提交、直接往下走。
	//
	// 终点节点（没有出边）没有「下一步」可交接：它照样被要求写交接卡（产出用
	// 卡里的内容），但不等用户点——开关只管「要往下一步走」的节点。
	hasNext := hasOutbound(e.idx, n.ID)
	// 「现在交接」（运行中的命令通道）那一轮：出卡即提交，不再停在「等你确认交接」。
	autoSubmit := false
	if state.AutoSubmitHandoff != nil {
		autoSubmit = state.AutoSubmitHandoff[n.ID]
		delete(state.AutoSubmitHandoff, n.ID)
	}
	if out.Handoff != nil {
		out.Output = out.Handoff.Content
		out.Routes = filterHandoffRoutes(e.routeLabels(n.ID), out.Handoff.Routes)
		if row != nil {
			if _, err := writeExec(
				`UPDATE workflow_run_nodes SET output = ? WHERE id = ? AND exec_seq = ?`,
				out.Output, row.ID, row.ExecSeq,
			); err != nil {
				slog.Warn("workflow: write handoff output failed", "node_row", row.ID, "err", err)
			}
		}
		if hasNext && needsHandoffConfirm(e.modeRun(run), n) && !autoSubmit {
			return true, e.enterPaused(run, state, n, row, reasonHandoffConfirm), false
		}
		// 自动提交：卡片标成已提交，直接往下走。
		settleHandoffCard(out.Handoff)
	} else if hasNext {
		// 没写交接卡（无人值守催卡到顶 / 交互式）：已暂停，等用户继续说或点
		// 「启动交接」。
		return true, e.enterPaused(run, state, n, row, reasonNoHandoff), false
	}

	// 终点节点（没有出边）不需要判定出边：它就是这一步的结论。
	if !hasNext {
		e.persistProgress(run, state)
		return false, runResult{}, false
	}

	// 已完成：判定出边。
	if end, res := e.takeEdges(run, state, n, row, out); end {
		return false, res, end
	}
	e.persistProgress(run, state)
	return false, runResult{}, false
}

// takeEdges 判定并走通一个已结束节点的出边。
//
// 返回 (是否结束运行, 结局)。没有命中且无 default 时节点落 paused（原因：
// 交出的走向没有命中任何连线）——不是失败，让模型再选一次就能恢复。
func (e *engine) takeEdges(run *Run, state *runState, n Node, row *RunNode, out nodeOutcome) (bool, runResult) {
	sig := edgeSignal{routes: out.Routes}
	taken, gerr := evaluateEdges(e.idx, n.ID, sig)
	if gerr != nil {
		e.markNoEdgeHit(run, state, n, row, gerr)
		return false, runResult{}
	}

	// 走了的边：计数、判定留痕、激活下游。
	for _, edge := range taken {
		if err := e.takeEdge(run, state, n, edge); err != nil {
			reason := err.Error()
			var ge *GraphError
			if errors.As(err, &ge) && ge.Reason != "" {
				reason = ge.Reason
			}
			return true, runResult{status: RunPaused, waitReason: WaitReasonNode, errMsg: reason}
		}
	}
	return false, runResult{}
}

// markNoEdgeHit 处理「一个出边都没命中」：节点落 paused，原因写「交出的走向
// 没有命中任何连线」，出边记为没走（下游不会被判跳过：paused 的上游不算已结束）。
func (e *engine) markNoEdgeHit(run *Run, state *runState, n Node, row *RunNode, gerr *GraphError) {
	state.NodeStatuses[n.ID] = NodePaused
	// row 为 nil 时（SubmitHandoff 从等待态直接判边）没有可改写的记录行。
	if row != nil {
		if _, err := writeExec(
			`UPDATE workflow_run_nodes SET status = 'paused', error = ? WHERE id = ? AND exec_seq = ?`,
			reasonNoEdge, row.ID, row.ExecSeq,
		); err != nil {
			slog.Warn("workflow: annotate node error failed", "err", err)
		}
	}
	e.sys(run, gerr.Msg)
	e.markNoEdgeTaken(state, n.ID)
	e.persistProgress(run, state)
}

// takeEdge 记录一条走了的边，可能激活下游或被循环上限拦下。
func (e *engine) takeEdge(run *Run, state *runState, from Node, edge *Edge) error {
	if state.Verdicts == nil {
		state.ensure()
	}
	state.Verdicts[edge.ID] = true
	state.EdgeCounts[edge.ID]++

	// 回边（收口环的那条边）：超过 maxLoops → 运行落 paused（等你处理）。上限只认回边：环里的
	// 前行边也计在 EdgeCounts 里，但用户配在回边上的循环上限不该被前行边的
	// 默认 3 次抢先撞上。
	if e.idx.isBackEdge(edge) {
		limit := e.idx.graph.effectiveMaxLoops(*edge)
		if state.EdgeCounts[edge.ID] > limit {
			msg := fmt.Sprintf("边 %s 超过循环上限 %d 次", edge.ID, limit)
			e.sys(run, msg)
			return &GraphError{Status: 0, Msg: msg, Reason: withDetail(reasonLoopLimit, edge.ID), Issues: []Issue{{EdgeID: edge.ID, Message: msg}}}
		}
	}

	// 环里的边（含回边）走通时激活目标：轮次 +1、状态回 pending。沿着环每走
	// 一圈，环上的每个节点都要重新进入，不只是收口边指向的那一个（下一轮
	// 的入口节点跑完才会把后面的节点重新激活）。
	if e.idx.isCycleEdge(edge) {
		state.Rounds[edge.To]++
		state.NodeStatuses[edge.To] = NodePending
	}

	// 跳过不是终态（规格 8.3）：一条边走通了，目标若还停在 skipped
	// （上一轮分支没选中被跳掉的），必须重新激活回 pending，否则
	// pickReady 永远不选它，流程会带着「已跳过」直接收尾。
	reentered := state.NodeStatuses[edge.To] == NodeSkipped
	if reentered {
		state.NodeStatuses[edge.To] = NodePending
	}

	to, ok := e.nodeByID[edge.To]
	if ok {
		e.streamEdgeTaken(run, from, edge, to)
		if reentered {
			e.streamReentered(run, to)
		}
	}
	return nil
}

// markNoEdgeTaken 把源节点的全部出边记为没走。
func (e *engine) markNoEdgeTaken(state *runState, nodeID string) {
	for _, edge := range e.idx.out[nodeID] {
		if _, ok := state.Verdicts[edge.ID]; !ok {
			state.Verdicts[edge.ID] = false
		}
	}
}

// view 把账本投影成就绪判定用的视图。
func (e *engine) view(state *runState) map[string]nodeView {
	v := make(map[string]nodeView, len(e.idx.nodeID))
	for _, id := range e.idx.nodeID {
		v[id] = nodeView{status: state.NodeStatuses[id], iteration: state.Rounds[id]}
	}
	return v
}

// markSkippable 把「本轮已确定跳过」的节点标 skipped，直到不再变化。
//
// 判据（规格 8.3）：节点没有任何可能激活它的入边（canActivate 为假），
// 或任一已结束的上游本身被跳过。跳过要向下游传播，所以反复扫到不再变化。
// markSkippable 在「上游全部结束」之后才判：还有源在跑时，一条没走的入边
// 不能说明分支落选（本节点可能只是还没轮到自己）。
func (e *engine) markSkippable(state *runState) bool {
	view := e.view(state)

	skippedAny := false
	for {
		changed := false
		for _, id := range e.idx.nodeID {
			if state.NodeStatuses[id] != NodePending {
				continue
			}
			// 等所有上游都结束再判：还有源在跑时，一条没走的入边只说明
			// 「还没轮到」，不是「分支落选」。
			if !allUpstreamSettledIn(e.idx, id, view) {
				continue
			}
			skip := e.shouldSkip(state, view, id)
			if skip {
				e.skipNode(state, id)
				e.streamSkippedNode(id)
				changed = true
				skippedAny = true
			}
		}
		if !changed {
			return skippedAny
		}
		view = e.view(state)
	}
}

// shouldSkip 判断一个上游已全部结束的 pending 节点是否应标跳过。
//
// 与规格 8.3 的判定表一一对应：
//   - 走过的前行入边 ≥1、无 skipped 上游 → 就绪（不跳过）；
//   - 走过的入边 0 条 → 跳过；
//   - 有 skipped 上游 → 跳过；
//   - 只有环边还没判定（轮次 0 的循环入口）→ 先不跳，等回边判定。
func (e *engine) shouldSkip(state *runState, view map[string]nodeView, id string) bool {
	for _, edge := range e.idx.in[id] {
		src := view[edge.From]
		if src.status == NodeSkipped {
			return true
		}
		if !src.status.IsSettled() {
			continue
		}
		// 有一条走了就不跳过。源已结束却没有该边的判定按「没走」处理，继续看下一条。
		if state.Verdicts[edge.ID] {
			return false
		}
	}
	// 源都已结束、一条都没走 → 跳过（判定表第一行）。
	return true
}

// allUpstreamSettledIn 报告节点的所有上游是否都已结束（含被跳过）。
func allUpstreamSettledIn(idx *graphIndex, id string, view map[string]nodeView) bool {
	for _, edge := range idx.in[id] {
		if !view[edge.From].status.IsSettled() {
			return false
		}
	}
	return true
}

// pickReady 返回当前可以执行的节点（P1 串行只取第一个）。
func (e *engine) pickReady(view map[string]nodeView, state *runState) []string {
	var ready []string
	for _, id := range e.idx.nodeID {
		if view[id].status != NodePending {
			continue
		}
		if !e.readyThisRound(id, view, state) {
			continue
		}
		if !canActivateIn(e.idx, id, state) {
			continue
		}
		ready = append(ready, id)
	}
	return ready
}

// readyThisRound 返回「本轮该等的入边」是否已经到齐并走了至少一条。
//
// 入口节点恒就绪。普通节点第 0 轮等前行入边、第 N 轮等回边入边。
func (e *engine) readyThisRound(id string, view map[string]nodeView, state *runState) bool {
	if len(e.idx.in[id]) == 0 {
		return true
	}
	round := state.Rounds[id]
	for _, edge := range e.idx.in[id] {
		isCycle := e.idx.isCycleEdge(edge)
		// 第 0 轮不等的环边属于未来的循环（validateGraph 保证至少一个无入边的
		// 入口节点，所以这一轮不需要它）；第 N 轮只等把它送回来的环边。
		if round == 0 && isCycle {
			continue
		}
		if round > 0 && !isCycle {
			continue
		}
		src := view[edge.From]
		if src.status == NodeSkipped {
			return false
		}
		if !src.status.IsSettled() {
			return false
		}
		if state.Verdicts[edge.ID] {
			return true
		}
	}
	return false
}

// canActivateIn 报告节点是否还有机会被激活（决定它会不会被跳过）。
//
//   - 入口节点恒可；
//   - 轮次 0：入边里至少有一条走了，**或者还有没判定的入边**（源还没跑完，
//     也就谈不上「分支落选」）；
//   - 轮次 > 0（被回边激活过）：那条回边本轮走过——它才是「重新进入」。
//
// 真正的「落选」由 markSkippable 叠加「上游都已结束」的条件才成立。
// **判了就取**：只要有一条入边已判定且走了，就没有落选。不能只在「这一轮
// 该看的方向」里找：第 0 轮时那条唯一走过的入边可能偏偏是环边（二元互指
// 的图里两条边都在环里），按方向过滤会把它排除掉，节点就被永远判成跳过。
// canActivateIn 报告节点本轮还有没有机会被激活（决定它会不会被跳过）。
//
// 只看**本轮该等的入边**：第 0 轮看前行边（源在入口一侧），第 N 轮（被回边
// 重新激活）看回边。判了就取：任何一条已判定且走了的入边都算激活；一条都
// 没判定的入边说明源还没跑完，也就谈不上「分支落选」——交给 markSkippable
// 的「上游都已结束」条件兜住。
func canActivateIn(idx *graphIndex, id string, state *runState) bool {
	if len(idx.in[id]) == 0 {
		return true
	}
	round := state.Rounds[id]
	for _, edge := range idx.in[id] {
		if round == 0 && idx.isCycleEdge(edge) {
			continue
		}
		if round > 0 && !idx.isCycleEdge(edge) {
			continue
		}
		taken, judged := state.Verdicts[edge.ID]
		if taken || !judged {
			return true
		}
	}
	return false
}

// streamSkippedNode 写跳过消息。
func (e *engine) streamSkippedNode(id string) {
	n, ok := e.nodeByID[id]
	if !ok {
		return
	}
	e.streamSkipped(&Run{SessionID: e.runSessionID}, n)
}

// skipNode 把节点标 skipped（跳过仍可被后续回边重新激活）。
//
// 一并清掉这个节点的「续跑 / 人工补充」标记：它们描述的是**这一次**待启动的
// 上下文，节点既然被跳过（这一轮不跑），留着会让它之后被回边重新激活时错用
// 上一次的短提示词。
func (e *engine) skipNode(state *runState, id string) {
	state.NodeStatuses[id] = NodeSkipped
	e.countNode(state, id)
	delete(state.Resume, id)
	delete(state.Manual, id)
	delete(state.AutoSubmitHandoff, id)
	for _, edge := range e.idx.out[id] {
		if _, ok := state.Verdicts[edge.ID]; !ok {
			state.Verdicts[edge.ID] = false
		}
	}
}

// countNode 把节点计入进度分子（只增不减）。
func (e *engine) countNode(state *runState, id string) {
	if state.Counted[id] {
		return
	}
	state.Counted[id] = true
}

// tryEnd 判断运行是否该结束（没有就绪、没有在跑）。
//
// 判据：全部节点 ∈ {succeeded, skipped} → RunSucceeded；有 paused 节点（其余
// 都已结束）→ RunPaused（wait_reason = node，等你处理）；还有 pending 返回 false。
func (e *engine) tryEnd(state *runState) (runResult, bool) {
	var unsettled []string
	paused := 0
	for _, id := range e.idx.nodeID {
		switch state.NodeStatuses[id] {
		case NodeSucceeded, NodeSkipped:
		case NodePaused:
			paused++
		default:
			unsettled = append(unsettled, id)
		}
	}
	if len(unsettled) > 0 {
		return runResult{}, false
	}
	if paused > 0 {
		// 原因带第一条 paused 节点的 error（状态条/小结直接显示它）。
		msg := ""
		for _, id := range e.idx.nodeID {
			if state.NodeStatuses[id] != NodePaused {
				continue
			}
			if row, err := latestRunNode(e.runID, id, state.Rounds[id]); err == nil && row != nil && row.Error != "" {
				msg = row.Error
			}
			break
		}
		return runResult{status: RunPaused, waitReason: WaitReasonNode, errMsg: msg}, true
	}
	return runResult{status: RunSucceeded}, true
}

// stuckOnPending 处理「没有就绪、但仍有 pending 节点」的异常收尾。
//
// 典型场景：上游被暂停（没交接）但下游因为「至少一条入边走了」永远不就绪，
// 或者依赖成环。有 paused 节点时运行落 paused（等用户处理），不再把 pending
// 节点标成 skipped；没有 paused 时才按「调度卡住」收尾。
func (e *engine) stuckOnPending(state *runState) (runStatus RunStatus, msg string) {
	// pending 节点永远就绪不了（成环等异常）：标跳过，再判结束。
	for _, id := range e.idx.nodeID {
		if state.NodeStatuses[id] == NodePending {
			state.NodeStatuses[id] = NodeSkipped
			e.countNode(state, id)
		}
	}
	if res, end := e.tryEnd(state); end {
		return res.status, res.errMsg
	}
	return RunPaused, reasonStuck
}

// buildPrompt 解析变量，得到节点的输入提示词。
func (e *engine) buildPrompt(run *Run, n Node, state *runState) (string, error) {
	if n.Prompt == "" {
		return "", nil
	}
	outputs := make(map[string]string, len(e.idx.nodeID))
	for _, id := range e.idx.nodeID {
		if out, ok := latestNodeOutput(e.runID, id); ok {
			outputs[id] = out
		}
	}
	var incoming []string
	for _, edge := range e.idx.in[n.ID] {
		if state.Verdicts[edge.ID] {
			incoming = append(incoming, edge.From)
		}
	}
	return resolvePrompt(n.Prompt, varResolver{
		idx:         e.idx,
		input:       run.Input,
		outputs:     outputs,
		incoming:    incoming,
		manual:      run.State.Manual[n.ID],
		round:       state.Rounds[n.ID] + 1,
		trigger:     run.Trigger,
		projectPath: e.projectPath,
		now:         clockNow(),
	})
}

// buildNodePrompt 在变量替换之后追加「可选标签」说明（规格 8.2 的 route 边）。
//
// 追加放在替换之后：{{input}} 里可能自带标签格式，替换前看不出用户写过，
// 替换后再判重就能避免同一段说明出现两次。
func (e *engine) buildNodePrompt(run *Run, n Node, state *runState) (string, error) {
	prompt, err := e.buildPrompt(run, n, state)
	if err != nil {
		return "", err
	}
	prompt = injectHandoffNote(prompt, e.routeLabels(n.ID))
	return appendNoAskNote(prompt, e.modeRun(run), n), nil
}

// noAskNoteFor 返回这个节点这一轮该追加的「不要提问」说明（空 = 允许提问）。
//
// 两种来源：本次运行无人值守（最高约束，压过节点开关），或节点自己的
// 「允许提问」开关关着（只在交互式运行下才需要看它）。
func noAskNoteFor(run *Run, n Node) string {
	if run != nil && run.Unattended {
		return unattendedNote
	}
	if !nodeAllowsQuestion(n) {
		return nodeNoAskNote
	}
	return ""
}

// unattendedNote 是无人值守模式追加给模型的一句要求。
//
// 无人值守时没人能回答提问卡片，引擎也不会把提问识别成等待；与其让卡片画出来
// 没人答，不如直接要求模型别问、按最合理的假设继续（与群聊无人值守同一口径）。
const unattendedNote = "本次运行是无人值守模式：" + service.UnattendedNoAskNote

// nodeNoAskNote 是交互式运行里「允许提问」关掉的节点追加的一句要求。
const nodeNoAskNote = "这个步骤不允许向用户提问：" + service.UnattendedNoAskNote

// appendNoAskNote 在不能提问的节点提示词末尾追加说明（已写过的不重复追加）。
func appendNoAskNote(prompt string, run *Run, n Node) string {
	note := noAskNoteFor(run, n)
	if note == "" || strings.Contains(prompt, note) {
		return prompt
	}
	if prompt == "" {
		return note
	}
	return prompt + "\n\n" + note
}

// resumeOpening 是短提示词的开头一句（按续跑原因取）。
//
// 三种都是「同一次执行的延续」：用户回答了提问、用户看了交接内容后接着聊
// （不点交接卡）、暂停 / 服务重启后点了继续。任务书已经在模型那边的上下文里，
// 所以只给一句开头。没写卡 / 卡坏 / 走向没命中这类暂停原因走 "nudge"，发的是
// 催卡提示（handoffNudgeText / handoffRepairNudgeText），不走这里。
func resumeOpening(reason string) string {
	switch reason {
	case resumeReasonAnswer:
		return "继续这一步。用户已回答你的提问，回答如下："
	case resumeReasonChat:
		return "继续这一步。用户看了你的产出后接着说（按它改，改完再交出一张交接卡）："
	default:
		return "请从刚才中断的位置继续执行。"
	}
}

// buildResumePrompt 是「接回同一次执行」时发的短提示词。
//
// 模型的后端会话（external_session_id）还在，任务书已经在它的上下文里，
// 这里只发：一句开头 + 人工补充 + 交接卡说明。交接卡说明必须照旧追加——
// 不追加的话模型下一轮不再写交接卡，这一步就交不出去。
//
// reason = "nudge" 时（暂停原因是没写卡 / 卡坏 / 走向没命中 / 等你回答 / 等你确认）
// 发的是催卡提示，与「启动交接」同一份；detail 非空（交接卡格式不对的原因）时带
// 上它，用「重新输出一张合法卡」那版。
func (e *engine) buildResumePrompt(run *Run, n Node, reason, detail string) string {
	if reason == resumeReasonNudge {
		prompt := handoffNudgeText()
		if strings.TrimSpace(detail) != "" {
			prompt = handoffRepairNudgeText(detail)
		}
		if spec := e.routeLabels(n.ID); len(spec.prompts) > 0 {
			prompt += "\n\n" + routeTable(spec)
		}
		return appendNoAskNote(prompt, e.modeRun(run), n)
	}
	prompt := resumeOpening(reason)
	if manual := strings.TrimSpace(run.State.Manual[n.ID]); manual != "" {
		prompt += "\n\n人工补充：\n" + clipText(manual, maxManualChars)
	}
	prompt = injectHandoffNote(prompt, e.routeLabels(n.ID))
	return appendNoAskNote(prompt, e.modeRun(run), n)
}

// launchDecision 描述这次启动的「会话归属」：接回哪条节点会话、发哪种提示词。
//
// 一次节点执行 = 一条普通会话。只有三种情况是「同一次执行的延续」：用户回答
// 了提问、接着聊、暂停 / 服务重启后点了继续 —— 它们沿用那条记录上的会话，发的
// 也是短提示词（任务书已经在模型上下文里）。其余（首次、循环回边）都是全新的
// 一次执行、全新的一条会话，必须重拼完整任务书。
type launchDecision struct {
	// sessionID 这次要接回的节点会话（空 = 新开一条）。
	sessionID string
	// resumeReason 空 = 发完整任务书；"answer" / "chat" / "restart" / "nudge" = 发短提示词。
	resumeReason string
	// resumeDetail 随 resumeReason 带的一句补充（交接卡格式不对的具体原因）。
	resumeDetail string
	// row 是续跑时复用的那条节点记录（nil = 新开一条）。
	row *RunNode
}

// decideLaunch 判定这次启动是「接回同一次执行」还是「新的一次执行」。
//
// 标记会被消费掉（delete），下一次启动就回到完整任务书。复用不了原会话
// （会话被清理、或它的后端会话 id 已经没了 → 续不上）时退回完整任务书。
func (e *engine) decideLaunch(state *runState, nodeID string) launchDecision {
	reason := state.Resume[nodeID]
	detail := state.ResumeDetail[nodeID]
	delete(state.Resume, nodeID)
	delete(state.ResumeDetail, nodeID)
	if reason == "" {
		return launchDecision{}
	}
	row, err := latestNodeWithSession(e.runID, nodeID)
	if err != nil || row == nil || row.SessionID == "" || !nodeSessionAlive(row.SessionID) {
		return launchDecision{}
	}
	if store.GetExternalSessionID(row.SessionID) == "" && !builtinSessionCanResume(row.SessionID) {
		// 后端会话已经没了：模型手里没有任务书，必须重发完整版。
		return launchDecision{}
	}
	return launchDecision{sessionID: row.SessionID, resumeReason: reason, resumeDetail: detail, row: row}
}

// builtinSessionCanResume 报告内置专家（进程内）的节点会话能否接着聊。
//
// 内置专家不落 external_session_id：它每轮从自己的 chat_history 重放上下文
// （见 service.buildBuiltinHistory）。所以「有没有记忆」看的是这条会话里是否
// 已经有助手回复，而不是后端会话 id。外部 CLI / ACP 仍然以 external id 为准。
func builtinSessionCanResume(sessionID string) bool {
	return service.GetSessionBackend(sessionID) == "builtin" && service.SessionHasAssistant(sessionID)
}

// nodePromptFor 决定这次节点启动发什么提示词：接回同一次执行时发短提示词，
// 其余（新的一次执行）重拼完整任务书。
func (e *engine) nodePromptFor(run *Run, n Node, state *runState, d launchDecision) (string, error) {
	if d.resumeReason != "" {
		return e.buildResumePrompt(run, n, d.resumeReason, d.resumeDetail), nil
	}
	return e.buildNodePrompt(run, n, state)
}

// startNodeRow 为一次节点执行分配 exec_seq 并插入记录。
//
// exec_seq 取「同节点同轮的最大值 + 1」；插入后 status=running。
func (e *engine) startNodeRow(n Node, iter int, state *runState) (*RunNode, error) {
	prev, err := latestRunNode(e.runID, n.ID, iter)
	if err != nil {
		return nil, err
	}
	seq := 0
	if prev != nil {
		seq = prev.ExecSeq + 1
	}
	row := &RunNode{
		RunID:     e.runID,
		NodeID:    n.ID,
		NodeName:  n.Name,
		NodeType:  string(n.Type),
		AgentID:   n.AgentID,
		Model:     n.Model,
		Iteration: iter,
		ExecSeq:   seq,
		Status:    NodeRunning,
		SessionID: "",
		StartedAt: now(),
	}
	if err := insertRunNode(row); err != nil {
		return nil, err
	}
	state.NodeStatuses[n.ID] = NodeRunning
	broadcastRunUpdate(e.runID)
	return row, nil
}

// touchSession 刷新会话行的 updated_at，让运行行浮到会话列表前面。
func touchSession(sessionID string) {
	if _, err := store.WriteExec(`UPDATE chat_sessions SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, sessionID); err != nil {
		slog.Warn("workflow: touch session failed", "session", sessionID, "err", err)
	}
}

// persistProgress 把进度冗余列与账本写回 run 行，并刷新运行会话的 updated_at。
func (e *engine) persistProgress(run *Run, state *runState) {
	// 结算非等待时长并判定总时长上限（规格 9.7）。等待中不累加。
	nowT := clockNow()
	settleActive(state, nowT)
	if e.terminal == nil && run.Status == RunRunning && runTimedOut(state, nowT, &run.Snapshot) {
		// 只在调度仍在跑时判：等待态由 scheduleWaitTimeout 管。
		e.terminal = &runResult{status: RunPaused, waitReason: WaitReasonNode, errMsg: reasonRunTimeout}
	}

	// 快照账本：写库只读 run.State，之后调度继续改的仍是 engine 持有的那份
	// 指针（e.state），两边保持同一份数据。
	snapshot := *state
	snapshot.ensure()
	run.State = snapshot

	done, skipped := 0, 0
	for _, id := range e.idx.nodeID {
		switch state.NodeStatuses[id] {
		case NodeSucceeded:
			done++
		case NodeSkipped:
			done++
			skipped++
		}
	}
	maxRound := 0
	for _, r := range state.Rounds {
		if r > maxRound {
			maxRound = r
		}
	}
	cur := e.currentNodeName(state)
	run.DoneNodes, run.SkippedNodes, run.Round, run.CurrentNode = done, skipped, maxRound, cur
	up := runUpdate{
		DoneNodes:    &done,
		SkippedNodes: &skipped,
		Round:        &maxRound,
		CurrentNode:  &cur,
		State:        state,
	}
	if err := updateRun(e.runID, up); err != nil {
		slog.Warn("workflow: persist progress failed", "run", e.runID, "err", err)
	}
	// 让会话行浮到列表前面（规格 11.4）。
	if run.SessionID != "" {
		touchSession(run.SessionID)
	}
}

// currentNodeName 返回当前在跑（或卡住）的节点名。
func (e *engine) currentNodeName(state *runState) string {
	for _, id := range e.idx.nodeID {
		if state.NodeStatuses[id] == NodeRunning {
			return e.nodeByID[id].Name
		}
	}
	for _, id := range e.idx.nodeID {
		if state.NodeStatuses[id] == NodePaused {
			return e.nodeByID[id].Name
		}
	}
	return ""
}

// hasOutbound 报告节点是否有出边。
func hasOutbound(idx *graphIndex, nodeID string) bool {
	return len(idx.out[nodeID]) > 0
}

// finishEngineRun 落库终态并广播一次 done（整条运行只发一次）。
func finishEngineRun(run *Run, res runResult) {
	status := res.status
	up := runUpdate{Status: &status, State: &run.State, Error: &res.errMsg}
	if status.IsClosed() {
		fin := now()
		up.FinishedAt = &fin
	}
	if err := updateRun(run.ID, up); err != nil {
		slog.Warn("workflow: finish run failed", "run", run.ID, "err", err)
	}
	run.Status = res.status
	emitRunDone(run.SessionID)
}

// emitRunDone 通知前端整条运行结束（群聊 drain 循环的 markDoneAndSendFinal 同义）。
func emitRunDone(sessionID string) {
	streamHooks.done(sessionID)
}

// startRunClock 让「运行总时长」从此刻起计（P1 只写账本字段）。
func startRunClock(state *runState) {
	state.ensure()
	if state.WaitStartedAt == "" {
		state.WaitStartedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

// needsHandoffConfirm 报告这一步写出交接卡后要不要停下来等用户点「提交到下一步」。
//
// 两个条件都满足才停：这次运行是交互式（Unattended=false），且这个节点
// 开着「交接前问我」（节点级开关，缺省关）。无人值守是最高约束，一开就
// 压过节点开关，交接卡自动提交。
func needsHandoffConfirm(run *Run, n Node) bool {
	return run != nil && !run.Unattended && nodeConfirmsHandoff(n)
}

// ── 运行中（部分暂停）的动作命令通道 ──────────────────────────────────────
//
// 账本（run.State）只由 drive 协程写：运行还在跑时（status=running，有节点停住
// 等你处理），外部直接改库会被引擎手里的内存账本覆盖。所以这四个动作发进引擎，
// 由引擎在调度循环里自己改账本、下一拍重新算就绪。

type cmdKind int

const (
	cmdAnswer cmdKind = iota + 1
	cmdSubmitHandoff
	cmdStartHandoff
	cmdResumeNode
)

type runCommand struct {
	kind      cmdKind
	nodeID    string
	answer    string
	content   string
	routes    []string
	sessionID string
	cardID    string
	reply     chan cmdResult
}

type cmdResult struct{ err error }

// handleCommand 在调度协程里处理一条命令并回复。
//
// 回复先于收尾：命令已经改完账本（可能把运行推到了终态，例如提交交接卡后撞上
// 循环上限），回复要立刻发出去——drainRunning 要等在跑的节点收尾（可能很久），
// 不能让它把调用方拖到超时（超时后 HTTP 回 409 但账本其实已经改了）。
func (e *engine) handleCommand(ctx context.Context, run *Run, state *runState, cmd runCommand) {
	res := cmdResult{}
	if ctx.Err() != nil {
		res.err = &GraphError{Status: 409, Msg: errRunStateChanged}
	} else {
		res.err = e.applyCommand(run, state, cmd)
		if res.err == nil {
			e.persistProgress(run, state)
		}
	}
	if cmd.reply != nil {
		select {
		case cmd.reply <- res:
		default:
		}
	}
	if res.err == nil && e.terminal != nil {
		// 命令把运行推到了终态：把在跑的节点收尾（drive 下一拍会带着 e.terminal 返回）。
		e.drainRunning(run, state)
	}
}

// applyCommand 执行一条命令：只认账本里 paused 的那一步（其余一律拒绝，让调用方
// 刷新后重试）。
func (e *engine) applyCommand(run *Run, state *runState, cmd runCommand) error {
	if state.NodeStatuses[cmd.nodeID] != NodePaused {
		return errRunError("这一步不在暂停状态，请刷新后再试", cmd.nodeID)
	}
	switch cmd.kind {
	case cmdAnswer:
		if strings.TrimSpace(cmd.answer) == "" {
			return &GraphError{Status: 400, Msg: "answer is empty"}
		}
		row, _ := latestNodeWithSession(run.ID, cmd.nodeID)
		if row != nil && row.SessionID != "" {
			emitNodeUser(runProjectPath(run), run.SessionID, row.SessionID, cmd.answer)
		} else {
			emitUser(runProjectPath(run), run.SessionID, cmd.answer)
		}
		// 节点这一轮交出过交接卡 → 用户是在对交接内容提意见（"chat"）；否则是回答提问。
		reason := resumeReasonAnswer
		if row != nil && row.MessageID > 0 && row.SessionID != "" {
			if handoffFromMessage(row.SessionID, row.MessageID) != nil {
				reason = resumeReasonChat
			}
		}
		appendManual(run, cmd.nodeID, cmd.answer)
		markResume(run, cmd.nodeID, reason)
		state.NodeStatuses[cmd.nodeID] = NodePending
		// 用户主动接着跑：累计计时清零、清掉等待锚点（与 AnswerQuestion 的暂停路径同口径）。
		resetClock(run)
		return nil
	case cmdSubmitHandoff:
		return e.submitHandoffCommand(run, state, cmd)
	case cmdStartHandoff, cmdResumeNode:
		// 两者同一件事：按暂停原因选提示词，把这一步放回 pending 让调度拉起。
		row, _ := latestNodeWithSession(run.ID, cmd.nodeID)
		errMsg := ""
		if row != nil {
			errMsg = row.Error
		}
		markResumeForPauseReason(run, cmd.nodeID, errMsg)
		state.NodeStatuses[cmd.nodeID] = NodePending
		if cmd.kind == cmdStartHandoff {
			// 「现在交接」在暂停态是「出卡即提交」；命令通道这里同样标记这一轮
			// 出卡后自动提交（不等「交接前问我」再确认一次）。
			state.ensure()
			state.AutoSubmitHandoff[cmd.nodeID] = true
		}
		resetClock(run)
		return nil
	}
	return &GraphError{Status: 400, Msg: "unknown command"}
}

// submitHandoffCommand 是运行中（部分暂停）的「提交到下一步」：这一步成功、判定
// 出边，其余收尾交给调度循环（与 submitHandoffPaused 同一套落库，只是不再自己
// StartRun —— 调度协程本来就活着）。
func (e *engine) submitHandoffCommand(run *Run, state *runState, cmd runCommand) error {
	n, ok := e.nodeByID[cmd.nodeID]
	if !ok {
		return errNotFound
	}
	if cmd.sessionID != "" && cmd.cardID != "" {
		settleSubmittedCard(cmd.sessionID, cmd.cardID)
	}
	var row *RunNode
	if latest, rerr := latestRunNode(run.ID, cmd.nodeID, state.Rounds[cmd.nodeID]); rerr == nil && latest != nil {
		row = latest
		if _, werr := writeExec(
			`UPDATE workflow_run_nodes SET status = 'succeeded', output = ?, error = '', finished_at = ? WHERE id = ? AND exec_seq = ? AND status = 'paused'`,
			cmd.content, now(), row.ID, row.ExecSeq,
		); werr != nil {
			slog.Warn("workflow: mark node handed off failed", "node_row", row.ID, "err", werr)
		}
	}
	state.NodeStatuses[cmd.nodeID] = NodeSucceeded
	e.countNode(state, cmd.nodeID)

	out := nodeOutcome{Status: NodeSucceeded, Output: cmd.content, Routes: filterHandoffRoutes(e.routeLabels(cmd.nodeID), cmd.routes)}
	if hasOutbound(e.idx, cmd.nodeID) {
		if end, res := e.takeEdges(run, state, n, row, out); end {
			e.terminal = &res
		}
	}
	return nil
}
