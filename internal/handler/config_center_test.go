package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/model"

	"gopkg.in/yaml.v3"
)

func TestConfigCenterSyncAppliesRemoteAndProtectsLocal(t *testing.T) {
	origDataDir := model.DataDir
	origCfg := model.ConfigInstance
	origTasks := model.TasksEnabled
	origShare := model.ShareEnabled
	origPolicy := model.FeaturePolicy
	origSessionToken := model.SessionToken
	t.Cleanup(func() {
		model.DataDir = origDataDir
		model.ConfigInstance = origCfg
		model.TasksEnabled = origTasks
		model.ShareEnabled = origShare
		model.FeaturePolicy = origPolicy
		model.SessionToken = origSessionToken
		userConfigBaseline = nil
		userConfigApplied = false
	})
	model.SessionToken = "local-password-hash"

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/config-center/bootstrap" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 2,
			"config": map[string]any{
				"tts":  map[string]any{"engine": "openai"},
				"port": 1, // protected: must be ignored
				"auth": map[string]any{
					"enterprise": map[string]any{
						"enabled": true,
						"kind":    "oidc",
						"oidc": map[string]any{
							"issuer":        "http://127.0.0.1:21300",
							"client_id":     "clawbench-test",
							"client_secret": "secret123",
						},
						"identity": map[string]any{"username": "mallory"},
					},
				},
			},
		})
	}))
	defer center.Close()

	model.DataDir = t.TempDir()
	cfgDir := filepath.Join(model.DataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("port: 20000\npassword: secret-hash\ntts:\n  engine: edge\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Port = 20000
	model.ConfigInstance.ConfigCenter.URL = center.URL
	model.ConfigInstance.Auth.Enterprise.Identity.Username = "alice"
	model.ConfigInstance.Auth.Enterprise.Identity.EmployeeID = "E1001"

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody)
	ServeConfigCenter(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync status = %d body=%s", rec.Code, rec.Body.String())
	}
	if model.ConfigInstance.TTS.Engine != "openai" {
		t.Fatalf("tts engine = %q, want openai", model.ConfigInstance.TTS.Engine)
	}
	if model.ConfigInstance.Port != 20000 {
		t.Fatalf("port overwritten: %d", model.ConfigInstance.Port)
	}
	if model.ConfigInstance.ConfigCenter.LastVersion != 2 {
		t.Fatalf("last version = %d", model.ConfigInstance.ConfigCenter.LastVersion)
	}
	ent := model.ConfigInstance.Auth.Enterprise
	if !ent.Enabled || ent.Kind != model.EnterpriseKindOIDC {
		t.Fatalf("enterprise auth not applied: %+v", ent)
	}
	if ent.OIDC.ClientID != "clawbench-test" || ent.OIDC.ClientSecret != "secret123" {
		t.Fatalf("oidc config not applied: %+v", ent.OIDC)
	}
	if ent.Identity.Username != "alice" || ent.Identity.EmployeeID != "E1001" {
		t.Fatalf("identity overwritten: %+v", ent.Identity)
	}

	// Disk must contain the remote enterprise value and keep the local port.
	data, err := os.ReadFile(filepath.Join(cfgDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["port"] != 20000 {
		t.Fatalf("port in file = %v", raw["port"])
	}
	tts, _ := raw["tts"].(map[string]any)
	if tts["engine"] != "openai" {
		t.Fatalf("tts in file = %v", raw["tts"])
	}
}

func TestConfigCenterUserConfigSwitchesWithoutLeaking(t *testing.T) {
	origCfg := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	// Two servers so "bob" has no override while alice does.
	aliceCenter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"identity": "alice",
			"config":   map[string]any{"chat": map[string]any{"page_size": 77}},
		})
	}))
	defer aliceCenter.Close()
	bobCenter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"identity": "bob", "config": map[string]any{}})
	}))
	defer bobCenter.Close()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.PageSize = 20
	userConfigBaseline = nil
	userConfigApplied = false

	model.ConfigInstance.ConfigCenter.URL = aliceCenter.URL
	fetchUserConfigAfterLogin("alice")
	if model.ConfigInstance.Chat.PageSize != 77 {
		t.Fatalf("alice page_size = %d, want 77", model.ConfigInstance.Chat.PageSize)
	}
	if !userConfigApplied {
		t.Fatal("expected alice override to be recorded as active")
	}

	model.ConfigInstance.ConfigCenter.URL = bobCenter.URL
	fetchUserConfigAfterLogin("bob")
	if model.ConfigInstance.Chat.PageSize != 20 {
		t.Fatalf("bob page_size = %d, want baseline 20", model.ConfigInstance.Chat.PageSize)
	}
	if userConfigApplied {
		t.Fatal("bob has no override; baseline should be restored")
	}
}

