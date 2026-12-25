package agentstore_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/agentstore"
	dbmig "clawbench/internal/db"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupTestDBForAgents creates an in-memory SQLite with the agents table.
func setupTestDBForAgents(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	// Use the production DDL so the fixture cannot drift from the real schema.
	_, err = db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentSourceIndexDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentHarnessIndexDDL)
	require.NoError(t, err)

	// Save and replace global DB
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		db.Close()
	})

	return db
}

func TestLoadAgentsFromDB_Empty(t *testing.T) {
	_ = setupTestDBForAgents(t)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Empty(t, agents)
}

func TestSaveAgent_Insert(t *testing.T) {
	db := setupTestDBForAgents(t)

	// The capability snapshot (models, thinking levels) belongs to the harness
	// row the agent points at.
	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "pi", Vendor: "pi", Name: "Pi",
		Models: []model.AgentModel{
			{ID: "openai/gpt-5.5", Name: "GPT-5.5", Default: true},
			{ID: "openai/gpt-5.4", Name: "GPT-5.4"},
		},
		ThinkingEffortLevels: []string{"off", "minimal", "low", "medium", "high", "xhigh"},
	}))

	agent := &model.Agent{
		ID:             "pi",
		Name:           "Pi",
		Specialty:      "极简编程专家",
		HarnessID:      "pi",
		PreferredModel: "openai/gpt-5.5",
	}
	err := agentstore.SaveAgent(db, agent)
	require.NoError(t, err)

	// Verify it was saved
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)

	got := agents[0]
	assert.Equal(t, "pi", got.ID)
	assert.Equal(t, "Pi", got.Name)
	assert.Equal(t, "极简编程专家", got.Specialty)
	assert.Equal(t, "pi", got.HarnessID)
	assert.Equal(t, "openai/gpt-5.5", got.PreferredModel)

	// The snapshot is visible once the harness set is loaded.
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	h := model.GetHarness("pi")
	require.NotNil(t, h)
	assert.Len(t, h.Models, 2)
	assert.Equal(t, "openai/gpt-5.5", h.Models[0].ID)
	assert.True(t, h.Models[0].Default)
	assert.Len(t, h.ThinkingEffortLevels, 6)
	assert.Equal(t, "off", h.ThinkingEffortLevels[0])
}

func TestSaveAgent_Upsert(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Insert first time
	agent := &model.Agent{
		ID:      "pi",
		Name:    "Pi",
		Backend: "pi",
	}
	err := agentstore.SaveAgent(db, agent)
	require.NoError(t, err)

	// Upsert with updated name
	agent.Name = "Pi Updated"
	agent.PreferredModel = "openai/gpt-5.5"
	err = agentstore.SaveAgent(db, agent)
	require.NoError(t, err)

	// Verify only one record, with updated values
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "Pi Updated", agents[0].Name)
	assert.Equal(t, "openai/gpt-5.5", agents[0].PreferredModel)
}

func TestSaveAgent_MultipleAgents(t *testing.T) {
	db := setupTestDBForAgents(t)

	agents := []*model.Agent{
		{ID: "claude", Name: "Claude", Backend: "claude"},
		{ID: "pi", Name: "Pi", Backend: "pi"},
		{ID: "codebuddy", Name: "Codebuddy", Backend: "codebuddy"},
	}

	for _, a := range agents {
		err := agentstore.SaveAgent(db, a)
		require.NoError(t, err)
	}

	got, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Len(t, got, 3)

	// Should be sorted by ID
	assert.Equal(t, "claude", got[0].ID)
	assert.Equal(t, "codebuddy", got[1].ID)
	assert.Equal(t, "pi", got[2].ID)
}

func TestDeleteAgent(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Insert two agents
	err := agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"})
	require.NoError(t, err)
	err = agentstore.SaveAgent(db, &model.Agent{ID: "claude", Name: "Claude", Backend: "claude"})
	require.NoError(t, err)

	// Delete one
	err = agentstore.DeleteAgent("pi")
	require.NoError(t, err)

	// Verify only claude remains
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "claude", agents[0].ID)
}

func TestDeleteAgent_NotFound(t *testing.T) {
	_ = setupTestDBForAgents(t)

	// Deleting non-existent agent should not error
	err := agentstore.DeleteAgent("nonexistent")
	assert.NoError(t, err)
}

func TestPatchAgent(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Insert an agent
	err := agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"})
	require.NoError(t, err)

	// Patch preferred model and thinking
	err = agentstore.PatchAgent("pi", "openai/gpt-5.5", "high")
	require.NoError(t, err)

	// Verify
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "openai/gpt-5.5", agents[0].PreferredModel)
	assert.Equal(t, "high", agents[0].PreferredThinkingEffort)
}

func TestPatchAgent_ClearPreferences(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Insert an agent with preferences
	agent := &model.Agent{
		ID:                      "pi",
		Name:                    "Pi",
		Backend:                 "pi",
		PreferredModel:          "openai/gpt-5.5",
		PreferredThinkingEffort: "high",
	}
	err := agentstore.SaveAgent(db, agent)
	require.NoError(t, err)

	// Patch to clear preferences
	err = agentstore.PatchAgent("pi", "", "")
	require.NoError(t, err)

	// Verify preferences are cleared
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "", agents[0].PreferredModel)
	assert.Equal(t, "", agents[0].PreferredThinkingEffort)
}

func TestPatchAgent_NotFound(t *testing.T) {
	_ = setupTestDBForAgents(t)

	// Patching non-existent agent should not error (no rows affected)
	err := agentstore.PatchAgent("nonexistent", "model", "high")
	assert.NoError(t, err)
}

func TestLoadAgentsFromDB_ModelsJSON(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Models are the harness's snapshot; the agent reaches them through its
	// harness_id once both sets are in memory.
	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "pi", Vendor: "pi", Name: "Pi",
		Models: []model.AgentModel{
			{ID: "minimax/MiniMax-M2.7", Name: "MiniMax-M2.7", Default: true},
			{ID: "openai/gpt-5.5", Name: "GPT-5.5"},
		},
	}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", HarnessID: "pi"}))

	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	h := model.GetHarness("pi")
	require.NotNil(t, h)
	require.Len(t, h.Models, 2)
	assert.Equal(t, "minimax/MiniMax-M2.7", h.Models[0].ID)
	assert.True(t, h.Models[0].Default)
	assert.Equal(t, "openai/gpt-5.5", h.Models[1].ID)
	assert.False(t, h.Models[1].Default)
}

func TestLoadAgentsFromDB_ThinkingEffortLevelsJSON(t *testing.T) {
	db := setupTestDBForAgents(t)

	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "pi", Vendor: "pi", Name: "Pi",
		ThinkingEffortLevels: []string{"off", "minimal", "low", "medium", "high", "xhigh"},
	}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", HarnessID: "pi"}))

	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	h := model.GetHarness("pi")
	require.NotNil(t, h)
	assert.Equal(t, []string{"off", "minimal", "low", "medium", "high", "xhigh"}, h.ThinkingEffortLevels)
}

