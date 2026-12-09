package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardkit"
)

// todoFakeMain 是待办应用背后的假主进程：记录请求顺序，按路由回预设响应。
type todoFakeMain struct {
	mu       sync.Mutex
	requests []recordedRequest
	// route 返回 status（0 视为 200）与 JSON 体。
	route func(method, path string) (int, string)
}

func (f *todoFakeMain) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Body: body})
		f.mu.Unlock()

		status, resp := 200, `{}`
		if f.route != nil {
			if s, b := f.route(r.Method, r.URL.Path); s != 0 || b != "" {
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

// calls 返回「方法 路径」的请求序列，用来断言调用顺序。
func (f *todoFakeMain) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.requests))
	for _, r := range f.requests {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

// newTodoToolClient 起假主进程，把本包全部模块挂到 MCP server，经内存传输连客户端。
func newTodoToolClient(t *testing.T, main *todoFakeMain) *mcp.ClientSession {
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

// callTodoTool 调用工具，返回文本结果与是否业务错误。
func callTodoTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err, "协议层不应失败")
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	return text, res.IsError
}

func TestTodoToolsRegistered(t *testing.T) {
	cs := newTodoToolClient(t, &todoFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"list_todos", "create_todo", "get_todo", "toggle_todo", "delete_todo"} {
		require.True(t, names[want], "缺少工具 %s", want)
	}
}

