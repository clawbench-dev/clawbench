package handler

import (
	"encoding/json"
	"net/http"
	"testing"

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

func TestHarnessesRescan_ReturnsHarnessList(t *testing.T) {
	defer setupAgentTestEnv(t)()

	req := newRequest(t, http.MethodPost, "/api/harnesses/rescan", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeHarnessSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	list := decodeHarnesses(t, w.Body.Bytes())
	assert.NotEmpty(t, list, "a rescan reports the harness list")

	// A rescan must NOT create agents: the fixture's roster is unchanged.
	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM agents").Scan(&count))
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
