import { describe, expect, it } from 'vitest'
import { SUPPORTED_LOCALES } from '../locales'
import en from '../locales/en'
import zh from '../locales/zh'

// The locale list is the single source of truth for locale detection and for
// the mail reader's translation targets. It must never name a language the app
// has no copy for: `detectLocale` would return it and every string would fall
// back to Chinese.
describe('SUPPORTED_LOCALES', () => {
  it('lists exactly the locales that have a message table', () => {
    const tables: Record<string, unknown> = { zh, en }
    expect(SUPPORTED_LOCALES.map((l) => l.code).sort()).toEqual(Object.keys(tables).sort())
  })
})
