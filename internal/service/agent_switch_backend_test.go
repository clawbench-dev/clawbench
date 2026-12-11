package service_test

import (
	"context"
	"testing"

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
	_, err := db.Exec(service.AgentDDL)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO projects (id, path) VALUES (1, '/tmp/switch')`)
	require.NoError(t, err)

	_, err = db.Exec(`
		INSERT INTO agents (id, name, backend, acp_command, models, preferred_model,
			custom_system_prompt, source_app, source_key)
		VALUES ('app.demo.writer', '文案专家', 'claude', 'claude --acp',
		        '[{"id":"sonnet","name":"Sonnet","default":true}]', 'sonnet',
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
		Backend:            "claude",
		AcpCommand:         "claude --acp",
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
	_, err := db.Exec(service.AgentDDL)
	require.NoError(t, err)

	agent := &model.Agent{ID: "a", Name: "A", Backend: "claude", AcpCommand: "claude --acp"}
	installTestAgent(t, agent)

	_, err = service.SwitchAgentBackend(context.Background(), service.SwitchBackendInput{
		AgentID: "a",
		Backend: model.CustomACPBackend,
	})
	require.Error(t, err)
}
