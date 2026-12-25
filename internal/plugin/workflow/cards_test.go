package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// cards_test.go 覆盖确认点 / 打回 / 返工预算（P3），不起任何真实会话：
// 引擎跑假执行器，卡片消息写进假的 streamHooks。

// cardRecorder 记录写过的卡片消息（内容与 id）。
type cardRecorder struct {
	blocks []model.ContentBlock
	nextID int64
}

func recordCards(t *testing.T) *cardRecorder {
	t.Helper()
	rec := &cardRecorder{nextID: 100}
	old := streamHooks
	streamHooks.card = func(_, _ string, b model.ContentBlock) (int64, error) {
		rec.blocks = append(rec.blocks, b)
		rec.nextID++
		return rec.nextID, nil
	}
	t.Cleanup(func() { streamHooks = old })
	return rec
}

// confirmGraph：s → a → b。交互模式下每个节点成功产出后都会停在流转确认点
// （确认不再是节点级配置）。
func confirmGraph() Graph {
	g := lineGraph("s", "a", "b")
	return g.normalized()
}

// runAndWaitApproval 用交互模式跑一遍：每个节点成功产出后停在流转确认点。
func runAndWaitApproval(t *testing.T, run *Run, exec *fakeExec) *cardRecorder {
	t.Helper()
	// quietStreams 在 newInteractiveEngine 里跑，所以卡片的接缝要在它之后装。
	e := newInteractiveEngine(t, run, exec)
	rec := recordCards(t)
	res := e.drive(context.Background(), run)
	require.Equal(t, RunWaitingApproval, res.status, "确认点应停在 waiting_approval")
	return rec
}

func decodeCard(t *testing.T, b model.ContentBlock) confirmCardInput {
	t.Helper()
	require.Equal(t, "tool_use", b.Type)
	require.Equal(t, confirmToolName, b.Name)
	raw, err := json.Marshal(b.Input)
	require.NoError(t, err)
	var in confirmCardInput
	require.NoError(t, json.Unmarshal(raw, &in))
	return in
}

func TestConfirm_EntersWaitingAndWritesCard(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{}}
	rec := runAndWaitApproval(t, run, exec)

	// 交互模式下每个节点跑完都停：第一个节点 s 之前没有上游可以打回，所以
	// 卡片的打回候选是空的（界面据此不显示打回按钮）。
	require.Equal(t, NodeWaitingApproval, run.State.NodeStatuses["s"])
	require.False(t, run.State.Verdicts["es"], "确认前不应判定出边")
	require.Equal(t, []string{"s"}, exec.calls, "后面的节点不能先跑")

	require.Len(t, rec.blocks, 1)
	in := decodeCard(t, rec.blocks[0])
	require.Equal(t, run.ID, in.RunID)
	require.Equal(t, "s", in.NodeID)
	require.Contains(t, in.Title, "s")
	require.Empty(t, in.RejectTargets, "第一个节点没有上游专家组可打回")

	// 记录状态也是 waiting_approval。
	row, err := latestRunNode(run.ID, "s", 0)
	require.NoError(t, err)
	require.Equal(t, NodeWaitingApproval, row.Status)
}

// 第二个节点停下来时：打回候选是它上游的专家步骤。
func TestConfirm_SecondNodeListsUpstreamTargets(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph()
	run := &Run{ID: "r2", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newInteractiveEngine(t, run, exec)
	e.drive(context.Background(), run)
	// 放行 s，a 跑完后停在它的确认点。
	resumeAfterApproval(run, "s")

	rec := recordCards(t)
	run.Status = RunRunning
	e2 := newInteractiveEngine(t, run, exec)
	rec = recordCards(t)
	res := e2.drive(context.Background(), run)
	require.Equal(t, RunWaitingApproval, res.status, "a 跑完要停在确认点")

	require.Len(t, rec.blocks, 1)
	in := decodeCard(t, rec.blocks[0])
	require.Equal(t, "a", in.NodeID)
	require.Len(t, in.RejectTargets, 1, "只有上游专家 s 能当打回目标")
	require.Equal(t, "s", in.RejectTargets[0].ID)
}

// 无人值守不计流转确认点：没人能点「同意 / 打回 / 终止」，停下来只会卡到
// 等待超时。定时触发的运行建出来就是无人值守，一路跑完。
func TestConfirm_SkippedForScheduledRun(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph()
	require.False(t, needsFlowConfirm(&Run{Unattended: true}), "无人值守不停确认点")
	require.True(t, needsFlowConfirm(&Run{}), "交互式每个节点成功后都停")

	quietStreams(t)
	rec := recordCards(t)
	run := &Run{
		ID: "rc", WorkflowID: "wf", WorkflowName: "定时确认", Snapshot: g, Status: RunRunning,
		Trigger: TriggerCron, TriggerRef: "7", TotalNodes: len(g.Nodes), Unattended: true,
	}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e := newFakeEngine(t, run, exec)
	res := e.drive(context.Background(), run)

	require.NotEqual(t, RunWaitingApproval, res.status, "无人值守不该停在待确认")
	require.Empty(t, rec.blocks, "不该写确认卡")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["a"], "确认点自动当作通过")
	require.Equal(t, []string{"s", "a", "b"}, exec.calls, "应一路跑完")
}

