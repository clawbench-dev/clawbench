package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// clarify_test.go 钉住入口澄清的协议（规格 9.5.1）：
// 先问 → 多轮 → 说够了才往下走；到轮次上限强制收尾；定时运行不问。

func TestClarifyTags(t *testing.T) {
	require.True(t, hasClarifyDone(`好的。<clawbench-clarify-done/>`))
	require.True(t, hasClarifyDone(`好的。<clawbench-clarify-done>`))
	require.False(t, hasClarifyDone("没有标记"))

	require.Equal(t, "好的。", stripClarifyDone("好的。\n\n<clawbench-clarify-done/>"))
	require.Equal(t, "好的。", stripClarifyDone("好的。<clawbench-clarify-done>"))
	// 半截标签也不能留给用户看。
	require.Equal(t, "好的。", stripClarifyDone("好的。<clawbench-clarify-done"))
	require.Equal(t, "原文", stripClarifyDone("原文"))
}

func TestClarifyInstruction_LastRound(t *testing.T) {
	first := clarifyInstruction(false)
	require.Contains(t, first, clarifyDoneTagOpen)
	require.NotContains(t, first, "必须收尾")

	last := clarifyInstruction(true)
	require.Contains(t, last, "必须收尾")

	// 已经写过的不重复追加（模型提示词里可能自己带了标记）。
	once := injectClarifyInstruction("提示词", false)
	require.Equal(t, once, injectClarifyInstruction(once, true))
}

// 入口澄清的完整来回：第一轮停在提问 → 用户回答 → 第二轮给出结论和结束标记
// → 节点成功、下游开跑，且结论成了运行输入。
func TestEngine_ClarifyMultiRoundThenProceed(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清", Clarify: true},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_clarify", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerManual}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{seq: map[string][]nodeOutcome{
		"c": {
			{Status: NodeWaitingInput, Asked: true},
			{Status: NodeSucceeded, Output: "目标已确认。\n<clawbench-clarify-done/>"},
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

	// 结论就是运行输入：下游的 {{input}} 拿到的是它。
	require.Equal(t, "目标已确认。", run.Input)
	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, "目标已确认。", got.Input)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["c"])
}

// 问满 5 轮还在追问：不再等，用用户说过的话收尾，下游照常开跑。
func TestEngine_ClarifyRoundCapForceFinishes(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清", Clarify: true},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_cap", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerManual}
	require.NoError(t, insertRun(run))
	run.State.ensure()
	// 已经问过 4 轮：这一轮是最后一轮。
	run.State.AskCounts["c"] = maxClarifyRounds - 1
	run.Manual = map[string]string{"c": "做一个登录页"}
	require.NoError(t, updateRun(run.ID, runUpdate{State: &run.State}))

	exec := &fakeExec{seq: map[string][]nodeOutcome{
		"c": {{Status: NodeWaitingInput, Asked: true}},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"c", "w"}, exec.called())
	require.Contains(t, run.Input, "做一个登录页")
}

// 定时运行没人回答：澄清开关自动失效，跑一轮就结束，不进入等待。
func TestEngine_ClarifySkippedForScheduledRun(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清", Clarify: true},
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
