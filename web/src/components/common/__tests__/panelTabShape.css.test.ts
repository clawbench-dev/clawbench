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
  // One shared implementation (PanelTabBar) now serves every panel bar that
  // used to carry its own copy: stats / forge / git management / port mapping
  // / the file overlay's empty state. The terminal bar still has its own
  // richer tab (title + unread dot + per-tab menu) and keeps the same shape.
  ['src/components/common/PanelTabBar.vue', 'panel-tab'],
  ['src/components/terminal/TerminalPanelContent.vue', 'terminal-tab'],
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

  /**
   * Hover vs. active contrast: hover was `--bg-tertiary`, which measured too
   * close to the active fill (8–12% text-primary) in the dark themes — the
   * two states blurred together. Hover now uses HALF the active tint, derived
   * from the same recipe the session rows use. --bg-tertiary is not a
   * reliable "one step" ramp across the 36 themes (see designTokens.css.test).
   */
  const HOVER_TINTS: Record<string, number> = {
    'panel-tab': 4,
    'terminal-tab': 4,
  }

  for (const [file, cls] of BARS) {
    it(`${cls} hover sits clearly below its active fill`, () => {
      const src = readWebFile(file)
      const hover = src.match(new RegExp(`\\.${cls}:hover\\s*\\{([^}]*)\\}`))
      expect(hover, `.${cls}:hover rule must exist`).not.toBeNull()
      const bg = hover![1].match(/background:\s*([^;]+);/)
      expect(bg, `${cls}:hover must declare a background`).not.toBeNull()
      // The tint is derived from text-primary (correct by construction across
      // themes), never a fixed background step.
      expect(bg![1]).toContain('color-mix(in srgb, var(--text-primary)')
      expect(bg![1]).not.toContain('--bg-tertiary')
      // And it is half (or less) of the tab's own active fill, so the two
      // states stay visually distinct.
      const tint = Number(bg![1].match(/var\(--text-primary\)\s*(\d+)%/)?.[1])
      const activeSrc = src.match(new RegExp(`\\.${cls}\\.active\\s*\\{([^}]*)\\}`))?.[1] ?? ''
      const activeTint = Number(activeSrc.match(/var\(--text-primary\)\s*(\d+)%/)?.[1] ?? 0)
      expect(tint, `${cls} hover tint must be <= half the active tint`).toBeLessThanOrEqual(
        activeTint / 2,
      )
      expect(tint).toBe(HOVER_TINTS[cls])
    })
  }
})
