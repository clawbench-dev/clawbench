package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"clawbench/internal/agentstore"
	"clawbench/internal/configcenter"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/plugins"

	"gopkg.in/yaml.v3"
)

// config_center 响应体里与其它端点共用的 JSON 键名。
const (
	jsonVersion    = "version"
	jsonLastSyncAt = "last_sync_at"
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
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{strReqError: "method_not_allowed"})
	}
}

func configCenterStatusView() map[string]any {
	cc := model.ConfigInstance.ConfigCenter
	return map[string]any{
		jsonURL:        cc.URL,
		jsonLastSyncAt: cc.LastSyncAt,
		"last_version": cc.LastVersion,
		jsonLastError:  cc.LastError,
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
		writeJSON(w, http.StatusBadRequest, map[string]any{strReqError: "not_configured", messageKey: T(r, "ConfigCenterNotConfigured")})
		return
	}
	boot, err := configcenter.FetchBootstrap(r.Context(), centerURL, configcenter.DefaultTimeout)
	if err != nil {
		recordConfigCenterError(centerURL, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{strReqError: "fetch_failed", messageKey: err.Error()})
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
				model.ConfigInstance.ConfigCenter.LastSyncAt, _ = meta[jsonLastSyncAt].(string)
				model.ConfigInstance.ConfigCenter.LastError = ""
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"changed": false, jsonVersion: boot.Version})
		return
	}

	// Validate the merged result against the current local file before writing.
	raw, err := readLocalRawConfig()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{strReqError: "read_failed", messageKey: err.Error()})
		return
	}
	merged, _ := configcenter.Merge(raw, boot.Config)
	if err := configcenter.Validate(merged); err != nil {
		recordConfigCenterErrorLocked(centerURL, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{strReqError: "invalid_config", messageKey: err.Error()})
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
		writeJSON(w, http.StatusBadRequest, map[string]any{strReqError: "invalid_config", messageKey: err.Error()})
		return
	}
	prevUserBaseline, prevUserPatch, prevUserApplied := userConfigBaseline, userConfigPatch, userConfigApplied
	snapshot := model.ConfigInstance
	snapshotTasks := model.TasksEnabled
	snapshotShare := model.ShareEnabled
	snapshotPolicy := model.FeaturePolicy
	rollback := func() {
		model.ConfigInstance = snapshot
		model.TasksEnabled = snapshotTasks
		model.ShareEnabled = snapshotShare
		model.FeaturePolicy = snapshotPolicy
		userConfigBaseline = prevUserBaseline
		userConfigPatch = prevUserPatch
		userConfigApplied = prevUserApplied
		model.PublishMCPSnapshot(model.ConfigInstance.MCP)
		model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
		applyHotReloadGlobals()
	}
	restoreUserConfigBaselineLocked()
	if err := applyConfigCenterPatch(patch); err != nil {
		rollback()
		recordConfigCenterErrorLocked(centerURL, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{strReqError: "invalid_config", messageKey: err.Error()})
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
		writeJSON(w, http.StatusInternalServerError, map[string]any{strReqError: "write_failed", messageKey: err.Error()})
		return
	}
	// Persisted config changed: run the same post-write side effects as the
	// settings PATCH (feature switches revoke/stop workers, timezone reschedule,
	// prune removed MCP servers).
	warnings := applyPluginDisableEffects(patch)
	warnings = append(warnings, applyUnclaimedConfigEffects(patch)...)
	if _, ok := patch["mcp"]; ok {
		if _, perr := agentstore.PruneMCPServers(model.MCPServerExists); perr != nil {
			warnings = append(warnings, perr.Error())
		}
	}
	for _, warning := range warnings {
		slog.Warn("config center: hot reload warning", "warning", warning)
	}
	coldFields := configCenterColdFields(patch)

	// The user override is in memory only; a new sync replaces the base config,
	// so the old baseline is no longer meaningful. If someone is logged in,
	// fetch their override again against the new base.
	userConfigApplied = false
	userConfigBaseline = nil
	userConfigPatch = nil
	model.ConfigInstance.ConfigCenter.URL = centerURL
	model.ConfigInstance.ConfigCenter.LastVersion = boot.Version
	model.ConfigInstance.ConfigCenter.LastSyncAt, _ = meta[jsonLastSyncAt].(string)
	model.ConfigInstance.ConfigCenter.LastError = ""
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
	applyHotReloadGlobals()
	identity := model.ConfigInstance.Auth.Enterprise.Identity
	startUserConfigFetchLocked(enterpriseIdentityKey(&identity), centerURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"changed":             true,
		jsonVersion:           boot.Version,
		jsonLastSyncAt:        model.ConfigInstance.ConfigCenter.LastSyncAt,
		"restart_required":    len(coldFields) > 0,
		"changed_cold_fields": coldFields,
		"warnings":            warnings,
	})
}

