package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clawbench/internal/configcenter"
	"clawbench/internal/model"

	"gopkg.in/yaml.v3"
)

// ServeConfigCenter handles GET (status) and POST (manual sync) for the
// enterprise config center integration.
func ServeConfigCenter(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveConfigCenterStatus(w)
	case http.MethodPost:
		serveConfigCenterSync(w, r)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
	}
}

func configCenterStatusView() map[string]any {
	cc := model.ConfigInstance.ConfigCenter
	return map[string]any{
		"url":          cc.URL,
		"last_sync_at": cc.LastSyncAt,
		"last_version": cc.LastVersion,
		"last_error":   cc.LastError,
	}
}

func serveConfigCenterStatus(w http.ResponseWriter) {
	configMutex.RLock()
	view := configCenterStatusView()
	configMutex.RUnlock()
	writeJSON(w, http.StatusOK, view)
}

func serveConfigCenterSync(w http.ResponseWriter, r *http.Request) {
	configMutex.RLock()
	centerURL := strings.TrimSpace(model.ConfigInstance.ConfigCenter.URL)
	configMutex.RUnlock()
	if centerURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "not_configured", "message": "还没有配置企业配置中心地址"})
		return
	}
	boot, err := configcenter.FetchBootstrap(r.Context(), centerURL, configcenter.DefaultTimeout)
	if err != nil {
		recordConfigCenterError(centerURL, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "fetch_failed", "message": err.Error()})
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	// The version check happens under the lock: a concurrent sync may already
	// have applied this version between the fetch and taking the lock.
	if boot.Version == model.ConfigInstance.ConfigCenter.LastVersion {
		if model.ConfigInstance.ConfigCenter.LastError != "" {
			// A successful contact clears the old failure record.
			meta := configCenterMeta(centerURL, boot.Version, "")
			if werr := writeConfigYAML(map[string]any{"config_center": meta}); werr != nil {
				slog.Warn("config center: failed to clear last_error", "err", werr)
			} else {
				model.ConfigInstance.ConfigCenter.LastSyncAt = meta["last_sync_at"].(string)
				model.ConfigInstance.ConfigCenter.LastError = ""
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"changed": false, "version": boot.Version})
		return
	}

	// Validate the merged result against the current local file before writing.
	raw, err := readLocalRawConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "read_failed", "message": err.Error()})
		return
	}
	merged, _ := configcenter.Merge(raw, boot.Config)
	if err := configcenter.Validate(merged); err != nil {
		recordConfigCenterErrorLocked(centerURL, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_config", "message": err.Error()})
		return
	}
	patch := configcenter.StripProtected(boot.Config)
	// Also persist sync metadata in the same atomic write.
	meta := configCenterMeta(centerURL, boot.Version, "")
	patch["config_center"] = meta

	// Validate the patch (value rules + enterprise auth + markets) before
	// mutating anything, so a rejected remote config leaves both memory and
	// the user's active override untouched.
	if err := validateConfigCenterPatch(patch); err != nil {
		recordConfigCenterErrorLocked(centerURL, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_config", "message": err.Error()})
		return
	}
	restoreUserConfigBaselineLocked()

	snapshot := model.ConfigInstance
	snapshotTasks := model.TasksEnabled
	snapshotShare := model.ShareEnabled
	snapshotPolicy := model.FeaturePolicy
	rollback := func() {
		model.ConfigInstance = snapshot
		model.TasksEnabled = snapshotTasks
		model.ShareEnabled = snapshotShare
		model.FeaturePolicy = snapshotPolicy
		model.PublishMCPSnapshot(model.ConfigInstance.MCP)
		model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
		applyHotReloadGlobals()
	}
	if err := applyConfigCenterPatch(patch); err != nil {
		rollback()
		recordConfigCenterErrorLocked(centerURL, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_config", "message": err.Error()})
		return
	}
	// Complete the write the same way the settings PATCH does: fields the
	// apply step generated/merged in memory (WebDAV password, usage-meter
	// state, project-scoped skill repos, merged market sources) must land in
	// the same atomic write or they silently vanish on restart.
	writePatch := buildConfigCenterWritePatch(patch)
	if err := writeConfigYAML(writePatch); err != nil {
		rollback()
		slog.Error("config center: failed to write config.yaml", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "write_failed", "message": err.Error()})
		return
	}
	// The user override is in memory only; a new sync replaces the base config,
	// so the old baseline is no longer meaningful.
	userConfigApplied = false
	userConfigBaseline = nil
	userConfigPatch = nil
	model.ConfigInstance.ConfigCenter.URL = centerURL
	model.ConfigInstance.ConfigCenter.LastVersion = boot.Version
	model.ConfigInstance.ConfigCenter.LastSyncAt = meta["last_sync_at"].(string)
	model.ConfigInstance.ConfigCenter.LastError = ""
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
	applyHotReloadGlobals()
	writeJSON(w, http.StatusOK, map[string]any{
		"changed":          true,
		"version":          boot.Version,
		"last_sync_at":     model.ConfigInstance.ConfigCenter.LastSyncAt,
		"restart_required": true,
	})
}

func configCenterMeta(centerURL string, version int, lastError string) map[string]any {
	return map[string]any{
		"url":          centerURL,
		"last_sync_at": time.Now().Format(time.RFC3339),
		"last_version": version,
		"last_error":   lastError,
	}
}

func recordConfigCenterError(centerURL string, cause error) {
	configMutex.Lock()
	defer configMutex.Unlock()
	recordConfigCenterErrorLocked(centerURL, cause)
}

func recordConfigCenterErrorLocked(centerURL string, cause error) {
	meta := map[string]any{
		"url":          centerURL,
		"last_sync_at": model.ConfigInstance.ConfigCenter.LastSyncAt,
		"last_version": model.ConfigInstance.ConfigCenter.LastVersion,
		"last_error":   cause.Error(),
	}
	model.ConfigInstance.ConfigCenter.LastError = cause.Error()
	_ = writeConfigYAML(map[string]any{"config_center": meta})
}

func readLocalRawConfig() (map[string]any, error) {
	path := filepath.Join(model.DataDir, "config", "config.yaml")
	raw := map[string]any{}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return raw, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return raw, nil
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// buildConfigCenterWritePatch mirrors the completion the settings PATCH does
// before writing config.yaml.
func buildConfigCenterWritePatch(patch map[string]any) map[string]any {
	writePatch := patch
	if _, ok := patch["usage_meter"].(map[string]any); ok {
		writePatch = mergeUsageMeterStateIntoPatch(writePatch)
	}
	writePatch = mergeGeneratedWebDAVPasswordIntoPatch(writePatch)
	writePatch = mergeWebDAVAutoFlagIntoPatch(writePatch)
	writePatch = mergeSkillReposIntoPatch(writePatch)
	if _, ok := patch["markets"].(map[string]any); ok {
		if data, err := yaml.Marshal(model.ConfigInstance.Markets); err == nil {
			var markets map[string]any
			if err := yaml.Unmarshal(data, &markets); err == nil {
				out := make(map[string]any, len(writePatch)+1)
				for k, v := range writePatch {
					out[k] = v
				}
				out["markets"] = markets
				writePatch = out
			}
		}
	}
	return writePatch
}

// validateConfigCenterPatch runs the settings value rules and parses the
// auth/markets blocks before anything is mutated.
func validateConfigCenterPatch(patch map[string]any) error {
	if err := validatePatchValues(patch); err != nil {
		return err
	}
	if authPatch, ok := patch["auth"].(map[string]any); ok {
		if _, err := parseConfigCenterAuth(authPatch); err != nil {
			return err
		}
	}
	if marketsPatch, ok := patch["markets"].(map[string]any); ok {
		if _, err := parseConfigCenterMarkets(marketsPatch); err != nil {
			return err
		}
	}
	return nil
}

func parseConfigCenterAuth(authPatch map[string]any) (*model.EnterpriseAuthConfig, error) {
	next := model.AuthConfig{Enterprise: model.ConfigInstance.Auth.Enterprise}
	data, err := yaml.Marshal(authPatch)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, &next); err != nil {
		return nil, err
	}
	ent := next.Enterprise
	ent.ApplyEnterpriseDefaults()
	if err := ent.Validate(); err != nil {
		return nil, err
	}
	if ent.Enabled && !model.LocalPasswordConfigured() {
		return nil, errors.New("开启企业登录前必须先设置本地密码")
	}
	return &ent, nil
}

func parseConfigCenterMarkets(marketsPatch map[string]any) (*model.MarketsConfig, error) {
	next := model.ConfigInstance.Markets
	data, err := yaml.Marshal(marketsPatch)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, &next); err != nil {
		return nil, err
	}
	// The enterprise sources are authoritative for the ids/urls they define,
	// but the instance's own hand-added sources must survive a sync (E2).
	if kindPatch, ok := marketsPatch["mcp"].(map[string]any); ok {
		next.MCP = mergeMarketKindSources(next.MCP, model.ConfigInstance.Markets.MCP, kindPatch)
	}
	if kindPatch, ok := marketsPatch["skills"].(map[string]any); ok {
		next.Skills = mergeMarketKindSources(next.Skills, model.ConfigInstance.Markets.Skills, kindPatch)
	}
	if kindPatch, ok := marketsPatch["apps"].(map[string]any); ok {
		next.Apps = mergeMarketKindSources(next.Apps, model.ConfigInstance.Markets.Apps, kindPatch)
	}
	return &next, nil
}

