package terminal

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/sshconn"
	"clawbench/internal/store"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── a device that carries a byte stream into a real SSH server ────────────

// egressSSHServer is a minimal password-auth SSH server the fake device dials.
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

// attachFakeDevice puts a device on the broker whose stream dials sshAddr.
// It mimics what the connector does: answer stream_open, pump bytes both ways.
func attachFakeDevice(t *testing.T, deviceID, sshAddr string) {
	t.Helper()
	b := deviceaccess.DefaultBroker()
	session := b.Attach(deviceID, 1, func(deviceaccess.DeviceCommand) bool { return true })
	t.Cleanup(func() { b.Detach(session) })

	conns := map[string]net.Conn{}
	session.SetStreamSender(func(f deviceaccess.StreamFrame) bool {
		switch f.Kind {
		case "open":
			nc, err := net.DialTimeout("tcp", sshAddr, 2*time.Second)
			if err != nil {
				go session.Resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: false, Error: "dial failed"})
				return true
			}
			conns[f.StreamID] = nc
			go session.Resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})
			go func(streamID string, c net.Conn) {
				buf := make([]byte, 4096)
				for {
					n, rErr := c.Read(buf)
					if n > 0 {
						if !b.DeliverStreamData(deviceID, streamID, append([]byte(nil), buf[:n]...)) {
							return
						}
					}
					if rErr != nil {
						b.CloseStreamFromDevice(deviceID, streamID)
						return
					}
				}
			}(f.StreamID, nc)
		case "data":
			if nc, ok := conns[f.StreamID]; ok {
				_, _ = nc.Write(f.Data)
			}
		case "close":
			if nc, ok := conns[f.StreamID]; ok {
				_ = nc.Close()
				delete(conns, f.StreamID)
			}
		}
		return true
	})
}

// egressDevice registers a device with tcp_stream and returns it.
func egressDevice(t *testing.T, name string, caps []string) deviceaccess.Device {
	t.Helper()
	netw, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	dev, _, err := deviceaccess.RegisterDeviceCredential(netw.ID, name, "connector", "linux-amd64", caps)
	require.NoError(t, err)
	return dev
}

// registerServiceOn inserts a device_services row for the project.
func registerServiceOn(t *testing.T, projectPath, serviceID, deviceID string) {
	t.Helper()
	projectID, err := store.ProjectIDForPath(projectPath)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, enabled, spec, spec_key)
		VALUES(?, ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', 1, '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, serviceID, projectID, deviceID)
	require.NoError(t, err)
}

// ── tests ────────────────────────────────────────────────────────────────

// TestSSHConnectViaDevice_ReachesTheTargetThroughTheStream is the P3 happy
// path: a saved connection with via set dials through the device's stream and
// opens a real SSH shell.
func TestSSHConnectViaDevice_ReachesTheTargetThroughTheStream(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	sshSrv := newEgressSSHServer(t)
	dev := egressDevice(t, "Office connector", []string{"tcp_probe", "tcp_stream"})
	attachFakeDevice(t, dev.ID, sshSrv.addr)

	project := t.TempDir()
	registerServiceOn(t, project, "svc-1", dev.ID)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "via-device", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, Via: dev.ID, ViaServiceID: "svc-1",
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		ErrCode   string `json:"errcode"`
		HostKey   string `json:"host_key"`
	}
	decodeRespJSON(t, w.Body, &out)
	require.True(t, out.OK, "connect through a device should succeed, errcode=%q", out.ErrCode)
	assert.NotEmpty(t, out.SessionID)
	assert.NotEmpty(t, out.HostKey, "TOFU still applies on the device path")
}

// TestSSHConnectViaDevice_OfflineDeviceReportsEgressOffline: the exit is not
// connected → a clear "egress offline" code, never a silent direct dial.
func TestSSHConnectViaDevice_OfflineDeviceReportsEgressOffline(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	dev := egressDevice(t, "Offline connector", []string{"tcp_probe", "tcp_stream"})
	project := t.TempDir()
	registerServiceOn(t, project, "svc-1", dev.ID)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "offline", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, Via: dev.ID, ViaServiceID: "svc-1",
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHEgressOffline, out.ErrCode)
}

