package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/store"

	"net/url"

	"clawbench/internal/model"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dialStreamCaller opens the caller-facing stream socket for device_id +
// service_id (authenticated via the request cookie, checked by the middleware
// in production — here we call the handler directly, like the other tests).
func dialStreamCaller(t *testing.T, deviceID, serviceID, project string) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionStream))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
		"/api/connections/stream?device_id=" + deviceID + "&service_id=" + serviceID
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{projectCookieHeader(project)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

// waitOnline blocks until the device's command channel is attached.
func waitOnline(t *testing.T, deviceID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !deviceaccess.DefaultBroker().IsOnline(deviceID) {
		if time.Now().After(deadline) {
			t.Fatal("device session did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// projectCookieHeader builds the scoped project cookie the handlers resolve
// the active project from (name is port-scoped, value is URL-escaped).
func projectCookieHeader(project string) string {
	c := &http.Cookie{Name: model.ScopedCookieName("clawbench_project"), Value: url.QueryEscape(project)}
	return c.Name + "=" + c.Value
}

// playDeviceStream makes the device connection answer stream_open (with
// stream_ready) and echo every stream_data chunk back.
func playDeviceStream(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var f deviceWSStreamFrame
			if json.Unmarshal(data, &f) != nil {
				continue
			}
			switch f.Type {
			case "stream_open":
				reply, _ := json.Marshal(map[string]any{
					"type": "stream_ready", "stream_id": f.StreamID, "ok": true,
				})
				_ = conn.Write(ctx, websocket.MessageText, reply)
			case "stream_data":
				// Echo the caller's bytes straight back as device → server data.
				reply, _ := json.Marshal(map[string]any{
					"type": "stream_data", "stream_id": f.StreamID, "data": f.Data,
				})
				_ = conn.Write(ctx, websocket.MessageText, reply)
			case "stream_close":
				reply, _ := json.Marshal(map[string]any{
					"type": "stream_close", "stream_id": f.StreamID,
				})
				_ = conn.Write(ctx, websocket.MessageText, reply)
			}
		}
	}()
}

// TestConnectionStreamRelaysBytesThroughTheDevice: the caller's binary frame
// reaches the device and the device's answer comes back to the caller.
func TestConnectionStreamRelaysBytesThroughTheDevice(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	// A registered SSH service on this device; endpoint is the service's own
	// host/port (never taken from the caller).
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	devConn := dialDeviceWS(t, credential)
	waitOnline(t, device.ID)
	playDeviceStream(t, devConn)

	// The handler needs the project cookie to resolve the project; call it
	// through a real mux so connectionProjectID sees the cookie.
	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionStream))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
		"/api/connections/stream?device_id=" + device.ID + "&service_id=s1"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	caller, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{projectCookieHeader(project)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = caller.CloseNow() })

	require.NoError(t, caller.Write(ctx, websocket.MessageBinary, []byte("ping")))

	typ, data, err := caller.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, websocket.MessageBinary, typ)
	assert.Equal(t, "ping", string(data))
	_ = devConn.CloseNow()
	waitDeviceGone(t, device.ID)
}

// TestConnectionStreamRequiresOnlineDeviceAndOwnedService pins the gates.
func TestConnectionStreamRequiresOnlineDeviceAndOwnedService(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, _, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	other, _, err := deviceaccess.RegisterDeviceCredential(network.ID, "Other", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	// Offline device → 409.
	offline := connectionReq(t, http.MethodGet,
		"/api/connections/stream?device_id="+device.ID+"&service_id=s1", nil, project)
	assert.Equal(t, http.StatusConflict, callHandler(ServeConnectionStream, offline).Code)

	// Service belonging to another device → 404 (the caller cannot target a
	// service through a device that does not own it).
	cross := connectionReq(t, http.MethodGet,
		"/api/connections/stream?device_id="+other.ID+"&service_id=s1", nil, project)
	assert.Equal(t, http.StatusNotFound, callHandler(ServeConnectionStream, cross).Code)

	// Missing params → 400.
	assert.Equal(t, http.StatusBadRequest, callHandler(ServeConnectionStream,
		connectionReq(t, http.MethodGet, "/api/connections/stream?device_id="+device.ID, nil, project)).Code)
}

// TestConnectionStreamRefusedDialIsReported: a device that cannot dial answers
// stream_ready ok=false, and the caller gets an error frame rather than a hang.
func TestConnectionStreamRefusedDialIsReported(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	devConn := dialDeviceWS(t, credential)
	waitOnline(t, device.ID)

	// Device answers the open with a refusal.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for {
			typ, data, err := devConn.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var f deviceWSStreamFrame
			if json.Unmarshal(data, &f) != nil {
				continue
			}
			if f.Type == "stream_open" {
				reply, _ := json.Marshal(map[string]any{
					"type": "stream_ready", "stream_id": f.StreamID, "ok": false, "error": "connection refused",
				})
				_ = devConn.Write(ctx, websocket.MessageText, reply)
				return
			}
		}
	}()

	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionStream))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
		"/api/connections/stream?device_id=" + device.ID + "&service_id=s1"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	caller, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{projectCookieHeader(project)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = caller.CloseNow() })

	typ, data, err := caller.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, websocket.MessageText, typ)
	assert.Contains(t, string(data), "connection refused")
	_ = devConn.CloseNow()
	waitDeviceGone(t, device.ID)
	_ = net.Dialer{} // keep net imported if future edits drop its use
}

