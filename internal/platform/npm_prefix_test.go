package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The managed npm prefix must sit next to the private Node.js — one directory
// to explain to a user, and the same one the one-line installer already uses.
func TestManagedNpmPrefix_IsUnderTheManagedHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAWBENCH_HOME", home)

	if got, want := ManagedNpmPrefix(), filepath.Join(home, "npm"); got != want {
		t.Fatalf("ManagedNpmPrefix() = %q, want %q", got, want)
	}
	if runtime.GOOS == "windows" {
		if got, want := managedNpmBinDir(), ManagedNpmPrefix(); got != want {
			t.Fatalf("managedNpmBinDir() = %q, want the prefix root on Windows (%q)", got, want)
		}
		return
	}
	if got, want := managedNpmBinDir(), filepath.Join(ManagedNpmPrefix(), "bin"); got != want {
		t.Fatalf("managedNpmBinDir() = %q, want %q", got, want)
	}
}

// Only a global npm install has a prefix to choose. Rewriting anything else
// would change what the installer does.
func TestWithManagedNpmPrefix(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAWBENCH_HOME", home)
	suffix := " " + prefixFlag(filepath.Join(home, "npm"))

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "global install",
			in:   "npm install -g @anthropic-ai/claude-code",
			want: "npm install -g @anthropic-ai/claude-code" + suffix,
		},
		{
			name: "short install with a trailing flag",
			in:   "npm install -g @bytedance/doubao-cli --foreground-scripts",
			want: "npm install -g @bytedance/doubao-cli --foreground-scripts" + suffix,
		},
		{
			name: "global spelled out",
			in:   "npm install --global pkg",
			want: "npm install --global pkg" + suffix,
		},
		{
			name: "i shorthand",
			in:   "npm i -g pkg",
			want: "npm i -g pkg" + suffix,
		},
		{
			name: "already prefixed is left alone",
			in:   "npm install -g pkg --prefix /somewhere/else",
			want: "npm install -g pkg --prefix /somewhere/else",
		},
		{
			name: "local install has no prefix",
			in:   "npm install pkg",
			want: "npm install pkg",
		},
		{
			name: "npx is not a global install",
			in:   "npx -y zcode-acp-server",
			want: "npx -y zcode-acp-server",
		},
		{
			name: "shell installer is untouched",
			in:   "curl https://cursor.com/install -fsS | bash",
			want: "curl https://cursor.com/install -fsS | bash",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := WithManagedNpmPrefix(c.in); got != c.want {
				t.Fatalf("WithManagedNpmPrefix(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// The prefix is appended as a single `--prefix=<path>` token. Issue #802 was
// the two-token `--prefix "C:\…\npm"` form: on Windows none of cmd.exe, the
// npm.cmd batch file or npm itself strips the quotes, so npm mkdir'd a
// directory literally named `"C:\…\npm"` relative to the working directory.
func TestWithManagedNpmPrefix_AppendsAnEqualsFormFlag(t *testing.T) {
	t.Setenv("CLAWBENCH_HOME", t.TempDir())

	got := WithManagedNpmPrefix("npm install -g pkg")
	if strings.Contains(got, `" --prefix`) || strings.Contains(got, `--prefix "`) {
		t.Fatalf("prefix must not be a separate, quoted argument: %q", got)
	}
	if want := " " + prefixFlag(ManagedNpmPrefix()); !strings.HasSuffix(got, want) {
		t.Fatalf("WithManagedNpmPrefix() = %q, want it to end with %q", got, want)
	}
}

// prefixFlag renders one `--prefix="<path>"` token, never the two-token
// `--prefix "<path>"` form that made npm mkdir a directory literally named
// `"C:\…\npm"` (issue #802). The expectation is spelled out per platform so
// the Linux CI run also pins the Windows shape through quoteShellArg.
func TestPrefixFlag(t *testing.T) {
	const dir = `C:\Users\Admin\AppData\Local\clawbench\npm`
	if got, want := prefixFlag(dir), "--prefix="+quoteShellArg(dir); got != want {
		t.Fatalf("prefixFlag() = %q, want %q", got, want)
	}
	if got := prefixFlag(dir); !strings.HasPrefix(got, `--prefix=`) || !strings.ContainsRune(`"'`, rune(got[len("--prefix=")])) {
		t.Fatalf("prefixFlag() = %q, want the value quoted as part of the same token", got)
	}
	if IsWindows() {
		if got, want := prefixFlag(`C:\Users\Zhang San\clawbench\npm`), `--prefix="C:\Users\Zhang San\clawbench\npm"`; got != want {
			t.Fatalf("prefixFlag() with a space = %q, want %q", got, want)
		}
		return
	}
	if got, want := prefixFlag(filepath.Join("/home/z hang", "npm")+"/"), "--prefix='/home/z hang/npm'"; got != want {
		t.Fatalf("prefixFlag() drops a trailing separator = %q, want %q", got, want)
	}
	if got, want := prefixFlag("it's"), `--prefix='it'\''s'`; got != want {
		t.Fatalf("prefixFlag() = %q, want %q", got, want)
	}
}

// The value is quoted for the shell that runs install commands, so a home
// directory with a space does not split into two arguments.
func TestQuoteShellArg(t *testing.T) {
	if IsWindows() {
		if got, want := quoteShellArg(`C:\Users\Zhang San\clawbench\npm`), `"C:\Users\Zhang San\clawbench\npm"`; got != want {
			t.Fatalf("quoteShellArg() = %q, want %q", got, want)
		}
		return
	}
	if got, want := quoteShellArg("/home/z hang/npm"), "'/home/z hang/npm'"; got != want {
		t.Fatalf("quoteShellArg() = %q, want %q", got, want)
	}
	if got, want := quoteShellArg("it's"), `'it'\''s'`; got != want {
		t.Fatalf("quoteShellArg() = %q, want %q", got, want)
	}
}

// PrependManagedNpmPath has the same contract as PrependManagedNodePath: put the
// directory first, never duplicate it, and do nothing when it does not exist.
func TestPrependManagedNpmPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture creates a POSIX-looking bin/ layout")
	}
	home := t.TempDir()
	t.Setenv("CLAWBENCH_HOME", home)
	t.Setenv("PATH", "/usr/bin")

	if PrependManagedNpmPath() {
		t.Fatal("nothing is installed yet, PATH must not change")
	}

	bin := managedNpmBinDir()
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if !PrependManagedNpmPath() {
		t.Fatal("an existing prefix must be added to PATH")
	}
	if got, want := os.Getenv("PATH"), bin+string(os.PathListSeparator)+"/usr/bin"; got != want {
		t.Fatalf("PATH = %q, want %q", got, want)
	}
	if PrependManagedNpmPath() {
		t.Fatal("a second call must be a no-op, or PATH grows a duplicate on every install")
	}
}

// A command that is not a global npm install keeps its exact form: npx, a
// project-local install, another package manager, and an install that already
// carries an explicit prefix (rewriting that would move files the caller chose).
func TestWithManagedNpmPrefixLeavesEverythingElseAlone(t *testing.T) {
	t.Setenv("CLAWBENCH_HOME", t.TempDir())
	for _, command := range []string{
		"npx -y @anthropic-ai/claude-code",
		"npm install left-pad",
		"npm uninstall -g pkg",
		"npm install -g pkg --prefix /opt/npm",
		"pnpm add -g pkg",
		"npm",
	} {
		if got := WithManagedNpmPrefix(command); got != command {
			t.Errorf("WithManagedNpmPrefix(%q) = %q, want it unchanged", command, got)
		}
	}
}

func TestQuoteShellArgEscapesASingleQuote(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix quoting")
	}
	if got, want := quoteShellArg("it's here"), `'it'\''s here'`; got != want {
		t.Fatalf("quoteShellArg = %q, want %q", got, want)
	}
}