// 409 表示应用没启动：先调 start，再重试原请求一次并成功。
func TestTodoConflictStartsAppAndRetriesOnce(t *testing.T) {
	var started bool
	main := &todoFakeMain{route: func(_, path string) (int, string) {
		switch path {
		case "/api/apps/todo-app/start":
			started = true
			return 0, `{"ok":true}`
		case "/api/apps/todo-app/api/todos":
			if !started {
				return http.StatusConflict, `{"error":"app is not running"}`
			}
			return 0, `{"todos":[{"id":1,"title":"买菜","done":false}]}`
		}
		return http.StatusNotFound, `{"error":"unexpected path"}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "list_todos", nil)
	require.False(t, isErr, text)

	require.Equal(t, []string{
		"GET /api/apps/todo-app/api/todos",
		"POST /api/apps/todo-app/start",
		"GET /api/apps/todo-app/api/todos",
	}, main.calls(), "必须先收到 409、启动应用、再重试一次")
	require.Contains(t, text, `"title":"买菜"`)
}

// 启动之后仍然 409：只重试一次，然后如实报错，不能无限拉起重试。
func TestTodoConflictAfterStartReportsError(t *testing.T) {
	main := &todoFakeMain{route: func(method, path string) (int, string) {
		if method == http.MethodPost && path == "/api/apps/todo-app/start" {
			return 0, `{"ok":true}`
		}
		return http.StatusConflict, `{"error":"app is not running"}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "create_todo", map[string]any{"title": "x"})
	require.True(t, isErr, "启动后仍失败必须报错")
	require.Contains(t, text, "仍无法访问")

	// 创建 + 启动 + 重试创建，一共三次；不允许再重试。
	require.Equal(t, []string{
		"POST /api/apps/todo-app/api/todos",
		"POST /api/apps/todo-app/start",
		"POST /api/apps/todo-app/api/todos",
	}, main.calls())
}

// 404（应用未注册）要说清「未安装」，而不是裸 404。
func TestTodoNotInstalledFriendlyError(t *testing.T) {
	main := &todoFakeMain{route: func(_, _ string) (int, string) {
		return http.StatusNotFound, `{"error":"app not found"}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "list_todos", nil)
	require.True(t, isErr)
	require.Contains(t, text, "待办应用未安装")
}

// 待办后端自己的 404（id 不存在）不能被误说成「应用未安装」。
func TestTodoMissingItemNotMistakenForNotInstalled(t *testing.T) {
	main := &todoFakeMain{route: func(_, _ string) (int, string) {
		return http.StatusNotFound, `{"error":"todo not found"}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "get_todo", map[string]any{"id": 99})
	require.True(t, isErr)
	require.NotContains(t, text, "未安装")
	require.Contains(t, text, "404")
}

// seedTodoCard 往全局卡片清单里塞一条 cb-todo 作用域的卡片提示，
// 结束时恢复原清单。
//
// 卡片清单由主进程在启动时按已安装应用装配（生产里跑在另一个进程），
// 测试里必须自己种，否则 PromptsFor 恒为空、卡片断言会永远通过。
// 两个用例串行跑（-count=1），结束都恢复，不会互相影响。
func seedTodoCard(t *testing.T) {
	t.Helper()
	old := cardkit.All()
	cardkit.ResetForTest()
	t.Cleanup(func() {
		cardkit.ResetForTest()
		if err := cardkit.Set(old); err != nil {
			t.Fatalf("恢复卡片清单失败：%v", err)
		}
	})
	require.NoError(t, cardkit.Set([]cardkit.Spec{{
		Tag:         "todo",
		App:         todoAppID,
		Title:       "待办",
		Fallback:    "待办 #{{id}}",
		Prompt:      `After creating a todo, you MUST include in your reply: <todo id="todo-id" />`,
		PromptScope: todoCardScope,
	}}))
}

// 创建成功：请求体只有 title、响应精简、带卡片提示。
func TestCreateTodoBodyAndCardPrompt(t *testing.T) {
	seedTodoCard(t)
	main := &todoFakeMain{route: func(_, path string) (int, string) {
		if path == "/api/apps/todo-app/api/todos" {
			return 0, `{"id":7,"title":"写周报","done":false,"createdAt":"2026-01-01T00:00:00Z"}`
		}
		return http.StatusNotFound, `{"error":"app not found"}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "create_todo", map[string]any{"title": "写周报"})
	require.False(t, isErr, text)

	req := main.requests[0]
	require.Equal(t, "POST", req.Method)
	require.Equal(t, "/api/apps/todo-app/api/todos", req.Path)
	require.Equal(t, map[string]any{"title": "写周报"}, req.Body, "请求体只应有 title")

	// 结果里不能倒出应用返回的整个对象（如 createdAt）。
	require.NotContains(t, text, "createdAt")
	require.Contains(t, text, `"id":7`)

	var out struct {
		Todo       todoItem `json:"todo"`
		CardPrompt string   `json:"card_prompt"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &out))
	require.Equal(t, todoItem{ID: 7, Title: "写周报"}, out.Todo)

	// 卡片提示直接取自主进程的卡片清单，两边必须一字不差。
	want := cardkit.PromptsFor("command:cb-todo")
	require.Equal(t, want, out.CardPrompt)
	require.Contains(t, out.CardPrompt, `<todo id=`)
}

// 清单里没有卡片声明时，不能带一个空的 card_prompt 字段。
func TestCreateTodoOmitsCardPromptWhenAbsent(t *testing.T) {
	// 换成一个没有 cb-todo 作用域卡片提示的清单，模拟「应用没带卡片声明」。
	cardkit.ResetForTest()
	t.Cleanup(cardkit.ResetForTest)
	require.NoError(t, cardkit.Set([]cardkit.Spec{{Tag: "note", App: "other", Title: "note", Prompt: "x", PromptScope: "always"}}))
	require.Empty(t, cardkit.PromptsFor(todoCardScope))

	main := &todoFakeMain{route: func(_, _ string) (int, string) {
		return 0, `{"id":1,"title":"a","done":false}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "create_todo", map[string]any{"title": "a"})
	require.False(t, isErr, text)
	require.NotContains(t, text, "card_prompt")
	require.NotContains(t, text, "required_reply_tag")
}

// 删除必须走 DELETE，且只调用一次（没有 409 时不能多打一个 start）。
func TestDeleteTodoUsesDelete(t *testing.T) {
	main := &todoFakeMain{route: func(_, _ string) (int, string) {
		return 0, `{"ok":true}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "delete_todo", map[string]any{"id": 9})
	require.False(t, isErr, text)

	require.Equal(t, []string{"DELETE /api/apps/todo-app/api/todos/9"}, main.calls())
	require.Contains(t, text, `"ok":true`)
}

// 切换完成态走 POST .../toggle。
func TestToggleTodoUsesTogglePath(t *testing.T) {
	main := &todoFakeMain{route: func(_, _ string) (int, string) {
		return 0, `{"id":3,"title":"跑步","done":true}`
	}}
	cs := newTodoToolClient(t, main)

	text, isErr := callTodoTool(t, cs, "toggle_todo", map[string]any{"id": 3})
	require.False(t, isErr, text)
	require.Equal(t, []string{"POST /api/apps/todo-app/api/todos/3/toggle"}, main.calls())
	require.Contains(t, text, `"done":true`)
}
