// Package cfgmigrate 负责把 config.yaml 一次性清洗成当前写法。
//
// 设计：config.yaml 顶层有一个整数 config_version。文件没有这个键（或小于
// 当前版本）时，启动流程调用 Clean 把旧名字搬走、废弃键删掉、旧值归一，
// 写回磁盘并打上当前版本号。之后读配置的代码只认一种名字，不再有兼容分支。
//
// 清洗失败不阻塞启动（调用方记 warn），下一次启动会再试一次。
package cfgmigrate

import (
	"log/slog"
	"math"
	"path/filepath"
	"sort"
	"strings"

	"clawbench/internal/model"
)

// ConfigVersion 是当前清洗规则的版本号。以后再有改名，加一并在 Clean 里加
// 一段新规则。
//
// 版本 1：旧名字搬迁与废弃键删除（stt/helper_model/self_improve/tls/rag/
// skills/tts/session/webdav/push/port_forward/forge/summarize）。
// 版本 2：删除早已不在 Config 里的整段（proxy/ssh/frp/notification/log_dir）、
// summarize 的旧端点键、skills.enabled、appearance 的旧壁纸键、rag.enabled。
// 版本 3：删除 kb 的自动注入键（auto_inject / inject_top_n / inject_max_chars /
// inject_min_similarity）——知识库改由专家经 MCP 自行检索，框架不再注入。
// 版本 4：给「配了 webdav.root 却没写过 enabled」的老配置补写 enabled: false。
// 那次升级把 webdav 的默认开关改成了开，若不在清洗时钉住，升级会把一个本来
// 没开的共享悄悄打开。
// 版本 5：删除 self_improve.memory_inject_limit——记忆注入不再有字数上限，
// 所有生效记忆都进提示词（面板里另显示注入后的占用大小）。
// 版本 6：删除 usage_meter 整段——旧用量提醒已由按模型提供商接口的用量监控替代。
const ConfigVersion = 6

// ConfigVersionKey 是 config.yaml 顶层的版本键。
const ConfigVersionKey = "config_version"

// keyModel 是各段里重复出现的 model 键名。
const keyModel = "model"

// IsClean 报告 raw 是否已经按当前版本清洗过。
func IsClean(raw map[string]any) bool {
	if raw == nil {
		return true
	}
	v, ok := toInt(raw[ConfigVersionKey])
	return ok && v >= ConfigVersion
}

// cleaners 是 Clean 依次执行的清洗规则。放在切片里而不是一串 if，是为了
// 让「新增一条规则」只改一行，也避免 Clean 自己的复杂度随规则数量线性上涨。
var cleaners = []func(map[string]any) bool{
	cleanChatNickname,
	cleanSTT,
	cleanHelperModel,
	cleanSelfImprove,
	cleanTLS,
	cleanRAG,
	cleanSkills,
	cleanTTS,
	cleanSession,
	cleanWebDAV,
	cleanPush,
	cleanPortForward,
	cleanForge,
	cleanSummarize,
	cleanAppearance,
	cleanDeadSections,
	cleanRAGEnabled,
	cleanKBInjectKeys,
	cleanSelfImproveMemoryInjectLimit,
}

// Clean 把 raw（整份 config.yaml 解析出来的 map）清洗成当前写法，返回是否
// 做了修改。调用方负责把结果写回磁盘。
func Clean(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	changed := false
	for _, clean := range cleaners {
		if clean(raw) {
			changed = true
		}
	}
	if v, ok := toInt(raw[ConfigVersionKey]); !ok || v != ConfigVersion {
		raw[ConfigVersionKey] = ConfigVersion
		changed = true
	}
	return changed
}

// section 取出一个顶层段；不存在或不是对象时返回 nil。
func section(raw map[string]any, key string) map[string]any {
	m, _ := raw[key].(map[string]any)
	return m
}

// ensureSection 返回一个可写的顶层段，必要时新建。
func ensureSection(raw map[string]any, key string) map[string]any {
	if m := section(raw, key); m != nil {
		return m
	}
	m := make(map[string]any)
	raw[key] = m
	return m
}

