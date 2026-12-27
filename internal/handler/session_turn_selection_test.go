package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A stored thinking-effort pick belongs to the model it was made under. After a
// model switch the pick no longer applies: ResolveSessionTurnConfig (which
// BuildChatRequest also uses) drops it and falls back to the agent default. The
// snapshot used to keep returning the stale pick (CurrentID "low", UserPicked
// true, ModelID "m-a") while the turn really ran "medium", so the drawer showed
// one level and the next turn ran another. The snapshot must agree with the
// resolution.
func TestSessionStateSnapshot_StalePickAlignedWithResolvedTurn(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "stale-pick-agent"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "stale-pick-backend",
		PreferredModel:          "m-b",
		PreferredThinkingEffort: "medium",
		ThinkingEffortLevels:    []string{"low", "medium", "high"},
		Models: []model.AgentModel{
			{ID: "m-a", Name: "A"},
			{ID: "m-b", Name: "B", Default: true},
		},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	// The session now runs m-b, but the stored pick was made under m-a.
	sid, err := service.CreateSession(env.ProjectDir, agentID, "stale pick", agentID, "m-b", "default", "chat")
	require.NoError(t, err)
	service.PersistThinkingEffortPick(sid, "low", "m-a")

	// The turn really runs "medium" (the pick does not apply to m-b).
	_, turnEffort, _ := service.ResolveSessionTurnConfig(sid, agentID)
	require.Equal(t, "medium", turnEffort, "the pick made under m-a must not apply to m-b")

	st := sessionStateSnapshot(sid, agentID)
	effortID, userPicked, ok := snapshotEffort(st.Effort)
	require.True(t, ok, "got %T", st.Effort)
	assert.Equal(t, turnEffort, effortID, "the snapshot must name the level the turn actually runs")
	assert.False(t, userPicked, "a stale pick is not the user's current choice")

	// The stored pick itself is untouched: only the presentation is aligned.
	pick, pickModel, picked := service.UserThinkingEffortPick(sid)
	assert.True(t, picked, "the persisted pick stays in context_state")
	assert.Equal(t, "low", pick)
	assert.Equal(t, "m-a", pickModel)
}

// A pick made under the CURRENT model must still be shown as the user's choice.
func TestSessionStateSnapshot_PickForCurrentModelStillWins(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "current-pick-agent"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "current-pick-backend",
		PreferredModel:          "m-b",
		PreferredThinkingEffort: "medium",
		ThinkingEffortLevels:    []string{"low", "medium", "high"},
		Models:                  []model.AgentModel{{ID: "m-b", Name: "B", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "current pick", agentID, "m-b", "default", "chat")
	require.NoError(t, err)
	service.PersistThinkingEffortPick(sid, "low", "m-b")

	st := sessionStateSnapshot(sid, agentID)
	effortID, userPicked, ok := snapshotEffort(st.Effort)
	require.True(t, ok, "got %T", st.Effort)
	assert.Equal(t, "low", effortID)
	assert.True(t, userPicked)
}

// POST /api/ai/chat with an explicit modelId must re-derive the session's
// thinking effort for the new model, exactly like the PATCH path does: the old
// model's pick must not survive the switch (OpenCode rejects a level the new
// model does not offer, and the session would keep reporting a level the agent
// never accepted).
func TestAIChat_ModelSwitchRebindsThinkingEffort(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "chat-model-switch-agent"
	// An ACP agent: its levels are PER MODEL, so a switch really has to re-bind
	// the pick (a CLI backend's levels are model-independent and its pick is kept
	// untouched by design).
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "chat-model-switch-backend", AcpCommand: "fake --acp",
		PreferredThinkingEffort: "medium",
		ThinkingEffortLevels:    []string{"low", "medium", "high"},
		Models: []model.AgentModel{
			{ID: "m-a", Name: "A", Default: true},
			{ID: "m-b", Name: "B"},
		},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "switch", agentID, "m-a", "default", "chat")
	require.NoError(t, err)
	service.PersistThinkingEffortPick(sid, "low", "m-a")

	// Enqueue path (session marked running) so the turn does not spawn an agent.
	service.TrySetSessionRunning(sid)
	t.Cleanup(func() {
		service.SetSessionRunning(sid, false)
		service.ClearQueuedMessages(sid)
	})

	req := newRequest(t, http.MethodPost, "/api/ai/chat?session_id="+sid, map[string]any{
		"message": "hi",
		"modelId": "m-b",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(AIChat, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Equal(t, "m-b", service.GetSessionModel(sid), "the model column is updated")

	// The stale pick for m-a is gone: the session's stored pick now belongs to
	// m-b (or was cleared when the new model offers nothing).
	pick, pickModel, picked := service.UserThinkingEffortPick(sid)
	if picked {
		assert.Equal(t, "m-b", pickModel, "the rebound pick must belong to the new model, got %q (%q)", pick, pickModel)
	}

	// Snapshot and resolution agree after the switch.
	st := sessionStateSnapshot(sid, agentID)
	effortID, _, ok := snapshotEffort(st.Effort)
	require.True(t, ok, "got %T", st.Effort)
	_, turnEffort, _ := service.ResolveSessionTurnConfig(sid, agentID)
	assert.Equal(t, turnEffort, effortID, "snapshot must match what the next turn runs")
}

// Sending with the modelId the session is ALREADY on must not re-derive the
// effort: the client sends the current chip value on every send, and re-binding
// for an unchanged model would overwrite the user's explicit pick with the
// agent default.
func TestAIChat_SameModelKeepsUserEffortPick(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "chat-same-model-agent"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "chat-same-model-backend", AcpCommand: "fake --acp",
		PreferredThinkingEffort: "medium",
		Models:                  []model.AgentModel{{ID: "m-a", Name: "A", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "same", agentID, "m-a", "default", "chat")
	require.NoError(t, err)
	service.PersistThinkingEffortPick(sid, "high", "m-a")

	service.TrySetSessionRunning(sid)
	t.Cleanup(func() {
		service.SetSessionRunning(sid, false)
		service.ClearQueuedMessages(sid)
	})

	req := newRequest(t, http.MethodPost, "/api/ai/chat?session_id="+sid, map[string]any{
		"message": "hi",
		"modelId": "m-a",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(AIChat, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	pick, pickModel, picked := service.UserThinkingEffortPick(sid)
	require.True(t, picked, "an unchanged model must keep the user's pick")
	assert.Equal(t, "high", pick)
	assert.Equal(t, "m-a", pickModel)
}