func TestConfirm_ApproveTakesEdges(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	runAndWaitApproval(t, run, exec)

	// 放行：节点成功、出边 a→b 走通、b 重新就绪。用手工方式验证 resumeAfterApproval
	// 的账本结果（StartRun 会起真实调度，这里只验证它做的事）。
	resumeAfterApproval(run, "a")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["a"])
	require.True(t, run.State.Verdicts["ea"], "放行后应判定出边")
	require.Equal(t, RunRunning, run.Status)
}

// 放行后必须保留节点本轮提交的路由值：条件出边要在确认通过后才判定，
// 路由块本身已从产出正文删掉，只存在内存里的话放行后会误走默认边。
func TestConfirm_ApproveKeepsRoutesForConditionalEdges(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := Graph{
		Version: 1,
		Nodes: []Node{
			node("s", NodeTypeAgent), node("a", NodeTypeAgent), node("b", NodeTypeAgent),
		},
		Edges: []Edge{
			{ID: "e_yes", From: "s", To: "a", When: WhenSuccess, Condition: Condition{Type: ConditionPrompt, Prompt: "命中"}},
			{ID: "e_def", From: "s", To: "b", When: WhenSuccess, Condition: Condition{Type: ConditionNone}, Default: true},
		},
	}.normalized()
	run := &Run{ID: "r_route", WorkflowID: "wf", WorkflowName: "路由", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{results: map[string]nodeOutcome{
		"s": {Status: NodeSucceeded, Output: "out-s", Routes: []string{"e_yes"}},
	}}
	e := newInteractiveEngine(t, run, exec)
	rec := recordCards(t)
	res := e.drive(context.Background(), run)
	require.Equal(t, RunWaitingApproval, res.status)
	require.Len(t, rec.blocks, 1)
	require.Equal(t, []string{"e_yes"}, run.State.Routes["s"], "进确认点时路由值应落进账本")

	resumeAfterApproval(run, "s")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["s"])
	require.True(t, run.State.Verdicts["e_yes"], "放行后应走命中分支")
	require.False(t, run.State.Verdicts["e_def"], "默认边不应被误走")
	require.Empty(t, run.State.Routes["s"], "放行后路由值应被消费掉")
}

func TestConfirm_RejectResetsTargetAndDescendants(t *testing.T) {
	useFixtureDB(t)
	// s → a(确认，打回 s) → b，且 a 还有一条旁支 c（成功分支），上一轮 c 也跑过。
	g := confirmGraph()
	g.Nodes = append(g.Nodes, node("c", NodeTypeAgent))
	g.Edges = append(g.Edges, Edge{ID: "ac", From: "a", To: "c", When: WhenSuccess})
	g = g.normalized()

	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunWaitingApproval, TotalNodes: len(g.Nodes)}
	run.State.NodeStatuses = map[string]NodeStatus{
		"s": NodeSucceeded, "a": NodeWaitingApproval, "b": NodePending, "c": NodeSucceeded,
	}
	run.State.Verdicts = map[string]bool{"es": true, "ac": true}
	run.State.Rounds = map[string]int{"s": 0, "a": 0, "b": 0, "c": 0}
	require.NoError(t, insertRun(run))

	resetForRework(run, "a", "s", "再检查一遍")

	// 目标及其所有后代回到 pending（含确认节点自己）。
	for _, id := range []string{"s", "a", "b", "c"} {
		require.Equal(t, NodePending, run.State.NodeStatuses[id], "节点 %s 应重置为 pending", id)
	}
	// 被重置节点的出边判定必须清掉，否则两条分支会同时跑。
	require.False(t, run.State.Verdicts["ac"], "c 的出边判定应清掉")
	// 上游 s 的出边也要清（它要重跑）。
	require.False(t, run.State.Verdicts["es"])
	// 人工意见带给目标节点。
	require.Equal(t, "再检查一遍", run.State.Manual["s"])
	require.Equal(t, RunRunning, run.Status)
}

