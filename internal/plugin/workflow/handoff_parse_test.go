package workflow

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/model"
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

// 交互式下模型写坏交接卡：节点落「已暂停」并写原因（交接卡格式不对：<原因>），
// 不伪装成「等你回答」，原始回复留在 output 里供排查。
func TestHandoff_InteractiveInvalidCardPausesWithReason(t *testing.T) {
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
	require.Equal(t, NodePaused, out.Status)
	require.Contains(t, out.Error, reasonHandoffParse)
	require.Contains(t, out.Error, handoffParseBadAttr)
	require.Contains(t, out.Output, "cb-card", "原始输出保留用于诊断")
}

// 无人值守下写坏交接卡：和没写卡一样进入自动催卡，但提示词带具体原因；催到上限
// 落「已暂停」并写明解析原因。
func TestHandoff_UnattendedInvalidCardNudgesWithReasonAndPauses(t *testing.T) {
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
	require.Equal(t, NodePaused, out.Status)
	require.Contains(t, out.Error, reasonHandoffParse)
	require.Contains(t, out.Error, handoffParseBadAttr)
	require.Len(t, nodeUserMsgs, maxHandoffNudges)
	require.Contains(t, nodeUserMsgs[0], "格式不对")
	require.Contains(t, nodeUserMsgs[0], "不是合法的 JSON")
}

// 交接卡解析失败时下游不启动（只有正常解析并路由后才允许往下走）；下游也不会
// 被判跳过——paused 的上游不算结束。
func TestEngine_HandoffParseFailureKeepsDownstreamPending(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_skip_down", WorkflowID: "wf", WorkflowName: "坏卡", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"a": {Status: NodePaused, Error: reasonHandoffParse + "：不是合法的 JSON"},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, WaitReasonNode, res.waitReason)
	require.Equal(t, []string{"a"}, exec.called(), "下游 b 不能启动")
	require.NotEqual(t, NodeSucceeded, run.State.NodeStatuses["b"], "下游不启动")
	require.Equal(t, []string{"a"}, exec.called())
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Contains(t, row.Error, reasonHandoffParse)
}

// 交互式下模型没写交接卡：节点落「已暂停 · 还没写出交接卡」，不催、不判失败。
func TestEngine_InteractiveNoHandoffPausesWithReason(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_no_handoff", WorkflowID: "wf", WorkflowName: "没卡", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"a": {Status: NodePaused, Error: reasonNoHandoff},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, WaitReasonNode, res.waitReason)
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonNoHandoff, row.Error)
}

// 已完成后在节点会话里发消息被拒（409「这一步已经交接，要改请重新运行」）。
func TestChatWithNode_RejectsCompletedNode(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	run := &Run{ID: "r_chat_done", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, SessionID: "s_chat_done", TotalNodes: 1}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Status: NodeSucceeded, SessionID: "node_done", StartedAt: now(), FinishedAt: now(),
	}))
	err := ChatWithNode(run.ID, "a", "改一下", nil, "")
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, 409, ge.Status)
	require.Contains(t, ge.Error(), "这一步已经交接，要改请重新运行")
}
