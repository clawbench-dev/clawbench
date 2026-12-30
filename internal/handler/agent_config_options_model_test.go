package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A star click in the session drawer sets the default for the MODEL THAT
// SESSION RUNS, not the agent's default model. The settings page keeps its
// existing flat request (no preferred_config_options_model) targeting the
// default model.
func TestServeAgentsPatch_ConfigOptionsForNamedModel(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	agent := &model.Agent{
		ID: "cfg-default-model-target", Backend: "codex", AcpCommand: "codex",
		Models: []model.AgentModel{{ID: "m1", Default: true}, {ID: "m2"}},
	}
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), agent))
	model.AddAgent(agent)
	t.Cleanup(func() { model.DeleteAgent(agent.ID) })

	reg := ai.GetAgentCapabilityRegistry()
	reg.ResetForTest(agent.ID)
	t.Cleanup(func() { reg.ResetForTest(agent.ID) })
	reg.UpdateExtraConfigOptions(agent.ID, "m1", []ai.ExtraConfigOption{
		{ConfigID: "fast-mode", Name: "Fast mode", Category: "model_config", Type: "select", CurrentID: "off"},
	})
	reg.UpdateExtraConfigOptions(agent.ID, "m2", []ai.ExtraConfigOption{
		{ConfigID: "sandbox", Name: "Sandbox", Category: "model_config", Type: "select", CurrentID: "false"},
	})

	// Validation follows the named model: fast-mode is only offered by m1.
	rec := callHandler(ServeAgents, newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id":                             agent.ID,
		"preferred_config_options":       map[string]string{"fast-mode": "on"},
		"preferred_config_options_model": "m2",
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// An unknown target model must be rejected instead of bypassing validation
	// (its offered-options list is nil, which would otherwise accept anything).
	rec = callHandler(ServeAgents, newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id":                             agent.ID,
		"preferred_config_options":       map[string]string{"anything": "x"},
		"preferred_config_options_model": "no-such-model",
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Writing m2's own option lands on m2 and leaves the default model (m1) alone.
	rec = callHandler(ServeAgents, newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id":                             agent.ID,
		"preferred_config_options":       map[string]string{"sandbox": "true"},
		"preferred_config_options_model": "m2",
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	got := model.GetAgent(agent.ID)
	require.NotNil(t, got)
	assert.Equal(t, "true", got.ConfigOptionsForModel("m2")["sandbox"])
	assert.Empty(t, got.ConfigOptionsForModel("m1"), "the default model must be untouched")

	// The write must actually be in the database, not only in the memory mirror.
	var raw string
	require.NoError(t, env.OrigDB.QueryRow(
		"SELECT preferred_config_options FROM agents WHERE id = ?", agent.ID).Scan(&raw))
	var persisted map[string]map[string]string
	require.NoError(t, json.Unmarshal([]byte(raw), &persisted))
	assert.Equal(t, "true", persisted["m2"]["sandbox"])
	assert.Empty(t, persisted["m1"])

	// GET /api/agents must show the new default immediately (in-memory mirror).
	getRec := callHandler(ServeAgents, newRequest(t, http.MethodGet, "/api/agents", nil))
	require.Equal(t, http.StatusOK, getRec.Code)
	var body struct {
		Agents []struct {
			ID                     string                       `json:"id"`
			PreferredConfigOptions map[string]map[string]string `json:"preferredConfigOptions"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &body))
	for _, a := range body.Agents {
		if a.ID != agent.ID {
			continue
		}
		assert.Equal(t, "true", a.PreferredConfigOptions["m2"]["sandbox"])
		assert.Empty(t, a.PreferredConfigOptions["m1"])
		return
	}
	t.Fatalf("agent %s missing from GET /api/agents", agent.ID)
}

// Omitting preferred_config_options_model keeps writing to the agent's default
// model, which is the settings page's contract.
func TestServeAgentsPatch_ConfigOptionsDefaultModelUnchanged(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	agent := &model.Agent{
		ID: "cfg-default-model-plain", Backend: "codex", AcpCommand: "codex",
		Models: []model.AgentModel{{ID: "m1", Default: true}, {ID: "m2"}},
	}
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), agent))
	model.AddAgent(agent)
	t.Cleanup(func() { model.DeleteAgent(agent.ID) })

	reg := ai.GetAgentCapabilityRegistry()
	reg.ResetForTest(agent.ID)
	t.Cleanup(func() { reg.ResetForTest(agent.ID) })
	reg.UpdateExtraConfigOptions(agent.ID, "m1", []ai.ExtraConfigOption{
		{ConfigID: "fast-mode", Name: "Fast mode", Category: "model_config", Type: "select", CurrentID: "off"},
	})

	rec := callHandler(ServeAgents, newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id":                       agent.ID,
		"preferred_config_options": map[string]string{"fast-mode": "on"},
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	got := model.GetAgent(agent.ID)
	require.NotNil(t, got)
	assert.Equal(t, "on", got.ConfigOptionsForModel("m1")["fast-mode"])
	assert.Empty(t, got.ConfigOptionsForModel("m2"))
}

// Agents that advertise config options without any model option at all store
// their picks under the empty model key. That write must reach the database
// too — previously the store silently skipped it while the memory mirror
// reported success, so the default vanished on restart.
func TestServeAgentsPatch_ConfigOptionsEmptyModelPersists(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	agent := &model.Agent{
		ID: "cfg-empty-model-target", Backend: "openclaw", AcpCommand: "openclaw",
	}
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), agent))
	model.AddAgent(agent)
	t.Cleanup(func() { model.DeleteAgent(agent.ID) })

	reg := ai.GetAgentCapabilityRegistry()
	reg.ResetForTest(agent.ID)
	t.Cleanup(func() { reg.ResetForTest(agent.ID) })
	reg.UpdateExtraConfigOptions(agent.ID, "", []ai.ExtraConfigOption{
		{ConfigID: "fast-mode", Name: "Fast mode", Category: "model_config", Type: "select", CurrentID: "off"},
	})

	rec := callHandler(ServeAgents, newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id":                             agent.ID,
		"preferred_config_options":       map[string]string{"fast-mode": "on"},
		"preferred_config_options_model": "",
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var raw string
	require.NoError(t, env.OrigDB.QueryRow(
		"SELECT preferred_config_options FROM agents WHERE id = ?", agent.ID).Scan(&raw))
	var persisted map[string]map[string]string
	require.NoError(t, json.Unmarshal([]byte(raw), &persisted))
	assert.Equal(t, "on", persisted[""]["fast-mode"])
	assert.Equal(t, "on", model.GetAgent(agent.ID).ConfigOptionsForModel("")["fast-mode"])
}
