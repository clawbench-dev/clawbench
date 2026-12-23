package terminal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"clawbench/internal/sshclient"
)

// ErrEgressOffline means the mapping chosen as the exit is not accepting
// connections: the mapping is disabled, or the bridge behind it is offline.
var ErrEgressOffline = errors.New("ssh: the egress mapping is not reachable")

// ErrEgressUnsupported means the exit cannot carry byte streams. Kept so a
// caller that maps the sentinel still compiles; the mapping path never
// produces it (every mapping listener is a plain TCP byte stream).
var ErrEgressUnsupported = errors.New("ssh: the egress does not support streams")

// ErrEgressRefused means the exit could not carry the connection (the mapping
// port is out of range, or the mapping behind it refused to dial the target).
var ErrEgressRefused = errors.New("ssh: the egress could not dial the target")

// egressDialTimeout bounds dialing the mapping's loopback listener. It is the
// local connect, not the SSH handshake (which has its own budget in
// sshclient.Config.Timeout).
const egressDialTimeout = 10 * time.Second

// dialSSH establishes an SSH shell: directly when no mapping exit is selected,
// otherwise through the mapping's loopback listener.
func dialSSH(target SSHTarget, sshCfg sshclient.Config) (*sshclient.Shell, error) {
	if target.ViaMappingLocalPort > 0 {
		return dialViaMapping(target, sshCfg)
	}
	return sshclient.Dial(sshCfg)
}

// dialViaMapping runs the SSH handshake over the loopback TCP listener a port
// mapping exposes: 127.0.0.1:<local port> relays the bytes to a target this
// server cannot reach itself. The caller (the handler) has already checked the
// mapping exists, is enabled and is a bridge mapping — this function only
// dials the local port it is handed.
func dialViaMapping(target SSHTarget, sshCfg sshclient.Config) (*sshclient.Shell, error) {
	port := target.ViaMappingLocalPort
	if port > 65535 {
		return nil, fmt.Errorf("%w: via_mapping_local_port %d is out of range", ErrEgressRefused, port)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	dialer := net.Dialer{Timeout: egressDialTimeout}
	conn, err := dialer.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		// Nobody is listening: the mapping is disabled or the bridge behind it
		// is offline. Never fall back to a direct dial.
		return nil, fmt.Errorf("%w: %w", ErrEgressOffline, err)
	}
	shell, err := sshclient.DialConn(conn, addr, sshCfg)
	if err != nil {
		// DialConn closes the conn on failure, which closes the mapping side too.
		return nil, err
	}
	return shell, nil
}
