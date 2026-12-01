//go:build linux

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// These tests exercise the install/uninstall/status flows. Everything that
// would touch the real machine — /etc, systemd, the caller's HOME, the actual
// executable — is routed through the package-level seams in service.go, so the
// tests can run as an ordinary user in CI without a live systemd.

// stubServiceSeams replaces every seam with a safe default and restores them
// afterwards. Individual tests override the ones they care about.
func stubServiceSeams(t *testing.T) {
	t.Helper()
	origEuid, origExec, origHome := geteuid, executablePath, userHomeDir
	origStdin, origContainer := serviceStdin, isContainer
	origRun, origRunEnv := runCommand, runCommandWithEnv
	origPin := pinServiceBinary
	origDataDir, origManaged := model.DataDir, model.ManagedByEmbedder
	origSystemDir := systemUnitDir

	t.Cleanup(func() {
		geteuid, executablePath, userHomeDir = origEuid, origExec, origHome
		serviceStdin, isContainer = origStdin, origContainer
		runCommand, runCommandWithEnv = origRun, origRunEnv
		pinServiceBinary = origPin
		model.DataDir, model.ManagedByEmbedder = origDataDir, origManaged
		systemUnitDir = origSystemDir
	})

	geteuid = func() int { return 1000 }
	executablePath = func() (string, error) { return "/usr/local/bin/clawbench", nil }
	userHomeDir = func() (string, error) { return t.TempDir(), nil }
	serviceStdin = strings.NewReader("")
	isContainer = func() bool { return false }
	runCommand = func(string, ...string) (string, error) { return "", nil }
	// The env-aware variant must honor the runCommand stub too: whether the
	// real user-manager environment exists depends on the machine running the
	// test, and a test must not shell out to a real systemctl.
	runCommandWithEnv = func(_ []string, name string, args ...string) (string, error) {
		return runCommand(name, args...)
	}
	pinServiceBinary = func(string, string) error { return nil }
	model.DataDir = t.TempDir()
	model.ManagedByEmbedder = false
	// Never let a test see (or delete) the real /etc/systemd/system.
	systemUnitDir = t.TempDir()
}

// captureStd runs fn with stdout and stderr redirected to a pipe and returns
// everything written. fmt reads os.Stdout/os.Stderr on every call, so swapping
// the package vars is enough.
func captureStd(t *testing.T, fn func()) string {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout, os.Stderr = w, w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	os.Stdout, os.Stderr = origOut, origErr
	return <-done
}

// ---------- usage / dispatch ----------

func TestPrintServiceUsage_ListsEveryAction(t *testing.T) {
	out := captureStd(t, printServiceUsage)
	for _, want := range []string{"install", "uninstall", "status", "--binary"} {
		if !strings.Contains(out, want) {
			t.Errorf("usage output missing %q:\n%s", want, out)
		}
	}
}

func TestRunServiceCommand_HelpVariantsExitZero(t *testing.T) {
	stubServiceSeams(t)
	for _, args := range [][]string{nil, {"help"}, {"--help"}, {"-h"}} {
		var code int
		captureStd(t, func() { code = RunServiceCommand(args) })
		if code != 0 {
			t.Errorf("RunServiceCommand(%v) = %d, want 0", args, code)
		}
	}
}

// ---------- hasSystemd ----------

func TestHasSystemd(t *testing.T) {
	stubServiceSeams(t)

	var calls [][]string
	runCommand = func(name string, args ...string) (string, error) {
		calls = append(calls, append([]string{name}, args...))
		return "", nil
	}
	if !hasSystemd(true) {
		t.Error("hasSystemd(system) should be true when systemctl answers")
	}
	if !hasSystemd(false) {
		t.Error("hasSystemd(user) should be true when systemctl answers")
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 probes, got %d", len(calls))
	}
	if got := strings.Join(calls[0], " "); got != "systemctl show-environment" {
		t.Errorf("system probe = %q", got)
	}
	if got := strings.Join(calls[1], " "); got != "systemctl --user show-environment" {
		t.Errorf("user probe = %q", got)
	}

	runCommand = func(string, ...string) (string, error) { return "", errors.New("no systemd") }
	if hasSystemd(true) || hasSystemd(false) {
		t.Error("hasSystemd must be false when systemctl fails")
	}
}

