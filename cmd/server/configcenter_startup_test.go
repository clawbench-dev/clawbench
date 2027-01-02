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

func TestPullConfigCenterAtStartupFallsBackAfterFirstSync(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := "port: 20000\npassword: hash\ntts:\n  engine: local\nconfig_center:\n  url: http://old-center\n  last_version: 3\n  last_sync_at: \"2026-12-29T10:00:00Z\"\n"
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	// Already synced: an unreachable center no longer blocks startup; the
	// local config is returned unchanged apart from the recorded failure.
	raw := map[string]any{
		"port": 20000, "password": "hash",
		"tts":           map[string]any{"engine": "local"},
		"config_center": map[string]any{"url": "http://old-center", "last_version": 3, "last_sync_at": "2026-12-29T10:00:00Z"},
	}
	merged, err := pullConfigCenterAtStartup(raw, "http://127.0.0.1:1", cfgPath)
	if err != nil {
		t.Fatalf("previously synced instance should start offline: %v", err)
	}
	if merged["port"] != 20000 || merged["password"] != "hash" {
		t.Fatalf("local config changed on offline fallback: %+v", merged)
	}
	meta := merged["config_center"].(map[string]any)
	if meta["last_version"] != 3 || meta["last_sync_at"] != "2026-12-29T10:00:00Z" {
		t.Fatalf("last good sync metadata lost: %+v", meta)
	}
	if s, _ := meta["last_error"].(string); !strings.Contains(s, "连不上配置中心") {
		t.Fatalf("last_error not recorded: %+v", meta)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "last_error") {
		t.Fatalf("startup failure was not persisted:\n%s", data)
	}

	// Already synced: an invalid remote config also falls back to the last
	// good local config instead of blocking startup.
	badCenter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 4,
			"config":  map[string]any{"bogus_top": 1},
		})
	}))
	defer badCenter.Close()
	raw["config_center"] = map[string]any{"url": badCenter.URL, "last_version": 3, "last_sync_at": "2026-12-29T10:00:00Z"}
	merged, err = pullConfigCenterAtStartup(raw, badCenter.URL, cfgPath)
	if err != nil {
		t.Fatalf("invalid remote config should fall back after first sync: %v", err)
	}
	meta = merged["config_center"].(map[string]any)
	if meta["last_version"] != 3 {
		t.Fatalf("failed sync advanced last_version: %+v", meta)
	}
	if s, _ := meta["last_error"].(string); s == "" {
		t.Fatalf("invalid remote config did not record last_error: %+v", meta)
	}

	// Never synced (no last_version): an unreachable center still refuses startup.
	freshPath := filepath.Join(model.DataDir, "config", "fresh.yaml")
	if err := os.WriteFile(freshPath, []byte("port: 20000\npassword: hash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000, "password": "hash"}, "http://127.0.0.1:1", freshPath); err == nil {
		t.Fatal("expected error for never-synced instance with unreachable config center")
	}
}

func TestPullConfigCenterAtStartup_URLFromRawConfig(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 2,
			"config": map[string]any{
				"tts": map[string]any{"engine": "openai"},
				"markets": map[string]any{"mcp": map[string]any{"sources": []any{
					map[string]any{"id": "fleet", "type": "mcp-registry", "url": "http://fleet/mcp"},
				}}},
			},
		})
	}))
	defer center.Close()

	// The merge runs against the file on disk, so the local market source must
	// live there (that is what "local hand-added" means at startup).
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(
		"port: 20000\nmarkets:\n  mcp:\n    sources:\n      - id: local\n        url: http://local/mcp\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	// No CLI url: the center URL comes from raw config's config_center block.
	raw := map[string]any{
		"port": 20000,
		"config_center": map[string]any{
			"url": center.URL,
		},
	}
	merged, err := pullConfigCenterAtStartup(raw, "", cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	markets, _ := merged["markets"].(map[string]any)
	mcp, _ := markets["mcp"].(map[string]any)
	sources, _ := mcp["sources"].([]any)
	if len(sources) != 2 {
		t.Fatalf("local market source should be kept alongside remote: %+v", sources)
	}
	meta := merged["config_center"].(map[string]any)
	if meta["url"] != center.URL || meta["last_version"] != 2 {
		t.Fatalf("meta = %+v", meta)
	}

	// No url anywhere → returns raw unchanged, no error.
	if out, err := pullConfigCenterAtStartup(map[string]any{"port": 1}, "", cfgPath); err != nil || out["port"] != 1 {
		t.Fatalf("no-url pull = %+v, %v", out, err)
	}
}

func TestPullConfigCenterAtStartup_ValidationFailures(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })

	cases := []struct {
		name   string
		config map[string]any
	}{
		{"unknown key", map[string]any{"not_a_key": 1}},
		{"invalid enterprise", map[string]any{"auth": map[string]any{"enterprise": map[string]any{
			"enabled": true, "kind": "oidc",
		}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model.DataDir = t.TempDir()
			cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
			center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"version": 2, "config": tc.config})
			}))
			defer center.Close()

			// First sync: invalid config must block startup.
			if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000}, center.URL, cfgPath); err == nil {
				t.Fatal("invalid remote config accepted")
			}
		})
	}
}

