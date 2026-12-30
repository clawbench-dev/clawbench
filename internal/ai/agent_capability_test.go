package ai

import (
	"database/sql"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// resetGlobalRegistryForTest resets the global capability registry so each test
// starts with a clean state. The singleton itself is reused (sync.Once would
// prevent re-creation) but its map is cleared.
func resetGlobalRegistryForTest(t *testing.T) *AgentCapabilityRegistry {
	t.Helper()
	reg := GetAgentCapabilityRegistry()
	reg.mu.Lock()
	reg.caps = make(map[string]*AgentCapability)
	reg.mu.Unlock()
	t.Cleanup(func() {
		reg.mu.Lock()
		reg.caps = make(map[string]*AgentCapability)
		reg.mu.Unlock()
	})
	return reg
}

// ── AgentCapability.HasData ──────────────────────────────────────────────────

func TestAgentCapability_HasData(t *testing.T) {
	t.Run("Empty", func(t *testing.T) {
		c := &AgentCapability{}
		assert.False(t, c.HasData())
	})

	t.Run("WithModes", func(t *testing.T) {
		c := &AgentCapability{AvailableModes: []ModeDef{{ID: "code"}}}
		assert.True(t, c.HasData())
	})

	t.Run("WithThinkingEfforts", func(t *testing.T) {
		c := &AgentCapability{AvailableThinkingEfforts: []ThinkingEffortDef{{ID: "low"}}}
		assert.True(t, c.HasData())
	})

	t.Run("WithModels", func(t *testing.T) {
		c := &AgentCapability{AvailableModels: []model.AgentModel{{ID: "m1"}}}
		assert.True(t, c.HasData())
	})

	t.Run("WithCommands", func(t *testing.T) {
		c := &AgentCapability{AvailableCommands: []AvailableCommandInfo{{Name: "init"}}}
		assert.True(t, c.HasData())
	})

	t.Run("WithConfigOptionState", func(t *testing.T) {
		c := &AgentCapability{ConfigOptionState: &ConfigOptionState{ConfigID: "x"}}
		assert.True(t, c.HasData())
	})
}

// ── Get / Set via Update / merge ────────────────────────────────────────────

func TestRegistry_Get_ReturnsNilWhenMissing(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	assert.Nil(t, reg.Get("nonexistent"))
}

func TestRegistry_Update_FirstWrite(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agentCap := &AgentCapability{AvailableModes: []ModeDef{{ID: "ask"}}}
	reg.Update("agent-1", agentCap)

	got := reg.Get("agent-1")
	require.NotNil(t, got)
	assert.Equal(t, []ModeDef{{ID: "ask"}}, got.AvailableModes)
}

func TestRegistry_Update_MergesNonEmptyFields(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("agent-1", &AgentCapability{
		AvailableModes:           []ModeDef{{ID: "ask"}},
		AvailableThinkingEfforts: []ThinkingEffortDef{{ID: "low"}},
	})
	// Subsequent update with only commands — other fields must be preserved
	reg.Update("agent-1", &AgentCapability{
		AvailableCommands: []AvailableCommandInfo{{Name: "init"}},
	})

	got := reg.Get("agent-1")
	require.NotNil(t, got)
	assert.Equal(t, []ModeDef{{ID: "ask"}}, got.AvailableModes)
	assert.Equal(t, []ThinkingEffortDef{{ID: "low"}}, got.AvailableThinkingEfforts)
	assert.Equal(t, []AvailableCommandInfo{{Name: "init"}}, got.AvailableCommands)
}

func TestRegistry_Update_OverwritesNonEmptyFields(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("agent-1", &AgentCapability{AvailableModes: []ModeDef{{ID: "old"}}})
	reg.Update("agent-1", &AgentCapability{AvailableModes: []ModeDef{{ID: "new1"}, {ID: "new2"}}})

	got := reg.Get("agent-1")
	require.NotNil(t, got)
	assert.Equal(t, []ModeDef{{ID: "new1"}, {ID: "new2"}}, got.AvailableModes)
}

func TestRegistry_Update_OverwritesConfigOptionState(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("agent-1", &AgentCapability{ConfigOptionState: &ConfigOptionState{ConfigID: "old"}})
	reg.Update("agent-1", &AgentCapability{ConfigOptionState: &ConfigOptionState{ConfigID: "new"}})

	got := reg.Get("agent-1")
	require.NotNil(t, got)
	require.NotNil(t, got.ConfigOptionState)
	assert.Equal(t, "new", got.ConfigOptionState.ConfigID)
}

// ── Update* convenience methods ─────────────────────────────────────────────

func TestRegistry_UpdateModes(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.UpdateModes("a1", []ModeDef{{ID: "ask"}, {ID: "code"}})

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Len(t, got.AvailableModes, 2)
}

func TestRegistry_UpdateThinkingEfforts(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.UpdateThinkingEfforts("a1", []ThinkingEffortDef{{ID: "low"}})

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Len(t, got.AvailableThinkingEfforts, 1)
}

func TestRegistry_UpdateModels(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.UpdateModels("a1", []model.AgentModel{{ID: "m1", Name: "M1"}})

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Len(t, got.AvailableModels, 1)
}

func TestRegistry_UpdateCommands(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.UpdateCommands("a1", []AvailableCommandInfo{{Name: "init"}})

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Len(t, got.AvailableCommands, 1)
}

func TestRegistry_UpdateConfigState(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.UpdateConfigState("a1", &ConfigOptionState{ConfigID: "x"})

	got := reg.Get("a1")
	require.NotNil(t, got)
	require.NotNil(t, got.ConfigOptionState)
	assert.Equal(t, "x", got.ConfigOptionState.ConfigID)
}

// ── ForceUpdate ─────────────────────────────────────────────────────────────

func TestRegistry_ForceUpdate_FirstApply(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agentCap := &AgentCapability{
		AvailableModes:    []ModeDef{{ID: "code"}},
		AvailableCommands: []AvailableCommandInfo{{Name: "init"}},
	}
	applied := reg.ForceUpdate("a1", agentCap)
	assert.True(t, applied)

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Equal(t, []ModeDef{{ID: "code"}}, got.AvailableModes)
	assert.Equal(t, []AvailableCommandInfo{{Name: "init"}}, got.AvailableCommands)
	assert.False(t, got.UpdatedAt.IsZero())
}

func TestRegistry_ForceUpdate_SecondCallInSameProcessSkipped(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	first := &AgentCapability{AvailableModes: []ModeDef{{ID: "first"}}}
	assert.True(t, reg.ForceUpdate("a1", first))

	second := &AgentCapability{AvailableModes: []ModeDef{{ID: "second"}}}
	assert.False(t, reg.ForceUpdate("a1", second), "second ForceUpdate within same process should be skipped")

	got := reg.Get("a1")
	require.NotNil(t, got)
	// The first one must remain unchanged
	assert.Equal(t, []ModeDef{{ID: "first"}}, got.AvailableModes)
}

func TestRegistry_ForceUpdate_AfterMarkStale_AppliedAgain(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	first := &AgentCapability{AvailableModes: []ModeDef{{ID: "first"}}}
	reg.ForceUpdate("a1", first)

	reg.MarkStale("a1")

	second := &AgentCapability{AvailableModes: []ModeDef{{ID: "second"}}}
	assert.True(t, reg.ForceUpdate("a1", second))

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Equal(t, []ModeDef{{ID: "second"}}, got.AvailableModes)
}

func TestRegistry_ForceUpdate_OnUnknownAgent(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	agentCap := &AgentCapability{AvailableModes: []ModeDef{{ID: "x"}}}
	applied := reg.ForceUpdate("unknown-agent", agentCap)
	assert.True(t, applied)
	require.NotNil(t, reg.Get("unknown-agent"))
}

func TestRegistry_MarkStale_OnUnknown(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	// Should not panic when called on missing agent
	reg.MarkStale("missing")
	assert.Nil(t, reg.Get("missing"))
}

func TestRegistry_ForceUpdateIfNeeded_Delegates(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	modes := []ModeDef{{ID: "ask"}}
	efforts := []ThinkingEffortDef{{ID: "low"}}
	models := []model.AgentModel{{ID: "m1"}}
	cmds := []AvailableCommandInfo{{Name: "init"}}
	cfg := &ConfigOptionState{ConfigID: "mode"}
	applied := reg.ForceUpdateIfNeeded("a1", modes, efforts, models, cmds, cfg, false, false, false, false)
	assert.True(t, applied)

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Equal(t, modes, got.AvailableModes)
	assert.Equal(t, efforts, got.AvailableThinkingEfforts)
	assert.Equal(t, models, got.AvailableModels)
	assert.Equal(t, cmds, got.AvailableCommands)
	assert.Equal(t, cfg, got.ConfigOptionState)
}

// ── Get*State methods ───────────────────────────────────────────────────────

func TestRegistry_GetModeState_NoCapability(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	assert.Nil(t, reg.GetModeState("missing", "code"))
}

func TestRegistry_GetModeState_WithAvailableModes(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("a1", &AgentCapability{
		AvailableModes: []ModeDef{{ID: "ask"}, {ID: "code"}},
	})

	ms := reg.GetModeState("a1", "code")
	require.NotNil(t, ms)
	assert.Equal(t, "code", ms.CurrentModeID)
	assert.Len(t, ms.AvailableModes, 2)
}

func TestRegistry_GetModeState_FallbackToConfigOptionState(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("a1", &AgentCapability{
		ConfigOptionState: &ConfigOptionState{
			ConfigID: "mode",
			Options: []ConfigOptionDef{{
				ID:       "mode",
				Category: "mode",
				Values:   []ConfigOptionValue{{ID: "ask"}, {ID: "code"}},
			}},
		},
	})

	ms := reg.GetModeState("a1", "ask")
	require.NotNil(t, ms)
	assert.Equal(t, "ask", ms.CurrentModeID)
	assert.NotEmpty(t, ms.AvailableModes)
}

func TestRegistry_GetThinkingEffortState(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	t.Run("NoCapability", func(t *testing.T) {
		assert.Nil(t, reg.GetThinkingEffortState("missing", "low"))
	})
	t.Run("NoEfforts", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "x"}}})
		assert.Nil(t, reg.GetThinkingEffortState("a1", "low"))
	})
	t.Run("WithEfforts", func(t *testing.T) {
		reg.Update("a2", &AgentCapability{
			AvailableThinkingEfforts: []ThinkingEffortDef{{ID: "low"}, {ID: "high"}},
		})
		es := reg.GetThinkingEffortState("a2", "high")
		require.NotNil(t, es)
		assert.Equal(t, "high", es.CurrentID)
		assert.Len(t, es.AvailableLevels, 2)
	})
	t.Run("FallbackToConfigOptionState", func(t *testing.T) {
		reg.Update("a3", &AgentCapability{
			ConfigOptionState: &ConfigOptionState{
				ConfigID:  "thinking_effort",
				CurrentID: "high",
				Options: []ConfigOptionDef{
					{ID: "thinking_effort", Category: "thought_level", Values: []ConfigOptionValue{
						{ID: "low", Name: "Low"},
						{ID: "medium", Name: "Medium"},
						{ID: "high", Name: "High"},
					}},
				},
			},
		})
		// With empty currentID — should use ConfigOptionState's CurrentID
		es := reg.GetThinkingEffortState("a3", "")
		require.NotNil(t, es)
		assert.Equal(t, "high", es.CurrentID)
		assert.Len(t, es.AvailableLevels, 3)

		// With explicit currentID — should override ConfigOptionState's CurrentID
		es2 := reg.GetThinkingEffortState("a3", "low")
		require.NotNil(t, es2)
		assert.Equal(t, "low", es2.CurrentID)
	})
}

