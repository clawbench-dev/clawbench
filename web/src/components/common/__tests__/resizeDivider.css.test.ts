import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Guard tests for the shared resize-divider stylesheet.
 *
 * WHY THIS FILE EXISTS
 * The two draggable pane separators (SplitDivider.vue, TocDock.vue) used to
 * carry copy-pasted copies of the line rules, and the copies drifted: the
 * expanded band narrowed its inner line to a crisp 2px centre stripe for
 * `:active`/`--dragging`, but the desktop-only `:hover` state was added later
 * and never got that rule. Hovering on a PC therefore left the line at
 * `inset: 0` — it filled the whole 12px band while the accent rule recoloured
 * it fully opaque, i.e. a solid 12px block. Touch never hovers, so it looked
 * correct there, which is exactly how the bug survived.
 *
 * The rules now live in one file. These tests pin the invariants that the
 * duplication broke:
 *   1. every trigger of a state declares the SAME declarations (byte-for-byte
 *      after whitespace normalisation), so a trigger cannot be tinted without
 *      also being narrowed;
 *   2. `:hover` is confined to a `(hover: hover)` block, so a touch tap cannot
 *      leave a sticky tint behind;
 *   3. both components import this file and neither re-declares the line rules.
 *
 * jsdom has no CSS engine, so these are source-sniffing tests — the same
 * pattern designTokens.css.test.ts and flashReducedMotion.css.test.ts use.
 */

/** Read a source file, probing both cwds (bare `vitest` runs from web/,
 *  scripts/vitest-run.sh runs from the repo root). */
function readFromRepo(relPath: string): string {
  for (const base of [process.cwd(), resolve(process.cwd(), 'web')]) {
    try {
      return readFileSync(resolve(base, relPath), 'utf8')
    } catch {
      // try the next candidate
    }
  }
  throw new Error(relPath + ' not found from cwd: ' + process.cwd())
}

const css = readFromRepo('src/assets/resize-divider.css')

/** Comment-free copy for assertions that must not be fooled by prose (the file
 *  documents the very selectors it defines). */
const cssCode = css.replace(/\/\*[\s\S]*?\*\//g, '')

function norm(s: string): string {
  return s.replace(/\s+/g, ' ').trim()
}

/**
 * Parse `selector { declarations }` pairs. At-rule preludes are skipped so the
 * rules nested in a `@media` block are captured under their own clean
 * selector — which is what the parity assertions compare.
 */
function parseRules(source: string): Array<{ selector: string; decls: string }> {
  const rules: Array<{ selector: string; decls: string }> = []
  const re = /([^{}]+)\{([^{}]*)\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(source)) !== null) {
    const selector = m[1].trim()
    if (selector.startsWith('@')) continue
    rules.push({ selector, decls: m[2].trim() })
  }
  return rules
}

const RULES = parseRules(cssCode)

/** Every declaration block whose selector list contains `selector`. */
function declsOf(selector: string): string[] {
  const wanted = norm(selector)
  return RULES
    .filter((r) => norm(r.selector).split(',').map((s) => s.trim()).includes(wanted))
    .map((r) => norm(r.decls))
}

/**
 * Assert every selector resolves to one identical declaration block, and return
 * that normalised block. This is the anti-drift assertion: a trigger added
 * without the others (the exact shape of the hover bug) fails here.
 */
function expectIdenticalDecls(...selectors: string[]): string {
  const [first, ...rest] = selectors
  const base = declsOf(first)
  expect(base, `${first} must be declared exactly once`).toHaveLength(1)
  for (const selector of rest) {
    expect(declsOf(selector), `${selector} must declare the same as ${first}`).toEqual(base)
  }
  return base[0]
}