func mergeMarketKindSources(remote, local model.MarketKindConfig, kindPatch map[string]any) model.MarketKindConfig {
	if _, hasSources := kindPatch["sources"]; hasSources {
		remote.Sources = mergeMarketSources(remote.Sources, local.Sources)
	}
	return remote
}

func mergeMarketSources(remote, local []model.MarketSource) []model.MarketSource {
	ids := make(map[string]bool, len(remote))
	urls := make(map[string]bool, len(remote))
	for _, s := range remote {
		if s.ID != "" {
			ids[s.ID] = true
		}
		if s.URL != "" {
			urls[s.URL] = true
		}
	}
	out := append([]model.MarketSource(nil), remote...)
	for _, s := range local {
		if (s.ID != "" && ids[s.ID]) || (s.URL != "" && urls[s.URL]) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// applyConfigCenterPatch applies the remote patch to the in-memory config. It
// reuses applyConfigPatch for every section that already has a hot-reload path
// and handles auth/markets here (those are not writable through /api/config).
func applyConfigCenterPatch(patch map[string]any) error {
	var ent *model.EnterpriseAuthConfig
	if authPatch, ok := patch["auth"].(map[string]any); ok {
		parsed, err := parseConfigCenterAuth(authPatch)
		if err != nil {
			return err
		}
		ent = parsed
	}
	var markets *model.MarketsConfig
	if marketsPatch, ok := patch["markets"].(map[string]any); ok {
		parsed, err := parseConfigCenterMarkets(marketsPatch)
		if err != nil {
			return err
		}
		markets = parsed
	}
	applyConfigPatch(patch)
	if ent != nil {
		model.ConfigInstance.Auth.Enterprise = *ent
	}
	if markets != nil {
		model.ConfigInstance.Markets = *markets
	}
	return nil
}

// userConfigBaseline is the config before the current user's in-memory
// override was applied. Switching users restores it first so one person's
// override never leaks into the next login (a user with no override must see
// the enterprise defaults, not the previous user's changes).
// userConfigPatch remembers which paths the override touched so a restore only
// reverts those, not local settings saved after login.
var (
	userConfigBaseline *model.Config
	userConfigPatch    map[string]any
	userConfigApplied  bool
	userConfigGen      uint64
)

func snapshotConfigLocked() *model.Config {
	data, err := yaml.Marshal(&model.ConfigInstance)
	if err != nil {
		return nil
	}
	var out model.Config
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil
	}
	return &out
}

func configMapOf(cfg *model.Config) map[string]any {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil
	}
	return out
}