// cleanChatNickname: chat.user_nickname → user.nickname。
//
// 新值优先：user.nickname 非空时旧值被丢弃。旧值等于占位字面量 "User" 时
// 也丢弃——老版本把它写进了每一份配置，留着会让未配置的安装看起来配过。
func cleanChatNickname(raw map[string]any) bool {
	chat := section(raw, "chat")
	if chat == nil {
		return false
	}
	legacy, exists := chat["user_nickname"]
	if !exists {
		return false
	}
	if user := section(raw, "user"); user == nil || strings.TrimSpace(toString(user["nickname"])) == "" {
		if s := strings.TrimSpace(toString(legacy)); s != "" && s != model.DefaultUserNickname {
			ensureSection(raw, "user")["nickname"] = legacy
		}
	}
	delete(chat, "user_nickname")
	return true
}

// legacySTTKeys 是改名前的扁平 stt.* 键。读与删共用这一份清单。
var legacySTTKeys = []string{
	"base_url", "api_key", keyModel, "resource_id", "language",
	"alibaba_base_url", "alibaba_model",
	"enable_itn", "enable_punc", "enable_ddc", "output_zh_variant",
	"end_window_size", "streaming", "chunk_ms", "final_recheck",
}

// cleanSTT 把扁平 stt.* 键搬进 per-engine 段，然后删掉扁平键。
//
// 归属规则（与旧迁移一致）：base_url/model/chunk_ms/final_recheck 归 vllm；
// resource_id/output_zh_variant 归 doubao；alibaba_* 归 alibaba；api_key 与
// streaming 归当前选中的引擎（共享的 api_key 只属于 provider 指向的那个）；
// language 与四个识别选项（itn/punc/ddc/end_window_size）给两个流式引擎。
func cleanSTT(raw map[string]any) bool {
	stt := section(raw, "stt")
	if stt == nil {
		return false
	}
	_, anyLegacy := firstPresent(stt, legacySTTKeys)
	if !anyLegacy {
		return false
	}

	vllm := ensureSubSection(stt, "vllm")
	doubao := ensureSubSection(stt, "doubao")
	alibaba := ensureSubSection(stt, "alibaba")

	copyIfAbsent(stt, "base_url", vllm, "base_url")
	copyIfAbsent(stt, keyModel, vllm, keyModel)
	copyIfAbsent(stt, "chunk_ms", vllm, "chunk_ms")
	copyIfAbsent(stt, "final_recheck", vllm, "final_recheck")

	copyIfAbsent(stt, "resource_id", doubao, "resource_id")
	copyIfAbsent(stt, "output_zh_variant", doubao, "output_zh_variant")

	copyIfAbsent(stt, "alibaba_base_url", alibaba, "base_url")
	copyIfAbsent(stt, "alibaba_model", alibaba, keyModel)

	active := toString(stt["provider"])
	if active == "" {
		active = "vllm"
	}
	switch active {
	case "doubao":
		copyIfAbsent(stt, "api_key", doubao, "api_key")
		copyIfAbsent(stt, "streaming", doubao, "streaming")
	case "alibaba":
		copyIfAbsent(stt, "api_key", alibaba, "api_key")
		copyIfAbsent(stt, "streaming", alibaba, "streaming")
	default:
		copyIfAbsent(stt, "api_key", vllm, "api_key")
		// vllm 没有 streaming 开关（不能解实时 PCM），旧值直接丢掉。
	}

	if v, ok := stt["language"]; ok {
		setIfAbsent(vllm, "language", v)
		setIfAbsent(alibaba, "language", v)
	}
	for _, key := range []string{"enable_itn", "enable_punc", "enable_ddc", "end_window_size"} {
		if v, ok := stt[key]; ok {
			setIfAbsent(doubao, key, v)
			setIfAbsent(alibaba, key, v)
		}
	}

	for _, key := range legacySTTKeys {
		delete(stt, key)
	}
	return true
}

func firstPresent(m map[string]any, keys []string) (string, bool) {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return k, true
		}
	}
	return "", false
}

func ensureSubSection(parent map[string]any, key string) map[string]any {
	if m, ok := parent[key].(map[string]any); ok {
		return m
	}
	m := make(map[string]any)
	parent[key] = m
	return m
}

