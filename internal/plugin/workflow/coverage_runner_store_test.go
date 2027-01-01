package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// coverage_runner_store_test.go 覆盖 runner / stream / cards / naming / store /
// dbio / types 的剩余分支。

func TestRunner_AgentNode(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	withTestAgents(t, &model.Agent{ID: "ag-bogus", Name: "幽灵", Backend: "bogus-backend"}, &model.Agent{ID: "ag-auto", Name: "自动", Backend: "bogus-backend", AutoApprove: true})

	run := &Run{ID: "r_agent", WorkflowID: "wf", WorkflowName: "流", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_run"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_run")

	// 专家不存在。
	out := e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "missing", TimeoutSec: 5},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流",
	})
	require.Equal(t, NodePaused, out.Status)
	require.Contains(t, out.Error, reasonNoAgent)

	// 专家存在但后端创建失败：整条 agent 路径走通到失败结果。
	out = e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-auto", Prompt: "做", TimeoutSec: 10},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流", Interactive: true, AutoApprove: true,
	})
	require.Equal(t, NodePaused, out.Status)
	require.Contains(t, out.Error, "bogus-backend")
}

func TestRunner_AgentNodeCreateSessionFailure(t *testing.T) {
	useRouteFixtureDB(t) // 没有 chat_sessions 表
	quietStreamsAll(t)
	withTestAgents(t, &model.Agent{ID: "ag", Backend: "bogus-backend"})
	run := &Run{ID: "r", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), SessionID: "sess"}
	e := newEngine(run, t.TempDir(), "sess")
	out := e.runAgentNode(context.Background(), nodeStart{
		Node:        Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag", TimeoutSec: 5},
		ProjectPath: t.TempDir(), WorkflowName: "流",
	})
	require.Equal(t, NodePaused, out.Status)
	require.Contains(t, out.Error, reasonSessionCreate)
}

func TestRunner_AssistantOutputAndMessages(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	require.Equal(t, "", assistantOutput("sess", 0))
	require.Equal(t, "", assistantOutput("sess", 999))

	content, err := json.Marshal(map[string]any{"blocks": []map[string]any{{"type": "text", "text": "hello output"}}})
	require.NoError(t, err)
	_, err = writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess', 'assistant', 'workflow', ?, 0)`, string(content))
	require.NoError(t, err)
	var msgID int64
	require.NoError(t, readDB().QueryRow(`SELECT id FROM chat_history WHERE session_id = 'sess' ORDER BY id DESC LIMIT 1`).Scan(&msgID))
	require.Equal(t, "hello output", assistantOutput("sess", msgID))

	// recordNodeMessage：msgID<=0 空操作；>0 条件写回。
	row := &RunNode{RunID: "r", NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	run := &Run{ID: "r", Snapshot: lineGraph("a").normalized(), SessionID: "sess"}
	e := newEngine(run, "/tmp", "sess")
	e.recordNodeMessage(row.ID, 0, 0)
	e.recordNodeMessage(row.ID, 0, msgID)
	got, err := latestRunNode("r", "a", 0)
	require.NoError(t, err)
	require.Equal(t, msgID, got.MessageID)

	// emitNodeFinalize 走接缝。
	var finalized int64
	oldFinup := streamHooks.finup
	streamHooks.finup = func(_ string, id int64) { finalized = id }
	emitNodeFinalize("sess", msgID)
	streamHooks.finup = oldFinup
	require.Equal(t, msgID, finalized)
	defaultNodeFinalize("sess", msgID)
}

func TestStream_DefaultMessagesSuccessAndFailure(t *testing.T) {
	// 成功路径：有会话表 + chat_history 表。
	useWorkflowRunDB(t)
	_, err := writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('s1', 1, 'workflow', 't')`)
	require.NoError(t, err)
	// 一次执行一条会话：节点那条用户消息落在**节点会话**自己身上，运行会话里
	// 只有系统行、普通用户行与卡片。
	_, err = writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('ns1', 1, 'workflow', 't', 'workflow_node')`)
	require.NoError(t, err)
	project := newProjectDir(t)
	defaultSystemMessage(project, "s1", "系统消息")
	defaultUserMessage(project, "s1", "用户消息")
	defaultNodeUserMessage(project, "s1", "ns1", "节点消息")
	var n int
	require.NoError(t, readDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = 's1'`).Scan(&n))
	require.GreaterOrEqual(t, n, 2)
	require.NoError(t, readDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = 'ns1'`).Scan(&n))
	require.Equal(t, 1, n, "节点追问的消息落在节点会话里")

	// 空文本不写。
	emitUser(project, "s1", "")
	emitNodeUser(project, "s1", "speaker", "")

	// 失败路径：缺表时只告警，不 panic；卡片返回错误。
	useRouteFixtureDB(t)
	project2 := newProjectDir(t)
	defaultSystemMessage(project2, "s2", "x")
	defaultUserMessage(project2, "s2", "x")
	defaultNodeUserMessage(project2, "s2", "nsp", "x")
}

