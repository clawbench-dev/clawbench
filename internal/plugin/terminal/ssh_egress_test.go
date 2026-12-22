package terminal

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/sshconn"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── a device that carries a byte stream into a real SSH server ────────────

// egressSSHServer is a minimal password-auth SSH server the fake bridge device
// dials.
type egressSSHServer struct {
	addr string
}

func newEgressSSHServer(t *testing.T) *egressSSHServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(key)
	require.NoError(t, err)

	cfg := &gossh.ServerConfig{
		PasswordCallback: func(_ gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
			if string(pw) == "secret" {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, chans, reqs, err := gossh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				go gossh.DiscardRequests(reqs)
				for ch := range chans {
					channel, requests, err := ch.Accept()
					if err != nil {
						return
					}
					go func() {
						defer channel.Close()
						for req := range requests {
							_ = req.Reply(true, nil)
						}
					}()
				}
			}()
		}
	}()
	return &egressSSHServer{addr: ln.Addr().String()}
}

// egressDevice registers a connector device with the supplied capabilities.
func egressDevice(t *testing.T, name string, caps []string) deviceaccess.Device {
	t.Helper()
	dev, _, err := deviceaccess.RegisterDeviceCredential("", name, "connector", "linux-amd64", caps)
	require.NoError(t, err)
	return dev
}

// registerBridgeMapping adds a bridge mapping targeting host:port on deviceID
// and returns its server-side loopback listen port.
func registerBridgeMapping(t *testing.T, reg *portregistry.Registry, deviceID, protocol, host string, port int) int {
	t.Helper()
	localPort, err := reg.RegisterMapping(portregistry.MappingInput{
		Port:       port,
		Host:       host,
		Name:       "bridge " + protocol,
		Protocol:   protocol,
		Direction:  model.DirectionReverse,
		TargetKind: model.TargetKindBridge,
		DeviceID:   deviceID,
	})
	require.NoError(t, err)
	return localPort
}

// ── tests ────────────────────────────────────────────────────────────────

// TestSSHConnectViaMapping_ReachesTheTargetThroughTheMapping is the happy
// path: a saved connection with via_mapping_local_port set dials the mapping's
// loopback listener, which streams through the bridge device to the SSH server.
func TestSSHConnectViaMapping_ReachesTheTargetThroughTheMapping(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	sshSrv := newEgressSSHServer(t)
	dev := egressDevice(t, "Office bridge", []string{"tcp_probe", "tcp_stream"})
	attachBridgeDevice(t, dev.ID, sshSrv.addr)
	host, port := splitAddr(t, sshSrv.addr)
	localPort := registerBridgeMapping(t, reg, dev.ID, model.ProtoSSH, host, port)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "via-bridge", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, ViaMappingLocalPort: localPort,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		ErrCode   string `json:"errcode"`
		HostKey   string `json:"host_key"`
	}
	decodeRespJSON(t, w.Body, &out)
	require.True(t, out.OK, "connect through a mapping should succeed, errcode=%q", out.ErrCode)
	assert.NotEmpty(t, out.SessionID)
	assert.NotEmpty(t, out.HostKey, "TOFU still applies on the mapping path")
}

// TestSSHConnectViaMapping_UnknownMappingIsRefused: the mapping table is the
// only whitelist of exits; a port that names no mapping is refused before
// anything is dialed.
func TestSSHConnectViaMapping_UnknownMappingIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	withProxyRegistry(t)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "unknown-mapping", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, ViaMappingLocalPort: freeLocalPort(t),
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK, "an unknown mapping must never be dialed")
	assert.Equal(t, terminal.ErrCodeSSHEgressRefused, out.ErrCode)
}