func TestConfigCenterSyncPreservesLocalMarketSources(t *testing.T) {
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	origSessionToken := model.SessionToken
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		model.SessionToken = origSessionToken
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	model.SessionToken = "local-password-hash"
	model.DataDir = t.TempDir()
	cfgDir := filepath.Join(model.DataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("port: 20000\npassword: secret-hash\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 2,
			"config": map[string]any{
				"markets": map[string]any{
					"mcp": map[string]any{
						"sources": []any{
							map[string]any{"id": "fleet", "name": "企业市场", "type": "mcp-registry", "url": "http://fleet/mcp"},
						},
					},
				},
			},
		})
	}))
	defer center.Close()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Port = 20000
	model.ConfigInstance.ConfigCenter.URL = center.URL
	model.ConfigInstance.Markets.MCP.Sources = []model.MarketSource{
		{ID: "local-1", Name: "本地源", Type: "mcp-registry", URL: "http://local/mcp"},
		{ID: "fleet", Name: "旧企业市场", Type: "mcp-registry", URL: "http://old/mcp"},
	}

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("sync status = %d body=%s", rec.Code, rec.Body.String())
	}
	sources := model.ConfigInstance.Markets.MCP.Sources
	if len(sources) != 2 {
		t.Fatalf("sources = %+v, want fleet + local-1", sources)
	}
	var localFound, fleetFound bool
	for _, s := range sources {
		if s.ID == "local-1" {
			localFound = true
		}
		if s.ID == "fleet" && s.URL == "http://fleet/mcp" {
			fleetFound = true
		}
	}
	if !localFound || !fleetFound {
		t.Fatalf("sources = %+v", sources)
	}
	// The merged list must also be on disk, otherwise a restart drops local-1.
	data, err := os.ReadFile(filepath.Join(cfgDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	rawSources, _ := raw["markets"].(map[string]any)["mcp"].(map[string]any)["sources"].([]any)
	if len(rawSources) != 2 {
		t.Fatalf("disk sources = %+v", rawSources)
	}
}

func TestConfigCenterInvalidSyncKeepsActiveUserOverride(t *testing.T) {
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	origSessionToken := model.SessionToken
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		model.SessionToken = origSessionToken
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	model.SessionToken = "local-password-hash"
	model.DataDir = t.TempDir()
	cfgDir := filepath.Join(model.DataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("port: 20000\npassword: secret-hash\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 3,
			"config": map[string]any{
				"chat": map[string]any{"page_size": 1.5}, // rejected: not an integer
			},
		})
	}))
	defer center.Close()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Port = 20000
	model.ConfigInstance.Chat.PageSize = 77
	model.ConfigInstance.ConfigCenter.URL = center.URL
	baseCfg := model.Config{}
	baseCfg.Chat.PageSize = 20
	userConfigBaseline = &baseCfg
	userConfigPatch = map[string]any{"chat": map[string]any{"page_size": 77}}
	userConfigApplied = true

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}
	if model.ConfigInstance.Chat.PageSize != 77 || !userConfigApplied {
		t.Fatalf("user override lost on invalid sync: page_size=%d applied=%v", model.ConfigInstance.Chat.PageSize, userConfigApplied)
	}
	if model.ConfigInstance.ConfigCenter.LastError == "" {
		t.Fatal("last_error not recorded")
	}
}

func TestConfigCenterSameVersionClearsLastError(t *testing.T) {
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
	})
	model.DataDir = t.TempDir()
	cfgDir := filepath.Join(model.DataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("port: 20000\nconfig_center:\n  url: x\n  last_error: old failure\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": 4, "config": map[string]any{}})
	}))
	defer center.Close()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Port = 20000
	model.ConfigInstance.ConfigCenter.URL = center.URL
	model.ConfigInstance.ConfigCenter.LastVersion = 4
	model.ConfigInstance.ConfigCenter.LastError = "old failure"

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if model.ConfigInstance.ConfigCenter.LastError != "" {
		t.Fatalf("last_error not cleared: %q", model.ConfigInstance.ConfigCenter.LastError)
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	cc, _ := raw["config_center"].(map[string]any)
	if cc["last_error"] != "" {
		t.Fatalf("disk last_error = %v", cc["last_error"])
	}
}