describe('resize-divider.css — resting line', () => {
  it('fills its host so the line thickness is the host width', () => {
    // Centring a 1px line inside a wider host leaves an uneven gap either side
    // that reads as stray padding. Both consumers now use a 1px host (3px for
    // SplitDivider under `pointer: coarse`); TocDock used to be 6px, which
    // painted a 6x-too-thick grey bar. The thin axis is an explicit `100%` (not
    // `inset: 0`) so it can take part in the release transition — `auto` is not
    // interpolatable, which is what produced the release flash.
    const base = declsOf('.resize-divider__line')
    expect(base).toHaveLength(1)
    expect(base[0]).not.toContain('50%')
    expect(base[0]).not.toContain('transform')
    // A fixed thickness would reintroduce the gap on the wider hosts.
    expect(base[0]).not.toMatch(/\b(width|height):\s*1px/)

    for (const [orientation, axis] of [['vertical', 'width'], ['horizontal', 'height']]) {
      const resting = declsOf(`.resize-divider[aria-orientation='${orientation}'] .resize-divider__line`)
      expect(resting, `${orientation} resting rule must exist`).toHaveLength(1)
      expect(resting[0], `${orientation} must fill the host on its thin axis`)
        .toContain(`${axis}: 100%`)
      expect(resting[0], `${orientation} must not use inset:0 on the thin axis`)
        .not.toMatch(new RegExp(`${axis}:\\s*auto`))
    }
  })

  it('keeps both hosts at a 1px resting width', () => {
    // The rendered line IS the host width, so a host wider than 1px paints a
    // proportionally thick separator. TocDock shipped at 6px and read as a
    // 6px-thick bar next to the 1px `--border-color` separators everywhere else
    // (FileHeader, dock header, SplitDivider). Guard the number at the source:
    // widening the host is the regression, not a styling detail.
    //
    // TocDock no longer has a host of its own — it renders the shared
    // SplitDivider (see the single-source-of-truth block below), so the 1px
    // gutter token is the only place the resting width is declared.
    const split = readFromRepo('src/components/common/SplitDivider.vue')
    const splitStyle = split.slice(split.indexOf('<style scoped>'))
    expect(splitStyle, 'SplitDivider keeps the shared 1px gutter token')
      .toMatch(/\.split-view__divider--horizontal\s*\{[^}]*width:\s*var\(--split-gutter,\s*1px\)/)
  })

  it('transitions the line geometry, not just its colour', () => {
    // Regression: the host animates width/height/margin over --duration-base but
    // the line only transitioned `background`. On drag release the `--expanded`
    // class is dropped, so the line snapped to its new thickness while the host
    // was still animating back down and the colour was still fading out of
    // accent — a wrong-thickness accent bar for a frame.
    const base = declsOf('.resize-divider__line')
    const transition = base[0].match(/transition:([^;]+)/)
    expect(transition, 'the line must declare a transition').not.toBeNull()
    const t = transition![1]
    expect(t, 'line transition must include its thin axis (width)').toContain('width')
    expect(t, 'line transition must include its thin axis (height)').toContain('height')
  })
})

describe('resize-divider.css — highlighted state cannot drift between triggers', () => {
  // The bug this file replaces: `:active`/`--dragging` styled the line and
  // `:hover` was bolted on separately, so the two states could diverge.
  it('keeps the accent colour identical across :active / --expanded / :hover', () => {
    const decls = expectIdenticalDecls(
      '.resize-divider:active .resize-divider__line',
      '.resize-divider--expanded .resize-divider__line',
      '.resize-divider:hover .resize-divider__line',
    )
    expect(decls).toBe(norm('background: var(--accent-color, #0066cc);'))
  })

  it('highlights with the line alone — no tinted band is painted', () => {
    // The highlight used to be a 12px tinted band behind a 2px centre stripe.
    // That band straddles the divider's edge and lapped over the scrollbar
    // of the adjacent pane. The highlight is now the line itself: the host
    // grows 1px → 2px and the shared line fills it, so the shared stylesheet
    // must NOT paint any `background` on the host, nor narrow the line with a
    // centring offset.
    expect(cssCode).not.toMatch(/color-mix/)
    expect(cssCode).not.toContain('calc((100% - 2px) / 2)')
    // The line keeps filling its host in every state, so its thin axis stays
    // `100%` — no state-specific width/height re-declaration.
    for (const sel of [
      '.resize-divider:active .resize-divider__line',
      '.resize-divider--expanded .resize-divider__line',
      '.resize-divider:hover .resize-divider__line',
    ]) {
      expect(declsOf(sel)[0], `${sel} must only recolour the line`).not.toMatch(/\b(width|height):/)
    }
  })

  it('selects the line axis from aria-orientation', () => {
    // The two consumers name their own orientation inversely (SplitDivider's
    // 'horizontal' means side-by-side; TocDock's 'vertical' means a vertical
    // line), so the ARIA attribute — which always describes the separator line
    // itself — is the only reliable signal.
    expect(cssCode).toMatch(/\[aria-orientation='vertical'\]/)
    expect(cssCode).toMatch(/\[aria-orientation='horizontal'\]/)
  })
})

