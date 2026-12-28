package todo

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/confirm"

	"github.com/stretchr/testify/require"
)

// 确认弹窗要写清删的是哪条待办（「待办「xxx」」），查不到时退回 id。
func TestConfirmDescribeTodoDelete(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	confirm.SetTodoTitleLookup(GetTodoTitle)

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "要删的待办"}, env.ProjectDir)
	created := decodeTodo(t, w)

	rule, ok := confirm.Match(http.MethodDelete, "/api/todos/"+itoa(created.ID))
	require.True(t, ok)
	req := httptest.NewRequest(http.MethodDelete, "/api/todos/"+itoa(created.ID), http.NoBody)
	got := confirm.Describe(rule, req)
	require.Contains(t, got, "待办「要删的待办」")

	missing := httptest.NewRequest(http.MethodDelete, "/api/todos/999999", http.NoBody)
	require.Contains(t, confirm.Describe(rule, missing), "待办 #999999")
}
