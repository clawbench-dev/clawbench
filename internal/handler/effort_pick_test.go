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

// testEffortAgentID is the agent id the effort-pick fixtures install. Every
// test in this file targets the same single agent, so the helpers take it as a
// constant instead of a parameter.
const testEffortAgentID = "opencode"

// These tests pin the user-visible contract of the effort pick on the PATCH
// path: an explicit pick is stored for THAT SESSION only (as a user pick so
// later turns can replay it), and it must never become the agent's default —
// otherwise one conversation's choice changes every other conversation on the
// same model.

// setAgentEffortLevels installs an agent in memory with the given advertised
// effort levels (and model list, for the switch path).
//
// The agent is a CLI agent: static levels, model-independent. That is the right
// shape for the picker/validation tests below. Tests that exercise the ACP
// per-model path use setACPAgentEffortLevels instead.
func setAgentEffortLevels(t *testing.T, levels []string, models ...string) {
	t.Helper()
	agentModels := make([]model.AgentModel, len(models))
	for i, m := range models {
		agentModels[i] = model.AgentModel{ID: m, Name: m}
	}
	orig := model.Agents
	model.Agents = map[string]*model.Agent{
		testEffortAgentID: {
			ID: testEffortAgentID, Name: testEffortAgentID, Backend: "opencode",
			ThinkingEffortLevels: levels,
			Models:               agentModels,
		},
	}
	t.Cleanup(func() { model.Agents = orig })
}

// setACPAgentEffortLevels installs an ACP agent. Its levels are reported per
// model at runtime, so static ThinkingEffortLevels are left empty.
func setACPAgentEffortLevels(t *testing.T, models ...string) {
	t.Helper()
	agentModels := make([]model.AgentModel, len(models))
	for i, m := range models {
		agentModels[i] = model.AgentModel{ID: m, Name: m}
	}
	orig := model.Agents
	model.Agents = map[string]*model.Agent{
		testEffortAgentID: {
			ID: testEffortAgentID, Name: testEffortAgentID, Backend: "opencode",
			Transport: "acp-stdio", AcpCommand: "opencode acp",
			Models: agentModels,
		},
	}
	t.Cleanup(func() { model.Agents = orig })
}

// TestServeAISessionUpdate_EffortPickStoredForThisSessionOnly is the core
// regression test: picking "max" in one conversation must survive that session
// and must NOT become the agent's default, or every other conversation on the
// same model would show (and run) "max" too.
func TestServeAISessionUpdate_EffortPickStoredForThisSessionOnly(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Effort", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)
	other, err := service.CreateSession(env.ProjectDir, "opencode", "Effort other", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"thinkingEffort": "max",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// (a) Stored as a user pick for THIS session.
	effort, modelID, ok := service.UserThinkingEffortPick(sid)
	assert.True(t, ok, "the pick must be recorded as a user pick")
	assert.Equal(t, "max", effort)
	assert.Equal(t, "glm-5.3", modelID, "the pick must be keyed to the model it was made under")

	// (b) The other conversation on the same agent+model has no pick at all.
	_, _, ok = service.UserThinkingEffortPick(other)
	assert.False(t, ok, "a pick in one conversation must not appear in another")

	// (c) The agent's configured default is untouched.
	agent := model.GetAgent("opencode")
	require.NotNil(t, agent)
	assert.Equal(t, "", agent.EffectiveThinkingEffort(),
		"a session pick must not become the agent's default")
}

// TestServeAISessionUpdate_ModelSwitchInvalidatesPick pins that an ACP model
// switch to a model with no configured default CLEARS the session's pick instead
// of carrying the previous model's level over. ACP levels are per model, so the
// old level may not even be offered by the new one (OpenCode answers -32602 and
// the session would keep displaying it).
//
// CLI backends are deliberately excluded: their levels come from BackendSpec and
// are identical for every model, so a switch cannot invalidate the pick — see
// TestServeAISessionUpdate_ModelSwitchKeepsPickForCLI.
func TestServeAISessionUpdate_ModelSwitchInvalidatesPick(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setACPAgentEffortLevels(t, "glm-5.3", "deepseek-v4-pro")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Switch", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	// Pick max for glm-5.3.
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"thinkingEffort": "max",
	})
	req = withProjectCookie(req, env.ProjectDir)
	require.Equal(t, http.StatusOK, callHandler(ServeAISessionUpdate, req).Code)

	// Switch to a model with no configured default.
	req = newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": sid,
		"modelId":   "deepseek-v4-pro",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	_, _, ok := service.UserThinkingEffortPick(sid)
	assert.False(t, ok, "the previous model's pick must not survive an ACP model switch")
}