func TestLoadAgentsFromDB_EmptyModelsAndLevels(t *testing.T) {
	db := setupTestDBForAgents(t)

	agent := &model.Agent{
		ID:   "pi",
		Name: "Pi",
		// Models and ThinkingEffortLevels are nil/empty (and belong to the
		// harness anyway)
	}
	err := agentstore.SaveAgent(db, agent)
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Empty(t, agents[0].Models)
	assert.Empty(t, agents[0].ThinkingEffortLevels)
}

// Verify that the DDL in setupTestDBForAgents matches the production DDL in database.go.
// This test ensures we don't drift between test and production schemas.
func TestAgentSchemaMatchesProduction(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Check agents table columns
	expectedColumns := map[string]bool{
		"id": true, "name": true, "specialty": true,
		// The AI harness this agent runs on (harnesses.id). Every AI-side fact
		// (vendor, acp_command, models, capability bits) lives on that row now.
		"harness_id":      true,
		"thinking_effort": true,
		"preferred_mode":  true, "preferred_model": true, "preferred_thinking_effort": true,
		// Per-model picks among the agent's own config options (issue #746).
		"preferred_config_options": true,
		"custom_system_prompt":     true, "avatar": true,
		"avatar_style": true, "avatar_seed": true,
		"sort_order":   true,
		"auto_approve": true, "disabled": true,
		"project_id": true,
		// Model-provider binding (NULL = use the CLI's own configuration).
		"provider_id": true,
		// Per-agent MCP enablement policy (JSON). The definitions live in
		// config.yaml, not here — see model.MCPServerPolicy.
		"mcp_servers": true,
		// Per-agent tool grant (JSON) for the built-in backend. Only that
		// backend reads it; an external CLI's tools live in its own process.
		"tool_policy": true,
		// Per-agent skill checklist (JSON arrays of canonical names): the names
		// explicitly ticked (skill_allow) and explicitly unticked
		// (skill_unpicked). A name in neither follows the source default.
		"skill_allow":    true,
		"skill_unpicked": true,
		// Per-agent knowledge-base checklist (collection ids).
		"kb_collections": true,
		// Per-agent opt-out of project context files (AGENTS.md / CLAUDE.md).
		// Built-in backend only: an external CLI discovers those itself.
		"skip_project_context": true,
		// Installed app that materialized this agent (empty = ordinary agent).
		"source_app": true,
		"source_key": true,
		// 1 = the user changed the three tool grants; app sync must not
		// overwrite them.
		"tool_policy_custom": true,
		"created_at":         true, "updated_at": true,
	}

	rows, err := db.Query("SELECT name FROM pragma_table_info('agents')")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	foundColumns := make(map[string]bool)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		foundColumns[name] = true
	}
	require.NoError(t, rows.Err())

	for col := range expectedColumns {
		assert.True(t, foundColumns[col], "missing column in agents table: %s", col)
	}
	for col := range foundColumns {
		assert.True(t, expectedColumns[col], "unexpected column in agents table: %s", col)
	}
}

// Verify indexes exist
func TestAgentIndexes(t *testing.T) {
	db := setupTestDBForAgents(t)

	expectedIndexes := map[string]bool{
		"idx_agents_harness": true,
		"idx_agents_sort":    true,
		"idx_agents_source":  true,
	}

	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='index' AND name LIKE 'idx_agent%'")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	foundIndexes := make(map[string]bool)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		foundIndexes[name] = true
	}
	require.NoError(t, rows.Err())

	for idx := range expectedIndexes {
		assert.True(t, foundIndexes[idx], "missing index: %s", idx)
	}
}

// Verify models JSON round-trip with special characters
func TestSaveAgent_ModelsWithSpecialChars(t *testing.T) {
	db := setupTestDBForAgents(t)

	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "pi", Vendor: "pi", Name: "Pi",
		Models: []model.AgentModel{
			{ID: "anthropic/claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Default: true},
		},
	}))

	agent := &model.Agent{
		ID:                 "pi",
		Name:               "Pi",
		HarnessID:          "pi",
		CustomSystemPrompt: "You are a helpful assistant.\nWith newlines and \"quotes\".",
	}
	err := agentstore.SaveAgent(db, agent)
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Contains(t, agents[0].CustomSystemPrompt, "newlines and \"quotes\"")
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	h := model.GetHarness("pi")
	require.NotNil(t, h)
	require.Len(t, h.Models, 1)
	assert.Equal(t, "anthropic/claude-sonnet-4-6", h.Models[0].ID)
	assert.Equal(t, "Claude Sonnet 4.6", h.Models[0].Name)
}

// The transport column is retired: the value is derived from the command at
// load time. A caller that still sets it must not create a second source of
// truth that survives a round trip.
func TestSaveAgent_TransportIsDerivedNotPersisted(t *testing.T) {
	db := setupTestDBForAgents(t)

	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "kimi", Vendor: "kimi", Name: "Kimi", AcpCommand: "kimi --acp",
	}))
	require.NoError(t, model.SaveHarness(db, &model.Harness{ID: "pi", Vendor: "pi", Name: "Pi"}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "kimi", Name: "Kimi", HarnessID: "kimi",
	}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", HarnessID: "pi",
	}))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	byID := make(map[string]*model.Agent, len(agents))
	for _, a := range agents {
		byID[a.ID] = a
	}
	require.Contains(t, byID, "kimi")
	assert.Equal(t, "", byID["kimi"].Transport, "the retired column must not be echoed back")

	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	assert.Equal(t, model.TransportACPStdio, model.GetAgent("kimi").DeriveTransport())
	assert.Equal(t, "", model.GetAgent("pi").DeriveTransport())
}

func TestSaveAgent_AutoApproveRoundTrip(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Default is off when the field is not set
	agent := &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}
	require.NoError(t, agentstore.SaveAgent(db, agent))
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.False(t, agents[0].AutoApprove, "auto_approve should default to off")

	// Enable auto-approve and save again (upsert)
	agent.AutoApprove = true
	require.NoError(t, agentstore.SaveAgent(db, agent))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].AutoApprove, "auto_approve should be true after upsert")

	// Disable and persist
	agent.AutoApprove = false
	require.NoError(t, agentstore.SaveAgent(db, agent))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.False(t, agents[0].AutoApprove)
}

func TestPatchAgentFields_AutoApprove(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	enabled := true
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{AutoApprove: &enabled}))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].AutoApprove)

	disabled := false
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{AutoApprove: &disabled}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.False(t, agents[0].AutoApprove)
}

func TestPatchAgentFields_AutoApprovePartialPatch(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Specialty: "old", Backend: "pi"}))

	// Patching auto_approve alone must not disturb other fields
	enabled := true
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{AutoApprove: &enabled}))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].AutoApprove)
	assert.Equal(t, "Pi", agents[0].Name)
	assert.Equal(t, "old", agents[0].Specialty)
}

// Helper to verify JSON serialization of models
func TestAgentModelsJSON_Serialization(t *testing.T) {
	models := []model.AgentModel{
		{ID: "gpt-5.5", Name: "GPT-5.5", Default: true},
		{ID: "gpt-5.4", Name: "GPT-5.4", Default: false},
	}

	data, err := json.Marshal(models)
	require.NoError(t, err)

	var got []model.AgentModel
	err = json.Unmarshal(data, &got)
	require.NoError(t, err)
	assert.Equal(t, models, got)
}

