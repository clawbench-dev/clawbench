import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * The market layer is shared by three pages, so its copy sits under
 * `settings.items.market*` as one block. A key added to one locale only (or
 * left as an empty string) renders the raw key in the UI without any error —
 * this guard makes that fail at test time instead.
 */
type Tree = Record<string, unknown>

function marketLeaves(tree: Tree): Map<string, unknown> {
  const items = ((tree.settings as Tree)?.items ?? {}) as Tree
  const out = new Map<string, unknown>()
  for (const [key, value] of Object.entries(items)) {
    if (key.startsWith('market')) out.set(key, value)
  }
  return out
}

describe('market i18n', () => {
  it('defines the same market keys in zh and en, all non-empty', () => {
    const zhLeaves = marketLeaves(zh as unknown as Tree)
    const enLeaves = marketLeaves(en as unknown as Tree)

    expect(zhLeaves.size, 'the market block must exist').toBeGreaterThan(50)
    expect([...enLeaves.keys()].sort(), 'keys only in en').toEqual([...zhLeaves.keys()].sort())
    for (const [key, value] of [...zhLeaves, ...enLeaves]) {
      expect(typeof value, `settings.items.${key} must be a string`).toBe('string')
      expect(String(value).trim(), `settings.items.${key} must not be empty`).not.toBe('')
    }
  })
})
