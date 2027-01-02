package stats

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/plugins"
	"clawbench/internal/providerusage"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newRawRequest builds a request with a literal (possibly malformed) body.
func newRawRequest(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// createCommandMonitor creates a fast, always-succeeding command monitor and
// returns its id. The command prints a 5h window at 42%.
func createCommandMonitor(t *testing.T, name string, extra map[string]any) int64 {
	t.Helper()
	body := map[string]any{
		"name":     name,
		"provider": "command",
		"command":  `printf '{"windows":{"5h":{"usedPercent":42}}}'`,
	}
	for k, v := range extra {
		body[k] = v
	}
	w := callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	return created.ID
}

func TestServeUsageMonitors_MethodNotAllowedAndBadBody(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	w := callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodDelete, "/api/usage/monitors", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = callHandler(ServeUsageMonitors, newRawRequest(t, http.MethodPost, "/api/usage/monitors", "{bad json"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeUsageMonitors_CreateValidationAndDefaults(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Unknown provider → invalid → 400.
	w := callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors", map[string]any{
		"name": "bad", "provider": "nope",
	}))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Duplicate name → 400.
	createCommandMonitor(t, "dup", nil)
	w = callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors", map[string]any{
		"name": "dup", "provider": "command", "command": "echo 1",
	}))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Every optional field is applied, including disabled (which skips the
	// async refresh path).
	disabled := false
	notifyExhausted := false
	thr := 55
	interval := 30
	timeout := 7
	w = callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors", map[string]any{
		"name": "full", "provider": "command", "command": "echo 1", "secret": "s",
		"intervalSeconds": interval, "timeoutSeconds": timeout, "enabled": disabled,
		"notifyThreshold": thr, "notifyExhausted": notifyExhausted,
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID              int64 `json:"id"`
		IntervalSeconds int   `json:"intervalSeconds"`
		TimeoutSeconds  int   `json:"timeoutSeconds"`
		Enabled         bool  `json:"enabled"`
		NotifyThreshold int   `json:"notifyThreshold"`
		NotifyExhausted bool  `json:"notifyExhausted"`
		HasSecret       bool  `json:"hasSecret"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, interval, created.IntervalSeconds)
	assert.Equal(t, timeout, created.TimeoutSeconds)
	assert.False(t, created.Enabled)
	assert.Equal(t, thr, created.NotifyThreshold)
	assert.False(t, created.NotifyExhausted)
	assert.True(t, created.HasSecret)
}

func TestServeUsageMonitorSubRoutes_ProvidersAndErrors(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// providers route: GET ok, wrong method 405.
	w := callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors/providers", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "providers")

	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/providers", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// test route: wrong method 405, bad body 400, probe failure → ok:false.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors/test", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = callHandler(ServeUsageMonitorSubRoutes, newRawRequest(t, http.MethodPost, "/api/usage/monitors/test", "{bad"))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/test", map[string]any{
		"provider": "command", "command": `echo boom >&2; exit 3`,
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var failed struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &failed))
	assert.False(t, failed.OK)
	assert.NotEmpty(t, failed.Error)

	// Non-numeric id → 404.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors/abc", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Unknown sub-resource → 404; bad id in sub route → 404.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/1/bogus", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/xyz/refresh", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// refresh with wrong method → 405; unknown monitor → 404.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors/999/refresh", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors/999/refresh", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeUsageMonitorByID_GetPatchDeleteErrors(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	id := createCommandMonitor(t, "byid", nil)
	path := "/api/usage/monitors/" + strconv.FormatInt(id, 10)

	// GET ok and GET unknown → 404.
	w := callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, w.Code)
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors/424242", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Unsupported method → 405.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPost, path, nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// PATCH bad JSON → 400; PATCH unknown id → 404.
	w = callHandler(ServeUsageMonitorSubRoutes, newRawRequest(t, http.MethodPatch, path, "{bad"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPatch, "/api/usage/monitors/424242", map[string]any{"name": "x"}))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// PATCH every editable field (name/provider/command/secret/threshold/...),
	// keeping it enabled so the invalidate+refresh path runs too.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPatch, path, map[string]any{
		"name": "renamed", "provider": "command", "command": "echo 1",
		"secret": "new-secret", "intervalSeconds": 30, "timeoutSeconds": 6,
		"notifyThreshold": 60, "notifyExhausted": true, "enabled": true,
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// PATCH invalid provider → 400 (UpdateMonitor validation error).
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPatch, path, map[string]any{"provider": "nope"}))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// PATCH disabled: the cached snapshot is dropped.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodPatch, path, map[string]any{"enabled": false}))
	require.Equal(t, http.StatusOK, w.Code)
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var view struct {
		Snapshot any `json:"snapshot"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	assert.Nil(t, view.Snapshot)

	// DELETE unknown → 404, then DELETE real → ok.
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodDelete, "/api/usage/monitors/424242", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = callHandler(ServeUsageMonitorSubRoutes, handlertest.NewRequest(t, http.MethodDelete, path, nil))
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestServeUsageMonitors_ListErrorPath(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Dropping the table makes ListViews fail, which exercises the error
	// branch of the GET handler (writeMonitorError default).
	_, err := store.WriteExec("DROP TABLE usage_monitors")
	require.NoError(t, err)
	w := callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodGet, "/api/usage/monitors", nil))
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestStartUsageMonitors_WiresNotifications(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origMgr := ws.GetManager()
	ws.SetManagerForTest(ws.NewManagerForTest())
	t.Cleanup(func() { ws.SetManagerForTest(origMgr) })

	_, err := store.WriteExec(dbschema.NotificationsDDL)
	require.NoError(t, err)

	StartUsageMonitors()
	t.Cleanup(StopUsageMonitors)

	// A monitor that hits 100% triggers the notify callback wired by
	// StartUsageMonitors (which records a notification and broadcasts).
	cmd := `printf '{"windows":{"5h":{"usedPercent":100}}}'`
	w := callHandler(ServeUsageMonitors, handlertest.NewRequest(t, http.MethodPost, "/api/usage/monitors", map[string]any{
		"name": "notify-me", "provider": "command", "command": cmd,
		"notifyThreshold": 80, "notifyExhausted": true,
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = providerusage.RefreshMonitor(ctx, created.ID)
	require.NoError(t, err)

	// The notification was recorded (RecordUsageNotification) — poll the DB
	// briefly since the callback runs synchronously inside RefreshMonitor.
	require.Eventually(t, func() bool {
		var n int
		err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM notifications WHERE kind = ?", "usage").Scan(&n)
		return err == nil && n > 0
	}, 2*time.Second, 20*time.Millisecond)
}

func TestMountStatsRoutes_RegistersHandlers(t *testing.T) {
	registered := map[string]bool{}
	m := plugins.Mount{
		Auth: func(pattern string, _ http.HandlerFunc) { registered[pattern] = true },
	}
	MountStatsRoutes(m)
	assert.True(t, registered["/api/usage/monitors"])
	assert.True(t, registered["/api/usage/monitors/"])
	assert.True(t, registered["/api/git/stats"])
	assert.True(t, registered["/api/git/cloc"])
}
