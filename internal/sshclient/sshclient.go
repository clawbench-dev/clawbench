// Package sshclient is ClawBench's SSH **client** — the mirror of internal/ssh,
// which is the SSH server the port-forward tunnel runs.
//
// It exists for one job: the Web terminal's SSH tabs (see
// docs/plans/2026-12-21-ssh-terminal-anywhere-design.md §3.1). The caller dials
// a machine the user typed in, opens a shell with a PTY, and then just reads
// and writes bytes — the ring buffer, replay and xterm rendering all stay in
// internal/terminal's Session.
package sshclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// Errors are sentinel values so the caller can turn a failed connect into the
// right message (the terminal reports them as ssh_* error codes).
var (
	// ErrUnreachable: TCP connect failed or timed out (host down, port closed,
	// wrong address).
	ErrUnreachable = errors.New("ssh: cannot reach the host")
	// ErrAuth: the server rejected the credentials (wrong user/password, or a
	// key the server does not accept).
	ErrAuth = errors.New("ssh: authentication failed")
	// ErrKeyInvalid: the pasted private key cannot be parsed at all (bad PEM,
	// truncated, or passphrase-protected).
	ErrKeyInvalid = errors.New("ssh: the private key cannot be used")
	// ErrHandshake: the TCP connection opened but the SSH handshake failed —
	// the port is not an SSH service, or the protocol versions disagree.
	ErrHandshake = errors.New("ssh: handshake failed")
)

// Config is one dial request. It is built from what the user typed into the
// SSH connect dialog; nothing here is read from config.yaml.
type Config struct {
	Host string
	Port int
	User string

	// Initial PTY size. Zero falls back to 80x24.
	Cols int
	Rows int

	// Exactly one of Password / PrivateKey is used (PrivateKey wins when both
	// are set, so a half-filled form cannot silently fall back to a password).
	Password   string
	PrivateKey string // PEM text pasted by the user

	// Timeout bounds the TCP connect plus the SSH handshake. Zero = 15s.
	Timeout time.Duration

	// HostKeyCallback verifies the server's host key. nil means "accept any
	// key" — still used by the "connect once, don't save" path. A saved
	// connection passes a TOFU callback (see TOFU()).
	HostKeyCallback gossh.HostKeyCallback

	// SeenHostKey receives the fingerprint (ssh.FingerprintSHA256 form) of the
	// host key the server presented, as soon as the handshake gets that far —
	// including when verification then rejects it. Nil = not interested (the
	// unsaved path). Written at most once from the handshake goroutine, so
	// callers must read it after Dial returns.
	SeenHostKey func(fingerprint string)
}

// defaultTimeout bounds a connect when Config.Timeout is zero. Long enough for
// a slow link, short enough that a dead host does not hang the request.
const defaultTimeout = 15 * time.Second

// Shell is one open SSH shell session with a PTY attached.
type Shell struct {
	client  *gossh.Client
	session *gossh.Session
	stdin   io.WriteCloser
	stdout  io.Reader
}

// Dial connects, authenticates and starts a shell with a PTY.
func Dial(cfg Config) (*Shell, error) {
	if cfg.Host == "" || cfg.User == "" {
		return nil, fmt.Errorf("%w: host and user are required", ErrHandshake)
	}
	port := cfg.Port
	if port == 0 {
		port = 22
	}
	cols, rows := cfg.Cols, cfg.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}

	auth, err := authMethods(cfg)
	if err != nil {
		return nil, err
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	hostKeyCallback := cfg.HostKeyCallback
	if hostKeyCallback == nil {
		// The "connect once, don't save" path has nowhere to keep a
		// fingerprint: accept whatever the server presents. Saved connections
		// go through TOFU() below instead.
		hostKeyCallback = gossh.InsecureIgnoreHostKey() //nolint:gosec // unsaved connect, see above
	}
	if cfg.SeenHostKey != nil {
		// Wrap so the fingerprint is reported even when the callback rejects
		// it: the UI needs "last seen / seen now" to explain a mismatch.
		inner := hostKeyCallback
		seen := cfg.SeenHostKey
		hostKeyCallback = func(hostname string, remote net.Addr, key gossh.PublicKey) error {
			seen(gossh.FingerprintSHA256(key))
			return inner(hostname, remote, key)
		}
	}

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	// DialContext with a deadline rather than net.DialTimeout: the linter
	// requires a context on every dial, and it is the same behavior.
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	// A half-open connection must not outlive the handshake budget.
	if dErr := conn.SetDeadline(time.Now().Add(timeout)); dErr != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, dErr)
	}

	return handshake(conn, addr, cfg, auth, hostKeyCallback, timeout, cols, rows)
}