// ── PatchAgentFields tests ──

func TestPatchAgentFields_Name(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	name := "Pi Updated"
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Name: &name})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "Pi Updated", agents[0].Name)
}

func TestPatchAgentFields_Specialty(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	specialty := "极简编程"
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Specialty: &specialty})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "极简编程", agents[0].Specialty)
}

func TestPatchAgentFields_CustomSystemPrompt(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	custom := "You are a helpful math tutor."
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{CustomSystemPrompt: &custom})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	// LoadAgentsFromDB is a raw read: only the user's text is stored.
	assert.Equal(t, custom, agents[0].CustomSystemPrompt)
	assert.Empty(t, agents[0].RuntimeSystemPrompt, "the composed prompt is never persisted")

	// Composition happens when agents are loaded into memory, using the current
	// shared prompt — so a change to the built-in prompt always takes effect.
	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	commonPrompt := model.BuildCommonPrompt()
	require.NotEmpty(t, commonPrompt)
	assert.Equal(t, commonPrompt+"\n\n"+model.BuildACPAskToolGuard()+"\n\n"+custom, model.Agents["pi"].RuntimeSystemPrompt)
}

func TestPatchAgentFields_SortOrder(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	order := 5
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{SortOrder: &order})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, 5, agents[0].SortOrder)
}

// TestReorderAgents pins the drag-order write: each id's sort_order becomes its
// index, an id that matches no row is ignored, and a row absent from ids keeps
// its previous sort_order.
func TestReorderAgents(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "a", Name: "A", Backend: "x"}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "b", Name: "B", Backend: "x"}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "c", Name: "C", Backend: "x"}))
	// Give c a non-zero order so we can prove an unlisted row is left alone.
	order := 9
	require.NoError(t, agentstore.PatchAgentFields("c", agentstore.AgentPatch{SortOrder: &order}))

	require.NoError(t, agentstore.ReorderAgents([]string{"b", "ghost", "a"}))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	byID := map[string]*model.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	assert.Equal(t, 0, byID["b"].SortOrder, "first id becomes 0")
	// sort_order is the raw index in ids (same convention as crudHelpers.reorder):
	// an unknown id at index 1 is a no-op but still consumes that index, leaving
	// a harmless gap that never changes the visible relative order.
	assert.Equal(t, 2, byID["a"].SortOrder, "third id becomes 2")
	assert.Equal(t, 9, byID["c"].SortOrder, "a row absent from ids keeps its order")
}

// TestReorderAgents_Empty is a no-op: the handler short-circuits, but the
// service must also tolerate an empty slice without opening a write txn.
func TestReorderAgents_Empty(t *testing.T) {
	_ = setupTestDBForAgents(t)
	assert.NoError(t, agentstore.ReorderAgents(nil))
}

func TestPatchAgentFields_Avatar(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	svg := `<svg viewBox="0 0 2 2"><rect width="2" height="2" fill="#123"/></svg>`
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Avatar: &svg})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, svg, agents[0].Avatar)

	// Empty string clears the avatar back to the built-in icon.
	empty := ""
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Avatar: &empty}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Empty(t, agents[0].Avatar)
}

func TestPatchAgentFields_PartialPatch(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Specialty: "old", Backend: "pi"}))

	// Only patch name, verify other fields unchanged
	name := "Pi New"
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Name: &name})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "Pi New", agents[0].Name)
	assert.Equal(t, "old", agents[0].Specialty) // unchanged
}

func TestPatchAgentFields_NilFieldsSkipped(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	// Empty patch — should be a no-op
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{})
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "Pi", agents[0].Name)
}

// ── Agent name uniqueness (decision #50) ──

// Saving a new agent whose name collides with an existing *different* id must
// be rejected — otherwise the roster shows two indistinguishable entries.
func TestSaveAgent_RejectsNameTakenByOtherID(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	err := agentstore.SaveAgent(db, &model.Agent{ID: "claude", Name: "Pi", Backend: "claude"})
	require.Error(t, err)
	assert.ErrorIs(t, err, agentstore.ErrAgentNameTaken)

	// The colliding row must not have been inserted.
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "pi", agents[0].ID)
}

// An agent name equal to the configured group-chat user nickname is rejected in
// both the create and rename paths: the nickname is a routing target, so an
// agent sharing it would shadow the human.
func TestAgentName_RejectsUserNickname(t *testing.T) {
	db := setupTestDBForAgents(t)
	orig := model.UserNickname
	t.Cleanup(func() { model.UserNickname = orig })
	model.UserNickname = "老板"

	// Create path.
	err := agentstore.SaveAgent(db, &model.Agent{ID: "claude", Name: "老板", Backend: "claude"})
	require.Error(t, err)
	assert.ErrorIs(t, err, agentstore.ErrAgentNameReserved)
	assert.False(t, agentstore.IsUserNickname(""), "an empty name never collides")
	assert.True(t, agentstore.IsUserNickname("老板"))

	// Rename path: seed a normal agent, then try to rename it onto the nickname.
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))
	name := "老板"
	err = agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Name: &name})
	require.Error(t, err)
	assert.ErrorIs(t, err, agentstore.ErrAgentNameReserved)

	// The reserved name is released once the nickname changes.
	model.UserNickname = "Boss"
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Name: &name}))
}

// Re-saving the same agent (same id) with the same name is the built-in backend
// re-registration path (SaveAgent is an ON CONFLICT(id) upsert called
// repeatedly). It must never self-reject.
func TestSaveAgent_AllowsSameNameSameID(t *testing.T) {
	db := setupTestDBForAgents(t)
	agent := &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}
	require.NoError(t, agentstore.SaveAgent(db, agent))

	// Idempotent re-save with an unchanged name.
	require.NoError(t, agentstore.SaveAgent(db, agent))

	// Renaming to another unused name is also fine.
	agent.Name = "Pi Renamed"
	require.NoError(t, agentstore.SaveAgent(db, agent))
}

// Renaming an agent onto another agent's name must be rejected.
func TestPatchAgentFields_RejectsRenameCollision(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "claude", Name: "Claude", Backend: "claude"}))

	name := "Claude"
	err := agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Name: &name})
	require.Error(t, err)
	assert.ErrorIs(t, err, agentstore.ErrAgentNameTaken)

	// The original name is untouched.
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 2)
	for _, a := range agents {
		if a.ID == "pi" {
			assert.Equal(t, "Pi", a.Name, "a rejected rename must not persist")
		}
	}

	// Renaming to the agent's own current name is a no-op, not a collision.
	own := "Pi"
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Name: &own}))
}

// DuplicateAgent pre-fills "<source name> (copy)"; copying the same source
// twice collides on that name and must be rejected (it flows through SaveAgent).
func TestDuplicateAgent_RejectsExistingName(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	_, err := agentstore.DuplicateAgent("pi", "Pi (copy)")
	require.NoError(t, err)

	// A second copy with the identical name collides with the first.
	_, err = agentstore.DuplicateAgent("pi", "Pi (copy)")
	require.Error(t, err)
	assert.ErrorIs(t, err, agentstore.ErrAgentNameTaken)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Len(t, agents, 2, "the rejected copy must not be inserted")
}

