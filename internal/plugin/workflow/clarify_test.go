package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// clarify_test.go 钉住允许提问的节点的多轮提问行为（没有轮次上限；定时运行
// 不进入等待）。入口澄清的结束标记（旧 clarify-done 调度块）已删除——澄清
// 节点聊清楚了就交出一张 handoff 交接卡，走同一条路。

// 入口澄清的完整来回：第一轮停在提问 → 用户回答 → 第二轮交出交接卡
// → 节点成功、下游开跑。
func TestEngine_ClarifyMultiRoundThenProceed(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清"},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_clarify", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerManual}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{seq: map[string][]nodeOutcome{
		"c": {
			{Status: NodeWaitingInput, Asked: true},
			handoffOutcome("目标已确认：做一个登录页。"),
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

	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["c"])
}

// 不再有固定轮数上限：问过很多轮仍可继续停在等待，不会被强制收尾。
func TestEngine_AllowQuestionHasNoRoundCap(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清"},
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

// 定时运行没人回答：无人值守下不进入等待，交出交接卡就跑一轮结束。
func TestEngine_ClarifySkippedForScheduledRun(t *testing.T) {
	useFixtureDB(t)

	g := Graph{Version: 1, Nodes: []Node{
		{ID: "c", Type: NodeTypeAgent, Name: "澄清"},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "c", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_cron", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2, Trigger: TriggerCron, Input: "上周数据"}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{
		"c": handoffOutcome("按任务输入直接给结论"),
		"w": handoffOutcome("执行完成"),
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.Equal(t, []string{"c", "w"}, exec.called())
	require.Equal(t, "上周数据", run.Input, "定时运行不该被澄清改写输入")
}
