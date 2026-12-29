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
	t.Cleanup(func() {
		model.DataDir = origDataDir
		model.ConfigInstance = origCfg
		model.TasksEnabled = origTasks
		model.ShareEnabled = origShare
		model.FeaturePolicy = origPolicy
	})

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
