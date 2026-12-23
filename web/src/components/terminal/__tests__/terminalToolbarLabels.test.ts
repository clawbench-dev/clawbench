import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * The terminal toolbar's tool group lives in a horizontally scrolling strip, so
 * a mount test would need the whole terminal stack. These guards pin the wiring
 * instead: the strip is what gets measured (a strip that fits shows everything,
 * one that scrolls fades its edges), and every icon in the tool group carries a
 * tooltip. The toolbar itself is on BOTH layouts now — only the virtual-key
 * strip (keys, symbol bar, mode toggle, key config) is touch-only.
 */
describe('terminal toolbar names', () => {
  const vue = readFileSync(resolve(__dirname, '../TerminalPanelContent.vue'), 'utf8')

  it('runs the strip in scroll mode, so it owns its own fades', () => {
    expect(vue).toContain('class="toolbar-scroll" mode="scroll"')
  })

  it('names every button in the tool group through a tooltip', () => {
    const start = vue.indexOf('class="key-group btn-func-group"')
    const end = vue.indexOf('<!-- Quick commands popup -->')
    expect(start).toBeGreaterThan(-1)
    expect(end).toBeGreaterThan(start)

    const group = vue.slice(start, end)
    const buttons = group.match(/<button\b[^>]*class="toolbar-btn btn-action btn-func"[^>]*>/g) ?? []
    expect(buttons.length).toBe(6)
    for (const b of buttons) {
      expect(b, 'every tool-group button needs a tooltip').toMatch(/:title=/)
    }
    // The bars are icon-only: no visible label may come back.
    expect(group).not.toContain('class="action-label"')
  })
})