// copyIfAbsent 把 src[srcKey] 复制到 dst[dstKey]（目标已有值时不覆盖）。
func copyIfAbsent(src map[string]any, srcKey string, dst map[string]any, dstKey string) {
	if v, ok := src[srcKey]; ok {
		setIfAbsent(dst, dstKey, v)
	}
}

func setIfAbsent(dst map[string]any, key string, v any) {
	if _, exists := dst[key]; !exists {
		dst[key] = v
	}
}

// legacyHelperModelKey 是改名前的整块名字。
const legacyHelperModelKey = "ai_summary"

// cleanHelperModel 把 ai_summary 搬进 helper_model，删掉旧块，并清掉
// helper_model 下的废弃字段。
func cleanHelperModel(raw map[string]any) bool {
	migrated := migrateLegacyHelperModel(raw)
	hm := section(raw, "helper_model")
	if hm == nil {
		return migrated
	}
	return cleanHelperModelFields(hm) || migrated
}

// migrateLegacyHelperModel 把旧的 ai_summary 整块搬进 helper_model 并删掉旧块。
// 新块已有内容时只删旧块——新值优先。
func migrateLegacyHelperModel(raw map[string]any) bool {
	legacy := section(raw, legacyHelperModelKey)
	if legacy == nil {
		return false
	}
	if hm := section(raw, "helper_model"); hm == nil || helperModelEmpty(hm) {
		hm = ensureSection(raw, "helper_model")
		copyPresentKeys(legacy, hm, "provider_id", keyModel, "format")
		if api, ok := legacy["api"].(map[string]any); ok {
			copyPresentKeys(api, ensureSubSection(hm, "api"), "base_url", "key")
		}
	}
	delete(raw, legacyHelperModelKey)
	return true
}

// copyPresentKeys 把 src 里存在的键搬进 dst，目标已有的键不覆盖。
func copyPresentKeys(src, dst map[string]any, keys ...string) {
	for _, key := range keys {
		if v, ok := src[key]; ok {
			setIfAbsent(dst, key, v)
		}
	}
}

// cleanHelperModelFields 删掉 helper_model 下已废弃的字段与未知的场景键。
func cleanHelperModelFields(hm map[string]any) bool {
	changed := false
	if _, ok := hm["tasks_cleared"]; ok {
		delete(hm, "tasks_cleared")
		changed = true
	}
	// 旧的手写端点块（provider_id 出现之前）：设置页从不写它，现在读路径
	// 也不再认它。留着只会让人手改后以为有效。
	if _, ok := hm["api"]; ok {
		if pid, has := hm["provider_id"]; !has || pid == nil {
			slog.Warn("config.yaml: dropping legacy helper_model.api block (bind a provider instead)")
		}
		delete(hm, "api")
		changed = true
	}
	if _, ok := hm["format"]; ok {
		delete(hm, "format")
		changed = true
	}
	if tasks, ok := hm["tasks"].(map[string]any); ok {
		for id := range tasks {
			if _, known := model.SummaryTaskByID(model.SummaryTask(id)); !known {
				slog.Warn("config.yaml: dropping unknown helper_model.tasks scene", "scene", id)
				delete(tasks, id)
				changed = true
			}
		}
		if len(tasks) == 0 {
			delete(hm, "tasks")
		}
	}
	return changed
}

func helperModelEmpty(hm map[string]any) bool {
	for _, key := range []string{"provider_id", keyModel, "format"} {
		if v, ok := hm[key]; ok && v != nil && toString(v) != "" {
			return false
		}
	}
	if api, ok := hm["api"].(map[string]any); ok {
		for _, key := range []string{"base_url", "key"} {
			if toString(api[key]) != "" {
				return false
			}
		}
	}
	return true
}

// cleanSelfImprove 把 self_improve.provider_id / .model 搬进
// helper_model.tasks.self_improve，然后删掉这两个旧键。
func cleanSelfImprove(raw map[string]any) bool {
	section := section(raw, "self_improve")
	if section == nil {
		return false
	}
	_, hasProvider := section["provider_id"]
	_, hasModel := section[keyModel]
	if !hasProvider && !hasModel {
		return false
	}
	pid, _ := toInt(section["provider_id"])
	modelName := toString(section[keyModel])
	if pid > 0 {
		hm := ensureSection(raw, "helper_model")
		tasks := ensureSubSection(hm, "tasks")
		if _, exists := tasks[string(model.SummaryTaskSelfImprove)]; !exists {
			tasks[string(model.SummaryTaskSelfImprove)] = map[string]any{
				"provider_id": pid,
				keyModel:      modelName,
			}
		}
	} else if modelName != "" {
		slog.Warn("config.yaml: dropping legacy self_improve.model without provider_id",
			keyModel, modelName)
	}
	delete(section, "provider_id")
	delete(section, keyModel)
	return true
}

