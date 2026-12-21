package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/agentstore"
	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/skill"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupAgentSkillEnv builds a skill world with two backends:
//   - "me"   owns native dir <root>/own (its own skills, shown as built-in)
//   - "them" owns native dir <root>/other (another agent's skills)
//
// A user directory supplies one injectable skill. The agent "me" is the one the
// tests configure; "them" exists so its directory is scanned as "another
// agent's native skills".
func setupAgentSkillEnv(t *testing.T) {
	t.Helper()
	isolateSkillGlobals(t)

	root := t.TempDir()
	model.DataDir = root
	setSkillTestHome(t, t.TempDir())

	own := filepath.Join(root, "own")
	other := filepath.Join(root, "other")
	userDir := filepath.Join(root, "user")
	for _, d := range []string{own, other, userDir} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}

	model.ConfigInstance = model.Config{}
	model.BackendRegistry = []model.BackendSpec{
		{ID: "me", Backend: "me", NativeSkillsDirs: []string{own}},
		{ID: "them", Backend: "them", NativeSkillsDirs: []string{other}},
	}

	// Each agent runs on a harness of its own vendor (the vendor is no longer
	// an agents column — the skill grouping reads it off the harness).
	for _, vendor := range []string{"me", "them"} {
		require.NoError(t, model.SaveHarness(store.WriteDB(), &model.Harness{
			ID: vendor, Vendor: vendor, Name: vendor,
		}))
	}
	me := &model.Agent{ID: "me", Name: "Me", HarnessID: "me"}
	them := &model.Agent{ID: "them", Name: "Them", HarnessID: "them"}
	// Persist them like production agents and publish from the DB, so the PATCH
	// path is exercised end to end (a handler that only mutates the in-memory
	// copy would otherwise look correct).
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), me))
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), them))
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(store.ReadDB()))
	require.NoError(t, agentstore.LoadAgentsIntoMemory())

	writeHandlerSkill(t, own, "builtin-one")
	writeHandlerSkill(t, other, "theirs")
	model.ConfigInstance.Skills = model.SkillsConfig{Dirs: []string{userDir}}
	writeHandlerSkill(t, userDir, "user-skill")

	skill.ResetForTest()
	skill.Global().ScanAll()
}

// patchAgentAllow sends the settings page's skill_allow PATCH.
func patchAgentAllow(t *testing.T, id string, names ...string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(names)
	require.NoError(t, err)
	body := []byte(`{"id":"` + id + `","skill_allow":` + string(raw) + `}`)
	req := newRequest(t, http.MethodPatch, "/api/agents", json.RawMessage(body))
	req = withAuthCookie(req, model.SessionToken)
	rec := httptest.NewRecorder()
	ServeAgents(rec, req)
	return rec
}

func TestServeAgentSkills_SplitsBuiltinFromOthers(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	// The built-in skill is read-only and does not need an entry; tick the user
	// skill so the response has one selected row.
	require.Equal(t, http.StatusOK, patchAgentAllow(t, "me", "user-skill").Code)

	req := httptest.NewRequest(http.MethodGet, "/api/agents/me/skills", http.NoBody)
	req = withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgentSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp agentSkillsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	require.Len(t, resp.Builtin, 1, "the agent's own skill is built-in")
	assert.Equal(t, "builtin-one", resp.Builtin[0].Name)
	assert.True(t, resp.Builtin[0].Locked)

	byName := map[string]agentSkillJSON{}
	for _, s := range resp.Others {
		byName[s.Name] = s
	}
	require.Contains(t, byName, "user-skill")
	assert.True(t, byName["user-skill"].Selected, "a ticked skill reports selected")
	assert.False(t, byName["user-skill"].Locked)

	require.Contains(t, byName, "theirs")
	assert.False(t, byName["theirs"].Selected)
	assert.False(t, byName["theirs"].Locked, "another agent's directory is tickable")
	assert.NotContains(t, byName, "builtin-one", "a built-in skill must not be listed twice")
}

