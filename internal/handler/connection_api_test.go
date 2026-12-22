package handler

import (
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/middleware"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func connectionReq(t *testing.T, method, path string, body any, project string) *http.Request {
	t.Helper()
	req := newRequest(t, method, path, body)
	return withProjectCookie(req, project)
}

func TestConnectionResourcesKeepServicesProjectScoped(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	networkRec := callHandler(ServeConnectionNetworks, newRequest(t, http.MethodPost, "/api/connections/networks", map[string]any{"name": "Office"}))
	require.Equal(t, http.StatusCreated, networkRec.Code, networkRec.Body.String())
	var network struct {
		Network struct {
			ID string `json:"id"`
		} `json:"network"`
	}
	require.NoError(t, json.Unmarshal(networkRec.Body.Bytes(), &network))
	require.NotEmpty(t, network.Network.ID)

	deviceRec := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPost, "/api/connections/devices", map[string]any{
		"network_id": network.Network.ID, "name": "Laptop", "kind": "native", "platform": "linux", "capabilities": []string{"tcp_probe"},
	}))
	require.Equal(t, http.StatusCreated, deviceRec.Code, deviceRec.Body.String())
	var device struct {
		Device struct {
			ID string `json:"id"`
		} `json:"device"`
	}
	require.NoError(t, json.Unmarshal(deviceRec.Body.Bytes(), &device))
	require.NotEmpty(t, device.Device.ID)

	projectA, projectB := t.TempDir(), t.TempDir()
	serviceRec := callHandler(ServeConnectionServices, connectionReq(t, http.MethodPost, "/api/connections/services", map[string]any{
		"device_id": device.Device.ID, "name": "SSH", "host": "192.168.10.20", "port": 22, "protocol": "ssh",
	}, projectA))
	require.Equal(t, http.StatusCreated, serviceRec.Code, serviceRec.Body.String())
	var service struct {
		Service struct {
			ID string `json:"id"`
		} `json:"service"`
	}
	require.NoError(t, json.Unmarshal(serviceRec.Body.Bytes(), &service))
	require.NotEmpty(t, service.Service.ID)

	other := callHandler(ServeConnectionServices, connectionReq(t, http.MethodGet, "/api/connections/services?device_id="+device.Device.ID, nil, projectB))
	require.Equal(t, http.StatusOK, other.Code)
	var empty struct {
		Services []any `json:"services"`
	}
	require.NoError(t, json.Unmarshal(other.Body.Bytes(), &empty))
	assert.Empty(t, empty.Services)
	deleteOther := callHandler(ServeConnectionServices, connectionReq(t, http.MethodDelete, "/api/connections/services?service_id="+service.Service.ID, nil, projectB))
	assert.Equal(t, http.StatusNotFound, deleteOther.Code)
}

func TestConnectionServiceProbeChecksProjectDeviceAndStoredTarget(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_networks(id, name) VALUES('n1', 'Office')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO connection_devices(id, network_id, name, kind, capabilities) VALUES('d1', 'n1', 'Laptop', 'native', '["tcp_probe"]')`)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, 'd1', 'SSH', '127.0.0.1', ?, 'ssh', '', '')`, projectID, port)
	require.NoError(t, err)

	wrongDevice := callHandler(ServeConnectionTest, connectionReq(t, http.MethodPost, "/api/connections/test", map[string]any{"device_id": "d2", "service_id": "s1"}, project))
	assert.Equal(t, http.StatusNotFound, wrongDevice.Code)
	wrongProject := callHandler(ServeConnectionTest, connectionReq(t, http.MethodPost, "/api/connections/test", map[string]any{"device_id": "d1", "service_id": "s1"}, t.TempDir()))
	assert.Equal(t, http.StatusNotFound, wrongProject.Code)
	// The probe runs ON the device: an offline device is a 409, never a
	// server-side dial (that would be an internal port scanner on the caller's
	// behalf).
	offline := callHandler(ServeConnectionTest, connectionReq(t, http.MethodPost, "/api/connections/test", map[string]any{"device_id": "d1", "service_id": "s1"}, project))
	assert.Equal(t, http.StatusConflict, offline.Code, offline.Body.String())
}

