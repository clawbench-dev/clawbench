package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// partial_pause_test.go 覆盖「部分暂停 · 等你处理」：运行还在跑（别的分支在跑、
// 这一步停住等你）时的状态口径与四个动作（回答 / 提交交接卡 / 现在交接 /
// 单节点继续）——它们走引擎的命令通道，账本仍只由调度协程写。

// parallelPartialGraph：a 分叉到 b 和 c，b 立刻停住（没交接），c 一直在跑。
// concurrency=2 时 b 停住后 c 还在跑，运行是 running + 有一个 paused 节点。
func parallelPartialGraph() Graph {
	g := Graph{Version: 1, Concurrency: 2, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{
		edge("e_ab", "a", "b"),
		edge("e_ac", "a", "c"),
	}
	return g.normalized()
}

// TestEngine_PartialPause_PhaseIsWaiting：运行仍在跑 + 有节点 paused → phase=waiting；
// 没有 paused 节点时 phase=running；整条暂停时 phase=paused。
func TestPhase_FromStatusAndPausedCount(t *testing.T) {
	require.Equal(t, "waiting", RunRunning.Phase(1))
	require.Equal(t, "running", RunRunning.Phase(0))
	require.Equal(t, "paused", RunPaused.Phase(0), "整条暂停不因 paused 节点数变成 waiting")
	require.Equal(t, "cancelled", RunCancelled.Phase(0))
	require.Equal(t, "succeeded", RunSucceeded.Phase(0))
	require.Equal(t, "pending", RunPending.Phase(0))
}

// TestRoutes_RunDetail_PhaseField：运行详情下发 phase 与 waitReason；部分暂停是 waiting。
func TestRoutes_RunDetail_PhaseField(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	partial := &Run{ID: "r_phase_wait", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunRunning, ProjectID: projectID, SessionID: "sess_pw", TotalNodes: 2}
	partial.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodeRunning}
	require.NoError(t, insertRun(partial))
	w := r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/"+partial.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var detail struct {
		Status     string `json:"status"`
		Phase      string `json:"phase"`
		WaitReason string `json:"waitReason"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.Equal(t, "running", detail.Status)
	require.Equal(t, "waiting", detail.Phase, "running + 有节点停住等你处理 → waiting")
	require.Empty(t, detail.WaitReason)

	paused := &Run{ID: "r_phase_paused", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, WaitReason: WaitReasonManual, ProjectID: projectID, SessionID: "sess_pp", TotalNodes: 1}
	require.NoError(t, insertRun(paused))
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/"+paused.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.Equal(t, "paused", detail.Phase)
	require.Equal(t, WaitReasonManual, detail.WaitReason, "waitReason 要下发，界面才能说清是用户点的还是重启打断")
}

// TestEngine_HandleCommand_AnswerWhileRunning：部分暂停（别的分支还在跑）时回答
// 提问——引擎自己改账本（人工补充 + 续跑标记 + 节点回 pending），不抢运行状态。
func TestEngine_HandleCommand_AnswerWhileRunning(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_cmd_ans", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.ensure()

	e := newEngine(run, "/tmp/proj", "sess-run")
	e.concurrency = 2
	quietStreams(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	state := &run.State

	reply := make(chan cmdResult, 1)
	e.handleCommand(context.Background(), run, state, runCommand{
		kind: cmdAnswer, nodeID: "b", answer: "按方案一", reply: reply,
	})
	res := <-reply
	require.NoError(t, res.err)
	require.Equal(t, "按方案一", run.State.Manual["b"])
	require.Equal(t, "answer", run.State.Resume["b"])
	require.Equal(t, NodePending, state.NodeStatuses["b"], "回答后这一步回 pending 等着被拉起")
	require.Equal(t, NodeRunning, state.NodeStatuses["c"], "别的分支不受影响")
	require.Equal(t, RunRunning, run.Status, "运行仍在跑，不改成 paused")
}

// TestEngine_HandleCommand_SubmitHandoffWhileRunning：部分暂停时提交交接卡——这一步
// 成功、判定出边，下游就绪；运行保持 running。
func TestEngine_HandleCommand_SubmitHandoffWhileRunning(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_cmd_ho", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.Verdicts = map[string]bool{"e_ab": true, "e_ac": true}
	run.State.ensure()

	e := newEngine(run, "/tmp/proj", "sess-run")
	e.concurrency = 2
	quietStreams(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	state := &run.State

	reply := make(chan cmdResult, 1)
	e.handleCommand(context.Background(), run, state, runCommand{
		kind: cmdSubmitHandoff, nodeID: "b", content: "交接内容", reply: reply,
	})
	res := <-reply
	require.NoError(t, res.err)
	require.Equal(t, NodeSucceeded, state.NodeStatuses["b"], "提交后这一步成功")
	require.Equal(t, NodeRunning, state.NodeStatuses["c"], "别的分支不受影响")
	require.Equal(t, RunRunning, run.Status)
}

// TestEngine_HandleCommand_ResumeNodeWhileRunning：部分暂停时单节点继续——节点回
// pending 并带续跑标记；运行保持 running。
func TestEngine_HandleCommand_ResumeNodeWhileRunning(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_cmd_resume", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.ensure()
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_b"}))

	e := newEngine(run, "/tmp/proj", "sess-run")
	e.concurrency = 2
	quietStreams(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	state := &run.State

	reply := make(chan cmdResult, 1)
	e.handleCommand(context.Background(), run, state, runCommand{
		kind: cmdResumeNode, nodeID: "b", reply: reply,
	})
	res := <-reply
	require.NoError(t, res.err)
	require.Equal(t, NodePending, state.NodeStatuses["b"])
	require.Equal(t, resumeReasonNudge, run.State.Resume["b"], "没写交接卡 → 催卡提示")
	require.Equal(t, RunRunning, run.Status)
}

// TestEngine_HandleCommand_RejectsNotPaused：账本里那一步不是 paused（已经跑完 /
// 在跑）时命令被拒，不半途改账本。
func TestEngine_HandleCommand_RejectsNotPaused(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_cmd_rej", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodeRunning, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.ensure()

	e := newEngine(run, "/tmp/proj", "sess-run")
	quietStreams(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	state := &run.State

	reply := make(chan cmdResult, 1)
	e.handleCommand(context.Background(), run, state, runCommand{kind: cmdAnswer, nodeID: "b", answer: "x", reply: reply})
	res := <-reply
	require.Error(t, res.err, "这一步不在暂停状态，命令要拒")
	require.Empty(t, run.State.Manual["b"], "被拒时不能改账本")
	require.Equal(t, NodeRunning, state.NodeStatuses["b"])
}

// TestEngine_HandleCommand_CancelWins：命令送进来时调度 ctx 已经取消（用户刚点了
// 暂停 / 取消）→ 回 409，不改账本。
func TestEngine_HandleCommand_CancelWins(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_cmd_ctx", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.ensure()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := newEngine(run, "/tmp/proj", "sess-run")
	quietStreams(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	state := &run.State

	reply := make(chan cmdResult, 1)
	e.handleCommand(ctx, run, state, runCommand{kind: cmdAnswer, nodeID: "b", answer: "x", reply: reply})
	res := <-reply
	require.Error(t, res.err)
	require.Equal(t, NodePaused, state.NodeStatuses["b"], "取消赢了就不动账本")
	require.Empty(t, run.State.Manual["b"])
}

// TestSendRunCommand_NoEngine：没有活着的调度协程时返回 handled=false（调用方
// 走「停着」那套逻辑），不阻塞。
func TestSendRunCommand_NoEngine(t *testing.T) {
	handled, err := sendRunCommand("no-such-run", runCommand{kind: cmdAnswer})
	require.False(t, handled)
	require.NoError(t, err)
}

// TestSendRunCommand_HandlesAndReplies：有调度句柄时命令送进通道、收到回复。
func TestSendRunCommand_HandlesAndReplies(t *testing.T) {
	cmds := make(chan runCommand, 1)
	engineRegistry.Lock()
	engineRegistry.runs["r_cmd_live"] = &runHandle{cancel: func() {}, done: make(chan struct{}), cmds: cmds}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, "r_cmd_live")
		engineRegistry.Unlock()
	})

	go func() {
		cmd := <-cmds
		cmd.reply <- cmdResult{err: &GraphError{Status: 409, Msg: "这一步不在暂停状态，请刷新后再试"}}
	}()
	handled, err := sendRunCommand("r_cmd_live", runCommand{kind: cmdAnswer, nodeID: "a"})
	require.True(t, handled)
	require.Error(t, err)
}

// TestService_AnswerQuestion_RunningWithPausedNode：运行 running（部分暂停）时
// 回答走命令通道（走真实调度协程：把回答送进引擎、它自己把节点放回 pending）。
func TestService_AnswerQuestion_RunningWithPausedNode(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := agentGraph("a", "b")
	run := &Run{
		ID: "r_partial_ans", WorkflowID: "wf", WorkflowName: "部分暂停回答", Snapshot: g, Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_pa", TotalNodes: 2, Unattended: true,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, Error: reasonAsked, SessionID: "node_a"}))

	// 占位句柄（挡掉真调度）：命令通道接住这条回答并回成功。
	cmds := make(chan runCommand, 1)
	done := make(chan struct{})
	engineRegistry.Lock()
	engineRegistry.runs[run.ID] = &runHandle{cancel: func() {}, done: done, cmds: cmds}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, run.ID)
		engineRegistry.Unlock()
	})
	gotCmd := make(chan runCommand, 1)
	go func() {
		cmd := <-cmds
		gotCmd <- cmd
		cmd.reply <- cmdResult{}
	}()

	got, err := AnswerQuestion(run.ID, "a", "按方案一")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, RunRunning, got.Status, "回答不把还在跑的运行改成 paused")
	cmd := <-gotCmd
	require.Equal(t, cmdAnswer, cmd.kind)
	require.Equal(t, "a", cmd.nodeID)
	require.Equal(t, "按方案一", cmd.answer)
}

// TestService_SubmitHandoff_RunningWithPausedNode：运行 running（部分暂停）时提交
// 交接卡走命令通道；拿不到引擎（无句柄）时回原拒绝原因。
func TestService_SubmitHandoff_RunningWithPausedNode(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := handoffGraph()
	run := &Run{
		ID: "r_partial_ho", WorkflowID: "wf", WorkflowName: "部分暂停提交", Snapshot: g, Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_ph", TotalNodes: len(g.Nodes),
	}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodeRunning}
	run.State.Rounds = map[string]int{"s": 0, "a": 0, "b": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_a"}))
	insertNodeMessage(t, "node_a", handoffBlock("card-a", "a 的交接", "ea"))

	cmds := make(chan runCommand, 1)
	done := make(chan struct{})
	engineRegistry.Lock()
	engineRegistry.runs[run.ID] = &runHandle{cancel: func() {}, done: done, cmds: cmds}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, run.ID)
		engineRegistry.Unlock()
	})
	gotCmd := make(chan runCommand, 1)
	go func() {
		cmd := <-cmds
		gotCmd <- cmd
		cmd.reply <- cmdResult{}
	}()

	require.Empty(t, SubmitHandoff("node_a", "card-a"), "部分暂停时提交交接卡走引擎命令通道")
	cmd := <-gotCmd
	require.Equal(t, cmdSubmitHandoff, cmd.kind)
	require.Equal(t, "a", cmd.nodeID)
	require.Equal(t, "a 的交接", cmd.content)
	require.Equal(t, "card-a", cmd.cardID)

	// 没有调度句柄时（重启后 / 停着）才走原路径：running 且无句柄 → 原拒绝原因。
	engineRegistry.Lock()
	delete(engineRegistry.runs, run.ID)
	engineRegistry.Unlock()
	require.NotEmpty(t, SubmitHandoff("node_a", "card-a"), "没有调度协程时 running 仍拒绝")
}

// TestService_ResumeNode_RunningWithPausedNode：部分暂停时单节点继续走命令通道。
func TestService_ResumeNode_RunningWithPausedNode(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := parallelPartialGraph()
	run := &Run{
		ID: "r_partial_rn", WorkflowID: "wf", WorkflowName: "部分暂停单节点继续", Snapshot: g, Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_prn", TotalNodes: len(g.Nodes),
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_b"}))

	cmds := make(chan runCommand, 1)
	done := make(chan struct{})
	engineRegistry.Lock()
	engineRegistry.runs[run.ID] = &runHandle{cancel: func() {}, done: done, cmds: cmds}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, run.ID)
		engineRegistry.Unlock()
	})
	gotCmd := make(chan runCommand, 1)
	go func() {
		cmd := <-cmds
		gotCmd <- cmd
		cmd.reply <- cmdResult{}
	}()
	require.NoError(t, ResumeNode(run.ID, "b", ""), "部分暂停时单节点继续走命令通道")
	cmd := <-gotCmd
	require.Equal(t, cmdResumeNode, cmd.kind)
	require.Equal(t, "b", cmd.nodeID)
}

// TestService_StartHandoff_RunningWithPausedNode：部分暂停时「现在交接」走命令通道。
func TestService_StartHandoff_RunningWithPausedNode(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := parallelPartialGraph()
	run := &Run{
		ID: "r_partial_sh", WorkflowID: "wf", WorkflowName: "部分暂停现在交接", Snapshot: g, Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_psh", TotalNodes: len(g.Nodes),
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", AgentID: "claude", Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_b"}))

	cmds := make(chan runCommand, 1)
	done := make(chan struct{})
	engineRegistry.Lock()
	engineRegistry.runs[run.ID] = &runHandle{cancel: func() {}, done: done, cmds: cmds}
	engineRegistry.Unlock()
	t.Cleanup(func() {
		engineRegistry.Lock()
		delete(engineRegistry.runs, run.ID)
		engineRegistry.Unlock()
	})
	gotCmd := make(chan runCommand, 1)
	go func() {
		cmd := <-cmds
		gotCmd <- cmd
		cmd.reply <- cmdResult{}
	}()
	require.NoError(t, StartHandoff(run.ID, "b", ""), "部分暂停时现在交接走命令通道")
	cmd := <-gotCmd
	require.Equal(t, cmdStartHandoff, cmd.kind)
	require.Equal(t, "b", cmd.nodeID)
}

// TestEngine_Drive_PartialPause_HandlesCommandWhileOtherBranchRuns：真调度循环
// 里验证命令通道：b 停住、c 还在跑，期间发 answer 命令 → b 回 pending 被再次拉起，
// c 跑完，运行最终 succeeded。
func TestEngine_Drive_PartialPause_HandlesCommandWhileOtherBranchRuns(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_drive_cmd", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.ensure()

	cRunning := make(chan struct{})
	releaseC := make(chan struct{})
	exec := &fakeExec{seq: map[string][]nodeOutcome{
		// b 第一次停住（没交接），回答之后第二次成功。
		"b": {
			{Status: NodePaused, Error: reasonAsked},
			{Status: NodeSucceeded, Output: "ok-b"},
		},
	}}
	e := newEngine(run, "/tmp/proj", "sess-run")
	e.concurrency = 2
	e.cmds = make(chan runCommand, 4)
	quietStreamsAll(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	run.State.ensure()
	e.execute = func(ctx context.Context, st nodeStart) nodeOutcome {
		if st.Node.ID == "c" {
			close(cRunning)
			<-releaseC
		}
		return exec.run(ctx, st)
	}

	done := make(chan runResult, 1)
	go func() { done <- e.drive(context.Background(), run) }()

	// 等 b 停住（账本里 b=paused、c 还在跑）。读库不读 e.state：drive 协程在写。
	require.Eventually(t, func() bool {
		got, err := getRun(run.ID)
		return err == nil && got.State.NodeStatuses["b"] == NodePaused && got.State.NodeStatuses["c"] == NodeRunning
	}, 2*time.Second, 10*time.Millisecond, "b 应停住、c 应在跑")

	// 发 answer 命令：引擎自己改账本（b 回 pending）。
	reply := make(chan cmdResult, 1)
	e.cmds <- runCommand{kind: cmdAnswer, nodeID: "b", answer: "继续", reply: reply}
	require.NoError(t, (<-reply).err)
	require.Eventually(t, func() bool {
		got, err := getRun(run.ID)
		return err == nil && (got.State.NodeStatuses["b"] == NodePending || got.State.NodeStatuses["b"] == NodeSucceeded)
	}, 2*time.Second, 10*time.Millisecond, "回答后 b 应被放回 pending / 被拉起")

	close(releaseC)
	res := <-done
	require.Equal(t, RunSucceeded, res.status)
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["b"])
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["c"])
	// b 被拉起两次（第一次停住、回答后再跑一次成功）；人工补充在启动时被消费掉。
	startedB := 0
	for _, st := range exec.started() {
		if st.Node.ID == "b" {
			startedB++
		}
	}
	require.Equal(t, 2, startedB, "回答后 b 应被再拉起一次")
}

// TestEngine_HandleCommand_StartHandoffAutoSubmits：部分暂停下点「现在交接」——
// 引擎把这一步放回 pending 并标记「出卡即提交」；那一轮写出交接卡后不再停在
// 「等你确认交接」，直接成功往下走（与暂停态的 StartHandoff 同口径）。
func TestEngine_HandleCommand_StartHandoffAutoSubmits(t *testing.T) {
	useFixtureDB(t)
	g := parallelPartialGraph()
	run := &Run{ID: "r_cmd_sh_auto", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodePaused, "c": NodeRunning}
	run.State.Rounds = map[string]int{"a": 0, "b": 0, "c": 0}
	run.State.Verdicts = map[string]bool{"e_ab": true, "e_ac": true}
	run.State.ensure()
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_b"}))

	e := newEngine(run, "/tmp/proj", "sess-run")
	e.concurrency = 2
	quietStreamsAll(t)
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	state := &run.State

	reply := make(chan cmdResult, 1)
	e.handleCommand(context.Background(), run, state, runCommand{kind: cmdStartHandoff, nodeID: "b", reply: reply})
	require.NoError(t, (<-reply).err)
	require.Equal(t, NodePending, state.NodeStatuses["b"])
	require.True(t, state.AutoSubmitHandoff["b"], "现在交接那一轮出卡即提交")
	require.Equal(t, resumeReasonNudge, run.State.Resume["b"])

	// 那一轮写出交接卡：needsHandoffConfirm 的节点（这里 run 是交互式、b 没开开关）
	// 直接成功，不再停在「等你确认交接」；标记被消费掉。
	n := e.nodeByID["b"]
	row := &RunNode{ID: "wfn_b", RunID: run.ID, NodeID: "b", Iteration: 0, ExecSeq: 0, Status: NodeRunning}
	paused, _, _ := e.finishNode(run, state, n, 0, row, nodeOutcome{
		Status: NodeSucceeded, Output: "卡内容", Handoff: &handoffInfo{Content: "卡内容"},
	})
	require.False(t, paused, "出卡即提交，不停回等你确认交接")
	require.Equal(t, NodeSucceeded, state.NodeStatuses["b"])
	require.False(t, state.AutoSubmitHandoff["b"], "标记被消费掉")
}
