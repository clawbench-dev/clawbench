package claude

// ---------------------------------------------------------------------------
// Claude / Codex ACP _meta adapter
// ---------------------------------------------------------------------------
//
// Claude (`npx @agentclientprotocol/claude-agent-acp`) and Codex
// (`npx @agentclientprotocol/codex-acp`) share the same bridge protocol stack
// and report per-model token counts in the PromptResponse._meta:
//
//	_meta.quota.token_count = {
//	  cachedInputTokens, cachedWriteTokens, inputTokens, outputTokens,
//	  reasoningOutputTokens, totalTokens
//	}
//	_meta.quota.model_usage = [ { model: "...", token_count: {...} } ]
//
// Codex reuses this package's ExtractMeta for the same reason qoder/qodercn
// reuse its tool parser: one bridge stack, one parser.

import "clawbench/internal/ai"

// ---------------------------------------------------------------------------
// Claude / Codex ACP _meta adapter
// ---------------------------------------------------------------------------
//
// Claude (`npx @agentclientprotocol/claude-agent-acp`) and Codex
// (`npx @agentclientprotocol/codex-acp`) share the same bridge protocol stack
// and report per-model token counts in the PromptResponse._meta:
//
//	_meta.quota.token_count = {
//	  cachedInputTokens, cachedWriteTokens, inputTokens, outputTokens,
//	  reasoningOutputTokens, totalTokens
//	}
//	_meta.quota.model_usage = [ { model: "...", token_count: {...} } ]
//
// The aggregate token_count is the same shape across both agents. They also
// both advertise capability extensions in initialize._meta (goal, steering,
// jetbrains.air, ...) which carry no per-turn data and are ignored here.

const (
	metaKeyQuota      = "quota"
	metaKeyTokenCount = "token_count"
	metaKeyModelUsage = "model_usage"
)

// tokenUsageFromClaudeTokenCount builds a MetaTokenUsage from a Claude/Codex
// _meta.quota.token_count map (shared aggregate and per-model breakdown shape).
//
// Both bridges report the cache counters OUTSIDE inputTokens: their totals
// satisfy total = input + output + cachedRead + cachedWrite (verified on every
// Claude and Codex row in a production DB). CodeBuddy, by contrast, reports
// OpenAI-style prompt_tokens that ALREADY include the cached portion.
//
// Left as-is, that makes the "输入 Tokens" column and the cache hit rate
// incomparable across backends: Claude's input would be only the uncached
// remainder, and the hit-rate denominator (hit+miss) would have no miss side at
// all — the panel showed a 98.3% hit rate that described CodeBuddy alone. So
// normalize to the CodeBuddy shape here:
//
//	InputTokens  = input + cachedRead + cachedWrite   (full prompt)
//	CacheHit     = cachedRead
//	CacheMiss    = input
//
// TotalTokens is unchanged (it already equals the normalized input + output).
// The identity is checked before applying, so an agent that reports cache
// INSIDE input (or omits the counters) is left alone rather than double-counted.
//
// Keys are read through readClaudeTokenField so the snake_case spelling used by
// the Qoder builds (issue #790) is accepted alongside the camelCase one.
func tokenUsageFromClaudeTokenCount(tc map[string]any) *ai.MetaTokenUsage {
	u := &ai.MetaTokenUsage{
		InputTokens:       readClaudeTokenField(tc, "inputTokens"),
		OutputTokens:      readClaudeTokenField(tc, "outputTokens"),
		TotalTokens:       readClaudeTokenField(tc, "totalTokens"),
		CachedReadTokens:  readClaudeTokenField(tc, "cachedInputTokens"),
		CachedWriteTokens: readClaudeTokenField(tc, "cachedWriteTokens"),
		ThoughtTokens:     readClaudeTokenField(tc, "reasoningOutputTokens"),
	}
	// Cache split + input normalization, only when the counters are internally
	// consistent. A total of 0 means the agent reported no aggregate snapshot
	// (per-model fallback), and an identity mismatch means the counters use a
	// different convention — both leave the raw values untouched.
	// Claude/Codex send totalTokens; Qoder omits it (issue #790), so the
	// identity is also checked without it when the cache counters are present —
	// otherwise Qoder rows would keep the uncached remainder as "input" and have
	// no miss side, making its hit rate incomparable with the other backends.
	cacheOutsideInput := u.TotalTokens > 0 && u.TotalTokens == u.InputTokens+u.OutputTokens+u.CachedReadTokens+u.CachedWriteTokens
	if !cacheOutsideInput && u.TotalTokens == 0 && u.CachedReadTokens+u.CachedWriteTokens > 0 {
		cacheOutsideInput = true
	}
	if cacheOutsideInput {
		u.CacheHitTokens = u.CachedReadTokens
		u.CacheMissTokens = u.InputTokens
		u.InputTokens += u.CachedReadTokens + u.CachedWriteTokens
		if u.TotalTokens == 0 {
			u.TotalTokens = u.InputTokens + u.OutputTokens
		}
	}
	if u.InputTokens != 0 || u.OutputTokens != 0 || u.TotalTokens != 0 ||
		u.CachedReadTokens != 0 || u.CachedWriteTokens != 0 || u.ThoughtTokens != 0 {
		u.Present = true
	}
	return u
}

