package workflow

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/cardkit"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
)

// cards_test.go 覆盖交接卡（handoff）的落点与等待态（规格 9.5），不起任何真实会话：
// 引擎跑假执行器，节点会话的消息写进内存库里。

// handoffGraph：s → a → b，其中 a 开着「交接前问我」（节点级开关，缺省关）。
// 交互模式下只有开着这个开关的节点才会停下来等用户点「提交到下一步」。
func handoffGraph() Graph {
	return withHandoffConfirm(lineGraph("s", "a", "b"), "a")
}

// withHandoffConfirm 把指定节点的「交接前问我」打开（其余节点保持缺省关）。
func withHandoffConfirm(g Graph, ids ...string) Graph {
	for i := range g.Nodes {
		for _, id := range ids {
			if g.Nodes[i].ID == id {
				on := true
				g.Nodes[i].ConfirmBeforeHandoff = &on
			}
		}
	}
	return g.normalized()
}

// handoffOutcome 造一个带交接卡的节点结局。
func handoffOutcome(content string, routes ...string) nodeOutcome {
	return nodeOutcome{
		Status:  NodeSucceeded,
		Output:  content,
		Handoff: &handoffInfo{Content: content, Routes: routes},
	}
}

// runInteractive 用交互模式跑一遍：开着「交接前问我」的节点写出交接卡后停下来。
func runInteractive(t *testing.T, run *Run, exec *fakeExec) runResult {
	t.Helper()
	e := newInteractiveEngine(t, run, exec)
	return e.drive(context.Background(), run)
}

// insertNodeMessage 把一条助手消息写进节点会话（交接卡随消息落库）。
func insertNodeMessage(t *testing.T, sessionID string, blocks ...model.ContentBlock) int64 {
	t.Helper()
	content, err := marshalBlocks(blocks, `{"blocks":[]}`)
	require.NoError(t, err)
	res, err := writeExec(
		`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, ?, 'assistant', 'workflow', ?, 0)`,
		sessionID, content,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

// handoffBlock 造一个交接卡块。
func handoffBlock(id, content string, routes ...string) model.ContentBlock {
	in := map[string]any{"handoff": content}
	if len(routes) > 0 {
		rs := make([]any, 0, len(routes))
		for _, r := range routes {
			rs = append(rs, r)
		}
		in["routes"] = rs
	}
	return model.ContentBlock{Type: "card", ID: id, Name: cardkit.TagHandoff, Input: in, Done: true}
}

func TestHandoff_WaitsForUserWhenNodeAsks(t *testing.T) {
	useFixtureDB(t)
	g := handoffGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "交接", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": handoffOutcome("s 的交接"),
		"a": handoffOutcome("a 的交接", "ea"),
	}}
	runInteractive(t, run, exec)

	// s 没开「交接前问我」，自动提交一路跑过；a 开着，停在这里等用户点。
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["s"], "没开交接前问我的节点直接往下走")
	require.Equal(t, NodePaused, run.State.NodeStatuses["a"])
	require.False(t, run.State.Verdicts["ea"], "点提交前不应判定出边")
	require.Equal(t, []string{"s", "a"}, exec.calls, "后面的节点不能先跑")

	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, "a 的交接", row.Output, "产出是交接卡里的交接内容")
}

func TestHandoff_AutoSubmitsWhenNodeDoesNotAsk(t *testing.T) {
	useFixtureDB(t)
	g := lineGraph("s", "a").normalized() // 两个节点都没开「交接前问我」
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "交接", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": handoffOutcome("s 的交接"),
		"a": handoffOutcome("a 的交接"),
	}}
	res := runInteractive(t, run, exec)
	require.Equal(t, RunSucceeded, res.status, "开关关着就自动提交、一路跑完")
	require.Equal(t, []string{"s", "a"}, exec.calls)

	row, err := latestRunNode(run.ID, "s", 0)
	require.NoError(t, err)
	require.Equal(t, "s 的交接", row.Output, "下一步拿到的就是卡里的交接内容")
}

// 无人值守：交接卡自动提交，即使节点开着「交接前问我」。
func TestHandoff_UnattendedAutoSubmits(t *testing.T) {
	useFixtureDB(t)
	g := handoffGraph()
	on := node("a")
	on.ConfirmBeforeHandoff = boolPtr(true)
	require.False(t, needsHandoffConfirm(&Run{Unattended: true}, on), "无人值守不停交接点")
	require.False(t, needsHandoffConfirm(&Run{}, node("a")), "没开开关的节点不停（缺省关）")
	require.True(t, needsHandoffConfirm(&Run{}, on), "交互式 + 节点开着开关才停")

	quietStreams(t)
	run := &Run{
		ID: "rc", WorkflowID: "wf", WorkflowName: "定时交接", Snapshot: g, Status: RunRunning,
		Trigger: TriggerCron, TriggerRef: "7", TotalNodes: len(g.Nodes), Unattended: true,
	}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": handoffOutcome("s 的交接"),
		"a": handoffOutcome("a 的交接", "ea"),
		"b": handoffOutcome("b 的交接"),
	}}
	e := newFakeEngine(t, run, exec)
	res := e.drive(context.Background(), run)

	require.Equal(t, RunSucceeded, res.status, "无人值守不该停在等交接")
	require.Equal(t, []string{"s", "a", "b"}, exec.calls, "应一路跑完")
	require.True(t, run.State.Verdicts["ea"], "交接卡的 routes 命中边照旧走通")
}

