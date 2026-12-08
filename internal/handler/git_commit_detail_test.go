package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runGit runs a git command in dir, failing the test on a non-zero exit.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v failed: %s", args, out)
}

// commitWithBody commits the current index with a subject and a message body.
func commitWithBody(t *testing.T, dir, subject, body string) {
	t.Helper()
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", subject, "-m", body)
}

// decodeCommitDetail issues GET /api/git/commit-detail and returns the payload.
func decodeCommitDetail(t *testing.T, projectDir, sha string) commitDetail {
	t.Helper()
	req := newRequest(t, http.MethodGet, "/api/git/commit-detail?sha="+sha, nil)
	withProjectCookie(req, projectDir)
	w := callHandler(ServeGitCommitDetail, req)
	assertOK(t, w)

	var detail commitDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	return detail
}

func TestServeGitCommitDetail_Success(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	// Two files: one modified by the commit, one added.
	createTestFile(t, env.ProjectDir, "changed.txt", "line1\nline2\n")
	gitCommitAll(t, env.ProjectDir, "chore: prepare")

	createTestFile(t, env.ProjectDir, "changed.txt", "line1 changed\nline2\nline3\n")
	createTestFile(t, env.ProjectDir, "added.txt", "a\n")
	commitWithBody(t, env.ProjectDir, "feat: 加两行", "第一段正文\n\n第二段正文，带 | 竖线和 \t 制表符")
	sha := getHeadSHA(t, env.ProjectDir)

	detail := decodeCommitDetail(t, env.ProjectDir, sha)

	assert.Equal(t, sha, detail.SHA)
	assert.Equal(t, "feat: 加两行", detail.Subject)
	// The body arrives whole, newlines and separators intact.
	assert.Equal(t, "第一段正文\n\n第二段正文，带 | 竖线和 \t 制表符", detail.Body)
	assert.Equal(t, "Test", detail.Author)
	assert.NotEmpty(t, detail.Date)
	assert.Contains(t, detail.Refs, "HEAD")
	assert.Contains(t, detail.Refs, "main")
	assert.Len(t, detail.Parents, 1)
	assert.False(t, detail.IsMerge)

	require.Len(t, detail.Files, 2)
	byPath := map[string]commitDetailFile{}
	for _, f := range detail.Files {
		byPath[f.Path] = f
	}
	added := byPath["added.txt"]
	assert.Equal(t, "A", added.Type)
	assert.Equal(t, 1, added.Added)
	assert.Equal(t, 0, added.Deleted)

	changed := byPath["changed.txt"]
	assert.Equal(t, "M", changed.Type)
	assert.Equal(t, 2, changed.Added)
	assert.Equal(t, 1, changed.Deleted)

	assert.Equal(t, 2, detail.TotalFiles)
	assert.Equal(t, 3, detail.Added)
	assert.Equal(t, 1, detail.Deleted)
}

func TestServeGitCommitDetail_RootCommitHasFiles(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	// initGitRepo makes exactly one commit — the root, which has no parent to
	// diff against. It must still list its files instead of coming back empty.
	req := newRequest(t, http.MethodGet, "/api/git/commit-detail?sha="+getHeadSHA(t, env.ProjectDir), nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGitCommitDetail, req)
	assertOK(t, w)

	var detail commitDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	assert.Empty(t, detail.Parents)
	require.Len(t, detail.Files, 1)
	assert.Equal(t, "README.md", detail.Files[0].Path)
	assert.Equal(t, "A", detail.Files[0].Type)
}

func TestServeGitCommitDetail_MergeCommitDiffsFirstParent(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	// Branch off, add a file there, then merge it back. A plain diff-tree on a
	// merge commit prints nothing, so the files must come from the first-parent
	// diff instead.
	runGit(t, env.ProjectDir, "checkout", "-b", "feature")
	createTestFile(t, env.ProjectDir, "feature.txt", "from feature\n")
	gitCommitAll(t, env.ProjectDir, "feat: branch work")
	runGit(t, env.ProjectDir, "checkout", "main")
	createTestFile(t, env.ProjectDir, "main-only.txt", "main\n")
	gitCommitAll(t, env.ProjectDir, "chore: main work")
	runGit(t, env.ProjectDir, "merge", "--no-ff", "feature", "-m", "merge feature")

	detail := decodeCommitDetail(t, env.ProjectDir, getHeadSHA(t, env.ProjectDir))

	assert.True(t, detail.IsMerge)
	assert.Len(t, detail.Parents, 2)
	assert.Equal(t, "merge feature", detail.Subject)

	paths := make([]string, 0, len(detail.Files))
	for _, f := range detail.Files {
		paths = append(paths, f.Path)
	}
	assert.Contains(t, paths, "feature.txt")
}

