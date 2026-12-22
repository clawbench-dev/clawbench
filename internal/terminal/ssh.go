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

// SSHTarget is what the SSH connect dialog submits (or what a saved
// connection resolves to before dialing).
type SSHTarget struct {
	Host       string
	Port       int
	User       string
	Password   string
	PrivateKey string

	// HostKey is the fingerprint recorded for this target on an earlier
	// connect. Empty means "first connect, trust on first use". When set and
	// the server presents a different key the dial fails with
	// ErrCodeSSHHostKeyChanged.
	HostKey string
	// HostKeyIsKnown is set by the caller when this target came from a SAVED
	// connection, so the TOFU callback runs even when HostKey is still empty
	// (the first connect of a saved connection records the fingerprint; an
	// unsaved one has nowhere to record it and keeps accepting any key).
	HostKeyIsKnown bool
	// SeenHostKey receives the fingerprint the server actually presented, so
	// the caller can record it (first connect) or show it (mismatch). May be
	// nil.
	SeenHostKey func(fingerprint string)

	// Via is the connection-manager device id to dial THROUGH (design §10-1).
	// Empty means the server dials the target itself (the P1/P2 path). When
	// set, the bytes come from that device's byte stream instead of a local
	// TCP connection — the target is on a network the server cannot reach.
	//
	// ViaServiceID is the REGISTERED service on that device (device_services
	// row) whose endpoint the device is allowed to dial. The device is never
	// given a raw host:port, so this is mandatory whenever Via is set (§10-3).
	Via          string
	ViaServiceID string
}

// Error codes the frontend maps to its own copy. They are stable strings, not
// the Go error text: the terminal overlay shows the translated message for the
// code, and the raw error only as a last resort.
const (
	ErrCodeSSHUnreachable   = "ssh_unreachable"
	ErrCodeSSHAuthFailed    = "ssh_auth_failed"
	ErrCodeSSHKeyInvalid    = "ssh_key_invalid"
	ErrCodeSSHHandshake     = "ssh_handshake_failed"
	ErrCodeSSHHostKeyChange = "ssh_host_key_changed"
	ErrCodeSSHSessionEnded  = "ssh_session_ended"
	ErrCodeSSHSessionFailed = "ssh_session_failed"
	// ErrCodeSSHEgressOffline: the device chosen as the exit is not connected.
	// Reported instead of silently falling back to a direct dial (design §10-4:
	// the user picked that device, so only that device is tried).
	ErrCodeSSHEgressOffline = "ssh_egress_offline"
	// ErrCodeSSHEgressRefused: the device could not dial the registered service
	// endpoint (target down, wrong port, or the device refused).
	ErrCodeSSHEgressRefused = "ssh_egress_refused"
	// ErrCodeSSHEgressUnsupported: the device cannot carry byte streams
	// (no tcp_stream capability).
	ErrCodeSSHEgressUnsupported = "ssh_egress_unsupported"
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
	case errors.Is(err, sshclient.ErrHostKeyChanged):
		return ErrCodeSSHHostKeyChange
	// The device-exit failures come before the generic handshake bucket: a
	// dial through a device that is offline or refused to dial must not read as
	// "the SSH handshake failed".
	case errors.Is(err, ErrEgressOffline):
		return ErrCodeSSHEgressOffline
	case errors.Is(err, ErrEgressUnsupported):
		return ErrCodeSSHEgressUnsupported
	case errors.Is(err, ErrEgressRefused):
		return ErrCodeSSHEgressRefused
	default:
		return ErrCodeSSHHandshake
	}
}

// sshConfig builds the sshclient request from what the dialog submitted.
func sshConfig(t SSHTarget) sshclient.Config {
	cfg := sshclient.Config{
		Host:        t.Host,
		Port:        t.Port,
		User:        t.User,
		Password:    t.Password,
		PrivateKey:  t.PrivateKey,
		SeenHostKey: t.SeenHostKey,
	}
	// Only a target that carries a recorded fingerprint (a saved connection)
	// gets the TOFU check. The "connect once" path has nowhere to record one,
	// so it keeps accepting whatever the server presents.
	if t.HostKey != "" || t.HostKeyIsKnown {
		cfg.HostKeyCallback = sshclient.TOFU(t.HostKey)
	}
	return cfg
}

// TestSSHTarget dials the target (handshake + auth + a shell handshake) and
// immediately closes it: no terminal session is created and the returned
// fingerprint is not recorded anywhere (testing is not trusting).
//
// It returns the error code the UI understands ("" on success) and the
// fingerprint the server presented, which the caller may show to the user.
func TestSSHTarget(target SSHTarget) (errCode string, seenHostKey string, err error) {
	cfg := sshConfig(target)
	cfg.Cols, cfg.Rows = 80, 24
	// Always report the fingerprint, so the caller can show "last seen" vs
	// "seen now" for a mismatch.
	cfg.SeenHostKey = func(fp string) { seenHostKey = fp }
	shell, dialErr := sshclient.Dial(cfg)
	if dialErr != nil {
		return classifySSHError(dialErr), seenHostKey, dialErr
	}
	shell.Close()
	return "", seenHostKey, nil
}

// ProbeHostKey dials the target accepting any host key and returns the
// fingerprint the server presents. Used only by the "accept the new key"
// path, after the user has confirmed the mismatch.
func ProbeHostKey(target SSHTarget) (fingerprint string, errCode string, err error) {
	cfg := sshConfig(target)
	cfg.Cols, cfg.Rows = 80, 24
	// Bypass the TOFU check on purpose: this call is what reads the NEW key.
	cfg.HostKeyCallback = nil
	cfg.SeenHostKey = func(fp string) { fingerprint = fp }
	shell, dialErr := sshclient.Dial(cfg)
	if dialErr != nil {
		// Same classification as a real connect: an unreachable host must read
		// "cannot reach" here too, not a generic handshake failure.
		return fingerprint, classifySSHError(dialErr), dialErr
	}
	shell.Close()
	return fingerprint, "", nil
}
