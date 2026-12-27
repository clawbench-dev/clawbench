package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// The snapshot must describe what the session's NEXT turn will run, not just
// what the row stores.
//
// The regression this pins: a session created without a model (POST
// /api/ai/sessions, every group member row, every workflow node session)
// stores an empty column and runs the agent default. Reporting the bare column
// made the session-info bar say "Default" and hid the thinking-effort chip
// entirely, while the turn was running a concrete model and level — and the
// settings drawer highlighted no model at all.
func TestSessionStateSnapshot_FillsResolvedTurnSelection(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-sel"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "high",
		PreferredMode:           "write",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	// The session row has NO model — exactly what a workflow node session looks like.
	sid, err := service.CreateSession(env.ProjectDir, agentID, "node view", agentID, "", "default", "workflow_node")
	require.NoError(t, err)

	st := sessionStateSnapshot(sid, agentID)
	assert.Equal(t, "p1:m-default", st.TurnModel, "an empty column must report the model the turn runs")

	effortID, userPicked, ok := snapshotEffort(st.Effort)
	require.True(t, ok, "the effort state must be filled from the resolved selection, got %T", st.Effort)
	assert.Equal(t, "high", effortID)
	assert.False(t, userPicked,
		"a resolved default is display-only and must not be marked as a user pick (issue #552)")
}

// A stored choice is never overwritten by the resolved default.
func TestSessionStateSnapshot_ResolvedDefaultDoesNotOverwriteStoredChoice(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-stored"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "high",
		PreferredMode:           "write",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "picked", agentID, "p1:m-picked", "default", "chat")
	require.NoError(t, err)
	service.PersistThinkingEffortPick(sid, "medium", "p1:m-picked")
	service.PersistModePick(sid, "read")

	st := sessionStateSnapshot(sid, agentID)
	assert.Equal(t, "p1:m-picked", st.TurnModel)

	effortID, userPicked, ok := snapshotEffort(st.Effort)
	require.True(t, ok)
	assert.Equal(t, "medium", effortID, "a stored pick must win over the agent default")
	assert.True(t, userPicked)

	assert.Equal(t, "read", snapshotMode(st.Mode))
}