func TestRegistry_GetModelListState(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	t.Run("NoCapability", func(t *testing.T) {
		assert.Nil(t, reg.GetModelListState("missing", "m1"))
	})
	t.Run("NoModels", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "x"}}})
		assert.Nil(t, reg.GetModelListState("a1", "m1"))
	})
	t.Run("WithModels", func(t *testing.T) {
		reg.Update("a2", &AgentCapability{
			AvailableModels: []model.AgentModel{{ID: "m1"}, {ID: "m2"}},
		})
		ml := reg.GetModelListState("a2", "m2")
		require.NotNil(t, ml)
		assert.Equal(t, "m2", ml.CurrentModelID)
		assert.Len(t, ml.Models, 2)
	})
}

// Every model_list_update emit path funnels through GetModelListState — the
// per-turn re-emit, the reconnect replay, and the HTTP endpoints. Attaching
// prices here is what keeps the tag on screen mid-session; attaching them at
// the emitters instead left the paths that were missed shipping an unpriced
// list, and the client rebuilds its picker from whatever arrives.
func TestRegistry_GetModelListState_CarriesPrices(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	model.ReplaceCatalog(&model.Catalog{
		Providers: map[string]model.CatalogProvider{
			"zai": {
				ID: "zai", Protocol: model.ProviderProtocolOpenAI,
				Models: []model.CatalogModel{
					{ID: "glm-5.2", Name: "GLM-5.2", InputPrice: 1.4, OutputPrice: 4.4},
				},
			},
		},
	})
	t.Cleanup(func() { model.ReplaceCatalog(nil) })

	reg.Update("priced", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "glm-5.2", Name: "GLM-5.2"}},
	})
	ml := reg.GetModelListState("priced", "glm-5.2")
	require.NotNil(t, ml)
	require.Len(t, ml.Models, 1)
	require.NotNil(t, ml.Models[0].Price, "the emitted list must carry prices")
	assert.Equal(t, 1.4, ml.Models[0].Price.Input)
}

