import { describe, it, expect, vi } from 'vitest'

// The project's global translator. Mocked so this test asserts the KEY an option
// resolves to rather than a language's wording: the wording lives in the locale
// files and is covered by the drawer tests.
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'

describe('modeDisplayName', () => {
  describe('options the server gave a level', () => {
    it('names them by level, so the same grant reads the same across agents', () => {
      // Claude's "Manual", CodeBuddy's "Always Ask", Command Code's "Standard"
      // and Qoder's "Default" are one idea and must read the same.
      for (const name of ['Manual', 'Always Ask', 'Standard', 'Default']) {
        expect(modeDisplayName({ id: 'default', name, level: 'askFirst' }))
          .toBe('chat.modeSwitcher.levels.askFirst')
      }
      // Same for the read-write level: three different labels, one level.
      for (const [id, name] of [['acceptEdits', 'Accept Edits'], ['workspace-write', 'Workspace access'], ['build', 'Build']]) {
        expect(modeDisplayName({ id, name, level: 'autoEdit' }))
          .toBe('chat.modeSwitcher.levels.autoEdit')
      }
    })

    it('keeps the off-scale levels distinct from the four rungs', () => {
      // "不问" / "跳过审批" / "完全放开" all ask nothing but differ in tightness.
      // Merging them would put two identically named rows in one picker.
      expect(modeDisplayName({ id: 'dontAsk', name: "Don't Ask", level: 'dontAsk' }))
        .toBe('chat.modeSwitcher.offScale.dontAsk')
      expect(modeDisplayName({ id: 'bypassPermissions', name: 'Bypass permissions', level: 'bypass' }))
        .toBe('chat.modeSwitcher.offScale.bypass')
      expect(modeDisplayName({ id: 'fullAccess', name: 'Full Access', level: 'unrestricted' }))
        .toBe('chat.modeSwitcher.levels.unrestricted')
    })
  })

  describe('options the server sent no level for', () => {
    it('falls back to the name table', () => {
      // A backend nobody has classified yet, or a user-defined ACP agent: the
      // host cannot answer, but the label is one everyone agrees on.
      expect(modeDisplayName({ id: 'whatever', name: 'Auto' }))
        .toBe('chat.modeSwitcher.offScale.auto')
      expect(modeDisplayName({ id: 'whatever', name: 'Auto review' }))
        .toBe('chat.modeSwitcher.offScale.autoReview')
      expect(modeDisplayName({ id: 'whatever', name: 'Guarded' }))
        .toBe('chat.modeSwitcher.offScale.guarded')
      expect(modeDisplayName({ id: 'whatever', name: 'Compose' }))
        .toBe('chat.modeSwitcher.offScale.compose')
      expect(modeDisplayName({ id: 'whatever', name: 'Ask' }))
        .toBe('chat.modeSwitcher.offScale.ask')
      expect(modeDisplayName({ id: 'whatever', name: "Don't Ask" }))
        .toBe('chat.modeSwitcher.offScale.dontAsk')
      expect(modeDisplayName({ id: 'whatever', name: 'Bypass Permissions' }))
        .toBe('chat.modeSwitcher.offScale.bypass')
      expect(modeDisplayName({ id: 'whatever', name: 'Full Access' }))
        .toBe('chat.modeSwitcher.levels.unrestricted')
    })

    it('matches the fallback regardless of case, spacing and punctuation', () => {
      expect(modeDisplayName({ id: 'x', name: 'AUTO' }))
        .toBe('chat.modeSwitcher.offScale.auto')
      expect(modeDisplayName({ id: 'x', name: '  auto review  ' }))
        .toBe('chat.modeSwitcher.offScale.autoReview')
      // The apostrophe and the separators fold, so one row covers every
      // spelling the backends report.
      for (const name of ["Don't Ask", 'dont ask', 'Dont-Ask', 'dont_ask', 'DONTASK']) {
        expect(modeDisplayName({ id: 'x', name })).toBe('chat.modeSwitcher.offScale.dontAsk')
      }
    })

    it('also matches the internal id when the agent reported no name', () => {
      expect(modeDisplayName({ id: 'guarded' })).toBe('chat.modeSwitcher.offScale.guarded')
      expect(modeDisplayName({ id: 'dontAsk' })).toBe('chat.modeSwitcher.offScale.dontAsk')
    })
  })

  describe('modes neither table knows', () => {
    it('keeps the original text rather than inventing a name', () => {
      // Thinking levels Pi leaks into its mode list are NOT permission modes.
      for (const name of ['Thinking: off', 'Thinking: low', 'Thinking: high']) {
        expect(modeDisplayName({ id: 'low', name })).toBe(name)
      }
      expect(modeDisplayName({ id: 'strict', name: 'Strict' })).toBe('Strict')
    })

    it('falls back to the id when the agent reported no name', () => {
      expect(modeDisplayName({ id: 'brand-new' })).toBe('brand-new')
    })

    it('ignores a level it has no wording for', () => {
      expect(modeDisplayName({ id: 'x', name: 'X mode', level: 'something-new' })).toBe('X mode')
    })
  })

  it('returns an empty string for a missing mode rather than throwing', () => {
    expect(modeDisplayName(null)).toBe('')
    expect(modeDisplayName(undefined)).toBe('')
  })
})

