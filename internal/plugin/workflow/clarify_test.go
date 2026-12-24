package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// clarify_test.go 钉住旧版入口澄清标记的兼容剥离，以及并入 allowQuestion
// 后的多轮提问行为（没有轮次上限；定时运行不进入等待）。

func TestClarifyTags(t *testing.T) {
	require.True(t, hasClarifyDone("好的。\n"+clarifyDoneBlock()))
	require.True(t, hasClarifyDone("```cb-schedule\n{\"schedule\":\"clarify-done\"\n```"), "JSON 不合格也认（fail-closed）")
	require.False(t, hasClarifyDone("没有标记"))
	require.False(t, hasClarifyDone("好的。<clawbench-clarify-done/>"), "旧 XML 标签不再识别")

	require.Equal(t, "好的。", stripClarifyDone("好的。\n\n"+clarifyDoneBlock()))
	require.Equal(t, "好的。", stripClarifyDone("好的。\n```cb-schedule\n{\"schedule\":\"clarify-done\"\n```"))
	require.Equal(t, "原文", stripClarifyDone("原文"))
	require.Equal(t, "原文 <clawbench-clarify-done/>", stripClarifyDone("原文 <clawbench-clarify-done/>"), "旧 XML 标签原样保留")
}

// 入口澄清的完整来回：第一轮停在提问 → 用户回答 → 第二轮给出结论和结束标记
// → 节点成功、下游开跑，且结论成了运行输入。
func TestEngine_ClarifyMultiRoundThenProceed(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清", AllowQuestion: true},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_clarify", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerManual}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{seq: map[string][]nodeOutcome{
		"c": {
			{Status: NodeWaitingInput, Asked: true},
			{Status: NodeSucceeded, Output: "目标已确认。\n" + clarifyDoneBlock()},
		},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunWaitingInput, res.status)
	require.Equal(t, []string{"c"}, exec.called(), "停在澄清上时不推进下游")
	require.Equal(t, 1, run.State.AskCounts["c"])

	// 模拟 AnswerQuestion：答案进人工补充，节点回到 pending，再驱动一次。
	appendManual(run, "c", "做一个登录页")
	run.State.NodeStatuses["c"] = NodePending
	require.NoError(t, updateRun(run.ID, runUpdate{State: &run.State}))

	e2 := newFakeEngine(t, run, exec)
	res = e2.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"c", "c", "w"}, exec.called())

	// 不再有独立的「澄清材料写进 run.Input」协议：结论作为节点产出经 {{prev}} 传给下游。
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["c"])
}

// 不再有固定轮数上限：问过很多轮仍可继续停在等待，不会被强制收尾。
func TestEngine_AllowQuestionHasNoRoundCap(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清", AllowQuestion: true},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_cap", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerManual}
	require.NoError(t, insertRun(run))
	run.State.ensure()
	// 已经问过很多轮：旧实现会在第 5 轮强制收尾，新实现仍继续等用户回答。
	run.State.AskCounts["c"] = 20
	run.State.Manual = map[string]string{"c": "做一个登录页"}
	require.NoError(t, updateRun(run.ID, runUpdate{State: &run.State}))

	exec := &fakeExec{seq: map[string][]nodeOutcome{
		"c": {{Status: NodeWaitingInput, Asked: true}},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunWaitingInput, res.status)
	require.Equal(t, []string{"c"}, exec.called())
	require.NotContains(t, exec.called(), "w")
}

// 定时运行没人回答：澄清开关自动失效，跑一轮就结束，不进入等待。
func TestEngine_ClarifySkippedForScheduledRun(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清", AllowQuestion: true},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_cron", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerCron, Input: "上周数据"}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{
		"c": {Status: NodeSucceeded, Output: "按任务输入直接给结论"},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"c", "w"}, exec.called())
	require.Equal(t, "上周数据", run.Input, "定时运行不该被澄清改写输入")
}
