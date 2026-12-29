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

	"clawbench/internal/cfgwrite"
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
	lastVersion := model.ConfigInstance.ConfigCenter.LastVersion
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
	if boot.Version == lastVersion {
		writeJSON(w, http.StatusOK, map[string]any{"changed": false, "version": boot.Version})
		return
	}
	configMutex.Lock()
	defer configMutex.Unlock()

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
	restoreUserConfigBaselineLocked()
	patch := configcenter.StripProtected(boot.Config)
	// Also persist sync metadata in the same atomic write.
	meta := configCenterMeta(centerURL, boot.Version, "")
	patch["config_center"] = meta

	snapshot := model.ConfigInstance
	if err := applyConfigCenterPatch(patch); err != nil {
		model.ConfigInstance = snapshot
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_config", "message": err.Error()})
		return
	}
	if err := writeConfigYAML(patch); err != nil {
		model.ConfigInstance = snapshot
		model.PublishMCPSnapshot(model.ConfigInstance.MCP)
		model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
		applyHotReloadGlobals()
		slog.Error("config center: failed to write config.yaml", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "write_failed", "message": err.Error()})
		return
	}
	// The user override is in memory only; a new sync replaces the base config,
	// so the old baseline is no longer meaningful.
	userConfigApplied = false
	userConfigBaseline = nil
	model.ConfigInstance.ConfigCenter.URL = centerURL
	model.ConfigInstance.ConfigCenter.LastVersion = boot.Version
	model.ConfigInstance.ConfigCenter.LastSyncAt = meta["last_sync_at"].(string)
	model.ConfigInstance.ConfigCenter.LastError = ""
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
	applyHotReloadGlobals()
	writeJSON(w, http.StatusOK, map[string]any{
		"changed":      true,
		"version":      boot.Version,
		"last_sync_at": model.ConfigInstance.ConfigCenter.LastSyncAt,
	})
}

func configCenterMeta(centerURL string, version int, lastError string) map[string]any {
	meta := map[string]any{
		"url":          centerURL,
		"last_sync_at": time.Now().Format(time.RFC3339),
		"last_version": version,
	}
	if lastError != "" {
		meta["last_error"] = lastError
	}
	return meta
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

// applyConfigCenterPatch applies the remote patch to the in-memory config. It
// reuses applyConfigPatch for every section that already has a hot-reload path
// and handles auth/markets here (those are not writable through /api/config).
func applyConfigCenterPatch(patch map[string]any) error {
	applyConfigPatch(patch)
	if authPatch, ok := patch["auth"].(map[string]any); ok {
		next := model.AuthConfig{Enterprise: model.ConfigInstance.Auth.Enterprise}
		data, err := yaml.Marshal(authPatch)
		if err != nil {
			return err
		}
		if err := yaml.Unmarshal(data, &next); err != nil {
			return err
		}
		ent := next.Enterprise
		ent.ApplyEnterpriseDefaults()
		if err := ent.Validate(); err != nil {
			return err
		}
		if ent.Enabled && !model.LocalPasswordConfigured() {
			return errors.New("开启企业登录前必须先设置本地密码")
		}
		model.ConfigInstance.Auth.Enterprise = ent
	}
	if marketsPatch, ok := patch["markets"].(map[string]any); ok {
		next := model.ConfigInstance.Markets
		data, err := yaml.Marshal(marketsPatch)
		if err != nil {
			return err
		}
		if err := yaml.Unmarshal(data, &next); err != nil {
			return err
		}
		model.ConfigInstance.Markets = next
	}
	return nil
}

// userConfigBaseline is the config before the current user's in-memory
// override was applied. Switching users restores it first so one person's
// override never leaks into the next login (a user with no override must see
// the enterprise defaults, not the previous user's changes).
var (
	userConfigBaseline *model.Config
	userConfigApplied  bool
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
	model.ConfigInstance = *userConfigBaseline
	model.ConfigInstance.Auth.Enterprise.Identity = identity
	model.ConfigInstance.Meeting.AttendeeName = attendee
	model.ConfigInstance.ConfigCenter = cc
	userConfigApplied = false
	return true
}

// fetchUserConfigAfterLogin pulls this identity's override config and applies
// it in memory only (never persisted, so the next user on this instance does
// not inherit it). Failures are logged and never block sign-in.
func fetchUserConfigAfterLogin(identityKey string) {
	configMutex.RLock()
	centerURL := strings.TrimSpace(model.ConfigInstance.ConfigCenter.URL)
	configMutex.RUnlock()
	if centerURL == "" || identityKey == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cfg, err := configcenter.FetchUserConfig(ctx, centerURL, identityKey, 3*time.Second)
	if err != nil {
		slog.Warn("config center: fetch user config failed", "identity", identityKey, "err", err)
		// A failed fetch must not leave the previous user's override active.
		configMutex.Lock()
		restored := restoreUserConfigBaselineLocked()
		configMutex.Unlock()
		if restored {
			model.PublishMCPSnapshot(model.ConfigInstance.MCP)
			model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
			applyHotReloadGlobals()
		}
		return
	}
	patch := configcenter.StripProtected(cfg)
	configMutex.Lock()
	defer configMutex.Unlock()
	restored := restoreUserConfigBaselineLocked()
	if len(cfg) == 0 {
		if restored {
			model.PublishMCPSnapshot(model.ConfigInstance.MCP)
			model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
			applyHotReloadGlobals()
		}
		return
	}
	base := snapshotConfigLocked()
	if err := applyConfigCenterPatch(patch); err != nil {
		slog.Warn("config center: apply user config failed", "identity", identityKey, "err", err)
		if restored {
			model.PublishMCPSnapshot(model.ConfigInstance.MCP)
			model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
			applyHotReloadGlobals()
		}
		return
	}
	if base != nil {
		userConfigBaseline = base
		userConfigApplied = true
	}
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
	applyHotReloadGlobals()
}

var _ = cfgwrite.Patch
