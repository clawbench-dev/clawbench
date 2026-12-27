package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// review_fixes_test.go 钉住 2026-12-27 评审里修掉的几个行为（S4 / S5 / S6 / M1 / M3 / M7）。

// ---------------------------------------------------------------------------
// S4：运行中切无人值守立即生效
// ---------------------------------------------------------------------------

// 运行跑着的时候切到无人值守，后面这几处判断都要看到新值：节点启动时
// Interactive / AskAllowed / Unattended / AutoApprove、交接卡要不要等用户点、
// 提示词里的「不要提问」说明。以前引擎读的是启动那一刻的 *Run（调度协程手里
// 的指针），SetRunUnattended 只改 DB 与它自己 getRun 拿到的那份副本。
func TestEngine_SetRunUnattendedDuringRunTakesEffect(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)

	// s → a → b，a 开着「交接前问我」：交互式下 a 写完交接卡会停下来。
	g := withHandoffConfirm(agentGraph("s", "a", "b"), "a")
	run := &Run{
		ID: "r_switch", WorkflowID: "wf", WorkflowName: "切换", Snapshot: g, Status: RunRunning,
		SessionID: "sess_switch", TotalNodes: len(g.Nodes), Unattended: false,
	}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": handoffOutcome("s 的交接"),
		"a": handoffOutcome("a 的交接", "ea"),
		"b": handoffOutcome("b 的交接"),
	}}
	e := newInteractiveEngine(t, run, exec)
	// s 跑完后（调度协程正跑着）把这次运行切成无人值守。
	inner := exec.run
	e.execute = func(ctx context.Context, st nodeStart) nodeOutcome {
		out := inner(ctx, st)
		if st.Node.ID == "s" {
			require.NoError(t, SetRunUnattended(run.ID, true))
		}
		return out
	}

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status, "切成无人值守后不该再停在交接确认点")
	require.Equal(t, []string{"s", "a", "b"}, exec.called())
	// 切换之后启动的节点拿到的就是无人值守模式（不是启动那一刻的交互式）。
	starts := exec.started()
	var aStart, bStart nodeStart
	for _, st := range starts {
		switch st.Node.ID {
		case "a":
			aStart = st
		case "b":
			bStart = st
		}
	}
	require.False(t, aStart.Interactive, "切无人值守后启动的节点不再用交互模式")
	require.False(t, aStart.AskAllowed)
	require.True(t, aStart.Unattended)
	require.True(t, bStart.Unattended)

	// 内存里的现取值也改了（running 中切完立即生效靠它）。
	require.True(t, currentRunUnattended(run))
	// 落库也带上了。
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.True(t, got.Unattended)
}

// ---------------------------------------------------------------------------
// S5：重启恢复（interrupted）与账本同步
// ---------------------------------------------------------------------------

// 重启时只把 running 的运行标 interrupted，节点记录与账本都按 run_id 收口：
// 仍在 waiting_input 的运行里那个正等用户回答的节点不能被误改成 interrupted。
func TestMarkRunningRunsInterrupted_ScopedToRunningRuns(t *testing.T) {
	useFixtureDB(t)

	// 一条 running 的运行（节点在跑、账本里也写着 running）。
	interrupted := &Run{ID: "r_run", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, SessionID: "s1"}
	interrupted.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning}
	require.NoError(t, insertRun(interrupted))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_run", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "ns1",
	}))

	// 另一条正停在 waiting_input 的运行：它的节点记录与账本都不能被动。
	waiting := &Run{ID: "r_wait", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunWaitingInput, SessionID: "s2"}
	waiting.State.NodeStatuses = map[string]NodeStatus{"a": NodeWaitingInput}
	require.NoError(t, insertRun(waiting))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_wait", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeWaitingInput, SessionID: "ns2",
	}))

	n, err := markRunningRunsInterrupted()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	got, err := getRun("r_run")
	require.NoError(t, err)
	require.Equal(t, RunInterrupted, got.Status)
	require.Equal(t, NodeInterrupted, got.State.NodeStatuses["a"], "账本里的 running 要同步成 interrupted")
	row, err := latestRunNode("r_run", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeInterrupted, row.Status)

	stillWaiting, err := getRun("r_wait")
	require.NoError(t, err)
	require.Equal(t, RunWaitingInput, stillWaiting.Status)
	require.Equal(t, NodeWaitingInput, stillWaiting.State.NodeStatuses["a"], "别的运行的账本不能被动")
	waitRow, err := latestRunNode("r_wait", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeWaitingInput, waitRow.Status, "别的运行的节点记录不能被误改成 interrupted")
}

