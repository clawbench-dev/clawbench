package terminal

import (
	"errors"
	"os"

	"clawbench/internal/sshclient"
)

// sshBackend wraps an SSH shell as a terminal backend. There is no local PTY:
// ptyFile returns nil, which is what makes the two /proc-based probes (live cwd
// and "is the foreground process a shell") degrade to their documented
// fallbacks instead of reporting this machine's state for a remote shell.
type sshBackend struct {
	shell *sshclient.Shell
}

func (b *sshBackend) Read(p []byte) (int, error)  { return b.shell.Read(p) }
func (b *sshBackend) Write(p []byte) (int, error) { return b.shell.Write(p) }

func (b *sshBackend) Resize(cols, rows uint16) error {
	return b.shell.Resize(int(cols), int(rows))
}

// Terminate closes the SSH channel: the remote shell gets EOF/SIGHUP and the
// read loop returns. ForceTerminate is a no-op because there is nothing left to
// escalate to — the channel is already closed.
func (b *sshBackend) Terminate()      { b.shell.Close() }
func (b *sshBackend) ForceTerminate() {}

func (b *sshBackend) Wait() int { return b.shell.Wait() }

func (b *sshBackend) Close() { b.shell.Close() }

func (b *sshBackend) ptyFile() *os.File { return nil }

// SSHTarget is what the SSH connect dialog submits.
type SSHTarget struct {
	Host       string
	Port       int
	User       string
	Password   string
	PrivateKey string
}

// Error codes the frontend maps to its own copy. They are stable strings, not
// the Go error text: the terminal overlay shows the translated message for the
// code, and the raw error only as a last resort.
const (
	ErrCodeSSHUnreachable   = "ssh_unreachable"
	ErrCodeSSHAuthFailed    = "ssh_auth_failed"
	ErrCodeSSHKeyInvalid    = "ssh_key_invalid"
	ErrCodeSSHHandshake     = "ssh_handshake_failed"
	ErrCodeSSHSessionEnded  = "ssh_session_ended"
	ErrCodeSSHSessionFailed = "ssh_session_failed"
)

// classifySSHError turns a dial failure into the error code the UI understands.
func classifySSHError(err error) string {
	switch {
	case errors.Is(err, sshclient.ErrUnreachable):
		return ErrCodeSSHUnreachable
	case errors.Is(err, sshclient.ErrAuth):
		return ErrCodeSSHAuthFailed
	case errors.Is(err, sshclient.ErrKeyInvalid):
		return ErrCodeSSHKeyInvalid
	default:
		return ErrCodeSSHHandshake
	}
}

// sshConfig builds the sshclient request from what the dialog submitted.
func sshConfig(t SSHTarget) sshclient.Config {
	return sshclient.Config{
		Host:       t.Host,
		Port:       t.Port,
		User:       t.User,
		Password:   t.Password,
		PrivateKey: t.PrivateKey,
	}
}
