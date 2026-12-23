// Package permguard keeps the data directory private to the account that runs
// ClawBench.
//
// The data directory holds the credential store (ClawBench.db), config.yaml
// (model provider API keys, forge tokens, the password hash), the cookie token
// and the SSH host key. On a default umask (0002) files created before the
// write paths asked for 0600 are born group/world readable, and the directory
// itself is 0755, so any other account on the machine can read all of it.
//
// Harden() is called once at startup: it tightens the modes and returns what it
// had to change, which the caller logs as a warning — a mode that is loose is
// exactly the state the hardening must not stay silent about.
package permguard

import (
	"os"
	"path/filepath"
)

// dirMode and fileMode are the only acceptable modes for the data directory and
// the files that carry secrets: owner-only.
const (
	dirMode  os.FileMode = 0o700
	fileMode os.FileMode = 0o600
)

// Change is one path whose mode was tightened.
type Change struct {
	Path string
	From os.FileMode
	To   os.FileMode
}

// dataDirs are the subdirectories inside the data directory that hold per-user
// material (logs can quote tokens, backups are copies of the database).
var dataDirs = []string{"", "config", "logs", "backups"}

// secretFiles are the files inside the data directory that carry credentials
// or equivalent keys. Missing entries are skipped, not an error: a fresh
// install has most of them only after the first write. "api-keys.txt" is a
// hand-kept key list older setups left in the data directory (plaintext model
// keys); the server does not write it, but it sits in the same directory and
// must not stay group-readable.
var secretFiles = []string{
	"ClawBench.db",
	"ClawBench.db-wal",
	"ClawBench.db-shm",
	"config/config.yaml",
	"cookie-token",
	"secret.key",
	"api-keys.txt",
	"mcp-gateway.json",
	"mcp-tools.json",
	"ssh_host_key",
	"self-path",
	"server.pid",
	"auto-password",
	".instance.lock",
}

// secretGlobs are filename patterns for the same kind of material: config
// backups are copies of config.yaml (older builds left them world-readable).
var secretGlobs = []string{
	filepath.Join("config", "config.yaml.bak*"),
}

// Harden tightens dataDir, its sensitive subdirectories and the credential
// files inside it to owner-only modes and returns the files whose mode was
// looser than that. Already-tight paths are left untouched, so calling it on a
// clean directory returns nothing.
//
// Windows does not model POSIX permission bits; there chmod is a no-op and the
// function simply finds nothing to change.
func Harden(dataDir string) []Change {
	if dataDir == "" {
		return nil
	}
	var changes []Change

	for _, rel := range dataDirs {
		path := filepath.Join(dataDir, rel)
		if c, ok := tighten(path, dirMode); ok {
			changes = append(changes, c)
		}
	}

	targets := make([]string, 0, len(secretFiles))
	for _, rel := range secretFiles {
		targets = append(targets, filepath.Join(dataDir, rel))
	}
	for _, pattern := range secretGlobs {
		matches, err := filepath.Glob(filepath.Join(dataDir, pattern))
		if err != nil {
			continue
		}
		targets = append(targets, matches...)
	}

	for _, path := range targets {
		if c, ok := tighten(path, fileMode); ok {
			changes = append(changes, c)
		}
	}
	return changes
}

// tighten sets path's mode to want when it is looser than that. Only the group
// and other bits are considered: a file with mode 0600 is fine, 0640 is not.
// It reports whether a change was made.
func tighten(path string, want os.FileMode) (Change, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return Change{}, false
	}
	// Symlinks are resolved by Stat; skip anything that is not the kind of
	// entry we expect so a stray link or socket is never chmod-ed.
	if want == dirMode && !info.IsDir() {
		return Change{}, false
	}
	if want == fileMode && info.IsDir() {
		return Change{}, false
	}
	have := info.Mode().Perm()
	if have&^want == 0 {
		return Change{}, false
	}
	if err := os.Chmod(path, want); err != nil {
		return Change{}, false
	}
	return Change{Path: path, From: have, To: want}, true
}
