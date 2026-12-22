package handler

import (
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

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dialDeviceWS opens the authenticated device channel and returns the client
// connection plus the device credential's device.
func dialDeviceWS(t *testing.T, credential string) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionDeviceWS))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + credential}},
	})
	require.NoError(t, err)
	// Mirror the real connector's read limit: a forwarded stream frame is
	// base64 JSON (~4/3 of the caller's chunk), and the default 32KiB would
	// kill the fake device's channel on any full-size chunk.
	conn.SetReadLimit(2 << 20)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

// waitDeviceGone blocks until the device's command channel is detached and the
// handler goroutine has finished writing its disconnect audit row. Tests that
// open a device socket must call it before the store is restored (the
// setupAgentTestEnv teardown happens in a defer, before t.Cleanup closes the
// socket), otherwise the still-running handler's audit races the teardown.
func waitDeviceGone(t *testing.T, deviceID string, closeSocket ...*websocket.Conn) {
	t.Helper()
	// Close the device socket first: the handler's deferred disconnect audit
	// runs when its read loop ends, and the store teardown must not overtake it.
	for _, c := range closeSocket {
		if c != nil {
			_ = c.CloseNow()
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for deviceaccess.DefaultBroker().IsOnline(deviceID) {
		if time.Now().After(deadline) {
			t.Fatal("device channel did not detach")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The handler's deferred disconnect audit runs right after Detach. Wait for
	// that row to appear (rather than a fixed sleep): it is written from the
	// handler goroutine, and only once it is in can the store be torn down
	// without racing it (the race detector flags exactly that window).
	for {
		events, err := deviceaccess.ListConnectionEventsFor(0, deviceID, 20)
		if err == nil {
			for _, ev := range events {
				if ev.Action == "disconnect" {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("disconnect audit row did not appear")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestDeviceWSReceivesProbeAndReportsReachable proves the probe is dispatched
// to the exact connected device and its answer is returned, not dialed by the
// server.
func TestDeviceWSReceivesProbeAndReportsReachable(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '192.168.1.50', 22, 'ssh', '{"host":"192.168.1.50","port":22}', 'tcp:192.168.1.50:22')`, projectID, device.ID)
	require.NoError(t, err)

	conn := dialDeviceWS(t, credential)

	// Wait for the server to attach the session before probing.
	deadline := time.Now().Add(2 * time.Second)
	for !deviceaccess.DefaultBroker().IsOnline(device.ID) {
		if time.Now().After(deadline) {
			t.Fatal("device session did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return
		}
		var cmd struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			ServiceID string `json:"service_id"`
			Host      string `json:"host"`
			Port      int    `json:"port"`
		}
		if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
			return
		}
		// The device answers for its own command id only.
		reply, _ := json.Marshal(map[string]any{"id": cmd.ID, "ok": true, "reachable": true})
		_ = conn.Write(ctx, websocket.MessageText, reply)
	}()

	rec := callHandler(ServeConnectionTest, connectionReq(t, http.MethodPost, "/api/connections/test", map[string]any{
		"device_id": device.ID, "service_id": "s1",
	}, project))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var result struct {
		Reachable bool   `json:"reachable"`
		Via       string `json:"via"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	assert.True(t, result.Reachable)
	assert.Equal(t, "device", result.Via, "an online device must perform the probe, not the server")
	waitDeviceGone(t, device.ID, conn)
}

// TestDeviceWSRejectsBadCredential pins the credential gate on the channel.
func TestDeviceWSRejectsBadCredential(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionDeviceWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + strings.Repeat("0", 64)}},
	})
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	}
}

// TestDeviceWSRevokedCredentialIsRejectedAfterRevoke: revoking a device makes
// its credential useless for a new channel.
func TestDeviceWSRevokedCredentialIsRejectedAfterRevoke(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	require.NoError(t, deviceaccess.RevokeDevice(device.ID))

	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionDeviceWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err = websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + credential}},
	})
	require.Error(t, err)
}

var _ = net.IPv4len

// TestRevokeDeviceDropsLiveCommandChannel: revoking a device must not merely
// fail future authentications — the live channel it already holds has to die
// so a revoked device cannot keep answering commands.
func TestRevokeDeviceDropsLiveCommandChannel(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)

	conn := dialDeviceWS(t, credential)
	deadline := time.Now().Add(2 * time.Second)
	for !deviceaccess.DefaultBroker().IsOnline(device.ID) {
		if time.Now().After(deadline) {
			t.Fatal("device session did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}

	rec := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id="+device.ID, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.False(t, deviceaccess.DefaultBroker().IsOnline(device.ID), "revoked device must lose its live channel immediately")
	waitDeviceGone(t, device.ID, conn)
}

// TestDeviceWSLeavesConnectAndDisconnectAuditRows: a channel coming up and
// going down is audited, so the panel can show "the office box came online"
// next to the probes it answered.
func TestDeviceWSLeavesConnectAndDisconnectAuditRows(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)

	conn := dialDeviceWS(t, credential)
	deadline := time.Now().Add(2 * time.Second)
	for !deviceaccess.DefaultBroker().IsOnline(device.ID) {
		if time.Now().After(deadline) {
			t.Fatal("device session did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}

	events, err := deviceaccess.ListConnectionEventsFor(0, device.ID, 20)
	require.NoError(t, err)
	var connectRow *deviceaccess.ConnectionEvent
	for i := range events {
		if events[i].Action == "connect" {
			connectRow = &events[i]
		}
	}
	require.NotNil(t, connectRow, "connecting must leave a connect audit row")
	assert.Equal(t, "device", connectRow.Actor)
	assert.Contains(t, connectRow.Detail, "kind=connector")

	// Closing the socket detaches the channel, which audits the disconnect.
	_ = conn.CloseNow()
	deadline = time.Now().Add(2 * time.Second)
	var disconnected bool
	for !disconnected {
		if time.Now().After(deadline) {
			t.Fatal("disconnect audit row did not appear")
		}
		events, err = deviceaccess.ListConnectionEventsFor(0, device.ID, 20)
		require.NoError(t, err)
		for _, ev := range events {
			if ev.Action == "disconnect" {
				disconnected = true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}
