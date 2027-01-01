/**
 * 工作流「已暂停」原因（`workflow_run_nodes.error`）的展示口径。
 *
 * 后端存的是**原因代码**（`timeout` / `no_handoff` / `handoff_parse:bad_attribute`…，
 * 见 `internal/plugin/workflow/runner.go` 的 `reason*` 常量），不是给用户看的句子：
 * 句子按当前界面语言在这里翻译，切语言后老记录也跟着变。
 *
 * 认不出的原因（老数据里的中文句子、后端新加的代码）原样显示，不做丢弃。
 */

export interface PauseReasonText {
  /** 原因代码（`handoff_parse` 这类；认不出时为空）。 */
  code: string
  /** 代码后面的细节（交接卡解析失败的原因代码 / 专家 id / 节点 id 等）。 */
  detail: string
  /** 给人看的整句（已按当前语言翻译）。 */
  text: string
}

type Translate = (key: string, params?: Record<string, unknown>) => string

/** 后端会写进 error 列的原因代码（与 runner.go 的 reason* 常量一一对应）。 */
const KNOWN_CODES = new Set([
  'stopped_by_user', 'timeout', 'process_exit', 'restart', 'asked', 'handoff_confirm',
  'no_handoff', 'handoff_parse', 'no_edge', 'no_agent', 'cancelled', 'wait_timeout',
  'run_timeout', 'node_busy', 'session_create_failed', 'record_failed',
  'prompt_var_missing', 'backend_failed', 'loop_limit', 'stuck',
])

/** 带细节的原因：翻译键是 `<code>With`，插值 `{detail}`。 */
const CODES_WITH_DETAIL = new Set([
  'handoff_parse', 'no_agent', 'loop_limit',
  'backend_failed', 'session_create_failed', 'record_failed', 'prompt_var_missing',
])

/** 交接卡解析失败的细节代码 → i18n 键后缀（见 internal/plugin/workflow/handoff.go）。 */
const HANDOFF_PARSE_DETAIL_KEYS: Record<string, string> = {
  missing_attribute: 'missingAttr',
  bad_attribute: 'badAttr',
  bad_format: 'badFormat',
  nested_fence: 'nestedFence',
  raw_json: 'rawJson',
}

/**
 * 把节点暂停原因翻成当前语言。
 *
 * `t` 是组件里的 `useI18n().t`（键前缀 `workflow.pauseReason.`）。
 */
export function pauseReasonText(raw: string | undefined | null, t: Translate): PauseReasonText {
  const value = (raw ?? '').trim()
  if (!value) return { code: '', detail: '', text: '' }
  const at = value.indexOf(':')
  const code = at >= 0 ? value.slice(0, at) : value
  const detail = at >= 0 ? value.slice(at + 1) : ''
  if (!KNOWN_CODES.has(code)) {
    // 老数据里那条英文超时文案（含它后面拼过出边原因的）：按超时翻。
    if (value.includes('AI response timed out')) {
      return { code: 'timeout', detail: '', text: t('workflow.pauseReason.timeout', {}) }
    }
    // 其它认不出的原因（老数据的中文句子 / 新代码）：原样显示。
    return { code: '', detail: '', text: value }
  }
  const key = `workflow.pauseReason.${code}`
  if (!CODES_WITH_DETAIL.has(code)) return { code, detail, text: t(key, {}) }
  const shown = code === 'handoff_parse'
    ? (HANDOFF_PARSE_DETAIL_KEYS[detail]
      ? t(`workflow.pauseReason.handoffParseDetail.${HANDOFF_PARSE_DETAIL_KEYS[detail]}`, {})
      : detail)
    : detail
  if (!shown) return { code, detail, text: t(key, {}) }
  return { code, detail, text: t(`${key}With`, { detail: shown }) }
}
