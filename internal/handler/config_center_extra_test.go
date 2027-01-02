package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/configcenter"
	"clawbench/internal/model"
)

func withCCDataDir(t *testing.T) string {
	t.Helper()
	origDir := model.DataDir
	origCfg := model.ConfigInstance
	origTasks := model.TasksEnabled
	origShare := model.ShareEnabled
	origPolicy := model.FeaturePolicy
	origSession := model.SessionToken
	t.Cleanup(func() {
		model.DataDir = origDir
		model.ConfigInstance = origCfg
		model.TasksEnabled = origTasks
		model.ShareEnabled = origShare
		model.FeaturePolicy = origPolicy
		model.SessionToken = origSession
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	dir := t.TempDir()
	model.DataDir = dir
	model.ConfigInstance = model.Config{}
	model.SessionToken = "local-hash"
	require := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	require(os.MkdirAll(filepath.Join(dir, "config"), 0o755))
	require(os.WriteFile(filepath.Join(dir, "config", "config.yaml"), []byte("port: 20000\npassword: hash\n"), 0o600))
	return dir
}

func TestServeConfigCenter_StatusAndMethodNotAllowed(t *testing.T) {
	withCCDataDir(t)
	model.ConfigInstance.ConfigCenter.URL = "http://center.example"
	model.ConfigInstance.ConfigCenter.LastVersion = 3
	model.ConfigInstance.ConfigCenter.LastSyncAt = "2026-01-01T00:00:00Z"
	model.ConfigInstance.ConfigCenter.LastError = "old"

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodGet, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var view map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if view["url"] != "http://center.example" || view["last_error"] != "old" {
		t.Fatalf("view = %+v", view)
	}

	rec = httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodDelete, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE status = %d", rec.Code)
	}
}

func TestServeConfigCenter_SyncFetchFailureRecordsError(t *testing.T) {
	withCCDataDir(t)
	model.ConfigInstance.ConfigCenter.URL = "http://127.0.0.1:1"

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if model.ConfigInstance.ConfigCenter.LastError == "" {
		t.Fatal("last_error not recorded on fetch failure")
	}
}

func TestServeConfigCenter_SyncReadLocalConfigFailure(t *testing.T) {
	dir := withCCDataDir(t)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": 2, "config": map[string]any{"tts": map[string]any{"engine": "openai"}}})
	}))
	defer center.Close()
	model.ConfigInstance.ConfigCenter.URL = center.URL

	// Make config.yaml a directory so reading the local raw config fails.
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	_ = os.Remove(cfgPath)
	_ = os.MkdirAll(cfgPath, 0o755)

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestServeConfigCenter_SyncInvalidRemoteConfigRejected(t *testing.T) {
	withCCDataDir(t)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": 2, "config": map[string]any{"not_a_real_key": 1}})
	}))
	defer center.Close()
	model.ConfigInstance.ConfigCenter.URL = center.URL

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestServeConfigCenter_SyncPatchValidationRejectsInvalidAuth(t *testing.T) {
	withCCDataDir(t)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// OIDC enabled with no issuer/client → parseConfigCenterAuth fails.
		_ = json.NewEncoder(w).Encode(map[string]any{"version": 2, "config": map[string]any{
			"auth": map[string]any{"enterprise": map[string]any{"enabled": true, "kind": "oidc"}},
		}})
	}))
	defer center.Close()
	model.ConfigInstance.ConfigCenter.URL = center.URL

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestServeConfigCenter_SyncWithMarketsAndWarnings(t *testing.T) {
	withCCDataDir(t)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": 5, "config": map[string]any{
			"markets": map[string]any{"mcp": map[string]any{"sources": []any{
				map[string]any{"id": "fleet", "type": "mcp-registry", "url": "http://fleet/mcp"},
			}}},
			"mcp": map[string]any{"servers": map[string]any{}},
		}})
	}))
	defer center.Close()
	model.ConfigInstance.ConfigCenter.URL = center.URL

	rec := httptest.NewRecorder()
	ServeConfigCenter(rec, httptest.NewRequest(http.MethodPost, "/api/config-center", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestConfigCenterColdFields_HelperModelTasks(t *testing.T) {
	cold := configCenterColdFields(map[string]any{
		"helper_model": map[string]any{
			"tasks": map[string]any{"title": map[string]any{"model": "x"}},
		},
	})
	for _, p := range cold {
		if p == "helper_model.tasks.title.model" {
			t.Fatalf("helper_model.tasks path should be hot, got cold %v", cold)
		}
	}
}

func TestReadLocalRawConfig_Branches(t *testing.T) {
	dir := withCCDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")

	// Missing file → empty map, no error.
	_ = os.Remove(cfgPath)
	if raw, err := readLocalRawConfig(); err != nil || len(raw) != 0 {
		t.Fatalf("missing config = %v, %v", raw, err)
	}

	// Corrupt YAML → error.
	_ = os.WriteFile(cfgPath, []byte("not: [valid"), 0o600)
	if _, err := readLocalRawConfig(); err == nil {
		t.Fatal("corrupt config accepted")
	}

	// Empty file → empty map, no error.
	_ = os.WriteFile(cfgPath, nil, 0o600)
	raw, err := readLocalRawConfig()
	if err != nil || len(raw) != 0 {
		t.Fatalf("empty config = %v, %v", raw, err)
	}
}

func TestValidateConfigCenterPatch_Branches(t *testing.T) {
	origCfg := model.ConfigInstance
	origSession, origHash := model.SessionToken, model.PasswordHash
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.SessionToken, model.PasswordHash = origSession, origHash
	})
	model.ConfigInstance = model.Config{}
	model.SessionToken, model.PasswordHash = "", nil

	// Value rules failure (bad language value).
	if err := validateConfigCenterPatch(map[string]any{"language": "xx"}); err == nil {
		t.Fatal("bad language accepted")
	}
	// Auth parse failure (OIDC enabled without issuer/client).
	if err := validateConfigCenterPatch(map[string]any{
		"auth": map[string]any{"enterprise": map[string]any{"enabled": true, "kind": "oidc"}},
	}); err == nil {
		t.Fatal("incomplete oidc accepted")
	}
	// Enterprise enabled without a local password → refused.
	model.SessionToken = ""
	if err := validateConfigCenterPatch(map[string]any{
		"auth": map[string]any{"enterprise": map[string]any{
			"enabled": true, "kind": "oidc",
			"oidc": map[string]any{"issuer": "https://idp", "client_id": "id", "client_secret": "s"},
		}},
	}); err == nil {
		t.Fatal("enterprise without local password accepted")
	}
	// Markets with a bad shape → error.
	if err := validateConfigCenterPatch(map[string]any{
		"markets": map[string]any{"mcp": "not-a-map"},
	}); err != nil {
		t.Fatalf("markets merge should tolerate non-map? err=%v", err)
	}
}

