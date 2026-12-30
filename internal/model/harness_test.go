package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resetHarnessGlobals clears the in-memory harness set and restores it on
// teardown, so a test never leaks rows into another one.
func resetHarnessGlobals(t *testing.T) {
	t.Helper()
	origMap := harnesses
	origList := harnessList
	t.Cleanup(func() {
		harnesses = origMap
		harnessList = origList
	})
	ReplaceHarnesses(map[string]*Harness{}, nil)
}

// A harness row round-trips through SaveHarness / LoadHarnessesIntoMemoryFromDB,
// including the capability snapshot the settings drawer reads.
func TestSaveHarnessRoundTrip(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)

	h := &Harness{
		ID:         "claude",
		Vendor:     "claude",
		Name:       "Claude",
		AcpCommand: "claude --acp",
		Detected:   true,
		Models: []AgentModel{
			{ID: "sonnet", Name: "Sonnet", Default: true},
		},
		ThinkingEffortLevels: []string{"low", "high"},
		ACPInitialized:       true,
	}
	require.NoError(t, SaveHarness(db, h))

	require.NoError(t, LoadHarnessesIntoMemoryFromDB(db))
	got := GetHarness("claude")
	require.NotNil(t, got)
	assert.Equal(t, "claude", got.Vendor)
	assert.Equal(t, "claude --acp", got.AcpCommand)
	assert.True(t, got.Detected)
	assert.True(t, got.ACPInitialized)
	require.Len(t, got.Models, 1)
	assert.Equal(t, "sonnet", got.Models[0].ID)
	assert.Equal(t, []string{"low", "high"}, got.ThinkingEffortLevels)
}

// The harness base prompt override round-trips and replaces the built-in
// default for every built-in agent on that harness; an empty override keeps
// the default.
func TestHarnessBasePromptRoundTripAndOverride(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)
	isolateAgentGlobals(t)

	h := &Harness{ID: "builtin", Vendor: "builtin", Name: "ClawBench Agent"}
	h.BasePrompt = "自定义基础提示词"
	require.NoError(t, SaveHarness(db, h))
	require.NoError(t, LoadHarnessesIntoMemoryFromDB(db))

	got := GetHarness("builtin")
	require.NotNil(t, got)
	assert.Equal(t, "自定义基础提示词", got.BasePrompt)

	// An agent on that harness uses the override in place of the default.
	AddAgent(&Agent{ID: "a", Name: "A", HarnessID: "builtin"})
	a := GetAgent("a")
	require.NotNil(t, a)
	assert.Contains(t, a.RuntimeSystemPrompt, "自定义基础提示词")
	assert.NotContains(t, a.RuntimeSystemPrompt, BuildBuiltinPrompt(),
		"the override must replace the built-in base prompt, not sit beside it")

	// Updating the harness re-derives its agents' prompts (no restart).
	UpdateHarness("builtin", func(h *Harness) { h.BasePrompt = "第二版" })
	assert.Contains(t, GetAgent("a").RuntimeSystemPrompt, "第二版")

	// An empty override falls back to the built-in default.
	UpdateHarness("builtin", func(h *Harness) { h.BasePrompt = "" })
	assert.Contains(t, GetAgent("a").RuntimeSystemPrompt, BuildBuiltinPrompt())
}

// SaveHarness upserts: saving the same id twice must not insert a second row.
func TestSaveHarnessUpserts(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)

	h := &Harness{ID: "claude", Vendor: "claude", Name: "Claude"}
	require.NoError(t, SaveHarness(db, h))
	h.Name = "Claude Renamed"
	require.NoError(t, SaveHarness(db, h))

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM harnesses WHERE id = 'claude'").Scan(&count))
	assert.Equal(t, 1, count, "save must upsert, not insert")

	var name string
	require.NoError(t, db.QueryRow("SELECT name FROM harnesses WHERE id = 'claude'").Scan(&name))
	assert.Equal(t, "Claude Renamed", name)
}

// A vendor may have several harness instances, and DefaultHarnessForVendor must
// resolve to the first of them (the scanned default).
func TestHarness_SeveralInstancesPerVendor(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)

	require.NoError(t, SaveHarness(db, &Harness{ID: "claude", Vendor: "claude", Name: "Claude"}))
	require.NoError(t, SaveHarness(db, &Harness{
		ID: "claude-abc12345", Vendor: "claude", Name: "Claude (work)",
		AcpCommand: "claude --acp --profile work",
	}))

	require.NoError(t, LoadHarnessesIntoMemoryFromDB(db))
	assert.Len(t, ListHarnessesByVendor("claude"), 2, "one vendor can have several harnesses")

	def := DefaultHarnessForVendor("claude")
	require.NotNil(t, def)
	assert.Equal(t, "claude", def.ID, "the scanned default (lowest id) is the vendor default")

	// Each instance keeps its own command.
	assert.Equal(t, "claude --acp --profile work", GetHarness("claude-abc12345").AcpCommand)
}

