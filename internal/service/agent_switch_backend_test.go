package service_test

import (
	"context"
	"strings"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// installTestAgent puts one agent into the package-level registry and restores
// the previous contents afterwards.
func installTestAgent(t *testing.T, agent *model.Agent) {
	t.Helper()
	oldList := model.GetAgentList()
	oldMap := make(map[string]*model.Agent, len(oldList))
	for _, a := range oldList {
		oldMap[a.ID] = a
	}
	model.ReplaceAgents(map[string]*model.Agent{agent.ID: agent}, []*model.Agent{agent})
	t.Cleanup(func() { model.ReplaceAgents(oldMap, oldList) })
}

// TestSwitchAgentBackend_InPlace pins the core contract: the id, name, source
// and persona stay; only backend-specific state and every conversation's native
// session are reset. The agent row must still exist after the call.
func TestSwitchAgentBackend_InPlace(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO projects (id, path) VALUES (1, '/tmp/switch')`)
	require.NoError(t, err)

	// A claude harness with a model list, plus the agent that points at it.
	_, err = db.Exec(`
		INSERT INTO harnesses (id, vendor, name, acp_command, models, detected)
		VALUES ('claude', 'claude', 'Claude', 'claude --acp',
		        '[{"id":"sonnet","name":"Sonnet","default":true}]', 1)`)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO agents (id, name, harness_id, preferred_model,
			custom_system_prompt, source_app, source_key)
		VALUES ('app.demo.writer', '文案专家', 'claude', 'sonnet',
		        'write things', 'demo', 'writer')`)
	require.NoError(t, err)

	_, err = db.Exec(`
		INSERT INTO chat_sessions
			(id, project_id, backend, title, agent_id, agent_source, model, transport,
			 external_session_id, context_state, session_type, archived)
		VALUES ('s1', 1, 'claude', 'chat', 'app.demo.writer', 'user', 'sonnet', 'cli',
		        'ext-1', '{"mode":"plan","thinkingEffort":{"currentId":"high"},"usage":{"used":42},"keep":"me"}', 'chat', 0)`)
	require.NoError(t, err)

	agent := &model.Agent{
		ID:                 "app.demo.writer",
		Name:               "文案专家",
		HarnessID:          "claude",
		PreferredModel:     "sonnet",
		CustomSystemPrompt: "write things",
		SourceApp:          "demo",
		SourceKey:          "writer",
	}
	installTestAgent(t, agent)

	updated, err := service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID:    agent.ID,
		Backend:    model.CustomACPBackend,
		AcpCommand: "my-agent --acp",
	})
	require.NoError(t, err)
	require.NotNil(t, updated)

	assert.Equal(t, "app.demo.writer", updated.ID, "id must not change")
	assert.Equal(t, "文案专家", updated.Name)
	assert.Equal(t, "demo", updated.SourceApp)
	assert.Equal(t, "writer", updated.SourceKey)
	assert.Equal(t, model.CustomACPBackend, updated.Backend)
	assert.Equal(t, "my-agent --acp", updated.AcpCommand)
	assert.Empty(t, updated.Models)
	assert.Empty(t, updated.PreferredModel)
	assert.False(t, updated.ACPInitialized)

	var backend, modelName, extID, takeoverFrom, ctx string
	var agentID string
	require.NoError(t, db.QueryRow(`
		SELECT agent_id, backend, model, external_session_id, agent_takeover_from, context_state
		  FROM chat_sessions WHERE id = 's1'`).
		Scan(&agentID, &backend, &modelName, &extID, &takeoverFrom, &ctx))
	assert.Equal(t, "app.demo.writer", agentID, "session must stay on the same agent id")
	assert.Equal(t, model.CustomACPBackend, backend)
	assert.Empty(t, modelName)
	assert.Empty(t, extID)
	assert.Equal(t, "文案专家", takeoverFrom)
	assert.NotContains(t, ctx, "mode")
	assert.NotContains(t, ctx, "thinkingEffort")
	assert.NotContains(t, ctx, "usage")
	assert.Contains(t, ctx, `"keep":"me"`)

	// The row still exists (an in-place update, not a delete).
	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = 'app.demo.writer'`).Scan(&count))
	assert.Equal(t, 1, count)
}

func TestSwitchAgentBackend_RequiresCommandForCustomACP(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)

	agent := &model.Agent{ID: "a", Name: "A", Backend: "claude", AcpCommand: "claude --acp"}
	installTestAgent(t, agent)

	_, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "a",
		Backend: model.CustomACPBackend,
	})
	require.Error(t, err)
}

// TestSwitchAgentBackend_InputValidation covers the early rejections: they run
// before any DB work, so they must be pure errors rather than half-applied
// switches.
func TestSwitchAgentBackend_InputValidation(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)

	agent := &model.Agent{ID: "a", Name: "A", Backend: "claude", AcpCommand: "claude --acp"}
	installTestAgent(t, agent)

	ctx := context.Background()

	_, err = service.SwitchAgentBackend(ctx, service.SwitchBackendInput{AgentID: "missing", Backend: "codex"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	_, err = service.SwitchAgentBackend(ctx, service.SwitchBackendInput{AgentID: "a", Backend: "  "})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "backend is required")

	_, err = service.SwitchAgentBackend(ctx, service.SwitchBackendInput{AgentID: "a", Backend: "no-such-backend"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown backend")

	_, err = service.SwitchAgentBackend(ctx, service.SwitchBackendInput{
		AgentID:    "a",
		Backend:    model.CustomACPBackend,
		AcpCommand: strings.Repeat("x", 4097),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too long")
}

// TestSwitchAgentBackend_SameBackendIsNoOp pins the short circuit: asking for
// the backend already in effect must not touch the row (and must not clear the
// model list). For custom ACP the command is part of "same".
func TestSwitchAgentBackend_SameBackendIsNoOp(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO harnesses (id, vendor, name, models)
		VALUES ('claude', 'claude', 'Claude', '[{"id":"sonnet","name":"Sonnet","default":true}]')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id, preferred_model)
		VALUES ('a', 'A', 'claude', 'sonnet')`)
	require.NoError(t, err)

	// The harness must be in memory too: agent.Backend is derived from it.
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	t.Cleanup(func() { model.ReplaceHarnesses(map[string]*model.Harness{}, nil) })

	agent := &model.Agent{
		ID: "a", Name: "A", HarnessID: "claude",
		PreferredModel: "sonnet",
	}
	installTestAgent(t, agent)

	got, err := service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{AgentID: "a", Backend: "claude"})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "sonnet", got.PreferredModel, "a no-op must not clear the model list")

	var modelJSON string
	require.NoError(t, db.QueryRow(`SELECT models FROM harnesses WHERE id = 'claude'`).Scan(&modelJSON))
	assert.Contains(t, modelJSON, "sonnet", "a no-op must not clear the harness's model list")

	// Custom ACP with the SAME command is also a no-op.
	agent.Backend = model.CustomACPBackend
	agent.AcpCommand = "my-agent --acp"
	got, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "a", Backend: model.CustomACPBackend, AcpCommand: " my-agent --acp ",
	})
	require.NoError(t, err)
	assert.Equal(t, model.CustomACPBackend, got.Backend)

	// A different command is a real switch.
	_, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "a", Backend: model.CustomACPBackend, AcpCommand: "other --acp",
	})
	require.NoError(t, err)
}

