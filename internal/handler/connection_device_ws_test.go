package handler

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/store"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dialDeviceWS opens the authenticated device channel with a bearer credential
// and returns the client connection.
func dialDeviceWS(t *testing.T, credential string) *websocket.Conn {
	t.Helper()
	conn, _, err := dialDeviceWSRaw(t, "", http.Header{"Authorization": []string{"Bearer " + credential}})
	require.NoError(t, err)
	return conn
}

// dialDeviceWSRaw opens the device channel at a raw query string (no leading
// "?") with the given headers.
func dialDeviceWSRaw(t *testing.T, rawQuery string, header http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(ServeConnectionDeviceWS))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	if rawQuery != "" {
		wsURL += "/api/connections/device/ws?" + rawQuery
	} else {
		wsURL += "/api/connections/device/ws"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: header})
	if err == nil {
		t.Cleanup(func() { _ = conn.CloseNow() })
		// Mirror the real connector's read limit: a forwarded stream frame is
		// base64 JSON (~4/3 of the caller's chunk), and the default 32KiB would
		// kill the fake device's channel on any full-size chunk.
		conn.SetReadLimit(2 << 20)
	}
	return conn, resp, err
}

// waitDeviceGone closes any given sockets and blocks until the device's command
// channel is detached.
func waitDeviceGone(t *testing.T, deviceID string, closeSocket ...*websocket.Conn) {
	t.Helper()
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
}

// registerBridgeMapping registers a reverse bridge mapping through the
// registry used by the handler tests.
func registerBridgeMapping(t *testing.T, deviceID string, port int, protocol, host, name string) int {
	t.Helper()
	localPort, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port:       port,
		Host:       host,
		Name:       name,
		Protocol:   protocol,
		Direction:  model.DirectionReverse,
		TargetKind: model.TargetKindBridge,
		DeviceID:   deviceID,
	})
	require.NoError(t, err)
	return localPort
}

// TestDeviceWSConnectorReportsHostname: a standalone bridge reports its
// hostname on every connect; it becomes the default name until the user renames
// the device, after which a reconnect reporting the hostname no longer
// overwrites the chosen name.
func TestDeviceWSConnectorReportsHostname(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Bridge", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)

	conn, _, err := dialDeviceWSRaw(t, "name=lab-box", http.Header{"Authorization": []string{"Bearer " + credential}})
	require.NoError(t, err)
	got, err := deviceaccess.GetDevice(device.ID)
	require.NoError(t, err)
	assert.Equal(t, "lab-box", got.Name, "the reported hostname becomes the default name")
	waitDeviceGone(t, device.ID, conn)

	_, err = deviceaccess.RenameDevice(device.ID, "机房那台电脑")
	require.NoError(t, err)
	conn, _, err = dialDeviceWSRaw(t, "name=lab-box", http.Header{"Authorization": []string{"Bearer " + credential}})
	require.NoError(t, err)
	got, err = deviceaccess.GetDevice(device.ID)
	require.NoError(t, err)
	assert.Equal(t, "机房那台电脑", got.Name, "a user-chosen name wins over the reported hostname")
	waitDeviceGone(t, device.ID, conn)
}

