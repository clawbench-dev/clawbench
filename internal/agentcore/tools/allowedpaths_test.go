package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// AllowedPaths widens the fence from one directory to a set. The tests below pin
// the three things that make the set usable AND still a fence:
//
//   - an entry that names a directory allows anything under it;
//   - an entry that names a file allows that file and nothing else;
//   - the set does NOT become a second base for relative paths.
//
// The failure mode is silent in both directions (a fence that lets everything
// through is as bad as one that refuses the work it was told it could do), so
// each half is asserted explicitly.

func TestAllowedPaths_DirectoryAllowsItsContents(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	if err := os.WriteFile(filepath.Join(extra, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := Env{Root: root, ConfineToWorkDir: true, AllowedPaths: []string{root, extra}}

	// The working directory still works…
	if _, err := env.resolve("a.txt"); err != nil {
		t.Fatalf("a path inside Root must still resolve: %v", err)
	}
	// …and so does the extra directory, by absolute path.
	if _, err := env.resolve(filepath.Join(extra, "a.txt")); err != nil {
		t.Fatalf("a path inside an allowed directory must resolve: %v", err)
	}
}

func TestAllowedPaths_OutsideTheSetIsStillRefused(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	outside := t.TempDir()

	env := Env{Root: root, ConfineToWorkDir: true, AllowedPaths: []string{root, extra}}

	if _, err := env.resolve(filepath.Join(outside, "secret.txt")); err == nil {
		t.Fatal("a path outside every allowed entry must be refused")
	} else if !strings.Contains(err.Error(), "outside") {
		t.Fatalf("the error must say the path is outside, got %v", err)
	}
}

// TestAllowedPaths_FileEntryAllowsOnlyThatFile pins the difference between a
// directory entry and a file entry: a file entry is "this file", not "this
// file's directory".
func TestAllowedPaths_FileEntryAllowsOnlyThatFile(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	allowedFile := filepath.Join(extra, "AGENTS.md")
	if err := os.WriteFile(allowedFile, []byte("rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(extra, "other.md")
	if err := os.WriteFile(sibling, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := Env{Root: root, ConfineToWorkDir: true, AllowedPaths: []string{root, allowedFile}}

	if _, err := env.resolve(allowedFile); err != nil {
		t.Fatalf("the allowed file itself must resolve: %v", err)
	}
	if _, err := env.resolve(sibling); err == nil {
		t.Fatal("a sibling of an allowed FILE must not be reachable: the entry is the file, not its directory")
	}
}

// TestAllowedPaths_RelativeStaysAnchoredToRoot pins that a second allowed entry
// does not become a second base for relative paths. "src/x.gp" must mean
// root/src/x.go, never extra/src/x.go — two bases would make the argument
// ambiguous.
func TestAllowedPaths_RelativeStaysAnchoredToRoot(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()

	env := Env{Root: root, ConfineToWorkDir: true, AllowedPaths: []string{root, extra}}

	got, err := env.resolve("src/x.go")
	if err != nil {
		t.Fatalf("a relative path inside Root must resolve: %v", err)
	}
	want := filepath.Join(root, "src", "x.go")
	if got != want {
		t.Fatalf("a relative path must resolve against Root only: got %q want %q", got, want)
	}
}

// TestAllowedPaths_EmptyFallsBackToRoot pins backward compatibility: an Env
// that never sets AllowedPaths keeps the single-directory fence it had before.
func TestAllowedPaths_EmptyFallsBackToRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	env := Env{Root: root, ConfineToWorkDir: true}

	if _, err := env.resolve("a.txt"); err != nil {
		t.Fatalf("a path inside Root must resolve with an empty set: %v", err)
	}
	if _, err := env.resolve(filepath.Join(outside, "x.txt")); err == nil {
		t.Fatal("with an empty set Root is the only allowed directory")
	}
}

// TestAllowedPaths_SymlinkOutOfTheSetIsRefused pins the symlink escape against a
// SET, the same hole the single-directory fence had: an allowed directory
// holding a link that points outside must not become a way out.
func TestAllowedPaths_SymlinkOutOfTheSetIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	root := t.TempDir()
	extra := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(extra, "resources")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	env := Env{Root: root, ConfineToWorkDir: true, AllowedPaths: []string{root, extra}}

	if _, err := env.resolve(filepath.Join(extra, "resources", "secret.txt")); err == nil {
		t.Fatal("a symlink inside an allowed directory that points out of the set must be refused")
	}
}

// TestAllowedPaths_ReachesTheTool pins that the set is used by a real tool, not
// just by the resolver: a read of an allowed extra file succeeds, and the same
// read of a file outside the set is refused.
func TestAllowedPaths_ReachesTheTool(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "here.txt"), []byte("here"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(extra, "readable.txt")
	if err := os.WriteFile(allowed, []byte("readable"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := filepath.Join(extra, "refused.txt")
	if err := os.WriteFile(refused, []byte("refused"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := Env{Root: root, ConfineToWorkDir: true, AllowedPaths: []string{root, allowed}}

	res := mustRun(t, ReadTool{}, env, map[string]any{"path": allowed})
	if res.IsError {
		t.Fatalf("reading an allowed file outside Root must work: %q", res.Text)
	}
	res = mustRun(t, ReadTool{}, env, map[string]any{"path": refused})
	if !res.IsError {
		t.Fatalf("reading a file outside the set must be refused, got %q", res.Text)
	}
}