describe('effortDisplayName', () => {
  describe('levels the server classified', () => {
    it('names them by level, so one rung reads the same across agents', () => {
      // "xhigh" on Claude, "extra high" on another backend, "XHigh" as a
      // reported label — one rung, one name.
      expect(effortDisplayName({ id: 'xhigh', name: 'XHigh', level: 'xhigh' }))
        .toBe('chat.thinkingEffortSwitcher.levels.xhigh')
      expect(effortDisplayName({ id: 'extra-high', name: 'Extra high', level: 'xhigh' }))
        .toBe('chat.thinkingEffortSwitcher.levels.xhigh')
    })

    it('distinguishes the two spellings of "off" that mean the same rung', () => {
      // Cline reports "none", Pi and Kimi report "off": the same rung, so the
      // same name — and it must not read as "unknown" for either.
      expect(effortDisplayName({ id: 'none', name: 'None', level: 'off' }))
        .toBe('chat.thinkingEffortSwitcher.levels.off')
      expect(effortDisplayName({ id: 'off', name: 'Off', level: 'off' }))
        .toBe('chat.thinkingEffortSwitcher.levels.off')
    })
  })

  describe('levels the server did not classify', () => {
    it('falls back to the shared vocabulary by id or name', () => {
      // The CLI mode builds its list from the backend's static ids, which the
      // host has not classified — the fallback is what names them.
      expect(effortDisplayName({ id: 'low', name: 'low' }))
        .toBe('chat.thinkingEffortSwitcher.levels.low')
      expect(effortDisplayName({ id: 'medium', name: 'Medium' }))
        .toBe('chat.thinkingEffortSwitcher.levels.medium')
      expect(effortDisplayName({ id: 'none', name: 'None' }))
        .toBe('chat.thinkingEffortSwitcher.levels.off')
      expect(effortDisplayName({ id: 'x', name: 'Extra high' }))
        .toBe('chat.thinkingEffortSwitcher.levels.xhigh')
    })

    it('keeps the agent label for an id nobody recognizes', () => {
      expect(effortDisplayName({ id: 'turbo', name: 'Turbo' })).toBe('Turbo')
      expect(effortDisplayName({ id: 'turbo' })).toBe('turbo')
    })

    it('ignores a level it has no wording for', () => {
      expect(effortDisplayName({ id: 'x', name: 'X level', level: 'something-new' })).toBe('X level')
    })
  })

  it('returns an empty string for a missing level rather than throwing', () => {
    expect(effortDisplayName(null)).toBe('')
    expect(effortDisplayName(undefined)).toBe('')
  })
})