// configCenterColdFields lists the leaf paths in patch that still need a
// restart. Auth, markets and sync metadata are applied in memory here and
// count as hot; everything else follows the settings PATCH classification.
func configCenterColdFields(patch map[string]any) []string {
	cold := make([]string, 0)
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			if path == "auth" || path == "markets" || path == "config_center" {
				continue
			}
			if nested, ok := v.(map[string]any); ok {
				if path == "helper_model.tasks" {
					// Scene ids are dynamic; model/provider_id leaves are hot.
					continue
				}
				walk(path, nested)
				continue
			}
			if hotReloadFields[path] || plugins.IsFeatureSwitchPath(path) || isHelperModelTaskPath(path) {
				continue
			}
			cold = append(cold, path)
		}
	}
	walk("", patch)
	sort.Strings(cold)
	return cold
}

func configCenterMeta(centerURL string, version int, lastError string) map[string]any {
	return map[string]any{
		jsonURL:        centerURL,
		jsonLastSyncAt: time.Now().Format(time.RFC3339),
		"last_version": version,
		jsonLastError:  lastError,
	}
}

func recordConfigCenterError(centerURL string, cause error) {
	configMutex.Lock()
	defer configMutex.Unlock()
	recordConfigCenterErrorLocked(centerURL, cause)
}

