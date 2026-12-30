package workflow

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// 写坏的交接卡必须被识别成「解析失败」，不能当成普通文本或「没写卡」。
func TestHandoffParseFailureDetection(t *testing.T) {
	// 非法 JSON（围栏被转换层原样留在 text 块里）。
	badJSON := []model.ContentBlock{{Type: "text", Text: "做完了\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\n```"}}
	pf := handoffParseFailureFromBlocks(badJSON)
	require.NotNil(t, pf)
	require.Contains(t, pf.Reason, "不是合法的 JSON")

	// 卡片类型对但缺 handoff 内容。
	missing := []model.ContentBlock{{Type: "text", Text: "```cb-card\n{\"card\":\"handoff\",\"data\":{}}\n```"}}
	pf = handoffParseFailureFromBlocks(missing)
	require.NotNil(t, pf)
	require.Contains(t, pf.Reason, "缺少 handoff")

	// 被包在普通 Markdown 代码块里（双层围栏）：卡片解析器认不出来，也要报解析失败。
	nested := []model.ContentBlock{{Type: "text", Text: "````markdown\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\"x\"}}\n```\n````"}}
	pf = handoffParseFailureFromBlocks(nested)
	require.NotNil(t, pf)
	require.Contains(t, pf.Reason, "代码块")

	// 直接以 JSON 文本写出交接卡（没有 cb-card 围栏）：也要报解析失败。
	rawJSON := []model.ContentBlock{{Type: "text", Text: "{\"card\": \"handoff\", \"data\": {\"handoff\": \"x\"}}"}}
	pf = handoffParseFailureFromBlocks(rawJSON)
	require.NotNil(t, pf)
	require.Contains(t, pf.Reason, "没有放在 cb-card 围栏块里")

	// 普通文本 / 正常卡片块不算解析失败。
	require.Nil(t, handoffParseFailureFromBlocks([]model.ContentBlock{{Type: "text", Text: "还没聊完，先不给交接卡。"}}))
	require.Nil(t, handoffParseFailureFromBlocks([]model.ContentBlock{handoffBlock("c1", "正常交接")}))

	// 写坏的是别的卡片（如 ask 卡），即使内容提到 handoff 也不算交接卡解析失败。
	badAsk := []model.ContentBlock{{Type: "text", Text: "```cb-card\n{\"card\":\"ask\",\"data\":{\"questions\":[],\"note\":\"handoff\"}}\n```"}}
	require.Nil(t, handoffParseFailureFromBlocks(badAsk))

	// 正文里解释 cb-card / 交接卡写法（不是真的交接卡文本）不误判。
	prose := []model.ContentBlock{{Type: "text", Text: "说明：写 cb-card 交接卡时要带 handoff 字段；下面用 json 代码块举例：\n```json\n{\"a\":1}\n```"}}
	require.Nil(t, handoffParseFailureFromBlocks(prose))
}

// invalidHandoffBackend 是「永远写坏交接卡」的假后端。
type invalidHandoffBackend struct{}

func (b *invalidHandoffBackend) Name() string { return invalidHandoffBackendName }

