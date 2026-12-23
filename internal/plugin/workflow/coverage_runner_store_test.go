package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// coverage_runner_store_test.go 覆盖 runner / stream / cards / naming / store /
// dbio / types 的剩余分支。

func TestRunner_ScriptNodeOutcomes(t *testing.T) {
	useFixtureDB(t)
	quietStreamsAll(t)
	run := &Run{ID: "r", WorkflowID: "wf", Snapshot: scriptGraph("a"), SessionID: "sess"}
	e := newEngine(run, t.TempDir(), "sess")

	// 成功。
	out := e.runScriptNode(context.Background(), nodeStart{
		Node:         Node{ID: "a", Name: "a", Type: NodeTypeScript, ScriptLanguage: "shell", Script: "echo hello-run", TimeoutSec: 5},
		RunSessionID: "sess", ProjectPath: t.TempDir(),
	})
	require.Equal(t, NodeSucceeded, out.Status)
	require.Contains(t, out.Output, "hello-run")

	// 失败（退出码非 0 + stderr）。Windows 下回退到 cmd.exe，语法不同。
	failScript := "echo bad >&2; exit 3"
	timeoutScript := "sleep 3"
	if runtime.GOOS == "windows" {
		failScript = "echo bad 1>&2 & exit 3"
		timeoutScript = "ping -n 4 127.0.0.1 >nul"
	}
	out = e.runScriptNode(context.Background(), nodeStart{
		Node:         Node{ID: "a", Name: "a", Type: NodeTypeScript, ScriptLanguage: "shell", Script: failScript, TimeoutSec: 5},
		RunSessionID: "sess", ProjectPath: t.TempDir(),
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Contains(t, out.Error, "脚本退出码 3")
	require.Contains(t, out.Error, "bad")

	// 取消。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out = e.runScriptNode(ctx, nodeStart{
		Node:         Node{ID: "a", Name: "a", Type: NodeTypeScript, ScriptLanguage: "shell", Script: "echo never", TimeoutSec: 5},
		RunSessionID: "sess", ProjectPath: t.TempDir(),
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Contains(t, out.Error, "取消")

	// 超时。
	out = e.runScriptNode(context.Background(), nodeStart{
		Node:         Node{ID: "a", Name: "a", Type: NodeTypeScript, ScriptLanguage: "shell", Script: timeoutScript, TimeoutSec: 1},
		RunSessionID: "sess", ProjectPath: t.TempDir(),
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Contains(t, out.Error, "脚本超时")

	// python 包装（没有 python3 的环境跳过；Windows 的 cmd.exe 回退没有
	// heredoc，python 包装只在 POSIX shell 下可用）。
	if runtime.GOOS != "windows" {
		if _, err := exec.LookPath("python3"); err == nil {
			out = e.runScriptNode(context.Background(), nodeStart{
				Node:         Node{ID: "a", Name: "a", Type: NodeTypeScript, ScriptLanguage: "python", Script: "print('py-ok')", TimeoutSec: 10},
				RunSessionID: "sess", ProjectPath: t.TempDir(),
			})
			require.Equal(t, NodeSucceeded, out.Status, "error=%s", out.Error)
			require.Contains(t, out.Output, "py-ok")
		}
	}
}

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
	out := e.executeNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "missing", TimeoutSec: 5},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流",
	})
	require.Equal(t, NodeFailed, out.Status)
	require.Contains(t, out.Error, "专家不存在")

	// 专家存在但后端创建失败：整条 agent 路径走通到失败结果。
	out = e.executeNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-auto", Prompt: "做", TimeoutSec: 10},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流", Interactive: true, AutoApprove: true,
	})
	require.Equal(t, NodeFailed, out.Status)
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
	require.Equal(t, NodeFailed, out.Status)
	require.Contains(t, out.Error, "创建节点会话失败")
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
	project := newProjectDir(t)
	defaultSystemMessage(project, "s1", "系统消息")
	defaultUserMessage(project, "s1", "用户消息")
	defaultNodeUserMessage(project, "s1", "speaker", "节点消息")
	_, err = defaultCardMessage(project, "s1", model.ContentBlock{Type: "tool_use", Name: confirmToolName, ID: "c1"})
	require.NoError(t, err)
	var n int
	require.NoError(t, readDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = 's1'`).Scan(&n))
	require.GreaterOrEqual(t, n, 4)

	// 空文本不写。
	emitUser(project, "s1", "")
	emitNodeUser(project, "s1", "speaker", "")

	// 失败路径：缺表时只告警，不 panic；卡片返回错误。
	useRouteFixtureDB(t)
	project2 := newProjectDir(t)
	defaultSystemMessage(project2, "s2", "x")
	defaultUserMessage(project2, "s2", "x")
	defaultNodeUserMessage(project2, "s2", "sp", "x")
	_, err = defaultCardMessage(project2, "s2", model.ContentBlock{Type: "tool_use"})
	require.Error(t, err)
}

func TestStream_TextHelpers(t *testing.T) {
	var mu strings.Builder
	old := streamHooks
	streamHooks.system = func(_, _, text string) { mu.WriteString(text + "\n") }
	t.Cleanup(func() { streamHooks = old })

	g := scriptGraph("a", "b")
	run := &Run{ID: "r", Snapshot: g, SessionID: "sess"}
	e := newEngine(run, "/tmp/p", "sess")
	require.Equal(t, 1, e.stepIndex("a"))
	require.Equal(t, 0, e.stepIndex("ghost"))
	nilIdx := &engine{}
	require.Equal(t, 0, nilIdx.stepIndex("a"))

	require.Equal(t, "脚本", agentDisplay(""))
	withTestAgents(t, &model.Agent{ID: "named", Name: "有名"})
	require.Equal(t, "有名", agentDisplay("named"))
	require.Equal(t, "fallback-id", agentDisplay("fallback-id"))

	e.streamStepStart(run, e.nodeByID["a"])
	e.streamSkipped(run, e.nodeByID["a"])
	e.streamEdgeTaken(run, e.nodeByID["a"], &Edge{ID: "edge1"}, e.nodeByID["b"])
	e.streamEdgeTaken(run, e.nodeByID["a"], &Edge{ID: "edge1", Label: "标签"}, e.nodeByID["b"])
	e.streamScriptMessage(nodeStart{Node: Node{Name: "脚本甲"}, RunSessionID: "sess"}, -1, "超时了")
	e.streamScriptMessage(nodeStart{Node: Node{Name: "脚本甲"}, RunSessionID: "sess"}, 0, "输出摘要")
	e.streamRunEnd(run, "结束")
	e.streamSkippedNode("ghost")

	text := mu.String()
	require.Contains(t, text, "第 1 步 · a · 脚本")
	require.Contains(t, text, "已跳过（分支未选中）")
	require.Contains(t, text, "「a」走「edge1」→「b」")
	require.Contains(t, text, "「a」走「标签」→「b」")
	require.Contains(t, text, "脚本「脚本甲」未正常结束")
	require.Contains(t, text, "超时了")
	require.Contains(t, text, "脚本「脚本甲」退出码 0")
	require.Contains(t, text, "输出摘要")
	require.Contains(t, text, "结束")
}

func TestCards_DefaultFindUpdateAndResultBranches(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)

	block := model.ContentBlock{
		Type: "tool_use", Name: confirmToolName, ID: "wfconfirm_a",
		Input: map[string]any{"runId": "r1", "nodeId": "a", "title": "t", "preview": "p", "rejectTo": "s"},
	}
	content, err := marshalBlocks([]model.ContentBlock{{Type: "text", Text: "前言"}, block}, "")
	require.NoError(t, err)
	_, err = writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess_card', 'user', 'workflow', '用户消息', 0)`)
	require.NoError(t, err)
	res, err := writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess_card', 'assistant', 'workflow', ?, 0)`, content)
	require.NoError(t, err)
	msgID64, _ := res.LastInsertId()
	_, err = writeExec(`INSERT INTO chat_history (project_id, session_id, role, backend, content, streaming) VALUES (1, 'sess_card', 'assistant', 'workflow', 'not json', 0)`)
	require.NoError(t, err)

	// 跳过 user 行、跳过坏内容，找到卡片块下标 1。
	gotID, idx, gotContent, ok := defaultFindCardMessage("sess_card", "a")
	require.True(t, ok)
	require.Equal(t, msgID64, gotID)
	require.Equal(t, 1, idx)
	require.Contains(t, gotContent, "nodeId")
	_, _, _, ok = defaultFindCardMessage("sess_card", "other")
	require.False(t, ok)

	// findCardInContent 的各分支。
	_, ok = findCardInContent("not json", "a")
	require.False(t, ok)
	noName, _ := marshalBlocks([]model.ContentBlock{{Type: "text", Text: "x"}, {Type: "tool_use", Name: confirmToolName}}, "")
	_, ok = findCardInContent(noName, "a")
	require.False(t, ok)
	_, ok = findCardInContent(content, "other")
	require.False(t, ok)

	// writeConfirmResult 走默认接缝：定位卡片并写回结果。
	run := &Run{ID: "r1", SessionID: "sess_card"}
	writeConfirmResult(run, "a", "approve", "ok")
	var after string
	require.NoError(t, readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID64).Scan(&after))
	blocks, ok := parseContentBlocks(after)
	require.True(t, ok)
	require.True(t, blocks[1].Done)
	require.Contains(t, blocks[1].Output, `"action":"approve"`)

	// defaultUpdateMessageContent 写回。
	require.NoError(t, defaultUpdateMessageContent(int(msgID64), "新内容"))
	var stored string
	require.NoError(t, readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID64).Scan(&stored))
	require.Equal(t, "新内容", stored)

	// 找不到卡片 / 内容坏 / 下标越界 / 更新失败：只告警或直接返回。
	writeConfirmResult(run, "ghost", "approve", "")
	oldFind, oldUpdate := cardHooks.findCardMessage, cardHooks.updateMessageContent
	t.Cleanup(func() {
		cardHooks.findCardMessage = oldFind
		cardHooks.updateMessageContent = oldUpdate
	})
	cardHooks.findCardMessage = func(string, string) (int64, int, string, bool) { return 1, 0, "not json", true }
	writeConfirmResult(run, "a", "approve", "")
	cardHooks.findCardMessage = func(string, string) (int64, int, string, bool) { return 1, 5, content, true }
	writeConfirmResult(run, "a", "approve", "")
	cardHooks.findCardMessage = func(string, string) (int64, int, string, bool) { return 1, 1, content, true }
	cardHooks.updateMessageContent = func(int, string) error { return errNotFound }
	writeConfirmResult(run, "a", "approve", "")

	// routeTargetName。
	require.Equal(t, "s", routeTargetName(confirmGraph("s", 2), "a"))
	require.Equal(t, "", routeTargetName(confirmGraph("", 2), "a"))
	require.Equal(t, "", routeTargetName(confirmGraph("s", 2), "ghost"))
	require.Equal(t, "missing-target", routeTargetName(confirmGraph("missing-target", 2), "a"))
}

