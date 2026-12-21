// Package sshconfig parses an OpenSSH client configuration (~/.ssh/config) into
// the entries the "SSH 连接" settings page can offer for import.
//
// It reads only what matters for a terminal connection — Host, HostName, Port,
// User, IdentityFile — and deliberately ignores everything else (ProxyJump,
// ProxyCommand, LocalForward, ...): the design (docs/plans/2026-12-21-ssh-
// terminal-anywhere-design.md §10-4) says those are not supported, and silently
// dropping them is better than pretending they work.
package sshconfig

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Entry is one importable host block.
type Entry struct {
	// Host is the alias as written in the config (the "Host" value).
	Host string `json:"host"`
	// HostName is the actual address (defaults to Host when absent).
	HostName string `json:"hostname"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	// IdentityFile is the path as written; expanded with ~ by the caller.
	IdentityFile string `json:"identity_file,omitempty"`
}

// Path returns the config file to read: $CLAWBENCH_SSH_CONFIG when set (tests,
// or a user with a non-standard location), otherwise ~/.ssh/config.
func Path() string {
	if p := strings.TrimSpace(os.Getenv("CLAWBENCH_SSH_CONFIG")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// Parse reads an OpenSSH config from r and returns the host blocks in order.
//
// OpenSSH syntax: lines are `Key Value` (case-insensitive keys), `#` starts a
// comment, values may be quoted, and `Host` starts a block. A block may list
// several aliases; each becomes its own Entry. The bare `Host *` wildcard block
// only sets defaults for other hosts and is not an address on its own, so it
// is skipped (its defaults are still applied to the blocks that DO name a host).
func Parse(r io.Reader) ([]Entry, error) {
	var out []Entry
	var cur []Entry // the entries of the block being read
	curDefaults := Entry{} // values seen inside the current block

	flush := func() {
		for i := range cur {
			// Fill in what the block left out from its own defaults.
			if cur[i].HostName == "" {
				cur[i].HostName = cur[i].Host
			}
			if cur[i].Port == 0 {
				cur[i].Port = 22
			}
			if cur[i].User == "" {
				cur[i].User = curDefaults.User
			}
			if cur[i].IdentityFile == "" {
				cur[i].IdentityFile = curDefaults.IdentityFile
			}
			out = append(out, cur[i])
		}
		cur = nil
		curDefaults = Entry{}
	}

	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Key and value are separated by whitespace OR `=` (OpenSSH allows both).
		key, value, ok := splitKV(line)
		if !ok {
			continue
		}
		switch strings.ToLower(key) {
		case "host":
			flush()
			for _, alias := range strings.Fields(value) {
				// `Host *` / `Host *.example.com` are patterns, not addresses.
				if strings.ContainsAny(alias, "*?!") {
					continue
				}
				cur = append(cur, Entry{Host: alias, Port: 22})
			}
		case "hostname":
			curDefaults.HostName = value
			for i := range cur {
				cur[i].HostName = value
			}
		case "port":
			if p, err := strconv.Atoi(value); err == nil && p > 0 && p < 65536 {
				curDefaults.Port = p
				for i := range cur {
					cur[i].Port = p
				}
			}
		case "user":
			curDefaults.User = value
			for i := range cur {
				cur[i].User = value
			}
		case "identityfile":
			curDefaults.IdentityFile = value
			for i := range cur {
				cur[i].IdentityFile = value
			}
		default:
			// Ignored on purpose: ProxyJump / ProxyCommand / LocalForward /
			// RemoteForward / ForwardAgent ... — see the package comment.
		}
	}
	flush()

	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// splitKV splits a config line into key and value. OpenSSH accepts
// `Key Value` and `Key=Value`, with optional quotes around the value.
func splitKV(line string) (key, value string, ok bool) {
	// `=` may appear inside a value (`IdentityFile=/path`), so look at the
	// first separator for the key.
	cut := -1
	for i, c := range line {
		if c == ' ' || c == '\t' || c == '=' {
			cut = i
			break
		}
	}
	if cut <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:cut])
	value = strings.TrimSpace(line[cut:])
	value = strings.TrimPrefix(value, "=")
	value = strings.TrimSpace(value)
	// Strip surrounding quotes when present.
	if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
		(value[0] == '\'' && value[len(value)-1] == '\'')) {
		value = value[1 : len(value)-1]
	}
	return key, value, true
}

// ExpandHome replaces a leading `~/` with the user's home directory.
func ExpandHome(path string) string {
	if path == "" || !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

// ReadFile parses the config at path. A missing file is not an error: it
// returns an empty slice so "no ~/.ssh/config" can be reported as "nothing to
// import" rather than as a failure.
func ReadFile(path string) ([]Entry, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	entries, err := Parse(f)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		entries[i].IdentityFile = ExpandHome(entries[i].IdentityFile)
	}
	return entries, nil
}
