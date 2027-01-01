import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * The terminal's connection-failed overlay is an error state, not a private
 * dialect. It used to be the one "broken" surface in the app that looked
 * nothing like the others: a lone white `<p>` and a self-styled bordered
 * button on an 80% black veil — while every other tab page draws failure with
 * the shared `EmptyState` (glyph → title → reason → `.fbtn` pill; the mail
 * list's load-failure state is the reference). These source-sniffing checks
 * pin the shape, the same pattern as terminalEmptyHeader.css.test.ts (jsdom
 * has no CSS engine, so the contract is read off the sources).
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

const terminalPanel = readWebFile('src/components/terminal/TerminalPanelContent.vue')

describe('terminal error overlay shares the app-wide failure shape', () => {
  it('renders the shared EmptyState, not a hand-rolled block', () => {
    // The overlay class must sit ON the shared component, so the glyph, type
    // scale and centring all come from EmptyState.
    expect(terminalPanel).toMatch(
      /<EmptyState\s+v-if="tab\.id === activeTabId && isTabError\(tab\)"\s+class="terminal-error-overlay"/,
    )
    // The old private block (a bare <p> + custom button) must not come back.
    expect(terminalPanel).not.toMatch(/<div[^>]*class="terminal-error-overlay"/)
  })

  it('shows a glyph, a title and the server reason', () => {
    // Title answers "what broke", desc carries the server's reason line —
    // the mail list's failure state has the same split.
    expect(terminalPanel).toMatch(/:icon="UnplugIcon"/)
    expect(terminalPanel).toMatch(/:title="t\('terminal\.errorTitle'\)"/)
    expect(terminalPanel).toMatch(/:desc="getTabErrorMessage\(tab\)"/)
  })

  it('wears the error dialect of the empty glyph', () => {
    // The shared rule paints the glyph --text-muted at --opacity-muted — the
    // subdued "nothing here yet" look. A failure must read as a failure:
    // red at full opacity, the same recipe as the proxy panel's
    // `.port-scan-error .empty-state__icon`.
    const style = terminalPanel.match(/<style[^>]*>([\s\S]*?)<\/style>/)![1]
    const rule = stripComments(style).match(
      /\.terminal-error-overlay :deep\(\.empty-state__icon\)\s*\{([^}]*)\}/,
    )
    expect(rule, 'the icon-dialect rule must exist').not.toBeNull()
    expect(rule![1]).toMatch(/color:\s*var\(--color-red\)/)
    expect(rule![1]).toMatch(/opacity:\s*1/)
  })

  it('reconnects through the shared .fbtn pill', () => {
    // The self-styled .terminal-reconnect-btn is exactly the drift the
    // empty-state guard exists to stop; the pill is the convention and
    // `fbtn-primary` marks the one main action.
    expect(terminalPanel).not.toContain('terminal-reconnect-btn')
    expect(terminalPanel).toMatch(
      /class="fbtn fbtn--lg fbtn-primary" data-action="terminal-reconnect"/,
    )
    // The panel draws its own pills, so it loads their stylesheet instead of
    // leaning on some other panel happening to be mounted.
    expect(terminalPanel).toContain("import '@/assets/modal-footer-btn.css'")
  })

  it('has the failure title in both locales', () => {
    // A locale edit can silently drop a referenced key; the overlay would
    // then render the raw key string as its title.
    expect(zh.terminal.errorTitle).toBeTruthy()
    expect(en.terminal.errorTitle).toBeTruthy()
  })
})
