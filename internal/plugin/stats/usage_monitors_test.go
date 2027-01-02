package stats

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"clawbench/internal/handlertest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeUsageMonitors_CreateListRefreshDelete(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Empty list also returns the built-in provider catalogue.
	w := callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Monitors  []map[string]any `json:"monitors"`
		Providers []map[string]any `json:"providers"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list.Monitors)
	assert.NotEmpty(t, list.Providers)

	// Create a command monitor with a secret; the secret must never come back.
	cmd := `printf '{"plan":"Test","windows":{"5h":{"usedPercent":42,"used":420,"limit":1000,"remaining":580,"unit":"credits"}}}'`
	createBody := map[string]any{
		"name": "测试命令", "provider": "command", "command": cmd, "secret": "sk-secret",
		"intervalSeconds": 60, "timeoutSeconds": 5,
	}
	w = callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors", createBody))
	require.Equal(t, http.StatusCreated, w.Code)
	require.NotContains(t, w.Body.String(), "sk-secret")
	var created struct {
		ID        int64 `json:"id"`
		HasSecret bool  `json:"hasSecret"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotZero(t, created.ID)
	assert.True(t, created.HasSecret)
	id := strconv.FormatInt(created.ID, 10)

	// Refresh synchronously and verify the parsed window.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/"+id+"/refresh", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var view struct {
		Snapshot struct {
			Plan    string `json:"plan"`
			Windows map[string]struct {
				UsedPercent *float64 `json:"usedPercent"`
				Unit        string   `json:"unit"`
			} `json:"windows"`
		} `json:"snapshot"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	assert.Equal(t, "Test", view.Snapshot.Plan)
	require.NotNil(t, view.Snapshot.Windows["5h"].UsedPercent)
	assert.Equal(t, 42.0, *view.Snapshot.Windows["5h"].UsedPercent)
	assert.Equal(t, "credits", view.Snapshot.Windows["5h"].Unit)

	// Dry-run test endpoint does not save anything.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/test", map[string]any{
		"provider": "command", "command": cmd,
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var testResp struct {
		OK       bool           `json:"ok"`
		Snapshot map[string]any `json:"snapshot"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &testResp))
	assert.True(t, testResp.OK)
	assert.NotNil(t, testResp.Snapshot)

	// Delete removes it.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodDelete, "/api/usage/monitors/"+id, nil))
	require.Equal(t, http.StatusOK, w.Code)
	w = callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list.Monitors)
}
