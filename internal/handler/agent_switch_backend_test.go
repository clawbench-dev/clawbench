package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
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

// The reported symptom: after switching the built-in agent to another AI and
// back, the settings page kept listing the OTHER agent's models — and deleting
// the agent and re-scanning it brought the same stale list back. Both come from
// the same place: a recorded capability that outlived the agent's identity.
func TestServeAgentSwitchBackend_DoesNotServeTheOldBackendsModels(t *testing.T) {
	defer setupAgentTestEnv(t)()

	reg := ai.GetAgentCapabilityRegistry()
	reg.Forget("claude")
	t.Cleanup(func() { reg.Forget("claude") })

	// The backend currently in effect has reported its models.
	reg.UpdateModels("claude", []model.AgentModel{{ID: "sonnet", Name: "Sonnet"}})
	require.NotNil(t, reg.GetModelListState("claude", ""))

	rec := switchBackend(t, "claude", `{"backend":"codex"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.Nil(t, reg.GetModelListState("claude", ""),
		"the switched agent must not report the previous backend's model list")
	got := fetchAgentFromAPI(t, "claude")
	assert.Empty(t, got.Models, "the API must not serve the previous backend's models either")
}

// A deleted agent's recorded capability must go with it: a re-scan re-creates
// the agent with the SAME id AND the same backend, so nothing else would notice
// the leftover record — the deleted backend's models would simply be served as
// the new agent's own.
func TestAgentDelete_ForgetsTheCapabilityRecord(t *testing.T) {
	defer setupAgentTestEnv(t)()
	model.DefaultAgentID = "codebuddy"

	reg := ai.GetAgentCapabilityRegistry()
	reg.Forget("claude")
	t.Cleanup(func() { reg.Forget("claude") })
	reg.UpdateModels("claude", []model.AgentModel{{ID: "sonnet", Name: "Sonnet"}})

	body := map[string]any{"id": "claude"}
	req := newRequest(t, http.MethodDelete, "/api/agents", body)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// A re-scan brings the agent back under the same id and backend.
	model.AddAgent(&model.Agent{ID: "claude", Name: "Claude", Backend: "claude"})
	t.Cleanup(func() { model.DeleteAgent("claude") })

	assert.Nil(t, reg.GetModelListState("claude", ""),
		"the deleted agent's recorded models must not come back with a re-created agent")
}

// The "already asked" flag lives on the harness row. When the LAST agent on a
// harness is deleted the persisted flag must be cleared: a new agent created on
// that harness later reads acp_initialized = 1 and the automatic probe skips
// it, leaving its pickers empty until the first real turn.
func TestAgentDelete_ClearsTheHarnessProbeFlagWhenItWasTheLastUser(t *testing.T) {
	defer setupAgentTestEnv(t)()
	model.DefaultAgentID = "codebuddy"

	require.NoError(t, model.SaveHarness(store.WriteDB(), &model.Harness{
		ID: "solo", Vendor: "kimi", Name: "Solo", Detected: true, ACPInitialized: true,
	}))
	model.AddHarness(&model.Harness{ID: "solo", Vendor: "kimi", Name: "Solo", Detected: true, ACPInitialized: true})
	t.Cleanup(func() { model.DeleteHarness("solo") })

	solo := &model.Agent{ID: "solo-agent", Name: "Solo Agent", HarnessID: "solo", Backend: "kimi"}
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), solo))
	model.AddAgent(solo)

	body := map[string]any{"id": "solo-agent"}
	req := newRequest(t, http.MethodDelete, "/api/agents", body)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var flag int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT acp_initialized FROM harnesses WHERE id = 'solo'").Scan(&flag))
	assert.Equal(t, 0, flag, "the harness must not keep claiming it was already probed")
	h := model.GetHarness("solo")
	require.NotNil(t, h)
	assert.False(t, h.ACPInitialized, "and the in-memory copy must agree")
}

// A sibling still running on the harness has been asked already: deleting one
// agent must not send the other through the automatic probe again.
func TestAgentDelete_KeepsTheHarnessProbeFlagWhileASiblingRuns(t *testing.T) {
	defer setupAgentTestEnv(t)()
	model.DefaultAgentID = "codebuddy"

	require.NoError(t, model.SaveHarness(store.WriteDB(), &model.Harness{
		ID: "shared", Vendor: "kimi", Name: "Shared", Detected: true, ACPInitialized: true,
	}))
	model.AddHarness(&model.Harness{ID: "shared", Vendor: "kimi", Name: "Shared", Detected: true, ACPInitialized: true})
	t.Cleanup(func() { model.DeleteHarness("shared") })

	gone := &model.Agent{ID: "gone-agent", Name: "Gone", HarnessID: "shared", Backend: "kimi"}
	stays := &model.Agent{ID: "stays-agent", Name: "Stays", HarnessID: "shared", Backend: "kimi"}
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), gone))
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), stays))
	model.AddAgent(gone)
	model.AddAgent(stays)
	t.Cleanup(func() { model.DeleteAgent("stays-agent") })

	body := map[string]any{"id": "gone-agent"}
	req := newRequest(t, http.MethodDelete, "/api/agents", body)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var flag int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT acp_initialized FROM harnesses WHERE id = 'shared'").Scan(&flag))
	assert.Equal(t, 1, flag, "a sibling still runs there — it was already asked")
}