// TestDeviceWSReceivesProbeAndReportsReachable proves the probe is dispatched
// to the exact connected device and its answer is returned, not dialed by the
// server.
func TestDeviceWSReceivesProbeAndReportsReachable(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardownProxy := setupProxyTest(t)
	defer teardownProxy()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Laptop", "native", "linux", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	localPort := registerBridgeMapping(t, device.ID, 22, model.ProtoTCP, "192.168.1.50", "SSH")

	conn := dialDeviceWS(t, credential)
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
			Type string `json:"type"`
			ID   string `json:"id"`
			Host string `json:"host"`
			Port int    `json:"port"`
		}
		if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
			return
		}
		if cmd.Type != "probe" || cmd.Host != "192.168.1.50" || cmd.Port != 22 {
			return
		}
		reply, _ := json.Marshal(map[string]any{"id": cmd.ID, "ok": true, "reachable": true})
		_ = conn.Write(ctx, websocket.MessageText, reply)
	}()

	rec := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": localPort,
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var result struct {
		LocalPort int    `json:"local_port"`
		Reachable bool   `json:"reachable"`
		Via       string `json:"via"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	assert.True(t, result.Reachable)
	assert.Equal(t, "device", result.Via, "an online device must perform the probe, not the server")
	assert.Equal(t, localPort, result.LocalPort)
	waitDeviceGone(t, device.ID, conn)
}

func TestConnectionTestRequiresProbeCapability(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardownProxy := setupProxyTest(t)
	defer teardownProxy()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	// lan_scan only: no tcp_probe (tcp_stream so the bridge mapping registers).
	device, _, err := deviceaccess.RegisterDeviceCredential("", "Scanner", "connector", "linux-amd64", []string{"lan_scan", "tcp_stream"})
	require.NoError(t, err)
	localPort := registerBridgeMapping(t, device.ID, 22, model.ProtoTCP, "10.0.0.5", "SSH")

	rec := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": localPort,
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "ConnectionDeviceLacksCapability")
}

func TestConnectionTestBridgeOfflineIs409(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardownProxy := setupProxyTest(t)
	defer teardownProxy()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, _, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	localPort := registerBridgeMapping(t, device.ID, 22, model.ProtoTCP, "10.0.0.5", "SSH")

	rec := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": localPort,
	}))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}

func TestConnectionTestLocalForwardDialsFromServer(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardownProxy := setupProxyTest(t)
	defer teardownProxy()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	localPort, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: port, Host: "127.0.0.1", Name: "echo", Protocol: model.ProtoTCP,
		Direction: model.DirectionForward, TargetKind: model.TargetKindLocal,
	})
	require.NoError(t, err)

	rec := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": localPort,
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var result struct {
		Reachable bool   `json:"reachable"`
		Via       string `json:"via"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	assert.True(t, result.Reachable)
	assert.Equal(t, "server", result.Via)

	// A disabled mapping is refused, not probed.
	require.NoError(t, portregistry.ProxyService.SetPortEnabled(localPort, false))
	rec = callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": localPort,
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestConnectionTestLocalReverseAndSerialAreBadRequest(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardownProxy := setupProxyTest(t)
	defer teardownProxy()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, _, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream", "serial"})
	require.NoError(t, err)

	// A reverse mapping whose far end is a client cannot be reached by the
	// server itself.
	reverseLocal, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: 22, Host: "", Name: "reverse", Protocol: model.ProtoTCP,
		Direction: model.DirectionReverse, TargetKind: model.TargetKindLocal,
	})
	require.NoError(t, err)
	rec := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": reverseLocal,
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// A serial mapping has no TCP endpoint to probe.
	serialLocal, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: 0, Host: "", Name: "serial", Protocol: model.ProtoSerial,
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge,
		DeviceID: device.ID, Serial: &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	require.NoError(t, err)
	rec = callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": serialLocal,
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// Unknown mapping -> 404.
	rec = callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": 65533,
	}))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}

// TestDeviceWSRejectsBadCredential pins the credential gate on the channel.
func TestDeviceWSRejectsBadCredential(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	_, resp, err := dialDeviceWSRaw(t, "", http.Header{"Authorization": []string{"Bearer " + strings.Repeat("0", 64)}})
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
	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	require.NoError(t, deviceaccess.RevokeDevice(device.ID))

	_, _, err = dialDeviceWSRaw(t, "", http.Header{"Authorization": []string{"Bearer " + credential}})
	require.Error(t, err)
}

