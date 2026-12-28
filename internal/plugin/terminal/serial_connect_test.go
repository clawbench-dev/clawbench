package terminal

import (
	"net/http"
	"testing"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serialDevice registers a connector device with the serial capability.
func serialDevice(t *testing.T, name string) deviceaccess.Device {
	t.Helper()
	dev, _, err := deviceaccess.RegisterDeviceCredential("", name, "connector", "linux-amd64", []string{"serial"})
	require.NoError(t, err)
	return dev
}

// registerSerialMapping adds a serial bridge mapping on reg and returns its
// server-side loopback listen port.
func registerSerialMapping(t *testing.T, reg *portregistry.Registry, deviceID string) int {
	t.Helper()
	localPort, err := reg.RegisterMapping(portregistry.MappingInput{
		Name:       "console",
		Protocol:   model.ProtoSerial,
		Direction:  model.DirectionReverse,
		TargetKind: model.TargetKindBridge,
		DeviceID:   deviceID,
		Serial:     &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	require.NoError(t, err)
	return localPort
}

func TestSerialConnect_OpensATabThroughTheBridgeMapping(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	dev := serialDevice(t, "Office connector")
	fake := attachBridgeDevice(t, dev.ID, "")
	localPort := registerSerialMapping(t, reg, dev.ID)

	project := t.TempDir()
	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"local_port": localPort,
	})
	withProjectCookie(req, project)
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		Kind      string `json:"kind"`
		LocalPort int    `json:"local_port"`
		ErrCode   string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	require.True(t, out.OK, "serial connect should succeed, errcode=%q", out.ErrCode)
	assert.NotEmpty(t, out.SessionID)
	assert.Equal(t, terminal.KindSerial, out.Kind)
	assert.Equal(t, localPort, out.LocalPort)

	// The mapping listener opens a device stream naming the serial target and
	// its UART parameters (no TCP host/port for a serial line).
	waitFor(t, 2*time.Second, "serial stream_open frame", func() bool {
		return len(fake.framesOfKind("open")) > 0
	})
	open := fake.framesOfKind("open")[0]
	assert.Equal(t, model.ProtoSerial, open.Protocol)
	assert.Equal(t, "", open.Host)
	assert.Equal(t, 0, open.Port)
	require.NotNil(t, open.Params)
	assert.Equal(t, "/dev/ttyUSB0", open.Params["port"])
}

func TestSerialConnect_NonSerialMappingIsRefused(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	// The mapping must be a TCP one, so its device declares tcp_stream (a
	// serial-only device cannot serve it and would be refused at registration).
	dev := egressDevice(t, "Bridge", []string{"tcp_probe", "tcp_stream"})
	localPort, err := reg.RegisterMapping(portregistry.MappingInput{
		Port:       freeLocalPort(t),
		Host:       "127.0.0.1",
		Name:       "web",
		Protocol:   model.ProtoTCP,
		Direction:  model.DirectionReverse,
		TargetKind: model.TargetKindBridge,
		DeviceID:   dev.ID,
	})
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"local_port": localPort,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSerialRefused, out.ErrCode)
}

func TestSerialConnect_NonBridgeMappingIsRefused(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	// A local-target serial mapping cannot even be registered (serial requires
	// a bridge), so use a local reverse mapping and confirm the serial connect
	// refuses it for not being a bridge mapping.
	localPort, err := reg.RegisterMapping(portregistry.MappingInput{
		Port:      freeLocalPort(t),
		Host:      "127.0.0.1",
		Name:      "local",
		Protocol:  model.ProtoTCP,
		Direction: model.DirectionReverse,
	})
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"local_port": localPort,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSerialRefused, out.ErrCode)
}

func TestSerialConnect_UnknownMappingIsRefused(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	withTerminalManager(t)
	withProxyRegistry(t)

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"local_port": freeLocalPort(t),
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSerialRefused, out.ErrCode)
}

func TestSerialConnect_DisabledMappingIsRefused(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	withTerminalManager(t)
	reg := withProxyRegistry(t)

	dev := serialDevice(t, "Bridge")
	localPort := registerSerialMapping(t, reg, dev.ID)
	require.NoError(t, reg.SetPortEnabled(localPort, false))

	req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
		"local_port": localPort,
	})
	withProjectCookie(req, t.TempDir())
	w := callHandler(ServeSerialConnect, req)
	assertOK(t, w)

	var out struct {
		OK      bool   `json:"ok"`
		ErrCode string `json:"errcode"`
	}
	decodeRespJSON(t, w.Body, &out)
	assert.False(t, out.OK)
	assert.Equal(t, terminal.ErrCodeSerialRefused, out.ErrCode)
}

func TestSerialConnect_InvalidLocalPortIsBadRequest(t *testing.T) {
	_, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	withTerminalManager(t)
	withProxyRegistry(t)

	for _, port := range []int{0, -1, 70000} {
		req := newRequest(t, http.MethodPost, "/api/terminal/serial/connect", map[string]any{
			"local_port": port,
		})
		withProjectCookie(req, t.TempDir())
		w := callHandler(ServeSerialConnect, req)
		assertStatus(t, w, http.StatusBadRequest)
	}
}
