package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A missing device is reported as "device not found", not as the generic
// "file not found" the rename / revoke / reconnect / scan endpoints used to
// borrow: the user is looking at a bridge card, not a file tree, and the
// wording is what tells them the device is gone rather than a path.
func TestConnectionDeviceNotFoundUsesItsOwnMessageKey(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	cases := []struct {
		name string
		do   func() *httptest.ResponseRecorder
	}{
		{
			name: "rename unknown device",
			do: func() *httptest.ResponseRecorder {
				return callHandler(ServeConnectionDevices, newRequest(t, http.MethodPut, "/api/connections/devices", map[string]any{
					"device_id": "nope", "name": "x",
				}))
			},
		},
		{
			name: "delete unknown device",
			do: func() *httptest.ResponseRecorder {
				return callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id=nope", nil))
			},
		},
		{
			name: "reconnect unknown device",
			do: func() *httptest.ResponseRecorder {
				return callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodPost, "/api/connections/device/reconnect", map[string]any{
					"device_id": "nope",
				}))
			},
		},
		{
			name: "scan unknown device",
			do: func() *httptest.ResponseRecorder {
				return callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{
					"device_id": "nope",
				}))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := tc.do()
			require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"msgKey":"ConnectionDeviceNotFound"`, w.Body.String())
			assert.NotContains(t, w.Body.String(), "FileNotFoundShort",
				"a missing device must not borrow the file-not-found wording")
		})
	}
}

// A port-mapping target that does not exist is likewise not a file: the probe
// endpoint answers with the mapping wording.
func TestConnectionProbeUnknownMappingUsesItsOwnMessageKey(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardown := setupProxyTest(t)
	defer teardown()

	w := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": 6553,
	}))
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"msgKey":"ConnectionMappingNotFound"`, w.Body.String())
	assert.NotContains(t, w.Body.String(), "FileNotFoundShort")
}
