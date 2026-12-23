package handler

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"clawbench/internal/cardkit"
	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deliverCardAnswerMessage has two quiet failure paths: an answer batch whose
// text is empty (nothing to send) and an enqueue error on a vanished session.
func TestDeliverCardAnswerMessageEdgeBranches(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	data := map[string]any{"questions": []any{map[string]any{"id": "q1", "question": "Pick one"}}}
	deliverCardAnswerMessage("missing-session", cardkit.ChannelMessage, data, []model.CardAnswer{{ID: "q1"}})
	deliverCardAnswerMessage("missing-session", cardkit.ChannelMessage, data, []model.CardAnswer{{ID: "q1", Selected: []string{"A"}}})
}

func TestProviderProbeReplyEdgeBranches(t *testing.T) {
	text, err := providerProbeReply(nil)
	require.NoError(t, err)
	assert.Equal(t, "", text)

	text, err = providerProbeReply([]byte("{}"))
	require.NoError(t, err)
	assert.Equal(t, "", text)

	_, err = providerProbeReply([]byte(`{"error":{"message":"bad gateway"}}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad gateway")

	text, err = providerProbeReply([]byte("data:\ndata: [DONE]\ndata: {bad\ndata: {\"type\":\"ping\"}\n"))
	require.NoError(t, err)
	assert.Equal(t, "", text)
}

func TestConnectionDevicesMethodAndStoreErrors(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	notAllowed := callHandler(ServeConnectionDevices, newRequest(t, http.MethodPost, "/api/connections/devices", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, notAllowed.Code)

	_, err = store.WriteExec("DROP TABLE connection_devices")
	require.NoError(t, err)
	listErr := callHandler(ServeConnectionDevices, newRequest(t, http.MethodGet, "/api/connections/devices", nil))
	assert.Equal(t, http.StatusInternalServerError, listErr.Code)
	delErr := callHandler(ServeConnectionDevices, newRequest(t, http.MethodDelete, "/api/connections/devices?device_id=x", nil))
	assert.Equal(t, http.StatusInternalServerError, delErr.Code)
}

func TestConnectionDeviceReconnectBranches(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	device, _, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)

	notAllowed := callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodGet, "/api/connections/device/reconnect", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, notAllowed.Code)

	badBody := newRequest(t, http.MethodPost, "/api/connections/device/reconnect", nil)
	badBody.Header.Set("Content-Type", "application/json")
	badBody.Body = io.NopCloser(strings.NewReader("{bad"))
	assert.Equal(t, http.StatusBadRequest, callHandler(ServeConnectionDeviceReconnect, badBody).Code)

	empty := callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodPost, "/api/connections/device/reconnect", map[string]any{}))
	assert.Equal(t, http.StatusBadRequest, empty.Code)

	missing := callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodPost, "/api/connections/device/reconnect", map[string]any{"device_id": "nope"}))
	assert.Equal(t, http.StatusNotFound, missing.Code)

	ok := callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodPost, "/api/connections/device/reconnect", map[string]any{"device_id": device.ID}))
	assert.Equal(t, http.StatusOK, ok.Code, ok.Body.String())

	require.NoError(t, deviceaccess.RevokeDevice(device.ID))
	revoked := callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodPost, "/api/connections/device/reconnect", map[string]any{"device_id": device.ID}))
	assert.Equal(t, http.StatusNotFound, revoked.Code)

	_, err = store.WriteExec("DROP TABLE connection_devices")
	require.NoError(t, err)
	storeErr := callHandler(ServeConnectionDeviceReconnect, newRequest(t, http.MethodPost, "/api/connections/device/reconnect", map[string]any{"device_id": device.ID}))
	assert.Equal(t, http.StatusInternalServerError, storeErr.Code)
}

func TestConnectionDeviceHeartbeatErrorBranches(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	notAllowed := callHandler(ServeConnectionDeviceHeartbeat, newRequest(t, http.MethodGet, "/api/connections/device/heartbeat", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, notAllowed.Code)

	noAuth := callHandler(ServeConnectionDeviceHeartbeat, newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil))
	assert.Equal(t, http.StatusUnauthorized, noAuth.Code)

	basicAuth := newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil)
	basicAuth.Header.Set("Authorization", "Basic abc")
	assert.Equal(t, http.StatusUnauthorized, callHandler(ServeConnectionDeviceHeartbeat, basicAuth).Code)

	unknown := newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil)
	unknown.Header.Set("Authorization", "Bearer nope")
	assert.Equal(t, http.StatusUnauthorized, callHandler(ServeConnectionDeviceHeartbeat, unknown).Code)

	_, err = store.WriteExec("DROP TABLE connection_devices")
	require.NoError(t, err)
	storeErr := newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil)
	storeErr.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
	assert.Equal(t, http.StatusInternalServerError, callHandler(ServeConnectionDeviceHeartbeat, storeErr).Code)
}

func TestConnectionDeviceHeartbeatTouchFailure(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	_, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER block_device_touch BEFORE UPDATE ON connection_devices BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/connections/device/heartbeat", nil)
	req.Header.Set("Authorization", "Bearer "+credential)
	assert.Equal(t, http.StatusUnauthorized, callHandler(ServeConnectionDeviceHeartbeat, req).Code)
}