func TestStream_TextHelpers(t *testing.T) {
	var mu strings.Builder
	old := streamHooks
	streamHooks.system = func(_, _, text string) { mu.WriteString(text + "\n") }
	t.Cleanup(func() { streamHooks = old })

	g := agentGraph("a", "b")
	run := &Run{ID: "r", Snapshot: g, SessionID: "sess"}
	e := newEngine(run, "/tmp/p", "sess")
	require.Equal(t, 1, e.stepIndex("a"))
	require.Equal(t, 0, e.stepIndex("ghost"))
	nilIdx := &engine{}
	require.Equal(t, 0, nilIdx.stepIndex("a"))

	require.Equal(t, "未选专家", agentDisplay(""))
	withTestAgents(t, &model.Agent{ID: "named", Name: "有名"})
	require.Equal(t, "有名", agentDisplay("named"))
	require.Equal(t, "fallback-id", agentDisplay("fallback-id"))

	e.streamStepStart(run, e.nodeByID["a"])
	e.streamSkipped(run, e.nodeByID["a"])
	e.streamEdgeTaken(run, e.nodeByID["a"], &Edge{ID: "edge1"}, e.nodeByID["b"])
	e.streamEdgeTaken(run, e.nodeByID["a"], &Edge{ID: "edge1", Label: "标签"}, e.nodeByID["b"])
	e.streamRunEnd(run, "结束")
	e.streamSkippedNode("ghost")

	text := mu.String()
	require.Contains(t, text, "第 1 步 · a · claude")
	require.Contains(t, text, "已跳过（分支未选中）")
	require.Contains(t, text, "「a」走「edge1」→「b」")
	require.Contains(t, text, "「a」走「标签」→「b」")
	require.Contains(t, text, "结束")
}

func TestCards_HandoffFromMessageBranches(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)

	// 正常：消息里有一张 handoff 卡，handoffFromMessage 能取到它。
	content, err := marshalBlocks([]model.ContentBlock{
		{Type: "text", Text: "前言"},
		handoffBlock("card-9", "交接内容", "e1"),
	}, "")
	require.NoError(t, err)
	res, err := writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess_card', 'assistant', 'workflow', ?, 0)`, content)
	require.NoError(t, err)
	msgID64, _ := res.LastInsertId()

	h := handoffFromMessage("sess_card", msgID64)
	require.NotNil(t, h)
	require.Equal(t, "card-9", h.CardID)
	require.Equal(t, "交接内容", h.Content)
	require.Equal(t, []string{"e1"}, h.Routes)
	require.Equal(t, "sess_card", h.SessionID)

	// 坏内容 / 没卡 / 别的会话 / 空 id：取不到（不 panic）。
	_, err = writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess_card', 'assistant', 'workflow', 'not json', 0)`)
	require.NoError(t, err)
	require.Nil(t, handoffFromMessage("sess_card", msgID64+1))
	require.Nil(t, handoffFromMessage("sess_card", 0))
	require.Nil(t, handoffFromMessage("sess_card", 999999))
	require.Nil(t, handoffFromMessage("other_sess", msgID64))
}

