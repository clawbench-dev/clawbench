import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

const source = readWebFile('src/components/delegate/DelegatePanel.vue')

describe('DelegatePanel layout', () => {
  it('reserves the full header height above the chat and aligns it to the card gutter', () => {
    const panel = source.match(/\.delegate-panel\s*\{([\s\S]*?)\n\}/)
    expect(panel).not.toBeNull()
    expect(panel![1]).toMatch(/position:\s*relative/)
    expect(panel![1]).toMatch(/flex:\s*none/)
    expect(panel![1]).toMatch(/margin:\s*var\(--space-3\) var\(--chat-content-card-gutter\) 0;/)
  })

  it('positions the expanded roster below the header without adding flow height', () => {
    const roster = source.match(/\.delegate-roster\s*\{([\s\S]*?)\n\}/)
    expect(roster).not.toBeNull()
    expect(roster![1]).toMatch(/position:\s*absolute/)
    expect(roster![1]).toMatch(/top:\s*100%/)
    expect(roster![1]).toMatch(/overflow-y:\s*auto/)
  })
})
