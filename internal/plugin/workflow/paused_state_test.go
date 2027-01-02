package workflow

import (
	"context"
	"net/http"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// paused_state_test.go 钉住新状态模型（节点只有 待开始 / 执行中 / 已暂停 /
// 已完成 / 已跳过）下的暂停、继续、启动交接与并行调度语义。

// slowAgentBackend 是「一直干到被取消」的假后端：用来测单节点暂停（终止按钮）。
type slowAgentBackend struct {
	started chan struct{}
}

func (b *slowAgentBackend) Name() string { return slowAgentBackendName }

func (b *slowAgentBackend) ExecuteStream(ctx context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 4)
	select {
	case b.started <- struct{}{}:
	default:
	}
	go func() {
		defer close(ch)
		<-ctx.Done()
		ch <- ai.StreamEvent{Type: "done"}
	}()
	return ch, nil
}

const slowAgentBackendName = "wf-slow-backend"

// 并行：一条分支暂停（没写卡）、另一条照跑完并记录；汇聚节点等那条暂停的分支，
// 补上交接后汇聚节点接着跑（同一运行）。
func TestEngine_ParallelOnePausedOtherKeepsRunning(t *testing.T) {
	useFixtureDB(t)

	// s → b、s → c；b → d、c → d（汇聚）。
	g := Graph{Version: 1, Nodes: []Node{node("s"), node("b"), node("c"), node("d")}}
	g.Edges = []Edge{
		edge("e1", "s", "b"),
		edge("e2", "s", "c"),
		edge("e3", "b", "d"),
		edge("e4", "c", "d"),
	}
	g = g.normalized()
	run := &Run{ID: "r_par_pause", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 4}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"b": {Status: NodePaused, Error: reasonNoHandoff},
	}}
	e := newFakeEngineAt(t, run, exec, DefaultConcurrency)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, WaitReasonNode, res.waitReason)
	require.Equal(t, NodePaused, run.State.NodeStatuses["b"])
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["c"], "另一条分支照跑完并记录")
	require.NotContains(t, exec.called(), "d", "汇聚节点等暂停的那条分支")
	require.Equal(t, NodePending, run.State.NodeStatuses["d"])

	// 补上交接：b 成功、走 b→d，d 接着跑（同一运行）。
	run.State.NodeStatuses["b"] = NodeSucceeded
	run.State.Verdicts["e3"] = true
	e2 := newFakeEngineAt(t, run, exec, DefaultConcurrency)
	run.Status = RunRunning
	res = e2.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["d"])
}

// 运行详情投影的 pausedCount：并行一条暂停、一条在跑时，运行是 running 且
// pausedCount=1。
func TestRunDetail_PausedCountField(t *testing.T) {
	require.Equal(t, 1, countPausedNodes(map[string]NodeStatus{"a": NodePaused, "b": NodeRunning}))
	require.Equal(t, 0, countPausedNodes(map[string]NodeStatus{"a": NodeSucceeded}))
	require.Equal(t, 2, countPausedNodes(map[string]NodeStatus{"a": NodePaused, "b": NodePaused}))

	// 端到端：路由返回的 runDetail 带 pausedCount。
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	r := newRouter()
	MountWorkflowRoutes(r.mount())
	run := &Run{ID: "r_detail_paused", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunRunning, ProjectID: projectID, SessionID: "sess_dp", TotalNodes: 2}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodeRunning}
	require.NoError(t, insertRun(run))

	w := r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/"+run.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"pausedCount":1`)

	// 已取消的运行停着但不再催你：节点还是 paused（能继续接着跑），但详情不报
	// pausedCount，界面就不会画「已暂停 · 等你处理」。
	run.Status = RunCancelled
	require.NoError(t, updateRun(run.ID, runUpdate{Status: statusPtr(RunCancelled)}))
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/"+run.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"pausedCount":0`)
}

// 服务重启：running 的节点变 paused（写原因「服务重启中断」）；这条运行里本来
// 就有一个节点在等你处理（paused），所以 wait_reason 记 node（等人，不是被打断，
// 重启后不自动续跑）；原本已 paused 的节点原因不丢。
func TestRestart_MarksPausedNotInterrupted(t *testing.T) {
	useFixtureDB(t)

	run := &Run{ID: "r_restart", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunRunning, SessionID: "s_restart"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning, "b": NodePaused}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "ns_a"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", Status: NodePaused, Error: reasonNoHandoff, SessionID: "ns_b"}))

	n, err := markRunningRunsPaused()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, WaitReasonNode, got.WaitReason, "有节点在等你处理：记 node 不是 restart，不自动续跑")
	require.Equal(t, NodePaused, got.State.NodeStatuses["a"])
	rowA, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, rowA.Status)
	require.Equal(t, reasonRestart, rowA.Error)
	rowB, err := latestRunNode(run.ID, "b", 0)
	require.NoError(t, err)
	require.Equal(t, reasonNoHandoff, rowB.Error, "已 paused 的节点原因不动")
}

