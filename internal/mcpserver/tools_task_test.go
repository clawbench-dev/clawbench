package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/textutil"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// recordedRequest 是假主进程收到的一条请求。
type recordedRequest struct {
	Method string
	Path   string
	Body   map[string]any
}

// taskFakeMain 记录收到的请求，并按 route 返回预设响应。
type taskFakeMain struct {
	mu       sync.Mutex
	requests []recordedRequest
	// route 返回 status 与 JSON 体（status 为 0 时视为 200）。
	route func(method, path string, body map[string]any) (int, string)
}

func (f *taskFakeMain) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{Method: r.Method, Path: r.URL.RequestURI(), Body: body})
		f.mu.Unlock()

		status, resp := 200, `{}`
		if f.route != nil {
			if s, b := f.route(r.Method, r.URL.Path, body); s != 0 || b != "" {
				status, resp = s, b
				if status == 0 {
					status = 200
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}
}

// last 返回最后一条请求。
func (f *taskFakeMain) last(t *testing.T) recordedRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.requests, "假主进程没有收到任何请求")
	return f.requests[len(f.requests)-1]
}

// newTaskToolClient 起一个假主进程，把本包全部注册模块挂到 MCP server 上，
// 再经内存传输连一个客户端——这样测的是工具真正暴露给模型的路径。
func newTaskToolClient(t *testing.T, main *taskFakeMain) *mcp.ClientSession {
	t.Helper()
	gw, _ := newTestGateway(t, main.handler())

	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	registerAll(srv, gw, nil)

	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	serverSession, err := srv.Connect(ctx, serverT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTaskTool 调用工具；返回文本结果与是否业务错误。
func callTaskTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err, "协议层不应失败")
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError
}

func TestToolsTaskRegistered(t *testing.T) {
	cs := newTaskToolClient(t, &taskFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{
		"list_tasks", "get_task", "create_task", "update_task", "delete_task",
		"list_task_executions", "get_forge_binding",
	} {
		require.True(t, names[want], "缺少工具 %s", want)
	}
}

func TestListTasksTrimsFields(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"tasks":[{"id":7,"name":"日报","triggerMode":"","cronExpr":"0 9 * * *","status":"active","runCount":3,"script":"echo 1"}],"hasUnread":true}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "list_tasks", nil)
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodGet, req.Method)
	require.Equal(t, "/api/tasks", req.Path)

	// 返回的精简字段：triggerMode 空串按 cron 兜底，不含整份结构体里的多余键。
	require.Contains(t, text, `"trigger_mode":"cron"`)
	require.Contains(t, text, `"enabled":true`)
	require.NotContains(t, text, "projectPath")
}

func TestGetTaskPath(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"id":42,"name":"t","status":"paused","triggerMode":"event","eventTypes":"pr.opened"}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "get_task", map[string]any{"id": 42})
	require.False(t, isErr, text)
	req := main.last(t)
	require.Equal(t, http.MethodGet, req.Method)
	require.Equal(t, "/api/tasks/42", req.Path)
	require.Contains(t, text, `"enabled":false`)
}

func TestCreateTaskBodyAndCardTag(t *testing.T) {
	main := &taskFakeMain{route: func(method, _ string, _ map[string]any) (int, string) {
		require.Equal(t, http.MethodPost, method)
		return 0, `{"ok":true,"task":{"id":11,"name":"日报","cronExpr":"0 9 * * *","status":"active"}}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "create_task", map[string]any{
		"name":     "日报",
		"agent_id": "a1",
		"prompt":   "总结今天的提交",
		"script":   "git log --oneline",
	})
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, "/api/tasks", req.Path)
	require.Equal(t, "日报", req.Body["name"])
	require.Equal(t, "a1", req.Body["agent_id"])
	require.Equal(t, "总结今天的提交", req.Body["prompt"])
	require.Equal(t, "git log --oneline", req.Body["script"])
	// 未填的可选字段不能进请求体：空串会被主进程当成非法输入。
	for _, k := range []string{"cron_expr", "trigger_mode", "event_types", "repeat_mode", "script_timeout", "max_runs"} {
		require.NotContains(t, req.Body, k, "空字段 %s 不应出现在请求体里", k)
	}

	// 前端靠这个卡片块渲染卡片，必须原样带回来：一个 cb-card 围栏 + JSON 对象。
	// 注意：结果文本是 json.Marshal 过的，围栏里的引号会被转义，所以要解回结构体
	// 再断言原始字符串。
	var out struct {
		RequiredReplyTag string `json:"required_reply_tag"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &out))
	require.Equal(t, "```cb-card\n{\"card\":\"scheduled-task\",\"data\":{\"id\":11}}\n```", out.RequiredReplyTag)
}

