import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * 工作流文案中英对齐，且不出现字面量双花括号。
 *
 * 第二件事是回归测试：vue-i18n 把 `{{…}}` 当插值解析，`{{input}}` 这种缺参数
 * 的写法会让整个语言包编译失败（build 直接挂在 i18n 上）。要显示花括号只能
 * 走转义写法，这里干脆禁止裸写。
 */
type Tree = Record<string, unknown>

function flatten(tree: Tree, prefix = ''): Map<string, string> {
  const out = new Map<string, string>()
  for (const [k, v] of Object.entries(tree)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') {
      for (const [ck, cv] of flatten(v as Tree, key)) out.set(ck, cv)
    } else {
      out.set(key, String(v))
    }
  }
  return out
}

describe('workflow i18n', () => {
  const enFlat = flatten(en.workflow as unknown as Tree, 'workflow')
  const zhFlat = flatten(zh.workflow as unknown as Tree, 'workflow')

  it('has the same keys in both locales', () => {
    expect([...enFlat.keys()].filter((k) => !zhFlat.has(k)), 'only in en').toEqual([])
    expect([...zhFlat.keys()].filter((k) => !enFlat.has(k)), 'only in zh').toEqual([])
  })

  it('has no empty strings', () => {
    for (const [k, v] of [...enFlat, ...zhFlat]) expect(v, k).not.toBe('')
  })

  it('has no bare interpolation braces', () => {
    for (const [k, v] of [...enFlat, ...zhFlat]) expect(v, k).not.toContain('{{')
  })
})
