import { describe, it, expect, vi } from 'vitest'

// The project's global translator. Mocked so this test asserts the KEY a mode
// resolves to rather than a language's wording: the wording lives in the locale
// files and is covered by the drawer tests.
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

import { modeDisplayName } from '@/utils/modeDisplay'

describe('modeDisplayName', () => {
  describe('modes the server gave a tier', () => {
    it('names them by tier, so the same grant reads the same across agents', () => {
      // Claude's "Manual", CodeBuddy's "Always Ask", Command Code's "Standard"
      // and Qoder's "Default" are one idea and must read the same.
      for (const name of ['Manual', 'Always Ask', 'Standard', 'Default']) {
        expect(modeDisplayName({ id: 'default', name, tier: 2 }))
          .toBe('chat.modeSwitcher.tiers.askFirst')
      }
      // Same for the read-write level: three different labels, one level.
      for (const [id, name] of [['acceptEdits', 'Accept Edits'], ['workspace-write', 'Workspace access'], ['build', 'Build']]) {
        expect(modeDisplayName({ id, name, tier: 3 }))
          .toBe('chat.modeSwitcher.tiers.autoEdit')
      }
    })
  })

  describe('modes with no tier', () => {
    it('get their own name, matched on the reported name', () => {
      expect(modeDisplayName({ id: 'auto', name: 'Auto' }))
        .toBe('chat.modeSwitcher.special.auto')
      expect(modeDisplayName({ id: 'agent', name: 'Auto review' }))
        .toBe('chat.modeSwitcher.special.autoReview')
      expect(modeDisplayName({ id: 'guarded', name: 'Guarded' }))
        .toBe('chat.modeSwitcher.special.guarded')
      expect(modeDisplayName({ id: 'compose', name: 'compose' }))
        .toBe('chat.modeSwitcher.special.compose')
      expect(modeDisplayName({ id: 'ask', name: 'Ask' }))
        .toBe('chat.modeSwitcher.special.ask')
    })

    it('matches the name regardless of case and spacing', () => {
      expect(modeDisplayName({ id: 'x', name: 'AUTO' }))
        .toBe('chat.modeSwitcher.special.auto')
      expect(modeDisplayName({ id: 'x', name: '  auto review  ' }))
        .toBe('chat.modeSwitcher.special.autoReview')
    })

    it('distinguishes two agents that share an internal id', () => {
      // Codex and Cursor both use the id "agent"; only the NAME tells them
      // apart. Matching on the id instead would rename one of them wrongly.
      expect(modeDisplayName({ id: 'agent', name: 'Auto review' }))
        .toBe('chat.modeSwitcher.special.autoReview')
      expect(modeDisplayName({ id: 'agent', name: 'Agent', tier: 2 }))
        .toBe('chat.modeSwitcher.tiers.askFirst')
    })
  })

  describe('unknown modes', () => {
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

    it('ignores a tier outside the four levels', () => {
      expect(modeDisplayName({ id: 'x', name: 'X mode', tier: 9 })).toBe('X mode')
    })
  })

  it('returns an empty string for a missing mode rather than throwing', () => {
    expect(modeDisplayName(null)).toBe('')
    expect(modeDisplayName(undefined)).toBe('')
  })
})