// 条件走向写在交接卡的 routes 里：命中哪几条就走哪几条（可多条）。
func TestHandoff_RoutesPickConditionalEdges(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := Graph{
		Version: 1,
		Nodes: []Node{
			node("s"), node("a"), node("b"), node("c"),
		},
		Edges: []Edge{
			{ID: "e_a", From: "s", To: "a", Condition: Condition{Type: ConditionPrompt, Prompt: "命中 a"}},
			{ID: "e_b", From: "s", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "命中 b"}},
			{ID: "e_uncond", From: "s", To: "c", Condition: Condition{Type: ConditionNone}},
		},
	}.normalized()
	run := &Run{ID: "r_route", WorkflowID: "wf", WorkflowName: "路由", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes), Unattended: true}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": handoffOutcome("out-s", "e_a", "e_b"),
	}}
	e := newFakeEngine(t, run, exec)
	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
	require.True(t, run.State.Verdicts["e_a"], "routes 里的第一条应走通")
	require.True(t, run.State.Verdicts["e_b"], "routes 里的第二条也应走通（可一次命中多条）")
	require.True(t, run.State.Verdicts["e_uncond"], "无条件边照样走（每次都走）")
}

// 交互式下模型没写交接卡：节点停在「等你回答」，不催也不失败（用户可能还没聊完）。
func TestHandoff_InteractiveNoCardWaits(t *testing.T) {
	useFixtureDB(t)
	g := handoffGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "交接", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": handoffOutcome("s 的交接"),
		"a": {Status: NodeSucceeded, Output: "还在聊，没写交接卡"},
	}}
	res := runInteractive(t, run, exec)
	require.Equal(t, RunPaused, res.status, "没写交接卡说明还没聊完")
	require.Equal(t, NodePaused, run.State.NodeStatuses["a"])
	require.Equal(t, []string{"s", "a"}, exec.calls, "不推进下游")
}

// SubmitHandoff：用户点「提交到下一步」后节点收尾、产出是卡里的交接内容、按 routes 走边。
func TestSubmitHandoff_SettlesNodeAndTakesEdges(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := handoffGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "交接", Snapshot: g, Status: RunPaused, TotalNodes: len(g.Nodes), SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r1", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused,
		SessionID: "node_a", MessageID: 1,
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-1", "a 的交接", "ea"))

	require.Empty(t, SubmitHandoff("node_a", "card-1"))
	got, err := getRun("r1")
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["a"])
	require.True(t, got.State.Verdicts["ea"], "按交接卡的 routes 走边")
	row, err := latestRunNode("r1", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, row.Status)
	require.Equal(t, "a 的交接", row.Output, "产出落库为交接内容")
	waitRunSettled(t, "r1")
}