// cleanTLS: cert_file → cert_dir；删掉 enabled / key_file / cert_file。
func cleanTLS(raw map[string]any) bool {
	tls := section(raw, "tls")
	if tls == nil {
		return false
	}
	changed := false
	if _, ok := tls["cert_file"]; ok {
		if strings.TrimSpace(toString(tls["cert_dir"])) == "" {
			if certFile := toString(tls["cert_file"]); certFile != "" {
				if dir := filepath.Dir(certFile); dir != "." {
					tls["cert_dir"] = dir
				}
			}
		}
		delete(tls, "cert_file")
		changed = true
	}
	for _, key := range []string{"enabled", "key_file"} {
		if _, ok := tls[key]; ok {
			delete(tls, key)
			changed = true
		}
	}
	return changed
}

// cleanRAG: ollama_* → base_url / model；删掉 ollama_* 与 retention_days。
func cleanRAG(raw map[string]any) bool {
	rag := section(raw, "rag")
	if rag == nil {
		return false
	}
	changed := false
	if v, ok := rag["ollama_base_url"]; ok {
		if strings.TrimSpace(toString(rag["base_url"])) == "" && toString(v) != "" {
			rag["base_url"] = v
		}
		delete(rag, "ollama_base_url")
		changed = true
	}
	if v, ok := rag["ollama_model"]; ok {
		if strings.TrimSpace(toString(rag[keyModel])) == "" && toString(v) != "" {
			rag[keyModel] = v
		}
		delete(rag, "ollama_model")
		changed = true
	}
	if _, ok := rag["retention_days"]; ok {
		delete(rag, "retention_days")
		changed = true
	}
	return changed
}

// cleanSkills: 单目录键 dir → dirs 列表。
func cleanSkills(raw map[string]any) bool {
	skills := section(raw, "skills")
	if skills == nil {
		return false
	}
	dir, ok := skills["dir"]
	if !ok {
		return false
	}
	if dirs, has := skills["dirs"]; !has || len(toList(dirs)) == 0 {
		if s := toString(dir); s != "" {
			skills["dirs"] = []any{s}
		}
	}
	delete(skills, "dir")
	return true
}

// cleanSession 删掉归档清理功能留下的两个废弃开关（删除现在是软删除，
// 由 session.deleted_retention_* 按天清理）。
func cleanSession(raw map[string]any) bool {
	session := section(raw, "session")
	if session == nil {
		return false
	}
	changed := false
	for _, key := range []string{"archive_retention_enabled", "archive_retention_days"} {
		if _, ok := session[key]; ok {
			delete(session, key)
			changed = true
		}
	}
	return changed
}

// cleanTTS 删掉两个从未生效的预留字段。
func cleanTTS(raw map[string]any) bool {
	tts := section(raw, "tts")
	if tts == nil {
		return false
	}
	changed := false
	for _, key := range []string{"tts_model", "format"} {
		if _, ok := tts[key]; ok {
			delete(tts, key)
			changed = true
		}
	}
	return changed
}

// cleanWebDAV 删掉固定用户名（现在由常量提供），并给「配过目录却没写 enabled」
// 的老配置补一条 enabled: false。
//
// 后一条是升级兼容：webdav 的默认开关是开，而老版本里只写 root 意味着没开共享。
// 不在清洗时钉住，升级就会把一个本来没开的共享悄悄打开（等于把目录暴露到网络上），
// 而读配置的代码只认一种写法——一条显式的 enabled: false 之后无需任何分支。
func cleanWebDAV(raw map[string]any) bool {
	dav := section(raw, "webdav")
	if dav == nil {
		return false
	}
	changed := false
	if _, ok := dav["username"]; ok {
		delete(dav, "username")
		changed = true
	}
	// root 非空就算「配过目录」——与默认值函数历史上的判据一致（它比的就是
	// 未裁剪的 Root == ""），不要在这里 TrimSpace：纯空白的 root 以前也算配过。
	if _, hasEnabled := dav["enabled"]; !hasEnabled && toString(dav["root"]) != "" {
		dav["enabled"] = false
		changed = true
	}
	return changed
}