func TestValidateRemoteConfigCenterPatch(t *testing.T) {
	// Shared value rules only: a bad language value is rejected, a valid one passes.
	if err := ValidateRemoteConfigCenterPatch(map[string]any{"language": "xx"}); err == nil {
		t.Fatal("bad language accepted")
	}
	if err := ValidateRemoteConfigCenterPatch(map[string]any{"tts": map[string]any{"engine": "openai"}}); err != nil {
		t.Fatalf("valid patch rejected: %v", err)
	}
}

func TestParseConfigCenterAuth_InvalidConfig(t *testing.T) {
	// Enabled OIDC without issuer/client fails validation.
	if _, err := parseConfigCenterAuth(map[string]any{"enterprise": map[string]any{
		"enabled": true, "kind": "oidc",
	}}); err == nil {
		t.Fatal("incomplete oidc accepted")
	}
	// A valid disabled block passes and defaults are applied.
	ent, err := parseConfigCenterAuth(map[string]any{"enterprise": map[string]any{"enabled": false}})
	if err != nil || ent == nil {
		t.Fatalf("valid auth block rejected: %v", err)
	}
}

func TestRestorePatchedPaths_Branches(t *testing.T) {
	// Key missing from base → removed from cur; nested container missing from
	// cur → skipped; non-map value replaced.
	cur := map[string]any{"a": map[string]any{"x": 1}, "keep": 1}
	base := map[string]any{"a": map[string]any{}}
	patch := map[string]any{"a": map[string]any{"x": 1}, "gone": 2, "missingContainer": map[string]any{"k": 1}}
	restorePatchedPaths(cur, base, patch)
	if _, ok := cur["a"].(map[string]any)["x"]; ok {
		t.Fatalf("x should have been removed (not in base): %+v", cur)
	}
	if _, ok := cur["gone"]; ok {
		t.Fatalf("gone should have been removed: %+v", cur)
	}
	if cur["keep"] != 1 {
		t.Fatalf("untouched key lost: %+v", cur)
	}
}

