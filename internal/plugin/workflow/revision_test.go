package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// 条件提示词：用户只写白话条件，引擎用隐藏的边 id 标签让模型选择走向。
func TestPromptCondition_InjectsAndMatchesEdgeID(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "检查"},
		{ID: "b", Type: NodeTypeAgent, Name: "修改"},
		{ID: "c", Type: NodeTypeAgent, Name: "发布"},
	}}
	g.Edges = []Edge{
		{ID: "e_mod", From: "a", To: "b", When: WhenSuccess, Condition: Condition{Type: ConditionPrompt, Prompt: "检查后发现需要修改时走这条"}},
		{ID: "e_ok", From: "a", To: "c", When: WhenSuccess, Condition: Condition{Type: ConditionPrompt, Prompt: "检查通过、不需要修改时走这条"}},
	}
	g = g.normalized()
	require.Empty(t, validateGraph(g), "条件提示词非空应通过校验")

	idx := newNodeIndex(g)
	e := &engine{idx: idx}
	spec := e.routeLabels("a")
	require.Len(t, spec.prompts, 2)
	prompt := injectRouteLabels("原始提示词", spec)
	require.Contains(t, prompt, "检查后发现需要修改时走这条")
	require.Contains(t, prompt, `{"schedule":"workflow-route","data":{"route":"e_mod"}}`)
	require.Contains(t, prompt, `{"schedule":"workflow-route","data":{"route":"e_ok"}}`)

	// 模型命中 e_mod → 只走 e_mod。
	taken, gerr := evaluateEdges(idx, "a", edgeSignal{success: true, routes: []string{"e_mod"}})
	require.Nil(t, gerr)
	require.Len(t, taken, 1)
	require.Equal(t, "e_mod", taken[0].ID)

	// 都不命中且没有默认边 → 报错里点出带条件提示词的出边。
	_, gerr = evaluateEdges(idx, "a", edgeSignal{success: true})
	require.NotNil(t, gerr)
	require.Contains(t, gerr.Msg, "e_mod")
}

func TestValidateEdge_PromptConditionRequiresText(t *testing.T) {
	g := lineGraph("a", "b").normalized()
	g.Edges[0].Condition = Condition{Type: ConditionPrompt, Prompt: "  "}
	issues := validateGraph(g)
	require.NotEmpty(t, issues)
	require.Contains(t, issues[0].Message, "条件提示词不能为空")
}

// 旧的 clarify / confirm 字段已从节点上删除：老图的 graph_json 里还存着它们，
// 解码时忽略（不要因为多一个键就打不开），保存时自然不再写。
// allowQuestion 已经重新启用（节点级「允许提问」开关），不再是被忽略的旧键。
func TestGraphParse_RetiredNodeKeysIgnored(t *testing.T) {
	raw := []byte(`{"version":1,"nodes":[{"id":"a","type":"agent","name":"澄清","x":0,"y":0,"prompt":"先问清楚","clarify":true,"confirm":{"enabled":true}}],"edges":[]}`)
	g, err := parseGraph(raw)
	require.NoError(t, err)
	require.Len(t, g.Nodes, 1)
	require.Equal(t, "a", g.Nodes[0].ID)
}

func TestGraphParse_PromptConditionAndNodeOptions(t *testing.T) {
	// 条件提示词字段与思考深度/模式字段能被严格解析。
	raw2 := []byte(`{"version":1,"nodes":[{"id":"a","type":"agent","name":"a","x":0,"y":0,"agentId":"x","model":"m","thinkingEffort":"high","modeId":"plan"}],"edges":[{"id":"e1","from":"a","to":"a","when":"success","condition":{"type":"prompt","prompt":"条件"},"maxLoops":3}]}`)
	g2, err := parseGraph(raw2)
	require.NoError(t, err)
	require.Equal(t, "high", g2.Nodes[0].ThinkingEffort)
	require.Equal(t, "plan", g2.Nodes[0].ModeID)
	require.Equal(t, ConditionPrompt, g2.Edges[0].Condition.Type)
	require.Equal(t, "条件", g2.Edges[0].Condition.Prompt)
}

// 暂停：等待态直接转 paused；从 paused 取消应能落 cancelled。
func TestPauseRun_FromWaitingAndCancel(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := lineGraph("a", "b").normalized()
	run := &Run{ID: "r_pause", WorkflowID: "wf", WorkflowName: "暂停", Snapshot: g, Status: RunWaitingInput, TotalNodes: 2}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeWaitingInput, "b": NodePending}
	require.NoError(t, insertRun(run))

	require.NoError(t, PauseRun(run.ID))
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)

	require.NoError(t, CancelRun(run.ID))
	got, err = getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunCancelled, got.Status)
}