func (b *invalidHandoffBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: "做完了\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\n```"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

const invalidHandoffBackendName = "wf-invalid-handoff-backend"

var registerInvalidHandoffBackend = sync.OnceFunc(func() {
	ai.RegisterBackend(invalidHandoffBackendName, func() ai.AIBackend { return &invalidHandoffBackend{} })
})

// 交互式下模型写坏交接卡：节点直接失败（failure_kind=handoff_parse），不伪装成
// 「等你回答」，原始回复留在 output 里供排查。
func TestHandoff_InteractiveInvalidCardFailsExplicitly(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	registerInvalidHandoffBackend()
	withTestAgents(t, &model.Agent{ID: "ag-bad", Name: "写坏卡", Backend: invalidHandoffBackendName})
	project := newProjectDir(t)

	run := &Run{ID: "r_bad_interactive", WorkflowID: "wf", WorkflowName: "坏卡", Snapshot: agentGraph("a").normalized(), Status: RunRunning, SessionID: "sess_bad"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_bad")

	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-bad", Prompt: "做一步", TimeoutSec: 60},
		ProjectPath: project, RunSessionID: "sess_bad", WorkflowName: "坏卡", Interactive: true, AskAllowed: true,
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Equal(t, FailureKindHandoffParse, out.FailureKind)
	require.Contains(t, out.Error, "交接卡解析失败")
	require.Contains(t, out.Error, "不是合法的 JSON")
	require.Contains(t, out.Output, "cb-card", "原始输出保留用于诊断")
}

// 无人值守下写坏交接卡：和没写卡一样进入自动催卡，但提示词带具体原因；催到上限
// 判失败并写明解析原因与失败分类。
func TestHandoff_UnattendedInvalidCardNudgesWithReasonAndFails(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	registerInvalidHandoffBackend()
	withTestAgents(t, &model.Agent{ID: "ag-bad", Name: "写坏卡", Backend: invalidHandoffBackendName})
	project := newProjectDir(t)

	oldNodeUser := streamHooks.nodeUser
	var nodeUserMsgs []string
	streamHooks.nodeUser = func(_, _, _, text string) int64 {
		nodeUserMsgs = append(nodeUserMsgs, text)
		return 0
	}
	t.Cleanup(func() { streamHooks.nodeUser = oldNodeUser })

	run := &Run{ID: "r_bad_unattended", WorkflowID: "wf", WorkflowName: "坏卡无人", Snapshot: agentGraph("a").normalized(), Status: RunRunning, SessionID: "sess_bad_u"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_bad_u")

	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-bad", Prompt: "做一步", TimeoutSec: 60},
		ProjectPath: project, RunSessionID: "sess_bad_u", WorkflowName: "坏卡无人", Unattended: true,
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Equal(t, FailureKindHandoffParse, out.FailureKind)
	require.Contains(t, out.Error, "交接卡解析失败（已催促 10 次）")
	require.Contains(t, out.Error, "不是合法的 JSON")
	require.Len(t, nodeUserMsgs, maxHandoffNudges)
	require.Contains(t, nodeUserMsgs[0], "格式不对")
	require.Contains(t, nodeUserMsgs[0], "不是合法的 JSON")
}

// 交互式解析失败后点「重新生成交接卡」：复用失败那一步的节点会话发短提示，
// 只补交交接卡；成功后继续往下走，旧失败记录保留。
func TestRetryHandoff_ReusesSessionAndContinues(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	g := agentGraph("a", "b")
	run := &Run{
		ID: "r_retry_handoff", WorkflowID: "wf", WorkflowName: "重试交接卡", Snapshot: g,
		Status: RunFailed, Error: "「a」失败且没有可走的失败分支", SessionID: "sess_retry_handoff",
		TotalNodes: len(g.Nodes), ProjectID: 0, ProjectPath: project,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed, "b": NodeSkipped}
	run.State.Rounds = map[string]int{"a": 0, "b": 0}
	run.State.Verdicts = map[string]bool{"ea": false}
	run.State.Counted = map[string]bool{"a": true, "b": true}
	run.State.Manual = map[string]string{"a": "旧的人工回答"}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Iteration: 0, Status: NodeFailed, SessionID: "node_a", Error: "交接卡解析失败：缺少 handoff 内容（handoff 为空或缺失）",
		FailureKind: FailureKindHandoffParse, StartedAt: now(), FinishedAt: now(),
	}))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", AgentID: "claude",
		Iteration: 0, Status: NodeSkipped, StartedAt: now(), FinishedAt: now(),
	}))
	// 节点会话真实存在且可续（有后端会话 id）。
	_, err := writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', ?)`,
		"node_a", fakeAIBackendName, "ext-node_a",
	)
	require.NoError(t, err)

	_, err = RetryHandoff(run.ID, "a", "")
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["a"])
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["b"], "修复成功后继续走下游")

	// 新的一轮执行沿用原节点会话，旧失败记录保留。
	rows, err := listRunNodes(run.ID)
	require.NoError(t, err)
	var aRows []*RunNode
	for _, r := range rows {
		if r.NodeID == "a" {
			aRows = append(aRows, r)
		}
	}
	require.Len(t, aRows, 2)
	require.Equal(t, NodeFailed, aRows[0].Status)
	require.Equal(t, FailureKindHandoffParse, aRows[0].FailureKind, "旧记录保留失败分类")
	require.Equal(t, NodeSucceeded, aRows[1].Status)
	require.Equal(t, "node_a", aRows[1].SessionID, "复用失败那一步的节点会话")
	require.Empty(t, aRows[1].FailureKind)
	require.Contains(t, aRows[1].InputPrompt, "解析失败原因：缺少 handoff 内容")
	require.NotContains(t, aRows[1].InputPrompt, "旧的人工回答", "修复原因覆盖旧内容，不把旧回答当解析原因")
	require.Contains(t, aRows[1].InputPrompt, "不要重复执行已经做过的工具步骤")
}

