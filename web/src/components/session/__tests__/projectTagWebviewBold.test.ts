import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * Android WebView renders font-weight bold lighter/softer than the browser, so
 * the current project's tag (bold label via projectTagStyle) uses the SAME
 * compensation as chat bold (web/css/markdown-common.css): a thin uniform
 * -webkit-text-stroke under [data-webview-mode] only, and only on the
 * current project's tag (`.is-current`).
 */
describe('current project tag bold compensation (Android WebView)', () => {
  const row = readFileSync(resolve(__dirname, '../SessionRow.vue'), 'utf8')
  const drawer = readFileSync(resolve(__dirname, '../SessionSearchDrawer.vue'), 'utf8')

  it('thickens the current project tag glyphs only under data-webview-mode', () => {
    expect(row).toMatch(
      /\[data-webview-mode\] \.session-item-project\.is-current\s*\{[\s\S]*?-webkit-text-stroke:\s*0\.1px currentColor;/,
    )
    expect(drawer).toMatch(
      /\[data-webview-mode\] \.session-search-item-project\.is-current\s*\{[\s\S]*?-webkit-text-stroke:\s*0\.1px currentColor;/,
    )
  })

  it('marks the current project tag with is-current', () => {
    expect(row).toMatch(/:class="\{ 'is-current': projectCurrent \}"/)
    expect(drawer).toMatch(/:class="\{ 'is-current': session\.project_path === store\.state\.projectRoot \}"/)
  })
})