// TestSSHConnectViaDevice_DeviceWithoutStreamCapability: a device that cannot
// carry streams is refused with its own code.
func TestSSHConnectViaDevice_DeviceWithoutStreamCapability(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	sshSrv := newEgressSSHServer(t)
	dev := egressDevice(t, "Native phone", []string{"tcp_probe"}) // no tcp_stream
	attachFakeDevice(t, dev.ID, sshSrv.addr)

	project := t.TempDir()
	registerServiceOn(t, project, "svc-1", dev.ID)

	created := mustCreateConn(t, sshconn.Connection{
		Name: "no-stream", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, Via: dev.ID, ViaServiceID: "svc-1",
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSSHEgressUnsupported, out.ErrCode)
}

// TestSSHConnectViaDevice_UnregisteredServiceIsRefused: design §10-3 — a via
// connection may only dial a service registered on that device in this project.
func TestSSHConnectViaDevice_UnregisteredServiceIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	sshSrv := newEgressSSHServer(t)
	dev := egressDevice(t, "Connector", []string{"tcp_probe", "tcp_stream"})
	attachFakeDevice(t, dev.ID, sshSrv.addr)

	project := t.TempDir()
	// NOTE: no device_services row for this project → the service does not exist.

	created := mustCreateConn(t, sshconn.Connection{
		Name: "unregistered", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, Via: dev.ID, ViaServiceID: "svc-missing",
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSSHConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK, "an unregistered service must never be dialed through a device")
	assert.Equal(t, terminal.ErrCodeSSHEgressRefused, out.ErrCode)
}

// TestSSHConnectViaDevice_ServiceOfAnotherDeviceIsRefused: the service must
// belong to the device named by via.
func TestSSHConnectViaDevice_ServiceOfAnotherDeviceIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	sshSrv := newEgressSSHServer(t)
	devA := egressDevice(t, "Connector A", []string{"tcp_probe", "tcp_stream"})
	devB := egressDevice(t, "Connector B", []string{"tcp_probe", "tcp_stream"})
	attachFakeDevice(t, devA.ID, sshSrv.addr)
	attachFakeDevice(t, devB.ID, sshSrv.addr)

	project := t.TempDir()
	registerServiceOn(t, project, "svc-b", devB.ID)

	// The connection names devA but the service belongs to devB.
	created := mustCreateConn(t, sshconn.Connection{
		Name: "mismatch", Host: "10.0.0.5", Port: 22, Username: "dev",
		Auth: sshconn.AuthPassword, Via: devA.ID, ViaServiceID: "svc-b",
	}, "secret")

	req := newRequest(t, http.MethodPost, "/api/terminal/ssh/connect", map[string]any{
		"connection_id": created.ID,
	})
	withProjectCookie(req, project)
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

// TestSSHConnections_ViaFieldsPersist: via / via_service_id survive a round
// trip, and a half-configured exit (via without a service) is rejected.
func TestSSHConnections_ViaFieldsPersist(t *testing.T) {
	setupSSHConnEnv(t)

	req := newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "via", "host": "10.0.0.5", "port": 22, "username": "dev",
		"auth": "password", "password": "x",
		"via": "dev-1", "via_service_id": "svc-1",
	})
	w := callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusCreated)

	var created struct {
		Connection sshconn.Connection `json:"connection"`
	}
	decodeRespJSON(t, w.Body, &created)
	assert.Equal(t, "dev-1", created.Connection.Via)
	assert.Equal(t, "svc-1", created.Connection.ViaServiceID)

	got, err := sshconn.Get(created.Connection.ID)
	require.NoError(t, err)
	assert.Equal(t, "dev-1", got.Via)
	assert.Equal(t, "svc-1", got.ViaServiceID)

	// via without a service is a half-configured exit → 400.
	req = newRequest(t, http.MethodPost, "/api/ssh-connections", map[string]any{
		"name": "half", "host": "10.0.0.5", "port": 22, "username": "dev",
		"auth": "password", "password": "x", "via": "dev-1",
	})
	w = callHandler(ServeSSHConnections, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestSSHConnectViaDevice_DirectConnectionIsUnaffected guards the other side:
// a connection without via keeps dialing directly (no device involved).
func TestSSHConnectViaDevice_DirectConnectionIsUnaffected(t *testing.T) {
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

// keep the context import used when a future test needs it
var _ = context.Background
