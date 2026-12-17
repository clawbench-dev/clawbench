package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 生成器由 build.sh / CI 在 `go build` 之前跑，`main` 本身只有「解析参数 →
// 调 generate → 报一行结果 / 失败退出」三件事。这几件事只在子进程里看得见，
// 所以按 internal/cmd/genbackendimports 的同款做法 re-exec 自己。
func TestMain(m *testing.M) {
	if os.Getenv("GENSHIPPEDSKILLS_AS_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func runAsChild(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^$"}, args...)...)
	cmd.Env = append(os.Environ(), "GENSHIPPEDSKILLS_AS_MAIN=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0
	}
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, "output: %s", out)
	return string(out), exitErr.ExitCode()
}

func TestMain_WritesAndReportsChapterCount(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "clawbench-user-guide")
	require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "chat.md"), []byte("# 对话\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "git.md"), []byte("# Git\n"), 0o644))

	stdout, code := runAsChild(t, "-src", src, "-out", out)
	require.Zero(t, code, stdout)
	require.Contains(t, stdout, "genshippedskills: wrote "+out+" (2 chapters from "+src+")")
	require.FileExists(t, filepath.Join(out, "SKILL.md"))
	require.FileExists(t, filepath.Join(out, "chat.md"))
}

// 源目录没有 README.md：报错写到 stderr 并以 1 退出（不能悄悄生成空技能）。
func TestMain_FailsWithNonZeroOnMissingIndex(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "chat.md"), []byte("# 对话\n"), 0o644))

	out, code := runAsChild(t, "-src", src, "-out", filepath.Join(t.TempDir(), "out"))
	require.Equal(t, 1, code, out)
	require.Contains(t, out, "genshippedskills:")
	require.Contains(t, out, "README.md")
}
