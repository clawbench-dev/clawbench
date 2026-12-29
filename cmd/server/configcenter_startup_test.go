package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	merged, err := pullConfigCenterAtStartup(staleRaw, center.URL, cfgPath)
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
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, center.URL, cfgPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bakPath); !os.IsNotExist(err) {
		t.Fatalf("same version should not rewrite config.yaml, bak err=%v", err)
	}

	// Local hand-added market sources survive a restart pull.
	centerWithMarkets := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 6,
			"config": map[string]any{
				"markets": map[string]any{"mcp": map[string]any{"sources": []any{
					map[string]any{"id": "fleet", "url": "http://fleet/mcp"},
				}}},
			},
		})
	}))
	defer centerWithMarkets.Close()
	rawWithMarkets := map[string]any{
		"port": 20000, "password": "hash",
		"markets": map[string]any{"mcp": map[string]any{"sources": []any{
			map[string]any{"id": "local", "url": "http://local/mcp"},
		}}},
	}
	if err := os.WriteFile(cfgPath, []byte("port: 20000\npassword: hash\nmarkets:\n  mcp:\n    sources:\n      - id: local\n        url: http://local/mcp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mergedMarkets, err := pullConfigCenterAtStartup(rawWithMarkets, centerWithMarkets.URL, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	sources := mergedMarkets["markets"].(map[string]any)["mcp"].(map[string]any)["sources"].([]any)
	if len(sources) != 2 {
		t.Fatalf("startup pull dropped local market source: %+v", sources)
	}

	// Enterprise login enabled with no password in the file is accepted: a
	// fresh install gets an auto-password in ApplyDefaults right after the pull.
	centerWithEnterprise := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 7,
			"config": map[string]any{"auth": map[string]any{"enterprise": map[string]any{
				"enabled": true, "kind": "oidc",
				"oidc": map[string]any{"issuer": "https://idp.example", "client_id": "id", "client_secret": "secret"},
			}}},
		})
	}))
	defer centerWithEnterprise.Close()
	if err := os.WriteFile(cfgPath, []byte("port: 20000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000}, centerWithEnterprise.URL, cfgPath); err != nil {
		t.Fatalf("fresh install with enterprise login should start: %v", err)
	}

	// Failure must be returned so startup refuses to continue.
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, "http://127.0.0.1:1", cfgPath); err == nil {
		t.Fatal("expected error for unreachable config center")
	}
	// No config center configured is a no-op.
	if got, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, "", cfgPath); err != nil || got == nil {
		t.Fatalf("noop = %+v, %v", got, err)
	}
}

func TestPullConfigCenterAtStartupRejectsBadConfigAndClearsLastError(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	badCenter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 2,
			"config":  map[string]any{"bogus_top": 1},
		})
	}))
	defer badCenter.Close()
	if err := os.WriteFile(cfgPath, []byte("port: 20000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000}, badCenter.URL, cfgPath); err == nil {
		t.Fatal("unknown key should reject startup")
	}

	okCenter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 2,
			"config":  map[string]any{},
		})
	}))
	defer okCenter.Close()
	if err := os.WriteFile(cfgPath, []byte("port: 20000\nconfig_center:\n  url: "+okCenter.URL+"\n  last_version: 2\n  last_error: old failure\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000}, okCenter.URL, cfgPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "last_error") {
		t.Fatalf("same-version startup did not clear last_error on disk:\n%s", data)
	}
}