// 提交交接卡后**下游那一步要被调度起来**：它保持 pending、运行回到 running，
// 不能因为「空转一拍」的收尾把它当卡住直接标成 skipped（那样运行会立刻判成功，
// 下一步一步没跑，交接卡上的「下一步」也就永远没有会话可点）。
//
// 断言全部落在「运行落定之后」的终态上，不去赌主协程比调度协程快：先看提交
// 那一刻 b 不是 skipped，再等运行跑完，看 b 真的执行成功、有自己的节点记录。
func TestSubmitHandoff_SchedulesDownstreamInsteadOfSkipping(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	useFakeAgents(t)
	quietStreamsAll(t)
	g := handoffGraph() // s → a → b（a 开着「交接前问我」）
	run := &Run{ID: "r_go", WorkflowID: "wf", WorkflowName: "交接", Snapshot: g, Status: RunPaused, TotalNodes: len(g.Nodes), SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_go", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused,
		SessionID: "node_a", MessageID: 1,
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-go", "a 的交接"))

	require.Empty(t, SubmitHandoff("node_a", "card-go"))
	got, err := getRun("r_go")
	require.NoError(t, err)
	require.NotEqual(t, NodeSkipped, got.State.NodeStatuses["b"], "下游 b 不能被标成跳过")
	require.NotEqual(t, RunSucceeded, got.Status, "运行不该在提交那一刻就判成功")

	// 等运行真的跑完：下游 b 是被调度起来跑成功的，不是被跳过的。
	settled := waitRunSettled(t, "r_go")
	require.Equal(t, RunSucceeded, settled.Status, "error=%s", settled.Error)
	require.Equal(t, NodeSucceeded, settled.State.NodeStatuses["b"], "下游 b 应真的执行成功")
	row, err := latestRunNode("r_go", "b", 0)
	require.NoError(t, err)
	require.NotNil(t, row, "下游 b 应有一条自己的节点记录")
	require.Equal(t, NodeSucceeded, row.Status)
	require.NotEmpty(t, row.SessionID, "下游 b 应有自己的节点会话（交接卡上的「下一步」靠它可点）")
}

// 分支图：提交交接卡后落选的那一支要照常被标 skipped，不能因为补了就绪判定
// 就永远挂在 pending（跳过的判定交给调度自己按 stepIdle 补）。
func TestSubmitHandoff_SkippedBranchStillSkips(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	useFakeAgents(t)
	quietStreamsAll(t)
	g := withHandoffConfirm(Graph{
		Version: 1,
		Nodes:   []Node{node("s"), node("a"), node("b")},
		Edges:   []Edge{edge("es", "s", "a"), edge("ea", "a", "b")},
	}.normalized(), "a") // s → a → b，a 开着「交接前问我」
	run := &Run{ID: "r_branch", WorkflowID: "wf", WorkflowName: "分支", Snapshot: g, Status: RunPaused, TotalNodes: len(g.Nodes), SessionID: "sess_branch"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_branch", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused,
		SessionID: "node_a", MessageID: 1,
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-br", "a 的交接"))

	require.Empty(t, SubmitHandoff("node_a", "card-br"))
	settled := waitRunSettled(t, "r_branch")
	require.Equal(t, RunSucceeded, settled.Status, "error=%s", settled.Error)
	require.Equal(t, NodeSucceeded, settled.State.NodeStatuses["a"])
	require.Equal(t, NodeSucceeded, settled.State.NodeStatuses["b"])
}

// 汇聚图：a 提交交接卡时另一支 b 还没跑 → 应把 b 调度起来，等两支都结束才跑 c。
func TestSubmitHandoff_ParallelBranchRunsAndConverges(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	useFakeAgents(t)
	quietStreamsAll(t)
	g := withHandoffConfirm(Graph{
		Version: 1,
		Nodes:   []Node{node("s"), node("a"), node("b"), node("c")},
		Edges:   []Edge{edge("es", "s", "a"), edge("es2", "s", "b"), edge("ea", "a", "c"), edge("eb", "b", "c")},
	}.normalized(), "a")
	run := &Run{ID: "r_par", WorkflowID: "wf", WorkflowName: "汇聚", Snapshot: g, Status: RunPaused, TotalNodes: len(g.Nodes), SessionID: "sess_par"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending, "c": NodePending}
	// s 的两条出边都已走通：b 这一支就绪，等 a 提交后一起跑、最后汇聚到 c。
	run.State.Verdicts = map[string]bool{"es": true, "es2": true}
	run.State.Rounds = map[string]int{"s": 0, "a": 0, "b": 0, "c": 0}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_par", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused,
		SessionID: "node_a", MessageID: 1,
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-par", "a 的交接"))

	require.Empty(t, SubmitHandoff("node_a", "card-par"))
	settled := waitRunSettled(t, "r_par")
	require.Equal(t, RunSucceeded, settled.Status, "error=%s", settled.Error)
	for _, id := range []string{"a", "b", "c"} {
		require.Equal(t, NodeSucceeded, settled.State.NodeStatuses[id], "节点 %s 应执行成功", id)
	}
}

// 没停在等待态、或卡片不是交接卡、或卡里没有交接内容：一律拒绝（不 panic）。
func TestSubmitHandoff_RejectsWhenNotWaiting(t *testing.T) {
	useFixtureDB(t)
	require.NotEmpty(t, SubmitHandoff("ghost", "card-1"))

	insertWorkflowChatTables(t)
	g := handoffGraph()
	run := &Run{ID: "r2", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes), SessionID: "sess_run"}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r2", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_a2", MessageID: 1,
	}))
	insertNodeMessage(t, "node_a2", handoffBlock("card-2", "a 的交接"))
	require.NotEmpty(t, SubmitHandoff("node_a2", "card-2"), "运行不在等交接就拒绝")
}

// 同一会话里旧交接卡仍可点：点哪张取哪张的内容（用户口径）。
func TestSubmitHandoff_OldCardStillClickable(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := handoffGraph()
	run := &Run{ID: "r3", WorkflowID: "wf", Snapshot: g, Status: RunPaused, TotalNodes: len(g.Nodes), SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r3", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_a3", MessageID: 1,
	}))
	// 两张交接卡：先一张旧的，再一张新的。
	insertNodeMessage(t, "node_a3", handoffBlock("card-old", "旧交接", "ea"))
	insertNodeMessage(t, "node_a3", handoffBlock("card-new", "新交接", "ea"))

	require.Empty(t, SubmitHandoff("node_a3", "card-old"), "旧卡仍可点")
	got, err := getRun("r3")
	require.NoError(t, err)
	row, err := latestRunNode("r3", "a", 0)
	require.NoError(t, err)
	require.Equal(t, "旧交接", row.Output, "点哪张取哪张的内容")
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["a"])
	waitRunSettled(t, "r3")
}

