package handler

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectionDevicesListAndRevokeConnector(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)

	list := callHandler(ServeConnectionDevices, newRequest(t, http.MethodGet, "/api/connections/devices", nil))
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var out struct {
		Devices []deviceaccess.Device `json:"devices"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &out))
	require.Len(t, out.Devices, 1)
	assert.Equal(t, device.ID, out.Devices[0].ID)
	assert.Equal(t, "connector", out.Devices[0].Kind)
	assert.NotContains(t, list.Body.String(), credential)

	del := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id="+device.ID, nil))
	require.Equal(t, http.StatusOK, del.Code, del.Body.String())
	revoked, err := deviceaccess.GetDevice(device.ID)
	require.NoError(t, err)
	assert.True(t, revoked.Revoked)

	missing := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id=nope", nil))
	assert.Equal(t, http.StatusNotFound, missing.Code)
}

// TestConnectionDevicesRename: PUT /api/connections/devices changes only the
// display name and marks it customized so a later reported name cannot
// overwrite it.
func TestConnectionDevicesRename(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	device, err := deviceaccess.EnsureNativeDevice("local-laptop-1", "Laptop", "linux", []string{"tcp_probe"})
	require.NoError(t, err)

	put := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPut, "/api/connections/devices", map[string]any{
		"device_id": device.ID, "name": "  书房电脑  ",
	}))
	require.Equal(t, http.StatusOK, put.Code, put.Body.String())
	var out struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(put.Body.Bytes(), &out))
	assert.Equal(t, "书房电脑", out.Device.Name)
	assert.True(t, out.Device.NameCustomized)
	assert.Equal(t, device.ID, out.Device.ID)

	// A reconnect reporting the machine name keeps the user-chosen name.
	again, err := deviceaccess.EnsureNativeDevice("local-laptop-1", "Laptop", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.Equal(t, "书房电脑", again.Name)

	// Invalid names / unknown devices are refused.
	empty := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPut, "/api/connections/devices", map[string]any{
		"device_id": device.ID, "name": "   ",
	}))
	assert.Equal(t, http.StatusBadRequest, empty.Code, empty.Body.String())
	long := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPut, "/api/connections/devices", map[string]any{
		"device_id": device.ID, "name": strings.Repeat("长", 101),
	}))
	assert.Equal(t, http.StatusBadRequest, long.Code, long.Body.String())
	missing := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPut, "/api/connections/devices", map[string]any{
		"device_id": "nope", "name": "x",
	}))
	assert.Equal(t, http.StatusNotFound, missing.Code, missing.Body.String())

	// A broken table surfaces as a 500, like the other branches.
	_, err = store.WriteExec("DROP TABLE connection_devices")
	require.NoError(t, err)
	boom := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPut, "/api/connections/devices", map[string]any{
		"device_id": device.ID, "name": "x",
	}))
	assert.Equal(t, http.StatusInternalServerError, boom.Code, boom.Body.String())
}

// TestConnectionDevicesDeletesNativeDevice: a native device can be deleted
// through the API like any other device (it comes back on its next reconnect).
func TestConnectionDevicesDeletesNativeDevice(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	device, err := deviceaccess.EnsureNativeDevice("local-laptop-1", "Laptop", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	assert.Equal(t, "native", device.Kind)

	del := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id="+device.ID, nil))
	assert.Equal(t, http.StatusOK, del.Code, del.Body.String())

	after, err := deviceaccess.GetDevice(device.ID)
	require.NoError(t, err)
	assert.True(t, after.Revoked, "the deleted device is filtered out of the list")
}

// TestConnectionDevicesDeleteRemovesItsMappings: deleting a device also drops
// every mapping that pointed at it, so no listener (and no "active" green dot)
// is left behind for a device that no longer exists. Native clients and
// standalone bridges take the same path.
func TestConnectionDevicesDeleteRemovesItsMappings(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardown := setupProxyTest(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	device, _, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	other, _, err := deviceaccess.RegisterDeviceCredential("", "Other", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	client, err := deviceaccess.EnsureNativeDevice("local-laptop-9", "Laptop", "linux", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)

	gone, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: 22, Host: "192.168.1.50", Name: "ssh", Protocol: "tcp",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: device.ID,
	})
	require.NoError(t, err)
	kept, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: 22, Host: "192.168.1.51", Name: "ssh-other", Protocol: "tcp",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: other.ID,
	})
	require.NoError(t, err)
	clientMapping, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: 5900, Host: "192.168.1.52", Name: "vnc", Protocol: "tcp",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: client.ID,
	})
	require.NoError(t, err)

	del := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id="+device.ID, nil))
	require.Equal(t, http.StatusOK, del.Code, del.Body.String())
	var out struct {
		Status          string `json:"status"`
		RemovedMappings []int  `json:"removed_mappings"`
	}
	require.NoError(t, json.Unmarshal(del.Body.Bytes(), &out))
	assert.Equal(t, "ok", out.Status)
	assert.Equal(t, []int{gone}, out.RemovedMappings)

	// Same behaviour for a native client (the Clients tab uses this endpoint).
	delClient := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id="+client.ID, nil))
	require.Equal(t, http.StatusOK, delClient.Code, delClient.Body.String())
	out.RemovedMappings = nil
	require.NoError(t, json.Unmarshal(delClient.Body.Bytes(), &out))
	assert.Equal(t, []int{clientMapping}, out.RemovedMappings)

	for _, p := range portregistry.ProxyService.ListPorts() {
		assert.NotEqual(t, gone, p.LocalPort, "the deleted device's mapping must be gone")
		assert.NotEqual(t, clientMapping, p.LocalPort, "the deleted client's mapping must be gone")
	}
	found := false
	for _, p := range portregistry.ProxyService.ListPorts() {
		if p.LocalPort == kept {
			found = true
		}
	}
	assert.True(t, found, "another device's mapping must stay")
}

func TestConnectionHeartbeatUsesCredentialAndMarksOnline(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)

	request := newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil)
	request.Header.Set("Authorization", "Bearer "+credential)
	response := callHandler(ServeConnectionDeviceHeartbeat, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	devices, err := deviceaccess.ListDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, device.ID, devices[0].ID)
	assert.NotEmpty(t, devices[0].LastSeenAt, "heartbeat records the last contact")
	assert.False(t, devices[0].Online, "a heartbeat alone is not a live command channel")

	require.NoError(t, deviceaccess.RevokeDevice(device.ID))
	request = newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil)
	request.Header.Set("Authorization", "Bearer "+credential)
	assert.Equal(t, http.StatusUnauthorized, callHandler(ServeConnectionDeviceHeartbeat, request).Code)
}

func TestConnectionPairingCodeIssuedWithoutNetworkBody(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	rec := callHandler(ServeConnectionPairingCode, newRequest(t, http.MethodPost, "/api/connections/pairing-codes", map[string]any{}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Code        string `json:"code"`
		ExpiresAt   string `json:"expires_at"`
		Fingerprint string `json:"fingerprint"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.NotEmpty(t, out.Code)
	assert.NotEmpty(t, out.ExpiresAt)
	assert.Empty(t, out.Fingerprint, "plain HTTP has no certificate to pin")
}

