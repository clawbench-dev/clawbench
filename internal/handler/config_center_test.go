package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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