// GET /api/ai/session/settings is what the settings drawer reads: its `modelId`
// must be the resolved model, otherwise no row is highlighted as current.
func TestServeSessionSettings_ReportsResolvedModel(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-settings"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "high",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "node view", agentID, "", "default", "workflow_node")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/session/settings?session_id="+sid, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeSessionSettings, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var got struct {
		ModelID   string `json:"modelId"`
		ModelList *struct {
			CurrentModelID string `json:"currentModelId"`
		} `json:"modelListState"`
		ThinkingEffortState *struct {
			CurrentID  string `json:"currentId"`
			UserPicked bool   `json:"userPicked"`
		} `json:"thinkingEffortState"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "p1:m-default", got.ModelID, "the drawer's current model must be the resolved one")
	if got.ModelList != nil {
		assert.Equal(t, "p1:m-default", got.ModelList.CurrentModelID,
			"the drawer highlights the row whose id matches this")
	}
	require.NotNil(t, got.ThinkingEffortState)
	assert.Equal(t, "high", got.ThinkingEffortState.CurrentID)
	assert.False(t, got.ThinkingEffortState.UserPicked)
}

// GET /api/ai/chat carries the same `modelId` for the session-info bar.
func TestAIChat_GET_ReportsResolvedModelForNodeSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-chat"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "high",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "node view", agentID, "", "default", "workflow_node")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/chat?session_id="+sid+"&limit=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(AIChat, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "p1:m-default", body["modelId"])
	effort, ok := body["thinkingEffortState"].(map[string]any)
	require.True(t, ok, "the effort state must be present so the chip renders")
	assert.Equal(t, "high", effort["currentId"])
}

// A session whose snapshot carries NO state objects at all must still get the
// resolved values — that is the shape for every agent that never reported its
// options to the registry (a CLI agent, or an ACP agent before its first
// handshake). Without it the info bar had nothing to render for the thinking
// chip even though the turn really does send that level.
func TestSessionStateSnapshot_FillsAbsentStates(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-cli"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "fill-turn-cli-backend", // no static capability, no ACP
		PreferredModel:          "m-cli",
		PreferredThinkingEffort: "high",
		ThinkingEffortLevels:    []string{"low", "medium", "high"},
		PreferredMode:           "write",
		Models:                  []model.AgentModel{{ID: "m-cli", Name: "CLI Model", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "cli node", agentID, "", "default", "workflow_node")
	require.NoError(t, err)

	st := sessionStateSnapshot(sid, agentID)
	assert.Equal(t, "m-cli", st.TurnModel, "the model the turn runs")

	effort, ok := st.Effort.(*service.ThinkingEffortPersist)
	require.True(t, ok, "an absent effort state must be created, got %T", st.Effort)
	assert.Equal(t, "high", effort.CurrentID, "the agent's configured default level")
	assert.False(t, effort.UserPicked, "a resolved default is display-only (issue #552)")
	ids := make([]string, 0, len(effort.AvailableLevels))
	for _, l := range effort.AvailableLevels {
		ids = append(ids, l.ID)
	}
	assert.Equal(t, []string{"low", "medium", "high"}, ids,
		"the picker needs the agent's level list, not just the current value")

	mode, ok := st.Mode.(*service.ModeStatePersist)
	require.True(t, ok, "an absent mode state must be created, got %T", st.Mode)
	assert.Equal(t, "write", mode.CurrentModeID)
	require.Len(t, mode.AvailableModes, 1)
	assert.Equal(t, "write", mode.AvailableModes[0].ID)
}

// A mode state that EXISTS but carries no selection (a fresh connection whose
// session-level mode was never set) takes the resolved default while keeping
// its advertised list — replacing the list would leave a value with no options.
func TestSessionStateSnapshot_FillsEmptyModeSelectionKeepsList(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-acp-mode"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "fill-turn-acp-backend", AcpCommand: "fake --acp",
		PreferredMode: "plan",
		Models:        []model.AgentModel{{ID: "acp-m", Name: "ACP Model", Default: true}},
	}
	t.Cleanup(func() {
		delete(model.Agents, agentID)
		ai.GetAgentCapabilityRegistry().ResetForTest(agentID)
	})
	// The registry knows the mode list but not which one this session is on —
	// GetModeState answers with an EMPTY currentModeId in that shape.
	ai.GetAgentCapabilityRegistry().UpdateModes(agentID, []ai.ModeDef{
		{ID: "default", Name: "Always Ask"}, {ID: "plan", Name: "Plan"},
	})

	sid, err := service.CreateSession(env.ProjectDir, agentID, "acp node", agentID, "", "default", "workflow_node")
	require.NoError(t, err)

	st := sessionStateSnapshot(sid, agentID)
	assert.Equal(t, "plan", snapshotMode(st.Mode), "the resolved default mode must be selected")
	require.IsType(t, &ai.ModeState{}, st.Mode)
	ms := st.Mode.(*ai.ModeState)
	assert.Len(t, ms.AvailableModes, 2, "the advertised list must survive the fill")
}

// A stored effort record with an empty selection (the agent reported a value
// without a level) takes the resolved default, and stays display-only.
func TestSessionStateSnapshot_FillsEmptyStoredEffort(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-empty-stored"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "fill-turn-empty-backend",
		PreferredModel:          "m-es",
		PreferredThinkingEffort: "medium",
		Models:                  []model.AgentModel{{ID: "m-es", Name: "ES", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "empty stored", agentID, "", "default", "workflow_node")
	require.NoError(t, err)
	// userPicked=true with an EMPTY level: restoreSessionViewEffort returns this
	// record verbatim (it is a user record), so the snapshot holds a persist
	// object with no selection.
	service.PatchContextStateMerge(sid, map[string]string{
		"thinkingEffort": `{"currentId":"","userPicked":true}`,
	})

	st := sessionStateSnapshot(sid, agentID)
	effortID, userPicked, ok := snapshotEffort(st.Effort)
	require.True(t, ok, "got %T", st.Effort)
	assert.Equal(t, "medium", effortID, "the resolved default fills the empty selection")
	assert.False(t, userPicked, "filling must not turn it into a user pick")
}

// The model list the snapshot already carries can have no current selection
// (the registry knows which models exist but not which one this session is on).
// The resolved model fills that too, so the drawer can highlight the row.
func TestSessionStateSnapshot_FillsEmptyModelListSelection(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-modellist"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "fill-turn-modellist-backend", AcpCommand: "fake --acp",
		PreferredModel: "acp-m1",
		Models:         []model.AgentModel{{ID: "acp-m1", Name: "ACP One", Default: true}},
	}
	t.Cleanup(func() {
		delete(model.Agents, agentID)
		ai.GetAgentCapabilityRegistry().ResetForTest(agentID)
	})
	// Registry knows the models (so the list exists) but carries no current id.
	ai.GetAgentCapabilityRegistry().UpdateModels(agentID, []model.AgentModel{
		{ID: "acp-m1", Name: "ACP One", Default: true}, {ID: "acp-m2", Name: "ACP Two"},
	})

	sid, err := service.CreateSession(env.ProjectDir, agentID, "acp node", agentID, "", "default", "workflow_node")
	require.NoError(t, err)

	st := sessionStateSnapshot(sid, agentID)
	assert.Equal(t, "acp-m1", st.TurnModel)
	ml, ok := st.ModelList.(*ai.ModelListState)
	require.True(t, ok, "got %T", st.ModelList)
	assert.Equal(t, "acp-m1", ml.CurrentModelID, "the drawer highlights the row matching this")
	assert.Len(t, ml.Models, 2, "the list itself must survive the fill")
}

// A session with no agent bound has nothing to resolve: the snapshot stays as
// it was rather than inventing a model/level/mode.
func TestSessionStateSnapshot_NoAgentLeavesTurnConfigEmpty(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "codebuddy", "no agent", "", "", "default", "chat")
	require.NoError(t, err)

	st := sessionStateSnapshot(sid, "")
	assert.Empty(t, st.TurnModel)
}

// A stored mode record with an empty selection (a mode_update that carried the
// list but no choice) takes the resolved default while keeping the list.
func TestSessionStateSnapshot_FillsEmptyStoredMode(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "fill-turn-empty-mode"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "fill-turn-empty-mode-backend",
		PreferredModel: "m-em", PreferredMode: "write",
		Models: []model.AgentModel{{ID: "m-em", Name: "EM", Default: true}},
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	sid, err := service.CreateSession(env.ProjectDir, agentID, "empty mode", agentID, "", "default", "workflow_node")
	require.NoError(t, err)
	service.PatchContextStateMerge(sid, map[string]string{
		"mode": `{"currentModeId":"","availableModes":[{"id":"read","name":"Read only"},{"id":"write","name":"Read & write"}]}`,
	})

	st := sessionStateSnapshot(sid, agentID)
	assert.Equal(t, "write", snapshotMode(st.Mode), "the resolved default fills the empty selection")
	mp, ok := st.Mode.(*service.ModeStatePersist)
	require.True(t, ok, "got %T", st.Mode)
	assert.Len(t, mp.AvailableModes, 2, "the stored list must survive the fill")
}

// snapshotEffort reads the current level out of whichever shape the snapshot
// produced: a live agent report is *ai.ThinkingEffortState, a stored pick or
// resolved default is *service.ThinkingEffortPersist.
func snapshotEffort(v any) (currentID string, userPicked bool, ok bool) {
	switch e := v.(type) {
	case *ai.ThinkingEffortState:
		if e == nil {
			return "", false, false
		}
		return e.CurrentID, e.UserPicked, true
	case *service.ThinkingEffortPersist:
		if e == nil {
			return "", false, false
		}
		return e.CurrentID, e.UserPicked, true
	default:
		return "", false, false
	}
}

// snapshotMode reads the current mode out of either snapshot shape.
func snapshotMode(v any) string {
	switch m := v.(type) {
	case *ai.ModeState:
		if m == nil {
			return ""
		}
		return m.CurrentModeID
	case *service.ModeStatePersist:
		if m == nil {
			return ""
		}
		return m.CurrentModeID
	default:
		return ""
	}
}