// 整条运行暂停：一条分支执行中、一条已暂停 → 执行中的变 paused、已暂停的原样
// 不动；点继续只恢复 paused 节点（按各自原因选提示词）。
func TestPause_KeepsPausedNodesAndResumeOnlyPaused(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	run := &Run{
		ID: "r_pause_keep", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_pk", TotalNodes: 2,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning, "b": NodePaused}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning, SessionID: "ns_a"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", Status: NodePaused, Error: reasonNoHandoff, SessionID: "ns_b"}))

	require.NoError(t, PauseRun(run.ID))
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, WaitReasonManual, got.WaitReason)
	rowA, _ := latestRunNode(run.ID, "a", 0)
	require.Equal(t, NodePaused, rowA.Status)
	require.Equal(t, reasonStoppedByUser, rowA.Error)
	rowB, _ := latestRunNode(run.ID, "b", 0)
	require.Equal(t, reasonNoHandoff, rowB.Error, "已暂停的节点原因不动")

	// 继续：a 被打断（续跑短提示词），b 没写卡（催卡提示）。
	_, err = ResumeRun(run.ID)
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
}

// 运行级 error 只表示「现在为什么停着」：继续 / 暂停时清掉，暂停收尾按这次的原因
// 重写，不能把上一次的旧话留在结构视图的红色横幅上（旧状态模型写下的「失败且没有
// 可走的失败分支」就曾一直挂着，压住真正的暂停原因）。
func TestResumeAndPause_ClearStaleRunError(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	stale := "「本地预检」失败且没有可走的失败分支：已取消; 「本地预检」没有命中任何出边"
	run := &Run{
		ID: "r_stale_err", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_stale", TotalNodes: 1, Unattended: true, Error: stale,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	run.State.Rounds = map[string]int{"a": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))

	_, err = ResumeRun(run.ID)
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Empty(t, done.Error, "继续时清掉上一次的旧原因")

	// 整条运行暂停（还没起调度）：error 也清空，原因由 wait_reason / 节点行说。
	pend := &Run{
		ID: "r_pause_err", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_pe", TotalNodes: 1, Error: stale,
	}
	require.NoError(t, insertRun(pend))
	require.NoError(t, PauseRun(pend.ID))
	got, err := getRun(pend.ID)
	require.NoError(t, err)
	require.Equal(t, WaitReasonManual, got.WaitReason)
	require.Empty(t, got.Error, "暂停时清掉上一次的旧原因")
}

// 单节点继续（卡坏那类）：原因「交接卡格式不对：<原因>」→ 发带原因的催卡提示，
// 原因走 ResumeDetail 而不是人工补充。
func TestService_ResumeNode_HandoffParseDetail(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := agentGraph("a")
	run := &Run{
		ID: "r_resume_parse", WorkflowID: "wf", WorkflowName: "单节点继续卡坏", Snapshot: g, Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_rp", TotalNodes: 1, Unattended: true,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	run.State.Rounds = map[string]int{"a": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Status: NodePaused, Error: handoffParseReason("缺少 handoff 内容"), SessionID: "node_rp", StartedAt: now(), FinishedAt: now(),
	}))
	_, err = writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', 'ext-node_rp')`,
		"node_rp", fakeAIBackendName,
	)
	require.NoError(t, err)

	require.NoError(t, ResumeNode(run.ID, "a", ""))
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Contains(t, row.InputPrompt, "你上一条回复里的交接卡格式不对（缺少 handoff 内容）", "带原因的催卡提示")
	require.NotContains(t, row.InputPrompt, "人工补充：")
}

// 单节点继续（被打断那类）：原因「超时」→ 续跑短提示词，不是催卡提示。
func TestService_ResumeNode_RestartOpening(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := agentGraph("a")
	run := &Run{
		ID: "r_resume_timeout", WorkflowID: "wf", WorkflowName: "单节点继续超时", Snapshot: g, Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_rt", TotalNodes: 1, Unattended: true,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	run.State.Rounds = map[string]int{"a": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Status: NodePaused, Error: reasonTimeout, SessionID: "node_rt", StartedAt: now(), FinishedAt: now(),
	}))
	_, err = writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', 'ext-node_rt')`,
		"node_rt", fakeAIBackendName,
	)
	require.NoError(t, err)

	require.NoError(t, ResumeNode(run.ID, "a", ""))
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Contains(t, row.InputPrompt, "请从刚才中断的位置继续执行")
	require.NotContains(t, row.InputPrompt, "你还没有交出交接卡")
}