// 不是交接卡解析失败的节点不能点「重新生成交接卡」。
func TestRetryHandoff_RejectsOtherFailures(t *testing.T) {
	useWorkflowRunDB(t)
	g := agentGraph("a")
	run := &Run{ID: "r_retry_other", WorkflowID: "wf", Snapshot: g, Status: RunFailed, SessionID: "sess_other", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeFailed, SessionID: "node_a", Error: "业务失败", FailureKind: FailureKindBusiness,
	}))
	_, err := RetryHandoff(run.ID, "a", "")
	require.Error(t, err)
}

// 无人值守运行不支持手动重新生成交接卡（它会自动催卡）。
func TestRetryHandoff_RejectsUnattendedRun(t *testing.T) {
	useWorkflowRunDB(t)
	run := &Run{ID: "r_retry_unattended", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, SessionID: "sess_u", TotalNodes: 1, Unattended: true}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeFailed, SessionID: "node_a", Error: "交接卡解析失败：x", FailureKind: FailureKindHandoffParse,
	}))
	_, err := RetryHandoff(run.ID, "a", "")
	require.Error(t, err)
}

// 节点会话已不可续时拒绝重新生成，避免退回完整任务书重跑整步。
func TestRetryHandoff_RejectsNonResumableSession(t *testing.T) {
	useWorkflowRunDB(t)
	run := &Run{ID: "r_retry_dead_session", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, SessionID: "sess_dead", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeFailed, SessionID: "node_dead", Error: "交接卡解析失败：x", FailureKind: FailureKindHandoffParse,
	}))
	_, err := writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', '')`,
		"node_dead", fakeAIBackendName,
	)
	require.NoError(t, err)
	_, err = RetryHandoff(run.ID, "a", "")
	require.Error(t, err)
}

// 交接卡解析失败时下游不启动（只有正常解析并路由后才允许往下走）。
func TestEngine_HandoffParseFailureSkipsDownstream(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_skip_down", WorkflowID: "wf", WorkflowName: "坏卡", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"a": {Status: NodeFailed, Error: "交接卡解析失败：不是合法的 JSON", FailureKind: FailureKindHandoffParse},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunFailed, res.status)
	require.Contains(t, res.errMsg, "交接卡解析失败")
	require.Equal(t, []string{"a"}, exec.called(), "下游 b 不能启动")
	require.Equal(t, NodeSkipped, run.State.NodeStatuses["b"])
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, FailureKindHandoffParse, row.FailureKind)
}

// HTTP 入口：非交接卡解析失败返回 409；未知子路径返回 404。
func TestRoute_RetryHandoffRejectsOtherFailures(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	run := &Run{ID: "r_route_retry", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, ProjectID: projectID, SessionID: "s_route_retry", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeFailed, SessionID: "node_a", Error: "业务失败", FailureKind: FailureKindBusiness,
	}))
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+run.ID+"/nodes/a/handoff-retry", project, nil))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+run.ID+"/nodes/a/nope", project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}