// TestRevokeDeviceDropsLiveCommandChannel: revoking a device must not merely
// fail future authentications — the live channel it already holds has to die
// so a revoked device cannot keep answering commands.
func TestRevokeDeviceDropsLiveCommandChannel(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Laptop", "connector", "linux", []string{"tcp_probe"})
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

// TestDeviceWSNativeSessionAutoRegisters: a logged-in native client connects
// with its stable local_id (no pairing code, no bearer credential) and becomes
// a native bridge device; a reconnect from the same local_id keeps the same
// device ID.
func TestDeviceWSNativeSessionAutoRegisters(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	origSession, origCookie := model.SessionToken, model.CookieToken
	model.SessionToken, model.CookieToken = "", ""
	t.Cleanup(func() { model.SessionToken, model.CookieToken = origSession, origCookie })

	query := "local_id=local-phone-1&name=Phone&platform=android&capabilities=tcp_probe,tcp_stream,bogus"
	conn, _, err := dialDeviceWSRaw(t, query, nil)
	require.NoError(t, err)

	var device deviceaccess.Device
	deadline := time.Now().Add(2 * time.Second)
	for {
		devices, lErr := deviceaccess.ListDevices()
		require.NoError(t, lErr)
		for _, d := range devices {
			if d.LocalID == "local-phone-1" {
				device = d
			}
		}
		if device.ID != "" && deviceaccess.DefaultBroker().IsOnline(device.ID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native device was not registered and attached")
		}
		time.Sleep(5 * time.Millisecond)
	}
	assert.Equal(t, "native", device.Kind)
	assert.Equal(t, "Phone", device.Name)
	assert.Equal(t, "android", device.Platform)
	assert.True(t, device.HasCapability("tcp_probe"))
	assert.True(t, device.HasCapability("tcp_stream"))
	assert.False(t, device.HasCapability("bogus"))

	// Disconnect, then reconnect with the same local_id and a new name.
	waitDeviceGone(t, device.ID, conn)
	conn2, _, err := dialDeviceWSRaw(t, "local_id=local-phone-1&name=Phone+2&platform=android", nil)
	require.NoError(t, err)
	deadline = time.Now().Add(2 * time.Second)
	var again deviceaccess.Device
	for {
		devices, lErr := deviceaccess.ListDevices()
		require.NoError(t, lErr)
		for _, d := range devices {
			if d.LocalID == "local-phone-1" {
				again = d
			}
		}
		if again.ID != "" && deviceaccess.DefaultBroker().IsOnline(again.ID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reconnect did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}
	assert.Equal(t, device.ID, again.ID, "the same local_id must keep the same stable device ID")
	assert.Equal(t, "Phone 2", again.Name)
	waitDeviceGone(t, again.ID, conn2)
}

func TestDeviceWSNativeAuthRequirements(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	origSession, origCookie := model.SessionToken, model.CookieToken
	model.SessionToken, model.CookieToken = "", ""
	t.Cleanup(func() { model.SessionToken, model.CookieToken = origSession, origCookie })

	// Open access without local_id: not enough to identify a device.
	_, resp, err := dialDeviceWSRaw(t, "name=NoId", nil)
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	}

	// Invalid local_id is a caller error (400), not a 500.
	_, resp, err = dialDeviceWSRaw(t, "local_id="+url.QueryEscape("bad/id"), nil)
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	}

	// With password auth on, a request without a session cookie is 401 even
	// when it carries a local_id.
	model.CookieToken = "session-cookie-token"
	_, resp, err = dialDeviceWSRaw(t, "local_id=local-1", nil)
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	}

	// With the valid session cookie it registers.
	cookie := (&http.Cookie{
		Name:  model.ScopedCookieName(model.SessionCookie),
		Value: model.CookieToken,
	}).String()
	conn, _, err := dialDeviceWSRaw(t, "local_id=local-1&name=Laptop", http.Header{"Cookie": []string{cookie}})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		devices, lErr := deviceaccess.ListDevices()
		if lErr != nil {
			return false
		}
		for _, d := range devices {
			if d.LocalID == "local-1" {
				return deviceaccess.DefaultBroker().IsOnline(d.ID)
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond)
	devices, err := deviceaccess.ListDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	waitDeviceGone(t, devices[0].ID, conn)
}
