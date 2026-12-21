package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBasicHostBlock(t *testing.T) {
	cfg := `
Host devbox
  HostName 192.168.1.20
  Port 2222
  User dev
  IdentityFile ~/.ssh/id_dev
`
	entries, err := Parse(strings.NewReader(cfg))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1: %+v", len(entries), entries)
	}
	e := entries[0]
	if e.Host != "devbox" || e.HostName != "192.168.1.20" || e.Port != 2222 ||
		e.User != "dev" || e.IdentityFile != "~/.ssh/id_dev" {
		t.Errorf("unexpected entry: %+v", e)
	}
}

func TestParseDefaults(t *testing.T) {
	// No HostName / Port → Host is used as the address, port defaults to 22.
	cfg := `
Host nas
  User admin
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.HostName != "nas" || e.Port != 22 || e.User != "admin" {
		t.Errorf("defaults wrong: %+v", e)
	}
}

func TestParseSkipsWildcardHostBlocks(t *testing.T) {
	// `Host *` (and any pattern) only sets defaults for other hosts — it is not
	// an address on its own, so it must not become an importable entry.
	cfg := `
Host *
  User defaultuser
  Port 2200
  ServerAliveInterval 60

Host realbox
  HostName 10.0.0.5

Host ownport
  HostName 10.0.0.6
  Port 22
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 2 {
		t.Fatalf("expect the wildcard block to be skipped, got %+v", entries)
	}
	if entries[0].Host != "realbox" || entries[1].Host != "ownport" {
		t.Errorf("wrong entries: %+v", entries)
	}
	// The wildcard block's `User` is a GLOBAL default: OpenSSH applies it to
	// every host that does not set its own, and so does the import (real
	// ~/.ssh/config files almost always configure the user this way).
	if entries[0].User != "defaultuser" {
		t.Errorf("wildcard User default not applied: %+v", entries[0])
	}
	// Port from the wildcard applies when the block leaves it out...
	if entries[0].Port != 2200 {
		t.Errorf("wildcard Port default not applied: %+v", entries[0])
	}
	// ...but a block that sets its own wins.
	if entries[1].Port != 22 {
		t.Errorf("block's own Port must win over the wildcard: %+v", entries[1])
	}
}

func TestParseMultipleAliasesInOneBlock(t *testing.T) {
	cfg := `
Host web1 web2
  HostName 10.0.0.9
  User deploy
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 2 {
		t.Fatalf("want 2 entries for a 2-alias block, got %d: %+v", len(entries), entries)
	}
	for _, e := range entries {
		if e.HostName != "10.0.0.9" || e.User != "deploy" {
			t.Errorf("shared block fields not applied: %+v", e)
		}
	}
}

func TestParseIgnoresUnsupportedDirectives(t *testing.T) {
	cfg := `
Host jumpbox
  HostName 10.0.0.10
  User ops
  ProxyJump bastion
  ProxyCommand ssh -W %h:%p bastion
  LocalForward 8080 localhost:80
  ForwardAgent yes
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.Host != "jumpbox" || e.HostName != "10.0.0.10" || e.User != "ops" {
		t.Errorf("unsupported directives should be ignored without breaking the entry: %+v", e)
	}
}

func TestParseEqualsSyntaxAndQuotes(t *testing.T) {
	cfg := `
Host q
HostName="10.0.0.11"
Port=2201
User="bob"
IdentityFile="/home/bob/.ssh/id_rsa"
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.HostName != "10.0.0.11" || e.Port != 2201 || e.User != "bob" {
		t.Errorf("equals/quote syntax not parsed: %+v", e)
	}
	if e.IdentityFile != "/home/bob/.ssh/id_rsa" {
		t.Errorf("identity file path: %q", e.IdentityFile)
	}
}

func TestParseCommentsAndBlankLines(t *testing.T) {
	cfg := `
# a comment
Host c   # trailing comment is stripped by OpenSSH too

Host clean
  User u   # and this trailing comment too
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 2 {
		t.Fatalf("want 2 entries, got %d: %+v", len(entries), entries)
	}
	// A trailing `#` starts a comment (OpenSSH's own parser agrees: `Host c
	// # note` names `c`, and `User bob # note` sets bob). Leaving it in the
	// value would import a pile of junk hosts named "#", "trailing", ...
	if entries[0].Host != "c" {
		t.Errorf("trailing comment leaked into Host: %q", entries[0].Host)
	}
	if entries[1].User != "u" {
		t.Errorf("trailing comment leaked into User: %q", entries[1].User)
	}
	for _, e := range entries {
		if strings.Contains(e.Host, "#") || strings.Contains(e.User, "#") {
			t.Errorf("a comment leaked into a field: %+v", e)
		}
	}
}

func TestParseQuotedHashIsNotAComment(t *testing.T) {
	// A `#` inside quotes is data, not a comment.
	cfg := `
Host q
  User "bob#1"
`
	entries, _ := Parse(strings.NewReader(cfg))
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	if entries[0].User != "bob#1" {
		t.Errorf("quoted # was treated as a comment: %q", entries[0].User)
	}
}

func TestReadFileMissingIsEmptyNotError(t *testing.T) {
	entries, err := ReadFile(filepath.Join(t.TempDir(), "no-such-config"))
	if err != nil {
		t.Fatalf("a missing config must not be an error, got %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("want no entries, got %+v", entries)
	}
}

func TestReadFileExpandsHomeInIdentityFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	content := "Host h\n  User u\n  IdentityFile ~/.ssh/id_x\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	entries, err := ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	if strings.HasPrefix(entries[0].IdentityFile, "~") {
		t.Errorf("identity file home not expanded: %q", entries[0].IdentityFile)
	}
}

func TestPathPrefersEnvOverride(t *testing.T) {
	t.Setenv("CLAWBENCH_SSH_CONFIG", "/tmp/custom-ssh-config")
	if got := Path(); got != "/tmp/custom-ssh-config" {
		t.Errorf("Path() = %q, want the env override", got)
	}
}

func TestPathDefaultsToHomeSSHConfig(t *testing.T) {
	t.Setenv("CLAWBENCH_SSH_CONFIG", "")
	got := Path()
	if !strings.HasSuffix(got, filepath.Join(".ssh", "config")) {
		t.Errorf("Path() = %q, want <home>/.ssh/config", got)
	}
}

func TestExpandHome(t *testing.T) {
	if got := ExpandHome(""); got != "" {
		t.Errorf("ExpandHome(\"\") = %q", got)
	}
	if got := ExpandHome("/abs/path"); got != "/abs/path" {
		t.Errorf("absolute path must be untouched, got %q", got)
	}
	if got := ExpandHome("~/x"); strings.HasPrefix(got, "~") {
		t.Errorf("~/x not expanded: %q", got)
	}
}