// TestServeAISessionUpdate_ModelSwitchKeepsPickForCLI pins the CLI counterpart:
// a switch must NOT discard the user's pick.
//
// CLI levels are a static BackendSpec list, the same for every model, so the
// pick cannot be invalidated by a switch. Clearing it would silently drop the
// user's choice and make them re-pick — the complaint in issue #552, for every
// CLI backend.
func TestServeAISessionUpdate_ModelSwitchKeepsPickForCLI(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3", "deepseek-v4-pro")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "CLI switch", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"thinkingEffort": "max",
	})
	req = withProjectCookie(req, env.ProjectDir)
	require.Equal(t, http.StatusOK, callHandler(ServeAISessionUpdate, req).Code)

	req = newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": sid,
		"modelId":   "deepseek-v4-pro",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	effort, _, ok := service.UserThinkingEffortPick(sid)
	assert.True(t, ok, "a CLI model switch must not discard the user's pick")
	assert.Equal(t, "max", effort)

	// ...and it is reported back so the chip keeps showing it.
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "max", body["thinkingEffort"])
}

// TestServeAISessionUpdate_ModelSwitchUsesAgentDefault pins that switching to a
// model with no pick of its own lands on the agent's CONFIGURED default — not on
// another conversation's pick, which is what the removed per-model memory used
// to do.
func TestServeAISessionUpdate_ModelSwitchUsesAgentDefault(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setACPAgentEffortLevels(t, "glm-5.3", "deepseek-v4-pro")
	model.Agents[testEffortAgentID].PreferredThinkingEffort = "high"

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Switch default", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"thinkingEffort": "max",
	})
	req = withProjectCookie(req, env.ProjectDir)
	require.Equal(t, http.StatusOK, callHandler(ServeAISessionUpdate, req).Code)

	req = newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": sid,
		"modelId":   "deepseek-v4-pro",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	effort, modelID, ok := service.UserThinkingEffortPick(sid)
	require.True(t, ok, "the switch re-derives a pick from the agent default")
	assert.Equal(t, "high", effort, "the agent's configured default is what the new model runs")
	assert.Equal(t, "deepseek-v4-pro", modelID)

	// The response carries it so the client can update the chip immediately.
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "high", body["thinkingEffort"])
}

// TestServeAISessionUpdate_EffortPickAlongsideModelSwitch keys the pick to the
// NEW model. The session row still holds the previous id when the effort is
// persisted (the model is applied last), so the request's modelId must win.
func TestServeAISessionUpdate_EffortPickAlongsideModelSwitch(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3", "deepseek-v4-pro")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Together", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"modelId":        "deepseek-v4-pro",
		"thinkingEffort": "max",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	_, modelID, ok := service.UserThinkingEffortPick(sid)
	require.True(t, ok)
	assert.Equal(t, "deepseek-v4-pro", modelID, "the pick belongs to the model being switched TO")

	agent := model.GetAgent("opencode")
	require.NotNil(t, agent)
	assert.Equal(t, "", agent.EffectiveThinkingEffort(),
		"a pick made in a session must not become the agent default for any model")
}

// TestSwitchSessionEffortToModel_DeferredStillPersists pins that a DEFERRED
// model switch still records the new model's effort for the next turn.
//
// The RPC must NOT be sent in that case (the agent is still on the previous
// model) — that half is a wiring invariant with no observable behavior in a
// test (no live ACP connection), so it is pinned separately in
// chat_session_wiring_test.go.
func TestSwitchSessionEffortToModel_DeferredStillPersists(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setACPAgentEffortLevels(t, "glm-5.3", "deepseek-v4-pro")
	model.Agents[testEffortAgentID].PreferredThinkingEffort = "max"

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Deferred", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	got := switchSessionEffortToModel(sid, "deepseek-v4-pro", true)
	assert.Equal(t, "max", got, "the resolved level is still reported to the client")

	// The pick is persisted for the next turn...
	effort, modelID, ok := service.UserThinkingEffortPick(sid)
	require.True(t, ok)
	assert.Equal(t, "max", effort)
	assert.Equal(t, "deepseek-v4-pro", modelID)
}

// TestApplySessionConfigSelections_RejectsUnknownLevel pins the validation gate:
// a level the agent does not advertise must not be stored as a user pick.
//
// Storing it would pin the model to a value the agent rejects on every turn —
// the "display says X, agent runs Y" bug from a different angle. The ACP layer
// no longer records a rejected value, but nothing would remove the stored pick,
// so it would be re-sent forever.
func TestApplySessionConfigSelections_RejectsUnknownLevel(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Invalid", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	accepted := applySessionConfigSelections(sid, "", "ultra", "", true)
	assert.False(t, accepted, "an unadvertised level must be reported as rejected")

	_, _, ok := service.UserThinkingEffortPick(sid)
	assert.False(t, ok, "an unadvertised level must not be stored")
}