func TestNaming_DefinitionTextAndRoute(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "写", Prompt: "写点东西"},
		{ID: "b", Type: NodeTypeScript, Name: "存", Script: "echo hi"},
	}}
	g.Edges = []Edge{
		{ID: "e1", From: "a", To: "b", When: WhenSuccess, Condition: Condition{Type: ConditionPrompt, Prompt: "如果成功"}, Label: "成功"},
		{ID: "e2", From: "b", To: "a", When: WhenFailure, Condition: Condition{Type: ConditionRoute, Values: []string{"x", "y"}}},
	}
	wf := &Workflow{Name: "流", Description: " 描述 ", Graph: g.normalized()}
	text := workflowDefinitionText(wf)
	require.Contains(t, text, "名称：流")
	require.Contains(t, text, "描述：描述")
	require.Contains(t, text, "专家步骤")
	require.Contains(t, text, "脚本步骤")
	require.Contains(t, text, "条件：如果成功")
	require.Contains(t, text, "标签：x/y")
	require.Contains(t, text, "名称：成功")

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/workflows/wf/generate-name", http.NoBody)
	generateWorkflowNameRoute(w, r, wf)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestTypesAndDBIO(t *testing.T) {
	require.True(t, RunSucceeded.IsTerminal())
	require.True(t, RunFailed.IsTerminal())
	require.True(t, RunCancelled.IsTerminal())
	require.False(t, RunRunning.IsTerminal())
	require.True(t, RunWaitingInput.IsWaiting())
	require.True(t, RunWaitingApproval.IsWaiting())
	require.False(t, RunRunning.IsWaiting())
	require.True(t, RunPaused.IsPaused())
	require.False(t, RunRunning.IsPaused())

	require.True(t, NodeSucceeded.IsFinished())
	require.True(t, NodeSkipped.IsFinished())
	require.True(t, NodeFailed.IsFinished())
	require.False(t, NodeRunning.IsFinished())
	require.True(t, NodeSucceeded.IsSettled())
	require.True(t, NodeRunning.Exists())
	require.False(t, NodeStatus("").Exists())
	require.True(t, NodeRunning.CanWriteBack())
	require.True(t, NodeWaitingInput.CanWriteBack())
	require.True(t, NodeWaitingApproval.CanWriteBack())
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
		{ID: "r2", WorkflowID: "wf2", WorkflowName: "二", ProjectID: 7, Snapshot: lineGraph("a").normalized(), Status: RunFailed, SessionID: "s2", StartedAt: "2026-01-02 10:00:00"},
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
	got, err = listRuns(runFilter{Statuses: []RunStatus{RunSucceeded, RunFailed}})
	require.NoError(t, err)
	require.Len(t, got, 2)
	got, err = listRuns(runFilter{ProjectID: &pid8, Limit: 1})
	require.NoError(t, err)
	require.Len(t, got, 1)

	// latestRuns 每个流程取最近一条。
	latest, err := latestRuns(7)
	require.NoError(t, err)
	require.Equal(t, "succeeded", latest["wf1"].Status)
	require.Equal(t, "failed", latest["wf2"].Status)

	// updateRun 全字段。
	fin := "2026-01-04 10:00:00"
	round := 2
	done, skipped, total := 3, 1, 4
	cur := "节点"
	status := RunWaitingInput
	input, waitReason, errMsg := "输入", "等", "错"
	require.NoError(t, updateRun("r1", runUpdate{
		Status: &status, Input: &input, WaitReason: &waitReason, CurrentNode: &cur,
		Round: &round, Error: &errMsg, FinishedAt: &fin, TotalNodes: &total,
		DoneNodes: &done, SkippedNodes: &skipped, State: &RunState{Rounds: map[string]int{"a": 1}},
	}))
	r1, err := getRun("r1")
	require.NoError(t, err)
	require.Equal(t, RunWaitingInput, r1.Status)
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
	ok, err := setRunStatusIf("r1", []RunStatus{RunWaitingInput}, RunPaused, runUpdate{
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
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "a", NodeName: "A", NodeType: "script", Iteration: 0, ExecSeq: 0, Status: NodeRunning, SessionID: "ns1"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "a", NodeName: "A", NodeType: "script", Iteration: 0, ExecSeq: 1, Status: NodeSucceeded, SessionID: "ns2", Output: "结果"}))
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "b", NodeName: "B", NodeType: "script", Iteration: 0, ExecSeq: 0, Status: NodeRunning, SessionID: "ns3"}))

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

	iter0 := 0
	row, err = nodeRowWithSession("r1", "a", &iter0)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, 1, row.ExecSeq)

	sids, err := allNodeSessions("r1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"ns2", "ns-new", "ns3"}, sids)

	withSession, err := nodesWithSession("r1")
	require.NoError(t, err)
	require.Len(t, withSession, 2, "只返回未结束状态的节点")

	// markNodesStale / resetNodesPending 空切片与非空。
	require.NoError(t, markNodesStale("r1", nil, 0))
	require.NoError(t, resetNodesPending("r1", nil, 0))
	require.NoError(t, markNodesStale("r1", []string{"a"}, 0))
	stale, _ := latestRunNode("r1", "a", 0)
	require.Equal(t, NodeStale, stale.Status)
	require.NoError(t, resetNodesPending("r1", []string{"a"}, 0))
	pending, _ := latestRunNode("r1", "a", 0)
	require.Equal(t, NodeStale, pending.Status, "stale 行不被回退成 pending")

	// 取消/暂停收尾。
	markRunningNodesFailed("r1")
	rowB, _ := latestRunNode("r1", "b", 0)
	require.Equal(t, NodeFailed, rowB.Status)
	require.NoError(t, insertRunNode(&RunNode{RunID: "r1", NodeID: "c", NodeName: "C", NodeType: "script", Status: NodeRunning}))
	resetRunningNodesPending("r1")
	rowC, _ := latestRunNode("r1", "c", 0)
	require.Equal(t, NodePending, rowC.Status)
	rowB, _ = latestRunNode("r1", "b", 0)
	require.Equal(t, NodeFailed, rowB.Status, "失败行不受暂停复位影响")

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
	require.NoError(t, insertRunNode(&RunNode{RunID: "r_int", NodeID: "a", NodeName: "a", NodeType: "script", Status: NodeWaitingApproval}))
	n, err := markRunningRunsInterrupted()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	got, _ := getRun("r_int")
	require.Equal(t, RunInterrupted, got.Status)
	row, _ := latestRunNode("r_int", "a", 0)
	require.Equal(t, NodeInterrupted, row.Status)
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
