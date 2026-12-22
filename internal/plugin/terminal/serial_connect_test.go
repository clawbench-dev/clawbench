package terminal

import (
	"net/http"
	"testing"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/sshconn"
	"clawbench/internal/store"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serialServiceOn registers a serial service on a device for the project.
func serialServiceOn(t *testing.T, projectPath, deviceID string) deviceaccess.Service {
	t.Helper()
	projectID, err := store.ProjectIDForPath(projectPath)
	require.NoError(t, err)
	svc, err := deviceaccess.RegisterService(projectID, deviceID, "console", deviceaccess.ProtoSerial,
		deviceaccess.ServiceSpec{Serial: &deviceaccess.SerialSpec{Port: "/dev/ttyUSB0"}})
	require.NoError(t, err)
	return svc
}

// serialDevice registers a device with the serial capability.
func serialDevice(t *testing.T, name string) deviceaccess.Device {
	t.Helper()
	netw, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	dev, _, err := deviceaccess.RegisterDeviceCredential(netw.ID, name, "connector", "linux-amd64", []string{"serial"})
	require.NoError(t, err)
	return dev
}

func TestSerialConnect_OpensATabThroughTheDeviceStream(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	dev := serialDevice(t, "Office connector")
	project := t.TempDir()
	svc := serialServiceOn(t, project, dev.ID)

	// A fake device that answers stream_open for a serial protocol.
	attachSerialFakeDevice(t, dev.ID)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"device_id": dev.ID, "service_id": svc.ID,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		Kind      string `json:"kind"`
		ErrCode   string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	require.True(t, out.OK, "serial connect should succeed, errcode=%q", out.ErrCode)
	assert.NotEmpty(t, out.SessionID)
	assert.Equal(t, terminal.KindSerial, out.Kind)
}

func TestSerialConnect_OfflineDeviceIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	dev := serialDevice(t, "Offline connector")
	project := t.TempDir()
	svc := serialServiceOn(t, project, dev.ID)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"device_id": dev.ID, "service_id": svc.ID,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSerialOffline, out.ErrCode)
}

func TestSerialConnect_DeviceWithoutSerialCapabilityIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	netw, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	dev, _, err := deviceaccess.RegisterDeviceCredential(netw.ID, "No serial", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)

	// The service cannot even be registered without the capability; insert one
	// directly so the handler's own check is exercised.
	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, protocol, spec, spec_key, host, port)
		VALUES('svc-x', ?, ?, 'console', 'serial', '{"port":"/dev/ttyUSB0","baud":115200,"data_bits":8,"parity":"none","stop_bits":1,"flow":"none"}', 'serial:/dev/ttyUSB0', '', 0)`,
		projectID, dev.ID)
	require.NoError(t, err)
	attachSerialFakeDevice(t, dev.ID)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"device_id": dev.ID, "service_id": "svc-x",
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSerialUnsupported, out.ErrCode)
}

func TestSerialConnect_SSHServiceIsRefused(t *testing.T) {
	setupSSHConnEnv(t)
	withTerminalManager(t)

	dev := serialDevice(t, "Connector")
	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, protocol, spec, spec_key, host, port)
		VALUES('svc-ssh', ?, ?, 'SSH', 'ssh', '{"host":"10.0.0.5","port":22}', 'tcp:10.0.0.5:22', '10.0.0.5', 22)`,
		projectID, dev.ID)
	require.NoError(t, err)
	attachSerialFakeDevice(t, dev.ID)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"device_id": dev.ID, "service_id": "svc-ssh",
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSerialConnect, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, "an ssh service must not open as a serial tab")
}

// attachSerialFakeDevice puts a device on the broker that answers serial
// stream_open frames (and echoes nothing).
func attachSerialFakeDevice(t *testing.T, deviceID string) {
	t.Helper()
	b := deviceaccess.DefaultBroker()
	session := b.Attach(deviceID, 1, func(deviceaccess.DeviceCommand) bool { return true })
	t.Cleanup(func() { b.Detach(session) })
	session.SetStreamSender(func(f deviceaccess.StreamFrame) bool {
		if f.Kind == "open" {
			go session.Resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})
}

// keep sshconn imported for future assertions (it is used by sibling tests).
var _ = sshconn.AuthKey
