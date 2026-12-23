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

	// A first write from this backend is already "refreshed in this process".
	require.True(t, reg.ForceUpdate("deleted", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "fresh"}},
	}))
	require.False(t, reg.ForceUpdate("deleted", &AgentCapability{}),
		"precondition: the guard is set")

	reg.Forget("deleted")

	assert.Nil(t, reg.GetModelListState("deleted", ""))
	assert.Nil(t, reg.Get("deleted"))
	assert.True(t, reg.ForceUpdate("deleted", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "fresh-again"}},
	}), "the refreshed-in-this-process guard goes with the record")
}

// A row restored from the database is only trusted for the backend it was
// written for: the agent may have been switched while the server was down.
func TestRegistry_LoadFromDB_IgnoresARowFromAnotherBackend(t *testing.T) {
	db := setupCapabilityDB(t)
	agent := &model.Agent{ID: "loaded", Backend: "new-backend", AcpCommand: "new acp"}
	installAgent(t, agent)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, acp_available_models)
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

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, acp_available_models)
		VALUES ('loaded-same', 'same-backend', '[{"id":"kept-model","name":"Kept"}]')`)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	state := reg.GetModelListState("loaded-same", "")
	require.NotNil(t, state)
	require.Len(t, state.Models, 1)
	assert.Equal(t, "kept-model", state.Models[0].ID)
}

// An in-flight answer from the backend the agent just LEFT must not be stored:
// stamping it with the new backend would resurrect the very lists the switch
// cleared. The caller says which backend it reported from; a mismatch drops it.
func TestRegistry_ReportFromABackendTheAgentLeftIsDropped(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "in-flight", Backend: "new-backend", AcpCommand: "new acp"}
	installAgent(t, agent)

	// A probe/connection that started before the switch reports its old list.
	reg.UpdateModels("in-flight", []model.AgentModel{{ID: "old-model"}},
		CapabilityOrigin{Backend: "old-backend"})

	assert.Nil(t, reg.GetModelListState("in-flight", ""),
		"the late report must not be served as the new backend's list")
	assert.Nil(t, reg.Get("in-flight"), "nothing may have been recorded")

	// The same report from the backend the agent runs on now is stored.
	reg.UpdateModels("in-flight", []model.AgentModel{{ID: "new-model"}},
		CapabilityOrigin{Backend: "new-backend"})
	state := reg.GetModelListState("in-flight", "")
	require.NotNil(t, state)
	require.Len(t, state.Models, 1)
	assert.Equal(t, "new-model", state.Models[0].ID)
}

// The second half of the same hole: a report that was already in flight when
// the agent was deleted must not resurrect the record. The writer reads the
// forget generation before it starts; a mismatch discards its answer.
func TestRegistry_ReportThatOutlivedAForgetIsDropped(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agent := &model.Agent{ID: "forgotten", Backend: "same-backend", AcpCommand: "same acp"}
	installAgent(t, agent)

	origin := CapabilityOrigin{Backend: "same-backend", Generation: reg.Generation("forgotten")}

	// The agent is deleted (and its record forgotten) while the report is on its
	// way back.
	reg.Forget("forgotten")

	reg.UpdateModels("forgotten", []model.AgentModel{{ID: "stale-model"}}, origin)

	assert.Nil(t, reg.GetModelListState("forgotten", ""),
		"an answer that outlived a delete must not come back with the agent")
	assert.Nil(t, reg.Get("forgotten"))
}

// The generation is read per agent and only moves on Forget.
func TestRegistry_GenerationTracksForget(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	installAgent(t, &model.Agent{ID: "gen", Backend: "b", AcpCommand: "cmd"})

	first := reg.Generation("gen")
	assert.Equal(t, first, reg.Generation("gen"), "a generation only moves on Forget")
	assert.Equal(t, first, reg.Generation("nobody"), "an unknown agent reads the zero generation")

	reg.Forget("gen")
	assert.NotEqual(t, first, reg.Generation("gen"), "Forget must move the generation")
}

// Two agents on ONE harness share its snapshot (the registry is keyed by
// harness id). Deleting or switching ONE of them must not blank the sibling's
// model list: the snapshot still describes a live agent's runtime.
func TestRegistry_ForgetKeepsTheSnapshotWhileASiblingStillRunsOnIt(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	harness := &model.Harness{ID: "shared-h", Vendor: "claude", Name: "Shared", AcpCommand: "claude --acp"}
	model.AddHarness(harness)
	t.Cleanup(func() { model.DeleteHarness(harness.ID) })

	model.ReplaceAgents(map[string]*model.Agent{
		"a1": {ID: "a1", Name: "A1", HarnessID: harness.ID, Backend: "claude"},
		"a2": {ID: "a2", Name: "A2", HarnessID: harness.ID, Backend: "claude"},
	}, []*model.Agent{
		{ID: "a1", Name: "A1", HarnessID: harness.ID, Backend: "claude"},
		{ID: "a2", Name: "A2", HarnessID: harness.ID, Backend: "claude"},
	})
	t.Cleanup(func() {
		model.DeleteAgent("a1")
		model.DeleteAgent("a2")
	})

	reg.UpdateModels("a1", []model.AgentModel{{ID: "sonnet", Name: "Sonnet"}})
	require.NotNil(t, reg.GetModelListState("a2", ""), "both agents read the one snapshot")

	genBefore := reg.Generation("a2")
	reg.Forget("a1") // a1 was deleted or switched away

	require.NotNil(t, reg.GetModelListState("a2", ""),
		"the sibling still runs on this harness — its model list must survive")
	assert.Equal(t, genBefore, reg.Generation("a2"),
		"and an in-flight probe for the sibling must not be discarded")
}

// ForgetHarness is the unconditional drop: the harness's own command changed,
// so the snapshot is wrong for EVERY agent running on it.
func TestRegistry_ForgetHarnessDropsItForEveryone(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	harness := &model.Harness{ID: "reprogrammed", Vendor: "claude", Name: "H", AcpCommand: "claude --acp"}
	model.AddHarness(harness)
	t.Cleanup(func() { model.DeleteHarness(harness.ID) })

	model.ReplaceAgents(map[string]*model.Agent{
		"b1": {ID: "b1", Name: "B1", HarnessID: harness.ID, Backend: "claude"},
		"b2": {ID: "b2", Name: "B2", HarnessID: harness.ID, Backend: "claude"},
	}, []*model.Agent{
		{ID: "b1", Name: "B1", HarnessID: harness.ID, Backend: "claude"},
		{ID: "b2", Name: "B2", HarnessID: harness.ID, Backend: "claude"},
	})
	t.Cleanup(func() {
		model.DeleteAgent("b1")
		model.DeleteAgent("b2")
	})

	reg.UpdateModels("b1", []model.AgentModel{{ID: "old", Name: "Old"}})
	reg.ForgetHarness(harness.ID)

	assert.Nil(t, reg.GetModelListState("b1", ""))
	assert.Nil(t, reg.GetModelListState("b2", ""),
		"a command change invalidates the snapshot for the whole harness")
}

// A switch bumps the generation for the agent that MOVED, even when the shared
// snapshot stays (a sibling still runs there). Without that bump an in-flight
// report from the agent's old connection would be written under the NEW
// harness's key — the backend stamp still matches when both harnesses belong to
// the same vendor.
func TestRegistry_ForgetBumpsTheGenerationOfTheAgentThatMoved(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	oldH := &model.Harness{ID: "claude-a", Vendor: "claude", Name: "Claude A", AcpCommand: "claude --acp"}
	newH := &model.Harness{ID: "claude-b", Vendor: "claude", Name: "Claude B", AcpCommand: "claude --acp --extra"}
	model.AddHarness(oldH)
	model.AddHarness(newH)
	t.Cleanup(func() {
		model.DeleteHarness(oldH.ID)
		model.DeleteHarness(newH.ID)
	})

	moving := &model.Agent{ID: "moving", Name: "Moving", HarnessID: oldH.ID, Backend: "claude"}
	sibling := &model.Agent{ID: "sibling", Name: "Sibling", HarnessID: oldH.ID, Backend: "claude"}
	model.ReplaceAgents(map[string]*model.Agent{"moving": moving, "sibling": sibling},
		[]*model.Agent{moving, sibling})
	t.Cleanup(func() {
		model.DeleteAgent("moving")
		model.DeleteAgent("sibling")
	})

	origin := CapabilityOrigin{Backend: "claude", Generation: reg.Generation("moving")}
	siblingGen := reg.Generation("sibling")

	// The user switches "moving" to the other claude harness while its old
	// connection still has a report on the way.
	model.UpdateAgent("moving", func(a *model.Agent) { a.HarnessID = newH.ID })
	reg.Forget("moving")

	assert.NotEqual(t, origin.Generation, reg.Generation("moving"),
		"the moved agent's generation must move so its in-flight report is dropped")
	assert.Equal(t, siblingGen, reg.Generation("sibling"),
		"the sibling did not move: its in-flight probe must still land")

	reg.UpdateModels("moving", []model.AgentModel{{ID: "stale-from-old-conn"}}, origin)
	assert.Nil(t, reg.GetModelListState("moving", ""),
		"the old connection's report must not land on the new harness")
}
