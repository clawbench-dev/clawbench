package terminal

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// viaSSHTarget builds a target whose real address is unreachable from this
// machine but whose exit is the mapping listener at mappingPort.
func viaSSHTarget(mappingPort int) SSHTarget {
	return SSHTarget{
		Host:                "10.255.255.1", // nothing routes here; the mapping carries the bytes
		Port:                22,
		User:                "dev",
		Password:            testSSHPassword,
		ViaMappingLocalPort: mappingPort,
	}
}

// TestDialViaMapping_ReachesTargetThroughLocalPort: the SSH handshake runs over
// 127.0.0.1:<via_mapping_local_port> — the loopback listener a bridge mapping
// exposes — not over the (unreachable) target address.
func TestDialViaMapping_ReachesTargetThroughLocalPort(t *testing.T) {
	srv := newSSHTestServer(t)
	_, mappingPort := srv.hostPort(t)

	target := viaSSHTarget(mappingPort)
	cfg := sshConfig(target)
	cfg.Cols, cfg.Rows = 80, 24

	shell, err := dialViaMapping(target, cfg)
	if err != nil {
		t.Fatalf("dialViaMapping: %v", err)
	}
	defer shell.Close()

	// The shell is a real SSH channel: bytes come back through the mapping port.
	if _, err := shell.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	type readResult struct {
		n   int
		err error
		buf []byte
	}
	got := make(chan readResult, 1)
	go func() {
		buf := make([]byte, 32)
		n, err := shell.Read(buf)
		got <- readResult{n: n, err: err, buf: buf[:n]}
	}()
	select {
	case r := <-got:
		if r.err != nil {
			t.Fatalf("read: %v", r.err)
		}
		if !strings.Contains(string(r.buf), "ping") {
			t.Errorf("read %q, want the echoed ping", string(r.buf))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no echo came back through the mapping port")
	}
}

// TestNewSSHSession_ViaMappingOpensATab: the session path routes through the
// mapping when ViaMappingLocalPort is set.
func TestNewSSHSession_ViaMappingOpensATab(t *testing.T) {
	srv := newSSHTestServer(t)
	_, mappingPort := srv.hostPort(t)

	session, err := NewSSHSession("/tmp", viaSSHTarget(mappingPort), sshTestConfig(), 80, 24)
	if err != nil {
		t.Fatalf("NewSSHSession via mapping: %v", err)
	}
	defer session.Close()
	if session.Kind() != KindSSH {
		t.Errorf("Kind() = %q, want %q", session.Kind(), KindSSH)
	}
}

// closedLocalPort returns a loopback port that is known to have no listener.
func closedLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	_ = ln.Close()
	return addr.Port
}

// TestDialViaMapping_NoListenerIsEgressOffline: a mapping whose listener is not
// up (mapping disabled, bridge offline) reports the egress-offline code and
// never falls back to dialing the target directly.
func TestDialViaMapping_NoListenerIsEgressOffline(t *testing.T) {
	target := viaSSHTarget(closedLocalPort(t))
	cfg := sshConfig(target)

	_, err := dialViaMapping(target, cfg)
	if err == nil {
		t.Fatal("expected an error when the mapping listener is down")
	}
	if !errors.Is(err, ErrEgressOffline) {
		t.Errorf("err = %v, want ErrEgressOffline", err)
	}
	if code := classifySSHError(err); code != ErrCodeSSHEgressOffline {
		t.Errorf("classifySSHError = %q, want %q", code, ErrCodeSSHEgressOffline)
	}
}

// TestDialViaMapping_OutOfRangePortIsRefused: a nonsense port is refused before
// any dial.
func TestDialViaMapping_OutOfRangePortIsRefused(t *testing.T) {
	target := viaSSHTarget(70000)
	cfg := sshConfig(target)

	_, err := dialViaMapping(target, cfg)
	if !errors.Is(err, ErrEgressRefused) {
		t.Fatalf("err = %v, want ErrEgressRefused", err)
	}
	if code := classifySSHError(err); code != ErrCodeSSHEgressRefused {
		t.Errorf("classifySSHError = %q, want %q", code, ErrCodeSSHEgressRefused)
	}
}

// TestTestSSHTarget_ViaMapping: the dialog's "test connection" also goes
// through the mapping when one is selected.
func TestTestSSHTarget_ViaMapping(t *testing.T) {
	srv := newSSHTestServer(t)
	_, mappingPort := srv.hostPort(t)

	code, _, err := TestSSHTarget(viaSSHTarget(mappingPort))
	if err != nil {
		t.Fatalf("TestSSHTarget via mapping: %v (code %q)", err, code)
	}
	if code != "" {
		t.Errorf("code = %q, want empty", code)
	}
}
