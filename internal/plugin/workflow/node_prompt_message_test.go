package workflow

import (
	"context"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// 节点这一轮实际发出去的提示词，当成一条普通用户消息写进节点会话：
// 节点会话里就跟普通单聊一样是「提示词（用户消息）→ 专家回复」。
func TestRunner_AgentNodeWritesPromptAsNodeUserMessage(t *testing.T) {
	useWorkflowRunDB(t)
	withTestAgents(t, &model.Agent{ID: "ag", Backend: "bogus-backend"})
	project := newProjectDir(t)

	type call struct {
		runSession string
		nodeSess   string
		text       string
	}
	var got []call
	old := streamHooks
	streamHooks.system = func(_, _, _ string) {}
	streamHooks.user = func(_, _, _ string) {}
	streamHooks.done = func(string) {}
	streamHooks.finup = func(string, int64) {}
	streamHooks.card = func(_, _ string, _ model.ContentBlock) (int64, error) { return 1, nil }
	streamHooks.nodePrompt = func(_, runSession, nodeSess, text string) int64 {
		got = append(got, call{runSession: runSession, nodeSess: nodeSess, text: text})
		return 42
	}
	t.Cleanup(func() { streamHooks = old })

	run := &Run{ID: "r_prompt", WorkflowID: "wf", WorkflowName: "流", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_run"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_run")

	e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID, Node: Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag", Prompt: "做这件事", TimeoutSec: 10},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流", Prompt: "做这件事", Interactive: true,
	})

	require.Len(t, got, 1, "节点这一轮的提示词应作为一条用户消息写进节点会话")
	require.Equal(t, "做这件事", got[0].text)
	require.Equal(t, "sess_run", got[0].runSession)
	require.NotEmpty(t, got[0].nodeSess, "落在节点会话自己身上，不是运行会话")
	require.NotEqual(t, "sess_run", got[0].nodeSess)
}

// 节点提示词落库时带 source=workflow_prompt：界面靠它把这一条折成系统样式的
// 一行；追问 / 回答提问不带这个标签，仍是普通用户气泡。
func TestDefaultNodePromptMessage_TaggedAsWorkflowPrompt(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	id := defaultNodePromptMessage(project, "run-sess", "node-sess", "做这件事")
	require.Greater(t, id, int64(0))

	var role, source string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT role, source FROM chat_history WHERE id = ?`, id,
	).Scan(&role, &source))
	require.Equal(t, "user", role, "仍是普通用户消息（模型要当用户输入读它）")
	require.Equal(t, service.MessageSourceWorkflowPrompt, source)

	// 不传 source 的普通用户消息（追问 / 回答提问走这条）不带这个标签。
	askID, err := service.AddChatMessageWithAgent(project, "workflow", "node-sess", "user", "追问一句", nil, false, "", "node-sess")
	require.NoError(t, err)
	require.NoError(t, store.ReadDB().QueryRow(`SELECT source FROM chat_history WHERE id = ?`, askID).Scan(&source))
	require.Equal(t, "", source)
}
