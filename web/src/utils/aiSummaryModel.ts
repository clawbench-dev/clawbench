/**
 * Whether the shared AI summary model is configured.
 *
 * The binding (`helper_model.provider_id`) is the single LLM behind several
 * features: recommended reply (推荐回复), AI auto-rename (自动命名), voice
 * summary (语音摘要, when summarize.tts_backend is "api"), and the manual
 * "generate title" button. Each of them is unusable without it, and each
 * previously re-implemented its own emptiness check — so a changed config path
 * would silently apply to only some of them.
 *
 * This is the one place that knows the shape. A missing binding, or one that
 * points at 0, means "not configured".
 *
 * It deliberately does not check that the bound provider has an endpoint:
 * `GET /api/config` carries only `helper_model.provider_id` / `model`, while
 * provider rows (and their base_url) live behind `GET /api/providers`. The
 * endpoint requirement is therefore enforced where a binding is created — the
 * server rejects a provider without a base_url (400) and the summary-model
 * picker does not offer one.
 */
export function isSummaryModelConfigured(
  serverConfig: Record<string, unknown> | undefined,
  scene?: string,
): boolean {
  const summary = serverConfig?.helper_model as
    | { provider_id?: number; tasks?: Record<string, { provider_id?: number } | null> }
    | undefined
  if (typeof summary?.provider_id === 'number' && summary.provider_id > 0) return true
  // A scene can have its own model without a general one: the backend resolves
  // per scene first (ResolveHelperModelConfig), so that counts as configured
  // for that scene only.
  if (!scene) return false
  const own = summary?.tasks?.[scene]?.provider_id
  return typeof own === 'number' && own > 0
}
