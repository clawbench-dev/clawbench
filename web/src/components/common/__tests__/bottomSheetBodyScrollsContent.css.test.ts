import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: a sheet / modal body scrolls its content, it never squashes it.
 *
 * `.bs-body` and `.modal-body` are flex columns (`overflow-y: auto`). A plain
 * block child has `flex-basis: auto` (its content height) and the default
 * `flex-shrink: 1`, so a child taller than the body gets compressed to the
 * body's height while its content keeps painting below — the box (and any
 * background it paints) ends halfway down the scroll area.
 *
 * That is exactly what happened on the agent settings page opened as a drawer:
 * `.settings-agent-detail` paints `--panel-page-bg` with `min-height: 100%`,
 * was squashed to the drawer body's height, and the lower half of the page fell
 * through to the panel's `--bg-secondary`. Measured in Chromium at 390×844:
 * detail box 725px tall against 1024px of content. jsdom has no layout engine,
 * so the assertion is on the CSS contract (same approach as
 * commitDetailScroll.css.test.ts).
 */

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** Declarations of every rule whose selector list contains `selector`. */
function rulesFor(css: string, selector: string): string[] {
  const found: string[] = []
  for (const m of stripComments(css).matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const selectors = m[1].split(',').map((s) => s.trim().replace(/\s+/g, ' '))
    if (selectors.includes(selector)) found.push(m[2])
  }
  return found
}

const cardCss = readWebFile('src/assets/modal-card.css')

describe('sheet and modal bodies do not shrink their content', () => {
  it.each([
    ['.bs-panel > .bs-body > *', 'the BottomSheet body (narrow drawer and wide card)'],
    ['.modal-body > *', 'the ModalDialog body'],
  ])('sets flex-shrink: 0 on direct children of %s', (selector) => {
    const decls = rulesFor(cardCss, selector)
    expect(decls.length, `${selector} rule must exist`).toBeGreaterThan(0)
    expect(
      decls.join(';'),
      `${selector} must not let the flex column squash its children (${selector})`,
    ).toMatch(/flex-shrink:\s*0\b/)
  })

  it('keeps the sheet body itself scrollable', () => {
    // The children keep their height because the body scrolls instead. If a
    // later edit flips the body back to overflow: hidden, the content would be
    // clipped rather than scrolled.
    const body = [
      ...rulesFor(cardCss, '.bs-overlay.bs-overlay-wide-auto .bs-body'),
      ...rulesFor(cardCss, '.modal-body'),
    ].join(';')
    expect(body).toMatch(/overflow-y:\s*auto/)
  })

  it('the agent settings page still stretches to fill a short drawer', () => {
    // flex-shrink: 0 alone would leave the page only as tall as its content;
    // min-height: 100% is what makes a short page paint the whole sheet.
    const sfc = readWebFile('src/components/settings/SettingsAgentDetail.vue')
    const style = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)?.[1] ?? ''
    const decls = rulesFor(style, '.settings-agent-detail').join(';')
    expect(decls).toMatch(/min-height:\s*100%/)
    expect(decls).toMatch(/background:\s*var\(--panel-page-bg\)/)
  })
})