// readClaudeTokenField reads one token_count field, accepting both the
// camelCase spelling (Claude/Codex bridges) and the snake_case per-token spelling
// Qoder uses.
//
// Issue #790: qodercli / qoderclicn report
//
//	_meta.quota.token_count = { input_tokens, output_tokens,
//	  cache_read_input_tokens, cache_creation_input_tokens }
//
// (verified on qoderclicn 1.1.101). Reading camelCase only found nothing, so
// every Qoder turn persisted zero tokens even though the CLI had reported real
// numbers. The two spellings never coexist in one payload, so the camelCase
// one is preferred and snake_case is only the fallback.
func readClaudeTokenField(tc map[string]any, camelKey string) int {
	if v := ai.MetaInt(tc[camelKey]); v != 0 {
		return v
	}
	snakeKey := camelToSnakeTokens(camelKey)
	if snakeKey == camelKey {
		return 0
	}
	return ai.MetaInt(tc[snakeKey])
}

// camelToSnakeTokens converts a camelCase token_count key to the snake_case
// spelling Qoder uses: cachedInputTokens → cached_input_tokens,
// reasoningOutputTokens → reasoning_output_tokens, and (because the snake form
// follows the Anthropic cache naming) cachedInputTokens →
// cache_read_input_tokens / cachedWriteTokens → cache_creation_input_tokens.
func camelToSnakeTokens(camelKey string) string {
	switch camelKey {
	case "cachedInputTokens":
		return "cache_read_input_tokens"
	case "cachedWriteTokens":
		return "cache_creation_input_tokens"
	}
	var b []byte
	for i := 0; i < len(camelKey); i++ {
		ch := camelKey[i]
		if ch >= 'A' && ch <= 'Z' {
			if i > 0 {
				b = append(b, '_')
			}
			b = append(b, ch-'A'+'a')
			continue
		}
		b = append(b, ch)
	}
	return string(b)
}

// ExtractMeta parses a Claude/Codex _meta payload.
func ExtractMeta(meta map[string]any) *ai.MetaExtraction {
	if len(meta) == 0 {
		return nil
	}
	quota, ok := meta[metaKeyQuota].(map[string]any)
	if !ok {
		return nil
	}
	ext := &ai.MetaExtraction{}

	// Aggregate per-model token counts.
	// _meta.quota.token_count = { cachedInputTokens, cachedWriteTokens,
	// inputTokens, outputTokens, reasoningOutputTokens, totalTokens }
	//
	// This aggregate is the authoritative single-request token snapshot for the
	// turn. Per-model breakdowns below only identify which model ran — they are
	// NOT merged into Usage, because each model_usage entry can carry its own
	// (sometimes cumulative) counter set and per-field max-merging them would
	// stitch counters from different requests into one inconsistent row.
	if tc, ok := quota[metaKeyTokenCount].(map[string]any); ok {
		ext.Usage = tokenUsageFromClaudeTokenCount(tc)
	}

	// Per-model breakdown. _meta.quota.model_usage = [ { model: "...",
	// token_count: {...} } ]. The model name reveals which model actually ran
	// (Codex can route an alias to a concrete model, e.g. deepseek-v4-flash).
	// It maps to ResponseModelID — "the model that actually responded" — the
	// same semantic as CodeBuddy's codebuddy.ai/responseModelId (its actual
	// serving endpoint, ep-*), so the two agents populate one consistent field.
	// When the top-level aggregate token_count is absent or carries no token
	// counters, the FIRST per-model entry carrying counters is adopted as a
	// fallback snapshot — single entry, never max-stitched across entries.
	if mus, ok := quota[metaKeyModelUsage].([]any); ok && len(mus) > 0 {
		if trace := claudeModelUsageTrace(mus); trace.HasData() {
			ext.Trace = trace
		}
		if ext.Usage == nil || !ext.Usage.HasTokenCounters() {
			ext.Usage = claudeModelUsageFallback(mus)
		}
	}

	if !ext.HasData() {
		return nil
	}
	return ext
}

// claudeModelUsageTrace extracts the response model id from a model_usage
// breakdown (the first entry naming a model).
func claudeModelUsageTrace(mus []any) *ai.MetaTrace {
	trace := &ai.MetaTrace{}
	for _, m := range mus {
		entry, ok := m.(map[string]any)
		if !ok {
			continue
		}
		if modelName := ai.MetaString(entry["model"]); modelName != "" && trace.ResponseModelID == "" {
			trace.ResponseModelID = modelName
		}
	}
	return trace
}

// claudeModelUsageFallback returns the FIRST per-model token_count snapshot
// when no top-level aggregate was present. Single entry — never max-stitched.
func claudeModelUsageFallback(mus []any) *ai.MetaTokenUsage {
	for _, m := range mus {
		entry, ok := m.(map[string]any)
		if !ok {
			continue
		}
		if tc, ok := entry[metaKeyTokenCount].(map[string]any); ok {
			if u := tokenUsageFromClaudeTokenCount(tc); u != nil && u.HasTokenCounters() {
				return u
			}
		}
	}
	return nil
}