// DialConn runs the SSH handshake over an ALREADY-OPEN connection instead of
// dialing TCP itself. The Web terminal's "via device" path uses it: the bytes
// come from the device's stream (a net.Conn adapter) because the target is on
// a network the server cannot reach.
//
// The connection is owned by the returned Shell — closing the shell closes it.
// `addr` is only used for the host-key callback's hostname argument.
func DialConn(conn net.Conn, addr string, cfg Config) (*Shell, error) {
	if cfg.User == "" {
		return nil, fmt.Errorf("%w: user is required", ErrHandshake)
	}
	cols, rows := cfg.Cols, cfg.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	auth, err := authMethods(cfg)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	hostKeyCallback := cfg.HostKeyCallback
	if hostKeyCallback == nil {
		hostKeyCallback = gossh.InsecureIgnoreHostKey() //nolint:gosec // unsaved connect, see Dial
	}
	if cfg.SeenHostKey != nil {
		inner := hostKeyCallback
		seen := cfg.SeenHostKey
		hostKeyCallback = func(hostname string, remote net.Addr, key gossh.PublicKey) error {
			seen(gossh.FingerprintSHA256(key))
			return inner(hostname, remote, key)
		}
	}
	if dErr := conn.SetDeadline(time.Now().Add(timeout)); dErr != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %w", ErrHandshake, dErr)
	}
	return handshake(conn, addr, cfg, auth, hostKeyCallback, timeout, cols, rows)
}

// handshake runs the SSH handshake over conn and opens a shell with a PTY.
// Shared by Dial (TCP) and DialConn (a stream through a device). On success
// the returned Shell owns conn.
func handshake(conn net.Conn, addr string, cfg Config, auth []gossh.AuthMethod,
	hostKeyCallback gossh.HostKeyCallback, timeout time.Duration, cols, rows int,
) (*Shell, error) {
	clientCfg := &gossh.ClientConfig{
		User:            cfg.User,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}
	c, chans, reqs, err := gossh.NewClientConn(conn, addr, clientCfg)
	if err != nil {
		_ = conn.Close()
		return nil, classifyHandshakeError(err)
	}
	// The deadline was only for the handshake; the shell lives indefinitely.
	if dErr := conn.SetDeadline(time.Time{}); dErr != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %w", ErrHandshake, dErr)
	}
	client := gossh.NewClient(c, chans, reqs)

	shell, err := openShell(client, cols, rows)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return shell, nil
}

