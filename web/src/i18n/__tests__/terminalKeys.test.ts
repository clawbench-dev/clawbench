import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * Ensures all terminal keys exist in both en and zh locales.
 */
describe('i18n terminal keys completeness', () => {
  it('keeps the keys the terminal panel renders', () => {
    // Each of these is referenced by name from TerminalPanelContent.vue. They are
    // asserted individually because a locale edit that ADDS a key next to one of
    // these can silently REPLACE it — parity checks still pass (both locales
    // lose it together), but the UI starts showing the raw key string.
    const referenced = [
      'tabLimitReached', // new-tab button tooltip when the session cap is hit
      'newTab',
      'openCurrentDir',
      'cwdUnavailable',
      'copyPath',
    ]
    for (const [name, terminal] of [['en', en.terminal], ['zh', zh.terminal]] as const) {
      for (const key of referenced) {
        expect((terminal as Record<string, string>)[key], `${name}.terminal.${key} missing`).toBeTruthy()
      }
    }
  })

  it('has the back-to-terminal navigation label in both locales', () => {
    // surfaceLabel('terminal') resolves this; without it the return banner falls
    // back to the generic "Back".
    expect(en.file.nav.backToTerminal).toBeTruthy()
    expect(zh.file.nav.backToTerminal).toBeTruthy()
  })
})
