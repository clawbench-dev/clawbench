package projectdoc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRead_PicksFirstNonEmptyInOrder(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "AGENTS.md", "本项目用 pnpm。")
	write(t, dir, "README.md", "# 别的说明")

	got := Read(dir)
	if len(got) != 1 {
		t.Fatalf("expected one entry, got %d: %v", len(got), got)
	}
	if !strings.Contains(got[0], "本项目用 pnpm。") {
		t.Errorf("AGENTS.md should win over README.md, got %q", got[0])
	}
	if !strings.HasPrefix(got[0], "--- AGENTS.md ---\n") {
		t.Errorf("banner missing: %q", got[0])
	}
	if strings.Contains(got[0], "别的说明") {
		t.Errorf("files must not be stacked, got %q", got[0])
	}
}

func TestRead_FallsBackToReadme(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "README.md", "# 一个项目")

	name, text := Document(dir)
	if name != "README.md" {
		t.Errorf("name = %q, want README.md", name)
	}
	if text != "# 一个项目" {
		t.Errorf("text = %q", text)
	}
}

func TestRead_SkipsEmptyAndWhitespaceOnlyFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "AGENTS.md", "   \n\t\n")
	write(t, dir, "CLAUDE.md", "真正的规则")

	got := Read(dir)
	if len(got) != 1 || !strings.Contains(got[0], "真正的规则") {
		t.Fatalf("an empty AGENTS.md must be skipped, got %v", got)
	}
	if !strings.HasPrefix(got[0], "--- CLAUDE.md ---\n") {
		t.Errorf("banner should name the file that was read: %q", got[0])
	}
}

func TestRead_NoFilesReturnsNil(t *testing.T) {
	if got := Read(t.TempDir()); got != nil {
		t.Errorf("expected nil for a project with no context file, got %v", got)
	}
	if got := Read(""); got != nil {
		t.Errorf("expected nil for an empty path, got %v", got)
	}
}

func TestRead_TruncatesAtMaxBytes(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "AGENTS.md", strings.Repeat("字", MaxBytes))

	_, text := Document(dir)
	if len(text) != MaxBytes {
		t.Errorf("text length = %d, want capped at %d", len(text), MaxBytes)
	}
}