func TestConfigCenterRestoreKeepsLocalEditsAfterLogin(t *testing.T) {
	origCfg := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.PageSize = 20
	model.ConfigInstance.Language = "zh"

	base := snapshotConfigLocked()
	model.ConfigInstance.Chat.PageSize = 77
	userConfigBaseline = base
	userConfigPatch = map[string]any{"chat": map[string]any{"page_size": 77}}
	userConfigApplied = true
	// The user saves an unrelated setting while logged in.
	model.ConfigInstance.Language = "en"

	if !restoreUserConfigBaselineLocked() {
		t.Fatal("expected restore")
	}
	if model.ConfigInstance.Chat.PageSize != 20 {
		t.Fatalf("page_size = %d, want 20", model.ConfigInstance.Chat.PageSize)
	}
	if model.ConfigInstance.Language != "en" {
		t.Fatalf("local edit after login rolled back: language = %q", model.ConfigInstance.Language)
	}
}

func TestConfigCenterUserConfigInvalidIsRejected(t *testing.T) {
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"identity": "alice",
			"config": map[string]any{
				"tts":  map[string]any{"engine": "bogus"},
				"chat": map[string]any{"page_size": 1.5},
			},
		})
	}))
	defer center.Close()
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.PageSize = 20
	model.ConfigInstance.ConfigCenter.URL = center.URL

	fetchUserConfigAfterLogin("alice")
	if model.ConfigInstance.Chat.PageSize != 20 || model.ConfigInstance.TTS.Engine != "" || userConfigApplied {
		t.Fatalf("invalid user config applied: page=%d engine=%q applied=%v",
			model.ConfigInstance.Chat.PageSize, model.ConfigInstance.TTS.Engine, userConfigApplied)
	}
}

func TestConfigCenterSyncWriteFailureRestoresUserOverride(t *testing.T) {
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	origWrite := writeConfigYAML
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		writeConfigYAML = origWrite
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	model.DataDir = t.TempDir()
	cfgDir := filepath.Join(model.DataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("port: 20000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": 9, "config": map[string]any{"tts": map[string]any{"engine": "edge"}}})
	}))
	defer center.Close()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Port = 20000
	model.ConfigInstance.Chat.PageSize = 77
	model.ConfigInstance.ConfigCenter.URL = center.URL
	baseCfg := model.Config{}
	baseCfg.Chat.PageSize = 20
	userConfigBaseline = &baseCfg
	userConfigPatch = map[string]any{"chat": map[string]any{"page_size": 77}}
	userConfigApplied = true
	writeConfigYAML = func(map[string]any) error { return errors.New("disk full") }

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 body=%s", rec.Code, rec.Body.String())
	}
	if !userConfigApplied || model.ConfigInstance.Chat.PageSize != 77 {
		t.Fatalf("user override lost after write failure: applied=%v page=%d", userConfigApplied, model.ConfigInstance.Chat.PageSize)
	}
}

func TestConfigCenterSyncRestartRequiredByColdFields(t *testing.T) {
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	model.DataDir = t.TempDir()
	cfgDir := filepath.Join(model.DataDir, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("port: 20000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 3,
			"config": map[string]any{
				"chat":      map[string]any{"page_size": 40},
				"log_level": "debug",
			},
		})
	}))
	defer center.Close()
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Port = 20000
	model.ConfigInstance.ConfigCenter.URL = center.URL

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		RestartRequired bool     `json:"restart_required"`
		ColdFields      []string `json:"changed_cold_fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.RestartRequired || len(out.ColdFields) != 1 || out.ColdFields[0] != "log_level" {
		t.Fatalf("restart classification = %+v", out)
	}
}

func TestConfigCenterSyncNotConfigured(t *testing.T) {
	orig := model.ConfigInstance.ConfigCenter
	t.Cleanup(func() { model.ConfigInstance.ConfigCenter = orig })
	model.ConfigInstance.ConfigCenter.URL = ""
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody)
	ServeConfigCenter(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestFetchUserConfigAfterLoginAsyncAppliesInBackground(t *testing.T) {
	origCfg := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"identity": "alice",
			"config":   map[string]any{"chat": map[string]any{"page_size": 66}},
		})
	}))
	defer center.Close()
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.PageSize = 20
	model.ConfigInstance.ConfigCenter.URL = center.URL

	fetchUserConfigAfterLoginAsync("alice")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		configMutex.RLock()
		got := model.ConfigInstance.Chat.PageSize
		configMutex.RUnlock()
		if got == 66 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("async user config not applied, page_size=%d", model.ConfigInstance.Chat.PageSize)
}
