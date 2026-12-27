package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

// newTurnConfigFixture publishes one agent + one session row and returns the
// session id. The session's model column is left empty unless the caller sets
// it — that is the shape POST /api/ai/sessions, group member rows and workflow
// node sessions all have, and the one the info bar used to read as "Default".
func newTurnConfigFixture(t *testing.T, agent *model.Agent, sessionID string) *model.Agent {
	t.Helper()
	db, err := testfixtures.InMemoryDB()
	require.NoError(t, err)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
	model.ReplaceAgents(map[string]*model.Agent{agent.ID: agent}, []*model.Agent{agent})
	t.Cleanup(func() { model.ReplaceAgents(map[string]*model.Agent{}, nil) })
	_, err = db.Exec(`
		INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, model)
		VALUES (?, 0, ?, 't', ?, '')`, sessionID, agent.Backend, agent.ID)
	require.NoError(t, err)
	return agent
}

// ResolveSessionTurnConfig must answer what the NEXT turn will run, not what
// the row stores: an empty model column means "the agent default", and an
// empty stored pick means "the agent's configured default level".
//
// This is the read path the info bar and the settings drawer both use. Before
// it existed each of them re-derived the answer (or did not), which is how the
// model chip came to say "Default" while the turn ran a concrete model.
func TestResolveSessionTurnConfig_FallsBackToAgentDefaults(t *testing.T) {
	agent := &model.Agent{
		ID: "tc-builtin", Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "high",
		PreferredMode:           "write",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	newTurnConfigFixture(t, agent, "tc-sess-1")

	gotModel, gotEffort, gotMode := ResolveSessionTurnConfig("tc-sess-1", agent.ID)
	assert.Equal(t, "p1:m-default", gotModel, "an empty model column runs the agent default")
	assert.Equal(t, "high", gotEffort, "no stored pick means the agent's configured default level")
	assert.Equal(t, "write", gotMode, "no stored mode means the agent's preferred mode")
}

// A stored choice always wins over the agent default — the resolution must not
// overwrite what the user picked for this session.
func TestResolveSessionTurnConfig_StoredChoiceWins(t *testing.T) {
	agent := &model.Agent{
		ID: "tc-stored", Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "low",
		PreferredMode:           "write",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	newTurnConfigFixture(t, agent, "tc-sess-2")
	require.NoError(t, UpdateSessionModel("tc-sess-2", "p1:m-picked"))
	PersistThinkingEffortPick("tc-sess-2", "medium", "p1:m-picked")
	PersistModePick("tc-sess-2", "read")

	gotModel, gotEffort, gotMode := ResolveSessionTurnConfig("tc-sess-2", agent.ID)
	assert.Equal(t, "p1:m-picked", gotModel)
	assert.Equal(t, "medium", gotEffort)
	assert.Equal(t, "read", gotMode)
}

// An agent-reported effort is display-only and must NOT be replayed as the
// session's choice (issue #552): the stored value carries UserPicked=false, so
// the agent's configured default decides — here "high", not the stored "low".
func TestResolveSessionTurnConfig_AgentReportedEffortIsNotAPick(t *testing.T) {
	agent := &model.Agent{
		ID: "tc-reported", Backend: "builtin", BuiltinBackend: true,
		PreferredThinkingEffort: "high",
	}
	newTurnConfigFixture(t, agent, "tc-sess-3")
	PatchContextStateMerge("tc-sess-3", map[string]string{
		"thinkingEffort": `{"currentId":"low"}`,
	})

	_, gotEffort, _ := ResolveSessionTurnConfig("tc-sess-3", agent.ID)
	assert.Equal(t, "high", gotEffort,
		"an agent-reported level is display-only; the configured default is what the next turn runs")
}

// A pick made under another model does not apply: switching models must not
// carry the previous model's level onto one that may not even offer it.
func TestResolveSessionTurnConfig_PickBoundToAnotherModelIsDropped(t *testing.T) {
	agent := &model.Agent{
		ID: "tc-model-bound", Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-new",
		PreferredThinkingEffort: "high",
		Models: []model.AgentModel{
			{ID: "p1:m-new", Name: "New", Default: true},
			{ID: "p1:m-old", Name: "Old"},
		},
	}
	newTurnConfigFixture(t, agent, "tc-sess-4")
	// The pick belongs to m-old; the session now runs m-new.
	PersistThinkingEffortPick("tc-sess-4", "medium", "p1:m-old")

	gotModel, gotEffort, _ := ResolveSessionTurnConfig("tc-sess-4", agent.ID)
	assert.Equal(t, "p1:m-new", gotModel)
	assert.Equal(t, "high", gotEffort, "the previous model's pick must not carry over")
}

// An unknown agent (stale reference, deleted agent) answers empty instead of
// panicking — the callers treat an empty answer as "nothing to report".
func TestResolveSessionTurnConfig_UnknownAgentIsEmpty(t *testing.T) {
	db, err := testfixtures.InMemoryDB()
	require.NoError(t, err)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
	model.ReplaceAgents(map[string]*model.Agent{}, nil)
	t.Cleanup(func() { model.ReplaceAgents(map[string]*model.Agent{}, nil) })

	gotModel, gotEffort, gotMode := ResolveSessionTurnConfig("no-such-session", "no-such-agent")
	assert.Empty(t, gotModel)
	assert.Empty(t, gotEffort)
	assert.Empty(t, gotMode)
}

// PersistModePick must be a no-op for an empty session id (callers pass an
// optional id) and must write only the selection, keeping a stored list.
func TestPersistModePick_Guards(t *testing.T) {
	newTurnConfigFixture(t, &model.Agent{
		ID: "tc-mode-pick", Backend: "builtin", BuiltinBackend: true,
	}, "tc-sess-mode")
	// No session id: must not write and must not panic.
	PersistModePick("", "read")
	assert.Empty(t, GetSessionModeID(""))

	// An existing list survives the pick (mergeModePatchIntoDB keeps it).
	PatchContextStateMerge("tc-sess-mode", map[string]string{
		"mode": `{"currentModeId":"read","availableModes":[{"id":"read","name":"Read"},{"id":"write","name":"Write"}]}`,
	})
	PersistModePick("tc-sess-mode", "write")
	assert.Equal(t, "write", GetSessionModeID("tc-sess-mode"))
	stored := GetContextState("tc-sess-mode")
	require.NotNil(t, stored)
	require.NotNil(t, stored.Mode)
	assert.Len(t, stored.Mode.AvailableModes, 2, "the advertised list must survive a pick")
}

// The two callers must agree: what BuildChatRequest puts on the request for a
// session with no stored choice is exactly what ResolveSessionTurnConfig
// reports. This is the invariant the info bar depends on — a chip that names a
// different model than the turn runs is the defect this pair exists to stop.
func TestResolveSessionTurnConfig_MatchesTheTurnItReports(t *testing.T) {
	agent := &model.Agent{
		ID: "tc-agree", Backend: "builtin", BuiltinBackend: true,
		PreferredModel:          "p1:m-default",
		PreferredThinkingEffort: "medium",
		PreferredMode:           "write",
		Models:                  []model.AgentModel{{ID: "p1:m-default", Name: "Default", Default: true}},
	}
	newTurnConfigFixture(t, agent, "tc-sess-5")

	gotModel, gotEffort, gotMode := ResolveSessionTurnConfig("tc-sess-5", agent.ID)
	req := BuildChatRequest("hi", "tc-sess-5", "/tmp/p", agent.Backend, agent.ID, "", "", "", "/tmp/p", false)

	assert.Equal(t, req.Model, gotModel, "the reported model must be the one the turn runs")
	assert.Equal(t, req.ThinkingEffort, gotEffort, "the reported level must be the one the turn runs")
	assert.Equal(t, req.Mode, gotMode, "the reported mode must be the one the turn runs")
}
