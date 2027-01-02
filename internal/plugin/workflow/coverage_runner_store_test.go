package workflow

import (
	"context"
	"encoding/json"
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
	// 一次执行一条会话：节点那条用户消息落在**节点会话**自己身上；运行会话（主
	// 会话）是壳，一条聊天记录都不写。
	_, err = writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('ns1', 1, 'workflow', 't', 'workflow_node')`)
	require.NoError(t, err)
	project := newProjectDir(t)
	defaultNodeUserMessage(project, "s1", "ns1", "节点消息")
	var n int
	require.NoError(t, readDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = 's1'`).Scan(&n))
	require.Equal(t, 0, n, "运行会话不写任何聊天记录")
	require.NoError(t, readDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = 'ns1'`).Scan(&n))
	require.Equal(t, 1, n, "节点追问的消息落在节点会话里")

	// 空文本不写。
	emitNodeUser(project, "s1", "speaker", "")

	// 失败路径：缺表时只告警，不 panic；卡片返回错误。
	useRouteFixtureDB(t)
	project2 := newProjectDir(t)
	defaultNodeUserMessage(project2, "s2", "nsp", "x")
}