// The registry's own slice is persisted to agents.acp_available_models, so the
// price must be attached to a COPY. If GetModelListState wrote into the
// registry, a derived price would land in the database.
func TestRegistry_GetModelListState_DoesNotMutateStoredModels(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	model.ReplaceCatalog(&model.Catalog{
		Providers: map[string]model.CatalogProvider{
			"zai": {
				ID: "zai", Protocol: model.ProviderProtocolOpenAI,
				Models: []model.CatalogModel{
					{ID: "glm-5.2", Name: "GLM-5.2", InputPrice: 1.4, OutputPrice: 4.4},
				},
			},
		},
	})
	t.Cleanup(func() { model.ReplaceCatalog(nil) })

	reg.Update("stored", &AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "glm-5.2", Name: "GLM-5.2"}},
	})
	require.NotNil(t, reg.GetModelListState("stored", ""))

	stored := reg.Get("stored")
	require.NotNil(t, stored)
	require.Len(t, stored.AvailableModels, 1)
	assert.Nil(t, stored.AvailableModels[0].Price, "the stored list must stay price-free")
}

func TestRegistry_GetCommands(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	t.Run("NoCapability", func(t *testing.T) {
		assert.Nil(t, reg.GetCommands("missing"))
	})
	t.Run("Empty", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "x"}}})
		assert.Nil(t, reg.GetCommands("a1"))
	})
	t.Run("WithCommands", func(t *testing.T) {
		reg.Update("a2", &AgentCapability{
			AvailableCommands: []AvailableCommandInfo{{Name: "init"}, {Name: "help"}},
		})
		cmds := reg.GetCommands("a2")
		assert.Len(t, cmds, 2)
	})
}

func TestRegistry_GetConfigState(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	t.Run("NoCapability", func(t *testing.T) {
		assert.Nil(t, reg.GetConfigState("missing"))
	})
	t.Run("WithConfig", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{ConfigOptionState: &ConfigOptionState{ConfigID: "x"}})
		cs := reg.GetConfigState("a1")
		require.NotNil(t, cs)
		assert.Equal(t, "x", cs.ConfigID)
	})
}

// ── Helpers (Has*) ──────────────────────────────────────────────────────────

func TestRegistry_HasAvailableModes(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	assert.False(t, reg.HasAvailableModes("missing"))

	reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "x"}}})
	assert.True(t, reg.HasAvailableModes("a1"))

	reg.Update("a2", &AgentCapability{AvailableCommands: []AvailableCommandInfo{{Name: "x"}}})
	assert.False(t, reg.HasAvailableModes("a2"))
}

func TestRegistry_IsModeAvailable(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("a1", &AgentCapability{
		AvailableModes: []ModeDef{{ID: "ask"}, {ID: "code"}},
	})
	assert.True(t, reg.IsModeAvailable("a1", "code"))
	assert.False(t, reg.IsModeAvailable("a1", "missing"))
	assert.False(t, reg.IsModeAvailable("missing", "code"))
}