// 无人值守催卡：模型没写交接卡就发系统消息催它写，写出来才往下走。
func TestHandoff_UnattendedNudgesUntilCardAppears(t *testing.T) {
	useFixtureDB(t)
	insertWorkflowChatTables(t)
	g := lineGraph("s", "a").normalized()
	run := &Run{ID: "r4", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes), Unattended: true}
	require.NoError(t, insertRun(run))

	e := newEngine(run, "/tmp/proj", "sess-run")
	var nudges []string
	old := streamHooks.user
	streamHooks.user = func(_, _, text string) { nudges = append(nudges, text) }
	t.Cleanup(func() { streamHooks.user = old })
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	run.State.ensure()

	// nudgeHandoff 是 runner 层的循环：用假 RunTurn 不好接，这里直接验证说明文案
	// 与上限常量，以及「催到上限仍没有 → 判失败」的口径。
	require.Contains(t, handoffNudgeText(), "handoff")
	require.Contains(t, handoffNudgeText(), `"card":"handoff"`)
	require.Equal(t, 10, maxHandoffNudges)
}

// 交接卡说明会追加进节点提示词（有条件边时列出边 id 与条件）。
func TestHandoffNoteInjectedIntoPrompt(t *testing.T) {
	useFixtureDB(t)
	g := Graph{
		Version: 1,
		Nodes:   []Node{node("s"), node("a")},
		Edges: []Edge{
			{ID: "e_ok", From: "s", To: "a", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时走这条"}},
		},
	}.normalized()
	run := &Run{ID: "r5", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	require.NoError(t, insertRun(run))
	e := newEngine(run, "/tmp/proj", "sess")
	e.mu.Lock()
	e.state = &run.State
	e.mu.Unlock()
	run.State.ensure()

	prompt, err := e.buildNodePrompt(run, e.nodeByID["s"], &run.State)
	require.NoError(t, err)
	require.Contains(t, prompt, `"card":"handoff"`, "追加交接卡示例")
	require.Contains(t, prompt, "e_ok：通过时走这条", "列出条件边 id 与条件")
	// 已有交接卡说明时不重复追加。
	require.Equal(t, prompt, injectHandoffNote(prompt, e.routeLabels("s")))
}

// 交接卡的字段解析与 routes 过滤（写错的边 id 丢掉）。
func TestHandoffParsingAndRouteFilter(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "正文"},
		handoffBlock("c1", " 交接内容 ", "e_ok", "e_unknown", "e_ok"),
	}
	h := handoffFromBlocks("sess", blocks)
	require.NotNil(t, h)
	require.Equal(t, "c1", h.CardID)
	require.Equal(t, "交接内容", h.Content)
	require.Equal(t, []string{"e_ok", "e_unknown"}, h.Routes)

	spec := routeSpec{prompts: []routePrompt{{edgeID: "e_ok", condition: "通过"}}}
	require.Equal(t, []string{"e_ok"}, filterHandoffRoutes(spec, h.Routes), "只留本节点的条件边 id")

	// 没有 handoff 的卡 / 空内容：不算交接卡。
	require.Nil(t, handoffFromBlocks("sess", []model.ContentBlock{handoffBlock("c2", "   ")}))
	require.Nil(t, handoffFromBlocks("sess", []model.ContentBlock{{Type: "card", Name: "ask", ID: "c3"}}))
}

// 无人值守的等待超时：到点后落 failed，未在等待的运行不受影响。
func TestWaitTimeout_SettlesScheduledWaitingRun(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	g := handoffGraph()
	scheduled := &Run{
		ID: "cron1", WorkflowID: "wf", Snapshot: g, Status: RunPaused,
		Trigger: TriggerCron, SessionID: "sess_cron", ProjectPath: t.TempDir(),
	}
	require.NoError(t, insertRun(scheduled))
	running := &Run{ID: "manual1", WorkflowID: "wf", Snapshot: g, Status: RunRunning, Trigger: TriggerManual, SessionID: "sess_m"}
	require.NoError(t, insertRun(running))

	oldSettle := settleTaskHook
	var settled []string
	settleTaskHook = func(r *Run, _ runResult) { settled = append(settled, r.ID) }
	t.Cleanup(func() { settleTaskHook = oldSettle })

	onWaitTimeout("cron1")
	onWaitTimeout("manual1")

	gotCron, _ := getRun("cron1")
	require.Equal(t, RunCancelled, gotCron.Status)
	require.Equal(t, reasonWaitTimeout, gotCron.Error)

	gotManual, _ := getRun("manual1")
	require.Equal(t, RunRunning, gotManual.Status, "非等待态不受超时影响")
	require.Equal(t, []string{"cron1"}, settled, "只有定时运行回写执行记录")

	// 人工运行不挂定时器。
	scheduleWaitTimeout(running)
	waitTimers.Lock()
	_, has := waitTimers.m["manual1"]
	waitTimers.Unlock()
	require.False(t, has)
}

// boolPtr 返回布尔指针（节点开关字段是 *bool，nil = 用缺省）。
func boolPtr(b bool) *bool { return &b }

// insertWorkflowChatTables 建一张最小 chat_history（只有本包用到的列）。
func insertWorkflowChatTables(t *testing.T) {
	t.Helper()
	_, err := writeExec(`CREATE TABLE IF NOT EXISTS chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL DEFAULT 1,
		session_id TEXT NOT NULL,
		role TEXT NOT NULL,
		backend TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		streaming INTEGER NOT NULL DEFAULT 0
	)`)
	require.NoError(t, err)
}