// The pairing command pins the server certificate only when the request came
// over TLS AND that certificate is self-signed — the browser already had the
// user accept it, so the bridge can verify it without a manual comparison.
// A CA-issued certificate is left to system trust (pinning would break its
// renewal), and plain HTTP has no certificate at all.
func TestConnectionPairingCodeFingerprintOnlyForSelfSignedTLS(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	prevCert := servingTLSCert
	t.Cleanup(func() {
		servingTLSCert = prevCert
		SetServingTLSCert("") // clear to the package default for later tests
	})

	dir := useTempCertDir(t)
	writeSelfSignedCert(t, dir, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	SetServingTLSCert(filepath.Join(dir, "cert.pem"))

	req := newRequest(t, http.MethodPost, "/api/connections/pairing-codes", map[string]any{})
	req.TLS = &tls.ConnectionState{}
	rec := callHandler(ServeConnectionPairingCode, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Code        string `json:"code"`
		ExpiresAt   string `json:"expires_at"`
		Fingerprint string `json:"fingerprint"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 31, strings.Count(out.Fingerprint, ":"), "colon-separated uppercase SHA-256 hex")
	assert.Equal(t, buildTLSStatus(req).Fingerprint, out.Fingerprint, "same value the settings panel shows")

	// Same cert but the request arrived over plain HTTP: nothing to pin.
	plain := newRequest(t, http.MethodPost, "/api/connections/pairing-codes", map[string]any{})
	plainRec := callHandler(ServeConnectionPairingCode, plain)
	require.Equal(t, http.StatusOK, plainRec.Code)
	var plainOut struct {
		Fingerprint string `json:"fingerprint"`
	}
	require.NoError(t, json.Unmarshal(plainRec.Body.Bytes(), &plainOut))
	assert.Empty(t, plainOut.Fingerprint)

	// CA-issued certificate: no pin (system trust handles it), even over TLS.
	caDir := t.TempDir()
	writeCAIssuedCert(t, caDir)
	caCert := filepath.Join(caDir, "cert.pem")
	SetServingTLSCert(caCert)
	caReq := newRequest(t, http.MethodPost, "/api/connections/pairing-codes", map[string]any{})
	caReq.TLS = &tls.ConnectionState{}
	caRec := callHandler(ServeConnectionPairingCode, caReq)
	require.Equal(t, http.StatusOK, caRec.Code)
	var caOut struct {
		Fingerprint string `json:"fingerprint"`
	}
	require.NoError(t, json.Unmarshal(caRec.Body.Bytes(), &caOut))
	assert.Empty(t, caOut.Fingerprint, "CA-issued certificates are not pinned")
}

func TestConnectionPairKeepsDeclaredKind(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	codeNative, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	nativeResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": codeNative, "name": "办公室电脑", "platform": "electron-linux-x64", "kind": "native",
	}))
	require.Equal(t, http.StatusCreated, nativeResp.Code, nativeResp.Body.String())
	var nativeOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(nativeResp.Body.Bytes(), &nativeOut))
	assert.Equal(t, "native", nativeOut.Device.Kind)
	assert.Equal(t, "办公室电脑", nativeOut.Device.Name)

	// No kind (the standalone connector) stays "connector".
	codeConn, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	connResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": codeConn, "platform": "linux-amd64",
	}))
	require.Equal(t, http.StatusCreated, connResp.Code, connResp.Body.String())
	var connOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(connResp.Body.Bytes(), &connOut))
	assert.Equal(t, "connector", connOut.Device.Kind)

	// An unknown kind is not trusted: it falls back to connector.
	codeWeird, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	weird := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": codeWeird, "kind": "root-shell",
	}))
	require.Equal(t, http.StatusCreated, weird.Code)
	var weirdOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(weird.Body.Bytes(), &weirdOut))
	assert.Equal(t, "connector", weirdOut.Device.Kind)
}

func TestConnectionPairGrantsStreamOnlyToConnectors(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	connCode, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	connResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": connCode, "name": "office-gateway",
	}))
	require.Equal(t, http.StatusCreated, connResp.Code, connResp.Body.String())
	var connOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(connResp.Body.Bytes(), &connOut))
	assert.True(t, connOut.Device.HasCapability("tcp_stream"), "a connector must be able to serve streams")
	assert.True(t, connOut.Device.HasCapability("tcp_probe"))
	assert.True(t, connOut.Device.HasCapability("serial"))

	nativeCode, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	nativeResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": nativeCode, "name": "laptop", "kind": "native",
	}))
	require.Equal(t, http.StatusCreated, nativeResp.Code, nativeResp.Body.String())
	var nativeOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(nativeResp.Body.Bytes(), &nativeOut))
	assert.False(t, nativeOut.Device.HasCapability("tcp_stream"), "a native client declaring no stream capability must not get it")
	assert.True(t, nativeOut.Device.HasCapability("lan_scan"))

	// A native client may declare tcp_stream/serial it really implements.
	declaredCode, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	declaredResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": declaredCode, "name": "desktop", "kind": "native", "capabilities": []string{"tcp_stream", "serial", "bogus"},
	}))
	require.Equal(t, http.StatusCreated, declaredResp.Code, declaredResp.Body.String())
	var declaredOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(declaredResp.Body.Bytes(), &declaredOut))
	assert.True(t, declaredOut.Device.HasCapability("tcp_stream"))
	assert.True(t, declaredOut.Device.HasCapability("serial"))
	assert.False(t, declaredOut.Device.HasCapability("bogus"))
}

// TestConnectionDevicesWithSameNameStayDistinct: two devices sharing a display
// name keep different stable IDs.
func TestConnectionDevicesWithSameNameStayDistinct(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	a, _, err := deviceaccess.RegisterDeviceCredential("", "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	b, _, err := deviceaccess.RegisterDeviceCredential("", "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	require.NotEqual(t, a.ID, b.ID, "same display name must still yield distinct stable IDs")

	rec := callHandler(ServeConnectionDevices, newRequest(t, http.MethodGet, "/api/connections/devices", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var out struct {
		Devices []deviceaccess.Device `json:"devices"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	ids := map[string]int{}
	for _, d := range out.Devices {
		ids[d.ID]++
	}
	assert.Equal(t, 1, ids[a.ID])
	assert.Equal(t, 1, ids[b.ID])
}
