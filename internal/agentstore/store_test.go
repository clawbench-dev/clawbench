package agentstore

import (
	"database/sql"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setupDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
	return db
}

func TestSaveAndLoadAgentRoundTrip(t *testing.T) {
	setupDB(t)

	agent := &model.Agent{
		ID:                    "claude-1",
		Name:                  "Claude One",
		Backend:               "claude",
		Specialty:             "coding",
		PreferredModel:        "claude-sonnet",
		CustomSystemPrompt:    "be terse",
		Models:                []model.AgentModel{{ID: "claude-sonnet", Name: "Sonnet"}},
		ThinkingEffortByModel: map[string]string{"claude-sonnet": "high"},
		SortOrder:             3,
	}
	require.NoError(t, SaveAgent(store.WriteDB(), agent))

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	got := loaded[0]
	assert.Equal(t, "Claude One", got.Name)
	assert.Equal(t, "claude-sonnet", got.PreferredModel)
	assert.Equal(t, "be terse", got.CustomSystemPrompt)
	require.Len(t, got.Models, 1)
	assert.Equal(t, "Sonnet", got.Models[0].Name)
	assert.Equal(t, "high", got.ThinkingEffortByModel["claude-sonnet"])
	assert.Equal(t, 3, got.SortOrder)
}

func TestSaveAgentUpdatesInPlace(t *testing.T) {
	setupDB(t)

	a := &model.Agent{ID: "a1", Name: "First", Backend: "claude"}
	require.NoError(t, SaveAgent(store.WriteDB(), a))
	a.Name = "Second"
	require.NoError(t, SaveAgent(store.WriteDB(), a))

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1, "save must upsert, not insert a second row")
	assert.Equal(t, "Second", loaded[0].Name)
}

func TestAgentNameRules(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "Taken", Backend: "claude"}))

	assert.True(t, AgentNameTaken("Taken", ""))
	assert.False(t, AgentNameTaken("Taken", "a1"), "the same agent may keep its own name")
	assert.False(t, AgentNameTaken("Free", ""))

	// A second agent with the same name is rejected.
	err := SaveAgent(store.WriteDB(), &model.Agent{ID: "a2", Name: "Taken", Backend: "claude"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAgentNameTaken)
}

func TestIsUserNicknameUsesConfiguredNickname(t *testing.T) {
	orig := model.UserNickname
	t.Cleanup(func() { model.UserNickname = orig })

	model.UserNickname = "  Alice  "
	assert.True(t, IsUserNickname("Alice"))
	assert.False(t, IsUserNickname("Bob"))

	model.UserNickname = ""
	assert.True(t, IsUserNickname(model.DefaultUserNickname))
}

func TestDeleteAgent(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))

	require.NoError(t, DeleteAgent("a1"))
	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Empty(t, loaded)
}

func TestPatchAgentFields(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))

	disabled := true
	name := "Renamed"
	require.NoError(t, PatchAgentFields("a1", AgentPatch{Name: &name, Disabled: &disabled}))

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	assert.Equal(t, "Renamed", loaded[0].Name)
	assert.True(t, loaded[0].Disabled, "Disabled=true must persist")
}

func TestReorderAgents(t *testing.T) {
	setupDB(t)
	for _, a := range []*model.Agent{
		{ID: "a1", Name: "One", Backend: "claude"},
		{ID: "a2", Name: "Two", Backend: "claude"},
	} {
		require.NoError(t, SaveAgent(store.WriteDB(), a))
	}
	require.NoError(t, ReorderAgents([]string{"a2", "a1"}))

	rows, err := store.ReadDB().Query("SELECT id, sort_order FROM agents ORDER BY sort_order ASC, id ASC")
	require.NoError(t, err)
	defer rows.Close()
	var order []string
	for rows.Next() {
		var id string
		var sortOrder int
		require.NoError(t, rows.Scan(&id, &sortOrder))
		order = append(order, id)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"a2", "a1"}, order)
}

func TestAgentUsageCountsAreZeroWithoutSessions(t *testing.T) {
	db := setupDB(t)
	// The usage query joins chat_sessions; create the minimal shape it reads.
	_, err := db.Exec(`CREATE TABLE chat_sessions (id TEXT PRIMARY KEY, agent_id TEXT NOT NULL DEFAULT '', archived INTEGER NOT NULL DEFAULT 0, removed INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0, session_type TEXT NOT NULL DEFAULT 'chat')`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE scheduled_tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)

	counts, err := GetAgentUsage("a1")
	require.NoError(t, err)
	assert.Equal(t, 0, counts.Sessions)

	all, err := GetAllAgentUsage()
	require.NoError(t, err)
	assert.NotNil(t, all)
}

