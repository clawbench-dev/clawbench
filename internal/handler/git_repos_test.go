package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitRun runs a git command inside dir and fails the test on error.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

// repoPaths maps a scan result to its project-relative paths.
func repoPaths(repos []gitRepoEntry) []string {
	paths := make([]string, 0, len(repos))
	for _, r := range repos {
		paths = append(paths, r.Path)
	}
	return paths
}

// --- scanGitRepos ---

func TestScanGitRepos_FindsRootAndNested(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root)

	nested := filepath.Join(root, "packages", "api")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	initGitRepo(t, nested)

	repos := scanGitRepos(root)

	require.Len(t, repos, 2)
	assert.Equal(t, ".", repos[0].Path)
	assert.Equal(t, filepath.Base(root), repos[0].Name)
	assert.Equal(t, "packages/api", repos[1].Path)
	assert.Equal(t, "api", repos[1].Name)
}

func TestScanGitRepos_RootNotARepo(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "alpha")
	second := filepath.Join(root, "beta")
	require.NoError(t, os.MkdirAll(first, 0o755))
	require.NoError(t, os.MkdirAll(second, 0o755))
	initGitRepo(t, first)
	initGitRepo(t, second)

	assert.Equal(t, []string{"alpha", "beta"}, repoPaths(scanGitRepos(root)))
}

func TestScanGitRepos_SkipsNoiseHiddenAndNestedRepos(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root)

	// Dependency and hidden directories are never entered.
	for _, dir := range []string{
		filepath.Join(root, "node_modules", "dep"),
		filepath.Join(root, ".cache", "dep"),
	} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		initGitRepo(t, dir)
	}

	// A repository inside another nested repository belongs to it, not to the
	// project: the scan stops at the outer one.
	outer := filepath.Join(root, "outer")
	require.NoError(t, os.MkdirAll(outer, 0o755))
	initGitRepo(t, outer)
	inner := filepath.Join(outer, "inner")
	require.NoError(t, os.MkdirAll(inner, 0o755))
	initGitRepo(t, inner)

	assert.Equal(t, []string{".", "outer"}, repoPaths(scanGitRepos(root)))
}

func TestScanGitRepos_EmptyProject(t *testing.T) {
	assert.Empty(t, scanGitRepos(t.TempDir()))
}

// --- ServeGitRepos ---

func TestServeGitRepos_ReturnsNestedRepos(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	initGitRepo(t, env.ProjectDir)
	nested := filepath.Join(env.ProjectDir, "lib")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	initGitRepo(t, nested)

	req := newRequest(t, http.MethodGet, "/api/git/repos", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGitRepos, req)

	assertOK(t, w)
	var resp struct {
		Repos []gitRepoEntry `json:"repos"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, []string{".", "lib"}, repoPaths(resp.Repos))
}

func TestServeGitRepos_MethodNotAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/git/repos", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGitRepos, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}

// --- requireGitRoot through a real handler ---

func TestServeGitProjectHistory_RepoParam(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// The project root is NOT a repository; only the nested one is. Without
	// ?repo= the handler reports "not git", with it the nested history.
	nested := filepath.Join(env.ProjectDir, "svc")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	initGitRepo(t, nested)
	require.NoError(t, os.WriteFile(filepath.Join(nested, "svc.go"), []byte("package svc"), 0o644))
	gitCommitAll(t, nested, "nested change")

	rootReq := newRequest(t, http.MethodGet, "/api/git/project-history", nil)
	withProjectCookie(rootReq, env.ProjectDir)
	rootW := callHandler(ServeGitProjectHistory, rootReq)
	assertOK(t, rootW)
	var rootResp struct {
		IsGit bool `json:"isGit"`
	}
	require.NoError(t, json.Unmarshal(rootW.Body.Bytes(), &rootResp))
	assert.False(t, rootResp.IsGit)

	nestedReq := newRequest(t, http.MethodGet, "/api/git/project-history?repo=svc", nil)
	withProjectCookie(nestedReq, env.ProjectDir)
	nestedW := callHandler(ServeGitProjectHistory, nestedReq)
	assertOK(t, nestedW)
	var nestedResp struct {
		IsGit   bool         `json:"isGit"`
		Commits []commitInfo `json:"commits"`
	}
	require.NoError(t, json.Unmarshal(nestedW.Body.Bytes(), &nestedResp))
	assert.True(t, nestedResp.IsGit)
	require.Len(t, nestedResp.Commits, 2)
	assert.Equal(t, "nested change", nestedResp.Commits[0].Msg)
}

func TestServeGitProjectHistory_RepoParamRejectsBadPaths(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	initGitRepo(t, env.ProjectDir)
	require.NoError(t, os.MkdirAll(filepath.Join(env.ProjectDir, "docs"), 0o755))

	for _, repo := range []string{"../outside", "docs", "does/not/exist"} {
		t.Run(repo, func(t *testing.T) {
			req := newRequest(t, http.MethodGet, "/api/git/project-history?repo="+repo, nil)
			withProjectCookie(req, env.ProjectDir)
			w := callHandler(ServeGitProjectHistory, req)
			assertStatus(t, w, http.StatusForbidden)
		})
	}
}

func TestServeGitBranches_RepoParam(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	initGitRepo(t, env.ProjectDir)
	nested := filepath.Join(env.ProjectDir, "tool")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	initGitRepo(t, nested)
	// A branch that exists only in the nested repository.
	gitRun(t, nested, "branch", "only-nested")

	req := newRequest(t, http.MethodGet, "/api/git/branches?repo=tool", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGitBranches, req)

	assertOK(t, w)
	var resp struct {
		IsGit    bool         `json:"isGit"`
		Branches []branchInfo `json:"branches"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.IsGit)
	names := make([]string, 0, len(resp.Branches))
	for _, b := range resp.Branches {
		names = append(names, b.Name)
	}
	assert.Contains(t, names, "only-nested")
}
