package terminal

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/handlertest"
	"clawbench/internal/portregistry"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// 夹具本体在 internal/handlertest（各功能插件共用）。terminal 比它多要几张表：
// 命令历史与按键配置，都在终端接口的读写路径上。
type testEnv = handlertest.Env

const terminalExtraDDL = `
CREATE TABLE IF NOT EXISTS terminal_quick_commands (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	label TEXT NOT NULL,
	command TEXT NOT NULL,
	hidden INTEGER NOT NULL DEFAULT 0,
	auto_execute INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	project_id INTEGER DEFAULT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS chat_quick_send (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	label TEXT NOT NULL,
	command TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	project_id INTEGER DEFAULT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS terminal_key_config (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL,
	key_id TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(type, key_id)
);`

// forwardedPortsDDL mirrors the post-unification forwarded_ports shape the port
// registry persists bridge/serial mappings into (internal/db/schema_init.go).
const forwardedPortsDDL = `
CREATE TABLE IF NOT EXISTS forwarded_ports (
	local_port INTEGER PRIMARY KEY,
	port INTEGER NOT NULL,
	host TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL DEFAULT 'http',
	direction TEXT NOT NULL DEFAULT 'forward',
	enabled INTEGER NOT NULL DEFAULT 1,
	source TEXT NOT NULL DEFAULT 'manual',
	target_kind TEXT NOT NULL DEFAULT 'local',
	device_id TEXT NOT NULL DEFAULT '',
	serial_spec TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);`

func setupTestEnv(t *testing.T) (*testEnv, func()) {
	t.Helper()
	env, teardown := handlertest.Setup(t)

	_, err := store.WriteExec(dbschema.TerminalHistoryDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(terminalExtraDDL)
	require.NoError(t, err)
	// Saved SSH connections + the credential vault their secrets live in.
	_, err = store.WriteExec(dbschema.SSHConnectionsDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(dbschema.SecretsDDL)
	require.NoError(t, err)
	// Connection-manager tables: bridge device identities and the port mapping
	// table a saved SSH/serial connection exits through.
	_, err = store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(forwardedPortsDDL)
	require.NoError(t, err)

	return env, teardown
}

// withProxyRegistry installs a fresh port registry as the global ProxyService
// for the duration of the test.
func withProxyRegistry(t *testing.T) *portregistry.Registry {
	t.Helper()
	orig := portregistry.ProxyService
	reg := portregistry.NewProxyRegistry(0)
	portregistry.ProxyService = reg
	t.Cleanup(func() {
		reg.Stop()
		portregistry.ProxyService = orig
	})
	return reg
}

// waitFor polls cond until it holds or the timeout expires.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// freeLocalPort returns a loopback port with no listener bound.
func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

// fakeBridgeDevice stands in for a bridge client's device channel: it answers
// stream_open and, when dialAddr is set, dials that address and relays bytes
// both ways (the SSH tests' target). Without dialAddr bytes the server pushes
// are collected on dataCh for the test to inspect.
type fakeBridgeDevice struct {
	deviceID string

	mu       sync.Mutex
	frames   []deviceaccess.StreamFrame
	resolve  func(deviceaccess.DeviceResult) bool
	dialAddr string
	conns    map[string]net.Conn
	dataCh   chan []byte
}

// attachBridgeDevice puts a fake bridge device on the default broker and
// answers stream_open. dialAddr, when non-empty, is dialed for every open
// stream and bytes are pumped in both directions.
func attachBridgeDevice(t *testing.T, deviceID, dialAddr string) *fakeBridgeDevice {
	t.Helper()
	b := deviceaccess.DefaultBroker()
	d := &fakeBridgeDevice{
		deviceID: deviceID,
		dialAddr: dialAddr,
		conns:    map[string]net.Conn{},
		dataCh:   make(chan []byte, 64),
	}
	session := b.AttachWithStreamSender(deviceID, 1,
		func(deviceaccess.DeviceCommand) bool { return true },
		func(f deviceaccess.StreamFrame) bool { return d.onFrame(b, f) },
	)
	d.mu.Lock()
	d.resolve = session.Resolve
	d.mu.Unlock()
	t.Cleanup(func() {
		b.Detach(session)
		d.closeConns()
	})
	return d
}

func (d *fakeBridgeDevice) onFrame(b *deviceaccess.Broker, f deviceaccess.StreamFrame) bool {
	d.mu.Lock()
	d.frames = append(d.frames, f)
	resolve := d.resolve
	dialAddr := d.dialAddr
	d.mu.Unlock()

	switch f.Kind {
	case "open":
		if dialAddr == "" {
			go resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})
			return true
		}
		go func() {
			nc, err := net.DialTimeout("tcp", dialAddr, 2*time.Second)
			if err != nil {
				resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: false, Error: "dial failed"})
				return
			}
			d.mu.Lock()
			d.conns[f.StreamID] = nc
			d.mu.Unlock()
			resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})

			buf := make([]byte, 4096)
			for {
				n, rErr := nc.Read(buf)
				if n > 0 {
					if !b.DeliverStreamData(d.deviceID, f.StreamID, append([]byte(nil), buf[:n]...)) {
						break
					}
				}
				if rErr != nil {
					break
				}
			}
			b.CloseStreamFromDevice(d.deviceID, f.StreamID)
			_ = nc.Close()
		}()
	case "data":
		d.mu.Lock()
		nc := d.conns[f.StreamID]
		d.mu.Unlock()
		if nc != nil {
			_, _ = nc.Write(f.Data)
			return true
		}
		select {
		case d.dataCh <- append([]byte(nil), f.Data...):
		default:
		}
	case "close":
		d.mu.Lock()
		nc := d.conns[f.StreamID]
		delete(d.conns, f.StreamID)
		d.mu.Unlock()
		if nc != nil {
			_ = nc.Close()
		}
	}
	return true
}

func (d *fakeBridgeDevice) framesOfKind(kind string) []deviceaccess.StreamFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []deviceaccess.StreamFrame
	for _, f := range d.frames {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

func (d *fakeBridgeDevice) closeConns() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, nc := range d.conns {
		_ = nc.Close()
		delete(d.conns, id)
	}
}

func newRequest(t *testing.T, method, path string, body any) *http.Request {
	return handlertest.NewRequest(t, method, path, body)
}

func callHandler(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	return handlertest.Call(handler, req)
}

func decodeRespJSON(t *testing.T, body io.Reader, target any) {
	t.Helper()
	if err := json.NewDecoder(body).Decode(target); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
}

func assertOK(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	handlertest.AssertStatus(t, w, http.StatusOK)
}

func assertStatus(t *testing.T, w *httptest.ResponseRecorder, expected int) {
	t.Helper()
	handlertest.AssertStatus(t, w, expected)
}

func withProjectCookie(req *http.Request, projectPath string) *http.Request {
	return handlertest.WithProjectCookie(req, projectPath)
}