// The reported defect: after switching the backend the settings page kept
// showing the PREVIOUS backend's model-source answers, because only a handful
// of the backend-derived fields were recomputed by hand.
func TestSwitchAgentBackend_RedrivesModelSourceAndBackendFields(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO harnesses (id, vendor, name, acp_command)
		VALUES ('claude', 'claude', 'Claude', 'claude --acp')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('a', 'A', 'claude')`)
	require.NoError(t, err)

	agent := &model.Agent{ID: "a", Name: "A", HarnessID: "claude", AcpCommand: "claude --acp"}
	installTestAgent(t, agent)

	updated, err := service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "a", Backend: "codex",
	})
	require.NoError(t, err)
	require.NotNil(t, updated)

	// Claude offers a login and an official token; codex offers a login but no
	// official token, and its provider binding writes a config file.
	assert.Equal(t, "codex", updated.Backend)
	assert.Equal(t, "运行 codex login", updated.LoginHint,
		"the new backend's login hint must replace the old one")
	assert.False(t, updated.ModelSources.Official,
		"the previous backend's official-token source must not survive the switch")
	assert.Empty(t, updated.OfficialTokenName)
	assert.True(t, updated.ProviderConfigBackend,
		"codex takes its provider through a config file")
	assert.True(t, updated.BackendHasSpec)
	assert.False(t, updated.BuiltinBackend)
}

// The old backend's recorded model list must not be served after a switch, and
// the new backend's first handshake must not be skipped as "already refreshed".
func TestSwitchAgentBackend_ForgetsTheOldBackendsCapabilityRecord(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO harnesses (id, vendor, name, acp_command)
		VALUES ('claude', 'claude', 'Claude', 'claude --acp')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('a', 'A', 'claude')`)
	require.NoError(t, err)

	agent := &model.Agent{ID: "a", Name: "A", HarnessID: "claude", AcpCommand: "claude --acp"}
	installTestAgent(t, agent)

	reg := ai.GetAgentCapabilityRegistry()
	reg.Forget("a")
	t.Cleanup(func() { reg.Forget("a") })
	reg.UpdateModels("a", []model.AgentModel{{ID: "sonnet", Name: "Sonnet"}})
	require.NotNil(t, reg.GetModelListState("a", ""), "precondition: the old list is served")

	_, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "a", Backend: "codex",
	})
	require.NoError(t, err)

	assert.Nil(t, reg.GetModelListState("a", ""),
		"the previous backend's model list must not be served as the new backend's")
	assert.True(t, reg.ForceUpdate("a", &ai.AgentCapability{
		AvailableModels: []model.AgentModel{{ID: "gpt-5"}},
	}), "the new backend's first handshake must be allowed to write")
}