// 重启后账本里节点仍写着 running（节点执行到一半被中断）时，点「继续」必须能
// 推进：以前 ResumeRun 的白名单漏了 NodeRunning，就绪判定找不到任何 pending 节点，
// 整条运行被判成「调度卡住：没有任何节点可以推进」。
func TestResumeRun_HandlesRunningNodeInState(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	run := &Run{
		ID: "r_running_node", WorkflowID: "wf", WorkflowName: "重启恢复", Snapshot: agentGraph("a", "b"),
		Status: RunInterrupted, SessionID: "sess_running_node", TotalNodes: 2, Unattended: true,
		ProjectID: 0, ProjectPath: project,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "ns_a",
	}))

	_, err := ResumeRun(run.ID)
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, 2, done.DoneNodes)
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["b"])
}

// ---------------------------------------------------------------------------
// S6：取消 / 等待超时要把账本里的等待节点一并收尾
// ---------------------------------------------------------------------------

// 等待态取消后，账本里的节点不能还留着 waiting_input：SubmitHandoff 的
// waitingNodeID 读账本，留着它就会把之后任意节点会话里的交接卡永久拒掉。
func TestCancelRun_WaitingStateClearsLedgerAndUnblocksHandoff(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	g := handoffGraph() // s → a → b，a 开着「交接前问我」
	run := &Run{
		ID: "r_cancel_wait", WorkflowID: "wf", WorkflowName: "取消等待", Snapshot: g,
		Status: RunWaitingInput, SessionID: "sess_cancel_wait", TotalNodes: len(g.Nodes), ProjectID: 0, ProjectPath: project,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingInput, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeWaitingInput, SessionID: "node_a",
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-a", "a 的交接", "ea"))

	require.NoError(t, CancelRun(run.ID))
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunCancelled, got.Status)
	require.NotEqual(t, NodeWaitingInput, got.State.NodeStatuses["a"], "取消后账本里的等待节点必须收尾")
	require.Equal(t, NodeFailed, got.State.NodeStatuses["a"])
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeFailed, row.Status)
	require.Equal(t, "", waitingNodeID(got), "账本里不该再有任何等待节点")

	// 之后在这条运行的节点会话里点交接卡：不再被「运行正停在别的节点」拒掉
	// （运行已终态，走的是「从这一步重跑」那条路）。
	reason := SubmitHandoff("node_a", "card-a")
	require.NotContains(t, reason, "运行正停在别的节点")
	// 提交被接受就会把运行拉回 running 再起调度：等它收尾，别把调度协程留给下一个用例。
	waitRunSettled(t, run.ID)
}

// 定时运行等待超时：节点记录与账本都要收尾（以前只 setRunStatusIf，两处都不碰）。
func TestOnWaitTimeout_ClosesNodesAndLedger(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	run := &Run{
		ID: "r_timeout", WorkflowID: "wf", WorkflowName: "超时", Snapshot: handoffGraph(),
		Status: RunWaitingInput, SessionID: "sess_timeout", TotalNodes: 3,
		ProjectID: 0, ProjectPath: project, Trigger: TriggerCron, TriggerRef: "9",
	}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingInput, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeWaitingInput, SessionID: "node_to",
	}))

	oldSettle := settleTaskHook
	var settled []string
	settleTaskHook = func(r *Run, _ runResult) { settled = append(settled, r.ID) }
	t.Cleanup(func() { settleTaskHook = oldSettle })

	onWaitTimeout(run.ID)

	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunFailed, got.Status)
	require.Equal(t, NodeFailed, got.State.NodeStatuses["a"], "超时后账本里的等待节点要收尾")
	require.Equal(t, "", waitingNodeID(got))
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeFailed, row.Status, "超时后节点记录也要收尾")
	require.Equal(t, []string{run.ID}, settled)
}

// ---------------------------------------------------------------------------
// M1：StartRun 的源状态闸门不再收 paused
// ---------------------------------------------------------------------------

