package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// harnessesList decodes a GET /api/harnesses response.
func decodeHarnesses(t *testing.T, body []byte) []harnessJSON {
	t.Helper()
	var resp harnessesResponse
	require.NoError(t, json.Unmarshal(body, &resp))
	return resp.Harnesses
}

func TestHarnessesGet_ListsInstancesWithAgentCount(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodGet, "/api/harnesses", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	list := decodeHarnesses(t, w.Body.Bytes())
	require.Len(t, list, 2, "the fixture has a codebuddy and a claude harness")

	byID := map[string]harnessJSON{}
	for _, h := range list {
		byID[h.ID] = h
	}
	codebuddy, ok := byID["codebuddy"]
	require.True(t, ok)
	assert.Equal(t, "codebuddy", codebuddy.Vendor)
	assert.Equal(t, 1, codebuddy.AgentCount, "one agent runs on it")
	assert.Equal(t, "codebuddy", codebuddy.DefaultAgentID, "the first agent on the harness")
	assert.True(t, codebuddy.BackendHasSpec)
	assert.Len(t, codebuddy.Models, 2, "the capability snapshot travels with the harness")
}

func TestHarnessesCreate(t *testing.T) {
	defer setupAgentTestEnv(t)()

	// Pin the CLI probe: whether this machine has `claude` installed must not
	// decide what this test asserts (a CI runner has none).
	origCLI := model.CheckCLIExistsErr
	model.CheckCLIExistsErr = func(string) error { return nil }
	t.Cleanup(func() { model.CheckCLIExistsErr = origCLI })

	req := newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": "claude",
		"name":   "Claude (work)",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Harness harnessJSON `json:"harness"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "claude", resp.Harness.Vendor)
	assert.Equal(t, "Claude (work)", resp.Harness.Name)
	assert.NotEqual(t, "claude", resp.Harness.ID, "a user-created instance gets its own id")
	assert.True(t, resp.Harness.Detected)

	// It is in memory AND in the database.
	require.NotNil(t, model.GetHarness(resp.Harness.ID))
	var count int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM harnesses WHERE id = ?", resp.Harness.ID).Scan(&count))
	assert.Equal(t, 1, count)
}

// A user-created instance's detected flag comes from a real CLI probe, not an
// unconditional true: the wizard and the harness picker read that flag, and
// offering an instance whose CLI is not installed fails at the first turn.
func TestHarnessesCreate_DetectedFollowsTheCLIProbe(t *testing.T) {
	defer setupAgentTestEnv(t)()

	origCLI := model.CheckCLIExistsErr
	model.CheckCLIExistsErr = func(string) error { return errors.New("not installed") }
	t.Cleanup(func() { model.CheckCLIExistsErr = origCLI })

	req := newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": "kimi", "name": "Kimi (second)",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Harness harnessJSON `json:"harness"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp.Harness.Detected,
		"a vendor whose CLI is not installed must not be reported as detected")
}

