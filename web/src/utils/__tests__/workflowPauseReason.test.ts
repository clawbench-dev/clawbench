import { describe, expect, it } from 'vitest'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import { pauseReasonText } from '@/utils/workflowPauseReason'

/** 按当前语言查表并插值（与组件里 useI18n().t 同口径）。 */
function translator(locale: Record<string, unknown>) {
  return (key: string, params?: Record<string, unknown>): string => {
    let cur: unknown = locale
    for (const part of key.split('.')) {
      if (cur && typeof cur === 'object' && part in (cur as Record<string, unknown>)) {
        cur = (cur as Record<string, unknown>)[part]
      } else {
        return key
      }
    }
    if (typeof cur !== 'string') return key
    if (!params) return cur
    return cur.replace(/\{(\w+)\}/g, (m, k) => (k in params ? String(params[k]) : m))
  }
}

const tzh = translator(zh)
const ten = translator(en)

describe('workflow pause reason', () => {
  it('translates reason codes in the current language', () => {
    expect(pauseReasonText('timeout', tzh).text).toBe('超时')
    expect(pauseReasonText('timeout', ten).text).toBe('Timed out')
    expect(pauseReasonText('no_handoff', tzh).text).toBe('未写出交接卡')
    expect(pauseReasonText('no_handoff', ten).text).toBe('No handoff card written')
    expect(pauseReasonText('stopped_by_user', tzh).text).toBe('用户手动暂停')
    expect(pauseReasonText('stopped_by_user', ten).text).toBe('Paused manually by the user')
  })

  it('renders the detail of a code with a colon', () => {
    expect(pauseReasonText('handoff_parse:bad_attribute', tzh).text)
      .toBe('交接卡格式错误：不是合法 JSON 或字段不符合交接卡格式')
    expect(pauseReasonText('handoff_parse:bad_attribute', ten).text)
      .toContain('not valid JSON')
    expect(pauseReasonText('no_agent:ag-1', tzh).text).toBe('专家不存在：ag-1（请修改流程或补充专家）')
    expect(pauseReasonText('loop_limit:eca', tzh).text).toBe('超过循环上限：eca')
  })

  it('keeps unknown reasons (legacy Chinese sentences) as they are', () => {
    expect(pauseReasonText('还没写出交接卡', tzh).text).toBe('还没写出交接卡')
    expect(pauseReasonText('some_new_code', ten).text).toBe('some_new_code')
    // 老数据里存过的英文超时文案（含后面拼过出边原因的那条）也按超时翻。
    expect(pauseReasonText('AI response timed out (30 min)', tzh).text).toBe('超时')
    expect(pauseReasonText('AI response timed out (30 min); 「实施」没有命中任何出边', tzh).text).toBe('超时')
    expect(pauseReasonText('', tzh).text).toBe('')
    expect(pauseReasonText(undefined, tzh).text).toBe('')
  })
})
