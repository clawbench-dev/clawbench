package handler

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"clawbench/internal/kb"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeAgentKBCollections_Validation(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	kb.Shutdown()
	t.Cleanup(func() {
		kb.Shutdown()
		model.DataDir = origDataDir
	})

	// Wrong method is rejected by the handler (route forwards regardless of method).
	req := newRequest(t, http.MethodPost, "/api/agents/codebuddy/kb-collections", nil)
	w := callHandler(ServeAgentSubRoutes, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)

	// Invalid agent id.
	req = newRequest(t, http.MethodGet, "/api/agents/../kb-collections", nil)
	w = callHandler(ServeAgentSubRoutes, req)
	assertStatus(t, w, http.StatusBadRequest)

	// Unknown agent.
	req = newRequest(t, http.MethodGet, "/api/agents/ghost/kb-collections", nil)
	w = callHandler(ServeAgentSubRoutes, req)
	assertStatus(t, w, http.StatusNotFound)

	// KB not initialized yet.
	req = newRequest(t, http.MethodGet, "/api/agents/codebuddy/kb-collections", nil)
	w = callHandler(ServeAgentSubRoutes, req)
	assertStatus(t, w, http.StatusServiceUnavailable)
	assert.Contains(t, w.Body.String(), "KBUnavailable")
}

func TestServeAgentKBCollections_ListsScopedWithSelection(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	kb.Shutdown()
	require.NoError(t, kb.Init(model.KBConfig{Enabled: true}, model.RAGConfig{}))
	t.Cleanup(func() {
		kb.Shutdown()
		model.DataDir = origDataDir
	})

	// Register a project so the cookie resolves to its id.
	_, err := env.OrigDB.Exec("INSERT INTO projects (path) VALUES (?)", env.ProjectDir)
	require.NoError(t, err)
	projectID, known := projectIDForPath(env.ProjectDir)
	require.True(t, known)
	require.Greater(t, projectID, int64(0))

	globalCol, err := kb.CreateCollection("Global", "global desc", "global", 0)
	require.NoError(t, err)
	projectCol, err := kb.CreateCollection("Project", "project desc", "project", projectID)
	require.NoError(t, err)
	otherCol, err := kb.CreateCollection("Other", "other desc", "project", projectID+999)
	require.NoError(t, err)

	agent := &model.Agent{
		ID:   "kb-agent",
		Name: "KB Agent",
		KBCollections: model.KBCollectionPolicy{
			Picked:   []int64{globalCol.ID},
			Unpicked: []int64{projectCol.ID},
		},
	}
	model.Agents["kb-agent"] = agent
	model.AgentList = append(model.AgentList, agent)

	req := newRequest(t, http.MethodGet, "/api/agents/kb-agent/kb-collections", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAgentSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp agentKBCollectionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, env.ProjectDir, resp.ProjectPath)
	require.Len(t, resp.Collections, 2)

	byID := map[int64]agentKBCollectionJSON{}
	for _, c := range resp.Collections {
		byID[c.ID] = c
	}
	assert.Equal(t, "Global", byID[globalCol.ID].Name)
	assert.Equal(t, "global desc", byID[globalCol.ID].Description)
	assert.Equal(t, "global", byID[globalCol.ID].Scope)
	assert.True(t, byID[globalCol.ID].Selected)
	assert.Equal(t, "Project", byID[projectCol.ID].Name)
	assert.False(t, byID[projectCol.ID].Selected)
	assert.NotContains(t, byID, otherCol.ID)

	// Without a project cookie only global collections are listed.
	req = newRequest(t, http.MethodGet, "/api/agents/kb-agent/kb-collections", nil)
	w = callHandler(ServeAgentSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp = agentKBCollectionsResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Empty(t, resp.ProjectPath)
	require.Len(t, resp.Collections, 1)
	assert.Equal(t, globalCol.ID, resp.Collections[0].ID)

	// A failing kb store surfaces a 500 error.
	otherDB, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	defer otherDB.Close()
	_, err = otherDB.Exec("DROP TABLE kb_collections")
	require.NoError(t, err)

	req = newRequest(t, http.MethodGet, "/api/agents/kb-agent/kb-collections", nil)
	w = callHandler(ServeAgentSubRoutes, req)
	assertStatus(t, w, http.StatusInternalServerError)
}