func recordConfigCenterErrorLocked(centerURL string, cause error) {
	meta := map[string]any{
		jsonURL:        centerURL,
		jsonLastSyncAt: model.ConfigInstance.ConfigCenter.LastSyncAt,
		"last_version": model.ConfigInstance.ConfigCenter.LastVersion,
		jsonLastError:  cause.Error(),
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

// validateConfigCenterPatch runs the shared value rules and parses the
// auth/markets blocks before anything is mutated. Runtime paths additionally
// require a local password when enabling enterprise login.
func validateConfigCenterPatch(patch map[string]any) error {
	return validateConfigCenterPatchWithOptions(patch, true)
}

// ValidateRemoteConfigCenterPatch is the startup entry point: the shared value
// rules only. Auth/markets structure and enterprise-login semantics are
// validated on the merged config (so a partial remote block can rely on local
// values), and a fresh install's auto-password is not required yet.
func ValidateRemoteConfigCenterPatch(patch map[string]any) error {
	return validatePatchValuesMode(patch, true)
}

func validateConfigCenterPatchWithOptions(patch map[string]any, checkPassword bool) error {
	if err := validatePatchValuesMode(patch, true); err != nil {
		return err
	}
	if authPatch, ok := patch["auth"].(map[string]any); ok {
		ent, err := parseConfigCenterAuth(authPatch)
		if err != nil {
			return err
		}
		if checkPassword && ent.Enabled && !model.LocalPasswordConfigured() {
			return errors.New(i18n.BackgroundText("ConfigCenterLocalPasswordRequired"))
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
	return &ent, nil
}

func parseConfigCenterMarkets(marketsPatch map[string]any) (*model.MarketsConfig, error) {
	base := map[string]any{}
	if data, err := yaml.Marshal(model.ConfigInstance.Markets); err == nil {
		_ = yaml.Unmarshal(data, &base)
	}
	merged := configcenter.MergeMarkets(base, marketsPatch)
	data, err := yaml.Marshal(merged)
	if err != nil {
		return nil, err
	}
	var next model.MarketsConfig
	if err := yaml.Unmarshal(data, &next); err != nil {
		return nil, err
	}
	return &next, nil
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
	data, err := yaml.Marshal(&model.ConfigInstance) //nolint:gosec // G117: in-memory config snapshot, never logged or sent out
	if err != nil {
		return nil
	}
	var out model.Config
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil
	}
	// EnabledSet is yaml:"-" runtime state; keep it in the snapshot so
	// restoring does not turn an explicit compaction-off into "not configured".
	out.Chat.Compaction.EnabledSet = model.ConfigInstance.Chat.Compaction.EnabledSet
	return &out
}

func configMapOf(cfg *model.Config) map[string]any {
	data, err := yaml.Marshal(cfg) //nolint:gosec // G117: in-memory config snapshot, never logged or sent out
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
	compactionSet := model.ConfigInstance.Chat.Compaction.EnabledSet
	baselineAttendee := userConfigBaseline.Meeting.AttendeeName
	baselineCompactionSet := userConfigBaseline.Chat.Compaction.EnabledSet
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
	if patchHasPath(userConfigPatch, "meeting.attendee_name") {
		model.ConfigInstance.Meeting.AttendeeName = baselineAttendee
	} else {
		model.ConfigInstance.Meeting.AttendeeName = attendee
	}
	model.ConfigInstance.ConfigCenter = cc
	if patchHasPath(userConfigPatch, "chat.compaction.enabled") {
		model.ConfigInstance.Chat.Compaction.EnabledSet = baselineCompactionSet
	} else {
		model.ConfigInstance.Chat.Compaction.EnabledSet = compactionSet
	}
	userConfigApplied = false
	userConfigPatch = nil
	return true
}

func patchHasPath(patch map[string]any, path string) bool {
	if patch == nil {
		return false
	}
	parts := strings.Split(path, ".")
	cur := patch
	for i, part := range parts {
		if i == len(parts)-1 {
			_, ok := cur[part]
			return ok
		}
		next, ok := cur[part].(map[string]any)
		if !ok {
			return false
		}
		cur = next
	}
	return false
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
		// No fetch will happen, but the previous user's override must not stay
		// active for this login.
		restoreUserConfigIfCurrent(gen)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cfg, err := configcenter.FetchUserConfig(ctx, centerURL, identityKey, 3*time.Second)
	if err != nil {
		slog.Warn("config center: fetch user config failed", "identity", identityKey, "err", err)
		// A failed fetch must not leave the previous user's override active.
		restoreUserConfigIfCurrent(gen)
		return
	}
	patch := configcenter.StripProtected(cfg)
	if len(patch) > 0 {
		if verr := configcenter.Validate(patch); verr != nil {
			slog.Warn("config center: invalid user config", "identity", identityKey, "err", verr)
			restoreUserConfigIfCurrent(gen)
			return
		}
	}
	configMutex.Lock()
	defer configMutex.Unlock()
	applyUserConfigLocked(patch, identityKey, gen)
}

// restoreUserConfigIfCurrent drops the previous user's override unless a
// newer login has superseded this fetch (gen mismatch).
func restoreUserConfigIfCurrent(gen uint64) {
	configMutex.Lock()
	defer configMutex.Unlock()
	if gen != userConfigGen {
		return
	}
	if restoreUserConfigBaselineLocked() {
		republishConfigLocked()
	}
}

// applyUserConfigLocked installs one user's override; the caller holds
// configMutex. A generation mismatch means a newer login superseded the fetch.
func applyUserConfigLocked(patch map[string]any, identityKey string, gen uint64) {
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
	if err := validateConfigCenterPatch(patch); err != nil {
		slog.Warn("config center: invalid user config", "identity", identityKey, "err", err)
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
	for _, warning := range applyUnclaimedConfigEffects(patch) {
		slog.Warn("config center: user config warning", "identity", identityKey, "warning", warning)
	}
	if base != nil {
		userConfigBaseline = base
		userConfigPatch = patch
		userConfigApplied = true
	}
	republishConfigLocked()
}

// startUserConfigFetchLocked starts a background fetch while the caller
// already holds configMutex (used after a manual sync replaces the base).
func startUserConfigFetchLocked(identityKey, centerURL string) {
	if centerURL == "" || identityKey == "" {
		return
	}
	userConfigGen++
	gen := userConfigGen
	go fetchUserConfigWithGen(identityKey, centerURL, gen)
}
