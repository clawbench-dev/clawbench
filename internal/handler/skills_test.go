package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/skill"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

// isolateSkillGlobals saves the process-global state the skill endpoints read
// (data dir, config, backend registry, agent roster) and restores it on
// cleanup.
//
// This is not optional hygiene: model.DataDir is process-global, and several
// tests below point it at a t.TempDir(). Without a restore the last such test
// leaves it dangling after Go removes the directory, and a LATER test in the
// same package that resolves the data dir — notably the disk sampler in
// system_resources_test.go — then samples a path that no longer exists and
// reports disk.total = 0. Tests run in file order, so skills_test.go runs
// before system_resources_test.go and the leak is deterministic, not flaky.
func isolateSkillGlobals(t *testing.T) {
	t.Helper()

	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	origSpecs := model.GetBackendRegistry()
	origAgents := model.GetAgentList()
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		model.BackendRegistry = origSpecs
		model.ReplaceAgents(nil, origAgents)
		skill.ResetForTest()
	})
}

// setSkillTestHome isolates the home directory the skill scanner resolves
// against. Both variables are set because os.UserHomeDir reads $HOME on POSIX
// but $USERPROFILE on Windows; setting only HOME leaves the real profile in
// play on Windows and the shared-directory tests fail there.
func setSkillTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

// setupSkillsEnv isolates the skill globals and gives one agent a native dir
// with a skill, so the endpoints have something to report.
func setupSkillsEnv(t *testing.T) {
	t.Helper()

	isolateSkillGlobals(t)

	root := t.TempDir()
	model.DataDir = root
	// Isolate the home directory: the registry always scans the shared
	// ~/.agents/skills, so without this the test would see the developer's own
	// installed skills.
	setSkillTestHome(t, t.TempDir())
	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{Dirs: []string{filepath.Join(root, "user")}, RefreshHours: 6},
	}

	native := filepath.Join(root, "native")
	dir := filepath.Join(native, "demo")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: demo\ndescription: A demo skill\n---\n"), 0o644))

	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "a1", Backend: "a1", NativeSkillsDirs: []string{native}},
	}
	agent := &model.Agent{ID: "a1", Backend: "a1"}
	model.ReplaceAgents(map[string]*model.Agent{"a1": agent}, []*model.Agent{agent})

	skill.ResetForTest()
	skill.Global().ScanAll()
}

func TestServeSkills_List(t *testing.T) {
	setupSkillsEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 6, resp.RefreshHours)
	require.Len(t, resp.Skills, 1)
	assert.Equal(t, "demo", resp.Skills[0].Name)
	// The listing has no agent in scope, so a native directory is reported as
	// "other" (relative to whom is what InjectedFor decides).
	assert.Equal(t, "other", resp.Skills[0].SourceKind)
	assert.Equal(t, "a1", resp.Skills[0].AgentID)
	// The UI shows the AI backend, not the agent id. Here the agent's backend
	// is also "a1", so it must be reported as such.
	assert.Equal(t, []string{"a1"}, resp.Skills[0].Backends)
	assert.Contains(t, resp.Skills[0].Path, "SKILL.md")
}

// A custom agent's ID can differ from its backend. The listing must report the
// BACKEND (what the UI renders as an icon+name), not the agent id.
func TestServeSkills_BackendsResolveThroughAgent(t *testing.T) {
	isolateSkillGlobals(t)

	root := t.TempDir()
	model.DataDir = root
	setSkillTestHome(t, t.TempDir())
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{}}

	native := filepath.Join(root, "native")
	writeSkillMD(t, filepath.Join(native, "demo"), "demo")

	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "my-custom-agent", Backend: "claude", NativeSkillsDirs: []string{native}},
	}
	agent := &model.Agent{ID: "my-custom-agent", Backend: "claude"}
	model.ReplaceAgents(map[string]*model.Agent{"my-custom-agent": agent}, []*model.Agent{agent})
	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Skills, 1)
	assert.Equal(t, "my-custom-agent", resp.Skills[0].AgentID)
	assert.Equal(t, []string{"claude"}, resp.Skills[0].Backends,
		"the backend (not the agent id) is what the UI renders")
}

// A shared (.agents/skills) skill belongs to no single backend, so it must
// carry neither an agent id nor a backend roster — the UI labels it "generic".
func TestServeSkills_SharedHasNoBackends(t *testing.T) {
	isolateSkillGlobals(t)

	root := t.TempDir()
	model.DataDir = root
	home := t.TempDir()
	setSkillTestHome(t, home)
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{}}

	shared := filepath.Join(home, skill.SharedSkillsDir)
	writeSkillMD(t, filepath.Join(shared, "generic"), "generic")

	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "claude", Backend: "claude", NativeSkillsDirs: []string{skill.SharedSkillsDir}},
		{ID: "codex", Backend: "codex", NativeSkillsDirs: []string{skill.SharedSkillsDir}},
	}
	model.ReplaceAgents(map[string]*model.Agent{
		"claude": {ID: "claude", Backend: "claude"},
		"codex":  {ID: "codex", Backend: "codex"},
	}, []*model.Agent{{ID: "claude", Backend: "claude"}, {ID: "codex", Backend: "codex"}})
	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Skills, 1)
	assert.True(t, resp.Skills[0].Shared)
	assert.Empty(t, resp.Skills[0].AgentID)
	assert.Empty(t, resp.Skills[0].Backends,
		"a shared skill must not carry the roster of backends that read the directory")
}

// A project skill (<project>/.agents/skills) is listed only for the requesting
// project: the cookie selects it, and another project's skills never appear.
func TestServeSkills_ListsCurrentProjectSkills(t *testing.T) {
	isolateSkillGlobals(t)
	model.DataDir = t.TempDir()
	setSkillTestHome(t, t.TempDir())
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{}}
	model.GetBackendRegistry()
	model.BackendRegistry = nil
	model.ReplaceAgents(nil, nil)
	skill.ResetForTest()
	skill.Global().ScanAll()

	projA := t.TempDir()
	projB := t.TempDir()
	writeSkillMD(t, filepath.Join(projA, ".agents", "skills", "a-skill"), "a-skill")
	writeSkillMD(t, filepath.Join(projB, ".agents", "skills", "b-skill"), "b-skill")

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	byName := map[string]skillInfoJSON{}
	for _, s := range resp.Skills {
		byName[s.Name] = s
	}
	require.Contains(t, byName, "a-skill", "the current project's skill must be listed")
	assert.Equal(t, "project", byName["a-skill"].SourceKind)
	assert.Empty(t, byName["a-skill"].AgentID)
	assert.Empty(t, byName["a-skill"].Backends)
	assert.NotContains(t, byName, "b-skill", "another project's skill must not be listed")
}