// AgentNameTaken ignores the excluded id and reports only *other* agents.
func TestAgentNameTaken(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	assert.True(t, agentstore.AgentNameTaken("Pi", "claude"), "another id owns the name")
	assert.False(t, agentstore.AgentNameTaken("Pi", "pi"), "the excluded id does not count")
	assert.False(t, agentstore.AgentNameTaken("Nonexistent", "pi"))
	assert.False(t, agentstore.AgentNameTaken("", "pi"), "an empty name is never taken")
}

// ── Prompt storage tests ──

// The composed prompt is never persisted; only the user's own text is durable.
func TestSaveAgent_DoesNotPersistComposedPrompt(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi",
		CustomSystemPrompt: "my own instructions",
	}))

	// The legacy column is gone entirely.
	var columns int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='system_prompt'",
	).Scan(&columns))
	assert.Zero(t, columns, "the composed-prompt column must not exist")

	// Only the user's text is stored.
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "my own instructions", agents[0].CustomSystemPrompt)
}

// Loading composes the runtime prompt from the *current* shared prompt, so a
// change to the built-in prompt always takes effect. This is the regression the
// dropped column used to cause.
func TestLoadAgentsIntoMemory_ComposesFromCurrentSharedPrompt(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi",
		CustomSystemPrompt: "my own instructions",
	}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	commonPrompt := model.BuildCommonPrompt()
	require.NotEmpty(t, commonPrompt)
	assert.Equal(t, commonPrompt+"\n\n"+model.BuildACPAskToolGuard()+"\n\nmy own instructions", model.Agents["pi"].RuntimeSystemPrompt)

	// The shared prompt appears exactly once — no frozen copy can be appended.
	assert.Equal(t, 1, strings.Count(model.Agents["pi"].RuntimeSystemPrompt, commonPrompt))
}

// With no custom text the runtime prompt is exactly the shared prompt.
func TestLoadAgentsIntoMemory_NoCustomPrompt(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	assert.Equal(t, model.BuildCommonPrompt()+"\n\n"+model.BuildACPAskToolGuard(), model.Agents["pi"].RuntimeSystemPrompt)
}

func TestDuplicateAgent_NotFound(t *testing.T) {
	_ = setupTestDBForAgents(t)

	_, err := agentstore.DuplicateAgent("nonexistent", "Copy")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestDuplicateAgent_Success(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Insert source agent with all fields
	agent := &model.Agent{
		ID:                      "pi",
		Name:                    "Pi",
		Specialty:               "极简编程专家",
		HarnessID:               "pi",
		ThinkingEffort:          "medium",
		ThinkingEffortLevels:    []string{"off", "low", "medium", "high"},
		PreferredMode:           "code",
		PreferredModel:          "openai/gpt-5.5",
		PreferredThinkingEffort: "high",
		CustomSystemPrompt:      "You are helpful.",
		Transport:               "acp-stdio",
		AcpCommand:              "pi --acp",
		AutoApprove:             true,
		Models: []model.AgentModel{
			{ID: "openai/gpt-5.5", Name: "GPT-5.5", Default: true},
		},
	}
	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "pi", Vendor: "pi", Name: "Pi", AcpCommand: "pi --acp",
		Models: []model.AgentModel{{ID: "openai/gpt-5.5", Name: "GPT-5.5", Default: true}},
	}))
	agent.HarnessID = "pi"
	require.NoError(t, agentstore.SaveAgent(db, agent))

	// Load into memory so DuplicateAgent can find the source
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	agentstore.LoadAgentsIntoMemory()

	// Duplicate
	clone, err := agentstore.DuplicateAgent("pi", "Pi Copy")
	require.NoError(t, err)
	assert.Regexp(t, `^pi-[0-9a-f]{8}$`, clone.ID, "copy id is <vendor>-<8 hex>")
	assert.Equal(t, "Pi Copy", clone.Name)
	assert.Equal(t, "pi", clone.HarnessID, "a copy runs on the same harness as the original")
	assert.True(t, clone.AutoApprove, "auto_approve should be copied to the clone")

	// Verify both agents in DB
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Len(t, agents, 2)
}

// Duplicating a copy must not compound the ID suffix. The old scheme built the
// new ID from the source's ID verbatim ("<sourceID>-copy-<ts>"), so copying a
// copy produced pi-copy-T1-copy-T2-copy-T3… — growing ~19 chars per generation
// until it blew past the 128-char limit the API enforces on agent IDs. Deriving
// the base from the backend instead keeps every generation flat.
func TestDuplicateAgent_DoesNotCompoundSuffix(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "codebuddy", Vendor: "codebuddy", Name: "Codebuddy",
	}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "codebuddy", Name: "Codebuddy", HarnessID: "codebuddy",
	}))
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	// Three generations of copies. DuplicateAgent persists to DB but does not
	// publish to the in-memory map (the handler does), so reload between
	// generations to make each copy a valid source for the next.
	current := "codebuddy"
	for i := range 3 {
		// Names must be unique: agent names are globally unique (decision #50),
		// and this test is about ID compounding, not name reuse.
		clone, err := agentstore.DuplicateAgent(current, fmt.Sprintf("Copy %d", i))
		require.NoError(t, err)
		assert.Regexp(t, `^codebuddy-[0-9a-f]{8}$`, clone.ID,
			"generation %d must stay flat, got %q", i+1, clone.ID)
		assert.NotContains(t, clone.ID, "-copy-",
			"generation %d must not carry a copy marker", i+1)
		current = clone.ID
		require.NoError(t, agentstore.LoadAgentsIntoMemory())
	}
}

// Two copies of the same source must get distinct IDs even when minted in the
// same instant. SaveAgent upserts with ON CONFLICT(id) DO UPDATE, so an
// identical ID would silently overwrite the first copy instead of creating a
// second one. A random suffix makes same-millisecond collisions impossible.
func TestDuplicateAgent_DistinctIDsWhenRapid(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi",
	}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	seen := map[string]bool{}
	for i := range 5 {
		// Unique names per copy: names are globally unique (decision #50), and
		// this test targets ID collisions, not the name check.
		clone, err := agentstore.DuplicateAgent("pi", fmt.Sprintf("Copy %d", i))
		require.NoError(t, err)
		require.False(t, seen[clone.ID], "duplicate copy id %q", clone.ID)
		seen[clone.ID] = true
	}
	// 1 source + 5 copies.
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Len(t, agents, 6)
}

func TestLoadAgentsIntoMemory(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Insert agents
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "test-1", Name: "Test 1", Backend: "pi"}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "test-2", Name: "Test 2", Backend: "pi"}))

	// Load into memory
	agentstore.LoadAgentsIntoMemory()

	// Verify they're in model.Agents
	assert.Contains(t, model.Agents, "test-1")
	assert.Contains(t, model.Agents, "test-2")
}