// 打回时旧记录要按**每个节点自己的轮次**标 stale：回边进入过的节点轮次比
// 打回目标高（图里 n1→n2→n1 走了一圈后 n2 在第 2 轮），拿目标的轮次一刀切
// 会把确认节点那一轮的 waiting_approval 记录漏掉，结构视图里就一直挂着一条
// 永远点不完的「待你确认」。
func TestConfirm_RejectMarksConfirmNodeAtItsOwnRound(t *testing.T) {
	useFixtureDB(t)
	g := Graph{
		Version: 1,
		Nodes:   []Node{node("n0", NodeTypeAgent), node("n1", NodeTypeAgent), node("n2", NodeTypeAgent)},
		Edges: []Edge{
			{ID: "e1", From: "n0", To: "n1", When: WhenSuccess},
			{ID: "e2", From: "n1", To: "n2", When: WhenSuccess},
			{ID: "e3", From: "n2", To: "n1", When: WhenSuccess},
		},
	}.normalized()
	run := &Run{ID: "r_round", WorkflowID: "wf", WorkflowName: "循环", Snapshot: g, Status: RunWaitingApproval, TotalNodes: len(g.Nodes)}
	run.State.NodeStatuses = map[string]NodeStatus{"n0": NodePending, "n1": NodePending, "n2": NodeWaitingApproval}
	run.State.Rounds = map[string]int{"n0": 0, "n1": 1, "n2": 1}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "n0", NodeName: "n0", NodeType: "agent", Iteration: 0, Status: NodeSucceeded}))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "n1", NodeName: "n1", NodeType: "agent", Iteration: 1, Status: NodeSucceeded}))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "n2", NodeName: "n2", NodeType: "agent", Iteration: 1, Status: NodeWaitingApproval}))

	resetForRework(run, "n2", "n0", "重来")

	row, err := latestRunNode(run.ID, "n2", 1)
	require.NoError(t, err)
	require.Equal(t, NodeStale, row.Status, "确认节点自己那一轮的记录要标 stale，不能留着 waiting_approval")
	row, err = latestRunNode(run.ID, "n1", 1)
	require.NoError(t, err)
	require.Equal(t, NodeStale, row.Status)
	row, err = latestRunNode(run.ID, "n0", 0)
	require.NoError(t, err)
	require.Equal(t, NodeStale, row.Status)
}

// 打回不设上限：同一目标被反复打回多少轮都还能继续打回（以前有「最多返工
// 次数」，用完后运行直接失败）。这里按账本层验证 —— ConfirmNode 末尾会起真实
// 调度，不适合单测里反复调。
func TestConfirm_RejectHasNoReworkCap(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := confirmGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunWaitingApproval, TotalNodes: len(g.Nodes), SessionID: "sess_run", ProjectPath: t.TempDir()}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingApproval, "b": NodePending}
	run.State.Verdicts = map[string]bool{"es": true}
	require.NoError(t, insertRun(run))

	for i := range 5 {
		run.State.NodeStatuses["a"] = NodeWaitingApproval
		run.State.NodeStatuses["s"] = NodeSucceeded
		applyReject(run, "a", "s", fmt.Sprintf("第 %d 次意见", i+1))
		require.Equal(t, NodePending, run.State.NodeStatuses["s"], "第 %d 次打回也该重置目标", i+1)
		require.Equal(t, NodePending, run.State.NodeStatuses["a"])
		require.Equal(t, RunRunning, run.Status)
	}
	// 每轮的意见都累加进目标节点的补充（下一轮提示词能看到前面说过什么）。
	require.Contains(t, run.State.Manual["s"], "第 1 次意见")
	require.Contains(t, run.State.Manual["s"], "第 5 次意见")
}

