import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * Nav labels are read through a data-driven dock map (not literal t() calls),
 * so literalKeys cannot see them; pin the dock entries in both locales.
 */
describe('i18n nav keys', () => {
  it('defines the dock nav labels in both locales', () => {
    for (const key of ['chat', 'fileManager', 'tasks', 'forge', 'notifications', 'settings', 'meeting', 'share'] as const) {
      for (const [name, nav] of [['en', en.nav], ['zh', zh.nav]] as const) {
        const v = (nav as Record<string, unknown>)[key]
        expect(typeof v, `${name}.nav.${key}`).toBe('string')
        expect(String(v).trim(), `${name}.nav.${key} empty`).not.toBe('')
      }
    }
  })
})