// An agent's AI-side fields are DERIVED from the harness it points at: the
// agent struct keeps them so its many readers did not have to change, but the
// values must come from the harness row.
func TestAgentDerivesCapabilitySnapshotFromHarness(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)
	isolateAgentGlobals(t)

	require.NoError(t, SaveHarness(db, &Harness{
		ID: "claude", Vendor: "claude", Name: "Claude",
		AcpCommand:           "claude --acp",
		Models:               []AgentModel{{ID: "sonnet", Name: "Sonnet", Default: true}},
		ThinkingEffortLevels: []string{"low", "high"},
		ACPInitialized:       true,
	}))
	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('a1', 'One', 'claude')`)
	require.NoError(t, err)

	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))

	a := GetAgent("a1")
	require.NotNil(t, a)
	assert.Equal(t, "claude", a.Backend, "the vendor comes from the harness")
	assert.Equal(t, "claude --acp", a.AcpCommand, "so does the ACP command")
	require.Len(t, a.Models, 1, "and the model list")
	assert.Equal(t, "sonnet", a.Models[0].ID)
	assert.Equal(t, []string{"low", "high"}, a.ThinkingEffortLevels)
	assert.True(t, a.ACPInitialized)
}

// Two agents on the same harness share one capability snapshot: updating the
// harness shows up on both.
func TestTwoAgentsShareOneHarnessSnapshot(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)
	isolateAgentGlobals(t)

	require.NoError(t, SaveHarness(db, &Harness{ID: "claude", Vendor: "claude", Name: "Claude"}))
	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('a1', 'One', 'claude'), ('a2', 'Two', 'claude')`)
	require.NoError(t, err)
	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))

	UpdateHarness("claude", func(h *Harness) {
		h.Models = []AgentModel{{ID: "sonnet", Name: "Sonnet"}}
	})

	assert.Len(t, GetAgent("a1").Models, 1, "the first agent sees the harness's list")
	assert.Len(t, GetAgent("a2").Models, 1, "so does the second one — one snapshot, not two copies")
}

// An agent whose harness_id points nowhere keeps whatever it already had: an
// empty snapshot is a visible state, a panic is not.
func TestAgentWithDanglingHarnessDoesNotPanic(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	resetHarnessGlobals(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('orphan', 'Orphan', 'missing')`)
	require.NoError(t, err)

	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))
	a := GetAgent("orphan")
	require.NotNil(t, a)
	assert.Empty(t, a.Models)
	assert.Empty(t, a.AcpCommand)
}

// The name rule lives here (not in the HTTP layer) because harnesses are also
// created by the scanner, the YAML agent loader, a backend switch and a
// custom-ACP agent. Every one of those must not mint a second "ACP".
func TestHarnessNameRule(t *testing.T) {
	resetHarnessGlobals(t)

	AddHarness(&Harness{ID: "h1", Vendor: CustomACPBackend, Name: "ACP"})

	assert.True(t, HarnessNameTaken("ACP", ""), "an existing name is taken")
	assert.False(t, HarnessNameTaken("ACP", "h1"), "a harness may keep its own name")
	assert.False(t, HarnessNameTaken("  ", ""), "an empty name is not a duplicate")
	assert.True(t, HarnessNameTaken("ACP", "other"),
		"only the excluded row is ignored — another id still collides")

	assert.Equal(t, "ACP 2", UniqueHarnessName("ACP", ""),
		"a collision is suffixed rather than creating a duplicate")
	assert.Equal(t, "ACP", UniqueHarnessName("ACP", "h1"),
		"a row keeping its own name is not suffixed")
	assert.Equal(t, "Other", UniqueHarnessName("Other", ""))

	// The scanner's default row goes through the same rule.
	spec := BackendSpec{ID: "claude", Backend: "claude", Name: "Claude Code"}
	AddHarness(&Harness{ID: "claude-manual", Vendor: "claude", Name: "Claude Code"})
	h := NewHarnessForSpec(spec)
	assert.Equal(t, "Claude Code 2", h.Name,
		"the scanned default must not collide with a hand-added instance")
}