// The harness the agent LEFT keeps an "already asked" flag. When that agent was
// its last user the flag describes a runtime nobody runs any more, so it is
// cleared in the same transaction: a new agent created there later must be
// probed, not skipped. A sibling still on it keeps the flag.
func TestSwitchAgentBackend_ClearsTheOldHarnessProbeFlagOnlyWhenNobodyIsLeft(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(dbschema.HarnessesDDL)
	require.NoError(t, err)
	_, err = db.Exec(dbschema.AgentDDL)
	require.NoError(t, err)

	_, err = db.Exec(`
		INSERT INTO harnesses (id, vendor, name, acp_command, acp_initialized, detected)
		VALUES ('solo-h', 'claude', 'Solo', 'claude --acp', 1, 1),
		       ('shared-h', 'kimi', 'Shared', 'kimi --acp', 1, 1),
		       ('target-h', 'codex', 'Target', 'codex --acp', 0, 1)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id) VALUES
		('solo', 'Solo', 'solo-h'), ('mover', 'Mover', 'shared-h'), ('stays', 'Stays', 'shared-h')`)
	require.NoError(t, err)

	// The harnesses must be in memory too: agent.Backend is derived from them.
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(db))
	t.Cleanup(func() { model.ReplaceHarnesses(map[string]*model.Harness{}, nil) })

	// All three at once: installTestAgent replaces the whole roster.
	oldList := model.GetAgentList()
	oldMap := make(map[string]*model.Agent, len(oldList))
	for _, a := range oldList {
		oldMap[a.ID] = a
	}
	solo := &model.Agent{ID: "solo", Name: "Solo", HarnessID: "solo-h"}
	mover := &model.Agent{ID: "mover", Name: "Mover", HarnessID: "shared-h"}
	stays := &model.Agent{ID: "stays", Name: "Stays", HarnessID: "shared-h"}
	model.ReplaceAgents(
		map[string]*model.Agent{"solo": solo, "mover": mover, "stays": stays},
		[]*model.Agent{solo, mover, stays},
	)
	t.Cleanup(func() { model.ReplaceAgents(oldMap, oldList) })

	// The last user of its harness: the flag goes.
	_, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "solo", HarnessID: "target-h",
	})
	require.NoError(t, err)
	var flag int
	require.NoError(t, db.QueryRow("SELECT acp_initialized FROM harnesses WHERE id = 'solo-h'").Scan(&flag))
	assert.Equal(t, 0, flag, "nobody runs there any more")

	// One of two users: the sibling has been asked already, the flag stays.
	_, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "mover", HarnessID: "target-h",
	})
	require.NoError(t, err)
	require.NoError(t, db.QueryRow("SELECT acp_initialized FROM harnesses WHERE id = 'shared-h'").Scan(&flag))
	assert.Equal(t, 1, flag, "a sibling still runs on that harness")
}
