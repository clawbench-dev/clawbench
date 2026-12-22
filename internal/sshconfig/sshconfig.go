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
// is skipped — but its values (User / Port / IdentityFile) ARE applied as
// fallbacks to the blocks that DO name a host, which is how real
// ~/.ssh/config files almost always configure the user.
func Parse(r io.Reader) ([]Entry, error) {
	p := &parser{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(stripComment(strings.TrimSpace(sc.Text())))
		if line == "" {
			continue
		}
		// Key and value are separated by whitespace OR `=` (OpenSSH allows both).
		key, value, ok := splitKV(line)
		if !ok {
			continue
		}
		p.apply(strings.ToLower(key), value)
	}
	p.flush()
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return p.out, nil
}

// parser is the block-at-a-time state machine behind Parse. Split out (and
// into one method per directive) so the per-key rules stay readable.
type parser struct {
	out         []Entry
	cur         []Entry // the entries of the block being read
	curDefaults Entry   // values seen inside the current block
	wildcard    Entry   // defaults from a `Host *` / pattern block
	inWildcard  bool
}

// apply handles one directive line of the block currently being read.
func (p *parser) apply(key, value string) {
	switch key {
	case "host":
		p.flush()
		p.startHostBlock(value)
	case "hostname":
		p.setField(value, func(e *Entry) *string { return &e.HostName })
	case "port":
		if n, err := strconv.Atoi(value); err == nil && n > 0 && n < 65536 {
			p.setPort(n)
		}
	case "user":
		p.setField(value, func(e *Entry) *string { return &e.User })
	case "identityfile":
		p.setField(value, func(e *Entry) *string { return &e.IdentityFile })
	default:
		// Ignored on purpose: ProxyJump / ProxyCommand / LocalForward /
		// RemoteForward / ForwardAgent ... — see the package comment.
	}
}

// startHostBlock begins a new Host block: its named aliases become entries,
// and a block of only patterns (`Host *`) is remembered as the defaults-only
// block whose values apply to every named host.
func (p *parser) startHostBlock(value string) {
	named := 0
	for _, alias := range strings.Fields(value) {
		// `Host *` / `Host *.example.com` are patterns, not addresses.
		if strings.ContainsAny(alias, "*?!") {
			continue
		}
		p.cur = append(p.cur, Entry{Host: alias})
		named++
	}
	p.inWildcard = named == 0
}

// setField assigns one string field on every entry of the current block and
// remembers it as the block's default.
func (p *parser) setField(value string, field func(*Entry) *string) {
	*field(&p.curDefaults) = value
	for i := range p.cur {
		*field(&p.cur[i]) = value
	}
}

// setPort is setField for the numeric Port field.
func (p *parser) setPort(port int) {
	p.curDefaults.Port = port
	for i := range p.cur {
		p.cur[i].Port = port
	}
}

// flush finishes the current block: a wildcard block folds its values into the
// global defaults; a named block emits entries with the values it left out
// filled from its own defaults, then the wildcard block, then OpenSSH's
// built-ins.
func (p *parser) flush() {
	if p.inWildcard {
		p.mergeWildcardDefaults()
	} else {
		p.emit()
	}
	p.cur = nil
	p.curDefaults = Entry{}
	p.inWildcard = false
}

// mergeWildcardDefaults folds a `Host *` block into the global defaults. The
// first value seen wins (OpenSSH's rule).
func (p *parser) mergeWildcardDefaults() {
	if p.wildcard.User == "" {
		p.wildcard.User = p.curDefaults.User
	}
	if p.wildcard.IdentityFile == "" {
		p.wildcard.IdentityFile = p.curDefaults.IdentityFile
	}
	if p.wildcard.Port == 0 {
		p.wildcard.Port = p.curDefaults.Port
	}
}

// emit appends the current block's entries with their inherited values.
func (p *parser) emit() {
	for i := range p.cur {
		p.out = append(p.out, p.resolve(p.cur[i]))
	}
}

// resolve fills in what an entry left out: the block's own defaults, then the
// wildcard block's, then the OpenSSH built-ins.
func (p *parser) resolve(e Entry) Entry {
	if e.HostName == "" {
		e.HostName = e.Host
	}
	e.Port = firstNonZero(e.Port, p.curDefaults.Port, p.wildcard.Port, 22)
	e.User = firstNonEmpty(e.User, p.curDefaults.User, p.wildcard.User)
	e.IdentityFile = firstNonEmpty(e.IdentityFile, p.curDefaults.IdentityFile, p.wildcard.IdentityFile)
	return e
}

func firstNonZero(values ...int) int {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// stripComment drops an OpenSSH trailing comment. A `#` outside quotes starts a
// comment when it is the first character of the line or follows whitespace —
// the same rule OpenSSH's own parser applies (`Host c # note` names `c`, and
// `User bob # note` sets the user to `bob`).
func stripComment(line string) string {
	var quote byte
	for i := range len(line) {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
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