func TestServeGitCommitDetail_BinaryFileHasNoLineCounts(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	bin := filepath.Join(env.ProjectDir, "logo.bin")
	require.NoError(t, os.WriteFile(bin, []byte{0x00, 0x01, 0x02, 0x00}, 0o644))
	gitCommitAll(t, env.ProjectDir, "chore: add binary")

	detail := decodeCommitDetail(t, env.ProjectDir, getHeadSHA(t, env.ProjectDir))

	require.Len(t, detail.Files, 1)
	assert.Equal(t, "logo.bin", detail.Files[0].Path)
	assert.True(t, detail.Files[0].Binary)
	assert.Zero(t, detail.Files[0].Added)
	assert.Zero(t, detail.Files[0].Deleted)
	assert.Zero(t, detail.Added)
	assert.Zero(t, detail.Deleted)
}

func TestServeGitCommitDetail_CapsFileListButKeepsTotal(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	// One past the cap, so "more than the card shows" is exercised without
	// writing a thousand files.
	for i := range maxCommitDetailFiles + 1 {
		createTestFile(t, env.ProjectDir, fmt.Sprintf("bulk/f%d.txt", i), "x\n")
	}
	gitCommitAll(t, env.ProjectDir, "chore: bulk add")

	detail := decodeCommitDetail(t, env.ProjectDir, getHeadSHA(t, env.ProjectDir))

	assert.Len(t, detail.Files, maxCommitDetailFiles)
	assert.Equal(t, maxCommitDetailFiles+1, detail.TotalFiles)
}

func TestServeGitCommitDetail_MissingAndInvalidSHA(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	req := newRequest(t, http.MethodGet, "/api/git/commit-detail", nil)
	withProjectCookie(req, env.ProjectDir)
	assertStatus(t, callHandler(ServeGitCommitDetail, req), http.StatusBadRequest)

	req = newRequest(t, http.MethodGet, "/api/git/commit-detail?sha=not-a-sha;rm", nil)
	withProjectCookie(req, env.ProjectDir)
	assertStatus(t, callHandler(ServeGitCommitDetail, req), http.StatusBadRequest)
}

func TestServeGitCommitDetail_UnknownCommitIs404(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	req := newRequest(t, http.MethodGet, "/api/git/commit-detail?sha=deadbee", nil)
	withProjectCookie(req, env.ProjectDir)
	assertStatus(t, callHandler(ServeGitCommitDetail, req), http.StatusNotFound)
}

func TestServeGitCommitDetail_NotAGitRepo(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/git/commit-detail?sha=deadbee", nil)
	withProjectCookie(req, env.ProjectDir)
	assertStatus(t, callHandler(ServeGitCommitDetail, req), http.StatusBadRequest)
}

func TestServeGitCommitDetail_RejectsPost(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	initGitRepo(t, env.ProjectDir)

	req := newRequest(t, http.MethodPost, "/api/git/commit-detail?sha="+getHeadSHA(t, env.ProjectDir), nil)
	withProjectCookie(req, env.ProjectDir)
	assertStatus(t, callHandler(ServeGitCommitDetail, req), http.StatusMethodNotAllowed)
}

// The popover asks for one commit at a time: a missing or malformed sha, a
// project that is not a git repository, and a sha that does not exist are all
// answered without running git.
func TestServeGitCommitDetail_RejectsBadRequests(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// No sha at all.
	w := callHandler(ServeGitCommitDetail, projectCookie(newRequest(t, http.MethodGet, "/api/git/commit-detail", nil), env.ProjectDir))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing sha = %d", w.Code)
	}

	// A sha-shaped string that is not a sha.
	w = callHandler(ServeGitCommitDetail, projectCookie(newRequest(t, http.MethodGet, "/api/git/commit-detail?sha=not-a-sha", nil), env.ProjectDir))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid sha = %d", w.Code)
	}

	// A directory that is not a git repository.
	notRepo := t.TempDir()
	w = callHandler(ServeGitCommitDetail, projectCookie(newRequest(t, http.MethodGet, "/api/git/commit-detail?sha=0123456789abcdef0123456789abcdef01234567", nil), notRepo))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("not a repo = %d (%s)", w.Code, w.Body.String())
	}

	// Only GET is accepted.
	w = callHandler(ServeGitCommitDetail, projectCookie(newRequest(t, http.MethodPost, "/api/git/commit-detail", nil), env.ProjectDir))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", w.Code)
	}
}