// Without a project cookie the listing is the global view: no project skills.
func TestServeSkills_NoProjectCookieOmitsProjectSkills(t *testing.T) {
	isolateSkillGlobals(t)
	model.DataDir = t.TempDir()
	setSkillTestHome(t, t.TempDir())
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{}}
	model.GetBackendRegistry()
	model.BackendRegistry = nil
	model.ReplaceAgents(nil, nil)
	skill.ResetForTest()
	skill.Global().ScanAll()

	proj := t.TempDir()
	writeSkillMD(t, filepath.Join(proj, ".agents", "skills", "p-skill"), "p-skill")

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	for _, s := range resp.Skills {
		assert.NotEqual(t, "p-skill", s.Name, "no project cookie means no project skills")
	}
}

func TestServeSkills_MethodNotAllowed(t *testing.T) {
	setupSkillsEnv(t)

	req := httptest.NewRequest(http.MethodPost, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeSkillsRefresh_PerRepoFailureIsNot5xx pins the contract that one
// unreachable repository does not fail the whole request: the other repos still
// synced, and the caller needs the per-repo reason inline.
func TestServeSkillsRefresh_PerRepoFailureIsNot5xx(t *testing.T) {
	setupSkillsEnv(t)

	// A slug pointing at a path that cannot be a git remote makes the sync fail
	// without needing network access.
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "file:///nonexistent/repo.git", Slug: "broken-repo"},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/skills/refresh", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsRefresh, req)

	require.Equal(t, http.StatusOK, w.Code, "a single repo failure must not be a server error")

	var resp skillsRefreshResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp.OK, "ok must reflect that something failed")
	assert.Contains(t, resp.Errors, "broken-repo")
	// The previously discovered skill is still reported: a failed sync must not
	// drop what was already found.
	assert.GreaterOrEqual(t, resp.SkillCount, 1)
}

func TestServeSkillsRefresh_NoReposSucceeds(t *testing.T) {
	setupSkillsEnv(t)

	req := httptest.NewRequest(http.MethodPost, "/api/skills/refresh", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsRefresh, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp skillsRefreshResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	assert.Empty(t, resp.Errors)
}

func TestServeSkillsRefresh_MethodNotAllowed(t *testing.T) {
	setupSkillsEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/api/skills/refresh", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsRefresh, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeSkillsRescan_RescansWithoutNetwork pins the pure-local rescan: a
// skill dropped into a directory by hand must be discovered immediately, with
// no git IO. The configured repo points at a path that cannot be a remote, so
// if rescan tried to clone/pull it would record an error — it must not.
func TestServeSkillsRescan_RescansWithoutNetwork(t *testing.T) {
	setupSkillsEnv(t)

	// A repo whose sync would fail; rescan must leave its state untouched.
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "file:///nonexistent/repo.git", Slug: "broken-repo"},
	}

	// Drop a new skill into the user directory AFTER the initial scan.
	userDir := model.ConfigInstance.Skills.Dirs[0]
	writeSkillMD(t, filepath.Join(userDir, "fresh"), "fresh")

	req := httptest.NewRequest(http.MethodPost, "/api/skills/rescan", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsRescan, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsRescanResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	assert.GreaterOrEqual(t, resp.SkillCount, 2, "the newly added skill must be discovered")

	// No network IO happened, so no sync state may have been written.
	assert.Zero(t, model.ConfigInstance.Skills.LastSyncAt,
		"rescan must not stamp a sync time")
	assert.Empty(t, model.ConfigInstance.Skills.LastError,
		"rescan must not record a sync error")
	assert.Empty(t, model.ConfigInstance.Skills.Repos[0].LastError)
}

func TestServeSkillsRescan_MethodNotAllowed(t *testing.T) {
	setupSkillsEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/api/skills/rescan", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsRescan, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeSkills_ListSortsByNameThenPath pins the deterministic ordering the
// UI relies on: primary by name, tie-broken by path so two skills sharing a
// name (one per source) do not shuffle between requests.
func TestServeSkills_ListSortsByNameThenPath(t *testing.T) {
	root := t.TempDir()
	isolateSkillGlobals(t)
	model.DataDir = root
	setSkillTestHome(t, t.TempDir())
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{}}

	// Two sources, each with a "zeta" skill; plus one "alpha". Different dirs
	// give the same-name entries distinct paths.
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	writeSkillMD(t, filepath.Join(dirA, "zeta"), "zeta")
	writeSkillMD(t, filepath.Join(dirB, "zeta"), "zeta")
	writeSkillMD(t, filepath.Join(dirA, "alpha"), "alpha")

	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		{ID: "a1", Backend: "a1", NativeSkillsDirs: []string{dirA, dirB}},
	}
	agent := &model.Agent{ID: "a1", Backend: "a1"}
	model.ReplaceAgents(map[string]*model.Agent{"a1": agent}, []*model.Agent{agent})
	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Skills, 3)

	// alpha first; the two zetas are adjacent and ordered by path.
	assert.Equal(t, "alpha", resp.Skills[0].Name)
	assert.Equal(t, "zeta", resp.Skills[1].Name)
	assert.Equal(t, "zeta", resp.Skills[2].Name)
	assert.Less(t, resp.Skills[1].Path, resp.Skills[2].Path,
		"same-name skills must be ordered by path so the list is stable")
}

// --- PersistSkillSyncState ---

