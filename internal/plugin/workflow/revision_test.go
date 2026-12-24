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

// 旧图里的 clarify 开关在解析/归一化时并入 allowQuestion，不再有独立协议。
func TestGraphNormalize_LegacyClarifyBecomesAllowQuestion(t *testing.T) {
	raw := []byte(`{"version":1,"autoApprove":true,"nodes":[{"id":"a","type":"agent","name":"澄清","x":0,"y":0,"prompt":"先问清楚","clarify":true,"confirm":{"enabled":false}}],"edges":[]}`)
	g, err := parseGraph(raw)
	require.NoError(t, err)
	require.True(t, g.AutoApprove)
	require.True(t, g.Nodes[0].AllowQuestion)
	require.True(t, g.Nodes[0].Clarify, "保留旧标记供定时触发跳过等待")

	// 条件提示词字段与思考深度/模式字段能被严格解析。
	raw2 := []byte(`{"version":1,"nodes":[{"id":"a","type":"agent","name":"a","x":0,"y":0,"agentId":"x","model":"m","thinkingEffort":"high","modeId":"plan","confirm":{"enabled":false}}],"edges":[{"id":"e1","from":"a","to":"a","when":"success","condition":{"type":"prompt","prompt":"条件"},"maxLoops":3}]}`)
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

// 一个节点在一次运行里只建一条节点会话（2026-12-23 方案）：循环多轮、
// 回答提问续跑、手动重跑都复用同一条；只有自动失败重试（attempt > 0）新开。
func TestNodeSessionForRun_ReusesOneSessionPerNode(t *testing.T) {
	useFixtureDB(t)
	g := lineGraph("a").normalized()
	run := &Run{ID: "r_iter", WorkflowID: "wf", WorkflowName: "循环", Snapshot: g, Status: RunSucceeded, TotalNodes: 1}
	require.NoError(t, insertRun(run))

	// 还没跑过：没有可复用的会话。
	sid, err := nodeSessionForRun(run.ID, "a")
	require.NoError(t, err)
	require.Empty(t, sid)

	// 第 1 轮与第 2 轮写的是同一条会话（引擎复用），取到它。
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", Iteration: 0, ExecSeq: 0, Status: NodeSucceeded, SessionID: "sess-r1"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", Iteration: 1, ExecSeq: 0, Status: NodeSucceeded, SessionID: "sess-r1"}))
	sid, err = nodeSessionForRun(run.ID, "a")
	require.NoError(t, err)
	require.Equal(t, "sess-r1", sid)

	// 自动失败重试（attempt>0）的行不参与复用：即使它更新，也仍取 attempt=0 那条。
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", Iteration: 2, Attempt: 1, ExecSeq: 0, Status: NodeSucceeded, SessionID: "sess-retry"}))
	sid, err = nodeSessionForRun(run.ID, "a")
	require.NoError(t, err)
	require.Equal(t, "sess-r1", sid)

	// 别的节点互不影响。
	sid, err = nodeSessionForRun(run.ID, "missing")
	require.NoError(t, err)
	require.Empty(t, sid)
}

// reusableNodeSession：自动失败重试不复用；会话行被清掉也不复用。
func TestReusableNodeSession_AttemptAndMissingSession(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_reuse", WorkflowID: "wf", WorkflowName: "复用", Snapshot: lineGraph("a").normalized(), Status: RunRunning, TotalNodes: 1}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", Iteration: 0, ExecSeq: 0, Status: NodeFailed, SessionID: "sess-1"}))

	old := nodeSessionAlive
	nodeSessionAlive = func(sid string) bool { return sid == "sess-1" }
	t.Cleanup(func() { nodeSessionAlive = old })

	require.Equal(t, "sess-1", reusableNodeSession(run.ID, "a", 0), "正常轮次复用同一条会话")
	require.Empty(t, reusableNodeSession(run.ID, "a", 1), "自动失败重试必须新开")

	nodeSessionAlive = func(string) bool { return false }
	require.Empty(t, reusableNodeSession(run.ID, "a", 0), "会话行没了就重建")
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

func TestNodeAsked_LegacyClarifySkipsCron(t *testing.T) {
	n := Node{ID: "c", Clarify: true, AllowQuestion: true}
	out := nodeOutcome{Status: NodeSucceeded, Asked: true}
	require.True(t, nodeAsked(n, &Run{Trigger: TriggerManual}, out))
	require.False(t, nodeAsked(n, &Run{Trigger: TriggerCron}, out))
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
