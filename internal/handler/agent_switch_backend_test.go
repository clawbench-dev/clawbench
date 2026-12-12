package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// switchBackend drives the real handler: POST /api/agents/{id}/switch-backend.
func switchBackend(t *testing.T, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequest(t, http.MethodPost, "/api/agents/"+id+"/switch-backend", json.RawMessage(body))
	rec := httptest.NewRecorder()
	serveAgentSwitchBackend(rec, req)
	return rec
}

// TestServeAgentSwitchBackend_Switches pins the happy path: the response is the
// updated agent and the stored row carries the new backend.
func TestServeAgentSwitchBackend_Switches(t *testing.T) {
	defer setupAgentTestEnv(t)()

	rec := switchBackend(t, "claude", `{"backend":"codex"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	agent := model.GetAgent("claude")
	require.NotNil(t, agent)
	assert.Equal(t, "codex", agent.Backend)
}

// TestServeAgentSwitchBackend_Rejections covers the early 4xx paths: they are
// what the settings dialog renders, so each must be a specific status rather
// than a generic 500.
func TestServeAgentSwitchBackend_Rejections(t *testing.T) {
	defer setupAgentTestEnv(t)()

	t.Run("wrong method", func(t *testing.T) {
		req := newRequest(t, http.MethodGet, "/api/agents/claude/switch-backend", nil)
		rec := httptest.NewRecorder()
		serveAgentSwitchBackend(rec, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	})

	t.Run("invalid id", func(t *testing.T) {
		rec := switchBackend(t, "..", `{"backend":"codex"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("bad json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/agents/claude/switch-backend", strings.NewReader(`{"backend":`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		serveAgentSwitchBackend(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("unknown agent", func(t *testing.T) {
		rec := switchBackend(t, "nobody", `{"backend":"codex"}`)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("unknown backend", func(t *testing.T) {
		rec := switchBackend(t, "claude", `{"backend":"no-such-backend"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "unknown backend")
	})
}

// TestServeAgentSwitchBackend_RunningSessions pins the conflict status: a
// switch while a turn is running would strand that turn on a dead backend.
func TestServeAgentSwitchBackend_RunningSessions(t *testing.T) {
	defer setupAgentTestEnv(t)()
	// A running turn is a chat_sessions row whose id the runner registry holds.
	_, err := store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES ('sess-busy', 0, 'claude', 'chat', 'claude')`)
	require.NoError(t, err)
	service.SetSessionRunning("sess-busy", true)
	t.Cleanup(func() { service.SetSessionRunning("sess-busy", false) })

	rec := switchBackend(t, "claude", `{"backend":"codex"}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}
