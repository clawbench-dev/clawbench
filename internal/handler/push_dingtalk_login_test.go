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

// fakeDingTalkLoginService is a scripted DingTalkLoginService.
type fakeDingTalkLoginService struct {
	started   int
	cancelled []string
	pollOK    bool
	view      DingTalkLoginView
}

func (f *fakeDingTalkLoginService) Start(context.Context) DingTalkLoginView {
	f.started++
	return f.view
}

func (f *fakeDingTalkLoginService) Poll(string) (DingTalkLoginView, bool) {
	if !f.pollOK {
		return DingTalkLoginView{}, false
	}
	return f.view, true
}

func (f *fakeDingTalkLoginService) Cancel(id string) { f.cancelled = append(f.cancelled, id) }

func withDingTalkLoginService(t *testing.T, svc DingTalkLoginService) {
	t.Helper()
	orig := dingTalkLoginSvc
	dingTalkLoginSvc = svc
	t.Cleanup(func() { dingTalkLoginSvc = orig })
}

func dingTalkLoginViewFixture() DingTalkLoginView {
	return DingTalkLoginView{
		LoginID:        "dl-1",
		State:          "waiting",
		QRURL:          "https://qr.example.com/dingtalk",
		Stage:          "scanning",
		Message:        "请用钉钉扫码",
		Error:          "",
		ExpiresAt:      1770000000000,
		PollIntervalMs: 1500,
	}
}

func TestServeDingTalkLogin_Start(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	fake := &fakeDingTalkLoginService{view: dingTalkLoginViewFixture(), pollOK: true}
	withDingTalkLoginService(t, fake)

	req := httptest.NewRequest(http.MethodPost, "/api/push/dingtalk/login", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	require.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, 1, fake.started)

	var resp DingTalkLoginView
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, fake.view, resp, "every view field must round-trip")
	// The view is progress-only; credentials must never appear in an HTTP reply.
	assert.NotContains(t, strings.ToLower(w.Body.String()), "app_key")
	assert.NotContains(t, strings.ToLower(w.Body.String()), "app_secret")
}

func TestServeDingTalkLogin_Poll(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	view := dingTalkLoginViewFixture()
	view.State = "success"
	view.Stage = "credentials"
	withDingTalkLoginService(t, &fakeDingTalkLoginService{view: view, pollOK: true})

	req := httptest.NewRequest(http.MethodGet, "/api/push/dingtalk/login?id=dl-1", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp DingTalkLoginView
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, view, resp)
}

func TestServeDingTalkLogin_PollMissingID(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withDingTalkLoginService(t, &fakeDingTalkLoginService{})

	req := httptest.NewRequest(http.MethodGet, "/api/push/dingtalk/login", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeDingTalkLogin_PollUnknown(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withDingTalkLoginService(t, &fakeDingTalkLoginService{pollOK: false})

	req := httptest.NewRequest(http.MethodGet, "/api/push/dingtalk/login?id=gone", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	assert.Equal(t, http.StatusNotFound, w.Code,
		"an unknown id must be 404 so the client starts a fresh flow")
}

func TestServeDingTalkLogin_Cancel(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	fake := &fakeDingTalkLoginService{}
	withDingTalkLoginService(t, fake)

	req := httptest.NewRequest(http.MethodDelete, "/api/push/dingtalk/login?id=dl-1", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Equal(t, []string{"dl-1"}, fake.cancelled)
}

func TestServeDingTalkLogin_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withDingTalkLoginService(t, &fakeDingTalkLoginService{})

	req := httptest.NewRequest(http.MethodPut, "/api/push/dingtalk/login", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, "POST, GET, DELETE", w.Header().Get("Allow"))
}

func TestServeDingTalkLogin_ServiceMissing(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	withDingTalkLoginService(t, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/push/dingtalk/login", strings.NewReader(""))
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeDingTalkLogin, req)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// readDingTalkYAML reads the config file written by PersistDingTalkLogin.
func readDingTalkYAML(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err, "config.yaml must exist after PersistDingTalkLogin")
	var cfg map[string]any
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	return cfg
}

func dingTalkYAMLSection(t *testing.T, cfg map[string]any) map[string]any {
	t.Helper()
	section, ok := cfg[dingTalkSectionKey].(map[string]any)
	require.True(t, ok, "dingtalk must be a YAML map")
	return section
}

// assertConfigMutexFree proves persist released configMutex: main.go calls
// TriggerReconfigure (which re-acquires it) right after Persist returns, so a
// held lock here would deadlock. TryLock is the direct expression of "is it
// free right now" — a blocking Lock in a goroutine would need a timeout to
// tell the same thing.
func assertConfigMutexFree(t *testing.T) {
	t.Helper()
	if !configMutex.TryLock() {
		t.Fatal("persist left configMutex locked; TriggerReconfigure would deadlock")
	}
	configMutex.Unlock()
}

func TestPersistDingTalkLogin_WritesConfig(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	model.ConfigInstance = model.Config{}

	err := PersistDingTalkLogin(DingTalkCredentials{
		AppKey: "app-key-1", AppSecret: "app-secret-1", AgentID: 12345,
	})
	require.NoError(t, err)

	assert.Equal(t, dingTalkSectionKey, model.ConfigInstance.PushMode)
	assert.True(t, model.ConfigInstance.DingTalk.Enabled)
	assert.Equal(t, "app-key-1", model.ConfigInstance.DingTalk.AppKey)
	assert.Equal(t, "app-secret-1", model.ConfigInstance.DingTalk.AppSecret)
	assert.Equal(t, int64(12345), model.ConfigInstance.DingTalk.AgentID)
	assertConfigMutexFree(t)

	cfg := readDingTalkYAML(t)
	assert.Equal(t, dingTalkSectionKey, cfg[configKeyPushMode])
	section := dingTalkYAMLSection(t, cfg)
	assert.Equal(t, true, section[configKeyEnabled])
	assert.Equal(t, "app-key-1", section["app_key"])
	assert.Equal(t, "app-secret-1", section["app_secret"])
	assert.Equal(t, 12345, section["agent_id"])
}

func TestPersistDingTalkLogin_AgentIDZeroKeepsExisting(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.DingTalk.AgentID = 4242

	err := PersistDingTalkLogin(DingTalkCredentials{
		AppKey: "app-key-2", AppSecret: "app-secret-2", AgentID: 0,
	})
	require.NoError(t, err)

	assert.Equal(t, int64(4242), model.ConfigInstance.DingTalk.AgentID,
		"a scan without agent_id must not wipe a user-entered value")
	section := dingTalkYAMLSection(t, readDingTalkYAML(t))
	assert.Equal(t, 4242, section["agent_id"])
	assert.Equal(t, "app-key-2", section["app_key"])
}

func TestPersistDingTalkLogin_RollbackOnWriteFailure(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.PushMode = "native"
	model.ConfigInstance.DingTalk = model.DingTalkConfig{
		AppKey: "old-key", AppSecret: "old-secret", AgentID: 99,
	}
	snapshot := model.ConfigInstance

	origWrite := writeConfigYAML
	writeConfigYAML = func(map[string]any) error { return errors.New("disk full") }
	t.Cleanup(func() { writeConfigYAML = origWrite })

	err := PersistDingTalkLogin(DingTalkCredentials{
		AppKey: "new-key", AppSecret: "new-secret", AgentID: 123,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "persist dingtalk credentials")
	assert.Equal(t, snapshot, model.ConfigInstance,
		"memory must roll back to exactly the pre-write snapshot")
	assertConfigMutexFree(t)
}
