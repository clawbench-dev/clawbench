package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
)

func TestPullConfigCenterAtStartup(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 5,
			"config": map[string]any{
				"tts":  map[string]any{"engine": "openai"},
				"port": 1,
			},
		})
	}))
	defer center.Close()

	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("port: 20000\npassword: hash\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The merge runs under the config lock against the file on disk, so a
	// stale in-memory copy must not overwrite a local field changed meanwhile.
	staleRaw := map[string]any{"port": 1, "password": "hash"}
	merged, err := pullConfigCenterAtStartup(staleRaw, center.URL)
	if err != nil {
		t.Fatal(err)
	}
	if merged["port"] != 20000 || merged["password"] != "hash" {
		t.Fatalf("protected fields overwritten: %+v", merged)
	}
	tts, _ := merged["tts"].(map[string]any)
	if tts["engine"] != "openai" {
		t.Fatalf("remote tts not merged: %+v", merged)
	}
	meta := merged["config_center"].(map[string]any)
	if meta["url"] != center.URL || meta["last_version"] != 5 {
		t.Fatalf("meta = %+v", meta)
	}

	// A second pull at the same version must not rewrite config.yaml (or its
	// backup): last_version read back from YAML is an int, not a float64.
	bakPath := cfgPath + ".bak"
	_ = os.Remove(bakPath)
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, center.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bakPath); !os.IsNotExist(err) {
		t.Fatalf("same version should not rewrite config.yaml, bak err=%v", err)
	}

	// Failure must be returned so startup refuses to continue.
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, "http://127.0.0.1:1"); err == nil {
		t.Fatal("expected error for unreachable config center")
	}
	// No config center configured is a no-op.
	if got, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, ""); err != nil || got == nil {
		t.Fatalf("noop = %+v, %v", got, err)
	}
}
