package workflow

import (
	"context"
	"encoding/json"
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

// confirmGraph：s → a → b（a 开确认，打回目标是 s）。
func confirmGraph(rejectTo string, maxReworks int) Graph {
	g := lineGraph("s", "a", "b")
	g = g.normalized()
	for i := range g.Nodes {
		if g.Nodes[i].ID == "a" {
			g.Nodes[i].Confirm = ConfirmConfig{Enabled: true, RejectTo: rejectTo, MaxReworks: maxReworks}
		}
	}
	return g
}

func runAndWaitApproval(t *testing.T, run *Run, exec *fakeExec) *cardRecorder {
	t.Helper()
	quietStreams(t)
	rec := recordCards(t)
	e := newFakeEngine(t, run, exec)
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
	g := confirmGraph("s", 2)
	run := &Run{ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	require.NoError(t, insertRun(run))

	exec := &fakeExec{results: map[string]nodeOutcome{}}
	rec := runAndWaitApproval(t, run, exec)

	// 停在确认点：节点 waiting_approval，运行 waiting_approval，且没走 a 的出边。
	require.Equal(t, NodeWaitingApproval, run.State.NodeStatuses["a"])
	require.False(t, run.State.Verdicts["ea"], "确认前不应判定出边")
	require.Equal(t, []string{"s", "a"}, exec.calls, "下游 b 不能先跑")

	require.Len(t, rec.blocks, 1)
	in := decodeCard(t, rec.blocks[0])
	require.Equal(t, run.ID, in.RunID)
	require.Equal(t, "a", in.NodeID)
	require.Contains(t, in.Title, "a")
	require.Equal(t, "s", in.RejectTo, "rejectTo 用目标节点名字")
	require.Equal(t, "confirm", in.Kind)

	// 记录状态也是 waiting_approval。
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodeWaitingApproval, row.Status)
}

func TestConfirm_ApproveTakesEdges(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph("s", 2)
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

func TestConfirm_RejectResetsTargetAndDescendants(t *testing.T) {
	useFixtureDB(t)
	// s → a(确认，打回 s) → b，且 a 还有一条旁支 c（成功分支），上一轮 c 也跑过。
	g := confirmGraph("s", 3)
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
	require.Equal(t, "再检查一遍", run.Manual["s"])
	require.Equal(t, RunRunning, run.Status)
}

func TestConfirm_BudgetExhaustedThenRejectFailsRun(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	recordCards(t)
	g := confirmGraph("s", 1)
	run := &Run{
		ID: "r1", WorkflowID: "wf", WorkflowName: "确认", Snapshot: g, Status: RunWaitingApproval,
		TotalNodes: len(g.Nodes), SessionID: "sess_run", ProjectPath: t.TempDir(),
	}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingApproval, "b": NodePending}
	run.State.Reworks = map[string]int{"s": 1} // 预算已用完（第二张卡的状态）
	run.State.Verdicts = map[string]bool{"es": true}
	require.NoError(t, insertRun(run))

	// 没有卡片消息时写回是空操作——这里替换成简单实现，聚焦状态机。
	oldFind, oldUpdate := cardHooks.findCardMessage, cardHooks.updateMessageContent
	cardHooks.findCardMessage = func(string, string) (int64, int, string, bool) { return 0, 0, "", false }
	cardHooks.updateMessageContent = func(int, string) error { return nil }
	t.Cleanup(func() {
		cardHooks.findCardMessage = oldFind
		cardHooks.updateMessageContent = oldUpdate
	})

	// 此时再打回：运行直接失败，不再写卡、不再重置。
	got, err := ConfirmNode(run.ID, "a", "reject", "还是不行", nil)
	require.NoError(t, err)
	require.Equal(t, RunFailed, got.Status)
	require.Contains(t, got.Error, "返工次数已用完")
	require.Equal(t, NodeFailed, got.State.NodeStatuses["a"])
	require.Equal(t, NodeSucceeded, got.State.NodeStatuses["s"], "失败时不再重置上游")
}

func TestConfirm_CardInputRoundTripsThroughContent(t *testing.T) {
	useFixtureDB(t)
	// 卡片落库后能从消息里定位回来（output 写回走的是 parseContentBlocks）。
	rec := recordCards(t)
	_ = rec
	block := model.ContentBlock{
		Type: "tool_use", Name: confirmToolName, ID: "wfconfirm_1",
		Input: map[string]any{"runId": "r1", "nodeId": "a", "title": "t", "preview": "p", "rejectTo": "s"},
		Done:  false,
	}
	// 生产写卡片走 defaultCardMessage：对象信封（{"blocks":[…]}）。裸数组会让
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

	g := confirmGraph("s", 2)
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

func TestConfirmNode_RejectTargetRequired(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph("", 2)
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunWaitingApproval, SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingApproval, "b": NodePending}
	require.NoError(t, insertRun(run))

	_, err := ConfirmNode(run.ID, "a", "reject", "不行", nil)
	require.Error(t, err, "没有打回目标时拒绝动作应报错而不是静默通过")
	var ge *GraphError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, 400, ge.Status)
}

