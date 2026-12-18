package ai

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// installAgent puts one agent into the process-wide agent set for the duration
// of a test, so backendIDOfAgent can answer for it.
func installAgent(t *testing.T, agent *model.Agent) {
	t.Helper()
	prev := model.GetAgent(agent.ID)
	model.ReplaceAgents(map[string]*model.Agent{agent.ID: agent}, []*model.Agent{agent})
	t.Cleanup(func() {
		if prev != nil {
			model.ReplaceAgents(map[string]*model.Agent{prev.ID: prev}, []*model.Agent{prev})
			return
		}
		model.DeleteAgent(agent.ID)
	})
}

// A recorded capability describes the backend that reported it. Serving it
// after the agent was switched to a different AI is what made a switched agent
// show the previous backend's models.
func TestRegistry_EntryFromAnotherBackendIsNotServed(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "switched", Backend: "old-backend", AcpCommand: "old acp"}
	installAgent(t, agent)

	reg.UpdateModels("switched", []model.AgentModel{{ID: "old-model", Name: "Old"}})
	require.NotNil(t, reg.GetModelListState("switched", ""), "the reporting backend sees its own list")

	// The agent is switched to a different AI.
	model.UpdateAgent("switched", func(a *model.Agent) {
		a.Backend = "new-backend"
		a.AcpCommand = "new acp"
	})

	assert.Nil(t, reg.GetModelListState("switched", ""),
		"the old backend's list must not be served as the new backend's answer")
	assert.False(t, reg.HasModelList("switched"))
	assert.False(t, HasConfirmedACPModels("switched"))
	assert.Nil(t, reg.Get("switched"))
}

// The same rule for every other recorded fact: modes, commands, probe results.
func TestRegistry_EveryReadIsScopedToTheReportingBackend(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "scoped", Backend: "old-backend", AcpCommand: "old acp"}
	installAgent(t, agent)

	yes := true
	reg.Update("scoped", &AgentCapability{
		AvailableModes:         []ModeDef{{ID: "plan"}},
		AvailableCommands:      []AvailableCommandInfo{{Name: "init"}},
		LoadSession:            &yes,
		McpHTTP:                &yes,
		DeleteSession:          &yes,
		ForkSession:            &yes,
		ConfigOptionState:      &ConfigOptionState{ConfigID: "cfg"},
		ThinkingEffortsByModel: map[string][]ThinkingEffortDef{"m": {{ID: "high"}}},
	})

	require.NotNil(t, reg.Get("scoped"))
	require.True(t, reg.GetLoadSession("scoped"))

	model.UpdateAgent("scoped", func(a *model.Agent) {
		a.Backend = "new-backend"
		a.AcpCommand = "new acp"
	})

	assert.Nil(t, reg.Get("scoped"), "modes and config state belong to the old backend")
	assert.Nil(t, reg.GetCommands("scoped"))
	assert.Nil(t, reg.GetConfigState("scoped"))
	assert.False(t, reg.GetLoadSession("scoped"))
	assert.False(t, reg.GetListSessions("scoped"))
	assert.False(t, reg.GetDeleteSession("scoped"))
	assert.False(t, reg.GetForkSession("scoped"))
	assert.False(t, reg.GetMCPCapabilities("scoped").HTTP)
	assert.False(t, reg.HasAvailableModes("scoped"))
	_, ok := reg.ThinkingEffortsForModel("scoped", "m")
	assert.False(t, ok, "per-model levels belong to the old backend")
}