// A non-login shell (ssh host cmd, cron) has no XDG_RUNTIME_DIR, so
// `systemctl --user` cannot find the bus and fails even though the user
// manager is fine. The probe must supply the well-known location instead of
// concluding "no user-level systemd" and falling back to /etc.
func TestUserManagerEnv(t *testing.T) {
	stubServiceSeams(t)
	orig := userManagerBus
	t.Cleanup(func() { userManagerBus = orig })

	t.Run("supplies XDG_RUNTIME_DIR from the bus socket", func(t *testing.T) {
		dir := t.TempDir()
		bus := filepath.Join(dir, "bus")
		if err := os.WriteFile(bus, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		userManagerBus = func() string { return bus }
		t.Cleanup(func() { userManagerBus = orig })
		t.Setenv("XDG_RUNTIME_DIR", "")
		got := userManagerEnv()
		if len(got) != 1 || got[0] != "XDG_RUNTIME_DIR="+dir {
			t.Fatalf("env = %v, want XDG_RUNTIME_DIR=%s", got, dir)
		}
	})

	t.Run("stays out of the way when the shell already has it", func(t *testing.T) {
		userManagerBus = func() string { return filepath.Join(t.TempDir(), "bus") }
		t.Cleanup(func() { userManagerBus = orig })
		t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
		if got := userManagerEnv(); got != nil {
			t.Errorf("env = %v, want nil", got)
		}
	})

	t.Run("no bus socket means no user manager", func(t *testing.T) {
		userManagerBus = func() string { return filepath.Join(t.TempDir(), "absent") }
		t.Cleanup(func() { userManagerBus = orig })
		t.Setenv("XDG_RUNTIME_DIR", "")
		if got := userManagerEnv(); got != nil {
			t.Errorf("env = %v, want nil", got)
		}
	})

	t.Run("the probe passes the env to systemctl", func(t *testing.T) {
		dir := t.TempDir()
		bus := filepath.Join(dir, "bus")
		if err := os.WriteFile(bus, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		userManagerBus = func() string { return bus }
		t.Cleanup(func() { userManagerBus = orig })
		t.Setenv("XDG_RUNTIME_DIR", "")
		var gotEnv []string
		var gotArgs []string
		runCommandWithEnv = func(env []string, name string, args ...string) (string, error) {
			gotEnv, gotArgs = env, append([]string{name}, args...)
			return "", nil
		}
		if !hasSystemd(false) {
			t.Fatal("the user probe should succeed")
		}
		if len(gotEnv) != 1 || gotEnv[0] != "XDG_RUNTIME_DIR="+dir {
			t.Errorf("env = %v", gotEnv)
		}
		if strings.Join(gotArgs, " ") != "systemctl --user show-environment" {
			t.Errorf("args = %v", gotArgs)
		}
	})
}

// ---------- resolveServiceBinary ----------

func TestResolveServiceBinary(t *testing.T) {
	stubServiceSeams(t)
	exe := "/usr/local/bin/clawbench"

	t.Run("no override pins the running binary", func(t *testing.T) {
		gotExe, gotPin, versioned, code := resolveServiceBinary(nil)
		if code != 0 || gotExe != exe || gotPin != exe || versioned {
			t.Fatalf("got (%q, %q, %v, %d)", gotExe, gotPin, versioned, code)
		}
	})

	t.Run("no override on an npm install is flagged versioned", func(t *testing.T) {
		npmBin := "/home/u/.local/share/clawbench/npm/lib/node_modules/@xulongzhe/clawbench-linux-x64/bin/clawbench"
		executablePath = func() (string, error) { return npmBin, nil }
		t.Cleanup(func() { executablePath = func() (string, error) { return exe, nil } })
		t.Setenv("CLAWBENCH_BINARY_PATH", "")
		t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", "")
		gotExe, gotPin, versioned, code := resolveServiceBinary(nil)
		if code != 0 || gotExe != npmBin || gotPin != npmBin || !versioned {
			t.Fatalf("got (%q, %q, %v, %d)", gotExe, gotPin, versioned, code)
		}
	})

	t.Run("executable lookup failure", func(t *testing.T) {
		executablePath = func() (string, error) { return "", errors.New("nope") }
		t.Cleanup(func() { executablePath = func() (string, error) { return exe, nil } })
		var code int
		captureStd(t, func() { _, _, _, code = resolveServiceBinary(nil) })
		if code != 1 {
			t.Errorf("code = %d, want 1", code)
		}
	})

	binDir := t.TempDir()
	exec := filepath.Join(binDir, "clawbench")
	if err := os.WriteFile(exec, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(binDir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("--binary with an executable file", func(t *testing.T) {
		gotExe, gotPin, versioned, code := resolveServiceBinary([]string{"--binary", exec})
		if code != 0 || gotExe != exe || gotPin != exec || versioned {
			t.Fatalf("got (%q, %q, %v, %d)", gotExe, gotPin, versioned, code)
		}
	})

	t.Run("--binary inside node_modules is pinned but flagged versioned", func(t *testing.T) {
		versionedDir := filepath.Join(binDir, "node_modules", "clawbench", "bin")
		if err := os.MkdirAll(versionedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		vBin := filepath.Join(versionedDir, "clawbench")
		if err := os.WriteFile(vBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, gotPin, versioned, code := resolveServiceBinary([]string{"--binary", vBin})
		if code != 0 || gotPin != vBin || !versioned {
			t.Fatalf("got (%q, %v, %d), want the path flagged versioned", gotPin, versioned, code)
		}
	})

	t.Run("--binary= form and -b form", func(t *testing.T) {
		for _, args := range [][]string{{"--binary=" + exec}, {"-b", exec}} {
			_, gotPin, _, code := resolveServiceBinary(args)
			if code != 0 || gotPin != exec {
				t.Errorf("args %v: got (%q, %d)", args, gotPin, code)
			}
		}
	})

	t.Run("refusals", func(t *testing.T) {
		cases := []struct {
			name string
			args []string
		}{
			{"missing file", []string{"--binary", filepath.Join(binDir, "absent")}},
			{"not executable", []string{"--binary", plain}},
			{"unresolvable path", []string{"--binary", filepath.Join(binDir, "a", "b")}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var code int
				captureStd(t, func() { _, _, _, code = resolveServiceBinary(tc.args) })
				if code != 1 {
					t.Errorf("code = %d, want 1", code)
				}
			})
		}
	})
}

// resolveRealExecutable is how `clawbench service install` run through the npm
// launcher finds the platform binary: os.Executable only sees node, and the
// launcher passes the real path down in the environment.
func TestResolveRealExecutable(t *testing.T) {
	stubServiceSeams(t)
	dir := t.TempDir()
	realBin := filepath.Join(dir, "clawbench")
	if err := os.WriteFile(realBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("CLAWBENCH_BINARY_PATH wins", func(t *testing.T) {
		t.Setenv("CLAWBENCH_BINARY_PATH", realBin)
		t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", "")
		got, err := resolveRealExecutable()
		if err != nil || got != realBin {
			t.Fatalf("got (%q, %v), want %q", got, err, realBin)
		}
	})

	t.Run("platform bin dir falls back to <dir>/clawbench", func(t *testing.T) {
		t.Setenv("CLAWBENCH_BINARY_PATH", "")
		t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", dir)
		got, err := resolveRealExecutable()
		if err != nil || got != realBin {
			t.Fatalf("got (%q, %v), want %q", got, err, realBin)
		}
	})

	t.Run("a stale or bogus path is ignored", func(t *testing.T) {
		t.Setenv("CLAWBENCH_BINARY_PATH", filepath.Join(dir, "gone"))
		t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", filepath.Join(dir, "nowhere"))
		got, err := resolveRealExecutable()
		if err != nil || got != "/usr/local/bin/clawbench" {
			t.Fatalf("got (%q, %v), want the os.Executable fallback", got, err)
		}
	})

	t.Run("a non-executable file is ignored", func(t *testing.T) {
		plain := filepath.Join(dir, "plain")
		if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CLAWBENCH_BINARY_PATH", plain)
		t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", "")
		got, err := resolveRealExecutable()
		if err != nil || got != "/usr/local/bin/clawbench" {
			t.Fatalf("got (%q, %v), want the os.Executable fallback", got, err)
		}
	})
}

// ---------- pickServiceScope ----------

func TestPickServiceScope(t *testing.T) {
	stubServiceSeams(t)

	t.Run("no systemd at all", func(t *testing.T) {
		runCommand = func(string, ...string) (string, error) { return "", errors.New("down") }
		var code int
		out := captureStd(t, func() { _, code = pickServiceScope(false) })
		if code != 1 || !strings.Contains(out, "systemd") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})

	t.Run("only the user scope answers", func(t *testing.T) {
		runCommand = func(_ string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "--user" {
				return "", nil
			}
			return "", errors.New("no system manager")
		}
		system, code := pickServiceScope(false)
		if code != 0 || system {
			t.Errorf("got (%v, %d), want (false, 0)", system, code)
		}
	})

	t.Run("only the system scope answers", func(t *testing.T) {
		runCommand = func(_ string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "--user" {
				return "", errors.New("no user manager")
			}
			return "", nil
		}
		var system bool
		var code int
		out := captureStd(t, func() { system, code = pickServiceScope(false) })
		if code != 0 || !system {
			t.Errorf("got (%v, %d), want (true, 0)", system, code)
		}
		// Falling back to the system scope writes under /etc and needs sudo;
		// an unprivileged user has to be told that is what is about to happen.
		if !strings.Contains(out, "系统级") || !strings.Contains(out, "sudo") {
			t.Errorf("a non-root fallback to the system scope must say so:\n%s", out)
		}
	})

	t.Run("root is not told about a fallback", func(t *testing.T) {
		runCommand = func(_ string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "--user" {
				return "", errors.New("no user manager")
			}
			return "", nil
		}
		var system bool
		var code int
		out := captureStd(t, func() { system, code = pickServiceScope(true) })
		if code != 0 || !system {
			t.Errorf("got (%v, %d), want (true, 0)", system, code)
		}
		if strings.Contains(out, "提示：") {
			t.Errorf("root needs no fallback warning:\n%s", out)
		}
	})

	t.Run("root never gets asked", func(t *testing.T) {
		// Both managers answer, but a root shell has no user manager of its
		// own to install into, so the prompt is skipped and system wins.
		runCommand = func(string, ...string) (string, error) { return "", nil }
		var system bool
		var code int
		captureStd(t, func() { system, code = pickServiceScope(true) })
		if code != 0 || !system {
			t.Errorf("got (%v, %d), want (true, 0)", system, code)
		}
	})

	t.Run("both answer and the user chooses", func(t *testing.T) {
		runCommand = func(string, ...string) (string, error) { return "", nil }
		for stdin, want := range map[string]bool{"y\n": true, "n\n": false} {
			serviceStdin = strings.NewReader(stdin)
			var system bool
			captureStd(t, func() { system, _ = pickServiceScope(false) })
			if system != want {
				t.Errorf("stdin %q: system = %v, want %v", stdin, system, want)
			}
		}
	})
}

// ---------- resolveServiceIdentity ----------

func TestResolveServiceIdentity(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }

	t.Run("unreadable HOME", func(t *testing.T) {
		userHomeDir = func() (string, error) { return "", errors.New("no home") }
		t.Cleanup(func() { userHomeDir = func() (string, error) { return home, nil } })
		var code int
		captureStd(t, func() { _, _, code = resolveServiceIdentity(true) })
		if code != 1 {
			t.Errorf("code = %d, want 1", code)
		}
	})

	t.Run("user scope has no User=", func(t *testing.T) {
		gotHome, gotUser, code := resolveServiceIdentity(false)
		if code != 0 || gotHome != home || gotUser != "" {
			t.Errorf("got (%q, %q, %d)", gotHome, gotUser, code)
		}
	})

	t.Run("system scope resolves SUDO_USER's home", func(t *testing.T) {
		t.Setenv("SUDO_USER", "alice")
		runCommand = func(_ string, args ...string) (string, error) {
			if len(args) == 2 && args[0] == "passwd" && args[1] == "alice" {
				return "alice:x:1000:1000::/home/alice:/bin/bash", nil
			}
			return "", errors.New("unexpected")
		}
		gotHome, gotUser, code := resolveServiceIdentity(true)
		if code != 0 || gotUser != "alice" || gotHome != "/home/alice" {
			t.Errorf("got (%q, %q, %d)", gotHome, gotUser, code)
		}
	})

	// Guessing the home directory here is worse than stopping: the unit would
	// run as this user but read/write root's home, so it starts with an empty
	// data directory it may not even be allowed to write.
	t.Run("system scope refuses when the user's home cannot be resolved", func(t *testing.T) {
		t.Setenv("SUDO_USER", "")
		t.Setenv("USER", "bob")
		runCommand = func(string, ...string) (string, error) { return "", errors.New("no getent") }
		var code int
		out := captureStd(t, func() { _, _, code = resolveServiceIdentity(true) })
		if code != 1 || !strings.Contains(out, "bob") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})

	t.Run("system scope defaults to root", func(t *testing.T) {
		t.Setenv("SUDO_USER", "")
		t.Setenv("USER", "")
		_, gotUser, code := resolveServiceIdentity(true)
		if code != 0 || gotUser != "root" {
			t.Errorf("user = %q, code = %d", gotUser, code)
		}
	})
}

// ---------- install ----------

// Installing with sudo must derive the data directory from the account the
// unit will run as, not from the sudo'd process. Pinning /root/.clawbench makes
// the service start against an empty directory it may not even be allowed to
// write, and the user's real data looks lost.
func TestRunServiceInstall_SudoPinsTheRealUsersHome(t *testing.T) {
	stubServiceSeams(t)
	geteuid = func() int { return 0 } // root: system scope, no scope prompt
	model.DataDir = ""                // no explicit --data-dir
	userHomeDir = func() (string, error) { return "/root", nil }
	t.Setenv("SUDO_USER", "alice")
	t.Setenv("USER", "root")
	runCommand = func(_ string, args ...string) (string, error) {
		if len(args) == 2 && args[0] == "passwd" && args[1] == "alice" {
			return "alice:x:1000:1000::/home/alice:/bin/bash", nil
		}
		return "", nil
	}
	serviceStdin = strings.NewReader("n\n") // stop at the preview

	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 {
		t.Fatalf("code = %d, want 1 (declined at the prompt)\n%s", code, out)
	}
	for _, want := range []string{
		"User=alice",
		"Environment=HOME=/home/alice",
		"--data-dir /home/alice/.clawbench",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("unit preview missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "/root") {
		t.Errorf("unit must not reference the sudo'd process's home:\n%s", out)
	}
}

// An explicit --data-dir is the user's decision and must survive.
func TestRunServiceInstall_ExplicitDataDirWins(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }
	model.DataDir = "/srv/clawbench-data"
	serviceStdin = strings.NewReader("n\n")
	runCommand = func(_ string, args ...string) (string, error) {
		if len(args) == 1 && args[0] == "show-environment" {
			return "", errors.New("no system manager")
		}
		return "", nil
	}

	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 {
		t.Fatalf("code = %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "--data-dir /srv/clawbench-data") {
		t.Errorf("explicit --data-dir was overridden:\n%s", out)
	}
}

// serviceHome is the account the unit runs as, which is not this process's HOME
// when the install runs under sudo.
func TestServiceHome(t *testing.T) {
	stubServiceSeams(t)
	userHomeDir = func() (string, error) { return "/root", nil }

	t.Run("sudo uses SUDO_USER's home", func(t *testing.T) {
		t.Setenv("SUDO_USER", "alice")
		runCommand = func(_ string, args ...string) (string, error) {
			if len(args) == 2 && args[0] == "passwd" {
				return "alice:x:1000:1000::/home/alice:/bin/bash", nil
			}
			return "", errors.New("unexpected")
		}
		if got := serviceHome(); got != "/home/alice" {
			t.Errorf("got %q, want /home/alice", got)
		}
	})

	t.Run("no sudo uses this process's home", func(t *testing.T) {
		t.Setenv("SUDO_USER", "")
		if got := serviceHome(); got != "/root" {
			t.Errorf("got %q, want /root", got)
		}
	})

	t.Run("sudo as root itself is not a sudo'd user", func(t *testing.T) {
		t.Setenv("SUDO_USER", "root")
		if got := serviceHome(); got != "/root" {
			t.Errorf("got %q, want /root", got)
		}
	})
}

func TestRunServiceInstall_WritesUnitAndEnables(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }
	serviceStdin = strings.NewReader("y\n")

	var commands []string
	runCommand = func(name string, args ...string) (string, error) {
		joined := strings.Join(append([]string{name}, args...), " ")
		commands = append(commands, joined)
		// Only the user manager answers, so the install goes to the user scope
		// instead of prompting and possibly writing under /etc.
		if joined == "systemctl show-environment" {
			return "", errors.New("no system manager")
		}
		return "", nil
	}

	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 0 {
		t.Fatalf("code = %d, want 0\n%s", code, out)
	}

	unitPath := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
	unit, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("unit file not written: %v", err)
	}
	if !strings.Contains(string(unit), "ExecStart=/usr/local/bin/clawbench") {
		t.Errorf("unit does not pin the stable entry:\n%s", unit)
	}
	joined := strings.Join(commands, "\n")
	for _, want := range []string{"systemctl --user daemon-reload", "systemctl --user enable --now " + serviceUnitName} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if !strings.Contains(out, "已注册") {
		t.Errorf("success message missing:\n%s", out)
	}
}

// An npm install: the running binary lives inside node_modules, which npm
// replaces on upgrade. The unit must NOT name it (203/EXEC after the first
// upgrade) and must NOT name the launcher (node would be MainPID). It has to
// copy the real binary out first, then pin the copy.
func TestRunServiceInstall_NpmCopiesBinaryBeforePinning(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }
	npmBin := "/home/u/.local/share/clawbench/npm/lib/node_modules/@xulongzhe/clawbench-linux-x64/bin/clawbench"
	executablePath = func() (string, error) { return npmBin, nil }
	t.Setenv("CLAWBENCH_BINARY_PATH", "")
	t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", "")
	serviceStdin = strings.NewReader("y\n")

	pinnedDest := ""
	pinCount := 0
	pinServiceBinary = func(src, dest string) error {
		pinCount++
		pinnedDest = dest
		// Stand in for the real copy so the unit's ExecStart target exists.
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dest, []byte("#!/bin/sh\n"), 0o755)
	}
	runCommand = func(name string, args ...string) (string, error) {
		joined := strings.Join(append([]string{name}, args...), " ")
		if joined == "systemctl show-environment" {
			return "", errors.New("no system manager")
		}
		return "", nil
	}

	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 0 {
		t.Fatalf("code = %d, want 0\n%s", code, out)
	}

	wantPinned := filepath.Join(home, ".clawbench-bin", "clawbench")
	if pinnedDest != wantPinned {
		t.Fatalf("pinned to %q, want %q", pinnedDest, wantPinned)
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
	unit, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("unit file not written: %v", err)
	}
	if !strings.Contains(string(unit), "ExecStart="+wantPinned+" --data-dir ") {
		t.Errorf("ExecStart does not pin the copied binary:\n%s", unit)
	}
	for _, bad := range []string{"node_modules", "bin/clawbench.js"} {
		if strings.Contains(string(unit), bad) {
			t.Errorf("ExecStart must not reference %q:\n%s", bad, unit)
		}
	}
	if _, err := os.Stat(wantPinned); err != nil {
		t.Errorf("the pinned binary must exist when systemd starts the unit: %v", err)
	}
	if pinCount != 1 {
		t.Errorf("pin should run exactly once, ran %d times", pinCount)
	}
	if !strings.Contains(out, "升级后重新执行一次") {
		t.Errorf("success output should tell the user to re-run install after an upgrade:\n%s", out)
	}
}

// If the copy fails there is nothing valid to pin, so the unit must not be
// written at all (writing it would leave a unit that crash-loops).
func TestRunServiceInstall_PinFailureWritesNothing(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }
	executablePath = func() (string, error) {
		return "/home/u/.local/share/clawbench/npm/lib/node_modules/@xulongzhe/clawbench-linux-x64/bin/clawbench", nil
	}
	t.Setenv("CLAWBENCH_BINARY_PATH", "")
	t.Setenv("CLAWBENCH_PLATFORM_BIN_DIR", "")
	serviceStdin = strings.NewReader("y\n")
	pinServiceBinary = func(string, string) error { return errors.New("disk full") }
	runCommand = func(_ string, args ...string) (string, error) {
		if len(args) == 1 && args[0] == "show-environment" {
			return "", errors.New("no system manager")
		}
		return "", nil
	}

	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 || !strings.Contains(out, "disk full") {
		t.Errorf("code = %d, out = %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", serviceUnitName)); !os.IsNotExist(err) {
		t.Error("a failed pin must not write the unit file")
	}
}

func TestRunServiceInstall_Cancelled(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }
	serviceStdin = strings.NewReader("n\n")
	runCommand = func(_ string, args ...string) (string, error) {
		if len(args) == 1 && args[0] == "show-environment" {
			return "", errors.New("no system manager")
		}
		return "", nil
	}

	var code int
	captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 {
		t.Errorf("code = %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", serviceUnitName)); !os.IsNotExist(err) {
		t.Error("a cancelled install must not write the unit file")
	}
}

