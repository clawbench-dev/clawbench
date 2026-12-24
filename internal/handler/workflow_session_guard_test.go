package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workflow RUN session (`session_type = workflow`) is a normal session row:
// rename / pin / tags / move / archive / delete all work like any other
// conversation (the run is cancelled by the WorkflowRunCancelHook). The run's
// OWN settings (model / mode / effort / auto-approve / cruise) and the
// structural actions (fork / rewind / reset / scheduled / btw / chat) are still
// refused, because they would corrupt the node records or fight the engine.
func createWorkflowRunSession(t *testing.T, projectDir string) string {
	t.Helper()
	sid, err := service.CreateSessionWithLockedTitle(
		projectDir, "workflow", "流程 · 第 1 次", "", "", "workflow", "workflow",
	)
	require.NoError(t, err)
	return sid
}

func TestWorkflowRunSession_ArchiveAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sid, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ArchiveSession, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestWorkflowRunSession_DestroyAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+sid, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(DestroySession, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestWorkflowRunSessionGuard_SessionUpdateAllowsUserFields(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	for _, body := range []map[string]any{
		{"sessionId": sid, "title": "Renamed"},
		{"sessionId": sid, "pinned": true},
		{"sessionId": sid, "tags": []map[string]any{{"name": "wf"}}},
	} {
		req := newRequest(t, http.MethodPatch, "/api/ai/session/update", body)
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeAISessionUpdate, req)
		assert.Equal(t, http.StatusOK, w.Code, "body %v: %s", body, w.Body.String())
	}
}

func TestWorkflowRunSessionGuard_SessionUpdateRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	for _, body := range []map[string]any{
		{"sessionId": sid, "modelId": "test-model"},
		{"sessionId": sid, "modeId": "plan"},
		{"sessionId": sid, "cruise": true},
		{"sessionId": sid, "autoApprove": true},
	} {
		req := newRequest(t, http.MethodPatch, "/api/ai/session/update", body)
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeAISessionUpdate, req)
		assert.Equal(t, http.StatusConflict, w.Code, "body %v: %s", body, w.Body.String())
	}
}

func TestWorkflowRunSessionGuard_ResetRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/session/reset", map[string]any{"sessionId": sid})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionReset, req)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

func TestWorkflowRunSessionGuard_ForkRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{
		"sessionId":  sid,
		"targetKind": service.ForkTargetChat,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeForkSession, req)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

func TestWorkflowRunSessionGuard_ScheduledMessageRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/scheduled?session_id="+sid, map[string]any{
		"message": "hello",
		"sendAt":  "2099-01-01T00:00:00Z",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ScheduledMessageHandler, req)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

func TestWorkflowRunSessionGuard_BtwRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/session/btw", map[string]any{
		"sessionId": sid,
		"question":  "what is this?",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBtwQuestion, req)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

// An ordinary chat session must still work — the guard is keyed on the session
// type, not applied to every session.
func TestWorkflowRunSessionGuard_OrdinaryChatUnaffected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Chat", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": sid,
		"title":     "Renamed",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