// cleanPush: dingtalk.enabled / feishu.enabled 推导进 push_mode，然后删掉。
func cleanPush(raw map[string]any) bool {
	changed := false
	dingtalk := section(raw, "dingtalk")
	feishu := section(raw, "feishu")
	deriveMode := strings.TrimSpace(toString(raw["push_mode"])) == ""
	// enabled 被删掉之前先推导一次 push_mode：dingtalk 优先，没开才轮到 feishu。
	if v, ok := sectionBool(dingtalk, "enabled"); ok {
		if deriveMode && v {
			raw["push_mode"] = "dingtalk"
			deriveMode = false
		}
		delete(dingtalk, "enabled")
		changed = true
	}
	if v, ok := sectionBool(feishu, "enabled"); ok {
		if deriveMode && v {
			raw["push_mode"] = "feishu"
		}
		delete(feishu, "enabled")
		changed = true
	}
	return changed
}

// sectionBool 取出段里的布尔开关；段不存在或键缺失时 ok 为 false。
func sectionBool(sec map[string]any, key string) (v, ok bool) {
	if sec == nil {
		return false, false
	}
	raw, present := sec[key]
	if !present {
		return false, false
	}
	return toBool(raw), true
}

// cleanPortForward 删掉恒为 true 的总开关。
func cleanPortForward(raw map[string]any) bool {
	pf := section(raw, "port_forward")
	if pf == nil {
		return false
	}
	changed := false
	if _, ok := pf["enabled"]; ok {
		delete(pf, "enabled")
		changed = true
	}
	if toString(pf["transport"]) == "both" {
		pf["transport"] = model.TransportH2
		changed = true
	}
	return changed
}

// cleanForge 把凭据 / 方案 / 平台三张表的主机名键收敛成规范写法。
//
// 老版本把用户输入的 URL 原样当键存下来，而查找时会归一化参数，于是那种
// 行永远查不到也删不掉。清洗一次后表里只剩规范键。
func cleanForge(raw map[string]any) bool {
	forge := section(raw, "forge")
	if forge == nil {
		return false
	}
	changed := false
	for _, key := range []string{"credentials", "schemes", "platforms"} {
		m, ok := forge[key].(map[string]any)
		if !ok || len(m) == 0 {
			continue
		}
		if normalized, did := normalizeHostMap(m); did {
			forge[key] = normalized
			changed = true
		}
	}
	return changed
}

func normalizeHostMap(in map[string]any) (map[string]any, bool) {
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]any, len(in))
	changed := false
	for _, k := range keys {
		v := in[k]
		canonical := model.NormalizeForgeHost(k)
		if canonical == "" {
			slog.Warn("config.yaml: dropping forge entry with unusable host", "host", k)
			changed = true
			continue
		}
		if canonical != k {
			changed = true
		}
		if existing, exists := out[canonical]; exists {
			changed = true
			// 非空值优先；两个非空值冲突时保留排序靠前的那个（确定性）。
			if toString(existing) != "" {
				continue
			}
		}
		out[canonical] = v
	}
	return out, changed
}

// cleanSummarize 把已移除的 agent 型摘要后端值收敛回 simple，并删掉
// summarize 下早已不在 SummarizeConfig 里的旧键（旧的端点块与模型字段）。
func cleanSummarize(raw map[string]any) bool {
	sum := section(raw, "summarize")
	if sum == nil {
		return false
	}
	changed := false
	backend := toString(sum["tts_backend"])
	if removedAgentBackends[backend] {
		slog.Warn("config.yaml: summarize.tts_backend is a removed agent backend, falling back to simple",
			"old", backend)
		delete(sum, "tts_backend")
		changed = true
	}
	// 这些键来自「摘要模型」时代（ai_summary / tts_api / tts_model 的平行配置），
	// SummarizeConfig 只认 tts_backend 与 auto_junk_ratio。
	for _, key := range []string{"api", keyModel, "backend", "tts_api", "tts_model"} {
		if _, ok := sum[key]; ok {
			delete(sum, key)
			changed = true
		}
	}
	if len(sum) == 0 {
		delete(raw, "summarize")
	}
	return changed
}

