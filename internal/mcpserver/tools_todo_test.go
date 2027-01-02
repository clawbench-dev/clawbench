package mcpserver

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// 待办工具的测试：走真实 SDK server + 假主进程，钉住「发去哪、带什么参数」。
// 复用 tools_task_test.go 的 newTaskToolClient / callTaskTool（同一套假主进程）。

func TestToolsTodoRegistered(t *testing.T) {
	cs := newTaskToolClient(t, &taskFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"list_todos", "add_todo", "update_todo", "delete_todo"} {
		require.True(t, names[want], "缺少工具 %s", want)
	}
}

func TestListTodosScopesToProjectByDefault(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"items":[{"id":7,"title":"清掉旧产物","detail":"## 说明","status":"open","dueDate":"2026-12-28"}],"openCount":3}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "list_todos", map[string]any{"status": "open"})
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodGet, req.Method)
	require.Contains(t, req.Path, "/api/todos?")
	q, err := url.ParseQuery(req.Path[len("/api/todos?"):])
	require.NoError(t, err)
	require.Equal(t, "open", q.Get("status"))
	require.NotEmpty(t, q.Get("project"), "默认只看当前项目，必须带 project 参数")
	require.NotContains(t, text, "projectPath", "精简视图不带内部字段")
	require.Contains(t, text, `"open_count":3`)
}

func TestListTodosAllProjectsAndQuery(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"items":[],"openCount":0}`
	}}
	cs := newTaskToolClient(t, main)

	_, isErr := callTaskTool(t, cs, "list_todos", map[string]any{"all": true, "query": "构建"})
	require.False(t, isErr)
	req := main.last(t)
	q, err := url.ParseQuery(req.Path[len("/api/todos?"):])
	require.NoError(t, err)
	require.Empty(t, q.Get("project"), "all=true 时不带 project")
	require.Equal(t, "构建", q.Get("q"))
}

func TestAddTodoForwardsFields(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true,"todo":{"id":5,"title":"做件事","status":"open"}}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "add_todo", map[string]any{
		"title": "做件事", "detail": "说明", "due_date": "2026-12-28", "created_by": "ai_assisted",
	})
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodPost, req.Method)
	require.Equal(t, "/api/todos", req.Path)
	require.Equal(t, "做件事", req.Body["title"])
	require.Equal(t, "说明", req.Body["detail"])
	require.Equal(t, "2026-12-28", req.Body["dueDate"])
	require.Equal(t, "ai_assisted", req.Body["createdBy"], "创建类型必须原样转给服务端")
	require.Contains(t, text, `"id":5`)
}

func TestUpdateTodoSendsOnlyProvidedFields(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true,"todo":{"id":5,"title":"做件事","status":"done"}}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "update_todo", map[string]any{"id": 5, "status": "done"})
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodPatch, req.Method)
	require.Equal(t, "/api/todos/5", req.Path)
	require.Equal(t, "done", req.Body["status"])
	require.NotContains(t, req.Body, "title", "没传的字段不能出现在请求体里")
	require.NotContains(t, req.Body, "dueDate")
}

func TestUpdateTodoEmptyDueDateClearsIt(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true,"todo":{"id":5,"title":"做件事","status":"open","dueDate":""}}`
	}}
	cs := newTaskToolClient(t, main)

	_, isErr := callTaskTool(t, cs, "update_todo", map[string]any{"id": 5, "due_date": ""})
	require.False(t, isErr)
	req := main.last(t)
	require.Contains(t, req.Body, "dueDate", "空串要显式传下去（清掉截止日期）")
	require.Equal(t, "", req.Body["dueDate"])
}

func TestDeleteTodoCallsDelete(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "delete_todo", map[string]any{"id": 5})
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodDelete, req.Method)
	require.Equal(t, "/api/todos/5", req.Path)
	require.Contains(t, text, `"ok":true`)
}

func TestAddTodoForwardsCreatedByAndListFilters(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"ok":true,"todo":{"id":5,"title":"x","status":"open","createdBy":"ai_auto"}}`
	}}
	cs := newTaskToolClient(t, main)

	_, isErr := callTaskTool(t, cs, "add_todo", map[string]any{"title": "x", "created_by": "ai_auto"})
	require.False(t, isErr)
	require.Equal(t, "ai_auto", main.last(t).Body["createdBy"])

	_, isErr = callTaskTool(t, cs, "list_todos", map[string]any{
		"created_by": "ai_auto", "scope": "global", "sort": "due_asc",
	})
	require.False(t, isErr)
	q, err := url.ParseQuery(main.last(t).Path[len("/api/todos?"):])
	require.NoError(t, err)
	require.Equal(t, "ai_auto", q.Get("createdBy"))
	require.Equal(t, "global", q.Get("scope"))
	require.Equal(t, "due_asc", q.Get("sort"))
}
