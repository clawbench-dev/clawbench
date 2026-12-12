import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * The agent detail page's two action rows must wrap instead of overflowing.
 *
 * Reported on a phone: the bottom row (copy / reinstall / disable / delete)
 * ran off the right edge and the delete button was clipped, and the whole page
 * gained a horizontal scrollbar. Both rows are flex rows of `.fbtn` pills, and
 * `.fbtn` is `white-space: nowrap` + `flex-shrink: 0`, so the row's min-content
 * width is the sum of every label — wider than a narrow viewport.
 *
 * `flex-wrap: wrap` alone is not enough: `flex: 1` expands to `flex-basis: 0%`,
 * and wrapping is decided from the base size, so a 0 basis keeps every button
 * on one line (still overflowing). The basis must be `auto` for the row to
 * break onto a second line.
 *
 * jsdom has no CSS engine, so this is a source check (same pattern as
 * settingsHeaderAlignment.css.test.ts). cwd differs between a bare `vitest`
 * run (web/) and scripts/vitest-run.sh (repo root), so probe both.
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
  return m ? stripComments(m[1]) : ''
}

/** The first rule whose selector list contains `selector`. */
function ruleFor(css: string, selector: string): string | null {
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].includes(selector)) return m[2]
  }
  return null
}

const detail = styleBlock(readWebFile('src/components/settings/SettingsAgentDetail.vue'))

const ROWS = [
  'settings-agent-detail__actions',
  'settings-agent-detail__selftest-actions',
]

const BUTTONS = [
  'settings-agent-detail__action-btn',
  'settings-agent-detail__delete-btn',
  'settings-agent-detail__selftest-btn',
]

describe('agent detail action rows', () => {
  it.each(ROWS)('.%s wraps its pills', (cls) => {
    const decls = ruleFor(detail, `.${cls}`)
    expect(decls, `.${cls} rule must exist`).not.toBeNull()
    expect(decls, `.${cls} must allow wrapping`).toMatch(/flex-wrap:\s*wrap/)
  })

  it.each(BUTTONS)('.%s keeps its natural width', (cls) => {
    // `flex: 1` (= 1 1 0%) both stretches every label to the same width and
    // never wraps (wrapping is decided from the basis). Settings action rows
    // are content-sized pills, like the app detail page's start/stop/delete row.
    const decls = ruleFor(detail, `.${cls}`)
    expect(decls, `.${cls} rule must exist`).not.toBeNull()
    expect(decls, `.${cls} must not stretch`).toMatch(/flex:\s*0 0 auto/)
    expect(decls, `.${cls} must not fall back to flex: 1`).not.toMatch(/flex:\s*1\s*;/)
  })
})