func TestRegistry_HasNewAvailableModes(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	t.Run("NoCapability_NonEmptyNew", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableModes("missing", []ModeDef{{ID: "x"}}))
	})
	t.Run("NoCapability_EmptyNew", func(t *testing.T) {
		assert.False(t, reg.HasNewAvailableModes("missing", nil))
	})
	t.Run("AllKnown", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "ask"}, {ID: "code"}}})
		assert.False(t, reg.HasNewAvailableModes("a1", []ModeDef{{ID: "ask"}, {ID: "code"}}))
	})
	t.Run("OneNew", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableModes("a1", []ModeDef{{ID: "ask"}, {ID: "new"}}))
	})
}

func TestRegistry_HasNewAvailableThinkingEfforts(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	t.Run("NoCapability_NonEmptyNew", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableThinkingEfforts("missing", []ThinkingEffortDef{{ID: "x"}}))
	})
	t.Run("NoCapability_EmptyNew", func(t *testing.T) {
		assert.False(t, reg.HasNewAvailableThinkingEfforts("missing", nil))
	})
	t.Run("AllKnown", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableThinkingEfforts: []ThinkingEffortDef{{ID: "low"}, {ID: "high"}}})
		assert.False(t, reg.HasNewAvailableThinkingEfforts("a1", []ThinkingEffortDef{{ID: "low"}, {ID: "high"}}))
	})
	// A strict SUBSET is a change too (issue #552): ACP agents report effort
	// levels per model, and a narrower model's list is often a subset of the
	// previous one. Treating it as "nothing new" kept the wider list advertised,
	// so a level the current model cannot run looked valid. Pinned in detail by
	// TestRegistry_HasNewAvailableThinkingEfforts_DetectsShrink.
	t.Run("SubsetIsAChange", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableThinkingEfforts("a1", []ThinkingEffortDef{{ID: "low"}}))
	})
	t.Run("OneNew", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableThinkingEfforts("a1", []ThinkingEffortDef{{ID: "low"}, {ID: "ultra"}}))
	})
}

func TestRegistry_HasNewAvailableModels(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	t.Run("NoCapability_NonEmptyNew", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableModels("missing", []model.AgentModel{{ID: "x"}}))
	})
	t.Run("NoCapability_EmptyNew", func(t *testing.T) {
		assert.False(t, reg.HasNewAvailableModels("missing", nil))
	})
	t.Run("AllKnown", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModels: []model.AgentModel{{ID: "m1"}}})
		assert.False(t, reg.HasNewAvailableModels("a1", []model.AgentModel{{ID: "m1"}}))
	})
	t.Run("OneNew", func(t *testing.T) {
		assert.True(t, reg.HasNewAvailableModels("a1", []model.AgentModel{{ID: "m1"}, {ID: "m2"}}))
	})
}

// ── Concurrency sanity ──────────────────────────────────────────────────────

func TestRegistry_ConcurrentAccess(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	const goroutines = 16
	const iterations = 100

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			for range iterations {
				agentID := "concurrent-agent"
				reg.Update(agentID, &AgentCapability{
					AvailableModes: []ModeDef{{ID: "ask", Name: "Ask"}},
				})
				_ = reg.Get(agentID)
				_ = reg.HasAvailableModes(agentID)
			}
		}()
	}
	wg.Wait()

	got := reg.Get("concurrent-agent")
	require.NotNil(t, got)
	assert.Equal(t, []ModeDef{{ID: "ask", Name: "Ask"}}, got.AvailableModes)
}

// ── DB helpers (load/save with nil DB) ──────────────────────────────────────

func TestRegistry_SetRegistryDB_AndGet(t *testing.T) {
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })

	SetRegistryDB(nil)
	assert.Nil(t, getRegistryDB())
}

func TestRegistry_LoadFromDB_InvalidDB_LogsAndReturns(t *testing.T) {
	// With an uninitialised DB pointer we cannot call LoadFromDB safely,
	// so verify the public surface via direct call. The function is
	// expected to early-return on Query error, which we cannot trigger
	// without a real DB. We instead verify the no-op path through
	// persistAsync (nil DB registered).
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })
	SetRegistryDB(nil)

	reg := resetGlobalRegistryForTest(t)
	// Update without DB → persistAsync runs but no-op
	reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "x"}}})
	// Intentional: persistAsync spawns a goroutine and there is no completion
	// signal; this gives it a chance to run (and to panic if it were broken).
	time.Sleep(50 * time.Millisecond)
}

func TestRegistry_PersistAsync_NilDBIsNoop(t *testing.T) {
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })

	SetRegistryDB(nil)

	reg := resetGlobalRegistryForTest(t)
	reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "ask"}}})

	// No DB — persistAsync should be a no-op, not panic.
	// We do not call it directly; Update triggers it. Just wait a tick.
	// Intentional: no completion signal exists for the fire-and-forget goroutine.
	time.Sleep(50 * time.Millisecond)
}

func TestRegistry_PersistAsync_NotInRegistry(t *testing.T) {
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })

	// nil DB and agent not registered — should early-return
	reg := resetGlobalRegistryForTest(t)
	reg.persistAsync("missing-agent")
	// Give goroutine time to not run anything (intentional: no completion signal).
	time.Sleep(20 * time.Millisecond)
}

// ── LoadSession / ListSessions capabilities ─────────────────────────────────

func TestAgentCapability_HasData_WithLoadSession(t *testing.T) {
	v := true
	c := &AgentCapability{LoadSession: &v}
	assert.True(t, c.HasData())
}

func TestAgentCapability_HasData_WithListSessions(t *testing.T) {
	v := true
	c := &AgentCapability{ListSessions: &v}
	assert.True(t, c.HasData())
}

func TestRegistry_GetLoadSession(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	t.Run("NoCapability", func(t *testing.T) {
		assert.False(t, reg.GetLoadSession("missing"))
	})
	t.Run("FalseByDefault", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "code"}}})
		assert.False(t, reg.GetLoadSession("a1"))
	})
	t.Run("True", func(t *testing.T) {
		v := true
		reg.Update("a2", &AgentCapability{LoadSession: &v})
		assert.True(t, reg.GetLoadSession("a2"))
	})
}