func TestNaming_DefinitionTextAndRoute(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "写", Prompt: "写点东西"},
		{ID: "b", Type: NodeTypeAgent, Name: "存", Prompt: "存起来"},
	}}
	g.Edges = []Edge{
		{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "如果成功"}, Label: "成功"},
		{ID: "e2", From: "b", To: "a", Condition: Condition{Type: ConditionPrompt, Prompt: "x 或 y"}},
	}
	wf := &Workflow{Name: "流", Description: " 描述 ", Graph: g.normalized()}
	text := workflowDefinitionText(wf)
	require.Contains(t, text, "名称：流")
	require.Contains(t, text, "描述：描述")
	require.Contains(t, text, "专家步骤")
	require.Contains(t, text, "存起来")
	require.Contains(t, text, "条件：如果成功")

	require.Contains(t, text, "名称：成功")

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/workflows/wf/generate-name", http.NoBody)
	generateWorkflowNameRoute(w, r, wf)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// 自动命名优先参考用户第一次运行时的输入：按 started_at 取最早那条非空的。
func TestFirstRunInput(t *testing.T) {
	useFixtureDB(t)

	require.Equal(t, "", firstRunInput("wf_none"), "没跑过的流程没有首次输入")

	g := lineGraph("a").normalized()
	runs := []*Run{
		{ID: "r2", WorkflowID: "wf_in", Snapshot: g, Input: "第二次输入", Status: RunSucceeded, StartedAt: "2026-01-02T00:00:00Z"},
		{ID: "r0", WorkflowID: "wf_in", Snapshot: g, Input: "   ", Status: RunSucceeded, StartedAt: "2026-01-01T00:00:00Z"},
		{ID: "r1", WorkflowID: "wf_in", Snapshot: g, Input: " 第一次输入 ", Status: RunSucceeded, StartedAt: "2026-01-01T00:00:01Z"},
		{ID: "r3", WorkflowID: "wf_empty", Snapshot: g, Input: "", Status: RunSucceeded, StartedAt: "2026-01-01T00:00:00Z"},
	}
	for _, r := range runs {
		require.NoError(t, insertRun(r))
	}
	require.Equal(t, "第一次输入", firstRunInput("wf_in"))
	require.Equal(t, "", firstRunInput("wf_empty"), "每次都留空时退回流程定义")
}

func TestTypesAndDBIO(t *testing.T) {
	require.True(t, RunSucceeded.IsTerminal())
	require.False(t, RunCancelled.IsTerminal(), "已取消能继续，不算终态")
	require.True(t, RunCancelled.IsClosed(), "已取消已收尾")
	require.False(t, RunPaused.IsTerminal(), "已暂停不是终态")
	require.False(t, RunRunning.IsTerminal())
	require.False(t, RunPaused.IsClosed())
	require.True(t, RunPaused.IsPaused())
	require.False(t, RunRunning.IsPaused())

	require.True(t, NodeSucceeded.IsFinished())
	require.True(t, NodeSkipped.IsFinished())
	require.False(t, NodePaused.IsFinished(), "已暂停不是终态")
	require.False(t, NodePaused.IsSettled(), "暂停的上游不算结束")
	require.False(t, NodeRunning.IsFinished())
	require.True(t, NodeSucceeded.IsSettled())
	require.True(t, NodeRunning.Exists())
	require.False(t, NodeStatus("").Exists())
	require.True(t, NodeRunning.CanWriteBack())
	require.True(t, NodePaused.CanWriteBack())
	require.False(t, NodeSucceeded.CanWriteBack())

	ge := &GraphError{Msg: "msg"}
	require.Equal(t, "msg", ge.Error())
	ge2 := &GraphError{Issues: []Issue{{Message: "issue"}}}
	require.Equal(t, "issue", ge2.Error())
	ge3 := &GraphError{}
	require.Equal(t, "workflow error", ge3.Error())
	inv := errInvalidGraph(Issue{Message: "bad"})
	require.Equal(t, http.StatusBadRequest, inv.Status)
	require.Len(t, inv.Issues, 1)

	// marshalGraph 补齐版本号。
	s, err := marshalGraph(Graph{})
	require.NoError(t, err)
	require.Contains(t, s, `"version":1`)

	st, err := marshalState(nil)
	require.NoError(t, err)
	require.Equal(t, "{}", st)
	st2, err := marshalState(&RunState{})
	require.NoError(t, err)
	require.Contains(t, st2, "{")

	for _, raw := range []string{"", "null"} {
		got, err := unmarshalState(raw)
		require.NoError(t, err)
		require.NotNil(t, got.NodeStatuses)
	}
	_, err = unmarshalState("{bad")
	require.Error(t, err)
	require.Len(t, randomHex(4), 8)
}

