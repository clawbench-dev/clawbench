package stats

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// 夹具本体在 internal/handlertest（各功能插件共用）。这里保留同名薄包装，
// 是为了让测试函数体不必改写——它们从 handler 包搬过来时就是这个形状。
type testEnv = handlertest.Env

func setupTestEnv(t *testing.T) (*testEnv, func()) {
	t.Helper()
	env, teardown := handlertest.Setup(t)
	// 完整生产 schema 之外，用量统计的查询还 LEFT JOIN agents。
	for _, ddl := range []string{handlertest.FullSchema, dbschema.AgentDDL, dbschema.UsageMonitorsDDL} {
		_, err := store.WriteExec(ddl)
		require.NoError(t, err)
	}
	return env, teardown
}

func newRequest(t *testing.T, method, path string) *http.Request {
	return handlertest.NewRequest(t, method, path, nil)
}

func callHandler(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	return handlertest.Call(handler, req)
}

func withProjectCookie(req *http.Request, projectPath string) *http.Request {
	return handlertest.WithProjectCookie(req, projectPath)
}

func createTestFile(t *testing.T, projectDir, relPath, content string) {
	handlertest.CreateFile(t, projectDir, relPath, content)
}

func decodeRespJSON(t *testing.T, body io.Reader, target any) {
	t.Helper()
	if err := json.NewDecoder(body).Decode(target); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
}

// isolateGitEnv points HOME and XDG_CONFIG_HOME at a temp dir so git reads no
// developer config (moved from handler/file_ignored_test.go with the git stats
// tests).
func isolateGitEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
}

// initGitRepo creates a git repository with one commit on branch "main"
// (moved from handler/git_test.go with the git stats tests).
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@test.com")
	run("config", "user.name", "Test")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0o644))
	run("add", ".")
	run("commit", "-m", "initial commit")

	cmd := exec.Command("git", "symbolic-ref", "--short", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)
	if current := strings.TrimSpace(string(out)); current != "main" {
		run("branch", "-m", current, "main")
	}
}

// gitAdd stages paths in the repository at dir.
func gitAdd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"add"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add %v failed: %v\n%s", args, err, out)
	}
}

// gitCommitAll stages everything and commits with message.
func gitCommitAll(t *testing.T, dir, message string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command git %v failed: %v\n%s", args, err, out)
		}
	}
	run("add", ".")
	run("commit", "-m", message)
}