// A write is always the current backend answering: it replaces an entry left
// behind by a previous AI instead of merging into it.
func TestRegistry_WriteFromNewBackendReplacesTheOldEntry(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "replaced", Backend: "old-backend", AcpCommand: "old acp"}
	installAgent(t, agent)

	reg.Update("replaced", &AgentCapability{
		AvailableModes:  []ModeDef{{ID: "old-mode"}},
		AvailableModels: []model.AgentModel{{ID: "old-model"}},
	})

	model.UpdateAgent("replaced", func(a *model.Agent) {
		a.Backend = "new-backend"
		a.AcpCommand = "new acp"
	})
	reg.UpdateModels("replaced", []model.AgentModel{{ID: "new-model"}})

	got := reg.Get("replaced")
	require.NotNil(t, got)
	assert.Len(t, got.AvailableModels, 1)
	assert.Equal(t, "new-model", got.AvailableModels[0].ID)
	assert.Empty(t, got.AvailableModes,
		"the old backend's modes must not survive into the new backend's entry")
}

// The "already refreshed in this process" guard belongs to the reporting
// backend: a new backend's first handshake must not be skipped because the old
// backend already wrote once.
func TestRegistry_ForceUpdate_NewBackendIsNotBlockedByTheOldEntry(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "forced", Backend: "old-backend", AcpCommand: "old acp"}
	installAgent(t, agent)

	require.True(t, reg.ForceUpdate("forced", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "old-model"}},
	}))
	require.False(t, reg.ForceUpdate("forced", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "old-model"}},
	}), "a second refresh in the same process is skipped")

	model.UpdateAgent("forced", func(a *model.Agent) {
		a.Backend = "new-backend"
		a.AcpCommand = "new acp"
	})

	applied := reg.ForceUpdate("forced", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "new-model"}},
	})
	assert.True(t, applied, "the new backend's first handshake must be allowed to write")
	got := reg.Get("forced")
	require.NotNil(t, got)
	require.Len(t, got.AvailableModels, 1)
	assert.Equal(t, "new-model", got.AvailableModels[0].ID)
}

// Forget drops the record outright, which is what a delete needs: a re-scan
// re-creates the agent with the SAME id, and the deleted backend's lists must
// not come back with it.
func TestRegistry_Forget_DropsTheRecordSoARecreatedAgentStartsClean(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "deleted", Backend: "same-backend", AcpCommand: "same acp"}
	installAgent(t, agent)

	reg.UpdateModels("deleted", []model.AgentModel{{ID: "stale-model"}})
	require.NotNil(t, reg.GetModelListState("deleted", ""))

	reg.Forget("deleted")

	assert.Nil(t, reg.GetModelListState("deleted", ""))
	assert.Nil(t, reg.Get("deleted"))
	assert.False(t, reg.ForceUpdate("deleted", &AgentCapability{}) == false,
		"the refreshed-in-this-process guard goes with the record")
}

// A row restored from the database is only trusted for the backend it was
// written for: the agent may have been switched while the server was down.
func TestRegistry_LoadFromDB_IgnoresARowFromAnotherBackend(t *testing.T) {
	db := setupCapabilityDB(t)
	agent := &model.Agent{ID: "loaded", Backend: "new-backend", AcpCommand: "new acp"}
	installAgent(t, agent)

	_, err := db.Exec(`INSERT INTO agents (id, backend, acp_available_models)
		VALUES ('loaded', 'old-backend', '[{"id":"old-model","name":"Old"}]')`)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	assert.Nil(t, reg.GetModelListState("loaded", ""),
		"a row stamped with a different backend must not be served")
}

func TestRegistry_LoadFromDB_KeepsARowFromTheCurrentBackend(t *testing.T) {
	db := setupCapabilityDB(t)
	agent := &model.Agent{ID: "loaded-same", Backend: "same-backend", AcpCommand: "same acp"}
	installAgent(t, agent)

	_, err := db.Exec(`INSERT INTO agents (id, backend, acp_available_models)
		VALUES ('loaded-same', 'same-backend', '[{"id":"kept-model","name":"Kept"}]')`)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	state := reg.GetModelListState("loaded-same", "")
	require.NotNil(t, state)
	require.Len(t, state.Models, 1)
	assert.Equal(t, "kept-model", state.Models[0].ID)
}