// 暂停的运行不能被普通 StartRun 悄悄拉起来（那样会绕过「未完成节点回 pending」
// 那一步）；继续只能走 ResumeRun，它自己先把 paused 抢成 running。
func TestStartRun_DoesNotStartPausedRun(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	run := &Run{
		ID: "r_paused_gate", WorkflowID: "wf", WorkflowName: "闸门", Snapshot: agentGraph("a"),
		Status: RunPaused, SessionID: "sess_paused_gate", TotalNodes: 1, Unattended: true,
		ProjectID: 0, ProjectPath: project,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePending}
	require.NoError(t, insertRun(run))

	StartRun(run)
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status, "StartRun 不能把暂停的运行拉起来")
	require.False(t, engineRegistryHas(run.ID), "不该留下调度协程")
	require.Empty(t, got.FinishedAt, "不该被跑完")

	// ResumeRun 仍然能继续它。
	_, err = ResumeRun(run.ID)
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
}

// ---------------------------------------------------------------------------
// M3：N 节点恢复只发一条 workflow_run_update
// ---------------------------------------------------------------------------

// 恢复一条多节点运行：整批重置节点不广播，状态闸门那一次写才广播一次。
// （用占位句柄挡掉调度协程，免得它自己再发帧。）
func TestResumeRun_BroadcastsOnceForManyNodes(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	run := &Run{
		ID: "r_many", WorkflowID: "wf", WorkflowName: "多节点", Snapshot: agentGraph("a", "b", "c"),
		Status: RunPaused, SessionID: "sess_many", TotalNodes: 3, Unattended: true,
		ProjectID: 0, ProjectPath: project,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning, "b": NodeInterrupted, "c": NodePending}
	require.NoError(t, insertRun(run))
	for _, id := range []string{"a", "b", "c"} {
		require.NoError(t, insertRunNode(&RunNode{
			RunID: run.ID, NodeID: id, NodeName: id, NodeType: "agent", Status: NodeRunning, SessionID: "ns_" + id,
		}))
	}

	// 占位句柄：StartRun 看到 registry 里已有就会直接返回，不起调度协程。
	done := make(chan struct{})
	close(done)
	engineRegistry.Lock()
	engineRegistry.runs[run.ID] = &runHandle{cancel: func() {}, done: done}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, run.ID)
		engineRegistry.Unlock()
	})

	frames := captureRunFrames(t)
	*frames = nil

	_, err := ResumeRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, []string{run.ID}, runIDsOf(*frames), "N 节点恢复只该发一条 workflow_run_update")

	// 节点记录都被重置成 pending 了（整批一次 UPDATE）。
	for _, id := range []string{"a", "b", "c"} {
		row, rerr := latestRunNode(run.ID, id, 0)
		require.NoError(t, rerr)
		require.Equal(t, NodePending, row.Status, "节点 %s 的记录应回 pending", id)
	}
}

// ---------------------------------------------------------------------------
// M7：按 execId 定位到那一次执行的会话
// ---------------------------------------------------------------------------

// 同一个节点跑过多轮时，点开较早那次执行发消息要落到那条执行自己的会话，
// 不能写进最新那条。给了 execId 就按那条执行记录定位。
func TestChatWithNode_LocatesSessionByExecID(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	run := &Run{
		ID: "r_exec_id", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunSucceeded,
		ProjectID: 0, SessionID: "sess_exec_id", ProjectPath: project,
	}
	require.NoError(t, insertRun(run))
	oldRow := &RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Iteration: 0, ExecSeq: 0,
		Status: NodeSucceeded, SessionID: "node_old", AgentID: "ghost-old",
	}
	newRow := &RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Iteration: 1, ExecSeq: 0,
		Status: NodeSucceeded, SessionID: "node_new", AgentID: "ghost-new",
	}
	require.NoError(t, insertRunNode(oldRow))
	require.NoError(t, insertRunNode(newRow))

	// 不给 execId：回落最新那次执行（ghost-new）。
	err := ChatWithNode(run.ID, "a", "hi", nil, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ghost-new")

	// 给了较早那次执行的 id：定位到它的会话（ghost-old），不是最新那条。
	err = ChatWithNode(run.ID, "a", "hi", nil, oldRow.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ghost-old")

	// execId 不属于这条运行 / 这个节点：不回落最新那条，按「没有可对话的会话」拒。
	err = ChatWithNode(run.ID, "a", "hi", nil, "missing-exec")
	require.Error(t, err)
	require.Contains(t, err.Error(), "还没有可对话的会话")
	other := &RunNode{
		RunID: "another-run", NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeSucceeded, SessionID: "node_other", AgentID: "ghost-other",
	}
	require.NoError(t, insertRunNode(other))
	err = ChatWithNode(run.ID, "a", "hi", nil, other.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "还没有可对话的会话")
}