// TestPersistSkillSyncState_WritesOutcome pins the happy path: the worker's
// result is mirrored into config.yaml (last_error, last_sync_at and the
// per-repo last_error), so the settings page shows it across restarts.
func TestPersistSkillSyncState_WritesOutcome(t *testing.T) {
	isolateSkillGlobals(t)

	model.DataDir = t.TempDir()
	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{
			Repos: []model.SkillRepo{
				{URL: "https://example.com/a.git", Slug: "a", LastError: "old"},
				{URL: "https://example.com/b.git", Slug: "b"},
			},
		},
	}

	// recordSyncResult populates the in-memory config before persisting, so
	// emulate that by setting the fields the writer reads.
	model.ConfigInstance.Skills.LastError = "boom"
	model.ConfigInstance.Skills.LastSyncAt = 1234
	model.ConfigInstance.Skills.Repos[0].LastError = "boom"

	require.NoError(t, PersistSkillSyncState(skill.SyncResult{SkillCount: 1}))

	// The YAML on disk must carry the sync state.
	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "last_sync_at")
	assert.Contains(t, string(data), "boom")
}

// TestPersistSkillSyncState_RestoresConfigOnWriteFailure pins the rollback
// branch: when the YAML write fails, the function returns the error AND leaves
// the in-memory config exactly as it was at entry (the snapshot restore), so a
// failed persist never leaves a half-updated view behind.
func TestPersistSkillSyncState_RestoresConfigOnWriteFailure(t *testing.T) {
	isolateSkillGlobals(t)

	// Point DataDir at a path that cannot be created (a file where a directory
	// is expected) so writeConfigYAML fails.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	model.DataDir = blocker

	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{
			LastError:  "at-entry",
			LastSyncAt: 7,
		},
	}

	err := PersistSkillSyncState(skill.SyncResult{})
	require.Error(t, err, "a failed write must surface")
	// The snapshot is taken at entry, so the config must be unchanged.
	assert.Equal(t, "at-entry", model.ConfigInstance.Skills.LastError)
	assert.Equal(t, int64(7), model.ConfigInstance.Skills.LastSyncAt)
}

// --- PATCH /api/config validation ---

func TestServeConfig_Patch_SkillsApplied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	isolateSkillGlobals(t)

	model.ConfigInstance = model.Config{}
	model.DataDir = t.TempDir()

	// The PATCH validator requires ABSOLUTE dirs, and a POSIX literal like
	// "/tmp/skills" is not absolute on Windows. Build the fixture with the host
	// separator so the request is valid everywhere.
	dirA := filepath.Join(t.TempDir(), "skills")
	dirB := filepath.Join(t.TempDir(), "more-skills")
	dirsJSON, err := json.Marshal([]string{dirA, dirB})
	require.NoError(t, err)
	body := fmt.Sprintf(
		`{"skills":{"dirs":%s,"refresh_hours":3,"repos":[{"url":"https://github.com/org/skills.git"}]}}`,
		dirsJSON,
	)
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code)

	assert.Equal(t, []string{dirA, dirB}, model.ConfigInstance.Skills.Dirs)
	assert.Equal(t, 3, model.ConfigInstance.Skills.RefreshHours)
	require.Len(t, model.ConfigInstance.Skills.Repos, 1)
	assert.Equal(t, "https://github.com/org/skills.git", model.ConfigInstance.Skills.Repos[0].URL)
	// A slug is derived so the checkout directory is stable.
	assert.NotEmpty(t, model.ConfigInstance.Skills.Repos[0].Slug)

	// Every field is hot-reloadable — no restart dialog.
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp["needs_restart"].(bool))
}

// Adding a local skill directory must make its skills visible immediately.
//
// The PATCH handler invalidates and rescans the registry (settings.go, the
// skills branch) precisely so a newly configured directory shows up without a
// restart or a manual sync. Without that rescan the config is persisted, the
// next GET /api/skills still lists the old sources, and the user sees an empty
// "已发现的技能" card until the server is restarted.
//
// This asserts the end-to-end contract rather than calling ScanAll by hand:
// PATCH the config, then GET the listing and require the new skill to be there.
func TestServeConfig_Patch_SkillsDirsTriggersScan(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	isolateSkillGlobals(t)

	root := t.TempDir()
	model.DataDir = root
	// Keep the scan deterministic: no native dirs, no shared ~/.agents/skills.
	setSkillTestHome(t, t.TempDir())
	model.BackendRegistry = []model.BackendSpec{}
	model.ReplaceAgents(nil, nil)
	model.ConfigInstance = model.Config{Skills: model.SkillsConfig{}}
	skill.ResetForTest()

	// A directory that does not exist yet at PATCH time, so the discovery
	// cannot have happened before it.
	newDir := filepath.Join(root, "added")
	writeSkillMD(t, filepath.Join(newDir, "fresh"), "fresh")

	dirsJSON, err := json.Marshal([]string{newDir})
	require.NoError(t, err)
	body := fmt.Sprintf(`{"skills":{"dirs":%s}}`, dirsJSON)
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	require.Equal(t, http.StatusOK, callHandler(ServeConfig, req).Code)

	// No manual ScanAll: the PATCH must have rescanned.
	listReq := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(listReq, model.SessionToken)
	w := callHandler(ServeSkills, listReq)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	names := make([]string, 0, len(resp.Skills))
	for _, s := range resp.Skills {
		names = append(names, s.Name)
	}
	assert.Contains(t, names, "fresh",
		"a directory added via PATCH must be scanned before the response returns")
}

// A relative directory is REJECTED for the global list. It used to be rooted at
// the user's home, so "my-skills" silently meant "~/my-skills" — a directory the
// user never picked, and one the field did not show afterwards. Only the
// per-project list (PUT /api/skills/project-dirs) resolves a bare name, where
// "inside this project" is the natural reading.
func TestServeConfig_Patch_SkillsRejectsRelativeDir(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	isolateSkillGlobals(t)

	model.ConfigInstance = model.Config{}
	model.DataDir = t.TempDir()

	req := httptest.NewRequest(http.MethodPatch, "/api/config",
		strings.NewReader(`{"skills":{"dirs":["my-skills"]}}`))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "SkillDirNotAbsolute")
	assert.Contains(t, w.Body.String(), "skills.dirs[0]")
	assert.Empty(t, model.ConfigInstance.Skills.Dirs,
		"a rejected patch must not be applied")
}