// 打回目标由用户当场选：必须给目标、目标必须存在、必须是本节点的上游专家节点。
func TestValidateRejectTarget(t *testing.T) {
	g := confirmGraph() // s → a(确认) → b
	cases := []struct {
		name   string
		target string
		msg    string
	}{
		{name: "缺少目标", target: "", msg: "reject requires a target step"},
		{name: "目标不存在", target: "nope", msg: "reject target does not exist"},
		{name: "目标不是上游（下游 b）", target: "b", msg: "reject target must be upstream"},
		{name: "目标是自己", target: "a", msg: "reject target must be upstream"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRejectTarget(g, "a", tc.target)
			require.Error(t, err)
			var ge *GraphError
			require.ErrorAs(t, err, &ge)
			require.Equal(t, 400, ge.Status)
			require.Contains(t, ge.Msg, tc.msg)
		})
	}
	t.Run("上游专家节点可用", func(t *testing.T) {
		require.NoError(t, validateRejectTarget(g, "a", "s"))
	})
}

// 打回目标必须是专家节点：现在节点只有专家一种，未知类型（老数据）仍拒绝。
func TestValidateRejectTarget_MustBeAgent(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{{ID: "s", Type: NodeType("script"), Name: "s"}, node("a", NodeTypeAgent)}, Edges: []Edge{edge("e1", "s", "a")}}
	g = g.normalized()
	err := validateRejectTarget(g, "a", "s")
	require.Error(t, err)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Contains(t, ge.Msg, "reject target must be an agent step")
}

func TestConfirm_CardInputRoundTripsThroughContent(t *testing.T) {
	useFixtureDB(t)
	// 卡片落库后能从消息里定位回来（output 写回走的是 parseContentBlocks）。
	rec := recordCards(t)
	_ = rec
	block := model.ContentBlock{
		Type: "tool_use", Name: confirmToolName, ID: "wfconfirm_1",
		Input: map[string]any{
			"runId": "r1", "nodeId": "a", "title": "t", "preview": "p",
			"rejectTargets": []confirmTarget{{ID: "s", Name: "s"}},
		},
		Done: false,
	}
	// 生产写卡片走 defaultCardMessage：对象信封（{"blocks":[…]}）。
	// 前端把整段 JSON 当正文渲染，刷新后卡片消失——这里按同一形状断言。
	content, err := marshalBlocks([]model.ContentBlock{block}, `{"blocks":[]}`)
	require.NoError(t, err)
	require.Contains(t, content, `"blocks"`)

	blocks, ok := parseContentBlocks(content)
	require.True(t, ok)
	require.Len(t, blocks, 1)
	require.Equal(t, "a", blocks[0].Input["nodeId"])

	blocks[0].Output = `{"action":"approve"}`
	blocks[0].Done = true
	back, err := marshalBlocks(blocks, content)
	require.NoError(t, err)
	again, ok := parseContentBlocks(back)
	require.True(t, ok)
	require.True(t, again[0].Done)
	require.JSONEq(t, `{"action":"approve"}`, again[0].Output)
}

func TestConfirmNode_ApproveAndRejectThroughStore(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	recordCards(t)

	g := confirmGraph()
	run := &Run{
		ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunWaitingApproval,
		TotalNodes: len(g.Nodes), SessionID: "sess_run",
	}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingApproval, "b": NodePending}
	run.State.Verdicts = map[string]bool{"es": true}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "a", NodeName: "a", NodeType: "agent", Iteration: 0, Status: NodeWaitingApproval}))

	// 直接调账本层（ConfirmNode 末尾的 StartRun 会起真实调度，这里只验证它
	// 之前做的状态迁移）。
	resumeAfterApproval(run, "a")
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["a"])
	require.True(t, run.State.Verdicts["ea"])

	row, err := latestRunNode("r1", "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeSucceeded, row.Status, "放行后记录也要改成 succeeded")
}

func TestConfirmNode_RejectNeedsComment(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunWaitingApproval, SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeWaitingApproval}
	require.NoError(t, insertRun(run))

	_, err := ConfirmNode(run.ID, "a", "reject", "   ", "s", nil)
	require.Error(t, err)
}

func TestConfirmNode_RejectsWhenNotWaiting(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph()
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunRunning, SessionID: "sess_run"}
	require.NoError(t, insertRun(run))

	_, err := ConfirmNode(run.ID, "a", "approve", "", "", nil)
	require.Error(t, err)
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, 409, ge.Status)
}