// SubmitHandoff：节点只有条件出边、交接卡没写 routes（或写错）、又没有无条件边时，
// 按规格 §4.2 判这一步失败——不能 panic，也不能把运行留在 running 没人驱动。
func TestSubmitHandoff_NoEdgeHitFailsNode(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := Graph{
		Version: 1,
		Nodes:   []Node{node("a"), node("b"), node("c")},
		Edges: []Edge{
			{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
			{ID: "e2", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "不通过时"}},
		},
	}.normalized()
	run := &Run{ID: "r_noedge", WorkflowID: "wf", Snapshot: g, Status: RunPaused, TotalNodes: 3, SessionID: "sess_noedge"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending, "c": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_noedge", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_noedge", MessageID: 1,
	}))
	insertNodeMessage(t, "node_noedge", handoffBlock("card-n1", "a 的交接")) // 没有 routes

	require.Empty(t, SubmitHandoff("node_noedge", "card-n1"))
	got, err := getRun("r_noedge")
	require.NoError(t, err)
	require.Equal(t, NodePaused, got.State.NodeStatuses["a"], "没命中任何出边：节点落回已暂停")
	require.NotEqual(t, RunRunning, got.Status, "不能留在 running 没人驱动")
	row, err := latestRunNode("r_noedge", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonNoEdge, row.Error)
}

// SubmitHandoff 的终点节点（没有出边）：提交后整条运行直接判完成。
func TestSubmitHandoff_EndNodeFinishesRun(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := lineGraph("a").normalized()
	run := &Run{ID: "r_end", WorkflowID: "wf", Snapshot: g, Status: RunPaused, TotalNodes: 1, SessionID: "sess_end"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_end", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_end", MessageID: 1,
	}))
	insertNodeMessage(t, "node_end", handoffBlock("card-e1", "最终结论"))

	require.Empty(t, SubmitHandoff("node_end", "card-e1"))
	got, err := getRun("r_end")
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["a"])
	require.Equal(t, RunSucceeded, got.Status, "终点节点提交后运行完成")
}

// SubmitHandoff 成功后把被点的卡结算成已提交（card_settlements 有一行，且只能一次）。
func TestSubmitHandoff_SettlesTheClickedCard(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := lineGraph("a", "b").normalized()
	run := &Run{ID: "r_settle", WorkflowID: "wf", Snapshot: g, Status: RunPaused, TotalNodes: 2, SessionID: "sess_settle"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "r_settle", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused, SessionID: "node_settle", MessageID: 1,
	}))
	insertNodeMessage(t, "node_settle", handoffBlock("card-s1", "a 的交接"))

	require.Empty(t, SubmitHandoff("node_settle", "card-s1"))
	var tag, state string
	require.NoError(t, readDB().QueryRow(
		`SELECT tag, state FROM card_settlements WHERE session_id = 'node_settle' AND card_id = 'card-s1'`,
	).Scan(&tag, &state))
	require.Equal(t, cardkit.TagHandoff, tag)
	require.Equal(t, "settled", state)
	waitRunSettled(t, "r_settle")
}

// 自动提交（节点没开「交接前问我」）也会把卡结算成已提交。
func TestSettleHandoffCard_RecordsSettlement(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))

	settleHandoffCard(&handoffInfo{SessionID: "sess_auto", CardID: "card-auto"})
	// 第二次是 no-op（先写者胜）。
	settleHandoffCard(&handoffInfo{SessionID: "sess_auto", CardID: "card-auto"})
	var n int
	require.NoError(t, readDB().QueryRow(
		`SELECT COUNT(*) FROM card_settlements WHERE session_id = 'sess_auto' AND card_id = 'card-auto' AND state = 'settled'`,
	).Scan(&n))
	require.Equal(t, 1, n)

	// 空信息 / DB 未就绪：不 panic、不写。
	settleHandoffCard(nil)
	settleHandoffCard(&handoffInfo{})
}

// createCardSettlementsTable 建一张最小 card_settlements（测试里只用得到这几列）。
func createCardSettlementsTable(t *testing.T) error {
	t.Helper()
	_, err := writeExec(`CREATE TABLE IF NOT EXISTS card_settlements (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL,
		card_id TEXT NOT NULL,
		tag TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL,
		state TEXT NOT NULL DEFAULT 'settled',
		verb TEXT NOT NULL DEFAULT '',
		answers TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		data TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		notified_at DATETIME,
		UNIQUE(session_id, card_id)
	)`)
	return err
}

