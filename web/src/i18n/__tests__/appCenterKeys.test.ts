import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * 应用中心与托管应用的文案必须在**顶层**命名空间下。
 *
 * 它们曾经被误放进 `settings` 里：代码里写的是 `t('hostApps.start')`，而实际路径
 * 是 `settings.hostApps.start`，vue-i18n 找不到就把 key 原样渲染出来——界面上
 * 所有按钮变成 `hostApps.stop` 这种字面量，且不报错、不警告。这条测试就是为了
 * 让那种错位当场失败。
 */
type Tree = Record<string, unknown>

function leaves(tree: Tree, prefix = ''): Map<string, unknown> {
  const out = new Map<string, unknown>()
  for (const [key, value] of Object.entries(tree)) {
    const path = prefix ? `${prefix}.${key}` : key
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      for (const [p, v] of leaves(value as Tree, path)) out.set(p, v)
    } else {
      out.set(path, value)
    }
  }
  return out
}

describe('应用中心文案', () => {
  it('是顶层命名空间，不在 settings 里', () => {
    expect(zh).toHaveProperty('hostApps.start')
    expect(zh).toHaveProperty('appCenter.installedTitle')
    expect(en).toHaveProperty('hostApps.start')
    expect(en).toHaveProperty('appCenter.installedTitle')

    expect((zh.settings as Tree).hostApps).toBeUndefined()
    expect((zh.settings as Tree).appCenter).toBeUndefined()
    expect((en.settings as Tree).hostApps).toBeUndefined()
    expect((en.settings as Tree).appCenter).toBeUndefined()
  })

  it('中英文键一致、且没有空文案', () => {
    for (const namespace of ['hostApps', 'appCenter'] as const) {
      const zhLeaves = leaves((zh as unknown as Tree)[namespace] as Tree)
      const enLeaves = leaves((en as unknown as Tree)[namespace] as Tree)

      expect([...enLeaves.keys()].sort(), `${namespace} keys only in en`).toEqual(
        [...zhLeaves.keys()].sort(),
      )
      for (const [key, value] of [...zhLeaves, ...enLeaves]) {
        expect(typeof value, `${namespace}.${key} must be a string`).toBe('string')
        expect(String(value).trim(), `${namespace}.${key} must not be empty`).not.toBe('')
      }
    }
  })
})