// 卡片落库 + 结果写回走真实 chat_history（insert 一条消息，再定位、改块）。
func TestConfirm_ResultWrittenBackToMessage(t *testing.T) {
	useFixtureDB(t)
	insertWorkflowChatTables(t)

	rec := recordCards(t)
	_ = rec
	// 直接造一条 assistant 消息（形状与 writeCardMessage 相同）。
	block := model.ContentBlock{
		Type: "tool_use", Name: confirmToolName, ID: "wfconfirm_row1",
		Input: map[string]any{
			"runId": "r1", "nodeId": "a", "title": "「a」完成，等你确认",
			"preview": "out-a", "rejectTargets": []confirmTarget{{ID: "s", Name: "s"}},
		},
		Done: false,
	}
	content, err := marshalBlocks([]model.ContentBlock{block}, "")
	require.NoError(t, err)
	_, err = writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess_run', 'assistant', 'workflow', ?, 0)`, content)
	require.NoError(t, err)

	oldFind, oldUpdate := cardHooks.findCardMessage, cardHooks.updateMessageContent
	cardHooks.updateMessageContent = func(messageID int, content string) error {
		_, err := writeExec(`UPDATE chat_history SET content = ? WHERE id = ?`, content, messageID)
		return err
	}
	cardHooks.findCardMessage = func(sessionID, nodeID string) (int64, int, string, bool) {
		var id int64
		var content string
		_ = readDB().QueryRow(`SELECT id, content FROM chat_history WHERE session_id = ? ORDER BY id DESC LIMIT 1`, sessionID).Scan(&id, &content)
		if idx, ok := findCardInContent(content, nodeID); ok {
			return id, idx, content, true
		}
		return 0, 0, "", false
	}
	t.Cleanup(func() {
		cardHooks.findCardMessage = oldFind
		cardHooks.updateMessageContent = oldUpdate
	})

	run := &Run{ID: "r1", SessionID: "sess_run"}
	msgID, idx, content2, ok := findConfirmMessage("sess_run", "a")
	require.True(t, ok)
	require.Equal(t, 0, idx, "消息里只有这一块卡片")
	require.Equal(t, "a", content2Of(firstBlock(t, content2), "nodeId"))

	writeConfirmResult(run, "a", "reject", "再检查一遍", "s")

	// 读回来：output 是结果 JSON、done=true。
	var got string
	require.NoError(t, readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	blocks, ok := parseContentBlocks(got)
	require.True(t, ok)
	require.Len(t, blocks, 1)
	require.True(t, blocks[0].Done)
	// 打回目标也一起存进卡片结果（用户当场选的那个）。
	require.JSONEq(t, `{"action":"reject","comment":"再检查一遍","rejectTo":"s"}`, blocks[0].Output)
}

func firstBlock(t *testing.T, content string) model.ContentBlock {
	t.Helper()
	blocks, ok := parseContentBlocks(content)
	require.True(t, ok)
	require.NotEmpty(t, blocks)
	return blocks[0]
}

func content2Of(b model.ContentBlock, key string) string {
	v, _ := b.Input[key].(string)
	return v
}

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

// 确认卡的打回候选就是该节点的上游专家步骤（按图里的节点顺序）。
func TestWriteConfirmCard_ListsUpstreamAgentTargets(t *testing.T) {
	useFixtureDB(t)
	// s → m → a(确认) → b
	g := Graph{
		Version: 1,
		Nodes:   []Node{node("s", NodeTypeAgent), node("m", NodeTypeAgent), node("a", NodeTypeAgent), node("b", NodeTypeAgent)},
		Edges:   []Edge{edge("e1", "s", "m"), edge("e2", "m", "a"), edge("e3", "a", "b")},
	}
	g = g.normalized()
	run := &Run{ID: "r1", SessionID: "s", Snapshot: g}
	e := newFakeEngine(t, run, &fakeExec{})
	// 卡片接缝要在引擎构造（它会调 quietStreams 抹掉接缝）之后装上。
	rec := recordCards(t)
	e.projectPath = "/tmp/p"
	e.writeConfirmCard(run, *nodeByID(g, "a"), "", "很长的产出")

	require.Len(t, rec.blocks, 1)
	in := decodeCard(t, rec.blocks[0])
	require.Contains(t, in.Title, "a")
	require.Len(t, in.RejectTargets, 2, "上游的 s 与 m 都是打回候选")
	require.Equal(t, "s", in.RejectTargets[0].ID)
	require.Equal(t, "m", in.RejectTargets[1].ID)
}

// 定时运行的等待超时：到点后落 failed，未在等待的运行不受影响。
func TestWaitTimeout_SettlesScheduledWaitingRun(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	g := confirmGraph()
	scheduled := &Run{
		ID: "cron1", WorkflowID: "wf", Snapshot: g, Status: RunWaitingApproval,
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
	require.Equal(t, RunFailed, gotCron.Status)
	require.Contains(t, gotCron.Error, "等待超时")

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

func TestWaitTimeout_ReplacedOnReEnterAndStopped(t *testing.T) {
	run := &Run{ID: "cron2", Trigger: TriggerCron}
	restore := SetSettingsForTest(Settings{Concurrency: 1, CronWaitTimeout: time.Hour})
	defer restore()

	scheduleWaitTimeout(run)
	scheduleWaitTimeout(run) // 替换而不是叠加
	waitTimers.Lock()
	n := len(waitTimers.m)
	waitTimers.Unlock()
	require.Equal(t, 1, n)

	stopWaitTimeout(run.ID)
	waitTimers.Lock()
	_, still := waitTimers.m[run.ID]
	waitTimers.Unlock()
	require.False(t, still)
}

// 允许提问的节点可以连续多轮问答：再次提问仍停在 waiting_input，不再判失败。
func TestEnterAskCard_SecondAskStaysWaiting(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	g := lineGraph("a").normalized()
	run := &Run{ID: "r_ask", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 1}
	run.State.ensure()
	e := newEngine(run, "/tmp/proj", "sess")
	n := e.nodeByID["a"]
	row := &RunNode{RunID: "r_ask", NodeID: "a", ExecSeq: 0}

	first := e.enterAskCard(run, &run.State, n, row, nodeOutcome{Status: NodeWaitingInput, MsgID: 1})
	require.Equal(t, RunWaitingInput, first.status)
	require.Equal(t, 1, run.State.AskCounts["a"])

	second := e.enterAskCard(run, &run.State, n, row, nodeOutcome{Status: NodeWaitingInput, MsgID: 2})
	require.Equal(t, RunWaitingInput, second.status)
	require.Equal(t, 2, run.State.AskCounts["a"])
	require.Equal(t, NodeWaitingInput, run.State.NodeStatuses["a"])
}

// 节点级「允许提问」：交互式运行下关掉开关的节点提问不算等待（不算 waiting_input，
// 走成功产出继续流转）；开着的节点照旧停在等待。无人值守时开不开都不算等待。
func TestNodeAsked_AllowQuestionSwitch(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	off := false
	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "允许提问"},
		{ID: "b", Type: NodeTypeAgent, Name: "不许提问", AllowQuestion: &off},
	}}
	g = g.normalized()

	// 交互式：a 开着 → 停在等待；b 关着 → 不等待。
	run := &Run{ID: "r_aq", WorkflowID: "wf", Snapshot: g, Status: RunRunning}
	require.True(t, nodeAsked(g.Nodes[0], run, nodeOutcome{Status: NodeWaitingInput, Asked: true}))
	require.False(t, nodeAsked(g.Nodes[1], run, nodeOutcome{Status: NodeWaitingInput, Asked: true}))
	require.False(t, nodeAsked(g.Nodes[1], run, nodeOutcome{Status: NodeSucceeded, Asked: true}))

	// 无人值守时执行器不把 ask 卡识别成等待（Interactive=false → ModeScheduled），
	// Asked 恒为 false，所以这里按「成功产出」判定即可。
	un := &Run{ID: "r_aq2", WorkflowID: "wf", Snapshot: g, Status: RunRunning, Unattended: true}
	require.False(t, nodeAsked(g.Nodes[0], un, nodeOutcome{Status: NodeSucceeded, Asked: false}))
}

// 交互式运行下关掉「允许提问」的节点被 fake 执行器报成 waiting_input 时，
// 引擎不把它当等待：按成功产出继续往下走。
func TestEngine_AllowQuestionOffNodeDoesNotWait(t *testing.T) {
	useFixtureDB(t)
	off := false
	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "澄清", AllowQuestion: &off},
		{ID: "w", Type: NodeTypeAgent, Name: "执行"},
	}}
	g.Edges = []Edge{{ID: "e1", From: "a", To: "w", When: WhenSuccess, Condition: Condition{Type: ConditionNone}}}
	g = g.normalized()

	run := &Run{ID: "r_aq3", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	exec := &fakeExec{seq: map[string][]nodeOutcome{
		"a": {{Status: NodeSucceeded, Asked: true, Output: "我按最合理假设继续了"}},
	}}
	e := newFakeEngine(t, run, exec)

	res := e.drive(context.Background(), run)
	require.NotEqual(t, RunWaitingInput, res.status, "开关关掉的节点提问不算等待")
	require.Equal(t, []string{"a", "w"}, exec.called(), "不等待，继续推进下游")
}