func TestRegistry_GetListSessions(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	t.Run("NoCapability", func(t *testing.T) {
		assert.False(t, reg.GetListSessions("missing"))
	})
	t.Run("FalseByDefault", func(t *testing.T) {
		reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "code"}}})
		assert.False(t, reg.GetListSessions("a1"))
	})
	t.Run("True", func(t *testing.T) {
		v := true
		reg.Update("a2", &AgentCapability{ListSessions: &v})
		assert.True(t, reg.GetListSessions("a2"))
	})
}

func TestRegistry_UpdateLoadSession(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "code"}}})
	assert.False(t, reg.GetLoadSession("a1"))

	reg.UpdateLoadSession("a1", true)
	assert.True(t, reg.GetLoadSession("a1"))

	reg.UpdateLoadSession("a1", false)
	assert.False(t, reg.GetLoadSession("a1"))
}

func TestRegistry_UpdateListSessions(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.Update("a1", &AgentCapability{AvailableModes: []ModeDef{{ID: "code"}}})
	assert.False(t, reg.GetListSessions("a1"))

	reg.UpdateListSessions("a1", true)
	assert.True(t, reg.GetListSessions("a1"))

	reg.UpdateListSessions("a1", false)
	assert.False(t, reg.GetListSessions("a1"))
}

func TestRegistry_Merge_PreservesLoadSession(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	v := true
	reg.Update("a1", &AgentCapability{LoadSession: &v, AvailableModes: []ModeDef{{ID: "code"}}})

	// Merge with non-LoadSession fields — LoadSession must be preserved
	reg.Update("a1", &AgentCapability{AvailableCommands: []AvailableCommandInfo{{Name: "init"}}})
	assert.True(t, reg.GetLoadSession("a1"))
}

func TestRegistry_Merge_OverwritesListSessions(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	v := false
	reg.Update("a1", &AgentCapability{ListSessions: &v, AvailableModes: []ModeDef{{ID: "code"}}})

	// Merge with ListSessions=true — must overwrite
	tv := true
	reg.Update("a1", &AgentCapability{ListSessions: &tv})
	assert.True(t, reg.GetListSessions("a1"))
}

func TestRegistry_ForceUpdateIfNeeded_WithLoadListSession(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	modes := []ModeDef{{ID: "ask"}}
	efforts := []ThinkingEffortDef{{ID: "low"}}
	models := []model.AgentModel{{ID: "m1"}}
	cmds := []AvailableCommandInfo{{Name: "init"}}
	cfg := &ConfigOptionState{ConfigID: "mode"}
	applied := reg.ForceUpdateIfNeeded("a1", modes, efforts, models, cmds, cfg, true, true, false, false)
	assert.True(t, applied)

	got := reg.Get("a1")
	require.NotNil(t, got)
	assert.Equal(t, modes, got.AvailableModes)
	require.NotNil(t, got.LoadSession)
	assert.True(t, *got.LoadSession)
	require.NotNil(t, got.ListSessions)
	assert.True(t, *got.ListSessions)
}

func TestRegistry_ForceUpdateIfNeeded_DefaultsFalse(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	applied := reg.ForceUpdateIfNeeded("a1", nil, nil, nil, nil, nil, false, false, false, false)
	assert.True(t, applied)

	got := reg.Get("a1")
	require.NotNil(t, got)
	if got.LoadSession != nil {
		assert.False(t, *got.LoadSession)
	}
	if got.ListSessions != nil {
		assert.False(t, *got.ListSessions)
	}
}

// ── Singleton behavior ──────────────────────────────────────────────────────

func TestGetAgentCapabilityRegistry_Singleton(t *testing.T) {
	r1 := GetAgentCapabilityRegistry()
	r2 := GetAgentCapabilityRegistry()
	assert.Same(t, r1, r2, "GetAgentCapabilityRegistry must return the same instance")
}

// ── ACP model persistence ───────────────────────────────────────────────────
//
// The ACP-reported model list must survive a restart. Before it was persisted,
// the list lived only in memory, so an agent's selectable models changed across
// a restart: the CLI-discovered list before the first ACP session, the ACP list
// after.

func setupCapabilityDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE harnesses (
		id TEXT PRIMARY KEY,
		vendor TEXT NOT NULL DEFAULT '',
		acp_available_modes TEXT NOT NULL DEFAULT '[]',
		acp_available_thinking_efforts TEXT NOT NULL DEFAULT '[]',
		acp_thinking_efforts_by_model TEXT NOT NULL DEFAULT '{}',
		acp_available_commands TEXT NOT NULL DEFAULT '[]',
		acp_available_models TEXT NOT NULL DEFAULT '[]',
			acp_initialized INTEGER NOT NULL DEFAULT 0,
		acp_extra_config_options TEXT NOT NULL DEFAULT '{}',
		acp_config_options TEXT NOT NULL DEFAULT '',
		acp_load_session BOOLEAN NOT NULL DEFAULT false,
		acp_list_sessions BOOLEAN NOT NULL DEFAULT false,
		acp_mcp_http BOOLEAN NOT NULL DEFAULT false,
		acp_mcp_sse BOOLEAN NOT NULL DEFAULT false,
		acp_delete_session_probed BOOLEAN NOT NULL DEFAULT false,
		acp_delete_session_confirmed BOOLEAN NOT NULL DEFAULT false,
		acp_fork_session_probed BOOLEAN NOT NULL DEFAULT false,
		acp_fork_session_confirmed BOOLEAN NOT NULL DEFAULT false,
		tool_budgets TEXT NOT NULL DEFAULT '{}',
		updated_at DATETIME
	)`)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func TestRegistry_ModelsSurviveSaveAndLoad(t *testing.T) {
	db := setupCapabilityDB(t)
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })
	SetRegistryDB(db)

	_, err := db.Exec("INSERT INTO harnesses (id) VALUES ('acp-agent')")
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.UpdateModels("acp-agent", []model.AgentModel{
		{ID: "glm-5.3", Name: "GLM 5.3", Default: true},
		{ID: "glm-5.2", Name: "GLM 5.2"},
	})

	// persistAsync runs in a goroutine; wait for the write to land.
	require.Eventually(t, func() bool {
		var raw string
		if err := db.QueryRow("SELECT acp_available_models FROM harnesses WHERE id = 'acp-agent'").Scan(&raw); err != nil {
			return false
		}
		return raw != "" && raw != "[]"
	}, 2*time.Second, 20*time.Millisecond, "the ACP model list must be persisted")

	// Simulate a restart: clear memory, load from the database.
	restarted := resetGlobalRegistryForTest(t)
	restarted.LoadFromDB(db)

	got := restarted.Get("acp-agent")
	require.NotNil(t, got, "capability must be restored from the database")
	require.Len(t, got.AvailableModels, 2)
	assert.Equal(t, "glm-5.3", got.AvailableModels[0].ID)
	assert.True(t, got.AvailableModels[0].Default, "the default flag must survive the round-trip")
}

func TestRegistry_LoadFromDB_EmptyModelList(t *testing.T) {
	db := setupCapabilityDB(t)
	_, err := db.Exec(`INSERT INTO harnesses (id, acp_available_models, acp_available_modes)
		VALUES ('empty-models', '[]', '[{"id":"ask","name":"Ask"}]')`)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	got := reg.Get("empty-models")
	require.NotNil(t, got, "other capability data still loads")
	assert.Empty(t, got.AvailableModels)
	assert.Len(t, got.AvailableModes, 1)
}

// TestRegistry_Get_StaticOptionsSurviveAnEmptyPersistedRow pins that a backend's
// fixed option set cannot be erased by its OWN database row.
//
// The row LoadFromDB restores is the ACP-reported snapshot, and the built-in
// agent never reports one (it has no handshake). An Update persisted the empty
// mode list, so on the next start the row came back saying "no modes" and
// REPLACED the backend's static capability: GetModeState answered nil,
// /api/agents shipped no modeState for the agent, and the chat drawer's mode tab
// read "not available" while the mode could not be changed at all. A fresh data
// directory was unaffected, which is why it only showed up on long-lived installs.
func TestRegistry_Get_StaticOptionsSurviveAnEmptyPersistedRow(t *testing.T) {
	const backendID = "test-static-backend"
	const agentID = "test-static-agent"

	RegisterStaticCapabilities(backendID, &AgentCapability{
		AvailableModes: []ModeDef{
			{ID: "read", Name: "Read only"},
			{ID: "full", Name: "Full access"},
		},
		AvailableThinkingEfforts: []ThinkingEffortDef{{ID: "low", Name: "Low"}},
	})
	t.Cleanup(func() { staticCapabilities.Delete(backendID) })

	if model.Agents == nil {
		model.Agents = map[string]*model.Agent{}
	}
	prev, had := model.Agents[agentID]
	model.Agents[agentID] = &model.Agent{ID: agentID, Backend: backendID, BuiltinBackend: true}
	t.Cleanup(func() {
		if had {
			model.Agents[agentID] = prev
			return
		}
		delete(model.Agents, agentID)
	})

	db := setupCapabilityDB(t)
	_, err := db.Exec(`INSERT INTO harnesses (id, acp_available_modes) VALUES (?, '[]')`, agentID)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	modes := reg.GetModeState(agentID, "")
	require.NotNil(t, modes, "the backend's static modes must survive an empty persisted row")
	assert.Len(t, modes.AvailableModes, 2)
	assert.NotEmpty(t, modes.CurrentModeID, "a built-in agent still needs a default selection")

	efforts := reg.GetThinkingEffortState(agentID, "")
	require.NotNil(t, efforts)
	assert.Len(t, efforts.AvailableLevels, 1)
}

// TestRegistry_LoadFromDB_RestoresExtrasWithoutTransportColumn pins that a row
// whose retired `transport` column is empty — what EVERY row gets on a database
// created after that column was retired — still restores its persisted
// capability.
//
// The loader used to filter on `transport = 'acp-stdio'`, which matched nothing
// there: after a restart the drawer had no mode/model/thinking/advanced lists
// until a session ran, even though the columns were fully populated. Only
// pre-existing databases (whose rows were rewritten by the one-time migration)
// were unaffected.
func TestRegistry_LoadFromDB_RestoresExtrasWithoutTransportColumn(t *testing.T) {
	db := setupCapabilityDB(t)
	_, err := db.Exec(`INSERT INTO harnesses (id, acp_extra_config_options, acp_available_modes)
		VALUES ('fresh-install', '{"m1":[{"configId":"sandbox","name":"Sandbox","type":"select"}]}', '[{"id":"ask","name":"Ask"}]')`)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	got := reg.GetExtraConfigOptions("fresh-install", "m1")
	require.Len(t, got, 1, "the advanced tab list must survive a restart on a fresh install")
	assert.Equal(t, "sandbox", got[0].ConfigID)

	modes := reg.GetModeState("fresh-install", "")
	require.NotNil(t, modes)
	assert.Len(t, modes.AvailableModes, 1)
}

func TestRegistry_LoadFromDB_MalformedModelsIgnored(t *testing.T) {
	db := setupCapabilityDB(t)
	_, err := db.Exec(`INSERT INTO harnesses (id, acp_available_models, acp_available_modes)
		VALUES ('bad-models', '{not json', '[{"id":"ask","name":"Ask"}]')`)
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.LoadFromDB(db)

	got := reg.Get("bad-models")
	require.NotNil(t, got)
	assert.Empty(t, got.AvailableModels, "unparseable JSON must be ignored, not fatal")
	assert.Len(t, got.AvailableModes, 1)
}

// TestRegistry_HasNewAvailableThinkingEfforts_DetectsShrink pins that a NARROWER
// list also counts as "new" (issue #552).
//
// ACP agents report effort levels per model, and a narrower model's list can be
// a strict subset of the previous one (OpenCode: glm-5.3 offers
// low/high/max/default, deepseek-v4-pro only high/max/default). The old check
// asked only "does the new list contain an id we have not seen?", which is
// false for a subset — so the registry kept advertising the wider list, a level
// the current model cannot run looked valid, and it was pushed on every turn
// only to be rejected with -32602.
func TestRegistry_HasNewAvailableThinkingEfforts_DetectsShrink(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	reg.UpdateThinkingEfforts("shrink", []ThinkingEffortDef{
		{ID: "low"}, {ID: "high"}, {ID: "max"}, {ID: "default"},
	})

	assert.True(t, reg.HasNewAvailableThinkingEfforts("shrink", []ThinkingEffortDef{
		{ID: "high"}, {ID: "max"}, {ID: "default"},
	}), "a strict subset must be detected as a change")

	assert.False(t, reg.HasNewAvailableThinkingEfforts("shrink", []ThinkingEffortDef{
		{ID: "low"}, {ID: "high"}, {ID: "max"}, {ID: "default"},
	}), "an identical list must not report a change")

	assert.True(t, reg.HasNewAvailableThinkingEfforts("shrink", []ThinkingEffortDef{
		{ID: "high"}, {ID: "max"}, {ID: "default"}, {ID: "minimal"},
	}), "a different id must still be detected")
}

// TestRegistry_MCPCapabilitiesSurviveForceUpdate is the regression test for the
// full-replace semantics of ForceUpdate.
//
// ForceUpdate does `r.caps[agentID] = agentCap`, so a field that is not carried
// through ForceUpdateIfNeeded is CLEARED on every first-session-of-a-process.
// The symptom is subtle and looks like a product bug: http/sse servers work on
// the first turn and then vanish, because the capability gate reads false.
// listSessions already had this exact bug (see the comment at the call site).
func TestRegistry_MCPCapabilitiesSurviveForceUpdate(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	// Initialize reports both transports.
	reg.UpdateMCPCapabilities("a1", true, true)
	assert.Equal(t, model.MCPCapabilities{HTTP: true, SSE: true}, reg.GetMCPCapabilities("a1"))

	// The first session of a process triggers a full replace. The call site
	// reads the current values from the registry and passes them back, which is
	// what this test pins.
	caps := reg.GetMCPCapabilities("a1")
	reg.ForceUpdateIfNeeded("a1", nil, nil, nil, nil, nil, false, false, caps.HTTP, caps.SSE)

	assert.Equal(t, model.MCPCapabilities{HTTP: true, SSE: true}, reg.GetMCPCapabilities("a1"),
		"ForceUpdate must not clear MCP capabilities — otherwise http/sse servers disappear after the first turn")
}

// TestRegistry_MCPCapabilitiesDefaultFalse pins that an agent which never
// reported capabilities yields false/false, i.e. "send only stdio". Sending an
// unsupported http/sse server fails the whole session/new.
func TestRegistry_MCPCapabilitiesDefaultFalse(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)
	assert.Equal(t, model.MCPCapabilities{}, reg.GetMCPCapabilities("never-seen"))
}

// TestRegistry_MCPCapabilitiesPersistAcrossRestart pins that the advertised
// transports are written to and read from the agents table, so the first
// session after a restart still knows http/sse are allowed instead of falling
// back to stdio-only.
func TestRegistry_MCPCapabilitiesPersistAcrossRestart(t *testing.T) {
	db := setupCapabilityDB(t)
	reg := resetGlobalRegistryForTest(t)

	_, err := db.Exec(`INSERT INTO harnesses (id) VALUES ('a1')`)
	require.NoError(t, err)

	reg.UpdateMCPCapabilities("a1", true, true)
	// persistAsync runs in a goroutine; drive the write directly so the test is
	// deterministic.
	require.NoError(t, reg.saveToDB(db, "a1", reg.Get("a1")))

	// Simulate a restart: a fresh registry reads from the same DB.
	fresh := resetGlobalRegistryForTest(t)
	fresh.LoadFromDB(db)

	assert.Equal(t, model.MCPCapabilities{HTTP: true, SSE: true}, fresh.GetMCPCapabilities("a1"),
		"http/sse must survive a restart, or the first session after restart sends only stdio")
}

// TestRegistry_MCPCapabilitiesSupplementedByBackendSpec verifies that when a
// backend's BackendSpec sets ACPMCPHTTPUnadvertised (e.g. agy acp 1.5.x, which
// accepts HTTP MCP servers but omits mcpCapabilities in Initialize),
// GetMCPCapabilities returns HTTP:true even before/after a false handshake, and
// ResolveMCPServers passes transport=http servers through while still filtering
// unsupported SSE servers. A backend that does not set the bit must be
// unaffected — the supplement is per backend, not a global unlock.
func TestRegistry_MCPCapabilitiesSupplementedByBackendSpec(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	const backendName = "test-spec-mcp-http"
	const plainBackend = "test-plain-mcp"
	const agentID = "agent-spec-mcp-http"
	const plainAgentID = "agent-plain-mcp"

	t.Cleanup(model.SetBackendRegistryForTest([]model.BackendSpec{
		{ID: backendName, Backend: backendName, AcpCommand: "fake-acp", ACPMCPHTTPUnadvertised: true},
		{ID: plainBackend, Backend: plainBackend, AcpCommand: "fake-acp"},
	}))

	prevAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		agentID: {
			ID:         agentID,
			Name:       "Spec HTTP MCP Agent",
			Backend:    backendName,
			Transport:  "acp-stdio",
			MCPServers: model.MCPServerPolicy{},
		},
		plainAgentID: {
			ID:         plainAgentID,
			Name:       "Plain MCP Agent",
			Backend:    plainBackend,
			Transport:  "acp-stdio",
			MCPServers: model.MCPServerPolicy{},
		},
	}
	t.Cleanup(func() { model.Agents = prevAgents })

	prevSnap := model.MCPServersSnapshot()
	model.PublishMCPSnapshot(model.MCPConfig{
		Servers: []model.MCPServer{
			{Name: "exa", Transport: model.MCPTransportHTTP, URL: "https://mcp.exa.ai/mcp"},
			{Name: "legacy-sse", Transport: model.MCPTransportSSE, URL: "https://example.com/sse"},
			{Name: "local-stdio", Transport: model.MCPTransportStdio, Command: "echo"},
		},
	})
	t.Cleanup(func() { model.PublishMCPSnapshot(model.MCPConfig{Servers: prevSnap}) })

	// Before any handshake, the spec bit already unlocks HTTP MCP.
	assert.Equal(t, model.MCPCapabilities{HTTP: true, SSE: false}, reg.GetMCPCapabilities(agentID))

	// Even if a prior handshake persisted false/false (e.g. legacy DB row), the
	// spec bit keeps HTTP enabled — and it never supplements SSE, because
	// sending an unsupported sse server fails the whole session/new.
	reg.UpdateMCPCapabilities(agentID, false, false)
	caps := reg.GetMCPCapabilities(agentID)
	assert.Equal(t, model.MCPCapabilities{HTTP: true, SSE: false}, caps)

	// Per-backend: an agent whose spec does not set the bit sees exactly what it
	// advertised, even though another backend is unlocked in the same registry.
	reg.UpdateMCPCapabilities(plainAgentID, false, false)
	assert.Equal(t, model.MCPCapabilities{}, reg.GetMCPCapabilities(plainAgentID),
		"a backend without ACPMCPHTTPUnadvertised must not gain HTTP MCP")

	resolved := model.ResolveMCPServers(agentID, caps)
	names := make([]string, 0, len(resolved))
	for _, s := range resolved {
		names = append(names, s.Name)
	}
	assert.ElementsMatch(t, []string{"exa", "local-stdio"}, names,
		"HTTP and stdio MCP servers must be resolved, while unsupported SSE stays filtered")
}

// ── Per-model generic config options (issue #746) ───────────────────────────
//
// The option LIST is model-scoped: codex only advertises "Fast mode" for models
// with a fast tier. It must therefore be cached per model — an agent-wide list
// would offer the toggle in sessions whose model cannot honor it — and persisted
// so a NEW session can render the tab before its first message.

func TestRegistry_ExtraConfigOptionsByModel(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	reg.UpdateExtraConfigOptions("a1", "fast-model", []ExtraConfigOption{
		{ConfigID: "fast-mode", Name: "Fast mode", Category: "model_config", Type: "select", CurrentID: "off"},
	})
	got := reg.GetExtraConfigOptions("a1", "fast-model")
	require.Len(t, got, 1)
	assert.Equal(t, "fast-mode", got[0].ConfigID)

	// Another model's list has never been learned.
	assert.Nil(t, reg.GetExtraConfigOptions("a1", "slow-model"))

	// "Learned, and this model offers none" must be distinguishable from
	// "unknown": the tab is hidden for the former and appears after the next
	// session for the latter.
	reg.UpdateExtraConfigOptions("a1", "slow-model", nil)
	got = reg.GetExtraConfigOptions("a1", "slow-model")
	require.NotNil(t, got)
	assert.Empty(t, got)
}

func TestRegistry_ExtraConfigOptionsSurviveSaveAndLoad(t *testing.T) {
	db := setupCapabilityDB(t)
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })
	SetRegistryDB(db)

	_, err := db.Exec("INSERT INTO harnesses (id) VALUES ('acp-agent')")
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.UpdateExtraConfigOptions("acp-agent", "glm-5.3", []ExtraConfigOption{
		{
			ConfigID: "fast-mode", Name: "Fast mode", Category: "model_config", Type: "select", CurrentID: "off",
			Values: []ConfigOptionValue{{ID: "off", Name: "Off"}, {ID: "on", Name: "On"}},
		},
	})

	require.Eventually(t, func() bool {
		var raw string
		if err := db.QueryRow("SELECT acp_extra_config_options FROM harnesses WHERE id = 'acp-agent'").Scan(&raw); err != nil {
			return false
		}
		return raw != "" && raw != "{}"
	}, 2*time.Second, 20*time.Millisecond, "the per-model config option list must be persisted")

	// Simulate a restart: clear memory, load from the database.
	reg.ResetForTest("acp-agent")
	reg.LoadFromDB(db)

	got := reg.GetExtraConfigOptions("acp-agent", "glm-5.3")
	require.Len(t, got, 1)
	assert.Equal(t, "fast-mode", got[0].ConfigID)
	// The registry records WHICH options exist, never the value a session was
	// running: that value belongs to the session (issue #746).
	assert.Empty(t, got[0].CurrentID)
	require.Len(t, got[0].Values, 2)
}