func TestMarkAgentACPInitialized(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))

	require.NoError(t, MarkAgentACPInitialized("a1"))
	var flag int
	require.NoError(t, db.QueryRow("SELECT acp_initialized FROM agents WHERE id = 'a1'").Scan(&flag))
	assert.Equal(t, 1, flag)
}

func TestPatchPerModelPicks(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))

	high := "high"
	require.NoError(t, PatchAgentFields("a1", AgentPatch{
		ThinkingEffortForModel: &ThinkingEffortModelPatch{ModelID: "m1", Level: &high},
	}))
	agent, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agent, 1)
	assert.Equal(t, "high", agent[0].ThinkingEffortByModel["m1"])

	// nil level clears the pick for that model only.
	require.NoError(t, PatchAgentFields("a1", AgentPatch{
		ThinkingEffortForModel: &ThinkingEffortModelPatch{ModelID: "m1"},
	}))
	agent, err = LoadAgentsFromDB()
	require.NoError(t, err)
	_, present := agent[0].ThinkingEffortByModel["m1"]
	assert.False(t, present, "clearing a per-model effort must remove the key")

	require.NoError(t, PatchAgentFields("a1", AgentPatch{
		ConfigOptionsForModel: &ConfigOptionsModelPatch{ModelID: "m1", Picks: map[string]string{"fast-mode": "on"}},
	}))
	agent, err = LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Equal(t, "on", agent[0].PreferredConfigOptions["m1"]["fast-mode"])
}

func TestDuplicateAgent(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "claude-1", Name: "Original", Backend: "claude", PreferredModel: "m"}))
	require.NoError(t, LoadAgentsIntoMemory())

	dup, err := DuplicateAgent("claude-1", "Copy")
	require.NoError(t, err)
	require.NotNil(t, dup)
	assert.Equal(t, "Copy", dup.Name)
	assert.NotEqual(t, "claude-1", dup.ID)

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Len(t, loaded, 2)
}

func TestGetAgentUsageCountsRows(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))
	_, err := db.Exec(`CREATE TABLE chat_sessions (id TEXT PRIMARY KEY, agent_id TEXT NOT NULL DEFAULT '', archived INTEGER NOT NULL DEFAULT 0, removed INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0, session_type TEXT NOT NULL DEFAULT 'chat')`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE scheduled_tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)

	_, err = db.Exec(`INSERT INTO chat_sessions (id, agent_id, session_type) VALUES ('s1', 'a1', 'chat'), ('s2', 'a1', 'chat'), ('s3', 'a1', 'group_member')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO scheduled_tasks (agent_id) VALUES ('a1')`)
	require.NoError(t, err)

	counts, err := GetAgentUsage("a1")
	require.NoError(t, err)
	// Sessions = 1:1 chats + group memberships.
	assert.Equal(t, 3, counts.Sessions)
	assert.Equal(t, 1, counts.Memberships)
	assert.Equal(t, 1, counts.Tasks)
}

func TestCreateCustomACPAgentValidation(t *testing.T) {
	setupDB(t)
	_, err := CreateCustomACPAgent("NoCommand", "   ")
	assert.ErrorIs(t, err, ErrAcpCommandRequired)

	_, err = CreateCustomACPAgent("TooLong", strings.Repeat("x", MaxAcpCommandBytes+1))
	assert.ErrorIs(t, err, ErrAcpCommandTooLong)

	agent, err := CreateCustomACPAgent("Mine", "  my-agent --acp  ")
	require.NoError(t, err)
	assert.Equal(t, "my-agent --acp", agent.AcpCommand)
	assert.Equal(t, model.CustomACPBackend, agent.Backend)
}

func TestPatchAgentDelegates(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))
	require.NoError(t, PatchAgent("a1", "claude-opus", "high"))

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	assert.Equal(t, "claude-opus", loaded[0].PreferredModel)
	assert.Equal(t, "high", loaded[0].PreferredThinkingEffort)
}

func TestUsageQueriesReportMissingTables(t *testing.T) {
	// Only the agents table exists here, so both queries must surface the error
	// instead of returning a zero count that looks like "never used".
	setupDB(t)
	_, err := GetAgentUsage("a1")
	assert.Error(t, err)
	_, err = GetAllAgentUsage()
	assert.Error(t, err)
}

func TestDuplicateUnknownAgent(t *testing.T) {
	setupDB(t)
	_, err := DuplicateAgent("does-not-exist", "Copy")
	assert.Error(t, err)
}

func TestCustomACPAgentRejectsDuplicateName(t *testing.T) {
	setupDB(t)
	_, err := CreateCustomACPAgent("Mine", "agent --acp")
	require.NoError(t, err)

	_, err = CreateCustomACPAgent("Mine", "other --acp")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAgentNameTaken)
}

