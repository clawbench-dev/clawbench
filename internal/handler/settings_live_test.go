package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func TestServeConfig_Patch_LiveTCPPort(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{"live":{"tcp_port":21000}}`))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 21000, model.ConfigInstance.Live.TCPPort)
	var patchResp struct {
		NeedsRestart      bool     `json:"needs_restart"`
		ChangedColdFields []string `json:"changed_cold_fields"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patchResp))
	assert.False(t, patchResp.NeedsRestart, "live.tcp_port applies to the next meeting without a restart")
	assert.Empty(t, patchResp.ChangedColdFields)

	// The settings page reads the value from GET /api/config.
	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	require.Equal(t, http.StatusOK, gw.Code)
	var got struct {
		Live struct {
			TCPPort int `json:"tcp_port"`
		} `json:"live"`
	}
	require.NoError(t, json.Unmarshal(gw.Body.Bytes(), &got))
	assert.Equal(t, 21000, got.Live.TCPPort)
}

func TestServeConfig_Patch_LiveTCPPortValidation(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Live: model.LiveConfig{TCPPort: 20010}}

	for _, body := range []string{
		`{"live":{"tcp_port":-1}}`,
		`{"live":{"tcp_port":70000}}`,
		`{"live":{"tcp_port":20010.5}}`,
	} {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		assert.Equal(t, 20010, model.ConfigInstance.Live.TCPPort, "invalid patch must not change the stored port")
	}
}

func TestServeConfig_Patch_LiveTCPPortConflicts(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Main port 20000, SSH tunnel default 20001.
	model.ConfigInstance = model.Config{Port: 20000, Live: model.LiveConfig{TCPPort: 20010}}

	for _, tc := range []struct {
		body string
		msg  string
	}{
		{`{"live":{"tcp_port":20000}}`, "main server port"},
		{`{"live":{"tcp_port":20001}}`, "SSH tunnel port"},
	} {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, tc.body)
		assert.Contains(t, w.Body.String(), tc.msg, tc.body)
		assert.Equal(t, 20010, model.ConfigInstance.Live.TCPPort, "conflicting patch must not change the stored port")
	}

	// A custom SSH port is respected too.
	model.ConfigInstance.PortForward.Port = 2222
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{"live":{"tcp_port":2222}}`))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, 20010, model.ConfigInstance.Live.TCPPort)
}

func TestServeConfig_Patch_LiveSectionMustBeObject(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Port: 20000, Live: model.LiveConfig{TCPPort: 20010}}

	// validatePatchValues itself rejects a non-object live section (the HTTP
	// path already rejects it earlier, in validatePatchFields).
	for _, raw := range []any{float64(1), "20010", []any{}} {
		err := validatePatchValues(map[string]any{"live": raw})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "live must be an object")
	}

	for _, body := range []string{
		`{"live":1}`,
		`{"live":"20010"}`,
		`{"live":[]}`,
	} {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		assert.Equal(t, 20010, model.ConfigInstance.Live.TCPPort, "invalid patch must not change the stored port")
	}
}