// create_task 的工具描述要教模型写 cb-card 围栏，不能再教旧的标签写法。
func TestCreateTaskDescriptionTeachesCardBlock(t *testing.T) {
	cs := newTaskToolClient(t, &taskFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range list.Tools {
		if tool.Name != "create_task" {
			continue
		}
		require.Contains(t, tool.Description, "cb-card")
		require.Contains(t, tool.Description, `{"card":"scheduled-task","data":{"id":1}}`)
		require.NotContains(t, tool.Description, `<scheduled-task`)
		return
	}
	t.Fatal("create_task 不在工具列表里")
}

func TestUpdateTaskUsesPutUpdateActionWithPartialFields(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true,"task":{"id":5,"name":"新名字","cronExpr":"*/5 * * * *","status":"active"}}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "update_task", map[string]any{
		"id":   5,
		"name": "新名字",
	})
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodPut, req.Method)
	require.Equal(t, "/api/tasks/5", req.Path)
	require.Equal(t, "update", req.Body["action"])
	require.Equal(t, "新名字", req.Body["name"])
	require.NotContains(t, req.Body, "prompt", "未传的字段不应被覆盖")
	require.NotContains(t, req.Body, "script")
}

func TestDeleteTaskUsesDelete(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "delete_task", map[string]any{"id": 9})
	require.False(t, isErr, text)
	req := main.last(t)
	require.Equal(t, http.MethodDelete, req.Method)
	require.Equal(t, "/api/tasks/9", req.Path)
}

func TestListTaskExecutionsLimitAndSummary(t *testing.T) {
	long := strings.Repeat("很长的回复", 100)
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		resp := map[string]any{
			"executions": []map[string]any{{
				"id": 1, "status": "success", "triggerType": "auto", "createdAt": "2026-01-01T00:00:00Z",
				"content": long, "script": map[string]any{"exitCode": 0, "stdout": "ok"},
			}},
			"hasMore": true,
		}
		b, _ := json.Marshal(resp)
		return 0, string(b)
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "list_task_executions", map[string]any{"id": 3, "limit": 2})
	require.False(t, isErr, text)
	req := main.last(t)
	require.Equal(t, http.MethodGet, req.Method)
	require.Equal(t, "/api/tasks/3/executions?limit=2", req.Path)

	// 正文被截断，退出码保留，hasMore 透传。
	require.Contains(t, text, `"script_exit":0`)
	require.Contains(t, text, `"has_more":true`)
	require.NotContains(t, text, long, "长正文必须截断")
}

// 不传 limit 时不能默认拉全量：应固定请求最近 20 条。
func TestListTaskExecutionsDefaultLimit(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"executions":[]}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "list_task_executions", map[string]any{"id": 7})
	require.False(t, isErr, text)
	require.Equal(t, "/api/tasks/7/executions?limit=20", main.last(t).Path, "缺省必须是 20 而不是全量")
}

// 超过上限时被压到 100；非法负数回落到缺省值。
func TestListTaskExecutionsClampsLimit(t *testing.T) {
	cases := map[int]string{
		500: "/api/tasks/7/executions?limit=100",
		-3:  "/api/tasks/7/executions?limit=20",
	}
	for in, want := range cases {
		main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
			return 0, `{"executions":[]}`
		}}
		cs := newTaskToolClient(t, main)
		text, isErr := callTaskTool(t, cs, "list_task_executions", map[string]any{"id": 7, "limit": in})
		require.False(t, isErr, text)
		require.Equal(t, want, main.last(t).Path, "limit=%d", in)
	}
}

func TestErrorFromBackendIsReadable(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return http.StatusBadRequest, `{"error":"TaskCronRequired"}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "create_task", map[string]any{
		"name":     "x",
		"agent_id": "a1",
		"prompt":   "p",
	})
	require.True(t, isErr, "400 必须表现为工具错误")
	require.Contains(t, text, "400")
	require.Contains(t, text, "TaskCronRequired")
}

func TestGetForgeBindingNullAndBound(t *testing.T) {
	cases := []struct {
		name     string
		resp     string
		contains []string
	}{
		{
			name:     "unbound",
			resp:     `{"binding":null,"suggested":{"platform":"gitlab","host":"gitlab.example.com","owner":"acme","repo":"demo"}}`,
			contains: []string{`"bound":false`, `"binding":null`, "acme/demo"},
		},
		{
			name:     "bound with sync error",
			resp:     `{"binding":{"platform":"github","host":"github.com","scheme":"https","owner":"acme","repo":"demo","slug":"acme/demo","syncError":{"error":"认证失败","occurredAt":"2026-01-01T00:00:00Z"}}}`,
			contains: []string{`"bound":true`, `"slug":"acme/demo"`, "认证失败"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
				return 0, tc.resp
			}}
			cs := newTaskToolClient(t, main)
			text, isErr := callTaskTool(t, cs, "get_forge_binding", nil)
			require.False(t, isErr, text)
			require.Equal(t, "/api/forge/binding", main.last(t).Path)
			for _, c := range tc.contains {
				require.Contains(t, text, c)
			}
		})
	}
}

func TestTruncateRunes(t *testing.T) {
	require.Equal(t, "abc", textutil.TruncateRunes("abc", 3, "…"))
	require.Equal(t, "ab…", textutil.TruncateRunes("abcd", 2, "…"))
	require.Equal(t, "中文…", textutil.TruncateRunes("中文字", 2, "…"), "按字符而不是字节截断")
}