// 单节点暂停：StopNode 中断这条节点会话当前轮；节点落 paused、原因「已暂停
// （你点的）」。
func TestService_StopNodePausesWithReason(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	slow := &slowAgentBackend{started: make(chan struct{}, 1)}
	ai.RegisterBackend(slowAgentBackendName, func() ai.AIBackend { return slow })
	withTestAgents(t, &model.Agent{ID: "ag-slow", Name: "慢", Backend: slowAgentBackendName})
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	slowGraph := Graph{Version: 1, Nodes: []Node{{ID: "a", Type: NodeTypeAgent, Name: "慢节点", AgentID: "ag-slow", Prompt: "做 a"}}}.normalized()
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_slow", ProjectID: projectID, Name: "慢流", Graph: slowGraph}))

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_slow"})
	require.NoError(t, err)
	require.NoError(t, SetRunUnattended(run.ID, true))
	run, err = getRun(run.ID)
	require.NoError(t, err)
	StartRun(run)

	// 等节点真的开始跑（有节点会话）。
	deadline := time.Now().Add(5 * time.Second)
	var nodeSess string
	for time.Now().Before(deadline) {
		if row, rerr := latestRunNode(run.ID, "a", 0); rerr == nil && row != nil && row.SessionID != "" {
			nodeSess = row.SessionID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	require.NotEmpty(t, nodeSess, "节点应已开始执行")

	require.NoError(t, StopNode(run.ID, "a", ""))
	// CancelSession 只取消当前轮；这一轮收尾由 runner 写成 paused（不等调度协程结束）。
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if row, rerr := latestRunNode(run.ID, "a", 0); rerr == nil && row != nil && row.Status == NodePaused {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunPaused, done.Status)
	require.Equal(t, NodePaused, done.State.NodeStatuses["a"])
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonStoppedByUser, row.Error, "单节点暂停的原因")

	// 不在执行中的节点：StopNode 拒绝。
	require.Error(t, StopNode(run.ID, "a", ""))
}

// 按暂停原因选提示词：被打断 → 续跑短提示词；没写卡 / 卡坏 / 走向没命中 → 催卡提示。
func TestResumeReasonForPause(t *testing.T) {
	for _, tc := range []struct {
		errMsg, reason, detail string
	}{
		{reasonStoppedByUser, "restart", ""},
		{reasonTimeout, "restart", ""},
		{reasonProcessExit, "restart", ""},
		{reasonRestart, "restart", ""},
		{reasonNoHandoff, resumeReasonNudge, ""},
		{reasonNoEdge, resumeReasonNudge, ""},
		{reasonAsked, resumeReasonNudge, ""},
		{reasonHandoffConfirm, resumeReasonNudge, ""},
		{noAgentReason("x"), resumeReasonNudge, ""},
		{handoffParseReason(handoffParseMissingAttr), resumeReasonNudge, "缺少 handoff 内容（handoff 为空或缺失）"},
		{"", "restart", ""},
	} {
		reason, detail := resumeReasonForPause(tc.errMsg)
		require.Equal(t, tc.reason, reason, "errMsg=%q", tc.errMsg)
		require.Equal(t, tc.detail, detail, "errMsg=%q", tc.errMsg)
	}
}

// 单节点继续：暂停节点（原因「还没写出交接卡」）→ ResumeNode 按原因发催卡提示、
// 跑在原会话上、最终交接完成。
func TestService_ResumeNode_ByReason(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	g := agentGraph("a")
	run := &Run{
		ID: "r_resume_node", WorkflowID: "wf", WorkflowName: "单节点继续", Snapshot: g, Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_rn", TotalNodes: 1, Unattended: true,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	run.State.Rounds = map[string]int{"a": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_a", StartedAt: now(), FinishedAt: now(),
	}))
	_, err = writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', 'ext-node_a')`,
		"node_a", fakeAIBackendName,
	)
	require.NoError(t, err)

	require.NoError(t, ResumeNode(run.ID, "a", ""))
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["a"])
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, row.Status)
	require.Equal(t, "node_a", row.SessionID, "跑在原会话上")
	// 按真实开头句断言：没写卡 → 催卡提示（handoffNudgeText 的开头），不是
	// 「请从刚才中断的位置继续执行」，也不是「人工补充」。
	require.Contains(t, row.InputPrompt, "你还没有交出交接卡", "催卡提示")
	require.NotContains(t, row.InputPrompt, "请从刚才中断的位置继续执行", "不是续跑短提示词")
	require.NotContains(t, row.InputPrompt, "人工补充：", "解析细节不该塞进人工补充")

	// 不在暂停状态的节点：ResumeNode 拒绝。
	require.Error(t, ResumeNode(run.ID, "a", ""))
}

