package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newIgnoreRepo lays out a fake git repository and returns its root.
//
// Tests use one t.TempDir() per repository because the gitignore package caches
// matchers by repository root; a fresh root per test is a fresh matcher.
//
//	.git/                       (only the marker directory matters)
//	.gitignore                  vendor/ *.log build/ !keep.log
//	build/gen.go                "needle"  ignored
//	vendor/dep.go               "needle"  ignored
//	app.log                     "needle"  ignored
//	keep.log                    "needle"  re-included by the negation
//	src/main.go                 "needle"
//	sub/.gitignore              local.txt
//	sub/local.txt               "needle"  ignored by the nested file
//	sub/other.txt               "needle"
func newIgnoreRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".gitignore":     "vendor/\n*.log\nbuild/\n!keep.log\n",
		"build/gen.go":   "// needle\n",
		"vendor/dep.go":  "// needle\n",
		"app.log":        "needle\n",
		"keep.log":       "needle\n",
		"src/main.go":    "// needle\n",
		"sub/.gitignore": "local.txt\n",
		"sub/local.txt":  "needle\n",
		"sub/other.txt":  "needle\n",
	})
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("create .git: %v", err)
	}
	return root
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

// grepRun runs the grep tool with a fixed pattern and returns its output.
func grepRun(t *testing.T, env Env, args map[string]any) string {
	t.Helper()
	args["pattern"] = "needle"
	res := mustRun(t, GrepTool{}, env, args)
	if res.IsError {
		t.Fatalf("grep failed: %s", res.Text)
	}
	return res.Text
}

// TestGrepRespectsGitignore pins that a search over a directory skips what git
// ignores: vendored and generated subtrees are pruned, ignored files are not
// read, and a negation re-includes its file.
func TestGrepRespectsGitignore(t *testing.T) {
	root := newIgnoreRepo(t)
	out := grepRun(t, Env{Root: root}, map[string]any{})

	for _, want := range []string{"src/main.go", "keep.log", "sub/other.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %s in results, got:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"vendor/dep.go", "build/gen.go", "app.log", "sub/local.txt"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("%s is ignored but was searched:\n%s", unwanted, out)
		}
	}
}

// TestGrepExplicitIgnoredFile pins that naming an ignored file directly still
// searches it: the caller pointed at that exact file.
func TestGrepExplicitIgnoredFile(t *testing.T) {
	root := newIgnoreRepo(t)
	out := grepRun(t, Env{Root: root}, map[string]any{"path": "app.log"})
	if !strings.Contains(out, "app.log:1: needle") {
		t.Fatalf("explicitly named ignored file was not searched: %s", out)
	}
}

// TestGrepExplicitIgnoredDirStillFiltered pins the other half of the rule: a
// directory named explicitly has its CONTENTS filtered by .gitignore, so the
// subtree root does not become a hole in the filter.
func TestGrepExplicitIgnoredDirStillFiltered(t *testing.T) {
	root := newIgnoreRepo(t)
	out := grepRun(t, Env{Root: root}, map[string]any{"path": "sub"})
	if !strings.Contains(out, "sub/other.txt") {
		t.Fatalf("expected sub/other.txt, got: %s", out)
	}
	if strings.Contains(out, "sub/local.txt") {
		t.Fatalf("nested .gitignore did not apply to an explicit directory: %s", out)
	}
}

// TestGlobRespectsGitignore pins that a listing prunes ignored directories and
// omits ignored files, while a negation still lists its file.
func TestGlobRespectsGitignore(t *testing.T) {
	root := newIgnoreRepo(t)
	res := mustRun(t, GlobTool{}, Env{Root: root}, map[string]any{"pattern": "**/*"})
	if res.IsError {
		t.Fatalf("glob failed: %s", res.Text)
	}
	for _, want := range []string{"src/main.go", "keep.log", "sub/other.txt"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("expected %s in listing, got:\n%s", want, res.Text)
		}
	}
	for _, unwanted := range []string{"vendor/", "build/", "app.log", "sub/local.txt"} {
		if strings.Contains(res.Text, unwanted) {
			t.Errorf("%s is ignored but was listed:\n%s", unwanted, res.Text)
		}
	}
}

// TestGrepGlobWithoutGitignoreUnchanged pins that a plain directory (no .git)
// still has every file found: without a repository the matcher is nil and the
// hard-coded skip list is the only filter.
func TestGrepGlobWithoutGitignoreUnchanged(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".gitignore": "*.log\nout/\n",
		"app.log":    "needle\n",
		"out/x.go":   "// needle\n",
	})
	// No .git directory: the .gitignore file present here must have no effect.
	out := grepRun(t, Env{Root: root}, map[string]any{})
	for _, want := range []string{"app.log", "out/x.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %s outside a repository, got: %s", want, out)
		}
	}

	res := mustRun(t, GlobTool{}, Env{Root: root}, map[string]any{"pattern": "**/*"})
	for _, want := range []string{"app.log", "out/x.go"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("expected %s in listing outside a repository, got: %s", want, res.Text)
		}
	}
}
