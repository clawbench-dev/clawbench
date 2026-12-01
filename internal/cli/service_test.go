//go:build linux

package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// ---------- decideServiceInstall ----------

func TestDecideServiceInstall_Refusals(t *testing.T) {
	cases := []struct {
		name       string
		exe        string
		versioned  bool
		stableCopy string
		container  bool
		managed    bool
		wantOK     bool
		wantIn     string
		wantExe    string
		wantNoteIn string
	}{
		{
			name:      "container is refused even with systemd present",
			exe:       "/usr/local/bin/clawbench",
			container: true,
			wantIn:    "容器",
		},
		{
			name:    "desktop-managed process is refused",
			exe:     "/opt/clawbench/clawbench",
			managed: true,
			wantIn:  "客户端托管",
		},
		{
			name:    "stable binary path is accepted as-is",
			exe:     "/usr/local/bin/clawbench",
			wantOK:  true,
			wantExe: "/usr/local/bin/clawbench",
		},
		{
			// The regression this whole check exists for: an npm install's
			// directory is replaced on upgrade, so the unit must not pin it —
			// the binary is copied to a fixed location instead.
			name:       "versioned binary is pinned to the stable copy",
			exe:        "/home/u/.local/share/clawbench/npm/lib/node_modules/@xulongzhe/clawbench-linux-x64/bin/clawbench",
			versioned:  true,
			stableCopy: "/home/u/.clawbench-bin/clawbench",
			wantOK:     true,
			wantExe:    "/home/u/.clawbench-bin/clawbench",
			wantNoteIn: "升级",
		},
		{
			name:      "versioned binary without a HOME is refused",
			exe:       "/home/u/.local/share/clawbench/npm/lib/node_modules/@xulongzhe/clawbench-linux-x64/bin/clawbench",
			versioned: true,
			wantIn:    "HOME",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotExe, out := decideServiceInstall(tc.exe, tc.versioned, tc.stableCopy, tc.container, tc.managed)
			if out.ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (reason: %s)", out.ok, tc.wantOK, out.reason)
			}
			if tc.wantOK && gotExe != tc.wantExe {
				t.Errorf("exe = %q, want %q", gotExe, tc.wantExe)
			}
			if tc.wantIn != "" && !strings.Contains(out.reason, tc.wantIn) {
				t.Errorf("reason %q does not mention %q", out.reason, tc.wantIn)
			}
			if tc.wantNoteIn != "" && !strings.Contains(out.note, tc.wantNoteIn) {
				t.Errorf("note %q does not mention %q", out.note, tc.wantNoteIn)
			}
		})
	}
}

func TestDecideServiceInstall_EmptyExe(t *testing.T) {
	_, out := decideServiceInstall("", false, "", false, false)
	if out.ok {
		t.Fatal("empty executable path must be refused")
	}
	// The reason must name the real cause. Passing an empty exe used to be
	// reported as "no systemctl" because the caller fed `len(exe) > 0` into the
	// systemd flag, sending whoever hit this looking in the wrong place.
	if !strings.Contains(out.reason, "二进制的路径") {
		t.Errorf("reason %q should name the unresolvable binary path", out.reason)
	}
}

// ---------- buildUnitFile ----------

// The unit must run the binary directly. If ExecStart ever becomes a shell
// wrapper — or the npm launcher, which starts the server as a child — the
// server stops being the unit's MainPID, IsRunningUnderSupervisor goes false,
// and a restart launches a sentinel that fights systemd for the data-directory
// lock.
func TestBuildUnitFile_ExecStartRunsBinaryDirectly(t *testing.T) {
	unit := buildUnitFile("/usr/local/bin/clawbench", "/home/u/.clawbench", "u", "/home/u")
	if !strings.Contains(unit, "ExecStart=/usr/local/bin/clawbench --data-dir /home/u/.clawbench") {
		t.Fatalf("ExecStart missing or not direct:\n%s", unit)
	}
	for _, bad := range []string{"bash -c", "sh -c", "node ", ".js", "/bin/sh"} {
		if strings.Contains(unit, bad) {
			t.Errorf("ExecStart must not go through %q:\n%s", bad, unit)
		}
	}
	if !strings.Contains(unit, "Type=simple") {
		t.Error("Type=simple is required for MainPID to be the server itself")
	}
}

