import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Source-contract guard: xterm must never paint below its terminal container.
 *
 * The container is `position: absolute; inset: 0; overflow: hidden`, and xterm
 * sizes itself in JS (rows × cell height). When a refit lags behind a layout
 * change (maximize/restore, late webfont, UI scale), `.xterm` is taller than
 * the container for a moment and its bottom rows sit under the fixed toolbar —
 * read as "the toolbar covers the terminal". `max-height: 100%` on the xterm
 * host caps it to the container so the overflow is clipped at the container
 * edge rather than drawn past it.
 *
 * jsdom has no CSS engine, so these are source assertions (same pattern as
 * terminalEmptyHeader.css.test.ts / terminalScrollbarWidth.css.test.ts).
 */

const terminalPanel = readFileSync(
  join(__dirname, '..', 'TerminalPanelContent.vue'),
  'utf8',
)

/** The `<style scoped>` block of the component. */
function scopedStyle(sfc: string): string {
  const m = sfc.match(/<style[^>]*scoped[^>]*>([\s\S]*?)<\/style>/)
  return m ? m[1] : ''
}

/** Declarations of the rule whose trimmed selector contains `needle`. */
function ruleDecls(css: string, needle: string): string {
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, '')
  for (const m of clean.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].trim().includes(needle)) return m[2]
  }
  return ''
}

describe('terminal container overflow cap', () => {
  it('caps the xterm host to the container height', () => {
    const css = scopedStyle(terminalPanel)
    const decls = ruleDecls(css, '> .xterm')
    expect(decls, 'a rule capping the xterm host is required').not.toBe('')
    expect(decls).toMatch(/max-height:\s*100%/)
  })

  it('keeps the container itself clipping its children', () => {
    const css = scopedStyle(terminalPanel)
    const container = ruleDecls(css, '.terminal-container')
    expect(container).toMatch(/overflow:\s*hidden/)
    expect(container).toMatch(/position:\s*absolute/)
  })
})
