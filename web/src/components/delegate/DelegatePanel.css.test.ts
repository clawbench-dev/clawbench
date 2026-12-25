import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

const source = readWebFile('src/components/delegate/DelegatePanel.vue')

describe('DelegatePanel overlay layout', () => {
  it('removes the panel from chat flow and anchors it to the chat card gutter', () => {
    const panel = source.match(/\.delegate-panel\s*\{([\s\S]*?)\n\}/)
    expect(panel).not.toBeNull()
    expect(panel![1]).toMatch(/position:\s*absolute/)
    expect(panel![1]).toMatch(/top:\s*var\(--space-3\)/)
    expect(panel![1]).toMatch(/left:\s*var\(--chat-content-card-gutter\)/)
    expect(panel![1]).toMatch(/right:\s*var\(--chat-content-card-gutter\)/)
  })

  it('positions the expanded roster below the header without adding flow height', () => {
    const roster = source.match(/\.delegate-roster\s*\{([\s\S]*?)\n\}/)
    expect(roster).not.toBeNull()
    expect(roster![1]).toMatch(/position:\s*absolute/)
    expect(roster![1]).toMatch(/top:\s*100%/)
    expect(roster![1]).toMatch(/overflow-y:\s*auto/)
  })
})