func TestRunServiceInstall_RefusedInContainer(t *testing.T) {
	stubServiceSeams(t)
	isContainer = func() bool { return true }
	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 || !strings.Contains(out, "容器") {
		t.Errorf("code = %d, out = %q", code, out)
	}
}

func TestRunServiceInstall_RefusedWhenDesktopManaged(t *testing.T) {
	stubServiceSeams(t)
	model.ManagedByEmbedder = true
	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 || !strings.Contains(out, "客户端托管") {
		t.Errorf("code = %d, out = %q", code, out)
	}
}

func TestRunServiceInstall_NoSystemd(t *testing.T) {
	stubServiceSeams(t)
	runCommand = func(string, ...string) (string, error) { return "", errors.New("down") }
	serviceStdin = strings.NewReader("y\n")
	var code int
	captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 {
		t.Errorf("code = %d, want 1", code)
	}
}

func TestRunServiceInstall_WriteFailure(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	// A regular file where the .config directory should be makes MkdirAll fail.
	if err := os.WriteFile(filepath.Join(home, ".config"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	userHomeDir = func() (string, error) { return home, nil }
	serviceStdin = strings.NewReader("y\n")
	runCommand = func(_ string, args ...string) (string, error) {
		if len(args) == 1 && args[0] == "show-environment" {
			return "", errors.New("no system manager")
		}
		return "", nil
	}

	var code int
	out := captureStd(t, func() { code = runServiceInstall(nil) })
	if code != 1 || !strings.Contains(out, "写服务文件失败") {
		t.Errorf("code = %d, out = %q", code, out)
	}
}

// ---------- enableServiceUnit ----------

func TestEnableServiceUnit(t *testing.T) {
	stubServiceSeams(t)

	t.Run("user scope uses --user", func(t *testing.T) {
		var calls []string
		runCommand = func(name string, args ...string) (string, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return "", nil
		}
		if code := enableServiceUnit(false); code != 0 {
			t.Fatalf("code = %d", code)
		}
		want := []string{
			"systemctl --user daemon-reload",
			"systemctl --user enable --now " + serviceUnitName,
		}
		if strings.Join(calls, "\n") != strings.Join(want, "\n") {
			t.Errorf("calls = %v, want %v", calls, want)
		}
	})

	t.Run("daemon-reload failure propagates", func(t *testing.T) {
		runCommand = func(string, ...string) (string, error) { return "", errors.New("boom") }
		var code int
		captureStd(t, func() { code = enableServiceUnit(false) })
		if code != 1 {
			t.Errorf("code = %d, want 1", code)
		}
	})

	t.Run("system scope without root hands the command over", func(t *testing.T) {
		geteuid = func() int { return 1000 }
		called := false
		runCommand = func(string, ...string) (string, error) { called = true; return "", nil }
		var code int
		out := captureStd(t, func() { code = enableServiceUnit(true) })
		if code != 0 {
			t.Errorf("code = %d, want 0", code)
		}
		if called {
			t.Error("must not run systemctl without root")
		}
		if !strings.Contains(out, "sudo systemctl daemon-reload") {
			t.Errorf("hand-off command missing:\n%s", out)
		}
	})

	t.Run("system scope as root runs systemctl", func(t *testing.T) {
		geteuid = func() int { return 0 }
		var calls []string
		runCommand = func(name string, args ...string) (string, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return "", nil
		}
		if code := enableServiceUnit(true); code != 0 {
			t.Fatalf("code = %d", code)
		}
		joined := strings.Join(calls, "\n")
		if strings.Contains(joined, "--user") {
			t.Errorf("system scope must not pass --user:\n%s", joined)
		}
		if !strings.Contains(joined, "systemctl enable --now "+serviceUnitName) {
			t.Errorf("enable missing:\n%s", joined)
		}
	})
}

// ---------- uninstall ----------

func TestRunServiceUninstall(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }
	geteuid = func() int { return 1000 }

	t.Run("nothing installed", func(t *testing.T) {
		var code int
		out := captureStd(t, func() { code = runServiceUninstall() })
		if code != 0 || !strings.Contains(out, "没有找到服务文件") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})

	t.Run("removes the unit", func(t *testing.T) {
		unitPath := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
		if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(unitPath, []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var calls []string
		runCommand = func(name string, args ...string) (string, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return "", nil
		}

		var code int
		captureStd(t, func() { code = runServiceUninstall() })
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
			t.Error("unit file should be removed")
		}
		joined := strings.Join(calls, "\n")
		if !strings.Contains(joined, "systemctl --user disable --now "+serviceUnitName) {
			t.Errorf("disable missing:\n%s", joined)
		}
	})

	t.Run("remove failure is reported", func(t *testing.T) {
		unitPath := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
		if err := os.MkdirAll(filepath.Join(unitPath, "nested"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(unitPath) })
		var code int
		out := captureStd(t, func() { code = runServiceUninstall() })
		if code != 1 || !strings.Contains(out, "失败") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})

	// An install that fell back to the system scope and a later user-scope one
	// leave two units behind. Removing only one leaves the other enabled and
	// running, so "uninstalled" would be a lie.
	t.Run("removes both scopes", func(t *testing.T) {
		userUnit := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
		sysUnit := filepath.Join(systemUnitDir, serviceUnitName)
		for _, p := range []string{userUnit, sysUnit} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("[Unit]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var calls []string
		runCommand = func(name string, args ...string) (string, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return "", nil
		}

		var code int
		out := captureStd(t, func() { code = runServiceUninstall() })
		if code != 0 {
			t.Fatalf("code = %d\n%s", code, out)
		}
		for _, p := range []string{userUnit, sysUnit} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("%s should be removed", p)
			}
		}
		joined := strings.Join(calls, "\n")
		for _, want := range []string{
			"systemctl --user disable --now " + serviceUnitName,
			"systemctl disable --now " + serviceUnitName,
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing %q in:\n%s", want, joined)
			}
		}
	})
}

