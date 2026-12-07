import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Guards: the commit-detail overlay must SCROLL its content, never clip it.
 *
 * Both of these were real bugs, and neither is catchable by a jsdom mount —
 * jsdom does no layout, so a box squeezed to 0px or a body cut off by a
 * max-height looks perfectly fine there. The assertions are therefore about
 * the CSS contracts that make the scroll possible:
 *
 *   1. the message body is not capped or faded (a commit's paragraphs are the
 *      thing the user opened the card to read; the shell scrolls instead),
 *   2. the card body scrolls inside the card's max-height,
 *   3. the drawer's `.bs-body` scrolls inside BottomSheet's capped panel.
 *
 * Measured in Chromium at 390×844 before the fix: the drawer body had
 * scrollHeight 867 against clientHeight 765 with `overflow: hidden` in the
 * narrow drawer, and the message was clipped at 5.2em.
 */

// The runner may be started from the repo root or from web/ (npm test cds to
// the root, a bare `npx vitest` from web/), so resolve against whichever
// directory actually holds the sources.
function repoRoot(): string {
  for (const base of [process.cwd(), resolve(process.cwd(), '..')]) {
    if (readSafe(resolve(base, 'web/src/components/git/CommitDetailContent.vue'))) return base
  }
  throw new Error('cannot locate the repo root from ' + process.cwd())
}

function readSafe(path: string): string | null {
  try {
    return readFileSync(path, 'utf-8')
  } catch {
    return null
  }
}

const ROOT = repoRoot()

function read(rel: string): string {
  return readFileSync(resolve(ROOT, rel), 'utf-8')
}

/** Body of the first `selector { … }` rule in a stylesheet, comments stripped. */
function ruleBody(css: string, selector: string): string {
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const idx = clean.indexOf(`${selector} {`)
  expect(idx, `rule ${selector} not found`).toBeGreaterThan(-1)
  const start = clean.indexOf('{', idx) + 1
  const end = clean.indexOf('}', start)
  return clean.slice(start, end)
}

const contentCss = read('web/src/components/git/CommitDetailContent.vue')
const popoverCss = read('web/src/components/git/CommitDetailPopover.vue')

describe('commit detail — the message body is not clipped', () => {
  it('declares no max-height, no overflow cut and no fade mask on the body', () => {
    const body = ruleBody(contentCss, '.cdp-message')

    // Each of these hides the tail of a long commit message with no way to
    // reach it. The shells scroll instead (asserted below).
    expect(body).not.toMatch(/max-height/)
    expect(body).not.toMatch(/mask-image/)
    expect(body).not.toMatch(/overflow:\s*hidden/)
    // The paragraphs the author wrote are meaningful: keep the newlines.
    expect(body).toMatch(/white-space:\s*pre-wrap/)
  })
})

describe('commit detail — both shells scroll their content', () => {
  it('lets the floating card body scroll inside the card max-height', () => {
    const card = ruleBody(popoverCss, '.commit-detail-pop')
    // A capped card is only usable if the body inside it scrolls.
    expect(card).toMatch(/max-height/)
    expect(card).toMatch(/display:\s*flex/)
    expect(card).toMatch(/flex-direction:\s*column/)

    const body = ruleBody(popoverCss, '.cdp-body')
    expect(body).toMatch(/overflow-y:\s*auto/)
    expect(body).toMatch(/min-height:\s*0/)
  })

  it('lets the drawer body scroll inside the capped panel', () => {
    // Non-scoped block: BottomSheet renders in a Teleport, so a scoped rule
    // could not reach .bs-body's ancestors.
    const drawerBody = ruleBody(popoverCss, '.bs-panel.commit-detail-sheet-panel > .bs-body')
    expect(drawerBody).toMatch(/overflow-y:\s*auto/)
    expect(drawerBody).toMatch(/min-height:\s*0/)

    const panel = ruleBody(popoverCss, '.bs-panel.commit-detail-sheet-panel')
    // Content-sized but capped, which is what gives the body a scroll range.
    expect(panel).toMatch(/max-height:\s*100%/)
  })
})