// TestApplySessionConfigSelections_InvalidLevelNotPersisted pins the ordering
// fix: validation happens BEFORE the context_state write.
//
// A level the agent does not advertise must not become a stored user pick. The
// ACP layer no longer records a rejected value (so it stays retryable), which
// means a persisted invalid pick would be re-sent on EVERY turn and returned by
// GET as the user's choice, with nothing in the UI to explain why the level
// never takes effect.
func TestApplySessionConfigSelections_InvalidLevelNotPersisted(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Invalid persist", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	applySessionConfigSelections(sid, "", "ultra", "", true)

	_, _, ok := service.UserThinkingEffortPick(sid)
	assert.False(t, ok, "an unadvertised level must not be stored as a user pick")
}

// TestServeAISessionUpdate_RejectedEffortIsReported pins that a level the agent
// refuses is reported to the client, not silently dropped.
//
// The level is deliberately NOT persisted (it would be re-sent every turn), so
// nothing else tells the client: without this flag the chip keeps showing a
// level the next turn will not run.
func TestServeAISessionUpdate_RejectedEffortIsReported(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, "opencode", "Rejected", "opencode", "glm-5.3", "user", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"thinkingEffort": "ultra",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, true, body["thinkingEffortRejected"],
		"the client must be told the level was refused so it can undo the optimistic update")

	_, _, ok := service.UserThinkingEffortPick(sid)
	assert.False(t, ok, "a rejected level must not be stored")
}

// TestSwitchSessionEffortToModel_RegistryRejectsDefault pins the last guard on
// the switch path: the agent's configured default can still be absent from what
// the model advertises (OpenCode's lists differ per model), and carrying it over
// would make every turn fail with -32602.
func TestSwitchSessionEffortToModel_RegistryRejectsDefault(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	// A DEDICATED agent id: the capability registry has no reset API
	// (UpdateThinkingEfforts ignores an empty list), so reusing the shared
	// fixture id would leak these levels into every later test that reads the
	// registry — which is exactly what broke effort_read_test.go.
	const agentID = "opencode-registry-reject"
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3", "deepseek-v4-pro")
	model.Agents[agentID] = model.Agents[testEffortAgentID]
	model.Agents[agentID].ID = agentID
	model.Agents[agentID].Transport = "acp-stdio"
	model.Agents[agentID].AcpCommand = "opencode acp"

	// Levels are per MODEL (issue #637): the list of the model being switched
	// TO is what the default is validated against.
	reg := ai.GetAgentCapabilityRegistry()
	reg.UpdateThinkingEffortsForModel(agentID, "deepseek-v4-pro", []ai.ThinkingEffortDef{{ID: "high"}, {ID: "max"}})

	sid, err := service.CreateSession(env.ProjectDir, agentID, "Registry", agentID, "glm-5.3", "user", "chat")
	require.NoError(t, err)

	// The agent's default is "low", which deepseek-v4-pro does not offer. It
	// must be cleared rather than replayed.
	model.Agents[agentID].PreferredThinkingEffort = "low"

	got := switchSessionEffortToModel(sid, "deepseek-v4-pro", false)
	assert.Equal(t, "", got, "a level the agent does not advertise must not be applied")

	_, _, ok := service.UserThinkingEffortPick(sid)
	assert.False(t, ok, "the unusable pick must be cleared so the agent's own default applies")
}

// TestSwitchSessionEffortToModel_UnknownAgentIsANoop pins the nil-agent guard:
// a session whose agent was deleted must not panic the switch path.
func TestSwitchSessionEffortToModel_UnknownAgentIsANoop(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high"}, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, testEffortAgentID, "No agent", testEffortAgentID, "glm-5.3", "user", "chat")
	require.NoError(t, err)

	orig := model.Agents
	model.Agents = map[string]*model.Agent{}
	t.Cleanup(func() { model.Agents = orig })

	assert.Equal(t, "", switchSessionEffortToModel(sid, "glm-5.3", false))
}

// TestSessionUsesACP_TransportOverrideWins pins the precedence: the session
// row's transport override is authoritative over the agent's configured one
// (a user can flip one session to CLI without touching the agent).
// The per-session transport column is no longer an input: an agent with an ACP
// command always runs over ACP, so a legacy "cli" value in a session row must
// not steer effort validation down a path the turn will not take.
func TestSessionUsesACP_DecidedByTheAgentCommand(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setACPAgentEffortLevels(t, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, testEffortAgentID, "Override", testEffortAgentID, "glm-5.3", "user", "chat")
	require.NoError(t, err)

	agent := model.GetAgent(testEffortAgentID)
	require.NotNil(t, agent)
	assert.True(t, sessionUsesACP(sid, agent), "an ACP agent runs over ACP")

	assert.False(t, sessionUsesACP(sid, &model.Agent{ID: "builtin", BuiltinBackend: true}),
		"the in-process agent is the only non-ACP path")
}

