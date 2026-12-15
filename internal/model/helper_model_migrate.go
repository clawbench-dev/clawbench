package model

// 一次性迁移：ai_summary → helper_model
//
// 「摘要模型」改名为「通用辅助模型」后，磁盘上的旧键是 ai_summary。它必须被
// 搬走而不是被兼容读取——留一个每次启动都跑的兼容分支，等于给这份配置留了
// 两条写入路径，之后任何人改这块都得先想清楚"到底读的是哪个"，而且旧键会
// 一直躺在 config.yaml 里，手改它看起来有效其实没人读。
//
// 所以这里和 MigrateLegacySTT 一样：加载时搬一次，写配置时删掉旧键，之后
// 磁盘上只剩 helper_model 一个块。

// legacyHelperModelKeys 是改名前的旧块。整块搬，不逐个字段判。
const legacyHelperModelKey = "ai_summary"

// MigrateLegacyHelperModel moves the pre-rename `ai_summary` block into
// `helper_model`, in place on cfg.
//
// It reads the raw map rather than cfg because the typed struct no longer has
// the old block — yaml.Unmarshal drops it silently, and without this an upgraded
// install would come up with no helper model configured at all and every one of
// every scene would report "no model".
//
// 新块已有值时旧块被丢弃：两块同时存在说明用户已经在新名字下配过，那才是
// 现在生效的（也可能是手改文件留下的残渣），用旧块覆盖会把刚配好的值冲掉。
//
// presence 也要跟着更新，否则 ApplyDefaults 会把一次真实的迁移当成"用户没写
// 这个键"。
func MigrateLegacyHelperModel(raw map[string]any, cfg *Config, presence map[string]bool) {
	legacy, ok := raw[legacyHelperModelKey].(map[string]any)
	if !ok || len(legacy) == 0 {
		return
	}
	if cfg.HelperModel.ProviderID != nil || cfg.HelperModel.Model != "" ||
		cfg.HelperModel.API.BaseURL != "" || cfg.HelperModel.Format != "" {
		return
	}
	if v, ok := legacy["provider_id"].(float64); ok && v > 0 {
		pid := int64(v)
		cfg.HelperModel.ProviderID = &pid
		markPresence(presence, "helper_model.provider_id")
	}
	if v, ok := legacy["model"].(string); ok {
		cfg.HelperModel.Model = v
		markPresence(presence, "helper_model.model")
	}
	if v, ok := legacy["format"].(string); ok {
		cfg.HelperModel.Format = v
		markPresence(presence, "helper_model.format")
	}
	if api, ok := legacy["api"].(map[string]any); ok {
		if v, ok := api["base_url"].(string); ok {
			cfg.HelperModel.API.BaseURL = v
			markPresence(presence, "helper_model.api.base_url")
		}
		if v, ok := api["key"].(string); ok {
			cfg.HelperModel.API.Key = v
			markPresence(presence, "helper_model.api.key")
		}
	}
}

// DropLegacyHelperModelKey removes the pre-rename `ai_summary` key from the
// generic config map, in place.
//
// The write path merges a patch into the existing file, so without this the old
// key would survive forever and a hand-edit of it would look effective while
// nothing reads it — the same trap DropLegacySTTKeys exists for.
func DropLegacyHelperModelKey(raw map[string]any) {
	delete(raw, legacyHelperModelKey)
}

// DropTransientHelperModelKeys removes write-only control keys from the
// `helper_model` block, in place. `tasks_cleared` is a PATCH instruction
// ("clear every scene's own binding"), not configuration: persisting it would
// leave a key that looks effective when hand-edited but is only ever read from
// a request body.
func DropTransientHelperModelKeys(raw map[string]any) {
	hm, ok := raw["helper_model"].(map[string]any)
	if !ok {
		return
	}
	delete(hm, "tasks_cleared")
}

// DropLegacyHelperModelEndpoint removes the legacy `helper_model.api` /
// `helper_model.format` endpoint fallback once `provider_id` has been cleared:
// raw is the existing file BEFORE the patch merged in, and the patch carried an
// explicit `provider_id: null`. SummaryEndpoint() only reads those
// fields while provider_id is absent, so leaving them behind means a cleared
// general model keeps calling the old endpoint and "%s is configured" checks
// disagree with each other.
func DropLegacyHelperModelEndpoint(raw map[string]any) {
	hm, ok := raw["helper_model"].(map[string]any)
	if !ok {
		return
	}
	if pid, present := hm["provider_id"]; present && pid != nil {
		return
	}
	delete(hm, "api")
	delete(hm, "format")
}