// HOME must be explicit in both scopes: systemd does not infer it once User=
// is set, and the AI CLIs read their config from it.
func TestBuildUnitFile_AlwaysSetsHome(t *testing.T) {
	systemUnit := buildUnitFile("/usr/local/bin/clawbench", "/data", "alice", "/home/alice")
	if !strings.Contains(systemUnit, "Environment=HOME=/home/alice") {
		t.Errorf("system unit missing Environment=HOME:\n%s", systemUnit)
	}
	if !strings.Contains(systemUnit, "User=alice") {
		t.Errorf("system unit missing User=:\n%s", systemUnit)
	}
	if !strings.Contains(systemUnit, "WantedBy=multi-user.target") {
		t.Errorf("system unit needs multi-user.target:\n%s", systemUnit)
	}

	userUnit := buildUnitFile("/usr/local/bin/clawbench", "/data", "", "/home/bob")
	if !strings.Contains(userUnit, "Environment=HOME=/home/bob") {
		t.Errorf("user unit missing Environment=HOME:\n%s", userUnit)
	}
	if strings.Contains(userUnit, "User=") {
		t.Errorf("user unit must not set User= (the manager already runs as that user):\n%s", userUnit)
	}
	if !strings.Contains(userUnit, "WantedBy=default.target") {
		t.Errorf("user unit needs default.target:\n%s", userUnit)
	}
}

func TestBuildUnitFile_QuotesPathsWithSpaces(t *testing.T) {
	unit := buildUnitFile("/home/a b/clawbench", "/home/a b/.clawbench", "u", "/home/a b")
	if !strings.Contains(unit, `ExecStart="/home/a b/clawbench" --data-dir "/home/a b/.clawbench"`) {
		t.Fatalf("paths with spaces must be quoted:\n%s", unit)
	}
}

func TestSystemdQuote_LeavesPlainPathsAlone(t *testing.T) {
	if got := systemdQuote("/usr/local/bin/clawbench"); got != "/usr/local/bin/clawbench" {
		t.Errorf("plain path was modified: %q", got)
	}
}

// ExecStart expands `%h`-style specifiers and `$VAR` even inside double quotes,
// so a literal % or $ in a path has to be doubled or the unit points somewhere
// else. A home directory containing either byte is rare, which is exactly why
// this has to be asserted rather than noticed in the wild.
func TestSystemdQuote_EscapesSpecifierAndVariableBytes(t *testing.T) {
	if got := systemdQuote("/home/100%/clawbench"); got != "/home/100%%/clawbench" {
		t.Errorf("%% not escaped: %q", got)
	}
	if got := systemdQuote("/home/a$b/clawbench"); got != "/home/a$$b/clawbench" {
		t.Errorf("$ not escaped: %q", got)
	}
	if got := systemdQuote("/home/a b%/clawbench"); got != `"/home/a b%%/clawbench"` {
		t.Errorf("quoted form should still escape %%: %q", got)
	}
	unit := buildUnitFile("/home/100%/clawbench", "/home/100%/.clawbench", "", "/home/100%")
	if !strings.Contains(unit, "Environment=HOME=/home/100%%") {
		t.Errorf("Environment=HOME must escape %%:\n%s", unit)
	}
}

// ---------- isVersionedInstallPath ----------

func TestIsVersionedInstallPath(t *testing.T) {
	yes := []string{
		"/home/u/.local/share/clawbench/npm/lib/node_modules/@xulongzhe/clawbench-linux-x64/bin/clawbench",
		"/usr/lib/node_modules/clawbench/bin/clawbench",
	}
	for _, p := range yes {
		if !isVersionedInstallPath(p) {
			t.Errorf("%q should be treated as a versioned install path", p)
		}
	}
	no := []string{
		"/usr/local/bin/clawbench",
		"/home/u/clawbench",
		"/opt/clawbench/clawbench",
		"/home/u/.clawbench-bin/clawbench",
	}
	for _, p := range no {
		if isVersionedInstallPath(p) {
			t.Errorf("%q should NOT be treated as a versioned install path", p)
		}
	}
}

// The pinned copy must live outside the data directory: `--data-dir` governs
// ~/.clawbench, and a binary dropped in there would be treated as data and
// wiped by an experiment.
func TestServicePinnedBinary_OutsideDataDir(t *testing.T) {
	home := "/home/u"
	got := servicePinnedBinary(home)
	want := "/home/u/.clawbench-bin/clawbench"
	if got != want {
		t.Fatalf("pinned binary = %q, want %q", got, want)
	}
	if strings.HasPrefix(got, filepath.Join(home, ".clawbench")+string(filepath.Separator)) {
		t.Errorf("pinned binary %q must not sit inside the data directory", got)
	}
	if isVersionedInstallPath(got) {
		t.Errorf("pinned binary %q must not look versioned", got)
	}
}

// ---------- dispatch ----------

func TestRunServiceCommand_UnknownAction(t *testing.T) {
	if code := RunServiceCommand([]string{"frobnicate"}); code != 2 {
		t.Errorf("unknown action exit code = %d, want 2", code)
	}
}