// TestEffortAcceptedForSession_MissingAgentIsANoop pins the deleted-agent guard:
// a session whose agent vanished must not block the user's click.
func TestEffortAcceptedForSession_MissingAgentIsANoop(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setAgentEffortLevels(t, []string{"low", "high"}, "glm-5.3")

	sid, err := service.CreateSession(env.ProjectDir, testEffortAgentID, "Gone", testEffortAgentID, "glm-5.3", "user", "chat")
	require.NoError(t, err)

	orig := model.Agents
	model.Agents = map[string]*model.Agent{}
	t.Cleanup(func() { model.Agents = orig })

	assert.True(t, effortAcceptedForSession(sid, "max"), "a deleted agent must not block the pick")
}

// TestSwitchSessionEffortToModel_DeferredStillAppliesAgentDefault pins that a
// deferred switch resolves and stores the effort the new model will run, while
// the RPC stays withheld (pinned separately in chat_session_wiring_test.go).
//
// The default is still validated against the levels the NEW model advertises:
// the registry is per model (issue #637), so a default this model does not
// offer must not be stored and replayed on every later turn.
func TestSwitchSessionEffortToModel_DeferredStillAppliesAgentDefault(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	const agentID = "opencode-deferred-registry"
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3", "deepseek-v4-pro")
	model.Agents[agentID] = model.Agents[testEffortAgentID]
	model.Agents[agentID].ID = agentID
	model.Agents[agentID].Transport = "acp-stdio"
	model.Agents[agentID].AcpCommand = "opencode acp"

	ai.GetAgentCapabilityRegistry().UpdateThinkingEffortsForModel(agentID, "deepseek-v4-pro", []ai.ThinkingEffortDef{
		{ID: "low"}, {ID: "high"}, {ID: "max"},
	})

	sid, err := service.CreateSession(env.ProjectDir, agentID, "Deferred registry", agentID, "glm-5.3", "user", "chat")
	require.NoError(t, err)

	model.Agents[agentID].PreferredThinkingEffort = "max"
	assert.Equal(t, "max", switchSessionEffortToModel(sid, "deepseek-v4-pro", true),
		"a deferred switch still resolves the effort the new model will run")

	effort, modelID, ok := service.UserThinkingEffortPick(sid)
	require.True(t, ok, "the resolved level must be persisted for the next turn")
	assert.Equal(t, "max", effort)
	assert.Equal(t, "deepseek-v4-pro", modelID)

	// A default the new model does not offer must not be stored: it would be
	// rejected on every turn while the chip kept showing it.
	ai.GetAgentCapabilityRegistry().UpdateThinkingEffortsForModel(agentID, "deepseek-v4-pro", []ai.ThinkingEffortDef{
		{ID: "low"}, {ID: "medium"},
	})
	assert.Equal(t, "", switchSessionEffortToModel(sid, "deepseek-v4-pro", false))
	_, _, ok = service.UserThinkingEffortPick(sid)
	assert.False(t, ok, "a level the agent does not offer must be cleared, not replayed")
}

// TestServeAISessionUpdate_PickAlongsideSwitchIsValidatedAfterSwitch pins the
// ordering: the model must be applied BEFORE the pick is validated and pushed.
//
// Applying the pick first validated it against the previous model's level list
// and pushed the new level at the old model. The observable contract here is
// that the pick lands on the NEW model's key and the previous model keeps none.
func TestServeAISessionUpdate_PickAlongsideSwitchIsValidatedAfterSwitch(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	const agentID = "opencode-order-after-switch"
	setAgentEffortLevels(t, []string{"low", "high", "max"}, "glm-5.3", "deepseek-v4-pro")
	model.Agents[agentID] = model.Agents[testEffortAgentID]
	model.Agents[agentID].ID = agentID
	model.Agents[agentID].Transport = "acp-stdio"
	model.Agents[agentID].AcpCommand = "opencode acp"

	ai.GetAgentCapabilityRegistry().UpdateThinkingEfforts(agentID, []ai.ThinkingEffortDef{
		{ID: "high"}, {ID: "max"},
	})

	sid, err := service.CreateSession(env.ProjectDir, agentID, "Order", agentID, "glm-5.3", "user", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":      sid,
		"modelId":        "deepseek-v4-pro",
		"thinkingEffort": "max",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.NotEqual(t, true, body["thinkingEffortRejected"],
		"a level the agent offers must not be reported as rejected")

	effort, modelID, ok := service.UserThinkingEffortPick(sid)
	require.True(t, ok, "the pick must be persisted for the new model")
	assert.Equal(t, "max", effort)
	assert.Equal(t, "deepseek-v4-pro", modelID)
	assert.Equal(t, "", model.GetAgent(agentID).EffectiveThinkingEffort(),
		"the agent's default must stay untouched")
}