func TestStore_RunsAndNodesCoverage(t *testing.T) {
	useFixtureDB(t)

	// listRuns 各种过滤条件。
	for _, r := range []*Run{
		{ID: "r1", WorkflowID: "wf1", WorkflowName: "一", ProjectID: 7, Snapshot: lineGraph("a").normalized(), Status: RunSucceeded, SessionID: "s1", StartedAt: "2026-01-01 10:00:00"},
		{ID: "r2", WorkflowID: "wf2", WorkflowName: "二", ProjectID: 7, Snapshot: lineGraph("a").normalized(), Status: RunPaused, SessionID: "s2", StartedAt: "2026-01-02 10:00:00"},
		{ID: "r3", WorkflowID: "wf1", WorkflowName: "三", ProjectID: 8, Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "s1", StartedAt: "2026-01-03 10:00:00"},
	} {
		require.NoError(t, insertRun(r))
	}
	pid7, pid8 := int64(7), int64(8)
	got, err := listRuns(runFilter{ProjectID: &pid7})
	require.NoError(t, err)
	require.Len(t, got, 2)
	got, err = listRuns(runFilter{WorkflowID: "wf1"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	got, err = listRuns(runFilter{SessionID: "s1"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	got, err = listRuns(runFilter{Statuses: []RunStatus{RunSucceeded, RunPaused}})
	require.NoError(t, err)
	require.Len(t, got, 2)
	got, err = listRuns(runFilter{ProjectID: &pid8, Limit: 1})
	require.NoError(t, err)
	require.Len(t, got, 1)

	// latestRuns 每个流程取最近一条。
	latest, err := latestRuns(7)
	require.NoError(t, err)
	require.Equal(t, "succeeded", latest["wf1"].Status)
	require.Equal(t, "paused", latest["wf2"].Status)

	// updateRun 全字段。
	fin := "2026-01-04 10:00:00"
	round := 2
	done, skipped, total := 3, 1, 4
	cur := "节点"
	status := RunPaused
	input, waitReason, errMsg := "输入", "等", "错"
	require.NoError(t, updateRun("r1", runUpdate{
		Status: &status, Input: &input, WaitReason: &waitReason, CurrentNode: &cur,
		Round: &round, Error: &errMsg, FinishedAt: &fin, TotalNodes: &total,
		DoneNodes: &done, SkippedNodes: &skipped, State: &RunState{Rounds: map[string]int{"a": 1}},
	}))
	r1, err := getRun("r1")
	require.NoError(t, err)
	require.Equal(t, RunPaused, r1.Status)
	require.Equal(t, "输入", r1.Input)
	require.Equal(t, "等", r1.WaitReason)
	require.Equal(t, "节点", r1.CurrentNode)
	require.Equal(t, 2, r1.Round)
	require.Equal(t, "错", r1.Error)
	require.Equal(t, "2026-01-04 10:00:00", r1.FinishedAt)
	require.Equal(t, 4, r1.TotalNodes)
	require.Equal(t, 3, r1.DoneNodes)
	require.Equal(t, 1, r1.SkippedNodes)
	require.Equal(t, 1, r1.State.Rounds["a"])

	// setRunStatusIf 的附加字段。
	ok, err := setRunStatusIf("r1", []RunStatus{RunPaused}, RunPaused, runUpdate{
		WaitReason: &waitReason, CurrentNode: &cur, Round: &round, Error: &errMsg,
		FinishedAt: &fin, DoneNodes: &done, SkippedNodes: &skipped, State: &RunState{},
	})
	require.NoError(t, err)
	require.True(t, ok)

	// 不存在的运行。
	missing, err := getRun("missing")
	require.NoError(t, err)
	require.Nil(t, missing)
	wfMissing, err := getWorkflow("missing")
	require.NoError(t, err)
	require.Nil(t, wfMissing)

	// 节点记录：各种查询/更新。
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "a", NodeName: "A", NodeType: "agent", Iteration: 0, ExecSeq: 0, Status: NodeRunning, SessionID: "ns1"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "a", NodeName: "A", NodeType: "agent", Iteration: 0, ExecSeq: 1, Status: NodeSucceeded, SessionID: "ns2", Output: "结果"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "b", NodeName: "B", NodeType: "agent", Iteration: 0, ExecSeq: 0, Status: NodeRunning, SessionID: "ns3"}))

	require.NoError(t, updateRunNodePrompt("", 0, "x")) // 不命中也是 no-op
	var firstID string
	require.NoError(t, readDB().QueryRow(`SELECT id FROM workflow_run_nodes WHERE run_id = 'r1' AND node_id = 'a' AND exec_seq = 0`).Scan(&firstID))
	require.NoError(t, updateRunNodePrompt(firstID, 0, "提示"))
	require.NoError(t, setRunNodeSession(firstID, 0, "ns-new", 9))

	out, ok := latestNodeOutput("r1", "a")
	require.True(t, ok)
	require.Equal(t, "结果", out)
	_, ok = latestNodeOutput("r1", "ghost")
	require.False(t, ok)

	row, err := latestNodeWithSession("r1", "a")
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, 1, row.ExecSeq)
	row, err = latestNodeWithSession("r1", "ghost")
	require.NoError(t, err)
	require.Nil(t, row)

	sids, err := allNodeSessions("r1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"ns2", "ns-new", "ns3"}, sids)

	withSession, err := nodesWithSession("r1")
	require.NoError(t, err)
	require.Len(t, withSession, 2, "只返回未结束状态的节点")

	// resetNodesPending 空切片与非空。
	require.NoError(t, resetNodesPending("r1", nil))
	require.NoError(t, resetNodesPending("r1", []string{"a"}))
	// a 的第 0 轮最新一条是 succeeded：成功的记录不被打回 pending。
	succeeded, _ := latestRunNode("r1", "a", 0)
	require.Equal(t, NodeSucceeded, succeeded.Status, "已成功的记录不回 pending")
	require.NoError(t, resetNodesPending("r1", []string{"b"}))
	pending, _ := latestRunNode("r1", "b", 0)
	require.Equal(t, NodePending, pending.Status, "未结束的记录回 pending")

	// 批量按各自轮次重置：只改到指定 (node, iteration)，且不广播（随后的
	// updateRun / setRunStatusIf 才发一次）。
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "a", NodeName: "A", NodeType: "agent", Iteration: 2, ExecSeq: 0, Status: NodeRunning}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "b", NodeName: "B", NodeType: "agent", Iteration: 1, ExecSeq: 1, Status: NodePaused}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "b", NodeName: "B", NodeType: "agent", Iteration: 0, ExecSeq: 2, Status: NodeRunning}))
	changed, err := resetNodesPendingByIteration("r1", []nodeIteration{{nodeID: "a", iteration: 2}, {nodeID: "b", iteration: 1}})
	require.NoError(t, err)
	require.True(t, changed)
	rowA2, _ := latestRunNode("r1", "a", 2)
	require.Equal(t, NodePending, rowA2.Status)
	rowB1, _ := latestRunNode("r1", "b", 1)
	require.Equal(t, NodePending, rowB1.Status)
	rowB0, _ := latestRunNode("r1", "b", 0)
	require.Equal(t, NodeRunning, rowB0.Status, "轮次不在清单里的记录不动")
	changed, err = resetNodesPendingByIteration("r1", nil)
	require.NoError(t, err)
	require.False(t, changed)

	// 取消/暂停收尾：running / paused 的节点统一落 paused 并写原因。
	markRunningNodesPaused("r1", "已取消")
	rowB, _ := latestRunNode("r1", "b", 0)
	require.Equal(t, NodePaused, rowB.Status)
	require.Equal(t, "已取消", rowB.Error)
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "c", NodeName: "C", NodeType: "agent", Status: NodeRunning}))
	resetRunningNodesPending("r1")
	rowC, _ := latestRunNode("r1", "c", 0)
	require.Equal(t, NodePending, rowC.Status)
	rowB, _ = latestRunNode("r1", "b", 0)
	require.Equal(t, NodePaused, rowB.Status, "已暂停行不受暂停复位影响")

	ids, err := activeRunIDsForWorkflow("wf1")
	require.NoError(t, err)
	require.Len(t, ids, 2)

	// 坏 JSON 的扫描路径。
	_, err = writeExec(`INSERT INTO workflows (id, project_id, name, graph_json) VALUES ('wf_bad_json', 1, 'bad', 'not json')`)
	require.NoError(t, err)
	_, err = getWorkflow("wf_bad_json")
	require.Error(t, err)
	require.Contains(t, err.Error(), "workflow wf_bad_json")

	_, err = writeExec(`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, state_json, status) VALUES ('r_bad_snap', 'wf', 'not json', '{}', 'pending')`)
	require.NoError(t, err)
	_, err = getRun("r_bad_snap")
	require.Error(t, err)
	require.Contains(t, err.Error(), "snapshot")

	_, err = writeExec(`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, state_json, status) VALUES ('r_bad_state', 'wf', '{"version":1,"nodes":[],"edges":[]}', 'not json', 'pending')`)
	require.NoError(t, err)
	_, err = getRun("r_bad_state")
	require.Error(t, err)
	require.Contains(t, err.Error(), "state")

	require.Equal(t, "", placeholders(0))
	require.Equal(t, "?, ?", placeholders(2))
	require.Equal(t, "a, b, c", joinComma([]string{"a", "b", "c"}))
	require.ErrorIs(t, requireOneRow(staleNoRowsResult{}), errNotFound)
}

type staleNoRowsResult struct{}

func (staleNoRowsResult) LastInsertId() (int64, error) { return 0, nil }
func (staleNoRowsResult) RowsAffected() (int64, error) { return 0, nil }

func TestStore_MarkRunningRunsInterrupted(t *testing.T) {
	useFixtureDB(t)
	require.NoError(t, insertRun(&Run{ID: "r_int", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r_int", NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodePaused}))
	n, err := markRunningRunsPaused()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	got, _ := getRun("r_int")
	require.Equal(t, RunPaused, got.Status)
	row, _ := latestRunNode("r_int", "a", 0)
	require.Equal(t, NodePaused, row.Status)
}

func TestStore_WorkflowListWithAppAndFileErrors(t *testing.T) {
	useFixtureDB(t)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_user", ProjectID: 5, Name: "用户", Graph: lineGraph("a").normalized()}))
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_app", ProjectID: 0, Name: "应用", Graph: lineGraph("a").normalized(), SourceApp: "app1", SourceKey: "k1"}))
	list, err := listWorkflows(6)
	require.NoError(t, err)
	require.Len(t, list, 1, "应用流程全局可见，用户流程按项目隔离")
	require.Equal(t, "wf_app", list[0].ID)
}