// TestSSHConnectViaMapping_DisabledMappingIsRefused: a disabled mapping is
// refused (its loopback listener is down, and the mapping row says disabled).
func TestSSHConnectViaMapping_DisabledMappingIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	dev := egressDevice(t, "Bridge", []string{"tcp_probe", "tcp_stream"})
	localPort := registerBridgeMapping(t, reg, dev.ID, model.ProtoSSH, "10.0.0.5", 22)
	require.NoError(t, reg.SetPortEnabled(localPort, false))

	created := mustCreateConn(t, sshconn.Connection{
		Name: "disabled-mapping", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, ViaMappingLocalPort: localPort,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHEgressRefused, out.ErrCode)
}

// TestSSHConnectViaMapping_NonBridgeMappingIsRefused: an exit must be a bridge
// mapping; a local target mapping of the same port is not an eligible exit.
func TestSSHConnectViaMapping_NonBridgeMappingIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	localPort, err := reg.RegisterMapping(portregistry.MappingInput{
		Port:      22,
		Host:      "127.0.0.1",
		Name:      "local-ssh",
		Protocol:  model.ProtoSSH,
		Direction: model.DirectionReverse,
	})
	require.NoError(t, err)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "local-mapping", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, ViaMappingLocalPort: localPort,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHEgressRefused, out.ErrCode)
}

// TestSSHConnectViaMapping_OfflineBridgeFails: a valid enabled bridge mapping
// whose bridge device is offline never falls back to a direct dial; the
// connect reports failure with an error code.
func TestSSHConnectViaMapping_OfflineBridgeFails(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	dev := egressDevice(t, "Offline bridge", []string{"tcp_probe", "tcp_stream"})
	localPort := registerBridgeMapping(t, reg, dev.ID, model.ProtoSSH, "10.0.0.5", 22)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "offline-bridge", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, ViaMappingLocalPort: localPort,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK, "an offline bridge must not silently succeed")
	assert.NotEmpty(t, out.ErrCode)
}

// TestSSHConnections_ViaMappingLocalPortPersists: via_mapping_local_port
// survives a round trip and a negative port is rejected.
func TestSSHConnections_ViaMappingLocalPortPersists(t *testing.T) {
	setupSSHConnEnv(t)

	req := newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "via", "host": "10.0.0.5", "port": 22, "username": "dev",
		"auth": "password", "password": "x",
		"via_mapping_local_port": 2222,
	})
	w := callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusCreated)

	var created struct {
		Connection sshconn.Connection `json:"connection"`
	}
	decodeRespJSON(t, w.Body, &created)
	assert.Equal(t, 2222, created.Connection.ViaMappingLocalPort)

	got, err := sshconn.Get(created.Connection.ID)
	require.NoError(t, err)
	assert.Equal(t, 2222, got.ViaMappingLocalPort)

	// Omitting the field stores a direct dial (0).
	req = newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "direct", "host": "10.0.0.6", "port": 22, "username": "dev",
		"auth": "password", "password": "x",
	})
	w = callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusCreated)
	var direct struct {
		Connection sshconn.Connection `json:"connection"`
	}
	decodeRespJSON(t, w.Body, &direct)
	assert.Equal(t, 0, direct.Connection.ViaMappingLocalPort)

	// A negative port is not a valid local port.
	req = newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "bad", "host": "10.0.0.7", "port": 22, "username": "dev",
		"auth": "password", "password": "x", "via_mapping_local_port": -1,
	})
	w = callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestSSHConnectDirect_DirectConnectionIsUnaffected guards the other side:
// a connection with ViaMappingLocalPort 0 keeps dialing directly.
func TestSSHConnectDirect_DirectConnectionIsUnaffected(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	sshSrv := newEgressSSHServer(t)
	host, port := splitAddr(t, sshSrv.addr)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "direct", Host: host, Port: port, Username: "dev",
		Auth: sshconn.AuthPassword,
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.True(t, out.OK, "a direct connection must keep working, errcode=%q", out.ErrCode)
}

func splitAddr(t *testing.T, addr string) (string, int) {
	t.Helper()
	h, p, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	return h, port
}
