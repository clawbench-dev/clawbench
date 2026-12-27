package todo

import (
	"net/http"
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// todoUpdateSets is the pure half of the PATCH clause builder. Patching an
// already-open todo with status "open" must not add a done_at assignment (the
// unguarded `else if st == statusOpen` branch rewrote done_at on every such
// PATCH, while the done direction has always been guarded by
// `t.Status != statusDone`). The done → open direction still clears done_at.
func TestTodoUpdateSets_OpenToOpenNoDoneAt(t *testing.T) {
	st := statusOpen
	todo := &Todo{Status: statusOpen}
	sets, _, err := todoUpdateSets(todo, 1, todoPatch{Status: &st})
	require.NoError(t, err)
	for _, s := range sets {
		require.NotEqual(t, "done_at = ?", s, "an open→open patch must not set done_at")
	}

	doneTodo := &Todo{Status: statusDone}
	sets, _, err = todoUpdateSets(doneTodo, 1, todoPatch{Status: &st})
	require.NoError(t, err)
	found := false
	for _, s := range sets {
		if s == "done_at = ?" {
			found = true
		}
	}
	require.True(t, found, "reopening a done todo must clear done_at")
}

// The reminder title goes through internal/i18n (TodoDueNoticeTitle), not a
// hardcoded Chinese literal: an English UI must get English copy, and the todo
// title itself stays verbatim.
func TestReminderTitleIsLocalized(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "due thing", "dueDate": "2026-12-25"}, env.ProjectDir)

	origLang := model.Language
	t.Cleanup(func() { model.Language = origLang })

	model.Language = "en"
	checkDueTodosOn(time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local))
	require.Contains(t, firstNotificationTitle(t), "due thing")
	require.Contains(t, firstNotificationTitle(t), "Todo due", "an English UI gets English copy")

	model.Language = "zh"
	checkDueTodosOn(time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local))
	// Same due date → the event_id dedup keeps the row written above.
	require.Contains(t, firstNotificationTitle(t), "due thing")
}

// The same rule through the real PATCH handler: done_at stays empty on an
// open→open patch and is cleared when a done todo is reopened.
func TestPatchOpenToOpenLeavesDoneAtEmpty(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, "POST", "/api/todos", map[string]any{"title": "keep me"}, env.ProjectDir)
	created := decodeTodo(t, w)
	require.Equal(t, statusOpen, created.Status)

	w = doReq(t, "PATCH", "/api/todos/"+itoa(created.ID), map[string]any{"status": "open"}, env.ProjectDir)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Empty(t, decodeTodo(t, w).DoneAt)

	w = doReq(t, "PATCH", "/api/todos/"+itoa(created.ID), map[string]any{"status": "done"}, env.ProjectDir)
	require.NotEmpty(t, decodeTodo(t, w).DoneAt)
	w = doReq(t, "PATCH", "/api/todos/"+itoa(created.ID), map[string]any{"status": "open"}, env.ProjectDir)
	require.Empty(t, decodeTodo(t, w).DoneAt, "reopening must clear done_at")
}
