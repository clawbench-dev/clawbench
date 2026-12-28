package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createWorkflowNodeSession makes a hidden `workflow_node` row — one node
// execution's own conversation.
func createWorkflowNodeSession(t *testing.T, projectDir string) string {
	t.Helper()
	sid, err := service.CreateSessionWithLockedTitle(
		projectDir, "claude", "流程 · 步骤", "claude", "", "workflow", "workflow_node",
	)
	require.NoError(t, err)
	return sid
}

// A workflow NODE session (a hidden `workflow_node` row) is one node
// execution's conversation: the run and the canvas still point at it. Archiving
// or destroying it by hand would make the node view's history 404 while the run
// keeps listing the execution, so both are refused with 409.
func TestWorkflowNodeSession_ArchiveAndDestroyRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowNodeSession(t, env.ProjectDir)

	for _, tc := range []struct {
		name string
		path string
		h    http.HandlerFunc
	}{
		{"archive", "/api/ai/session/archive?session_id=" + sid, ArchiveSession},
		{"destroy", "/api/ai/session/destroy?session_id=" + sid, DestroySession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(t, http.MethodDelete, tc.path, nil)
			req = withProjectCookie(req, env.ProjectDir)
			w := callHandler(tc.h, req)

			assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "WorkflowNodeSessionNotAllowed", w.Body.String())
			// The row must still be there: the refusal happened before any write.
			assert.Equal(t, "workflow_node", service.GetSessionType(sid),
				"the node session row must survive a refused archive/destroy")
		})
	}
}

// Renaming / pinning / tagging / changing settings through PATCH
// /api/ai/session is refused for a node session too: those fields belong to the
// run and the canvas reads them back. The node view edits its settings through
// PATCH /api/ai/session/settings instead.
func TestWorkflowNodeSession_SessionUpdateRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowNodeSession(t, env.ProjectDir)
	for _, body := range []map[string]any{
		{"sessionId": sid, "title": "Renamed"},
		{"sessionId": sid, "pinned": true},
		{"sessionId": sid, "modelId": "test-model"},
		{"sessionId": sid, "cruise": true},
	} {
		req := newRequest(t, http.MethodPatch, "/api/ai/session/update", body)
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeAISessionUpdate, req)
		assert.Equal(t, http.StatusConflict, w.Code, "body %v: %s", body, w.Body.String())
		assert.Contains(t, w.Body.String(), "WorkflowNodeSessionReadOnly", w.Body.String())
	}

	// An ordinary chat session is unaffected — the guard is keyed on the
	// session type, not applied to every row.
	chatID, err := service.CreateSession(env.ProjectDir, "claude", "Chat", "claude", "", "default", "chat")
	require.NoError(t, err)
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": chatID, "title": "Renamed",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