describe('resize-divider.css — hover is gated on a real pointer', () => {
  it('declares every :hover rule inside a (hover: hover) block', () => {
    // A touch tap leaves a sticky `:hover` behind; ungated, it would keep the
    // line accent-coloured after the drag ends.
    const marker = '@media (hover: hover)'
    expect(cssCode).toContain(marker)
    const hoverBlock = cssCode.slice(cssCode.indexOf(marker))
    expect(hoverBlock).toContain('.resize-divider:hover .resize-divider__line')
    expect(cssCode.slice(0, cssCode.indexOf(marker))).not.toContain(':hover')
  })
})

describe('resize-divider.css — single source of truth', () => {
  it('is imported by SplitDivider, the only consumer of the shared stylesheet', () => {
    const src = readFromRepo('src/components/common/SplitDivider.vue')
    expect(src, 'SplitDivider must import the shared stylesheet')
      .toContain("@import '@/assets/resize-divider.css'")
  })

  it('is not re-declared inside SplitDivider', () => {
    // Re-adding line rules to a component is how copies drift apart in the
    // first place — the shared file must stay the only definition.
    const src = readFromRepo('src/components/common/SplitDivider.vue')
    const start = src.indexOf('<style scoped>')
    const scoped = src.slice(start, src.indexOf('</style>', start))
    expect(scoped, 'SplitDivider must not re-declare the shared line rules')
      .not.toContain('resize-divider__line')
  })

  it('TocDock reuses SplitDivider instead of re-implementing the divider', () => {
    // TocDock used to carry its own host geometry (1px absolute box, its own
    // `::before` grab band, its own highlight rules, z-index: 5, and no
    // `(pointer: coarse)` thickening). It now renders the shared control, so
    // the resting width, hover/drag highlight, touch grab band and z-index are
    // identical to every other divider by construction.
    const src = readFromRepo('src/components/file/TocDock.vue')
    expect(src, 'TocDock must import the shared SplitDivider')
      .toContain("import SplitDivider from '@/components/common/SplitDivider.vue'")
    expect(src, 'TocDock must render SplitDivider')
      .toMatch(/<SplitDivider[\s\S]*?class="toc-dock-divider"[\s\S]*?@dragmove="onDragMove"/)
    expect(src, 'TocDock must not re-implement the divider drag or its line')
      .not.toContain('setPointerCapture')
    expect(src, 'TocDock must not re-import the shared stylesheet')
      .not.toContain("@import '@/assets/resize-divider.css'")
    // Only the placement on the dock's edge is TocDock's own — no width, no
    // cursor, no z-index, no highlight rules, no grab band.
    const start = src.indexOf('<style scoped>')
    const scoped = src.slice(start, src.indexOf('</style>', start))
    const rule = scoped.match(/\.toc-dock-divider\s*\{([^}]*)\}/)
    expect(rule, '.toc-dock-divider placement rule must exist').not.toBeNull()
    expect(rule![1], 'TocDock must not override the shared resting width')
      .not.toMatch(/\bwidth\s*:/)
    expect(rule![1], 'TocDock must not override the shared z-index')
      .not.toMatch(/z-index\s*:/)
    expect(scoped, 'TocDock must not restate the grab band or the highlight')
      .not.toMatch(/\.toc-dock-divider(:active|:hover|\.resize-divider--expanded|::before)/)
  })

  /**
   * The HOST geometry can't be shared: SplitDivider grows symmetrically around
   * a 1px flex item with `margin: 0 -0.5px`. What CAN be enforced is that the
   * host declares it ONCE for all three triggers — `:active`, `--expanded` and
   * `:hover`. Declaring it separately per trigger is exactly how the line rules
   * drifted, and the next drift would look the same.
   */
  function geometryOf(block: string): string {
    return norm(
      block
        .split(';')
        .filter((d) => /^\s*(width|height|margin|margin-left|margin-top|margin-bottom)\s*:/.test(d))
        .join(';'),
    )
  }

  /** Collapse the selector list of a scoped SFC rule into its parts. Comments
   *  are stripped first — the SFCs are heavily commented, and an unstripped
   *  comment would be absorbed into the preceding selector's text. */
  function scopedRules(src: string): Array<{ selectors: string[]; decls: string }> {
    const style = src
      .slice(src.indexOf('<style scoped>'))
      .replace(/\/\*[\s\S]*?\*\//g, '')
    return [...style.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
      .filter((m) => !m[1].trim().startsWith('@'))
      .map((m) => ({
        selectors: norm(m[1]).split(',').map((s) => s.trim()),
        decls: m[2].trim(),
      }))
  }

  it.each([
    ['src/components/common/SplitDivider.vue', 'split-view__divider--horizontal'],
    ['src/components/common/SplitDivider.vue', 'split-view__divider--vertical'],
  ])('%s: %s declares its highlight geometry once per trigger', (rel, cls) => {
    const src = readFromRepo(rel)
    const isTrigger = (s: string) =>
      s.includes(':active') || s.includes('--expanded') || s.includes(':hover')

    // Bucket every triggering selector by (positioning variant, trigger). The
    // variant is whatever precedes the class token — for TocDock the
    // left-docked edge is a real variant that legitimately offsets the other
    // way, so parity is required within a variant, not across variants.
    const buckets: Record<string, Record<string, string[]>> = {}
    for (const rule of scopedRules(src)) {
      for (const sel of rule.selectors) {
        if (!sel.includes(cls) || !isTrigger(sel)) continue
        const variant = sel.slice(0, sel.indexOf(cls)).trim()
        const trigger = [':active', '--expanded', ':hover'].find((t) => sel.includes(t))!
        buckets[variant] ??= {}
        buckets[variant][trigger] ??= []
        buckets[variant][trigger].push(geometryOf(rule.decls))
      }
    }

    const variants = Object.keys(buckets)
    expect(variants.length, `${cls} must have highlight rules`).toBeGreaterThan(0)

    for (const [variant, byTrigger] of Object.entries(buckets)) {
      const where = `${cls}${variant ? ` (${variant})` : ''}`
      // Each trigger present must declare the same geometry as the others.
      const seen = Object.entries(byTrigger)
      for (const [trigger, blocks] of seen) {
        for (const b of blocks) {
          expect(b, `${where}: ${trigger} highlight geometry must match the other triggers`)
            .toBe(seen[0][1][0])
        }
      }
      // All three triggers must be covered — a missing one is the hover bug.
      expect(Object.keys(byTrigger).sort(), `${where} must cover every trigger`)
        .toEqual(['--expanded', ':active', ':hover'])
    }
  })

  it.each([
    ['src/components/common/SplitDivider.vue', 'split-view__divider'],
  ])('%s: %s paints no tinted band on the host', (rel, cls) => {
    // Regression: the highlight used to be a 12px tinted band behind a 2px
    // centre stripe. The band straddles the divider's edge and lapped over the
    // scrollbar of the adjacent pane, hiding it. The highlight is now the
    // line itself (the host grows 1px → 2px, the shared line fills it), so the
    // host must declare NO background in any trigger state — a reintroduced
    // `color-mix(...)` band is the exact regression.
    const src = readFromRepo(rel)
    const bandRules = scopedRules(src).filter((r) =>
      r.selectors.some((s) => s.includes(cls) && (s.includes(':active') || s.includes('--expanded') || s.includes(':hover'))),
    )
    expect(bandRules.length, `${cls} must declare highlight rules`).toBeGreaterThan(0)
    const tints = bandRules
      .flatMap((r) => [...r.decls.matchAll(/background\s*:\s*([^;]+)/g)].map((m) => m[1].trim()))
    expect(tints, `${cls}: the host must not paint a band`).toEqual([])
  })
})
