//go:build !windows

package ai

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixturePrefix creates a fake Termux prefix with a working shell and points
// termuxPrefix / argv[0] / HOME at it for the duration of the test.
func fixturePrefix(t *testing.T) (prefix string, bin string) {
	t.Helper()
	prefix = t.TempDir()
	bin = filepath.Join(prefix, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// The wrapper's shell only needs to be a POSIX shell that execs the script
	// with quoted args — which is what libtermux-exec hands over to on a real
	// device. Link the host's /bin/sh as the fixture's $PREFIX/bin/sh.
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skipf("no /bin/sh: %v", err)
	}
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}
	origPrefix := termuxPrefix
	origArgs := os.Args
	origHome := os.Getenv("HOME")
	t.Cleanup(func() {
		termuxPrefix = origPrefix
		os.Args = origArgs
		_ = os.Setenv("HOME", origHome)
	})
	termuxPrefix = prefix
	t.Setenv("PREFIX", prefix)
	os.Args = []string{filepath.Join(bin, "clawbench"), "serve"}
	_ = os.Setenv("HOME", filepath.Join(t.TempDir(), "home"))
	return prefix, bin
}

// writeScript writes an executable script and returns its path.
func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// termuxEnvShebang returns a "#!" line whose interpreter path is missing on
// this host, so the rewrite branch is deterministic regardless of whether the
// machine happens to have /usr/bin/env (CI Linux images usually do).
func missingEnvShebang() string {
	return "#!/nonexistent/env node\n"
}

// The reported case: a CLI whose shebang points at /usr/bin/env, which does
// not exist under Termux, must be rewritten to run through the Termux shell
// with the script path and every argument quoted.
func TestTermux_ResolvesMissingEnvShebangToShell(t *testing.T) {
	prefix, bin := fixturePrefix(t)
	script := writeScript(t, bin, "codebuddy", missingEnvShebang())

	path, args := resolveTermuxCommand("codebuddy", []string{"--acp", "arg with 'quote'"}, []string{"PATH=" + bin})
	wantShell := filepath.Join(prefix, "bin", "sh")
	if path != wantShell {
		t.Fatalf("path = %q, want %q", path, wantShell)
	}
	if len(args) != 3 || args[0] != wantShell || args[1] != "-c" {
		t.Fatalf("args = %v, want [%s -c ...]", args, wantShell)
	}
	wantCmd := "exec '" + script + "' '--acp' " + shellQuote("arg with 'quote'")
	if args[2] != wantCmd {
		t.Fatalf("command = %q, want %q", args[2], wantCmd)
	}
}

// The rewritten command must really run the script with its arguments through
// the wrapper's shell quoting.
func TestTermux_WrappedCommandExecutesScriptWithArgs(t *testing.T) {
	_, bin := fixturePrefix(t)
	// Run the wrapper on the fixture shell directly: resolve a script whose
	// shebang is missing (to get the wrapper), then point the wrapper at a
	// /bin/sh script to verify quoting end to end.
	script := writeScript(t, bin, "agent", missingEnvShebang())
	path, args := resolveTermuxCommand("agent", []string{"a b", "c'd"}, []string{"PATH=" + bin})
	if path == script {
		t.Fatal("expected the command to be rewritten, got the direct script path")
	}
	writeScript(t, bin, "agent", "#!/bin/sh\nprintf '%s|%s\\n' \"$1\" \"$2\"\n")
	out, err := exec.Command(path, args[1:]...).Output()
	if err != nil {
		t.Fatalf("run wrapped command: %v", err)
	}
	if strings.TrimSpace(string(out)) != "a b|c'd" {
		t.Fatalf("output = %q, want %q", strings.TrimSpace(string(out)), "a b|c'd")
	}
}

// A script whose interpreter exists (e.g. an absolute Termux shebang like
// opencode's) must keep the direct spawn — no shell in between.
func TestTermux_KeepsDirectSpawnWhenInterpreterExists(t *testing.T) {
	_, bin := fixturePrefix(t)
	writeScript(t, bin, "opencode", "#!/bin/sh\nexit 0\n")
	path, args := resolveTermuxCommand("opencode", []string{"--acp"}, []string{"PATH=" + bin})
	if path != "opencode" || len(args) != 1 || args[0] != "--acp" {
		t.Fatalf("got %q %v, want direct spawn", path, args)
	}
}

// Outside Termux the command is never rewritten, even for a missing
// interpreter — a missing interpreter there stays a real ENOENT.
func TestTermux_NoRewriteOutsideTermux(t *testing.T) {
	origArgs := os.Args
	origHome := os.Getenv("HOME")
	t.Cleanup(func() {
		os.Args = origArgs
		_ = os.Setenv("HOME", origHome)
	})
	os.Args = []string{"/usr/local/bin/clawbench"}
	_ = os.Setenv("HOME", "/root")
	dir := t.TempDir()
	writeScript(t, dir, "agent", missingEnvShebang())

	path, args := resolveTermuxCommand("agent", []string{"--acp"}, []string{"PATH=" + dir})
	if path != "agent" || len(args) != 1 {
		t.Fatalf("got %q %v, want untouched", path, args)
	}
}

// A bare binary (no #! header) is never rewritten, even on Termux.
func TestTermux_BinaryIsUntouched(t *testing.T) {
	_, bin := fixturePrefix(t)
	writeScript(t, bin, "agent", "\x7fELF\n")
	path, args := resolveTermuxCommand("agent", nil, []string{"PATH=" + bin})
	if path != "agent" || len(args) != 0 {
		t.Fatalf("got %q %v, want untouched", path, args)
	}
}
