package handler

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type dirTreeNode struct {
	Name     string        `json:"name"`
	Type     string        `json:"type"`
	Symlink  bool          `json:"symlink"`
	Children []dirTreeNode `json:"children"`
}

type dirTreeResp struct {
	Items     []dirTreeNode `json:"items"`
	Count     int           `json:"count"`
	Truncated bool          `json:"truncated"`
}

func TestServeDirTree_NestedChildren(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	createTestFile(t, env.ProjectDir, "web/src/main.ts", "x")
	createTestFile(t, env.ProjectDir, "README.md", "x")

	req := newRequest(t, http.MethodGet, "/api/dir/tree", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)

	var out dirTreeResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	// web + README.md + src + main.ts
	assert.Equal(t, 4, out.Count)
	assert.False(t, out.Truncated)
	require.Len(t, out.Items, 2)
	assert.Equal(t, "web", out.Items[0].Name)
	require.Len(t, out.Items[0].Children, 1)
	assert.Equal(t, "src", out.Items[0].Children[0].Name)
}

func TestServeDirTree_PrunesNoiseAndHidden(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	createTestFile(t, env.ProjectDir, "visible.txt", "x")
	createTestFile(t, env.ProjectDir, ".env", "x")
	createTestFile(t, env.ProjectDir, "node_modules/pkg/index.js", "x")
	createTestFile(t, env.ProjectDir, ".git/config", "x")

	// Hidden off (default): only the visible file.
	req := newRequest(t, http.MethodGet, "/api/dir/tree", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	var out dirTreeResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Items, 1)
	assert.Equal(t, "visible.txt", out.Items[0].Name)

	// Hidden on: dotfiles come back, the noise directories never do.
	req = newRequest(t, http.MethodGet, "/api/dir/tree?hidden=1", nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeDirTree, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	names := make([]string, 0, len(out.Items))
	for _, it := range out.Items {
		names = append(names, it.Name)
	}
	assert.Contains(t, names, ".env")
	assert.NotContains(t, names, ".git")
	assert.NotContains(t, names, "node_modules")
}

func TestServeDirTree_TruncatesAtBudget(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	createTestFile(t, env.ProjectDir, "a.txt", "x")
	createTestFile(t, env.ProjectDir, "b.txt", "x")
	createTestFile(t, env.ProjectDir, "c.txt", "x")

	req := newRequest(t, http.MethodGet, "/api/dir/tree?max=2", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	var out dirTreeResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.True(t, out.Truncated)
	assert.Equal(t, 2, out.Count)
	assert.Len(t, out.Items, 2)
}

func TestServeDirTree_DoesNotFollowSymlinkedDirectory(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	require.NoError(t, os.MkdirAll(filepath.Join(env.ProjectDir, "real"), 0o755))
	createTestFile(t, env.ProjectDir, "real/inner.txt", "x")
	if err := os.Symlink(filepath.Join(env.ProjectDir, "real"), filepath.Join(env.ProjectDir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	req := newRequest(t, http.MethodGet, "/api/dir/tree", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	var out dirTreeResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))

	var link *dirTreeNode
	for i := range out.Items {
		if out.Items[i].Name == "link" {
			link = &out.Items[i]
		}
	}
	require.NotNil(t, link, "symlinked dir must be listed")
	assert.True(t, link.Symlink)
	assert.Empty(t, link.Children, "symlinked dirs are listed but not descended into")
}

func TestServeDirTree_RejectsFile(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	createTestFile(t, env.ProjectDir, "a.txt", "x")

	req := newRequest(t, http.MethodGet, "/api/dir/tree?path=a.txt", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// A project-EXTERNAL absolute directory (the file manager browses those) must
// load: the bulk tree is used by tree mode's expand-all probe, and it used to
// trim the leading slash off an absolute path and resolve it inside the
// project (so list mode worked and tree mode showed "failed to load").
func TestServeDirTree_ExternalAbsolutePath(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	createTestFile(t, env.WatchDir, "outside/sub/a.txt", "x")

	req := newRequest(t, http.MethodGet,
		"/api/dir/tree?path="+url.QueryEscape(filepath.Join(env.WatchDir, "outside")), nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)

	var out dirTreeResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Items, 1)
	assert.Equal(t, "sub", out.Items[0].Name)
	require.Len(t, out.Items[0].Children, 1)
	assert.Equal(t, "a.txt", out.Items[0].Children[0].Name)
}

// An absolute path outside every configured root stays forbidden.
//
// The outside directory is a temp dir of its own rather than a Unix-only path
// like "/etc": on Windows "/etc" is not absolute (no volume), so it fell into
// the project-relative branch and answered 400 instead of 403.
func TestServeDirTree_ExternalOutsideRootsForbidden(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	outside := canonPath(t.TempDir())
	req := newRequest(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape(outside), nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}