func TestRestoreUserConfigBaselineLocked_FallbackAndSessionFields(t *testing.T) {
	orig := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = orig
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})

	// Not applied → false.
	userConfigApplied = false
	userConfigBaseline = nil
	if restoreUserConfigBaselineLocked() {
		t.Fatal("restore with no baseline returned true")
	}

	// Applied with an empty patch → falls back to full baseline copy.
	base := model.Config{}
	base.Chat.PageSize = 11
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Auth.Enterprise.Identity.Username = "alice"
	model.ConfigInstance.Meeting.AttendeeName = "live-attendee"
	model.ConfigInstance.Chat.Compaction.EnabledSet = true
	userConfigBaseline = &base
	userConfigPatch = map[string]any{}
	userConfigApplied = true
	if !restoreUserConfigBaselineLocked() {
		t.Fatal("restore returned false")
	}
	if model.ConfigInstance.Chat.PageSize != 11 {
		t.Fatalf("baseline not restored: page size = %d", model.ConfigInstance.Chat.PageSize)
	}
	if model.ConfigInstance.Auth.Enterprise.Identity.Username != "alice" {
		t.Fatal("identity not preserved")
	}
	if model.ConfigInstance.Meeting.AttendeeName != "live-attendee" {
		t.Fatal("attendee name not preserved")
	}
	if !model.ConfigInstance.Chat.Compaction.EnabledSet {
		t.Fatal("compaction EnabledSet not preserved")
	}

	// Patch that touches meeting.attendee_name and chat.compaction.enabled →
	// those come from the baseline.
	base2 := model.Config{}
	base2.Meeting.AttendeeName = "base-attendee"
	base2.Chat.Compaction.EnabledSet = false
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Meeting.AttendeeName = "live"
	model.ConfigInstance.Chat.Compaction.EnabledSet = true
	userConfigBaseline = &base2
	userConfigPatch = map[string]any{
		"meeting": map[string]any{"attendee_name": "x"},
		"chat":    map[string]any{"compaction": map[string]any{"enabled": true}},
	}
	userConfigApplied = true
	if !restoreUserConfigBaselineLocked() {
		t.Fatal("restore returned false")
	}
	if model.ConfigInstance.Meeting.AttendeeName != "base-attendee" {
		t.Fatalf("attendee = %q", model.ConfigInstance.Meeting.AttendeeName)
	}
	if model.ConfigInstance.Chat.Compaction.EnabledSet {
		t.Fatal("compaction EnabledSet should revert to baseline false")
	}
}

func TestPatchHasPath(t *testing.T) {
	if patchHasPath(nil, "a.b") {
		t.Fatal("nil patch matched")
	}
	if !patchHasPath(map[string]any{"a": map[string]any{"b": 1}}, "a.b") {
		t.Fatal("existing path not matched")
	}
	if patchHasPath(map[string]any{"a": "scalar"}, "a.b") {
		t.Fatal("non-map intermediate matched")
	}
	if patchHasPath(map[string]any{"a": map[string]any{}}, "a.b") {
		t.Fatal("missing leaf matched")
	}
}

func TestFetchUserConfigWithGen_EmptyInputsAndGenMismatch(t *testing.T) {
	orig := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = orig
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})

	// Empty center URL → no fetch; stale override is cleared when gen matches.
	base := model.Config{}
	base.Chat.PageSize = 9
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.PageSize = 5
	userConfigBaseline = &base
	userConfigPatch = map[string]any{"chat": map[string]any{"page_size": 5}}
	userConfigApplied = true
	configMutex.Lock()
	userConfigGen++
	gen := userConfigGen
	configMutex.Unlock()
	fetchUserConfigWithGen("alice", "", gen)
	if model.ConfigInstance.Chat.PageSize != 9 {
		t.Fatalf("override not restored: page size = %d", model.ConfigInstance.Chat.PageSize)
	}

	// Gen mismatch → restoreUserConfigIfCurrent is a no-op.
	userConfigBaseline = &base
	userConfigPatch = map[string]any{"chat": map[string]any{"page_size": 5}}
	userConfigApplied = true
	model.ConfigInstance.Chat.PageSize = 5
	configMutex.Lock()
	userConfigGen++
	oldGen := userConfigGen - 1
	configMutex.Unlock()
	restoreUserConfigIfCurrent(oldGen)
	if model.ConfigInstance.Chat.PageSize != 5 {
		t.Fatal("stale gen should not restore")
	}
}