func TestConfirmNode_RejectNeedsComment(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph("s", 2)
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunWaitingApproval, SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeWaitingApproval}
	require.NoError(t, insertRun(run))

	_, err := ConfirmNode(run.ID, "a", "reject", "   ", nil)
	require.Error(t, err)
}

func TestConfirmNode_RejectsWhenNotWaiting(t *testing.T) {
	useFixtureDB(t)
	g := confirmGraph("s", 2)
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunRunning, SessionID: "sess_run"}
	require.NoError(t, insertRun(run))

	_, err := ConfirmNode(run.ID, "a", "approve", "", nil)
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
			"preview": "out-a", "rejectTo": "s", "kind": "confirm",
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

	writeConfirmResult(run, "a", "reject", "再检查一遍")

	// 读回来：output 是结果 JSON、done=true。
	var got string
	require.NoError(t, readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	blocks, ok := parseContentBlocks(got)
	require.True(t, ok)
	require.Len(t, blocks, 1)
	require.True(t, blocks[0].Done)
	require.JSONEq(t, `{"action":"reject","comment":"再检查一遍"}`, blocks[0].Output)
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

// 预算用尽：approve 应按「人工放行」重置上游重跑，而不是把节点直接标成功。
func TestConfirm_BudgetCardApproveResetsTarget(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)
	recordCards(t)
	g := confirmGraph("s", 1)
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunWaitingApproval, SessionID: "sess_run"}
	run.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodeWaitingApproval, "b": NodePending}
	run.State.Reworks = map[string]int{"s": 1} // 预算已用完
	require.NoError(t, insertRun(run))

	if budgetExhausted(run, "a") {
		resetForRework(run, "a", targetOf(run.Snapshot, "a"), "")
	}
	require.Equal(t, NodePending, run.State.NodeStatuses["s"], "放行 → 上游重跑")
	require.Equal(t, NodePending, run.State.NodeStatuses["a"])
	require.Equal(t, 1, run.State.Reworks["s"], "人工放行不再消耗预算")
	require.Equal(t, RunRunning, run.Status)
}

// 第二张卡（kind=budget）的文案与第一张不同。
func TestConfirm_BudgetCardTitle(t *testing.T) {
	useFixtureDB(t)
	rec := recordCards(t)
	g := confirmGraph("s", 1)
	run := &Run{ID: "r1", SessionID: "s"}
	e := newFakeEngine(t, run, &fakeExec{})
	e.projectPath = "/tmp/p"
	e.writeConfirmCard(run, *nodeByID(g, "a"), "很长的产出", "budget", "s")
	require.Len(t, rec.blocks, 1)
	in := decodeCard(t, rec.blocks[0])
	require.Contains(t, in.Title, "返工次数已用完")
	require.Equal(t, "budget", in.Kind)
	require.Equal(t, "s", in.RejectTo)
}

// 定时运行的等待超时：到点后落 failed，未在等待的运行不受影响。
func TestWaitTimeout_SettlesScheduledWaitingRun(t *testing.T) {
	useFixtureDB(t)
	quietStreams(t)

	g := confirmGraph("s", 2)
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

// 规格 9.5：一个节点最多问一次。回答后再次提问必须失败，而不是再停一次
// （内置智能体没有外部会话，连续追问会无限累加；定时运行会卡到超时）。
func TestEnterAskCard_SecondAskFailsRun(t *testing.T) {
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
	require.Equal(t, RunFailed, second.status)
	require.Contains(t, second.errMsg, "仍继续提问")
	require.Equal(t, NodeFailed, run.State.NodeStatuses["a"])
}

// 返工预算用完后，确认点必须出「放行还是中止」那张卡（规格 8.5.5）。
// 以前 enterConfirm 恒写 kind="confirm"，预算卡只在单测里直接调才会出现，
// 真实流程里永远看不到——用户只能反复打回到硬上限才失败。
func TestEnterConfirm_WritesBudgetCardWhenReworksExhausted(t *testing.T) {
	useFixtureDB(t)
	rec := recordCards(t)
	quietStreams(t)

	g := confirmGraph("s", 1)
	run := &Run{ID: "r_budget", WorkflowID: "wf", WorkflowName: "预算", Snapshot: g, Status: RunRunning, TotalNodes: len(g.Nodes)}
	run.State.ensure()
	run.State.Reworks["s"] = 1 // 预算（maxReworks=1）已用完
	e := newEngine(run, "/tmp/proj", "sess")

	n := e.nodeByID["a"]
	row := &RunNode{RunID: "r_budget", NodeID: "a", ExecSeq: 0}
	res := e.enterConfirm(run, &run.State, n, row, nodeOutcome{Status: NodeSucceeded, Output: "产出"})
	require.Equal(t, RunWaitingApproval, res.status)

	require.Len(t, rec.blocks, 1)
	in := decodeCard(t, rec.blocks[0])
	require.Equal(t, "budget", in.Kind)
	require.Contains(t, in.Title, "返工次数已用完")
}