func configFromMap(m map[string]any) (model.Config, bool) {
	data, err := yaml.Marshal(m)
	if err != nil {
		return model.Config{}, false
	}
	var out model.Config
	if err := yaml.Unmarshal(data, &out); err != nil {
		return model.Config{}, false
	}
	return out, true
}

// restorePatchedPaths copies base values back for the leaf paths present in
// patch. Keys the override never touched keep their current (possibly
// locally edited) values.
func restorePatchedPaths(cur, base, patch map[string]any) {
	for k, pv := range patch {
		if pm, ok := pv.(map[string]any); ok {
			cm, ok := cur[k].(map[string]any)
			if !ok {
				continue
			}
			bm, _ := base[k].(map[string]any)
			if bm == nil {
				bm = map[string]any{}
			}
			restorePatchedPaths(cm, bm, pm)
			continue
		}
		if bv, exists := base[k]; exists {
			cur[k] = bv
		} else {
			delete(cur, k)
		}
	}
}

// restoreUserConfigBaselineLocked reverts the in-memory override. Fields that
// belong to the current session rather than to the user's config (who just
// logged in, the deployment's attendee name, sync metadata) are kept as-is.
func restoreUserConfigBaselineLocked() bool {
	if !userConfigApplied || userConfigBaseline == nil {
		return false
	}
	identity := model.ConfigInstance.Auth.Enterprise.Identity
	attendee := model.ConfigInstance.Meeting.AttendeeName
	cc := model.ConfigInstance.ConfigCenter
	restored := false
	if len(userConfigPatch) > 0 {
		baseMap := configMapOf(userConfigBaseline)
		curMap := configMapOf(&model.ConfigInstance)
		if baseMap != nil && curMap != nil {
			restorePatchedPaths(curMap, baseMap, userConfigPatch)
			if next, ok := configFromMap(curMap); ok {
				model.ConfigInstance = next
				restored = true
			}
		}
	}
	if !restored {
		model.ConfigInstance = *userConfigBaseline
	}
	model.ConfigInstance.Auth.Enterprise.Identity = identity
	model.ConfigInstance.Meeting.AttendeeName = attendee
	model.ConfigInstance.ConfigCenter = cc
	userConfigApplied = false
	userConfigPatch = nil
	return true
}