// openShell opens a session on an established client, requests a PTY, starts a
// login shell and wires the pipes. Extracted from Dial so the connect path stays
// readable (and under the cyclomatic-complexity budget); every failure closes
// the session before returning, and the caller closes the client.
func openShell(client *gossh.Client, cols, rows int) (*Shell, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHandshake, err)
	}
	fail := func(cause error) (*Shell, error) {
		_ = session.Close()
		return nil, fmt.Errorf("%w: %w", ErrHandshake, cause)
	}

	modes := gossh.TerminalModes{
		gossh.ECHO:          1,
		gossh.TTY_OP_ISPEED: 14400,
		gossh.TTY_OP_OSPEED: 14400,
	}
	if ptyErr := session.RequestPty("xterm-256color", rows, cols, modes); ptyErr != nil {
		return fail(ptyErr)
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return fail(err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	if shellErr := session.Shell(); shellErr != nil {
		return fail(shellErr)
	}
	return &Shell{client: client, session: session, stdin: stdin, stdout: stdout}, nil
}

// maxAuthAttempts is the design §4.3 cap: a failed login (wrong password or
// key) is tried at most this many times and then reported. The server never
// retries automatically — a wrong credential must not be able to lock the
// remote account, and a retry loop would also hide the real error behind a
// delay.
//
// The cap is enforced by construction below: authMethods hands x/crypto/ssh
// EXACTLY ONE method, so the library has nothing to retry with after the first
// rejection. This constant documents the contract and is asserted by a test so
// a future edit cannot quietly widen the list.
const maxAuthAttempts = 3

// authMethods turns the config into the SSH auth list. A private key that fails
// to parse is reported as ErrKeyInvalid rather than silently dropped — the user
// needs to know their key is unusable, not that "authentication failed".
//
// Exactly one method is returned (see maxAuthAttempts): no fallback chain, no
// automatic retry.
func authMethods(cfg Config) ([]gossh.AuthMethod, error) {
	if strings.TrimSpace(cfg.PrivateKey) != "" {
		signer, err := gossh.ParsePrivateKey([]byte(cfg.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrKeyInvalid, err)
		}
		return []gossh.AuthMethod{gossh.PublicKeys(signer)}, nil
	}
	if cfg.Password != "" {
		return []gossh.AuthMethod{gossh.Password(cfg.Password)}, nil
	}
	return nil, fmt.Errorf("%w: no password or key supplied", ErrAuth)
}

// classifyHandshakeError maps a handshake failure onto the sentinel the caller
// reports to the user. x/crypto/ssh has no typed "auth failed" client error, so
// the distinction is made on its message.
func classifyHandshakeError(err error) error {
	// A host-key mismatch is its own thing: the caller turns it into
	// ssh_host_key_changed and asks the user to confirm, so it must not be
	// flattened into a generic handshake failure.
	if errors.Is(err, ErrHostKeyChanged) {
		return fmt.Errorf("%w: %w", ErrHostKeyChanged, err)
	}
	if strings.Contains(err.Error(), "unable to authenticate") {
		return fmt.Errorf("%w: %w", ErrAuth, err)
	}
	return fmt.Errorf("%w: %w", ErrHandshake, err)
}

// Read reads output from the remote shell. It returns io.EOF when the remote
// side closed the session.
func (s *Shell) Read(p []byte) (int, error) { return s.stdout.Read(p) }

// Write sends input to the remote shell.
func (s *Shell) Write(p []byte) (int, error) { return s.stdin.Write(p) }

// Resize tells the remote PTY its new size.
func (s *Shell) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	// x/crypto/ssh takes (height, width) — the opposite order from our own
	// cols/rows convention.
	return s.session.WindowChange(rows, cols)
}

// Wait blocks until the remote shell exits and returns its exit code. A session
// that ended without reporting a status (connection dropped mid-command) is
// reported as 0: there is no exit code to show, and the tab's "connection
// ended" state is driven by the read loop hitting EOF, not by this number.
func (s *Shell) Wait() int {
	err := s.session.Wait()
	if err == nil {
		return 0
	}
	var exitErr *gossh.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitStatus()
	}
	return 0
}

// Close ends the shell and drops the connection. Idempotent.
func (s *Shell) Close() {
	if s == nil {
		return
	}
	_ = s.session.Close()
	_ = s.client.Close()
}

// ErrHostKeyChanged is returned when the server's host key does not match the
// fingerprint recorded for this connection. The caller turns it into the
// ssh_host_key_changed error code and asks the user to confirm the new key.
var ErrHostKeyChanged = errors.New("ssh: the host key does not match the recorded fingerprint")

// TOFU returns the host-key callback for a saved connection (trust on first
// use): the first connect records the key, later connects must match it.
//
// `known` is the fingerprint stored for the connection (empty = never
// connected). When it is empty the callback accepts the key; the caller reads
// the fingerprint from SeenHostKey and stores it after a successful connect.
// When it is set and the server presents a different key the callback fails
// with ErrHostKeyChanged — never a silent accept.
func TOFU(known string) gossh.HostKeyCallback {
	return func(_ string, _ net.Addr, key gossh.PublicKey) error {
		if known == "" {
			// First connect: accept and let the caller record it.
			return nil
		}
		seen := gossh.FingerprintSHA256(key)
		if seen != known {
			return fmt.Errorf("%w: recorded %s, server presented %s", ErrHostKeyChanged, known, seen)
		}
		return nil
	}
}