// commitUnitFile has three outcomes: written, written by the user after we
// print the sudo commands, and a plain failure.
func TestCommitUnitFile(t *testing.T) {
	stubServiceSeams(t)

	t.Run("writes the unit", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "clawbench.service")
		if !commitUnitFile(path, "[Unit]\n", false) {
			t.Fatal("commitUnitFile reported failure")
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("unit not written: %v", err)
		}
	})

	t.Run("no permission in the system scope hands over sudo commands", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		var ok bool
		out := captureStd(t, func() { ok = commitUnitFile(filepath.Join(dir, "clawbench.service"), "[Unit]\n", true) })
		if ok {
			t.Fatal("commitUnitFile should report failure")
		}
		for _, want := range []string{"sudo tee", "daemon-reload", "enable --now"} {
			if !strings.Contains(out, want) {
				t.Errorf("handover instructions missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("a plain failure is reported as such", func(t *testing.T) {
		// A regular file where the directory should be: MkdirAll fails with
		// ENOTDIR, which is not a permission error.
		blocker := filepath.Join(t.TempDir(), "blocked")
		if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		var ok bool
		out := captureStd(t, func() { ok = commitUnitFile(filepath.Join(blocker, "clawbench.service"), "[Unit]\n", false) })
		if ok || !strings.Contains(out, "写服务文件失败") {
			t.Errorf("ok = %v, out = %q", ok, out)
		}
		if strings.Contains(out, "sudo tee") {
			t.Errorf("a non-permission failure must not ask for sudo:\n%s", out)
		}
	})
}

// ---------- status ----------
func TestRunServiceStatus(t *testing.T) {
	stubServiceSeams(t)
	home := t.TempDir()
	userHomeDir = func() (string, error) { return home, nil }

	t.Run("not registered", func(t *testing.T) {
		var code int
		out := captureStd(t, func() { code = runServiceStatus() })
		if code != 0 || !strings.Contains(out, "当前没有注册") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})

	t.Run("registered and active", func(t *testing.T) {
		unitPath := filepath.Join(home, ".config", "systemd", "user", serviceUnitName)
		if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(unitPath, []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runCommand = func(_ string, args ...string) (string, error) {
			last := args[len(args)-2]
			if last == "is-active" {
				return "active", nil
			}
			if last == "MainPID" {
				return "MainPID=4242", nil
			}
			return "", nil
		}
		var code int
		out := captureStd(t, func() { code = runServiceStatus() })
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		for _, want := range []string{"已注册", "active", "MainPID=4242"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("query failures are explained", func(t *testing.T) {
		runCommand = func(string, ...string) (string, error) { return "", errors.New("no perms") }
		var code int
		out := captureStd(t, func() { code = runServiceStatus() })
		if code != 0 || !strings.Contains(out, "查询失败") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})

	t.Run("empty answer is unknown", func(t *testing.T) {
		runCommand = func(string, ...string) (string, error) { return "", nil }
		var code int
		out := captureStd(t, func() { code = runServiceStatus() })
		if code != 0 || !strings.Contains(out, "未知") {
			t.Errorf("code = %d, out = %q", code, out)
		}
	})
}

// ---------- small helpers ----------

func TestRunSystemctl(t *testing.T) {
	stubServiceSeams(t)

	var got []string
	runCommand = func(name string, args ...string) (string, error) {
		got = append([]string{name}, args...)
		return "", nil
	}
	if code := runSystemctl([]string{"--user"}, "status", "x"); code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	if strings.Join(got, " ") != "systemctl --user status x" {
		t.Errorf("invocation = %v", got)
	}

	runCommand = func(string, ...string) (string, error) { return "detail", errors.New("failed") }
	var code int
	out := captureStd(t, func() { code = runSystemctl(nil, "start") })
	if code != 1 || !strings.Contains(out, "detail") {
		t.Errorf("code = %d, out = %q", code, out)
	}
}

func TestWriteUnitFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "clawbench.service")
	if err := writeUnitFile(path, "hello"); err != nil {
		t.Fatalf("writeUnitFile: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "hello" {
		t.Fatalf("read back %q, %v", b, err)
	}

	// A file where the directory should be makes MkdirAll fail.
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeUnitFile(filepath.Join(blocked, "clawbench.service"), "x"); err == nil {
		t.Error("expected an error when the parent path is a file")
	}
}

func TestPromptBool(t *testing.T) {
	stubServiceSeams(t)
	cases := map[string]bool{
		"y\n":    true,
		"yes\n":  true,
		"是\n":    true,
		"Y\n":    true,
		"n\n":    false,
		"no\n":   false,
		"否\n":    false,
		"what\n": true, // unknown input keeps the default
		"\n":     true,
		"":       true, // EOF keeps the default
	}
	for stdin, want := range cases {
		serviceStdin = strings.NewReader(stdin)
		var got bool
		captureStd(t, func() { got = promptBool("q", true) })
		if got != want {
			t.Errorf("promptBool with %q = %v, want %v", stdin, got, want)
		}
	}

	// Default false must be honored for empty/unknown input.
	for _, stdin := range []string{"", "\n", "huh\n"} {
		serviceStdin = strings.NewReader(stdin)
		var got bool
		captureStd(t, func() { got = promptBool("q", false) })
		if got {
			t.Errorf("default false not honored for %q", stdin)
		}
	}
}

func TestLookupHome(t *testing.T) {
	stubServiceSeams(t)

	runCommand = func(string, ...string) (string, error) {
		return "alice:x:1000:1000::/home/alice:/bin/bash", nil
	}
	if got := lookupHome("alice"); got != "/home/alice" {
		t.Errorf("lookupHome = %q", got)
	}

	runCommand = func(string, ...string) (string, error) { return "alice:x", nil }
	if got := lookupHome("alice"); got != "" {
		t.Errorf("short passwd line should yield empty, got %q", got)
	}

	runCommand = func(string, ...string) (string, error) { return "", errors.New("missing") }
	if got := lookupHome("nobody"); got != "" {
		t.Errorf("error should yield empty, got %q", got)
	}
}

func TestUserOrFallback(t *testing.T) {
	t.Setenv("SUDO_USER", "alice")
	if got := userOrFallback(); got != "alice" {
		t.Errorf("SUDO_USER should win, got %q", got)
	}
	t.Setenv("SUDO_USER", "")
	t.Setenv("USER", "bob")
	if got := userOrFallback(); got != "bob" {
		t.Errorf("USER should be used, got %q", got)
	}
	t.Setenv("USER", "")
	if got := userOrFallback(); got != "$(id -un)" {
		t.Errorf("fallback = %q", got)
	}
}

// ---------- seams exercised for real ----------

// pinServiceBinary is replaced by a stub everywhere else, so the real copy is
// only ever exercised in production. It must land an executable file at dest
// (the unit's ExecStart points there) and leave no .tmp behind.
func TestPinServiceBinary_CopiesAnExecutable(t *testing.T) {
	src := filepath.Join(t.TempDir(), "clawbench")
	if err := os.WriteFile(src, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "bin", "clawbench")

	// The seam is a package var; call the closure it was initialized with by
	// going through a temporary copy so a stubbed suite cannot mask this.
	realPin := pinServiceBinary
	stubServiceSeams(t)
	pinServiceBinary = realPin
	if err := pinServiceBinary(src, dest); err != nil {
		t.Fatalf("pin: %v", err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("dest missing: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("dest is not executable: %v", info.Mode())
	}
	if _, err := os.Stat(dest + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("a .tmp was left behind: %v", err)
	}

	// A missing source is an error, not a silent no-op.
	if err := pinServiceBinary(filepath.Join(t.TempDir(), "nope"), dest); err == nil {
		t.Fatal("want an error for a missing source")
	}
}

// runCommandWithEnv must honor the env it is given, and fall back to plain
// runCommand when there is none (the two must not drift).
func TestRunCommandWithEnv(t *testing.T) {
	// Exercised through the named default, not the package var: the var is a
	// seam and pointing it back at itself would recurse.
	out, err := defaultRunCommandWithEnv([]string{"CLAWBENCH_PROBE=1"}, "sh", "-c", "printf %s \"$CLAWBENCH_PROBE\"")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if out != "1" {
		t.Fatalf("out = %q, want the injected env to be visible", out)
	}

	// No env: the call still runs (and reaches the same binary).
	out, err = defaultRunCommandWithEnv(nil, "sh", "-c", "printf ok")
	if err != nil || out != "ok" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

// The user manager's bus path is derived from the effective uid: a wrong path
// makes the user-scope probe fail on every machine, so `service install`
// silently picks (or refuses) the wrong scope.
func TestUserManagerBusPath(t *testing.T) {
	if got := userManagerBus(); got != fmt.Sprintf("/run/user/%d/bus", geteuid()) {
		t.Fatalf("bus = %q", got)
	}
}

// The --binary override is a user decision, but an unusable path must stop the
// install with a message naming the problem instead of writing a broken unit.
func TestResolveServiceBinary_OverrideErrors(t *testing.T) {
	stubServiceSeams(t)
	executablePath = func() (string, error) { return "/usr/local/bin/clawbench", nil }

	t.Run("missing file", func(t *testing.T) {
		var code int
		out := captureStd(t, func() {
			_, _, _, code = resolveServiceBinary([]string{"--binary", filepath.Join(t.TempDir(), "nope")})
		})
		if code != 1 || !strings.Contains(out, "不存在") {
			t.Fatalf("code = %d, out = %q", code, out)
		}
	})

	t.Run("not executable", func(t *testing.T) {
		plain := filepath.Join(t.TempDir(), "plain")
		if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		var code int
		out := captureStd(t, func() { _, _, _, code = resolveServiceBinary([]string{"--binary=" + plain}) })
		if code != 1 || !strings.Contains(out, "chmod +x") {
			t.Fatalf("code = %d, out = %q", code, out)
		}
	})
}

// A user-scope unit with no resolvable HOME cannot be written: the service
// would start against an unknown directory. Same for the root branch of the
// system scope.
func TestResolveServiceIdentity_NoHome(t *testing.T) {
	stubServiceSeams(t)
	userHomeDir = func() (string, error) { return "", errors.New("no home") }

	var code int
	captureStd(t, func() { _, _, code = resolveServiceIdentity(false) })
	if code != 1 {
		t.Fatalf("user scope: code = %d, want 1", code)
	}

	t.Setenv("SUDO_USER", "")
	t.Setenv("USER", "")
	captureStd(t, func() { _, _, code = resolveServiceIdentity(true) })
	if code != 1 {
		t.Fatalf("root branch: code = %d, want 1", code)
	}
}
