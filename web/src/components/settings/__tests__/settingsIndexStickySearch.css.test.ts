import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * The settings search box must stay pinned to the top of the scrolling page.
 *
 * The index is a long list of category cards; the search box is the fast way
 * into it, so it must not scroll out of reach. jsdom has no CSS engine, so this
 * is a source-sniffing guard (same pattern as settingsHeaderAlignment.css.test.ts).
 * cwd differs between a bare `vitest` run (web/) and scripts/vitest-run.sh
 * (repo root), so probe both.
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

function styleBlock(sfc: string): string {
  const m = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)
  return m ? m[1] : ''
}

/** The declaration block of the first rule whose selector is exactly `.cls`. */
function baseRule(sfc: string, cls: string): string | null {
  const target = `.${cls}`
  for (const m of stripComments(styleBlock(sfc)).matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].trim() === target) return m[2]
  }
  return null
}

const settingsIndex = readWebFile('src/components/settings/SettingsIndex.vue')

describe('settings search box is pinned to the top', () => {
  it('sticks the search row to the top of the scroll container', () => {
    const decls = baseRule(settingsIndex, 'settings-index__search')
    expect(decls, '.settings-index__search rule must exist').not.toBeNull()
    expect(decls).toMatch(/position:\s*sticky/)
    expect(decls).toMatch(/top:\s*0/)
    // Above the cards it covers while they scroll underneath.
    expect(decls).toMatch(/z-index:\s*[1-9]/)
  })

  it('gives the sticky band an opaque background so rows cannot show through', () => {
    const decls = baseRule(settingsIndex, 'settings-index__search')
    expect(decls).not.toBeNull()
    expect(decls).toMatch(/background:\s*var\(--panel-page-bg\)/)
  })

  it('spans the page padding, so the band reaches both edges of the scrollport', () => {
    // Without the negative margins the band stops at the padding edge and cards
    // sliding under it peek through the gutter.
    const decls = baseRule(settingsIndex, 'settings-index__search')
    expect(decls).not.toBeNull()
    expect(decls).toMatch(/margin:\s*calc\(-1 \* var\(--space-4\)\)\s+calc\(-1 \* var\(--space-4\)\)/)
  })
})