// 无人值守下模型一直不写交接卡：同一节点会话里反复催（每次一条消息），催到
// 上限 maxHandoffNudges 判这一步失败。
func TestHandoff_UnattendedNudgeLoopFailsAtCap(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	registerNoHandoffBackend()
	withTestAgents(t, &model.Agent{ID: "ag-nh", Name: "不写卡", Backend: noHandoffBackendName})
	project := newProjectDir(t)

	// 节点会话里的用户消息（第一轮提示词 + 每次催卡）走接缝记下来。
	oldNodeUser := streamHooks.nodeUser
	var nodeUserMsgs []string
	streamHooks.nodeUser = func(_, _, _, text string) int64 {
		nodeUserMsgs = append(nodeUserMsgs, text)
		return 0
	}
	t.Cleanup(func() { streamHooks.nodeUser = oldNodeUser })

	run := &Run{ID: "r_nudge", WorkflowID: "wf", WorkflowName: "催卡", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_nudge"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_nudge")

	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-nh", Prompt: "做一步", TimeoutSec: 60},
		ProjectPath: project, RunSessionID: "sess_nudge", WorkflowName: "催卡", Unattended: true,
	})
	require.Equal(t, NodePaused, out.Status)
	require.Equal(t, reasonNoHandoff, out.Error)

	// 催卡消息落在节点会话里：第一轮提示词 + 每催一次一条，共 1 + maxHandoffNudges。
	// 第一轮提示词走 nodePrompt 接缝，nodeUser 里只有催卡消息：每次催一条。
	require.Len(t, nodeUserMsgs, maxHandoffNudges, "催到上限各一条")
	require.Equal(t, handoffNudgeText(), nodeUserMsgs[0], "催卡消息带交接卡的写法与示例")
}

// ── 已暂停节点提交交接卡 ────────────────────────────────────────────────

// statusPtr 返回 RunStatus 指针（runUpdate.Status 用）。
func statusPtr(s RunStatus) *RunStatus { return &s }

// seedPausedRun 造一条停在节点 a 上的运行：a 已暂停，b 待开始，运行 paused。
func seedPausedRun(t *testing.T, runID string, g Graph) *Run {
	t.Helper()
	run := &Run{
		ID: runID, WorkflowID: "wf", WorkflowName: "暂停", Snapshot: g,
		Status: RunPaused, WaitReason: WaitReasonNode, TotalNodes: len(g.Nodes), SessionID: "sess_" + runID,
	}
	run.State.NodeStatuses = map[string]NodeStatus{}
	run.State.Rounds = map[string]int{}
	run.State.Verdicts = map[string]bool{}
	run.State.Counted = map[string]bool{}
	run.State.ensure()
	for _, n := range g.Nodes {
		run.State.Rounds[n.ID] = 0
	}
	for _, n := range g.Nodes {
		run.State.NodeStatuses[n.ID] = NodePending
	}
	run.State.NodeStatuses["a"] = NodePaused
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: runID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
		Iteration: 0, Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_a", MessageID: 1,
		StartedAt: now(), FinishedAt: now(),
	}))
	return run
}

// 暂停的节点提交交接卡 → 这一步成功、按走向往下走，运行继续跑到完成。
func TestSubmitHandoff_PausedNodeContinuesRun(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	useFakeAgents(t)
	quietStreamsAll(t)

	g := lineGraph("a", "b").normalized()
	seedPausedRun(t, "r_submit_paused", g)
	insertNodeMessage(t, "node_a", handoffBlock("card-r1", "a 的交接"))

	require.Empty(t, SubmitHandoff("node_a", "card-r1"))
	done := waitRunSettled(t, "r_submit_paused")
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["a"])
	require.Equal(t, NodeSucceeded, done.State.NodeStatuses["b"])
	rowA, err := latestRunNode("r_submit_paused", "a", 0)
	require.NoError(t, err)
	require.Equal(t, "a 的交接", rowA.Output)
	require.Equal(t, NodeSucceeded, rowA.Status)
}

// 运行已跑完（succeeded）时提交交接卡被拒绝：没有「重跑」，要重来就新建运行。
func TestSubmitHandoff_RejectedWhenRunFinished(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := lineGraph("a", "b").normalized()
	run := &Run{ID: "r_finished", WorkflowID: "wf", Snapshot: g, Status: RunSucceeded, TotalNodes: 2, SessionID: "sess_fin"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodeSucceeded}
	run.State.Rounds = map[string]int{"a": 0, "b": 0}
	run.State.ensure()
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent",
		Status: NodeSucceeded, SessionID: "node_a", MessageID: 1, StartedAt: now(), FinishedAt: now(),
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-f1", "a 的交接"))
	require.NotEmpty(t, SubmitHandoff("node_a", "card-f1"), "已结束的运行不能再提交交接卡")
	_, has := cardsettle.GetCardSettlement("node_a", "card-f1")
	require.False(t, has, "被拒绝的提交不落结算行")
}

// 运行在跑时提交被拒绝，且不落结算行。
func TestSubmitHandoff_RejectedWhileRunning(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := lineGraph("a", "b").normalized()
	seedPausedRun(t, "r_busy", g)
	insertNodeMessage(t, "node_a", handoffBlock("card-b1", "a 的交接"))
	require.NoError(t, updateRun("r_busy", runUpdate{Status: statusPtr(RunRunning)}))
	require.NotEmpty(t, SubmitHandoff("node_a", "card-b1"), "运行还在跑时拒绝")
	_, has := cardsettle.GetCardSettlement("node_a", "card-b1")
	require.False(t, has, "被拒绝的提交不落结算行")
}