// End-to-end: a database created by the old scheme (composed prompt stored in
// system_prompt, and copied into custom_system_prompt) is migrated so that the
// shared prompt is injected exactly once and always from the current template.
// This is the regression the whole change exists to prevent.
func TestLegacyPromptMigration_EndToEnd(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Recreate the legacy shape: the column exists and holds the composed
	// prompt, duplicated into custom_system_prompt by the old migration.
	_, err := db.Exec("ALTER TABLE agents ADD COLUMN system_prompt TEXT NOT NULL DEFAULT ''")
	require.NoError(t, err)
	oldCommon := "## User Interaction (Highest Priority)\n\nOLD XML FORMAT\n<multi-select>false</multi-select>"
	_, err = db.Exec(
		`INSERT INTO agents (id, name, harness_id, system_prompt, custom_system_prompt) VALUES (?, ?, ?, ?, ?)`,
		"pi", "Pi", "pi", oldCommon, oldCommon,
	)
	require.NoError(t, err)

	require.NoError(t, dbmig.MigrateLegacyAgentPrompts())
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	// The legacy column is gone.
	var columns int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='system_prompt'",
	).Scan(&columns))
	assert.Zero(t, columns)

	// The stale copy is gone and the current shared prompt is used exactly once.
	got := model.Agents["pi"].RuntimeSystemPrompt
	assert.Equal(t, 1, strings.Count(got, "## User Interaction (Highest Priority)"),
		"the shared prompt must appear exactly once")
	assert.Contains(t, got, "ONE fenced code block whose language is", "the current shared prompt must be used")
	assert.NotContains(t, got, "OLD XML FORMAT", "the stale copy must be gone")

	// Idempotent: running again changes nothing.
	require.NoError(t, dbmig.MigrateLegacyAgentPrompts())
	var columnsAfter int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name='system_prompt'",
	).Scan(&columnsAfter))
	assert.Zero(t, columnsAfter)
}

// A duplicated agent goes straight into the live Agents map, so its runtime
// prompt must be composed immediately — nothing recomposes it until the next
// reload. Left empty, the clone would run with no system prompt at all.
func TestDuplicateAgent_ComposesRuntimePrompt(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi", CustomSystemPrompt: "be terse",
	}))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	clone, err := agentstore.DuplicateAgent("pi", "Pi Copy")
	require.NoError(t, err)

	commonPrompt := model.BuildCommonPrompt()
	require.NotEmpty(t, commonPrompt)
	assert.Equal(t, commonPrompt+"\n\n"+model.BuildACPAskToolGuard()+"\n\nbe terse", clone.RuntimeSystemPrompt)
}

// Prompts configured under the old scheme are discarded, not guessed at: the
// stored text cannot be reliably split back into "shared prefix" and "what the
// user wrote" (recognizing old prefix versions is exactly what the previous
// migration got wrong). This test pins that decision so it stays deliberate.
func TestLegacyPromptMigration_DiscardsOldSchemePrompts(t *testing.T) {
	db := setupTestDBForAgents(t)

	// A row whose legacy column holds text that is NOT our shared prompt — the
	// shape a YAML-authored prompt produced. It is still discarded, because the
	// migration cannot tell it apart from a stale composed prompt.
	_, err := db.Exec("ALTER TABLE agents ADD COLUMN system_prompt TEXT NOT NULL DEFAULT ''")
	require.NoError(t, err)
	raw := "Always answer in French and never use bullet points."
	_, err = db.Exec(
		`INSERT INTO agents (id, name, harness_id, system_prompt, custom_system_prompt) VALUES (?, ?, ?, ?, ?)`,
		"pi", "Pi", "pi", raw, raw,
	)
	require.NoError(t, err)

	require.NoError(t, dbmig.MigrateLegacyAgentPrompts())

	var custom string
	require.NoError(t, db.QueryRow(
		"SELECT custom_system_prompt FROM agents WHERE id='pi'",
	).Scan(&custom))
	assert.Empty(t, custom, "old-scheme prompts are discarded rather than guessed at")

	// A prompt set after the migration is untouched.
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi2", Name: "Pi2", Backend: "pi", CustomSystemPrompt: "keep me",
	}))
	require.NoError(t, dbmig.MigrateLegacyAgentPrompts())
	require.NoError(t, db.QueryRow(
		"SELECT custom_system_prompt FROM agents WHERE id='pi2'",
	).Scan(&custom))
	assert.Equal(t, "keep me", custom)
}

// A database created by the old scheme carries six dead ACP state columns that
// no code reads or writes any more. The migration must drop all six while
// leaving the live schema (including the acp_available_* columns that replaced
// them) untouched, and must be safe to run repeatedly.
func TestLegacyAgentCapabilityColumnMigration(t *testing.T) {
	db := setupTestDBForAgents(t)

	// Recreate the legacy shape: the six dead columns exist and hold data.
	legacyCols := []string{
		"acp_mode_state", "acp_commands", "acp_thinking_state",
		"acp_model_list_state", "acp_plan_state", "acp_cached_usage_state",
	}
	for _, col := range legacyCols {
		_, err := db.Exec("ALTER TABLE agents ADD COLUMN " + col + " TEXT NOT NULL DEFAULT ''")
		require.NoError(t, err)
	}
	_, err := db.Exec(
		`INSERT INTO agents (id, name, harness_id, acp_mode_state, acp_commands,
			acp_thinking_state, acp_model_list_state, acp_plan_state, acp_cached_usage_state)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"claude", "Claude", "claude",
		`{"currentModeId":"bypassPermissions"}`, `[{"name":"skill"}]`,
		`{"currentId":"default"}`, `{"currentModelId":"sonnet"}`,
		`{"plan":1}`, `{"used":73045,"size":1000000}`,
	)
	require.NoError(t, err)

	require.NoError(t, dbmig.MigrateLegacyAgentCapabilityColumns())

	// All six dead columns are gone.
	for _, col := range legacyCols {
		var exists int
		require.NoError(t, db.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name=?", col,
		).Scan(&exists))
		assert.Zero(t, exists, "legacy column %s must be dropped", col)
	}

	// The agent-side columns survive and the row is intact. (The ACP capability
	// columns moved to the harnesses table in the harness split.)
	for _, col := range []string{"custom_system_prompt", "harness_id"} {
		var exists int
		require.NoError(t, db.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name=?", col,
		).Scan(&exists))
		assert.Equal(t, 1, exists, "live column %s must survive", col)
	}
	var name string
	require.NoError(t, db.QueryRow("SELECT name FROM agents WHERE id='claude'").Scan(&name))
	assert.Equal(t, "Claude", name)

	// Idempotent: running again on an already-migrated database is a no-op.
	require.NoError(t, dbmig.MigrateLegacyAgentCapabilityColumns())
	for _, col := range legacyCols {
		var exists int
		require.NoError(t, db.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name=?", col,
		).Scan(&exists))
		assert.Zero(t, exists, "legacy column %s must stay dropped", col)
	}
}

// ── disabled flag: persistence round-trips ──

func TestSaveAgent_DisabledRoundTrip(t *testing.T) {
	db := setupTestDBForAgents(t)

	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi", Disabled: true,
	}))
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].Disabled)

	// Upsert back to enabled (this is the path refresh-models takes; if the
	// column were missing from SaveAgent's upsert it would silently stay 1).
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi", Disabled: false,
	}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.False(t, agents[0].Disabled)
}

func TestPatchAgentFields_Disabled(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	on := true
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Disabled: &on}))
	var disabled int
	require.NoError(t, db.QueryRow("SELECT disabled FROM agents WHERE id='pi'").Scan(&disabled))
	assert.Equal(t, 1, disabled)

	off := false
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{Disabled: &off}))
	require.NoError(t, db.QueryRow("SELECT disabled FROM agents WHERE id='pi'").Scan(&disabled))
	assert.Equal(t, 0, disabled)
}

// ── GetAgentUsage: the deletion guard's source of truth ──

func setupUsageSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY, project_id INTEGER NOT NULL DEFAULT 0,
			backend TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '', session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '', archived INTEGER NOT NULL DEFAULT 0,
			removed INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT, project_id INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL DEFAULT '', cron_expr TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '', prompt TEXT NOT NULL DEFAULT '',
			app_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active'
		);
	`)
	require.NoError(t, err)
}