func TestPatchRejectsDuplicateName(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a2", Name: "Two", Backend: "claude"}))

	taken := "One"
	err := PatchAgentFields("a2", AgentPatch{Name: &taken})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAgentNameTaken)
}

func TestPatchRejectsInvalidToolPolicy(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))

	bad := model.ToolPolicy{MaxRounds: -1}
	err := PatchAgentFields("a1", AgentPatch{ToolPolicy: &bad})
	assert.Error(t, err)
}

func TestPatchProjectAndProviderScope(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "One", Backend: "claude"}))

	pid := int64(7)
	require.NoError(t, PatchAgentFields("a1", AgentPatch{ProjectID: &pid}))
	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.NotNil(t, loaded[0].ProjectID)
	assert.Equal(t, int64(7), *loaded[0].ProjectID)

	provID := int64(3)
	require.NoError(t, PatchAgentFields("a1", AgentPatch{ProviderID: &provID}))
	loaded, err = LoadAgentsFromDB()
	require.NoError(t, err)
	require.NotNil(t, loaded[0].ProviderID)
	assert.Equal(t, int64(3), *loaded[0].ProviderID)

	// Clearing is a distinct flag: the column becomes NULL, not "untouched".
	require.NoError(t, PatchAgentFields("a1", AgentPatch{ClearProjectID: true, ClearProviderID: true}))
	loaded, err = LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Nil(t, loaded[0].ProjectID)
	assert.Nil(t, loaded[0].ProviderID)
}

// TestSaveAgent_LegacyMCPPolicyKeepsItsSemantics 钉住「老格式经一次整行保存后语义
// 不变」：mode=none 的老行不能因为一次与 MCP 无关的保存变成「全勾」。
func TestSaveAgent_LegacyMCPPolicyKeepsItsSemantics(t *testing.T) {
	setupDB(t)

	// 一条老格式的行：全部禁用。
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{
		ID: "old", Name: "Old", Backend: "claude",
		MCPServers: model.MCPServerPolicy{Mode: model.MCPPolicyNone},
	}))
	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	before := model.ServerPicked(loaded[0].MCPServers, model.BuiltinMCPServerName)
	require.False(t, before, "老行是「全部禁用」")

	// 整行再保存一次（例如刷新模型）：换算成新格式后语义必须一致。
	require.NoError(t, SaveAgent(store.WriteDB(), loaded[0]))
	loaded, err = LoadAgentsFromDB()
	require.NoError(t, err)
	require.False(t, model.ServerPicked(loaded[0].MCPServers, model.BuiltinMCPServerName),
		"保存后仍是「全部禁用」，不能变成全勾")
	require.NotEmpty(t, loaded[0].MCPServers.Unpicked, "老字段应被换算成显式名单")
	require.Empty(t, loaded[0].MCPServers.Mode, "新格式不再带 mode")
}

// TestSkillAllowRoundTrip pins the per-agent skill whitelist storage: it
// survives save/load, is canonicalized and sorted on write, and a row written
// without it reads back as an empty list (inject nothing), never as null.
func TestSkillAllowRoundTrip(t *testing.T) {
	setupDB(t)

	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{
		ID: "a1", Name: "One", Backend: "claude",
		SkillAllow: []string{"Zeta", "/alpha", "ALPHA", " beta "},
	}))
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a2", Name: "Two", Backend: "claude"}))

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, loaded, 2)
	assert.Equal(t, []string{"alpha", "beta", "zeta"}, loaded[0].SkillAllow)
	assert.Empty(t, loaded[1].SkillAllow, "a row without a whitelist injects nothing")

	// Patch replaces the list wholesale; an empty slice clears it.
	cleared := []string{}
	require.NoError(t, PatchAgentFields("a1", AgentPatch{SkillAllow: &cleared}))
	loaded, err = LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Empty(t, loaded[0].SkillAllow)

	set := []string{"only"}
	require.NoError(t, PatchAgentFields("a1", AgentPatch{SkillAllow: &set}))
	loaded, err = LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Equal(t, []string{"only"}, loaded[0].SkillAllow)
}

// TestDuplicateAgentCopiesSkillAllow pins that a duplicate behaves like the
// original (same reasoning as the per-model effort picks).
func TestDuplicateAgentCopiesSkillAllow(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{
		ID: "claude-1", Name: "Original", Backend: "claude",
		SkillAllow: []string{"alpha"},
	}))
	require.NoError(t, LoadAgentsIntoMemory())

	dup, err := DuplicateAgent("claude-1", "Copy")
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha"}, dup.SkillAllow)

	loaded, err := LoadAgentsFromDB()
	require.NoError(t, err)
	for _, a := range loaded {
		if a.ID == dup.ID {
			assert.Equal(t, []string{"alpha"}, a.SkillAllow)
		}
	}
}