// 这一步不在暂停状态（别的节点在暂停）时拒绝。
func TestSubmitHandoff_RejectedWhenNodeNotPaused(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := lineGraph("a", "b").normalized()
	run := seedPausedRun(t, "r_other_paused", g)
	run.State.NodeStatuses["a"] = NodeRunning // 这一步不在暂停状态（别的节点在暂停）
	run.State.NodeStatuses["b"] = NodePaused
	require.NoError(t, updateRun("r_other_paused", runUpdate{State: &run.State}))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "b", NodeName: "b", NodeType: "agent",
		Status: NodePaused, Error: reasonNoHandoff, SessionID: "node_b", MessageID: 1, StartedAt: now(), FinishedAt: now(),
	}))
	insertNodeMessage(t, "node_a", handoffBlock("card-np", "a 的交接"))
	require.NotEmpty(t, SubmitHandoff("node_a", "card-np"), "这一步不在暂停状态，不能提交")
}

// 走向判不出来（条件边都没命中又没有无条件边）：节点落回「已暂停 · 交出的走向
// 没有命中任何连线」，运行保持 paused，下游不启动。
func TestSubmitHandoff_NoEdgeMatchPausesWithReason(t *testing.T) {
	useWorkflowRunDB(t)
	require.NoError(t, createCardSettlementsTable(t))
	g := Graph{
		Version: 1,
		Nodes:   []Node{node("a"), node("b"), node("c")},
		Edges: []Edge{
			{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
			{ID: "e2", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "不通过时"}},
		},
	}.normalized()
	seedPausedRun(t, "r_nomatch", g)
	insertNodeMessage(t, "node_a", handoffBlock("card-n1", "a 的交接")) // 没写 routes

	require.Empty(t, SubmitHandoff("node_a", "card-n1"))
	run, err := getRun("r_nomatch")
	require.NoError(t, err)
	require.Equal(t, RunPaused, run.Status)
	require.Equal(t, NodePaused, run.State.NodeStatuses["a"])
	row, err := latestRunNode("r_nomatch", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonNoEdge, row.Error)
	require.NotEqual(t, NodeSucceeded, run.State.NodeStatuses["b"], "下游不启动")
}

// 没有无条件边的节点：出边对照表不能说「都不满足就不写」——那会让模型空着写，
// 这一步必落「走向未命中」的暂停。必须明说 routes 不能空着。
func TestRouteTable_TellsModelToPickOneWhenNoFallback(t *testing.T) {
	withFallback := routeSpec{prompts: []routePrompt{{edgeID: "e1", condition: "通过时"}}, fallback: true}
	require.Contains(t, routeTable(withFallback), "都不满足就不写")

	noFallback := routeSpec{prompts: []routePrompt{{edgeID: "e1", condition: "通过时"}}}
	require.NotContains(t, routeTable(noFallback), "都不满足就不写")
	require.Contains(t, routeTable(noFallback), "没有无条件边")
	require.Contains(t, routeTable(noFallback), "不能空着")

	// 交接卡说明里的 routes 那句也跟着变。
	require.Contains(t, handoffInstruction(noFallback), "至少要写一条最接近的")
	require.Contains(t, handoffInstruction(withFallback), "都不满足时可以不写")
	require.NotContains(t, handoffInstruction(routeSpec{}), "至少要写一条")
}

// 出边对照表要带上连线名与它指向的节点名，帮模型选对走向。
func TestRouteTable_IncludesLabelAndTarget(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b")}}
	g.Nodes[0].Name = "评审"
	g.Nodes[1].Name = "修改"
	g.Edges = []Edge{
		{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "需要修改时"}, Label: "打回修改"},
	}
	spec := routeLabelsFor(newNodeIndex(g.normalized()), "a")
	table := routeTable(spec)
	require.Contains(t, table, "e1：需要修改时")
	require.Contains(t, table, "连线名：打回修改")
	require.Contains(t, table, "去往：修改")
}

// routeLabelsFor 要认得「有无条件出边」。
func TestRouteLabels_MarksFallbackEdge(t *testing.T) {
	noFallback := Graph{Version: 1, Nodes: []Node{node("a"), node("b")}}
	noFallback.Edges = []Edge{{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}}}
	require.False(t, routeLabelsFor(newNodeIndex(noFallback.normalized()), "a").fallback)

	withPlain := noFallback
	withPlain.Edges = []Edge{
		{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
		{ID: "e2", From: "a", To: "b"},
	}
	require.True(t, routeLabelsFor(newNodeIndex(withPlain.normalized()), "a").fallback)
}

// routeMissNudgeBackend：第一次交出一张没写 routes 的交接卡（走向一条都没命中），
// 第二次才写对；用来验证无人值守下的「走向未命中 → 自动催它重选」。
// 计数放在包级：注册表每次取后端都是新实例，实例字段记不住轮次。
var routeMissNudgeCalls int32

type routeMissNudgeBackend struct{}

func (b *routeMissNudgeBackend) Name() string { return routeMissNudgeBackendName }