// 删除流程前取消未结束的运行。
func TestCancelRunsForWorkflow_StopsActiveRuns(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := lineGraph("a").normalized()
	for _, tc := range []struct {
		id     string
		status RunStatus
	}{
		{"r_active", RunWaitingApproval},
		{"r_done", RunSucceeded},
	} {
		run := &Run{ID: tc.id, WorkflowID: "wf_del", WorkflowName: "删除", Snapshot: g, Status: tc.status, TotalNodes: 1}
		require.NoError(t, insertRun(run))
	}
	cancelRunsForWorkflow("wf_del")
	active, err := getRun("r_active")
	require.NoError(t, err)
	require.Equal(t, RunCancelled, active.Status)
	done, err := getRun("r_done")
	require.NoError(t, err)
	require.Equal(t, RunSucceeded, done.Status, "已结束的运行不受影响")
}

func TestGraphJSON_RoundTripAutoApprove(t *testing.T) {
	g := Graph{Version: 1, AutoApprove: true, Nodes: []Node{{ID: "a", Type: NodeTypeAgent, Name: "a"}}}
	raw, err := json.Marshal(g)
	require.NoError(t, err)
	got, err := parseGraph(raw)
	require.NoError(t, err)
	require.True(t, got.AutoApprove)
}

// 一次执行 = 一条节点会话（docs/plans/2026-12-24-workflow-node-session-and-unattended-design.md）：
// 同一次执行的延续（回答提问、重启后继续）在同一条记录上，所以 latestNodeWithSession
// 拿到的就是它的会话；新的一次执行（循环下一轮、重跑）另起一条记录。
func TestNodeSession_OnePerExecution(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_iter", WorkflowID: "wf", WorkflowName: "循环", Snapshot: lineGraph("a").normalized(), Status: RunSucceeded, TotalNodes: 1}
	require.NoError(t, insertRun(run))

	// 还没跑过：没有会话。
	row, err := latestNodeWithSession(run.ID, "a")
	require.NoError(t, err)
	require.Nil(t, row)

	// 第 1 轮与第 2 轮各一条记录、各一条会话。
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", Iteration: 0, ExecSeq: 0, Status: NodeSucceeded, SessionID: "sess-r1"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", Iteration: 1, ExecSeq: 0, Status: NodeSucceeded, SessionID: "sess-r2"}))

	row, err = latestNodeWithSession(run.ID, "a")
	require.NoError(t, err)
	require.Equal(t, "sess-r2", row.SessionID, "最新一次执行自己的会话")

	// 别的节点互不影响。
	row, err = latestNodeWithSession(run.ID, "missing")
	require.NoError(t, err)
	require.Nil(t, row)
}

// 从等待态暂停后继续：应回到原来的等待态，不能把等待节点当跳过。
func TestPauseResume_WaitingStaysWaiting(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := lineGraph("a", "b").normalized()
	run := &Run{ID: "r_pause_wait", WorkflowID: "wf", WorkflowName: "等待暂停", Snapshot: g, Status: RunWaitingInput, TotalNodes: 2}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeWaitingInput, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, PauseRun(run.ID))
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)

	res, err := ResumeRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunWaitingInput, res.Status)
	got, err = getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunWaitingInput, got.Status)
	require.Equal(t, NodeWaitingInput, got.State.NodeStatuses["a"])
}

// 「无人值守时提问自动跳过」不在判定这一层做：模式决定的是 Interactive
// （是否把 ask 卡识别成等待）。判定本身只看执行结局——模型提了问就停，
// 不再有节点级开关。
func TestNodeAsked_ReadsOutcome(t *testing.T) {
	n := Node{ID: "c"}
	out := nodeOutcome{Status: NodeSucceeded, Asked: true}
	require.True(t, nodeAsked(n, &Run{}, out))
	require.True(t, nodeAsked(n, &Run{}, nodeOutcome{Status: NodeWaitingInput}), "已经停在等回答")
	require.False(t, nodeAsked(n, &Run{}, nodeOutcome{Status: NodeSucceeded}))
}

// 流程级「自动同意审批」随快照传给每个节点的执行入口。
func TestEngine_PassesAutoApproveToNodeStart(t *testing.T) {
	useFixtureDB(t)
	g := lineGraph("a").normalized()
	g.AutoApprove = true
	run := &Run{ID: "r_auto", WorkflowID: "wf", WorkflowName: "自动审批", Snapshot: g, Status: RunRunning, TotalNodes: 1}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	starts := exec.started()
	require.Len(t, starts, 1)
	require.True(t, starts[0].AutoApprove)
}