// 下游已经跑过（成功 / 失败）时，重新生成交接卡后下游也要重跑，不能停在旧结果。
func TestRetryHandoff_ResetsSettledDownstream(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)

	g := agentGraph("a", "b")
	run := &Run{
		ID: "r_retry_settled", WorkflowID: "wf", WorkflowName: "重试已跑下游", Snapshot: g,
		Status: RunFailed, Error: "「a」失败", SessionID: "sess_retry_settled",
		TotalNodes: 2, ProjectID: 0, ProjectPath: project,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed, "b": NodeSucceeded}
	run.State.Rounds = map[string]int{"a": 0, "b": 0}
	run.State.Verdicts = map[string]bool{"ea": true}
	run.State.Counted = map[string]bool{"a": true, "b": true}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Iteration: 0, Status: NodeFailed, SessionID: "node_a", Error: "交接卡解析失败：x",
		FailureKind: FailureKindHandoffParse, StartedAt: now(), FinishedAt: now(),
	}))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent", AgentID: "claude",
		Iteration: 0, Status: NodeSucceeded, SessionID: "node_b", Output: "旧产出", StartedAt: now(), FinishedAt: now(),
	}))
	_, err := writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', ?)`,
		"node_a", fakeAIBackendName, "ext-node_a",
	)
	require.NoError(t, err)

	_, err = RetryHandoff(run.ID, "a", "")
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["b"])
	rows, err := listRunNodes(run.ID)
	require.NoError(t, err)
	var bRows []*RunNode
	for _, r := range rows {
		if r.NodeID == "b" {
			bRows = append(bRows, r)
		}
	}
	require.Len(t, bRows, 2, "下游 b 应重新跑出一条新记录")
	require.Equal(t, NodeSucceeded, bRows[1].Status)
}

// 只能对最新一次失败重新生成交接卡，旧失败行拒绝。
func TestRetryHandoff_RejectsStaleExecution(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	run := &Run{ID: "r_retry_stale", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, SessionID: "sess_stale", TotalNodes: 1, ProjectPath: project}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	oldRow := &RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Iteration: 0, ExecSeq: 0, Status: NodeFailed, SessionID: "node_a", Error: "交接卡解析失败：旧",
		FailureKind: FailureKindHandoffParse, StartedAt: now(), FinishedAt: now(),
	}
	require.NoError(t, insertRunNode(oldRow))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Iteration: 0, ExecSeq: 1, Status: NodeFailed, SessionID: "node_a", Error: "交接卡解析失败：新",
		FailureKind: FailureKindHandoffParse, StartedAt: now(), FinishedAt: now(),
	}))
	_, err := writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', ?)`,
		"node_a", fakeAIBackendName, "ext-node_a",
	)
	require.NoError(t, err)
	_, err = RetryHandoff(run.ID, "a", oldRow.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "最新一次")
}

// 修复回合启动时发现会话不可续：不能退回完整任务书重跑整步，直接判失败。
func TestEngine_HandoffRepairFailsWhenSessionGone(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)

	run := &Run{ID: "r_repair_gone", WorkflowID: "wf", WorkflowName: "会话丢了", Snapshot: agentGraph("a"), Status: RunRunning, SessionID: "sess_repair_gone", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePending}
	run.State.Rounds = map[string]int{"a": 0}
	run.State.Resume = map[string]string{"a": "handoff_repair"}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Iteration: 0, Status: NodeFailed, SessionID: "gone_session", Error: "交接卡解析失败：x",
		FailureKind: FailureKindHandoffParse,
	}))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)
	res := e.drive(context.Background(), run)
	require.Equal(t, RunFailed, res.status)
	require.Empty(t, exec.called(), "会话不可续时不能重新执行整步")
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Contains(t, row.Error, "交接卡解析失败：节点会话已不可续")
}