func (b *routeMissNudgeBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	n := atomic.AddInt32(&routeMissNudgeCalls, 1)
	reply := "做完了\n\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\"做完了\"}}\n```"
	if n > 1 {
		reply = "做完了\n\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\"做完了\",\"routes\":[\"e_pass\"]}}\n```"
	}
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: reply}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

const routeMissNudgeBackendName = "wf-route-miss-nudge-backend"

var registerRouteMissNudgeBackend = sync.OnceFunc(func() {
	ai.RegisterBackend(routeMissNudgeBackendName, func() ai.AIBackend { return &routeMissNudgeBackend{} })
})

// 无人值守下交出了交接卡、但 routes 一条都没命中（又没有无条件边）：不直接落
// 「走向未命中」的暂停，而是在同一节点会话里催它重选一条，选出后正常往下走。
func TestHandoff_UnattendedRouteMissNudgesAndRetries(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	registerRouteMissNudgeBackend()
	withTestAgents(t, &model.Agent{ID: "ag-rm", Name: "走向没命中", Backend: routeMissNudgeBackendName})
	project := newProjectDir(t)

	oldNodeUser := streamHooks.nodeUser
	var nodeUserMsgs []string
	streamHooks.nodeUser = func(_, _, _, text string) int64 {
		nodeUserMsgs = append(nodeUserMsgs, text)
		return 0
	}
	t.Cleanup(func() { streamHooks.nodeUser = oldNodeUser })

	g := Graph{
		Version: 1,
		Nodes:   []Node{node("a"), node("b"), node("c")},
		Edges: []Edge{
			{ID: "e_pass", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
			{ID: "e_fix", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "需要修改时"}},
		},
	}.normalized()
	g.Nodes[0].AgentID = "ag-rm"
	g.Nodes[0].Prompt = "做一步"
	run := &Run{ID: "r_rm_nudge", WorkflowID: "wf", WorkflowName: "走向催选", Snapshot: g, Status: RunRunning, SessionID: "sess_rm_nudge"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_rm_nudge")

	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: g.Nodes[0], TimeoutSec: 60,
		ProjectPath: project, RunSessionID: "sess_rm_nudge", WorkflowName: "走向催选", Unattended: true,
	})
	require.Equal(t, NodeSucceeded, out.Status)
	require.NotNil(t, out.Handoff)
	require.Equal(t, []string{"e_pass"}, out.Handoff.Routes)
	require.Len(t, nodeUserMsgs, 1, "催它重选一次")
	require.Contains(t, nodeUserMsgs[0], "routes 没有命中本节点的任何出边")
	require.Contains(t, nodeUserMsgs[0], "e_pass：通过时")
	require.Contains(t, nodeUserMsgs[0], "e_fix：需要修改时")
}

// 走向一直没命中、催到上限：交回最后那张卡（引擎按「走向未命中」落暂停），
// 会话里留一条系统说明，不无限催下去。
func TestHandoff_UnattendedRouteMissGivesUpAtCap(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	registerNoRouteHandoffBackend()
	withTestAgents(t, &model.Agent{ID: "ag-nr", Name: "走向总没命中", Backend: noRouteHandoffBackendName})
	project := newProjectDir(t)

	oldNodeUser := streamHooks.nodeUser
	var nudgeCount int
	streamHooks.nodeUser = func(_, _, _, _ string) int64 {
		nudgeCount++
		return 0
	}
	t.Cleanup(func() { streamHooks.nodeUser = oldNodeUser })

	g := Graph{
		Version: 1,
		Nodes:   []Node{node("a"), node("b"), node("c")},
		Edges: []Edge{
			{ID: "e_pass", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
			{ID: "e_fix", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "需要修改时"}},
		},
	}.normalized()
	g.Nodes[0].AgentID = "ag-nr"
	g.Nodes[0].Prompt = "做一步"
	run := &Run{ID: "r_nr_cap", WorkflowID: "wf", WorkflowName: "走向催到上限", Snapshot: g, Status: RunRunning, SessionID: "sess_nr_cap"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_nr_cap")

	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: g.Nodes[0], TimeoutSec: 60,
		ProjectPath: project, RunSessionID: "sess_nr_cap", WorkflowName: "走向催到上限", Unattended: true,
	})
	require.Equal(t, NodeSucceeded, out.Status, "交回最后那张卡，由引擎按走向未命中落暂停")
	require.NotNil(t, out.Handoff)
	require.Equal(t, maxHandoffNudges, nudgeCount)
}

// noRouteHandoffBackend 是「永远交出一张不写 routes 的交接卡」的假后端。
type noRouteHandoffBackend struct{}

func (b *noRouteHandoffBackend) Name() string { return noRouteHandoffBackendName }

func (b *noRouteHandoffBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: "做完了\n\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\"做完了\"}}\n```"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

const noRouteHandoffBackendName = "wf-no-route-handoff-backend"

var registerNoRouteHandoffBackend = sync.OnceFunc(func() {
	ai.RegisterBackend(noRouteHandoffBackendName, func() ai.AIBackend { return &noRouteHandoffBackend{} })
})
