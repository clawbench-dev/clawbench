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
// The card box is the shared anchored-card shell (the file quick-preview is the
// other consumer), so the size/height cap is read from there.
const shellCss = read('web/src/assets/anchored-card.css')

describe('commit detail — the message body is not clipped', () => {
  it('declares no max-height, no overflow cut and no fade mask on the body', () => {
    const body = ruleBody(contentCss, '.cdp-message')

    // Each of these hides the tail of a long commit message with no way to
    // reach it. The shells scroll instead (asserted below).
    expect(body).not.toMatch(/max-height/)
    expect(body).not.toMatch(/mask-image/)
    expect(body).not.toMatch(/overflow:\s*hidden/)
  })

  it('renders the body as Markdown instead of one pre-wrapped text blob', () => {
    // The body is Markdown by convention. `white-space: pre-wrap` on the
    // container is the signature of the old plain-text rendering: it also
    // disables the block layout that turns `- item` into a list.
    expect(ruleBody(contentCss, '.cdp-message')).not.toMatch(/white-space:\s*pre-wrap/)
    expect(contentCss).toMatch(/class="cdp-message markdown-body" v-html="bodyHtml"/)

    // And the panel in the history view renders it the same way, through the
    // same helper — the two surfaces must not disagree on how a body looks.
    const meta = read('web/src/components/git/GitCommitMeta.vue')
    expect(meta).toMatch(/class="diff-meta-value diff-meta-body markdown-body" v-html="bodyHtml"/)
    expect(meta).toMatch(/from '@\/utils\/commitMessage\.ts'/)

    // Both drop the page-sized markdown-body framing (centred, 900dp, padded).
    expect(ruleBody(contentCss, '.cdp-message')).toMatch(/padding:\s*0/)
    expect(ruleBody(meta, '.diff-meta-body')).toMatch(/padding:\s*0/)
  })
})

describe('commit detail — both shells scroll their content', () => {
  it('lets the floating card body scroll inside the card max-height', () => {
    const card = ruleBody(shellCss, '.anchored-card')
    // A capped card is only usable if the body inside it scrolls.
    expect(card).toMatch(/max-height/)
    expect(card).toMatch(/display:\s*flex/)
    expect(card).toMatch(/flex-direction:\s*column/)

    // And the card must not restate the box: two declarations is how the
    // commit card and the file preview drifted apart in the first place.
    expect(popoverCss).not.toMatch(/\.commit-detail-pop\s*\{[^}]*max-height/)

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

describe('commit detail — the card reuses the quick preview, it does not copy it', () => {
  it('is the shared anchored-card shell, and the file preview is the other user', () => {
    // Both cards are the same box: one declaration, two consumers.
    expect(popoverCss).toMatch(/class="anchored-card/)
    expect(popoverCss).toMatch(/assets\/anchored-card\.css/)

    const preview = read('web/src/components/file/CodeLinkPreview.vue')
    expect(preview).toMatch(/class="code-link-preview-floating anchored-card"/)
    expect(preview).toMatch(/assets\/anchored-card\.css/)
  })

  it("positions itself with the preview's own placement function", () => {
    // Four quadrants + safe-area clamp, shared. A second implementation is how
    // the two cards came to move differently for the same click.
    expect(popoverCss).toMatch(/import \{[^}]*placeNearAnchor[^}]*\} from '@\/utils\/codeLinkPreview'/)
    // ...and the card must not re-derive coordinates by hand any more.
    expect(popoverCss).not.toMatch(/EDGE_MARGIN/)
    expect(popoverCss).not.toMatch(/ANCHOR_GAP/)
  })

  it('uses the preview header/button classes rather than its own', () => {
    expect(popoverCss).toMatch(/class="code-preview-header commit-detail-head"/)
    expect(popoverCss).toMatch(/class="code-preview-btn"/)
    // The old bespoke header/close-button rules are gone.
    expect(popoverCss).not.toMatch(/\.cdp-close-btn/)
    expect(popoverCss).not.toMatch(/\.cdp-head\s*\{/)
  })
})

describe('commit detail — drag/resize come from the same place as the preview', () => {
  it('uses the shared anchored-card mechanics instead of its own', () => {
    // Both cards import the one composable that owns drag, resize and the
    // inline box. A second copy is exactly how "the file preview can be dragged
    // but the commit card cannot" happened.
    expect(popoverCss).toMatch(/from '@\/composables\/useAnchoredCard'/)
    const preview = read('web/src/components/file/CodeLinkPreview.vue')
    expect(preview).toMatch(/from '@\/composables\/useAnchoredCard'/)

    // Neither component may re-declare the mechanics.
    expect(popoverCss).not.toMatch(/MIN_CARD_WIDTH/)
    expect(preview).not.toMatch(/MIN_CARD_WIDTH/)
  })

  it('gives the card the preview resize grip, not a look-alike', () => {
    expect(popoverCss).toMatch(/class="code-preview-resize-grip"/)
    expect(popoverCss).toMatch(/@pointerdown="onResizePointerDown"/)
  })
})