// 修复回合模型仍没写卡：保持交接卡解析失败，不再等用户回答。
func TestHandoff_RepairTurnStillMissingCardFails(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	registerNoHandoffBackend()
	withTestAgents(t, &model.Agent{ID: "ag-nh", Name: "不写卡", Backend: noHandoffBackendName})
	project := newProjectDir(t)

	run := &Run{ID: "r_repair_missing", WorkflowID: "wf", WorkflowName: "补卡", Snapshot: agentGraph("a").normalized(), Status: RunRunning, SessionID: "sess_repair_missing"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_repair_missing")
	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-nh", Prompt: "补卡", TimeoutSec: 60},
		ProjectPath: project, RunSessionID: "sess_repair_missing", WorkflowName: "补卡",
		Interactive: true, HandoffRepair: true,
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Equal(t, FailureKindHandoffParse, out.FailureKind)
	require.Contains(t, out.Error, "重新生成后仍没有写出交接卡")
}

// 未知的运行 id 返回 not found（不是 500，也不是空运行）。
func TestRetryHandoff_UnknownRunIsNotFound(t *testing.T) {
	useWorkflowRunDB(t)
	_, err := RetryHandoff("r_no_such_run", "a", "")
	require.Error(t, err)
}

// 运行还在跑（或引擎仍在登记表里）时拒绝：不能一边跑一边重新生成交接卡。
func TestRetryHandoff_RejectsRunningRun(t *testing.T) {
	useWorkflowRunDB(t)
	run := &Run{ID: "r_retry_running", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, SessionID: "sess_r", TotalNodes: 1}
	require.NoError(t, insertRun(run))
	_, err := RetryHandoff(run.ID, "a", "")
	require.Error(t, err)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, 409, ge.Status)
}

// 只有失败的运行能重新生成：成功 / 已取消的运行都拒绝。
func TestRetryHandoff_RejectsNonFailedRun(t *testing.T) {
	useWorkflowRunDB(t)
	for _, status := range []RunStatus{RunSucceeded, RunCancelled} {
		run := &Run{ID: "r_retry_" + string(status), WorkflowID: "wf", Snapshot: agentGraph("a"), Status: status, SessionID: "sess_" + string(status), TotalNodes: 1}
		require.NoError(t, insertRun(run))
		_, err := RetryHandoff(run.ID, "a", "")
		require.Error(t, err, "status %s must be rejected", status)
	}
}

// 该节点还没有任何带会话的执行记录时给出明确错误（不是空指针）。
func TestRetryHandoff_RejectsNodeWithoutSession(t *testing.T) {
	useWorkflowRunDB(t)
	run := &Run{ID: "r_retry_nosess", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, SessionID: "sess_ns", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeFailed, SessionID: "", Error: "交接卡解析失败：x", FailureKind: FailureKindHandoffParse,
	}))
	_, err := RetryHandoff(run.ID, "a", "")
	require.Error(t, err)
}

// 指定的 execID 不是最新一次执行时拒绝：只允许对最新那次失败重新生成，
// 否则补交的卡片会挂到一条已被取代的记录上。
func TestRetryHandoff_RejectsStaleExecID(t *testing.T) {
	useWorkflowRunDB(t)
	run := &Run{ID: "r_retry_stale_exec", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, SessionID: "sess_se", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeFailed}
	require.NoError(t, insertRun(run))
	old := &RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 1,
		Status: NodeFailed, SessionID: "node_se", Error: "交接卡解析失败：old", FailureKind: FailureKindHandoffParse,
	}
	require.NoError(t, insertRunNode(old))
	latest := &RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 2,
		Status: NodeFailed, SessionID: "node_se", Error: "交接卡解析失败：new", FailureKind: FailureKindHandoffParse,
	}
	require.NoError(t, insertRunNode(latest))
	_, err := writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', 'ext-1')`,
		"node_se", fakeAIBackendName,
	)
	require.NoError(t, err)
	_, err = RetryHandoff(run.ID, "a", old.ID)
	require.Error(t, err)
}

// 节点已经不在失败状态（例如别处已重试成功）时给出明确错误。
func TestRetryHandoff_RejectsNodeNoLongerFailed(t *testing.T) {
	useWorkflowRunDB(t)
	run := &Run{ID: "r_retry_state_drift", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunFailed, SessionID: "sess_sd", TotalNodes: 1}
	// 账本里该节点已经不是失败态（与行记录的失败态不一致）。
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeFailed, SessionID: "node_sd", Error: "交接卡解析失败：x", FailureKind: FailureKindHandoffParse,
	}))
	_, err := writeExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type, external_session_id) VALUES (?, 1, ?, 't', 'claude', 'workflow_node', 'ext-sd')`,
		"node_sd", fakeAIBackendName,
	)
	require.NoError(t, err)
	_, err = RetryHandoff(run.ID, "a", "")
	require.Error(t, err)
}