func insertUsageSession(t *testing.T, db *sql.DB, id, agentID, sessionType string, archived int) {
	t.Helper()
	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, agent_id, session_type, archived) VALUES (?, ?, ?, ?)`,
		id, agentID, sessionType, archived,
	)
	require.NoError(t, err)
}

func TestGetAgentUsage_CountsChatsGroupsAndTasks(t *testing.T) {
	db := setupTestDBForAgents(t)
	setupUsageSchema(t, db)

	// 1:1 chats — archived included.
	insertUsageSession(t, db, "c1", "a", "chat", 0)
	insertUsageSession(t, db, "c2", "a", "chat", 1) // archived still counts
	// A group's TIMELINE row names only the host; it must NOT be counted by
	// matching its agent_id (that would double-count the host and, worse, make
	// a plain member's group invisible).
	insertUsageSession(t, db, "g1", "a", "group", 0)
	// Excluded: a task-execution session.
	insertUsageSession(t, db, "s1", "a", "scheduled", 0)
	// Excluded: another agent's rows.
	insertUsageSession(t, db, "c9", "b", "chat", 0)

	_, err := db.Exec(`INSERT INTO scheduled_tasks (agent_id) VALUES ('a'), ('a'), ('b')`)
	require.NoError(t, err)

	// Active group memberships (each is one group chat the agent is in);
	// an archived (left) membership does not count.
	insertUsageSession(t, db, "m1", "a", "group_member", 0)
	insertUsageSession(t, db, "m2", "a", "group_member", 1)

	u, err := agentstore.GetAgentUsage("a")
	require.NoError(t, err)
	// Sessions = 2 chats + 1 active group membership. The 'group' timeline row
	// is deliberately NOT added again.
	assert.Equal(t, 3, u.Sessions, "2 chats + 1 active group membership")
	assert.Equal(t, 2, u.Tasks)
	assert.Equal(t, 1, u.Memberships, "only the active member row")
	assert.Equal(t, 5, u.Total(), "Total = Sessions + Tasks (Memberships is a subset of Sessions)")
}

// A plain (non-host) group member has no 'chat' row and is not named by any
// 'group' row's agent_id — only its group_member row references it. It must
// still be counted as a session, otherwise a member-only agent shows 0.
func TestGetAgentUsage_PlainGroupMemberCountsAsSession(t *testing.T) {
	db := setupTestDBForAgents(t)
	setupUsageSchema(t, db)

	// The group row belongs to the host ("host"), not to "member".
	insertUsageSession(t, db, "grp", "host", "group", 0)
	// "member" only exists as a group_member row.
	insertUsageSession(t, db, "gm", "member", "group_member", 0)

	u, err := agentstore.GetAgentUsage("member")
	require.NoError(t, err)
	assert.Equal(t, 1, u.Sessions, "a plain group member must count the group as a session")
	assert.Equal(t, 1, u.Memberships)
	assert.Equal(t, 1, u.Total())
}

// A delegation member's conversation is hidden the same way. An agent used only
// there must not look unused, or deleting it would skip the takeover.
func TestGetAgentUsage_DelegateMemberCountsAsSession(t *testing.T) {
	db := setupTestDBForAgents(t)
	setupUsageSchema(t, db)
	insertUsageSession(t, db, "lead", "other", "chat", 0)
	insertUsageSession(t, db, "dm", "member", "delegate_member", 0)

	u, err := agentstore.GetAgentUsage("member")
	require.NoError(t, err)
	assert.Equal(t, agentstore.AgentUsageCounts{Sessions: 1, Memberships: 1}, u)
	all, err := agentstore.GetAllAgentUsage()
	require.NoError(t, err)
	assert.Equal(t, u, all["member"])
}

func TestGetAgentUsage_Empty(t *testing.T) {
	db := setupTestDBForAgents(t)
	setupUsageSchema(t, db)

	u, err := agentstore.GetAgentUsage("ghost")
	require.NoError(t, err)
	assert.Zero(t, u.Total())
}

func TestGetAllAgentUsage_GroupsByAgent(t *testing.T) {
	db := setupTestDBForAgents(t)
	setupUsageSchema(t, db)

	insertUsageSession(t, db, "a1", "a", "chat", 0)
	insertUsageSession(t, db, "a2", "a", "group", 0) // host row → not counted directly
	insertUsageSession(t, db, "b1", "b", "chat", 1)
	insertUsageSession(t, db, "am", "a", "group_member", 0)
	insertUsageSession(t, db, "am2", "a", "group_member", 1) // archived → not counted
	insertUsageSession(t, db, "as", "a", "scheduled", 0)     // excluded
	// "member" has only a group_member row.
	insertUsageSession(t, db, "mm", "member", "group_member", 0)
	_, err := db.Exec(`INSERT INTO scheduled_tasks (agent_id) VALUES ('a'), ('b')`)
	require.NoError(t, err)

	m, err := agentstore.GetAllAgentUsage()
	require.NoError(t, err)
	assert.Equal(t, 2, m["a"].Sessions, "1 chat + 1 active group membership")
	assert.Equal(t, 1, m["b"].Sessions)
	assert.Equal(t, 1, m["member"].Sessions, "member-only group must count")
	assert.Equal(t, 1, m["a"].Tasks)
	assert.Equal(t, 1, m["b"].Tasks)
	assert.Equal(t, 1, m["a"].Memberships)
	assert.Equal(t, 0, m["b"].Memberships)
	assert.Equal(t, 1, m["member"].Memberships)
	// An agent with no rows is simply absent (callers treat missing as zero).
	_, ok := m["ghost"]
	assert.False(t, ok)
}

// --- custom ACP agent (issue #557) ---

// CreateCustomACPAgent must produce a runnable ACP agent: custom backend id,
// acp-stdio transport, the command persisted verbatim, and no CLI capability.
func TestCreateCustomACPAgent_PersistsRunnableAgent(t *testing.T) {
	db := setupTestDBForAgents(t)

	agent, err := agentstore.CreateCustomACPAgent("My Tool", "  my-tool acp --stdio  ")
	require.NoError(t, err)

	require.NotEmpty(t, agent.ID)
	assert.Equal(t, "My Tool", agent.Name)
	// The vendor is custom-acp on the harness row the agent points at (a custom
	// agent must not borrow a registered vendor id).
	h := model.GetHarness(agent.HarnessID)
	require.NotNil(t, h)
	assert.Equal(t, model.CustomACPBackend, h.Vendor)
	assert.Equal(t, "my-tool acp --stdio", h.AcpCommand, "the command is trimmed before storage")

	persisted, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, persisted, 1)
	assert.Equal(t, agent.HarnessID, persisted[0].HarnessID)

	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	a := model.GetAgent(persisted[0].ID)
	require.NotNil(t, a)
	assert.Equal(t, model.TransportACPStdio, a.DeriveTransport())
	assert.Equal(t, "my-tool acp --stdio", a.AcpCommand)
}

// The command is the only thing that makes the agent usable, so an empty one
// must be refused rather than stored as an agent that can never spawn.
func TestCreateCustomACPAgent_RequiresCommand(t *testing.T) {
	_ = setupTestDBForAgents(t)

	for _, cmd := range []string{"", "   ", "\t\n"} {
		_, err := agentstore.CreateCustomACPAgent("No Command", cmd)
		require.ErrorIs(t, err, agentstore.ErrAcpCommandRequired, "command %q", cmd)
	}

	persisted, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Empty(t, persisted)
}

func TestCreateCustomACPAgent_RejectsOverlongCommand(t *testing.T) {
	_ = setupTestDBForAgents(t)

	_, err := agentstore.CreateCustomACPAgent("Too Long", strings.Repeat("a", agentstore.MaxAcpCommandBytes+1))
	require.ErrorIs(t, err, agentstore.ErrAcpCommandTooLong)

	// Exactly at the limit is allowed.
	_, err = agentstore.CreateCustomACPAgent("At Limit", strings.Repeat("a", agentstore.MaxAcpCommandBytes))
	require.NoError(t, err)
}

// Each create lands after the current last row, so a new agent appears at the
// end of the list instead of tying at 0 and being ordered by its random ID.
func TestCreateCustomACPAgent_AppendsToEndOfList(t *testing.T) {
	_ = setupTestDBForAgents(t)

	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "existing", Name: "Existing", Backend: "claude", SortOrder: 7,
	}))

	first, err := agentstore.CreateCustomACPAgent("First", "a acp")
	require.NoError(t, err)
	second, err := agentstore.CreateCustomACPAgent("Second", "b acp")
	require.NoError(t, err)

	assert.Equal(t, 8, first.SortOrder)
	assert.Equal(t, 9, second.SortOrder)
	assert.Greater(t, second.SortOrder, first.SortOrder)
}

// Name collisions must surface as the same sentinels the handler maps to 409.
func TestCreateCustomACPAgent_NameConflicts(t *testing.T) {
	_ = setupTestDBForAgents(t)

	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), &model.Agent{
		ID: "taken", Name: "Taken", Backend: "claude",
	}))

	_, err := agentstore.CreateCustomACPAgent("Taken", "x acp")
	require.ErrorIs(t, err, agentstore.ErrAgentNameTaken)
}

// A model price is derived from the weekly catalog snapshot, so persisting it
// would freeze the number at whatever the catalog said the day the agent was
// saved (issue #643). It must be stripped on write and come back nil on load.
func TestSaveAgent_DoesNotPersistModelPrice(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, model.SaveHarness(db, &model.Harness{
		ID: "pi", Vendor: "pi", Name: "Pi",
		Models: []model.AgentModel{{
			ID: "glm-5.2", Name: "GLM-5.2", Default: true,
			Price: &model.ModelPrice{Input: 1.4, Output: 4.4},
		}},
	}))
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", HarnessID: "pi"}))

	var modelsJSON string
	require.NoError(t, db.QueryRow("SELECT models FROM harnesses WHERE id='pi'").Scan(&modelsJSON))
	assert.NotContains(t, modelsJSON, "price", "a derived price must never reach the harness table")
	assert.Contains(t, modelsJSON, "glm-5.2")

	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	h := model.GetHarness("pi")
	require.NotNil(t, h)
	require.Len(t, h.Models, 1)
	assert.Nil(t, h.Models[0].Price, "a loaded model carries no stale price")
}

// TestSaveAgent_SkipProjectContextRoundTrip pins the new column through BOTH
// persistence paths. SaveAgent's INSERT once omitted mcp_servers entirely —
// a field that is added but never written is the exact failure this pair
// guards against, and it is invisible without a round-trip.
func TestSaveAgent_SkipProjectContextRoundTrip(t *testing.T) {
	db := setupTestDBForAgents(t)

	on := &model.Agent{ID: "b1", Name: "B1", Backend: "builtin", SkipProjectContext: true}
	off := &model.Agent{ID: "b2", Name: "B2", Backend: "builtin"}
	require.NoError(t, agentstore.SaveAgent(db, on))
	require.NoError(t, agentstore.SaveAgent(db, off))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	byID := map[string]*model.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	assert.True(t, byID["b1"].SkipProjectContext)
	assert.False(t, byID["b2"].SkipProjectContext, "an absent value must read as inject")

	// The model-package loader is a separate SQL path; a column missing there
	// is silently dropped on the next reload.
	var skipForB1 int
	require.NoError(t, db.QueryRow(`SELECT skip_project_context FROM agents WHERE id='b1'`).Scan(&skipForB1))
	assert.Equal(t, 1, skipForB1)
}

// TestPatchAgentFields_SkipProjectContext pins the partial-update path and
// that omitting the field leaves it alone (nil pointer = untouched).
func TestPatchAgentFields_SkipProjectContext(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "b1", Name: "B1", Backend: "builtin"}))

	skip := true
	require.NoError(t, agentstore.PatchAgentFields("b1", agentstore.AgentPatch{SkipProjectContext: &skip}))
	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].SkipProjectContext)

	// A patch that does not mention the field must not reset it.
	name := "Renamed"
	require.NoError(t, agentstore.PatchAgentFields("b1", agentstore.AgentPatch{Name: &name}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.True(t, agents[0].SkipProjectContext, "an unrelated patch must not clear the switch")

	keep := false
	require.NoError(t, agentstore.PatchAgentFields("b1", agentstore.AgentPatch{SkipProjectContext: &keep}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.False(t, agents[0].SkipProjectContext)
}

// Per-model config-option picks must be written one model at a time: the
// read-modify-write runs in its own transaction, so saving one model's picks
// cannot drop another model's (issue #746).
func TestPatchAgentFields_ConfigOptionsForModel(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "pi", Name: "Pi", Backend: "pi"}))

	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{
		ConfigOptionsForModel: &agentstore.ConfigOptionsModelPatch{ModelID: "m1", Picks: map[string]string{"fast-mode": "on"}},
	}))
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{
		ConfigOptionsForModel: &agentstore.ConfigOptionsModelPatch{ModelID: "m2", Picks: map[string]string{"fast-mode": "off"}},
	}))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "on", agents[0].ConfigOptionsForModel("m1")["fast-mode"])
	assert.Equal(t, "off", agents[0].ConfigOptionsForModel("m2")["fast-mode"])

	// Empty picks remove that model's entry only.
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{
		ConfigOptionsForModel: &agentstore.ConfigOptionsModelPatch{ModelID: "m1"},
	}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Nil(t, agents[0].ConfigOptionsForModel("m1"))
	assert.Equal(t, "off", agents[0].ConfigOptionsForModel("m2")["fast-mode"])
}

// TestUpdateAppAgentFields covers the app sync's narrow write path: it must
// change only the app-owned columns (persona, skills, MCP) and leave the
// backend/model/provider the user may have switched in the meantime alone.
func TestUpdateAppAgentFields(t *testing.T) {
	db := setupTestDBForAgents(t)
	agent := &model.Agent{
		ID:             "app.demo.writer",
		Name:           "Writer",
		HarnessID:      "codex",
		PreferredModel: "gpt-5",
		SourceApp:      "demo",
		SourceKey:      "writer",
	}
	require.NoError(t, agentstore.SaveAgent(db, agent))

	err := agentstore.UpdateAppAgentFields("app.demo.writer", "Writer 2", "copywriter",
		"write things", "avatar.png",
		[]string{"summarize", "translate"},
		[]string{"other-skill"},
		model.MCPServerPolicy{Picked: []string{"todo"}, Unpicked: []string{"search"}})
	require.NoError(t, err)

	loaded, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	got := loaded[0]
	assert.Equal(t, "Writer 2", got.Name)
	assert.Equal(t, "copywriter", got.Specialty)
	assert.Equal(t, "write things", got.CustomSystemPrompt)
	assert.Equal(t, "avatar.png", got.Avatar)
	assert.Equal(t, []string{"summarize", "translate"}, got.SkillAllow)
	assert.Equal(t, []string{"other-skill"}, got.SkillUnpicked)
	assert.Equal(t, []string{"todo"}, got.MCPServers.Picked)
	assert.Equal(t, []string{"search"}, got.MCPServers.Unpicked)
	assert.Equal(t, "codex", got.HarnessID, "harness is not app-owned")
	assert.Equal(t, "gpt-5", got.PreferredModel, "model choice is not app-owned")

	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = 'app.demo.writer'`).Scan(&count))
	assert.Equal(t, 1, count, "an update must not insert a second row")
}