// 启动交接：有卡 → 走边、往下跑；没卡 → 留在已暂停并写原因（还没写出交接卡）。
func TestService_StartHandoff(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	// 有卡：假后端回一张交接卡 → 走提交路径、运行跑完。
	g := agentGraph("a")
	run := &Run{
		ID: "r_handoff_ok", WorkflowID: "wf", WorkflowName: "启动交接", Snapshot: g, Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_ho", TotalNodes: 1, Unattended: true,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	run.State.Rounds = map[string]int{"a": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_ho", StartedAt: now(), FinishedAt: now(),
	}))
	_, err = writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', 'ext-node_ho')`,
		"node_ho", fakeAIBackendName,
	)
	require.NoError(t, err)
	require.NoError(t, StartHandoff(run.ID, "a", ""))
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["a"])

	// 没卡：不写卡的假后端 → 留 paused、原因「还没写出交接卡」。
	registerNoHandoffBackend()
	withTestAgents(t, &model.Agent{ID: "ag-nh", Name: "不写卡", Backend: noHandoffBackendName})
	run2 := &Run{
		ID: "r_handoff_none", WorkflowID: "wf", WorkflowName: "启动交接无卡", Snapshot: g, Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_ho2", TotalNodes: 1, Unattended: true,
	}
	run2.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	run2.State.Rounds = map[string]int{"a": 0}
	run2.State.ensure()
	require.NoError(t, insertRun(run2))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run2.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "ag-nh",
		Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_ho2", StartedAt: now(), FinishedAt: now(),
	}))
	_, err = writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'ag-nh', 'workflow_node', 'ext-node_ho2')`,
		"node_ho2", noHandoffBackendName,
	)
	require.NoError(t, err)
	require.NoError(t, StartHandoff(run2.ID, "a", ""))
	got, err := getRun(run2.ID)
	require.NoError(t, err)
	require.Equal(t, NodePaused, got.State.NodeStatuses["a"])
	row, err := latestRunNode(run2.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonNoHandoff, row.Error)

	// 不在暂停状态的节点：StartHandoff 拒绝。
	require.NoError(t, updateRun(run2.ID, runUpdate{State: &run.State}))
	require.NoError(t, writeExecNodeStatus(run2.ID, "a", NodeSucceeded))
	require.Error(t, StartHandoff(run2.ID, "a", ""))

	// 历史行还是 paused、账本说这一步已经 succeeded（同一步被后续轮次跑成功）：
	// 也要拒绝——否则会白跑一轮催卡、还被 SubmitHandoff 拒掉。
	require.NoError(t, writeExecNodeStatus(run2.ID, "a", NodePaused))
	st := run.State
	st.NodeStatuses["a"] = NodeSucceeded
	require.NoError(t, updateRun(run2.ID, runUpdate{State: &st}))
	require.Error(t, StartHandoff(run2.ID, "a", ""), "账本说不在暂停状态就拒绝")
	row, err = latestRunNode(run2.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status, "拒绝时不动节点记录")
	require.Equal(t, reasonNoHandoff, row.Error, "拒绝时不能冲掉原暂停原因")

	// 运行还在跑（并行别的分支）：与 ResumeNode 一样 409 拦掉，不能冲掉暂停原因。
	st.NodeStatuses["a"] = NodePaused
	running := RunRunning
	require.NoError(t, updateRun(run2.ID, runUpdate{State: &st, Status: &running}))
	require.NoError(t, writeExecNodeStatus(run2.ID, "a", NodePaused))
	err = StartHandoff(run2.ID, "a", "")
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, 409, ge.Status)
	row, err = latestRunNode(run2.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, reasonNoHandoff, row.Error, "暂停原因不能被冲掉")
}

// 路由：nodes/{nodeId}/stop|resume|handoff 三条存在，handoff-retry 已删（404）。
func TestRoutes_NodePauseActions(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	run := &Run{ID: "r_node_route", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, ProjectID: projectID, SessionID: "sess_nr", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_nr", StartedAt: now(), FinishedAt: now()}))

	// handoff-retry 已删。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+run.ID+"/nodes/a/handoff-retry", project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	// stop 对不在执行中的节点返回 409（业务拒绝，不是 404）。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+run.ID+"/nodes/a/stop", project, nil))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

// writeExecNodeStatus 直接把某节点最新记录的 status 改掉（测试造状态用）。
func writeExecNodeStatus(runID, nodeID string, st NodeStatus) error {
	_, err := writeExec(`UPDATE workflow_run_nodes SET status = ? WHERE run_id = ? AND node_id = ?`, string(st), runID, nodeID)
	return err
}