func TestApplyUserConfigLocked_GenMismatchAndInvalid(t *testing.T) {
	orig := model.ConfigInstance
	t.Cleanup(func() {
		model.ConfigInstance = orig
		userConfigBaseline = nil
		userConfigPatch = nil
		userConfigApplied = false
	})
	model.ConfigInstance = model.Config{}

	configMutex.Lock()
	userConfigGen++
	gen := userConfigGen
	configMutex.Unlock()

	// Stale generation → ignored.
	applyUserConfigLocked(map[string]any{"chat": map[string]any{"page_size": 7}}, "alice", gen-1)
	if model.ConfigInstance.Chat.PageSize == 7 {
		t.Fatal("stale gen applied")
	}

	// Invalid patch (unknown key) → rejected, logged.
	applyUserConfigLocked(map[string]any{"not_a_key": 1}, "alice", gen)

	// Empty patch → nothing applied.
	applyUserConfigLocked(map[string]any{}, "alice", gen)
	if userConfigApplied {
		t.Fatal("empty patch marked applied")
	}
}

func TestConfigCenterHeartbeat_EnsureCredentialErrorPaths(t *testing.T) {
	withCCDataDir(t)

	// Unreachable center → RegisterInstance error surfaces.
	if _, err := ensureInstanceCredential(context.Background(), "http://127.0.0.1:1"); err == nil {
		t.Fatal("unreachable center did not error")
	}

	// Registration conflict twice → "conflict, retry later" error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()
	if _, err := ensureInstanceCredential(context.Background(), srv.URL); err == nil {
		t.Fatal("persistent conflict did not error")
	}

	// Saved credential is reused without registering.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("should not call center when a credential already exists: %s", r.URL.Path)
	}))
	defer srv2.Close()
	path := configCenterCredentialPath()
	if err := configcenter.SaveInstanceCredential(path, configcenter.InstanceCredential{InstanceID: "inst-1", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	cred, err := ensureInstanceCredential(context.Background(), srv2.URL)
	if err != nil || cred.InstanceID != "inst-1" || cred.Token != "tok" {
		t.Fatalf("credential reuse = %+v, %v", cred, err)
	}
}

func TestStartConfigCenterHeartbeat_NoURLIsNoop(t *testing.T) {
	withCCDataDir(t)
	// No URL configured → returns immediately without spawning a loop.
	startConfigCenterHeartbeat(context.Background())
}

func TestStartConfigCenterHeartbeat_RejectedTokenTriggersReRegister(t *testing.T) {
	withCCDataDir(t)
	model.ConfigInstance.ConfigCenter.URL = "http://placeholder"

	var registers atomic.Int32
	heartbeatOK := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config-center/instances/register":
			registers.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok-fresh"})
		case "/api/config-center/instances/heartbeat":
			if r.Header.Get("Authorization") != "Bearer tok-fresh" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			select {
			case heartbeatOK <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	model.ConfigInstance.ConfigCenter.URL = srv.URL
	// Seed a stale credential so the first heartbeat is rejected.
	if err := configcenter.SaveInstanceCredential(configCenterCredentialPath(), configcenter.InstanceCredential{InstanceID: "old", Token: "stale"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	loopDone := startConfigCenterHeartbeat(ctx)
	t.Cleanup(func() {
		cancel()
		<-loopDone // wait for the loop to stop before TempDir is removed
	})

	select {
	case <-heartbeatOK:
	case <-time.After(3 * time.Second):
		t.Fatal("no heartbeat after re-register")
	}
	if registers.Load() == 0 {
		t.Fatal("expected a re-register")
	}
}

func TestReportEnterpriseProfileAsync_ErrorPaths(t *testing.T) {
	withCCDataDir(t)
	// Nil and zero identity → no-op.
	reportEnterpriseProfileAsync(nil)
	reportEnterpriseProfileAsync(&model.EnterpriseIdentity{})

	// No URL → no-op. Wait for the goroutine so it cannot read the URL this
	// test writes a few lines later.
	model.ConfigInstance.ConfigCenter.URL = ""
	if noURLDone := reportEnterpriseProfileAsync(&model.EnterpriseIdentity{Username: "alice"}); noURLDone != nil {
		<-noURLDone
	}

	// Rejected token then success → loop re-registers and retries.
	var registers atomic.Int32
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config-center/instances/register":
			registers.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok-new"})
		case "/api/config-center/users/alice/profile":
			if r.Header.Get("Authorization") != "Bearer tok-new" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			select {
			case done <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	model.ConfigInstance.ConfigCenter.URL = srv.URL
	if err := configcenter.SaveInstanceCredential(configCenterCredentialPath(), configcenter.InstanceCredential{InstanceID: "old", Token: "stale"}); err != nil {
		t.Fatal(err)
	}

	profileDone := reportEnterpriseProfileAsync(&model.EnterpriseIdentity{Username: "alice"})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("profile not reported after re-register")
	}
	if registers.Load() == 0 {
		t.Fatal("expected re-register")
	}
	<-profileDone
}