// TestUpdateAppAgentToolPolicy respects the user's takeover: the SQL only writes
// while tool_policy_custom = 0, so a policy the user edited is never overwritten
// by a later app sync.
func TestUpdateAppAgentToolPolicy(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "app.demo.writer", Name: "Writer"}))

	appPolicy := model.ToolPolicy{Allow: []string{model.CapFSRead}}
	require.NoError(t, agentstore.UpdateAppAgentToolPolicy("app.demo.writer", appPolicy))

	loaded, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	assert.True(t, loaded[0].ToolPolicy.Has(model.CapFSRead))

	// Simulate the user taking over the three switches.
	_, err = db.Exec(`UPDATE agents SET tool_policy_custom = 1 WHERE id = 'app.demo.writer'`)
	require.NoError(t, err)

	require.NoError(t, agentstore.UpdateAppAgentToolPolicy("app.demo.writer", model.ToolPolicy{Allow: []string{model.CapExec}}))
	loaded, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.False(t, loaded[0].ToolPolicy.Has(model.CapExec), "a user-owned policy must not be overwritten")
}

// TestSetAgentDisabled flips only the flag, leaving the rest of the row intact.
func TestSetAgentDisabled(t *testing.T) {
	db := setupTestDBForAgents(t)
	require.NoError(t, agentstore.SaveAgent(db, &model.Agent{ID: "app.demo.writer", Name: "Writer", HarnessID: "codex"}))

	require.NoError(t, agentstore.SetAgentDisabled("app.demo.writer", true))
	loaded, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	assert.True(t, loaded[0].Disabled)
	assert.Equal(t, "Writer", loaded[0].Name)
	assert.Equal(t, "codex", loaded[0].HarnessID)

	require.NoError(t, agentstore.SetAgentDisabled("app.demo.writer", false))
	loaded, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.False(t, loaded[0].Disabled)
}