func republishConfigLocked() {
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
	applyHotReloadGlobals()
}

// fetchUserConfigAfterLogin pulls this identity's override config and applies
// it in memory only (never persisted, so the next user on this instance does
// not inherit it). Failures are logged and never block sign-in.
func fetchUserConfigAfterLogin(identityKey string) {
	configMutex.Lock()
	userConfigGen++
	gen := userConfigGen
	centerURL := strings.TrimSpace(model.ConfigInstance.ConfigCenter.URL)
	configMutex.Unlock()
	fetchUserConfigWithGen(identityKey, centerURL, gen)
}

// fetchUserConfigAfterLoginAsync is the login-path wrapper: the generation is
// claimed synchronously (so two concurrent logins keep their order) and the
// network fetch runs in the background.
func fetchUserConfigAfterLoginAsync(identityKey string) {
	configMutex.Lock()
	userConfigGen++
	gen := userConfigGen
	centerURL := strings.TrimSpace(model.ConfigInstance.ConfigCenter.URL)
	configMutex.Unlock()
	go fetchUserConfigWithGen(identityKey, centerURL, gen)
}

func fetchUserConfigWithGen(identityKey, centerURL string, gen uint64) {
	if centerURL == "" || identityKey == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cfg, err := configcenter.FetchUserConfig(ctx, centerURL, identityKey, 3*time.Second)
	if err != nil {
		slog.Warn("config center: fetch user config failed", "identity", identityKey, "err", err)
		configMutex.Lock()
		defer configMutex.Unlock()
		if gen != userConfigGen {
			return // a newer login superseded this fetch
		}
		// A failed fetch must not leave the previous user's override active.
		if restoreUserConfigBaselineLocked() {
			republishConfigLocked()
		}
		return
	}
	patch := configcenter.StripProtected(cfg)
	configMutex.Lock()
	defer configMutex.Unlock()
	if gen != userConfigGen {
		return
	}
	restored := restoreUserConfigBaselineLocked()
	if len(patch) == 0 {
		if restored {
			republishConfigLocked()
		}
		return
	}
	base := snapshotConfigLocked()
	if err := applyConfigCenterPatch(patch); err != nil {
		slog.Warn("config center: apply user config failed", "identity", identityKey, "err", err)
		if restored {
			republishConfigLocked()
		}
		return
	}
	if base != nil {
		userConfigBaseline = base
		userConfigPatch = patch
		userConfigApplied = true
	}
	republishConfigLocked()
}