func TestServeConfig_Patch_SkillsRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty dir entry", `{"skills":{"dirs":[""]}}`},
		{"relative dir entry", `{"skills":{"dirs":["my-skills"]}}`},
		{"empty repo url", `{"skills":{"repos":[{"url":""}]}}`},
		{"malformed repo url", `{"skills":{"repos":[{"url":"::not a url::"}]}}`},
		{"negative refresh hours", `{"skills":{"refresh_hours":-1}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()
			isolateSkillGlobals(t)

			model.ConfigInstance = model.Config{}
			model.DataDir = t.TempDir()

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", tc.body)
		})
	}
}

// TestServeConfig_Patch_RepoTokenIsWriteOnly pins the write-only contract: the
// client never receives a token, so an entry without one must keep the stored
// token rather than silently clearing the credential.
func TestServeConfig_Patch_RepoTokenIsWriteOnly(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	isolateSkillGlobals(t)

	model.ConfigInstance = model.Config{}
	model.DataDir = t.TempDir()

	// First PATCH stores a token.
	body := `{"skills":{"repos":[{"url":"https://github.com/org/skills.git","token":"s3cret"}]}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	require.Equal(t, http.StatusOK, callHandler(ServeConfig, req).Code)
	require.Len(t, model.ConfigInstance.Skills.Repos, 1)
	require.Equal(t, "s3cret", model.ConfigInstance.Skills.Repos[0].Token)

	// A later PATCH of the same URL without a token must preserve it.
	body = `{"skills":{"repos":[{"url":"https://github.com/org/skills.git"}]}}`
	req = httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	require.Equal(t, http.StatusOK, callHandler(ServeConfig, req).Code)

	require.Len(t, model.ConfigInstance.Skills.Repos, 1)
	assert.Equal(t, "s3cret", model.ConfigInstance.Skills.Repos[0].Token,
		"an entry without a token must inherit the stored one, not clear it")
}

// TestServeConfig_Get_SkillsNeverLeaksToken pins that GET /api/config reports
// only whether a token exists.
func TestServeConfig_Get_SkillsNeverLeaksToken(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	isolateSkillGlobals(t)

	model.DataDir = t.TempDir()
	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{
			Dirs:  []string{"/tmp/skills"},
			Repos: []model.SkillRepo{{URL: "https://github.com/a/b.git", Slug: "b-1234", Token: "top-secret"}},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	assert.NotContains(t, w.Body.String(), "top-secret")

	var resp configResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Skills.Repos, 1)
	assert.True(t, resp.Skills.Repos[0].HasToken)
	assert.Equal(t, "b-1234", resp.Skills.Repos[0].Slug)
}

// TestServeSkills_SharedOmitsAgentID pins that a shared (.agents/skills) skill
// reports no agent id.
//
// The directory is read by several backends, so the id would be the roster of
// whoever declares the path — not the owner. Emitting it is what let the UI
// render shared skills as "Agent codex,copilot,dsh,…".
func TestServeSkills_SharedOmitsAgentID(t *testing.T) {
	isolateSkillGlobals(t)

	root := t.TempDir()
	model.DataDir = root
	// The shared directory resolves against $HOME, so isolate it and create the
	// real .agents/skills layout.
	home := t.TempDir()
	setSkillTestHome(t, home)
	model.ConfigInstance = model.Config{
		Skills: model.SkillsConfig{Dirs: []string{filepath.Join(root, "user")}},
	}

	sharedRoot := filepath.Join(home, skill.SharedSkillsDir)
	writeSkillMD(t, filepath.Join(sharedRoot, "shared-skill"), "shared-skill")
	// A genuine other-agent directory, which MUST still report its agent.
	otherDir := filepath.Join(root, "other-native")
	writeSkillMD(t, filepath.Join(otherDir, "other-skill"), "other-skill")

	model.GetBackendRegistry()
	model.BackendRegistry = []model.BackendSpec{
		// a1 reads the shared dir; a2 reads it too plus its own other-agent dir.
		{ID: "a1", Backend: "a1", NativeSkillsDirs: []string{skill.SharedSkillsDir}},
		{ID: "a2", Backend: "a2", NativeSkillsDirs: []string{skill.SharedSkillsDir, otherDir}},
	}
	model.ReplaceAgents(map[string]*model.Agent{
		"a1": {ID: "a1", Backend: "a1"},
		"a2": {ID: "a2", Backend: "a2"},
	}, []*model.Agent{{ID: "a1", Backend: "a1"}, {ID: "a2", Backend: "a2"}})
	skill.ResetForTest()
	// ServeSkills reads the registry; it does not scan. Trigger the scan the way
	// the startup path does.
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Skills []struct {
			Name    string `json:"name"`
			Shared  bool   `json:"shared"`
			AgentID string `json:"agent_id"`
		} `json:"skills"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	type row struct {
		shared  bool
		agentID string
	}
	byName := map[string]row{}
	for _, s := range resp.Skills {
		byName[s.Name] = row{s.Shared, s.AgentID}
	}

	require.Contains(t, byName, "shared-skill")
	assert.True(t, byName["shared-skill"].shared)
	assert.Empty(t, byName["shared-skill"].agentID,
		"a shared skill must not name the backends that read the directory")

	// The other agent's own directory still identifies its agent.
	require.Contains(t, byName, "other-skill")
	assert.False(t, byName["other-skill"].shared)
	assert.Equal(t, "a2", byName["other-skill"].agentID)
}

// writeSkillMD creates dir/SKILL.md with the given skill name.
func writeSkillMD(t *testing.T, dir, name string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: "+name+"\ndescription: d\n---\n"), 0o644))
}

// TestServeSkills_ReportsShadowedAndSkipped pins the two explainability fields:
// when two skills share a name the listing marks the losing row, and a
// skill-shaped directory that failed to parse is reported instead of vanishing.
func TestServeSkills_ReportsShadowedAndSkipped(t *testing.T) {
	setupSkillsEnv(t)

	userDir := filepath.Join(model.DataDir, "user")
	// Same name as the native "demo": the user dir wins (own > user > other),
	// so the native row must be marked as shadowed.
	writeSkillMD(t, filepath.Join(userDir, "demo"), "demo")
	// A directory with a SKILL.md that cannot be loaded.
	require.NoError(t, os.MkdirAll(filepath.Join(userDir, "broken"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(userDir, "broken", "SKILL.md"),
		[]byte("---\nname: broken\n---\n"), 0o644))

	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	byPath := map[string]skillInfoJSON{}
	for _, s := range resp.Skills {
		byPath[s.Path] = s
	}
	userPath := filepath.Join(userDir, "demo", "SKILL.md")
	require.Contains(t, byPath, userPath)
	assert.Empty(t, byPath[userPath].ShadowedBy, "the winning row must not be marked")

	var shadowed *skillInfoJSON
	for _, s := range resp.Skills {
		if s.Name == "demo" && s.Path != userPath {
			row := s
			shadowed = &row
		}
	}
	require.NotNil(t, shadowed, "both copies must be listed")
	assert.Equal(t, userPath, shadowed.ShadowedBy)

	require.Len(t, resp.Skipped, 1)
	assert.Equal(t, skill.SkipMissingDescription, resp.Skipped[0].Reason)
	assert.Contains(t, resp.Skipped[0].Path, "broken")
}

// setupSkillRepoDB gives the test an in-memory projects table, which is what
// scopes a project repo to a stable id.
func setupSkillRepoDB(t *testing.T) {
	t.Helper()
	db, err := testfixtures.InMemoryDB()
	require.NoError(t, err)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
}

// A project repo is reported under project_repos for its own project only; the
// global list stays global and another project's repos never leak in.
func TestServeSkills_ProjectReposScoped(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	projA := t.TempDir()
	projB := t.TempDir()
	idA, err := store.ProjectIDForPath(projA)
	require.NoError(t, err)
	idB, err := store.ProjectIDForPath(projB)
	require.NoError(t, err)

	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "https://example.invalid/global.git", Slug: "global-repo"},
		{URL: "https://example.invalid/a.git", Slug: "a-repo", ProjectID: idA},
		{URL: "https://example.invalid/b.git", Slug: "b-repo", ProjectID: idB},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, idA, resp.ProjectID)
	require.Len(t, resp.Repos, 1, "the global list holds global repos only")
	assert.Equal(t, "global-repo", resp.Repos[0].Slug)
	require.Len(t, resp.ProjectRepos, 1, "only the requesting project's repos are reported")
	assert.Equal(t, "a-repo", resp.ProjectRepos[0].Slug)
}

// PUT replaces the requesting project's list wholesale while keeping the global
// list and every other project's repos byte for byte.
func TestServeSkillsProjectRepos_ReplacesOnlyThisProject(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	projA := t.TempDir()
	projB := t.TempDir()
	idA, err := store.ProjectIDForPath(projA)
	require.NoError(t, err)
	idB, err := store.ProjectIDForPath(projB)
	require.NoError(t, err)

	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "https://example.invalid/global.git", Slug: "global-repo"},
		{URL: "https://example.invalid/a0.git", Slug: "a0", ProjectID: idA},
		{URL: "https://example.invalid/a1.git", Slug: "a1", ProjectID: idA, Token: "keep-me"},
		{URL: "https://example.invalid/b1.git", Slug: "b1", ProjectID: idB},
	}

	// a0 is dropped from the payload, a1 is kept without a token (must inherit),
	// a2 is new.
	body := `{"repos":[{"url":"https://example.invalid/a1.git"},{"url":"https://example.invalid/a2.git"}]}`
	req := httptest.NewRequest(http.MethodPut, "/api/skills/project-repos", strings.NewReader(body))
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkillsProjectRepos, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Slugs are derived from the URL when the client omits them, so match on URL.
	byURL := map[string]model.SkillRepo{}
	for _, r := range model.ConfigInstance.Skills.Repos {
		byURL[r.URL] = r
	}
	require.Contains(t, byURL, "https://example.invalid/global.git", "global repos are untouched")
	assert.Equal(t, int64(0), byURL["https://example.invalid/global.git"].ProjectID)
	require.Contains(t, byURL, "https://example.invalid/b1.git", "another project's repos are untouched")
	assert.Equal(t, idB, byURL["https://example.invalid/b1.git"].ProjectID)
	assert.NotContains(t, byURL, "https://example.invalid/a0.git", "a repo removed from this project is gone")
	require.Contains(t, byURL, "https://example.invalid/a1.git")
	assert.Equal(t, "keep-me", byURL["https://example.invalid/a1.git"].Token,
		"an entry without a token inherits the stored one for the same URL")
	require.Contains(t, byURL, "https://example.invalid/a2.git")
	assert.Equal(t, idA, byURL["https://example.invalid/a2.git"].ProjectID,
		"the new entry is scoped to the project")

	// The scope must survive the config write, or the next sync would turn
	// every project repo into a global one.
	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "project_id")
}

// Without a project there is nothing to scope to: the endpoint refuses.
func TestServeSkillsProjectRepos_RequiresProject(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	req := httptest.NewRequest(http.MethodPut, "/api/skills/project-repos", strings.NewReader(`{"repos":[]}`))
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsProjectRepos, req)
	assert.GreaterOrEqual(t, w.Code, http.StatusBadRequest)
	assert.Empty(t, model.ConfigInstance.Skills.Repos)
}

// A project directory is reported under project_dirs for its own project only;
// the global dirs list stays global and another project's entry never leaks.
func TestServeSkills_ProjectDirsScoped(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	projA := t.TempDir()
	idA, err := store.ProjectIDForPath(projA)
	require.NoError(t, err)

	model.ConfigInstance.Skills.Dirs = []string{"/global/skills"}
	model.ConfigInstance.Skills.ProjectDirs = []model.SkillDir{
		{Path: "/a/skills", ProjectID: idA},
		{Path: "/b/skills", ProjectID: 999},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, []string{"/global/skills"}, resp.Dirs, "the global list holds global dirs only")
	assert.Equal(t, []string{"/a/skills"}, resp.ProjectDirs,
		"only the requesting project's dirs are reported")
}

// PUT replaces the requesting project's directory list wholesale while keeping
// the global dirs and every other project's entries.
func TestServeSkillsProjectDirs_ReplacesOnlyThisProject(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	projA := t.TempDir()
	projB := t.TempDir()
	// The replacement targets must exist: the endpoint refuses a directory
	// that is not there (it would scan as empty forever).
	require.NoError(t, os.MkdirAll(filepath.Join(projA, "new1"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projA, "new2"), 0o755))
	idA, err := store.ProjectIDForPath(projA)
	require.NoError(t, err)
	idB, err := store.ProjectIDForPath(projB)
	require.NoError(t, err)

	model.ConfigInstance.Skills.Dirs = []string{"/global/skills"}
	model.ConfigInstance.Skills.ProjectDirs = []model.SkillDir{
		{Path: filepath.Join(projA, "old"), ProjectID: idA},
		{Path: filepath.Join(projB, "kept"), ProjectID: idB},
	}

	// Marshal, never concatenate: a Windows path is full of backslashes and a
	// hand-built JSON string turns them into invalid escapes (400 InvalidRequestBody).
	payload, err := json.Marshal(map[string][]string{
		"dirs": {filepath.Join(projA, "new1"), filepath.Join(projA, "new2")},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, "/api/skills/project-dirs", strings.NewReader(string(payload)))
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkillsProjectDirs, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Equal(t, []string{"/global/skills"}, model.ConfigInstance.Skills.Dirs,
		"global dirs are untouched")
	require.Len(t, model.ConfigInstance.Skills.ProjectDirs, 3)
	assert.Equal(t, filepath.Join(projB, "kept"), model.ConfigInstance.Skills.ProjectDirs[0].Path,
		"another project's entry is untouched")
	assert.Equal(t, idB, model.ConfigInstance.Skills.ProjectDirs[0].ProjectID)
	// The handler normalizes what it stores (Abs + EvalSymlinks), and on Windows
	// t.TempDir() hands out the 8.3 short form while resolution returns the long
	// one — compare against the same normalization instead of the raw temp path.
	newPath := model.NormalizeProjectPath(filepath.Join(projA, "new1"))
	assert.Equal(t, newPath, model.ConfigInstance.Skills.ProjectDirs[1].Path)
	assert.Equal(t, idA, model.ConfigInstance.Skills.ProjectDirs[1].ProjectID,
		"the new entries are scoped to the requesting project")

	// The change must reach config.yaml, or it would be lost on restart.
	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "project_dirs")
	assert.Contains(t, string(data), newPath)
}

// A relative path is resolved against the PROJECT root (the natural reading of
// a bare name in the per-project card), not rejected with an unactionable
// "invalid_value". A blank entry is still refused — it has no meaning.
func TestServeSkillsProjectDirs_ResolvesRelativeAgainstProjectRoot(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	proj := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(proj, "skills"), 0o755))
	if _, err := store.ProjectIDForPath(proj); err != nil {
		require.NoError(t, err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/skills/project-dirs",
		strings.NewReader(`{"dirs":["skills"]}`))
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, proj)
	w := callHandler(ServeSkillsProjectDirs, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Len(t, model.ConfigInstance.Skills.ProjectDirs, 1)
	assert.Equal(t, model.NormalizeProjectPath(filepath.Join(proj, "skills")),
		model.ConfigInstance.Skills.ProjectDirs[0].Path,
		"a bare name means the project's own directory, never the server CWD")
}

// A directory that does not exist would scan as empty forever and look like a
// silent no-op. It is rejected with a localized, named reason.
func TestServeSkillsProjectDirs_RejectsMissingDir(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	for _, body := range []string{
		`{"dirs":["/definitely/not/here"]}`,
		`{"dirs":[""]}`,
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/skills/project-dirs", strings.NewReader(body))
		withAuthCookie(req, model.SessionToken)
		withProjectCookie(req, t.TempDir())
		w := callHandler(ServeSkillsProjectDirs, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		assert.NotContains(t, w.Body.String(), "invalid_value",
			"the reason must be named and localizable, not the generic fallback")
	}
	assert.Empty(t, model.ConfigInstance.Skills.ProjectDirs)
}

// Without a project there is nothing to scope to: the endpoint refuses.
func TestServeSkillsProjectDirs_RequiresProject(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	req := httptest.NewRequest(http.MethodPut, "/api/skills/project-dirs", strings.NewReader(`{"dirs":[]}`))
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsProjectDirs, req)
	assert.GreaterOrEqual(t, w.Code, http.StatusBadRequest)
	assert.Empty(t, model.ConfigInstance.Skills.ProjectDirs)
}

// The global settings path owns only the global list: saving it must not
// unscoped the project repos it never saw.
func TestParseSkillRepos_KeepsProjectEntries(t *testing.T) {
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "https://example.invalid/g.git", Slug: "g"},
		{URL: "https://example.invalid/p.git", Slug: "p", ProjectID: 5, Token: "tok"},
	}

	got := parseSkillRepos([]any{map[string]any{"url": "https://example.invalid/g2.git"}})
	require.Len(t, got, 2)
	assert.Equal(t, "https://example.invalid/g2.git", got[0].URL)
	assert.Equal(t, int64(0), got[0].ProjectID)
	assert.Equal(t, "p", got[1].Slug)
	assert.Equal(t, int64(5), got[1].ProjectID)
	assert.Equal(t, "tok", got[1].Token)
}

// The config write must persist the MERGED repo list, not the client's
// global-only payload — otherwise a global save erases every project repo from
// config.yaml and they vanish on the next restart.
func TestMergeSkillReposIntoPatch_KeepsProjectEntries(t *testing.T) {
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "https://example.invalid/g.git", Slug: "g"},
		{URL: "https://example.invalid/p.git", Slug: "p", ProjectID: 5},
	}

	patch := map[string]any{
		"skills": map[string]any{
			"repos": []any{map[string]any{"url": "https://example.invalid/g.git"}},
		},
	}
	merged := mergeSkillReposIntoPatch(patch)

	skillsMap, ok := merged["skills"].(map[string]any)
	require.True(t, ok)
	entries, ok := skillsMap["repos"].([]any)
	require.True(t, ok)
	require.Len(t, entries, 2, "the project repo must survive the global write")
	last, ok := entries[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(5), last["project_id"])
}

// A malformed URL must not reach `git clone`: the project endpoint applies the
// same rule as the global list.
func TestServeSkillsProjectRepos_RejectsInvalidURL(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	proj := t.TempDir()
	_, err := store.ProjectIDForPath(proj)
	require.NoError(t, err)

	body := `{"repos":[{"url":"not a url"}]}`
	req := httptest.NewRequest(http.MethodPut, "/api/skills/project-repos", strings.NewReader(body))
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, proj)
	w := callHandler(ServeSkillsProjectRepos, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, model.ConfigInstance.Skills.Repos, "nothing is persisted")
}

// The refresh endpoint defaults to the GLOBAL repos: the settings page's global
// card must not pull — or report failures from — a repo that belongs to some
// project. `scope=project` opts the requesting project's list in on top.
func TestServeSkillsRefresh_DefaultScopeSkipsProjectRepos(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	projA := t.TempDir()
	idA, err := store.ProjectIDForPath(projA)
	require.NoError(t, err)
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "file:///nonexistent/global.git", Slug: "global-repo"},
		{URL: "file:///nonexistent/a.git", Slug: "a-repo", ProjectID: idA},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/skills/refresh", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkillsRefresh, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp skillsRefreshResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Contains(t, resp.Errors, "global-repo")
	assert.NotContains(t, resp.Errors, repoSyncKeyForTest(idA, "a-repo"),
		"a default refresh must not touch a project's repo")
}

// `scope=project` adds the requesting project's repos to the pass — and only
// that project's, so another project's failures cannot show up in this card.
func TestServeSkillsRefresh_ProjectScopeSyncsThatProjectOnly(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	projA := t.TempDir()
	projB := t.TempDir()
	idA, err := store.ProjectIDForPath(projA)
	require.NoError(t, err)
	idB, err := store.ProjectIDForPath(projB)
	require.NoError(t, err)
	model.ConfigInstance.Skills.Repos = []model.SkillRepo{
		{URL: "file:///nonexistent/global.git", Slug: "global-repo"},
		{URL: "file:///nonexistent/a.git", Slug: "a-repo", ProjectID: idA},
		{URL: "file:///nonexistent/b.git", Slug: "b-repo", ProjectID: idB},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/skills/refresh?scope=project", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	withProjectCookie(req, projA)
	w := callHandler(ServeSkillsRefresh, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp skillsRefreshResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Contains(t, resp.Errors, "global-repo",
		"a project pass also refreshes the shared repos")
	assert.Contains(t, resp.Errors, repoSyncKeyForTest(idA, "a-repo"))
	assert.NotContains(t, resp.Errors, repoSyncKeyForTest(idB, "b-repo"),
		"another project's repo must not be pulled")
}

// Without a project there is nothing to scope to; the endpoint must refuse
// rather than silently falling back to the global list.
func TestServeSkillsRefresh_ProjectScopeRequiresProject(t *testing.T) {
	setupSkillsEnv(t)
	setupSkillRepoDB(t)

	req := httptest.NewRequest(http.MethodPost, "/api/skills/refresh?scope=project", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsRefresh, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// repoSyncKeyForTest mirrors the worker's error key for a project repo. The
// format is part of the API surface (per-repo errors are keyed by scope+slug),
// so the test spells it out instead of importing the unexported helper.
func repoSyncKeyForTest(projectID int64, slug string) string {
	return "p" + strconv.FormatInt(projectID, 10) + "/" + slug
}

// attachAppHost 把应用托管指向指定目录，测试结束恢复。
//
// 这里不复用 setupAppHost：那个助手自己建一个临时 apps 目录，而技能扫描读的是
// {DataDir}/apps，两者必须是同一个目录，应用名才解析得到。
func attachAppHost(t *testing.T, appsDir string) {
	t.Helper()
	reg := apphost.NewRegistry(appsDir)
	require.NoError(t, reg.Reload())
	tokens, err := apphost.NewTokens()
	require.NoError(t, err)
	sup := apphost.NewSupervisor(reg, 20000, 20001)
	prev := appHost
	SetAppHost(&AppHostRuntime{Supervisor: sup, Registry: reg, Tokens: tokens})
	t.Cleanup(func() {
		sup.StopAll(context.Background())
		SetAppHost(prev)
	})
}

// 装应用等于装它带的技能：列表要报 source_kind=app，并把扫描器写的
// "app:<id>" 换成用户认得的应用名（设置页显示「应用 · 待办」）。
func TestServeSkills_AppSkillUsesAppName(t *testing.T) {
	setupSkillsEnv(t)

	appDir := filepath.Join(model.DataDir, "apps", "todo-app")
	require.NoError(t, os.MkdirAll(appDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, apphost.ManifestFileName),
		[]byte(`{"id":"todo-app","name":"待办"}`), 0o644))
	writeSkillMD(t, filepath.Join(appDir, "skills", "todo-guide"), "todo-guide")

	attachAppHost(t, filepath.Join(model.DataDir, "apps"))
	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	var found bool
	for _, s := range resp.Skills {
		if s.Name != "todo-guide" {
			continue
		}
		found = true
		assert.Equal(t, "app", s.SourceKind)
		assert.Equal(t, "待办", s.SourceLabel,
			"the listing must name the installed app, not its internal id")
	}
	assert.True(t, found, "app skill missing from the listing")
}

// ---- POST /api/skills/write（内置 MCP 的 skill_write 工具的落地接口） ----

// managedSkillEnv 给一次写技能测试备好数据目录和一个全局托管技能。
func managedSkillEnv(t *testing.T, name, content string) string {
	t.Helper()
	isolateSkillGlobals(t)
	model.DataDir = t.TempDir()
	setSkillTestHome(t, t.TempDir())
	model.ConfigInstance = model.Config{}
	dir := filepath.Join(model.DataDir, "self-improve", "skills", "global", name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func postSkillWrite(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/skills/write", bytes.NewReader(raw))
	return callHandler(ServeSkillsWrite, req)
}

// 局部替换真的落到文件上：走的是内置专家自带的 SkillWriteTool。
func TestServeSkillsWrite_PatchesManagedSkill(t *testing.T) {
	path := managedSkillEnv(t, "deploy",
		"---\nname: deploy\ndescription: Ship it.\n---\n\n## Steps\n\n- Run the release script.\n")

	w := postSkillWrite(t, map[string]any{
		"name":       "deploy",
		"old_string": "- Run the release script.",
		"new_string": "- Run the release script with --verify.",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(got), "--verify")
	assert.Contains(t, string(got), "## Steps", "只替换引用的那一处，别的不动")
}

// 工具的硬规则照样生效：old_string 不在文件里就拒绝，且文件不被改。
func TestServeSkillsWrite_RefusesABadQuote(t *testing.T) {
	path := managedSkillEnv(t, "deploy",
		"---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")

	w := postSkillWrite(t, map[string]any{
		"name":       "deploy",
		"old_string": "这句话根本不在文件里",
		"new_string": "随便写的",
	})
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "does not occur")

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n", string(got),
		"被拒之后文件必须原样不动")
}

// 新建默认关着（allow_create_skill=false），开了才能建：开关与内置专家那条路同一份。
func TestServeSkillsWrite_CreateFollowsAllowCreateSkill(t *testing.T) {
	managedSkillEnv(t, "placeholder",
		"---\nname: placeholder\ndescription: x\n---\n\n- step\n")

	body := map[string]any{
		"name":        "new-skill",
		"action":      "create",
		"description": "新建的技能",
		"body":        "## 步骤\n\n1. 做这个\n",
	}

	// 默认：allow_create_skill=false → 拒绝。
	w := postSkillWrite(t, body)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "allow_create_skill")
	_, err := os.Stat(filepath.Join(model.DataDir, "self-improve", "skills", "global", "new-skill"))
	assert.True(t, os.IsNotExist(err), "关着开关时不能建出目录")

	// 打开后同一次请求就成立。
	model.ConfigInstance.SelfImprove.AllowCreateSkill = true
	w = postSkillWrite(t, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	created, err := os.ReadFile(filepath.Join(model.DataDir, "self-improve", "skills", "global", "new-skill", "SKILL.md"))
	require.NoError(t, err)
	assert.Contains(t, string(created), "name: new-skill")
	assert.Contains(t, string(created), "## 步骤")
}

func TestServeSkillsWrite_MethodNotAllowed(t *testing.T) {
	managedSkillEnv(t, "deploy", "---\nname: deploy\ndescription: x\n---\n\n- step\n")
	req := httptest.NewRequest(http.MethodGet, "/api/skills/write", http.NoBody)
	w := callHandler(ServeSkillsWrite, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// ── POST /api/skills/delete ────────────────────────────────────────────────

// TestServeSkillsDelete_RemovesDeletableSkill pins the happy path: a skill in
// a user directory goes from disk, its market ledger row goes too, and the
// registry no longer lists it.
func TestServeSkillsDelete_RemovesDeletableSkill(t *testing.T) {
	setupSkillsEnv(t)
	openMarketLedgerDB(t, model.DataDir)

	userDir := model.ConfigInstance.Skills.Dirs[0]
	writeSkillMD(t, filepath.Join(userDir, "alpha"), "alpha")
	skill.ResetForTest()
	skill.Global().ScanAll()
	if _, err := store.WriteExec(`INSERT INTO market_installs
		(kind, local_key, source_id, item_id, version, hash, installed_at)
		VALUES ('skills', 'alpha', 's1', 'i1', '', '', 1)`); err != nil {
		t.Fatal(err)
	}

	body := `{"path":` + strconv.Quote(filepath.Join(userDir, "alpha", "SKILL.md")) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/skills/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsDelete, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	_, statErr := os.Stat(filepath.Join(userDir, "alpha"))
	assert.True(t, os.IsNotExist(statErr), "the skill directory must be removed")
	var count int
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM market_installs WHERE kind='skills' AND local_key='alpha'`).Scan(&count))
	assert.Zero(t, count, "the market ledger row must be dropped with the skill")
	for _, s := range skill.Global().AllForProject("") {
		assert.NotEqual(t, "alpha", s.Name)
	}
}