func TestHarnessesCreate_RejectsUnknownVendorAndMissingName(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": "no-such-vendor", "name": "X",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": "claude", "name": "",
	})
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// A custom-acp instance needs a command: without one it could not spawn
// anything, and there is no vendor spec to fall back on.
func TestHarnessesCreate_CustomACPRequiresCommand(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": model.CustomACPBackend, "name": "My Tool",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": model.CustomACPBackend, "name": "My Tool", "acp_command": "/opt/tool acp",
	})
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Harness harnessJSON `json:"harness"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "/opt/tool acp", resp.Harness.AcpCommand)
}

func TestHarnessesPatch_RenamesInstance(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":   "claude",
		"name": "Claude Renamed",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	h := model.GetHarness("claude")
	require.NotNil(t, h)
	assert.Equal(t, "Claude Renamed", h.Name)
}

// The ACP command of a spec-backed vendor is discovery-owned: an edit here
// would be reverted by the next scan, so it is refused rather than accepted.
func TestHarnessesPatch_RefusesCommandForSpecBackedVendor(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":          "claude",
		"acp_command": "my-own-claude --acp",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "AcpCommandManagedByDiscovery")
}

// Names are what the user reads in the settings list and in every agent's
// "runs on" picker, so two identical rows would be indistinguishable.
func TestHarnessesNameMustBeUnique(t *testing.T) {
	defer setupAgentTestEnv(t)()

	// Create: the fixture already has "Claude".
	req := newRequest(t, http.MethodPost, "/api/harnesses", map[string]any{
		"vendor": "claude",
		"name":   "Claude",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "HarnessNameTaken")

	// Rename onto an existing name.
	req = newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":   "codebuddy",
		"name": "Claude",
	})
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	// Renaming a harness to its OWN name is not a conflict.
	req = newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":   "claude",
		"name": "Claude",
	})
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// A custom-acp instance's command IS editable (there is no spec to own it).
func TestHarnessesPatch_AllowsCommandForCustomACP(t *testing.T) {
	defer setupAgentTestEnv(t)()

	created := &model.Harness{
		ID: model.NewCustomHarnessID(), Vendor: model.CustomACPBackend,
		Name: "Mine", AcpCommand: "/opt/a acp", Detected: true,
	}
	require.NoError(t, model.SaveHarness(store.WriteDB(), created))
	model.AddHarness(created)

	req := newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":          created.ID,
		"acp_command": "/opt/b acp",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	h := model.GetHarness(created.ID)
	require.NotNil(t, h)
	assert.Equal(t, "/opt/b acp", h.AcpCommand)
}

// Changing the spawn command invalidates everything the OLD program reported:
// its model list, its modes, its "already asked" flag. Keeping them would show
// the previous AI's models under the new command — and the automatic probe
// would skip the new runtime as already probed.
func TestHarnessesPatch_CommandChangeClearsTheSnapshot(t *testing.T) {
	defer setupAgentTestEnv(t)()

	created := &model.Harness{
		ID: model.NewCustomHarnessID(), Vendor: model.CustomACPBackend,
		Name: "Mine", AcpCommand: "/opt/a acp", Detected: true,
		Models:               []model.AgentModel{{ID: "old-model", Name: "Old"}},
		ThinkingEffortLevels: []string{"low", "high"},
		ACPInitialized:       true,
	}
	require.NoError(t, model.SaveHarness(store.WriteDB(), created))
	model.AddHarness(created)

	// An agent runs on it, so the reset must reach the whole harness.
	agent := &model.Agent{ID: "on-custom", Name: "On Custom", HarnessID: created.ID}
	_, err := store.WriteExec(
		"INSERT INTO agents (id, name, harness_id) VALUES (?, ?, ?)", agent.ID, agent.Name, agent.HarnessID)
	require.NoError(t, err)
	model.AddAgent(agent)
	t.Cleanup(func() { model.DeleteAgent(agent.ID) })

	reg := ai.GetAgentCapabilityRegistry()
	reg.UpdateModels(agent.ID, []model.AgentModel{{ID: "old-model", Name: "Old"}})
	require.NotNil(t, reg.GetModelListState(agent.ID, ""), "precondition: a snapshot is cached")
	t.Cleanup(func() { reg.ForgetHarness(created.ID) })

	req := newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":          created.ID,
		"acp_command": "/opt/b acp",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	h := model.GetHarness(created.ID)
	require.NotNil(t, h)
	assert.Empty(t, h.Models, "the old program's model list must not survive the command change")
	assert.Empty(t, h.ThinkingEffortLevels)
	assert.False(t, h.ACPInitialized, "the new runtime has not been asked yet")
	assert.Nil(t, reg.GetModelListState(agent.ID, ""),
		"the cached capability must go with the snapshot")
}

// The same patch without a command change must leave the snapshot alone —
// otherwise renaming a harness would blank its model list.
func TestHarnessesPatch_RenameKeepsTheSnapshot(t *testing.T) {
	defer setupAgentTestEnv(t)()

	created := &model.Harness{
		ID: model.NewCustomHarnessID(), Vendor: model.CustomACPBackend,
		Name: "Mine", AcpCommand: "/opt/a acp", Detected: true,
		Models: []model.AgentModel{{ID: "keep-me", Name: "Keep"}},
	}
	require.NoError(t, model.SaveHarness(store.WriteDB(), created))
	model.AddHarness(created)

	req := newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":   created.ID,
		"name": "Renamed",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	h := model.GetHarness(created.ID)
	require.NotNil(t, h)
	assert.Equal(t, "Renamed", h.Name)
	require.Len(t, h.Models, 1)
	assert.Equal(t, "keep-me", h.Models[0].ID)
}

// A blank name would render an unnamed row in the settings list and in every
// agent's harness picker, with nothing to click on.
func TestHarnessesPatch_RefusesEmptyName(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPatch, "/api/harnesses", map[string]any{
		"id":   "claude",
		"name": "   ",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "Claude", model.GetHarness("claude").Name, "the stored name must be untouched")
}

// A harness with agents still pointing at it cannot be deleted: those agents
// would be left with a dangling harness_id.
func TestHarnessesDelete_RefusesWhenAgentsUseIt(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodDelete, "/api/harnesses", map[string]any{"id": "claude"})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.NotNil(t, model.GetHarness("claude"), "a refused delete must keep the row")

	// Detach the agent, then the delete goes through.
	model.UpdateAgent("claude", func(a *model.Agent) { a.HarnessID = "codebuddy" })
	req = newRequest(t, http.MethodDelete, "/api/harnesses", map[string]any{"id": "claude"})
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Nil(t, model.GetHarness("claude"))
}

// The recorded capability is keyed by harness id and outlives the row: deleting
// the harness must drop the cache entry with it rather than leave an orphan.
func TestHarnessesDelete_ForgetsTheCapabilityRecord(t *testing.T) {
	defer setupAgentTestEnv(t)()

	// A spare harness nobody runs on, with a cached capability record.
	spare := &model.Harness{ID: "spare-h", Vendor: "kimi", Name: "Spare", Detected: true}
	require.NoError(t, model.SaveHarness(store.WriteDB(), spare))
	model.AddHarness(spare)
	t.Cleanup(func() { model.DeleteHarness(spare.ID) })

	reg := ai.GetAgentCapabilityRegistry()
	t.Cleanup(func() { reg.ForgetHarness(spare.ID) })
	// Written under the harness id directly (no agent runs on it, so that IS the
	// registry key).
	reg.UpdateModels(spare.ID, []model.AgentModel{{ID: "kimi-k2", Name: "K2"}})
	require.NotNil(t, reg.GetModelListState(spare.ID, ""), "precondition: a record is cached")

	req := newRequest(t, http.MethodDelete, "/api/harnesses", map[string]any{"id": spare.ID})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnesses, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Nil(t, reg.GetModelListState(spare.ID, ""),
		"the deleted harness's cached capability must go with the row")
}

func TestHarnessesRescan_ReturnsHarnessList(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/harnesses/rescan", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnessSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	list := decodeHarnesses(t, w.Body.Bytes())
	assert.NotEmpty(t, list, "a rescan reports the harness list")

	// A rescan must NOT create agents for the vendors it detects. The fixture's
	// two agents stay the only ones — plus the built-in agent, which is ensured
	// on every start (it is this product's own in-process agent, addressed by id
	// from three background paths).
	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents WHERE id <> 'builtin'").Scan(&count))
	assert.Equal(t, 2, count, "scanning creates harnesses, never agents")
}

func TestHarnessesReorder_PersistsOrder(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPut, "/api/harnesses/reorder", map[string]any{
		"ids": []string{"claude", "codebuddy"},
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnessSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Equal(t, 0, model.GetHarness("claude").SortOrder)
	assert.Equal(t, 1, model.GetHarness("codebuddy").SortOrder)

	list := model.GetHarnessList()
	require.NotEmpty(t, list)
	assert.Equal(t, "claude", list[0].ID, "the in-memory list follows the new order")
}

// POST /api/harnesses/{id}/refresh-models writes the discovered list onto the
// harness row, and every agent on that harness sees it.
func TestHarnessRefreshModels_PersistsToTheHarness(t *testing.T) {
	defer setupAgentTestEnv(t)()

	origDiscover := model.DiscoverWithDetail
	model.DiscoverWithDetail = func(backend string) ([]model.AgentModel, string) {
		if backend == "codebuddy" {
			return []model.AgentModel{{ID: "glm-6", Name: "GLM 6", Default: true}}, ""
		}
		return nil, ""
	}
	defer func() { model.DiscoverWithDetail = origDiscover }()

	req := newRequest(t, http.MethodPost, "/api/harnesses/codebuddy/refresh-models", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnessSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var modelsJSON string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT models FROM harnesses WHERE id = 'codebuddy'").Scan(&modelsJSON))
	assert.Contains(t, modelsJSON, "glm-6", "the refreshed list lands on the harness row")

	h := model.GetHarness("codebuddy")
	require.NotNil(t, h)
	require.Len(t, h.Models, 1)
	assert.Equal(t, "glm-6", h.Models[0].ID)
	assert.True(t, h.ModelsAutoDetected)

	// The agent on that harness derives the new list.
	require.Len(t, model.GetAgent("codebuddy").Models, 1)
	assert.Equal(t, "glm-6", model.GetAgent("codebuddy").Models[0].ID)
}

func TestHarnessRefreshModels_UnknownHarnessIs404(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/harnesses/nope/refresh-models", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnessSubRoutes, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// POST /api/agents with {harness_id, name} creates an agent on an existing
// harness — the creation wizard's shape.
func TestAgentCreate_OnExistingHarness(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/agents", map[string]any{
		"harness_id": "claude",
		"name":       "Wizard Made",
		"specialty":  "writes tests",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "Wizard Made", resp["name"])
	assert.Equal(t, "claude", resp["harnessId"])
	assert.Equal(t, "claude", resp["backend"], "the vendor is derived from the harness")

	id, _ := resp["id"].(string)
	require.NotEmpty(t, id)
	require.NotNil(t, model.GetAgent(id), "the new agent is published immediately")
}

func TestAgentCreate_UnknownHarnessIs404(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/agents", map[string]any{
		"harness_id": "no-such-harness",
		"name":       "Nope",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}
