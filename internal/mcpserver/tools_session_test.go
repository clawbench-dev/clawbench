package mcpserver

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestToolsSessionRegistered(t *testing.T) {
	cs := newTaskToolClient(t, &taskFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	found := false
	for _, tool := range list.Tools {
		if tool.Name == "start_chat" {
			found = true
		}
	}
	require.True(t, found, "缺少工具 start_chat")
}

func TestStartChatCreatesSessionThenSendsMessage(t *testing.T) {
	main := &taskFakeMain{route: func(method, path string, body map[string]any) (int, string) {
		switch path {
		case "/api/ai/sessions":
			require.Equal(t, http.MethodPost, method)
			return 0, `{"ok":true,"sessionId":"s-new","title":"周报整理"}`
		case "/api/ai/chat":
			require.Equal(t, http.MethodPost, method)
			return 0, `{"started":true,"sessionId":"s-new","msgId":7}`
		}
		return 0, `{}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "start_chat", map[string]any{
		"name":     "周报整理",
		"message":  "帮我整理这周的周报",
		"agent_id": "a1",
	})
	require.False(t, isErr, text)
	require.Contains(t, text, `"session_id":"s-new"`)
	require.Contains(t, text, `"started":true`)

	require.Len(t, main.requests, 2)
	create := main.requests[0]
	require.Equal(t, "/api/ai/sessions", create.Path)
	require.Equal(t, "周报整理", create.Body["title"])
	require.Equal(t, "a1", create.Body["agentId"])

	chat := main.requests[1]
	require.Equal(t, "/api/ai/chat?session_id=s-new", chat.Path)
	require.Equal(t, "帮我整理这周的周报", chat.Body["message"])
}

func TestStartChatDefaultsAgentAndRejectsEmptyFields(t *testing.T) {
	main := &taskFakeMain{route: func(_, path string, _ map[string]any) (int, string) {
		if path == "/api/ai/sessions" {
			return 0, `{"sessionId":"s1","title":"t"}`
		}
		return 0, `{"started":true,"msgId":1}`
	}}
	cs := newTaskToolClient(t, main)

	_, isErr := callTaskTool(t, cs, "start_chat", map[string]any{"name": "t", "message": "hi"})
	require.False(t, isErr)
	require.NotContains(t, main.requests[0].Body, "agentId", "没指定专家就不发 agentId，用默认专家")

	text, isErr := callTaskTool(t, cs, "start_chat", map[string]any{"name": "  ", "message": "hi"})
	require.True(t, isErr)
	require.Contains(t, text, "会话名称不能为空")

	text, isErr = callTaskTool(t, cs, "start_chat", map[string]any{"name": "t", "message": " "})
	require.True(t, isErr)
	require.Contains(t, text, "第一条消息不能为空")
	require.Len(t, main.requests, 2, "空字段不应发出请求")
}

func TestStartWorkflowRunsAndRenamesSession(t *testing.T) {
	main := &taskFakeMain{route: func(method, path string, _ map[string]any) (int, string) {
		switch {
		case method == http.MethodPost && path == "/api/workflows/wf1/run":
			return 0, `{"runId":"wfr1","sessionId":"s-run"}`
		case method == http.MethodPatch && path == "/api/ai/session/update":
			return 0, `{"ok":true}`
		}
		return 0, `{}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "start_workflow", map[string]any{
		"id": "wf1", "input": "做一份周报", "name": "我的周报",
	})
	require.False(t, isErr, text)
	require.Contains(t, text, `"run_id":"wfr1"`)
	require.Contains(t, text, `"title":"我的周报"`)

	require.Len(t, main.requests, 2)
	require.Equal(t, "/api/workflows/wf1/run", main.requests[0].Path)
	require.Equal(t, "做一份周报", main.requests[0].Body["input"])

	patch := main.requests[1]
	require.Equal(t, "/api/ai/session/update", patch.Path)
	require.Equal(t, "s-run", patch.Body["sessionId"])
	require.Equal(t, "我的周报", patch.Body["title"])
}

func TestStartWorkflowWithoutNameKeepsDefaultTitle(t *testing.T) {
	main := &taskFakeMain{route: func(_, path string, _ map[string]any) (int, string) {
		if path == "/api/workflows/wf1/run" {
			return 0, `{"runId":"wfr1","sessionId":"s-run"}`
		}
		return 0, `{}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "start_workflow", map[string]any{"id": "wf1"})
	require.False(t, isErr, text)
	require.Len(t, main.requests, 1, "不指定名字就不发改名请求")
	require.Equal(t, "/api/workflows/wf1/run", main.requests[0].Path)
	require.NotContains(t, main.requests[0].Body, "input")
}

func TestStartWorkflowRejectsEmptyID(t *testing.T) {
	main := &taskFakeMain{}
	cs := newTaskToolClient(t, main)
	text, isErr := callTaskTool(t, cs, "start_workflow", map[string]any{"id": " "})
	require.True(t, isErr)
	require.Contains(t, text, "工作流 id 不能为空")
	require.Empty(t, main.requests)
}