// TestAppAgentFields_Matches pins the no-op decision the app sync makes on every
// refresh: it must compare every app-owned field (persona, avatar, skills, MCP
// after normalization, the three grants, the takeover flag) and ignore budgets
// and the work-dir switch, which the user owns.
func TestAppAgentFields_Matches(t *testing.T) {
	base := agentstore.AppAgentFields{
		Name:             "Writer",
		Specialty:        "copy",
		CustomPrompt:     "write",
		Avatar:           "a.png",
		SkillAllow:       []string{"summarize"},
		MCPServers:       model.MCPServerPolicy{Picked: []string{"todo"}, Unpicked: []string{"search"}},
		ToolPolicy:       model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ToolPolicyCustom: false,
	}
	live := func() *model.Agent {
		return &model.Agent{
			Name:               "Writer",
			Specialty:          "copy",
			CustomSystemPrompt: "write",
			Avatar:             "a.png",
			SkillAllow:         []string{"summarize"},
			MCPServers:         model.MCPServerPolicy{Picked: []string{"todo"}, Unpicked: []string{"search"}},
			ToolPolicy:         model.ToolPolicy{Allow: []string{model.CapFSRead}, MaxRounds: 9, RestrictToWorkDir: true},
		}
	}

	assert.True(t, base.Matches(live()), "budgets and the work-dir switch are not app-owned")
	assert.False(t, base.Matches(nil))

	for name, mutate := range map[string]func(*model.Agent){
		"name":      func(a *model.Agent) { a.Name = "Other" },
		"specialty": func(a *model.Agent) { a.Specialty = "other" },
		"prompt":    func(a *model.Agent) { a.CustomSystemPrompt = "other" },
		"avatar":    func(a *model.Agent) { a.Avatar = "b.png" },
		"skills":    func(a *model.Agent) { a.SkillAllow = []string{"translate"} },
		"skill len": func(a *model.Agent) { a.SkillAllow = []string{"summarize", "translate"} },
		"mcp picked": func(a *model.Agent) {
			a.MCPServers = model.MCPServerPolicy{Picked: []string{"other"}, Unpicked: []string{"search"}}
		},
		"mcp unpicked": func(a *model.Agent) {
			a.MCPServers = model.MCPServerPolicy{Picked: []string{"todo"}, Unpicked: []string{"other"}}
		},
		"skill unpicked": func(a *model.Agent) { a.SkillUnpicked = []string{"summarize"} },
		"grants": func(a *model.Agent) {
			a.ToolPolicy = model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite}}
		},
		"takeover": func(a *model.Agent) { a.ToolPolicyCustom = true },
	} {
		t.Run(name, func(t *testing.T) {
			a := live()
			mutate(a)
			assert.False(t, base.Matches(a))
		})
	}
}