func TestPullConfigCenterAtStartup_FallbackRecordsErrorOnce(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed a previously synced config with no url/last_error yet.
	if err := os.WriteFile(cfgPath, []byte("port: 20000\nconfig_center:\n  last_version: 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{"port": 20000, "config_center": map[string]any{"last_version": 3}}

	out, err := pullConfigCenterAtStartup(raw, "http://127.0.0.1:1", cfgPath)
	if err != nil {
		t.Fatalf("previously synced instance should start offline: %v", err)
	}
	meta := out["config_center"].(map[string]any)
	if meta["last_error"] == "" {
		t.Fatal("last_error not recorded")
	}
	// A second identical failure must be a no-op (same url, same error).
	out2, err := pullConfigCenterAtStartup(out, "http://127.0.0.1:1", cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	meta2 := out2["config_center"].(map[string]any)
	if meta2["last_error"] != meta["last_error"] {
		t.Fatalf("last_error changed on repeat: %v vs %v", meta2["last_error"], meta["last_error"])
	}
}

func TestIntValue_TypeBranches(t *testing.T) {
	if intValue(int(5)) != 5 || intValue(int64(6)) != 6 || intValue(float64(7)) != 7 {
		t.Fatal("intValue numeric branches wrong")
	}
	if intValue("nope") != 0 || intValue(nil) != 0 {
		t.Fatal("intValue default branch wrong")
	}
}

func TestPreviouslySynced(t *testing.T) {
	if previouslySynced(nil) {
		t.Fatal("nil raw should not be previously synced")
	}
	if previouslySynced(map[string]any{"port": 1}) {
		t.Fatal("no config_center block should not be previously synced")
	}
	if previouslySynced(map[string]any{"config_center": map[string]any{"last_version": 0}}) {
		t.Fatal("last_version 0 should not be previously synced")
	}
	if !previouslySynced(map[string]any{"config_center": map[string]any{"last_version": 3}}) {
		t.Fatal("last_version > 0 should be previously synced")
	}
}

// A remote config that parses as a model.Config but breaks a value rule the
// settings endpoint enforces (an unknown language) must be rejected by the
// startup path too.
func TestPullConfigCenterAtStartup_RejectsValueRuleViolation(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")

	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": 2,
			"config":  map[string]any{"language": "xx"},
		})
	}))
	defer center.Close()

	if _, err := pullConfigCenterAtStartup(map[string]any{"port": 20000}, center.URL, cfgPath); err == nil {
		t.Fatal("value-rule violation accepted at startup")
	}
}

// Recording a startup sync failure on a config file that has no config_center
// block yet must create the block rather than panic on a nil map.
func TestPullConfigCenterAtStartup_RecordsErrorWithoutMetaBlock(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("port: 20000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{"port": 20000, "config_center": map[string]any{"last_version": 3}}

	out, err := pullConfigCenterAtStartup(raw, "http://127.0.0.1:1", cfgPath)
	if err != nil {
		t.Fatalf("previously synced instance should start offline: %v", err)
	}
	meta, ok := out["config_center"].(map[string]any)
	if !ok || meta["last_error"] == nil {
		t.Fatalf("last_error not recorded into a fresh config_center block: %+v", out)
	}
}

// When the config file cannot be rewritten, the startup failure recording is
// best-effort: startup continues with the caller's fallback view.
func TestPullConfigCenterAtStartup_FailureRecordingIsBestEffort(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = t.TempDir()
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	// A directory at the config path makes UpdateAt's read fail.
	if err := os.MkdirAll(cfgPath, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{"port": 20000, "config_center": map[string]any{"last_version": 3}}

	out, err := pullConfigCenterAtStartup(raw, "http://127.0.0.1:1", cfgPath)
	if err != nil {
		t.Fatalf("startup should continue with the fallback view: %v", err)
	}
	if out["port"] != 20000 {
		t.Fatalf("fallback view lost: %+v", out)
	}
}