func TestConnectionHeartbeatUsesCredentialAndMarksOnline(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe"})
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

func TestConnectionServiceRejectsNoProjectCookieAndRevokedDevice(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := store.WriteExec(`INSERT INTO device_networks(id, name) VALUES('n1', 'Office')`)
	require.NoError(t, err)
	_, err = network.RowsAffected()
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO connection_devices(id, network_id, name, kind, revoked) VALUES('d1', 'n1', 'Laptop', 'native', 1)`)
	require.NoError(t, err)

	missingProject := callHandler(ServeConnectionServices, newRequest(t, http.MethodGet, "/api/connections/services?device_id=d1", nil))
	assert.Equal(t, http.StatusBadRequest, missingProject.Code)
	badService := callHandler(ServeConnectionServices, connectionReq(t, http.MethodPost, "/api/connections/services", map[string]any{
		"device_id": "d1", "name": "SSH", "host": "10.0.0.4", "port": 22, "protocol": "ssh",
	}, t.TempDir()))
	assert.Equal(t, http.StatusNotFound, badService.Code)
}

// TestConnectionEventsAuditTheActions: probe / scan / pair / revoke each leave
// one audit row carrying actor + device + outcome, and the list endpoint
// returns the active project's rows plus installation-wide ones.
func TestConnectionEventsAuditTheActions(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	device, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"tcp_probe", "lan_scan"})
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('s1', ?, ?, 'SSH', '127.0.0.1', ?, 'ssh', '', '')`, projectID, device.ID, port)
	require.NoError(t, err)

	// Probe as an MCP-driven call, answered by the device itself: a valid MCP
	// token marks the actor (a bare header value does not — it is validated).
	conn := dialDeviceWS(t, credential)
	waitOnline(t, device.ID)
	go answerOneProbe(t, conn)
	middleware.SetMCPToken("tok-connection-audit")
	t.Cleanup(func() { middleware.SetMCPToken("") })
	probe := connectionReq(t, http.MethodPost, "/api/connections/test", map[string]any{
		"device_id": device.ID, "service_id": "s1",
	}, project)
	probe.RemoteAddr = "127.0.0.1:12345"
	probe.Header.Set(middleware.MCPTokenHeader, "tok-connection-audit")
	require.Equal(t, http.StatusOK, callHandler(ServeConnectionTest, probe).Code)
	waitDeviceGone(t, device.ID, conn)

	// Pairing leaves an installation-wide audit row.
	code, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": code, "name": "second", "kind": "native",
	})).Code)

	// Revoking the first device leaves a revoke row.
	require.Equal(t, http.StatusOK, callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id="+device.ID, nil)).Code)

	events := callHandler(ServeConnectionEvents, connectionReq(t, http.MethodGet, "/api/connections/events", nil, project))
	require.Equal(t, http.StatusOK, events.Code, events.Body.String())
	var out struct {
		Events []deviceaccess.ConnectionEvent `json:"events"`
	}
	require.NoError(t, json.Unmarshal(events.Body.Bytes(), &out))
	actions := map[string]deviceaccess.ConnectionEvent{}
	for _, ev := range out.Events {
		actions[ev.Action] = ev
	}
	require.Contains(t, actions, "probe")
	assert.Equal(t, "mcp", actions["probe"].Actor)
	assert.Equal(t, "s1", actions["probe"].ServiceID)
	assert.Equal(t, "user", actions["revoke"].Actor)
	assert.Equal(t, "pair", actions["pair"].Action)
	assert.Equal(t, "device", actions["pair"].Actor)

	// Another project does not see this project's probe row, only the
	// installation-wide ones.
	other := callHandler(ServeConnectionEvents, connectionReq(t, http.MethodGet, "/api/connections/events", nil, t.TempDir()))
	require.Equal(t, http.StatusOK, other.Code)
	var otherOut struct {
		Events []deviceaccess.ConnectionEvent `json:"events"`
	}
	require.NoError(t, json.Unmarshal(other.Body.Bytes(), &otherOut))
	for _, ev := range otherOut.Events {
		assert.NotEqual(t, "s1", ev.ServiceID, "another project must not see this project's probe")
	}

	// The credential never appears in the audit log.
	assert.NotContains(t, events.Body.String(), credential)
}

// TestConnectionEventsCanBeNarrowedToADevice: ?device_id= returns only that
// device's own audit rows — the panel's per-device "recent activity" uses it.
func TestConnectionEventsCanBeNarrowedToADevice(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	project := t.TempDir()
	require.NoError(t, deviceaccess.RecordConnectionEvent(deviceaccess.ConnectionEvent{
		DeviceID: "dev-a", Action: "scan", Actor: "user", OK: true,
	}))
	require.NoError(t, deviceaccess.RecordConnectionEvent(deviceaccess.ConnectionEvent{
		DeviceID: "dev-b", Action: "scan", Actor: "user", OK: true,
	}))
	require.NoError(t, deviceaccess.RecordConnectionEvent(deviceaccess.ConnectionEvent{
		DeviceID: "dev-a", Action: "connect", Actor: "device", OK: true,
	}))

	rec := callHandler(ServeConnectionEvents, connectionReq(t,
		http.MethodGet, "/api/connections/events?device_id=dev-a", nil, project))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Events []deviceaccess.ConnectionEvent `json:"events"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Events, 2)
	for _, ev := range out.Events {
		assert.Equal(t, "dev-a", ev.DeviceID)
	}

	// No filter lists both devices and both actions.
	all := callHandler(ServeConnectionEvents, connectionReq(t,
		http.MethodGet, "/api/connections/events", nil, project))
	require.Equal(t, http.StatusOK, all.Code)
	var allOut struct {
		Events []deviceaccess.ConnectionEvent `json:"events"`
	}
	require.NoError(t, json.Unmarshal(all.Body.Bytes(), &allOut))
	assert.Len(t, allOut.Events, 3)
}

// TestConnectionDevicesWithSameNameStayDistinct: two devices sharing a display
// name keep different stable IDs, and a service registered on one is invisible
// (and untestable) through the other. The plan requires the model/user to be
// able to tell same-named clients apart.
func TestConnectionDevicesWithSameNameStayDistinct(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)

	a, _, err := deviceaccess.RegisterDeviceCredential(network.ID, "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	b, _, err := deviceaccess.RegisterDeviceCredential(network.ID, "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)
	require.NotEqual(t, a.ID, b.ID, "same display name must still yield distinct stable IDs")

	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, host, port, protocol, spec, spec_key)
		VALUES('sa', ?, ?, 'SSH', '192.168.1.10', 22, 'ssh', '{"host":"192.168.1.10","port":22}', 'tcp:192.168.1.10:22')`, projectID, a.ID)
	require.NoError(t, err)

	// The list exposes both, each with its own ID.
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

	// A's service is not reachable through B's ID (no confusion by name).
	wrong := callHandler(ServeConnectionTest, connectionReq(t, http.MethodPost, "/api/connections/test", map[string]any{
		"device_id": b.ID, "service_id": "sa",
	}, project))
	assert.Equal(t, http.StatusNotFound, wrong.Code)
}