// cleanAppearance 删掉壁纸全面前端化之前留在 appearance 里的旧键。
//
// 服务端只保留共享资源：图库清单（local.items）与 Bing 缓存（bing.*）。
// 模式 / 开关 / 选中项 / 面板不透明度都在本机存储里，配置里的这些值没人读。
func cleanAppearance(raw map[string]any) bool {
	app := section(raw, "appearance")
	if app == nil {
		return false
	}
	changed := false
	for _, key := range []string{"panel_opacity", "wallpaper_enabled", "wallpaper_file", "wallpaper_mode"} {
		if _, ok := app[key]; ok {
			delete(app, key)
			changed = true
		}
	}
	if local := section(app, "local"); local != nil {
		if _, ok := local["selected"]; ok {
			delete(local, "selected")
			changed = true
		}
	}
	if bing := section(app, "bing"); bing != nil {
		for _, key := range []string{"enabled", "mkt"} {
			if _, ok := bing[key]; ok {
				delete(bing, key)
				changed = true
			}
		}
	}
	return changed
}

// cleanRAGEnabled 删掉 rag.enabled：RAG 没有总开关，向量检索由
// rag.vector_enabled 控制，全文检索恒开。
func cleanRAGEnabled(raw map[string]any) bool {
	rag := section(raw, "rag")
	if rag == nil {
		return false
	}
	if _, ok := rag["enabled"]; ok {
		delete(rag, "enabled")
		return true
	}
	return false
}

// cleanKBInjectKeys 删掉 kb 段的四个自动注入键。
//
// 自动注入整套已移除：知识库检索改由专家自己调 MCP 工具完成，框架不再把
// 片段拼进 prompt，这四个键没有任何代码读取。
func cleanKBInjectKeys(raw map[string]any) bool {
	kb := section(raw, "kb")
	if kb == nil {
		return false
	}
	changed := false
	for _, key := range []string{"auto_inject", "inject_top_n", "inject_max_chars", "inject_min_similarity"} {
		if _, ok := kb[key]; ok {
			delete(kb, key)
			changed = true
		}
	}
	return changed
}

// cleanSelfImproveMemoryInjectLimit 删掉已退休的 memory_inject_limit 键。
//
// 记忆注入不再有字数上限：所有生效中的记忆都进提示词，条数上限由
// memory_max_entries 在写入时把关。
func cleanSelfImproveMemoryInjectLimit(raw map[string]any) bool {
	si := section(raw, "self_improve")
	if si == nil {
		return false
	}
	if _, ok := si["memory_inject_limit"]; ok {
		delete(si, "memory_inject_limit")
		return true
	}
	return false
}

// deadSections 是早已从 Config 里删除、但老 config.yaml 里还留着的整段。
//
// 它们没有任何代码读取，解析时被静默忽略——留着只会让人以为还能配。
var deadSections = []string{"proxy", "ssh", "frp", "notification", "log_dir", "usage_meter"}

// cleanDeadSections 删掉上面那些废弃的整段，以及 skills.enabled（自动注入
// 已改为每个专家的白名单，没有全局开关）。
func cleanDeadSections(raw map[string]any) bool {
	changed := false
	for _, key := range deadSections {
		if _, ok := raw[key]; ok {
			slog.Warn("config.yaml: dropping section that no longer exists", "section", key)
			delete(raw, key)
			changed = true
		}
	}
	if skills := section(raw, "skills"); skills != nil {
		if _, ok := skills["enabled"]; ok {
			delete(skills, "enabled")
			changed = true
		}
	}
	return changed
}

var removedAgentBackends = map[string]bool{
	"claude": true, "codebuddy": true, "opencode": true, "codex": true,
	"qoder": true, "pi": true, "mimo": true,
}

func toInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case float64:
		return int64(n), true
	case float32:
		return int64(n), true
	default:
		return 0, false
	}
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}

func toBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func toList(v any) []any {
	l, _ := v.([]any)
	return l
}
