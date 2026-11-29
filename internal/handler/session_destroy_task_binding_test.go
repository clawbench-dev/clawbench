package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Destroying a conversation that a scheduled task runs in is allowed, but the
// first attempt must be refused with the task names so the client can warn the
// user; force=1 then performs the delete.
func TestDestroySession_RefusesOnceWhenBoundToTasks(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "task-target", "claude", "", "default", "chat")
	require.NoError(t, err)

	_, err = store.WriteExec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, target_session_id) VALUES (1, '每日 AI 要闻', '0 8 * * *', 'claude', 'p', ?)",
		sessionID,
	)
	require.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(DestroySession, req)

	require.Equal(t, http.StatusConflict, w.Code)
	var refused map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refused))
	assert.Equal(t, "SessionUsedByTasks", refused["code"])
	names, _ := refused["taskNames"].([]any)
	assert.Len(t, names, 1, "the caller must learn which tasks are affected")

	// The session must still exist after the refused attempt.
	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE id = ?", sessionID).Scan(&count))
	assert.Equal(t, 1, count)

	// Confirmed delete goes through and clears the binding.
	req = newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+sessionID+"&force=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandler(DestroySession, req)
	assertOK(t, w)

	var target string
	require.NoError(t, store.ReadDB().QueryRow("SELECT target_session_id FROM scheduled_tasks WHERE name = '每日 AI 要闻'").Scan(&target))
	assert.Equal(t, "", target, "the task must fall back to standalone execution")
}