// TestServeAgentSkills_IncludesCurrentProject pins the project scope: the
// catalog carries the current project's working-tree skills (cookie-scoped),
// and ticking one makes it injectable for that project.
func TestServeAgentSkills_IncludesCurrentProject(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	project := t.TempDir()
	writeHandlerSkill(t, filepath.Join(project, ".agents", "skills"), "proj-one")

	req := httptest.NewRequest(http.MethodGet, "/api/agents/me/skills", http.NoBody)
	req = withAuthCookie(req, model.SessionToken)
	req = withProjectCookie(req, project)
	w := callHandler(ServeAgentSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp agentSkillsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	byName := map[string]agentSkillJSON{}
	for _, s := range resp.Others {
		byName[s.Name] = s
	}
	require.Contains(t, byName, "proj-one")
	assert.Equal(t, "project", byName["proj-one"].SourceKind)
	assert.False(t, byName["proj-one"].Selected)
	// macOS reports t.TempDir() as /var/folders/... while the resolved path is
	// /private/var/folders/..., so the two disagree on a string compare even
	// though they are the same directory. Compare the real paths (same idiom as
	// the git handler's path tests).
	wantProject, err := filepath.EvalSymlinks(project)
	require.NoError(t, err)
	gotProject, err := filepath.EvalSymlinks(resp.ProjectPath)
	require.NoError(t, err)
	assert.Equal(t, wantProject, gotProject, "the response names the project it included")

	require.Equal(t, http.StatusOK, patchAgentAllow(t, "me", "proj-one").Code)
	names := map[string]bool{}
	for _, s := range skill.Global().InjectedForProject("me", project) {
		names[s.Name] = true
	}
	assert.True(t, names["proj-one"], "a ticked project skill is injected")
}

// TestServeAgentSkills_PatchNormalizesWhitelist pins the write path: names are
// canonicalized, deduplicated and sorted, and the change takes effect on the
// next injection lookup without a rescan.
func TestServeAgentSkills_PatchNormalizesWhitelist(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	require.Equal(t, http.StatusOK, patchAgentAllow(t, "me", "User-Skill", "/user-skill", "theirs").Code)

	agent := model.GetAgent("me")
	require.NotNil(t, agent)
	assert.Equal(t, []string{"theirs", "user-skill"}, agent.SkillAllow)

	// The value must survive a DB round-trip, not just the in-memory publish:
	// agentstore and model.refresh are two separate loaders, and missing either
	// one is silent.
	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	stored := model.GetAgent("me")
	require.NotNil(t, stored)
	assert.Equal(t, []string{"theirs", "user-skill"}, stored.SkillAllow)

	injected := skill.Global().InjectedFor("me")
	names := map[string]bool{}
	for _, s := range injected {
		names[s.Name] = true
	}
	assert.True(t, names["user-skill"])
	assert.True(t, names["theirs"])
	assert.False(t, names["builtin-one"], "built-in skills are never injected")
}

// TestServeAgentSkills_PatchRejectsBadShape pins that a non-array payload is a
// 400 rather than a silent no-op.
func TestServeAgentSkills_PatchRejectsBadShape(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	for _, body := range []string{
		`{"id":"me","skill_allow":"user-skill"}`,
		`{"id":"me","skill_allow":[1,2]}`,
	} {
		req := newRequest(t, http.MethodPatch, "/api/agents", json.RawMessage(body))
		req = withAuthCookie(req, model.SessionToken)
		rec := httptest.NewRecorder()
		ServeAgents(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
}

func TestServeAgentSkills_UnknownAgent(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/api/agents/nobody/skills", http.NoBody)
	req = withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgentSubRoutes, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// 应用带的技能对所有智能体生效（filterByAllow 直接放行），所以智能体详情里
// 这一行必须是"已选中且锁定"：显示成未勾选等于告诉用户它没生效。
func TestServeAgentSkills_AppSkillIsSelectedAndLocked(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	appDir := filepath.Join(model.DataDir, "apps", "todo-app")
	require.NoError(t, os.MkdirAll(filepath.Join(appDir, "skills"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, apphost.ManifestFileName),
		[]byte(`{"id":"todo-app","name":"待办"}`), 0o644))
	writeHandlerSkill(t, filepath.Join(appDir, "skills"), "todo-guide")

	attachAppHost(t, filepath.Join(model.DataDir, "apps"))
	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/agents/me/skills", http.NoBody)
	req = withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgentSubRoutes, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp agentSkillsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	byName := map[string]agentSkillJSON{}
	for _, s := range resp.Others {
		byName[s.Name] = s
	}
	require.Contains(t, byName, "todo-guide")
	row := byName["todo-guide"]
	assert.Equal(t, "app", row.SourceKind)
	assert.Equal(t, "待办", row.SourceLabel)
	// 应用自带的技能默认勾上，但不再是「强制锁定」：用户可以取消，跟别的技能一样。
	assert.True(t, row.Selected, "app skills are on by default")
	assert.False(t, row.Locked, "an app skill can be unticked per agent")
}

// patchAgentUnpicked sends the settings page's skill_unpicked PATCH.
func patchAgentUnpicked(t *testing.T, id string, names ...string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(names)
	require.NoError(t, err)
	body := []byte(`{"id":"` + id + `","skill_unpicked":` + string(raw) + `}`)
	req := newRequest(t, http.MethodPatch, "/api/agents", json.RawMessage(body))
	req = withAuthCookie(req, model.SessionToken)
	rec := httptest.NewRecorder()
	ServeAgents(rec, req)
	return rec
}

// TestServeAgentSkills_PatchUnpickedPersistsAndStopsInjection pins the write
// path of the "unticked" half of the checklist: the name has to reach the DB
// (not just the in-memory copy) and the next injection lookup must honor it.
//
// A user-directory skill is picked by default, so without the unpicked entry it
// WOULD be injected — that is what makes this a real assertion and not a
// restatement of the empty default.
func TestServeAgentSkills_PatchUnpickedPersistsAndStopsInjection(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	injectedNames := func() map[string]bool {
		out := map[string]bool{}
		for _, s := range skill.Global().InjectedFor("me") {
			out[s.Name] = true
		}
		return out
	}
	require.True(t, injectedNames()["user-skill"], "a user-dir skill is ticked by default")

	require.Equal(t, http.StatusOK, patchAgentUnpicked(t, "me", "User-Skill").Code)

	agent := model.GetAgent("me")
	require.NotNil(t, agent)
	assert.Equal(t, []string{"user-skill"}, agent.SkillUnpicked, "names are canonicalized")

	// The value must survive a DB round-trip: agentstore and model.refresh are
	// two separate loaders, and missing either one is silent.
	require.NoError(t, agentstore.LoadAgentsIntoMemory())
	stored := model.GetAgent("me")
	require.NotNil(t, stored)
	assert.Equal(t, []string{"user-skill"}, stored.SkillUnpicked)

	assert.False(t, injectedNames()["user-skill"],
		"an explicitly unticked skill must not be injected")
}

// TestServeAgentSkills_PatchRejectsLegacyMCPShape pins the 400 on the deleted
// MCP modes. Accepting them silently would read "no checklist" as "everything
// ticked" and reopen whatever the user had just turned off.
func TestServeAgentSkills_PatchRejectsLegacyMCPShape(t *testing.T) {
	defer setupAgentTestEnv(t)()
	setupAgentSkillEnv(t)

	for _, body := range []string{
		`{"id":"me","mcp_servers":{"mode":"none"}}`,
		`{"id":"me","mcp_servers":{"picked":["a"],"names":["a"]}}`,
		`{"id":"me","mcp_servers":{"builtinDisabled":true}}`,
	} {
		req := newRequest(t, http.MethodPatch, "/api/agents", json.RawMessage(body))
		req = withAuthCookie(req, model.SessionToken)
		rec := httptest.NewRecorder()
		ServeAgents(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
}
