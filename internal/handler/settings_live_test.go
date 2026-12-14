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
	getReq := httptest.NewRequest(http.MethodGet, "/api/config", nil)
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
