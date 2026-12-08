package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// fakeFeishuLoginService is a scripted FeishuLoginService.
type fakeFeishuLoginService struct {
	started   int
	cancelled []string
	pollOK    bool
	view      FeishuLoginView
}

func (f *fakeFeishuLoginService) Start(context.Context) FeishuLoginView {
	f.started++
	return f.view
}

func (f *fakeFeishuLoginService) Poll(string) (FeishuLoginView, bool) {
	if !f.pollOK {
		return FeishuLoginView{}, false
	}
	return f.view, true
}

func (f *fakeFeishuLoginService) Cancel(id string) { f.cancelled = append(f.cancelled, id) }

func withFeishuLoginService(t *testing.T, svc FeishuLoginService) {
	t.Helper()
	orig := feishuLoginSvc
	feishuLoginSvc = svc
	t.Cleanup(func() { feishuLoginSvc = orig })
}

func feishuLoginViewFixture() FeishuLoginView {
	return FeishuLoginView{
		LoginID:   "fl-1",
		State:     "waiting",
		QRURL:     "https://open.feishu.cn/page/launcher?user_code=ABCD-1234",
		Message:   "请用飞书扫码",
		Error:     "",
		ExpiresAt: 1770000000000,
	}
}

func TestServeFeishuLogin_Start(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	fake := &fakeFeishuLoginService{view: feishuLoginViewFixture(), pollOK: true}
	withFeishuLoginService(t, fake)

	req := httptest.NewRequest(http.MethodPost, "/api/push/feishu/login", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, 1, fake.started)

	var resp FeishuLoginView
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, fake.view, resp, "every view field must round-trip")
	// The view is progress-only; the secret must never appear in an HTTP reply.
	assert.NotContains(t, strings.ToLower(w.Body.String()), "app_secret")
	assert.NotContains(t, strings.ToLower(w.Body.String()), "client_secret")
}

func TestServeFeishuLogin_Poll(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	view := feishuLoginViewFixture()
	view.State = "success"
	withFeishuLoginService(t, &fakeFeishuLoginService{view: view, pollOK: true})

	req := httptest.NewRequest(http.MethodGet, "/api/push/feishu/login?id=fl-1", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp FeishuLoginView
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, view, resp)
}

func TestServeFeishuLogin_PollMissingID(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withFeishuLoginService(t, &fakeFeishuLoginService{})

	req := httptest.NewRequest(http.MethodGet, "/api/push/feishu/login", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeFeishuLogin_PollUnknown(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withFeishuLoginService(t, &fakeFeishuLoginService{pollOK: false})

	req := httptest.NewRequest(http.MethodGet, "/api/push/feishu/login?id=gone", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	assert.Equal(t, http.StatusNotFound, w.Code,
		"an unknown id must be 404 so the client starts a fresh flow")
}

func TestServeFeishuLogin_Cancel(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	fake := &fakeFeishuLoginService{}
	withFeishuLoginService(t, fake)

	req := httptest.NewRequest(http.MethodDelete, "/api/push/feishu/login?id=fl-1", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Equal(t, []string{"fl-1"}, fake.cancelled)
}

func TestServeFeishuLogin_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withFeishuLoginService(t, &fakeFeishuLoginService{})

	req := httptest.NewRequest(http.MethodPut, "/api/push/feishu/login", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, "POST, GET, DELETE", w.Header().Get("Allow"))
}

func TestServeFeishuLogin_ServiceMissing(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withFeishuLoginService(t, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/push/feishu/login", strings.NewReader(""))
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeFeishuLogin, req)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// readFeishuYAML reads the config file written by PersistFeishuLogin.
func readFeishuYAML(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err, "config.yaml must exist after PersistFeishuLogin")
	var cfg map[string]any
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	return cfg
}

// TestPersistFeishuLogin_WritesConfig pins that the scanned credentials land in
// both memory and config.yaml, and that the lock is released — main.go calls
// TriggerReconfigure right after Persist returns, and that re-acquires
// configMutex, so a held lock would deadlock the server.
func TestPersistFeishuLogin_WritesConfig(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	model.ConfigInstance = model.Config{}

	err := PersistFeishuLogin(FeishuCredentials{
		AppID: "cli_from_scan", AppSecret: "secret_from_scan",
	})
	require.NoError(t, err)

	assert.Equal(t, "cli_from_scan", model.ConfigInstance.Feishu.AppID)
	assert.Equal(t, "secret_from_scan", model.ConfigInstance.Feishu.AppSecret)
	assertConfigMutexFree(t)

	cfg := readFeishuYAML(t)
	section, ok := cfg[feishuSectionKey].(map[string]any)
	require.True(t, ok, "feishu must be a YAML map")
	assert.Equal(t, "cli_from_scan", section["app_id"])
	assert.Equal(t, "secret_from_scan", section["app_secret"])
}

// TestPersistFeishuLogin_LeavesPushModeAlone pins the deliberate difference from
// DingTalk: a scan only fills the credentials. A user running native push must
// not have their channel switched out from under them.
func TestPersistFeishuLogin_LeavesPushModeAlone(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	model.ConfigInstance = model.Config{PushMode: "native"}

	require.NoError(t, PersistFeishuLogin(FeishuCredentials{AppID: "a", AppSecret: "b"}))

	assert.Equal(t, "native", model.ConfigInstance.PushMode,
		"scanning must not switch the push channel")
	cfg := readFeishuYAML(t)
	assert.Equal(t, "native", cfg[configKeyPushMode],
		"push_mode must keep its existing value, not be rewritten to feishu")
}

func TestPersistFeishuLogin_RollbackOnWriteFailure(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Feishu = model.FeishuConfig{
		AppID: "old-id", AppSecret: "old-secret",
	}
	snapshot := model.ConfigInstance

	origWrite := writeConfigYAML
	writeConfigYAML = func(map[string]any) error { return errors.New("disk full") }
	t.Cleanup(func() { writeConfigYAML = origWrite })

	err := PersistFeishuLogin(FeishuCredentials{AppID: "new-id", AppSecret: "new-secret"})
	require.Error(t, err)

	assert.Equal(t, snapshot, model.ConfigInstance,
		"a failed write must leave memory and disk in agreement")
	assertConfigMutexFree(t)
}