// TestConnectionStreamRequiresStreamCapability: a device that advertises no
// tcp_stream (today's native channels) is refused with a clear 400 instead of
// a stream that would sit waiting for a dial the device never answers.
func TestConnectionStreamRequiresStreamCapability(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	// probe+scan only: no tcp_stream.
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Phone", "native", "android", []string{"tcp_probe", "lan_scan"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	conn := dialDeviceWS(t, credential)
	waitOnline(t, device.ID)

	rec := callHandler(ServeConnectionStream, connectionReq(t,
		http.MethodGet, "/api/connections/stream?device_id="+device.ID+"&service_id=s1", nil, project))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "ConnectionDeviceLacksCapability")
	waitDeviceGone(t, device.ID, conn)
}

// TestConnectionTestRequiresProbeCapability: /api/connections/test refuses a
// device that does not declare tcp_probe (no silent downgrade to a server-side
// dial the device never performed).
func TestConnectionTestRequiresProbeCapability(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	// lan_scan only: no tcp_probe.
	device, _, err := deviceaccess.RegisterDeviceCredential(network.ID, "Scanner", "connector", "linux-amd64", []string{"lan_scan"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	rec := callHandler(ServeConnectionTest, connectionReq(t,
		http.MethodPost, "/api/connections/test", map[string]any{"device_id": device.ID, "service_id": "s1"}, project))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "ConnectionDeviceLacksCapability")
}

// TestConnectionStreamLargeFrameDoesNotKillDeviceChannel: the caller's binary
// frame is relayed to the device as a base64 JSON frame (4/3 bigger). With the
// caller cap at 256KiB the forwarded frame is ~350KB — well inside the device
// channel's 2MiB read limit, so a full-size chunk must NOT get the device
// channel closed with "message too big" (which would take probe/scan and every
// other stream on that device down with it).
func TestConnectionStreamLargeFrameDoesNotKillDeviceChannel(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	devConn := dialDeviceWS(t, credential)
	waitOnline(t, device.ID)
	playDeviceStream(t, devConn)

	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionStream))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
		"/api/connections/stream?device_id=" + device.ID + "&service_id=s1"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	caller, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{projectCookieHeader(project)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = caller.CloseNow() })
	caller.SetReadLimit(2 << 20)

	// 200KiB: under the caller's 256KiB cap, ~267KB after base64 on the device
	// side — exactly the size that used to exceed the device channel's limit.
	big := bytes.Repeat([]byte("A"), 200*1024)
	require.NoError(t, caller.Write(ctx, websocket.MessageBinary, big))

	typ, data, err := caller.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, websocket.MessageBinary, typ)
	assert.Equal(t, len(big), len(data), "the whole chunk must come back, not a truncated one")

	// The device channel is still alive: the device is still online and a
	// second chunk still flows (the old bug closed the whole channel).
	require.True(t, deviceaccess.DefaultBroker().IsOnline(device.ID), "a large frame must not kill the device channel")
	require.NoError(t, caller.Write(ctx, websocket.MessageBinary, []byte("still-alive")))
	typ, data, err = caller.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, websocket.MessageBinary, typ)
	assert.Equal(t, "still-alive", string(data))

	_ = devConn.CloseNow()
	waitDeviceGone(t, device.ID)
}

// TestConnectionStreamOversizeCallerFrameOnlyKillsTheCaller: the caller's cap
// is 256KiB (chosen so the base64-forwarded frame fits the device channel's
// 2MiB read limit). A caller that sends more must lose its own stream — the
// device channel, probe/scan and other streams on that device stay alive.
func TestConnectionStreamOversizeCallerFrameOnlyKillsTheCaller(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '10.0.0.5', 22, 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22')`, projectID, device.ID)
	require.NoError(t, err)

	devConn := dialDeviceWS(t, credential)
	waitOnline(t, device.ID)
	playDeviceStream(t, devConn)

	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionStream))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
		"/api/connections/stream?device_id=" + device.ID + "&service_id=s1"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	caller, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{projectCookieHeader(project)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = caller.CloseNow() })
	caller.SetReadLimit(4 << 20)

	// 400KiB is over the caller's 256KiB cap.
	over := bytes.Repeat([]byte("B"), 400*1024)
	_ = caller.Write(ctx, websocket.MessageBinary, over)
	// The caller's stream dies (close frame or read error) …
	_, _, rErr := caller.Read(ctx)
	require.Error(t, rErr, "an oversize caller frame must end the caller's stream")

	// … but the device channel is untouched.
	require.True(t, deviceaccess.DefaultBroker().IsOnline(device.ID), "an oversize caller frame must not kill the device channel")
	_ = devConn.CloseNow()
	waitDeviceGone(t, device.ID)
}