// TestServeSkillsDelete_RefusesReadOnlySource pins the 400 for a source that
// cannot be deleted here: an app-shipped skill is owned by its app.
func TestServeSkillsDelete_RefusesReadOnlySource(t *testing.T) {
	setupSkillsEnv(t)

	appSkill := filepath.Join(model.DataDir, "apps", "demo-app", "skills", "appskill")
	writeSkillMD(t, appSkill, "appskill")
	skill.ResetForTest()
	skill.Global().ScanAll()

	path := filepath.Join(appSkill, "SKILL.md")
	body := `{"path":` + strconv.Quote(path) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/skills/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsDelete, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	_, statErr := os.Stat(path)
	assert.NoError(t, statErr, "a refused delete must not touch the disk")
}

func TestServeSkillsDelete_UnknownPathIs404(t *testing.T) {
	setupSkillsEnv(t)

	body := `{"path":` + strconv.Quote(filepath.Join(model.DataDir, "nope", "SKILL.md")) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/skills/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsDelete, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeSkillsDelete_MethodNotAllowed(t *testing.T) {
	setupSkillsEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/api/skills/delete", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkillsDelete, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeSkills_ReportsDeletable pins the per-row flag the UI uses to decide
// whether to draw the delete button.
func TestServeSkills_ReportsDeletable(t *testing.T) {
	setupSkillsEnv(t)

	userDir := model.ConfigInstance.Skills.Dirs[0]
	writeSkillMD(t, filepath.Join(userDir, "mine"), "mine")
	skill.ResetForTest()
	skill.Global().ScanAll()

	req := httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp skillsListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	byName := map[string]skillInfoJSON{}
	for _, s := range resp.Skills {
		byName[s.Name] = s
	}
	assert.True(t, byName["mine"].Deletable, "a user-dir skill is deletable")
	assert.True(t, byName["demo"].Deletable, "an agent-native directory on this machine is deletable")

	// An app-shipped skill is owned by its app, never deleted from here.
	writeSkillMD(t, filepath.Join(model.DataDir, "apps", "demo-app", "skills", "appskill"), "appskill")
	skill.ResetForTest()
	skill.Global().ScanAll()
	req = httptest.NewRequest(http.MethodGet, "/api/skills", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeSkills, req)
	require.Equal(t, http.StatusOK, w.Code)
	resp = skillsListResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	for _, s := range resp.Skills {
		if s.Name == "appskill" {
			assert.False(t, s.Deletable, "an app skill is not deletable")
		}
	}
}
