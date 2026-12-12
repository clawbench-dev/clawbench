package skill

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
)

// makeGitRepo creates a small committed repository and returns its path.
func makeGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, body string) {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "hello")
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("add", "-A")
	run("commit", "-q", "-m", "init")
	return dir
}

func TestCloneRepoURLChecksOutIntoTheGivenDir(t *testing.T) {
	repo := makeGitRepo(t)
	dir := filepath.Join(t.TempDir(), "cache", "checkout")

	if err := CloneRepoURL(repo, "", dir); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("README missing after clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf(".git missing after clone: %v", err)
	}
}

func TestCloneRepoURLFailsOnBadRepo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "checkout")
	if err := CloneRepoURL(filepath.Join(t.TempDir(), "does-not-exist"), "", dir); err == nil {
		t.Fatal("cloning a missing repository must error")
	}
}

func TestMarketSkillsRoot(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })

	model.DataDir = ""
	if got := MarketSkillsRoot(); got != "" {
		t.Fatalf("empty DataDir root = %q", got)
	}
	model.DataDir = filepath.Join(t.TempDir(), "data")
	if got, want := MarketSkillsRoot(), filepath.Join(model.DataDir, "skills", "market"); got != want {
		t.Fatalf("root = %q, want %q", got, want)
	}
}

func TestCloneRepoURLFailsWhenParentIsAFile(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(blocker, "sub", "checkout")
	if err := CloneRepoURL("https://example.com/x.git", "", dir); err == nil {
		t.Fatal("a parent that is a file must make the clone fail")
	}
}
