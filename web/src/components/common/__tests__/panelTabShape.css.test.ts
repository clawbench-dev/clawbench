import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * One shape for every panel tab bar: a tab is a tab, not the whole strip.
 *
 * The stats / terminal / forge / git-manage bars all draw the same thing — a
 * label row with a tinted background and a bottom accent line on the active
 * tab. They used to fill the bar edge to edge with square corners, so the tabs
 * read as one solid band. The shared shape now leaves a little air above the
 * tab and rounds only its top corners (bottom stays flush so the accent line
 * sits on the bar's edge).
 *
 * jsdom has no CSS engine, so this is a source-sniffing guard, the same
 * pattern as the other *.css.test.ts files.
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

/** The declaration block of the first rule whose selector is exactly `.cls`. */
function baseRule(css: string, cls: string): string | null {
  const target = `.${cls}`
  for (const m of stripComments(css).matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].trim() === target) return m[2]
  }
  return null
}

const BARS: Array<[string, string]> = [
  ['src/components/stats/StatsTabHost.vue', 'stats-tab'],
  ['src/components/terminal/TerminalPanelContent.vue', 'terminal-tab'],
  ['src/components/forge/ForgePanelContent.vue', 'forge-tab'],
  ['src/components/git/GitManageContent.vue', 'manage-tab'],
]

describe('panel tab bars share one tab shape', () => {
  for (const [file, cls] of BARS) {
    it(`${cls} leaves air above and rounds only its top corners`, () => {
      const decls = baseRule(readWebFile(file), cls)
      expect(decls, `.${cls} rule must exist in ${file}`).not.toBeNull()
      // Air above: the tab no longer fills the bar's full height.
      expect(decls, `.${cls} must leave a top gap`).toMatch(/margin-top:\s*var\(--space-/)
      // Top-only radius: the bottom stays flush with the bar's accent line.
      expect(decls, `.${cls} must round its top corners only`).toMatch(
        /border-radius:\s*var\(--radius-sm\)\s+var\(--radius-sm\)\s+0\s+0/,
      )
    })
  }
})
