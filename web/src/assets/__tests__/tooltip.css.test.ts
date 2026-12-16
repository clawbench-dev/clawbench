import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guards for the shared tooltip chip's colour recipe (`src/assets/tooltip.css`).
 *
 * The first cut INVERTED the chip — `--text-bold` as the fill with
 * `--bg-primary` as the text — which guaranteed contrast in every theme but
 * read as a white box on all 20 dark themes. A tooltip is part of the interface,
 * not a system callout, so it has to follow the theme.
 *
 * The recipe now lifts the theme's own surface toward its own text colour:
 *
 *   --tip-chip-bg: color-mix(in srgb, var(--text-primary) 8%, var(--bg-primary));
 *
 * Two things this pins, both of which the previous attempt got wrong:
 *   1. the fill must be a MIX of theme tokens, never `--bg-elevated` /
 *      `--bg-tertiary` (design-guide red line 4: 15 of 36 themes put those
 *      within 1.12 of `--bg-primary`, and github-light has `--bg-elevated`
 *      identical to it — the chip dissolves into the page), and never a
 *      hard-coded colour;
 *   2. the arrow must use the SAME custom property as the chip, so retuning the
 *      fill cannot leave a stale arrow behind.
 *
 * jsdom cannot resolve `color-mix()` or `var()`, so — like the other CSS guards
 * in this folder — the assertions read the stylesheet source.
 */

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

const tooltipCss = stripComments(readWebFile('src/assets/tooltip.css'))

/** The declaration block of the first rule whose selector list contains `selector`. */
function declarationsFor(css: string, selector: string): string {
  for (const m of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const selectors = m[1].split(',').map(s => s.trim())
    if (selectors.includes(selector)) return m[2]
  }
  return ''
}

const chip = declarationsFor(tooltipCss, '.tip-chip')
const arrow = declarationsFor(tooltipCss, '.tip-chip-arrow')

describe('the tooltip chip follows the theme', () => {
  it('derives its fill by mixing the theme text colour into the page colour', () => {
    // The mix direction is right by construction in every theme: dark themes
    // get a slightly lighter dark chip, light themes a slightly darker light
    // one. Measured across all 36 themes, `--text-bold` on this fill never
    // drops below 4.55:1.
    expect(chip, '.tip-chip must declare a fill').toMatch(/--tip-chip-bg:\s*color-mix\(/)
    expect(chip).toContain('var(--text-primary)')
    expect(chip).toContain('var(--bg-primary)')
    expect(chip).toMatch(/background:\s*var\(--tip-chip-bg\)/)
  })

  it('never inverts the chip (the white-on-dark-theme regression)', () => {
    // `--text-bold` is the TEXT colour. Using it as the fill is exactly the
    // bug: it paints a light box on every dark theme.
    expect(chip, 'the fill must not be --text-bold').not.toMatch(
      /background:\s*var\(--text-bold\)/,
    )
    expect(chip, 'the text must not be the page colour').not.toMatch(
      /color:\s*var\(--bg-primary\)/,
    )
    expect(chip, 'text colour must come from a text token').toMatch(
      /color:\s*var\(--text-(?:primary|bold|secondary)\)/,
    )
  })

  it('does not fall back to a fixed background step', () => {
    // Red line 4: neither `--bg-elevated` nor `--bg-tertiary` is a reliable
    // one-step ramp across the 36 themes.
    for (const bad of ['--bg-tertiary', '--bg-elevated']) {
      expect(chip, `${bad} is not a reliable one-step ramp across themes`).not.toContain(bad)
    }
  })

  it('outlines the chip so it stays readable where the fill sits close to the page', () => {
    // Worst case across the 36 themes: the fill is only 1.10:1 from the page.
    // The border + shadow are what define the edge, exactly like PopupMenu and
    // `.context-menu`.
    expect(chip).toMatch(/border:\s*1px solid var\(--border-color\)/)
    expect(chip).toMatch(/box-shadow:\s*var\(--shadow-md\)/)
  })

  it('paints the arrow with the chip’s own fill, not a second colour', () => {
    // One declaration of the fill, two consumers: the arrow cannot drift.
    expect(arrow, 'the arrow must use the shared fill property').toMatch(
      /background:\s*var\(--tip-chip-bg\)/,
    )
    expect(arrow, 'the arrow must not hard-code a colour').not.toMatch(/background:\s*(?:var\(--text-bold\)|#)/)
  })

  it('gives each placement its own visible arrow edge pair', () => {
    // A rotated square exposes two of its four edges, and which two depends on
    // the direction — so every placement must name its own border pair or the
    // arrow shows a seam across the chip's border.
    for (const place of ['top', 'bottom', 'left', 'right']) {
      const rule = declarationsFor(tooltipCss, `.tip-chip[data-place="${place}"] .tip-chip-arrow`)
      expect(rule, `the ${place} arrow rule must exist`).not.toBe('')
      const borders = rule.match(/border-(?:top|right|bottom|left):/g) ?? []
      expect(borders.length, `the ${place} arrow needs exactly two border edges`).toBe(2)
      expect(rule).toContain('var(--border-color)')
    }
  })
})

describe('the chip still carries the geometry contract', () => {
  it('stays a body-level fixed surface above other popovers', () => {
    expect(chip).toContain('position: fixed')
    expect(chip).toContain('z-index: var(--z-popover)')
  })

  it('scales every length through --dp', () => {
    // Geometry must follow the UI scale (fontDrivenScaling.test.ts); a bare px
    // here would make the chip the only control that ignores the setting.
    expect(chip).toContain('calc(5 * var(--dp))')
    expect(chip).toContain('calc(9 * var(--dp))')
    expect(chip).toContain('calc(240 * var(--dp))')
  })

  it('lets long explanations wrap instead of truncating them', () => {
    expect(chip).toMatch(/white-space:\s*normal/)
  })
})
