import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'
import { buildSwaggerSrcdoc } from '@/utils/swaggerHtml.ts'

/**
 * Guard: scrollbars keep the themed bar (no fallback to the native one with its
 * ▲/▼ arrow buttons) and the width has exactly ONE definition.
 *
 * PART 1 — the arrow-button regression.
 * Chromium 121+ changed how the standard `scrollbar-color` / `scrollbar-width`
 * properties interact with the legacy `::-webkit-scrollbar-*` pseudo-elements:
 * setting either one makes the engine IGNORE every webkit scrollbar rule for
 * that element. In `base.css` that silently undid two things at once:
 *
 *   - the custom bar's width (reverted to the ~15px native bar), and
 *   - `::-webkit-scrollbar-button { display: none }`, so the up/down arrow
 *     buttons came back — the exact symptom reported.
 *
 * The fix confines the standard properties to `@supports not
 * selector(::-webkit-scrollbar)` so they only reach engines without webkit
 * scrollbar pseudo-elements (Firefox), while Chromium keeps the custom bar.
 *
 * PART 2 — one definition.
 * The bar used to be copy-pasted into three documents (the app sheet, the
 * OpenAPI iframe, the markdown export) and they drifted: changing the width
 * meant editing three files and three sets of guards. It now lives ONCE in
 * `css/scrollbar.css`, which each document pulls in:
 *   - base.css            @import (also reaches the share SPA, which imports it)
 *   - swaggerHtml.ts      ?raw, inlined into the iframe srcdoc
 *   - exportMarkdownHtml  ?raw, inlined into the export
 * A CSS *variable* cannot be the single source: the iframe and the file://
 * export never see the app's :root, so a `--scrollbar-size` token would resolve
 * to nothing there and the width would silently drop out. Inlining the file is
 * what makes the convergence real.
 *
 * jsdom has no CSS engine, so this is a source-contract check.
 */

/** The gate that keeps the standard properties away from Chromium. */
const MARKER = '@supports not selector(::-webkit-scrollbar)'

/** The single source of the bar. */
const SHARED = 'css/scrollbar.css'

/** Index just past the `}` closing the block whose `{` is at `open`. */
function matchingBraceEnd(text: string, open: number): number {
  let depth = 0
  for (let i = open; i < text.length; i++) {
    if (text[i] === '{') depth++
    else if (text[i] === '}' && --depth === 0) return i + 1
  }
  return -1
}

/** Drop comments so prose about the properties cannot satisfy/break the check. */
function stripComments(text: string): string {
  return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^[ \t]*\/\/.*$/gm, '')
}

/** [start, end) ranges of every `@supports` gate block in `text`. */
function gateRanges(text: string): Array<[number, number]> {
  const ranges: Array<[number, number]> = []
  let i = 0
  for (;;) {
    const start = text.indexOf(MARKER, i)
    if (start === -1) break
    const open = text.indexOf('{', start + MARKER.length)
    if (open === -1) break
    const end = matchingBraceEnd(text, open)
    if (end === -1) break
    ranges.push([start, end])
    i = end
  }
  return ranges
}

/**
 * Every `scrollbar-color` / `scrollbar-width` declaration must sit inside a
 * gate. `scrollbar-width: none` is exempt: its whole point is to hide the bar,
 * so losing the webkit rules changes nothing.
 */
function assertAllStandardPropsGated(text: string, label: string) {
  const clean = stripComments(text)
  const ranges = gateRanges(clean)
  const re = /scrollbar-(color|width)\s*:\s*([^;}\n]+)/g
  const offenders: string[] = []
  let m: RegExpExecArray | null
  while ((m = re.exec(clean))) {
    if (m[1] === 'width' && /^(none|hidden)\b/.test(m[2].trim())) continue
    if (!ranges.some(([s, e]) => m!.index >= s && m!.index < e)) offenders.push(m[0].trim())
  }
  expect(offenders, `${label}: these must be inside "${MARKER}"`).toEqual([])
}

/** The full invariant for a document that carries the webkit scrollbar rules. */
function assertScrollbarSite(text: string, label: string) {
  assertAllStandardPropsGated(text, label)

  // The gate must actually carry the theming, or Firefox loses it silently.
  const ranges = gateRanges(stripComments(text))
  expect(ranges.length, `${label}: missing "${MARKER}" gate`).toBeGreaterThan(0)
  const gated = ranges.map(([s, e]) => stripComments(text).slice(s, e)).join('\n')
  expect(gated, `${label}: gate should carry scrollbar-color`).toContain('scrollbar-color')

  // The rule the gate is protecting — without it the arrows come back even
  // with the gate in place.
  expect(text, `${label}: ::-webkit-scrollbar-button must stay hidden`).toMatch(
    /::-webkit-scrollbar-button\s*{\s*display:\s*none/,
  )
}

describe('the shared scrollbar sheet is the single source', () => {
  const shared = readWebFile(SHARED)

  it('carries the full bar and gates the standard properties', () => {
    assertScrollbarSite(shared, SHARED)
  })

  it('declares a desktop 10px bar plus a coarse-pointer 4px override', () => {
    // Two widths by INPUT DEVICE, not by host or viewport: `(pointer: coarse)`
    // is the only discriminator that travels with the stylesheet (the OpenAPI
    // iframe and the file:// export carry no host info and no reliable viewport
    // width, but the browser evaluates the media feature per-document). It is
    // also the axis the resize divider uses for its touch grab band.
    const clean = stripComments(shared)
    const coarseAt = clean.indexOf('@media (pointer: coarse)')
    expect(coarseAt, 'a (pointer: coarse) block must exist').toBeGreaterThanOrEqual(0)

    // Base rule: desktop 10px, declared exactly once and OUTSIDE the media block.
    // Whole pixels only — Chromium truncates a fractional computed width
    // (measured: 9.6px paints 9px), so a fractional value silently cancels the
    // increase instead of applying it.
    const beforeMedia = clean.slice(0, coarseAt)
    const base = beforeMedia.match(/::-webkit-scrollbar\s*\{[^}]*\}/g) || []
    expect(base, 'the shared sheet must define the base rule exactly once').toHaveLength(1)
    expect(base[0]).toMatch(/(width):\s*(?:calc\(\s*10\s*\*\s*var\(--dp\)\s*\)|10px)/)
    expect(base[0]).toMatch(/(height):\s*(?:calc\(\s*10\s*\*\s*var\(--dp\)\s*\)|10px)/)

    // Coarse override: 4px on both axes, inside the media block.
    const coarse = clean.slice(coarseAt)
    const override = coarse.match(/::-webkit-scrollbar\s*\{[^}]*\}/)
    expect(override, 'the coarse block must override the base rule').not.toBeNull()
    expect(override![0]).toMatch(/(width):\s*(?:calc\(\s*4\s*\*\s*var\(--dp\)\s*\)|4px)/)
    expect(override![0]).toMatch(/(height):\s*(?:calc\(\s*4\s*\*\s*var\(--dp\)\s*\)|4px)/)
  })

  it('takes its colours from variables with fallbacks, so each document keeps its palette', () => {
    // Every consumer is a standalone document that never sees the app's :root,
    // so each variable the shared sheet reads MUST have a fallback — otherwise
    // the declaration drops out and the bar reverts to the native one.
    const clean = stripComments(shared)
    for (const decl of clean.match(/var\(--scrollbar-[a-z-]+[^)]*\)/g) || []) {
      expect(decl, `${decl} must carry a fallback`).toMatch(/var\(--scrollbar-[a-z-]+,\s*[^)]+\)/)
    }
  })

  it('is imported by base.css (the app + share SPA)', () => {
    // `@import` must precede every rule, or the browser drops the whole sheet —
    // so a regression that moves it below another rule would silently remove
    // the bar. Assert it sits before the first declaration block.
    const clean = stripComments(readWebFile('css/base.css'))
    const importAt = clean.indexOf('@import')
    expect(importAt, 'base.css must import the shared sheet').toBeGreaterThanOrEqual(0)
    expect(clean.slice(importAt)).toMatch(/^@import\s+['"]\.\/scrollbar\.css['"]\s*;/)
    const firstBlockAt = clean.search(/[^{}@]+?\{/)
    expect(importAt, 'the @import must be the first rule in base.css').toBeLessThan(firstBlockAt)
  })

  it.each([
    ['swaggerHtml', 'src/utils/swaggerHtml.ts', 'scrollbarCss'],
    ['exportMarkdownHtml', 'src/utils/exportMarkdownHtml.ts', 'scrollbarCss'],
    ['htmlPreview', 'src/utils/htmlPreview.ts', 'scrollbarCss'],
  ])('%s inlines the shared sheet via ?raw', (_label, rel, ident) => {
    const src = readWebFile(rel)
    expect(src, `${rel} must ?raw-import the shared sheet`).toMatch(
      /import\s+\w+\s+from\s+['"][^'"]*css\/scrollbar\.css\?raw['"]/,
    )
    expect(src, `${rel} must use the imported sheet`).toContain(ident)
  })
})

describe('no document re-declares the bar', () => {
  it.each([
    ['base.css', 'css/base.css'],
    ['swaggerHtml', 'src/utils/swaggerHtml.ts'],
    ['exportMarkdownHtml', 'src/utils/exportMarkdownHtml.ts'],
    ['htmlPreview', 'src/utils/htmlPreview.ts'],
  ])('%s keeps no local ::-webkit-scrollbar base rule', (_label, rel) => {
    // A local copy is exactly how the copies drifted apart; the shared sheet
    // must stay the only place the width is written.
    const clean = stripComments(readWebFile(rel))
    expect(clean, `${rel} must not re-declare the webkit scrollbar geometry`).not.toMatch(
      /::-webkit-scrollbar\s*\{[^}]*\b(width|height)\s*:/,
    )
  })
})

describe('the HTML preview adopts the app bar', () => {
  it('installs the shared sheet into the previewed document', () => {
    // The preview loads the file by URL as a separate document, so it cannot
    // link the app's stylesheets. Without this it shows the browser's native
    // bar (with arrow buttons) instead of the app's.
    const src = readWebFile('src/utils/htmlPreview.ts')
    expect(src, 'installPreviewScrollbar must be exported').toContain('export function installPreviewScrollbar')
    expect(src, 'the sheet must be inserted into the preview document').toMatch(
      /insertBefore\(\s*style\s*,\s*doc\.head\.firstChild\s*\)/,
    )
  })

  it('inserts the sheet FIRST so the document\'s own scrollbar rules win', () => {
    // Contract: the app bar applies only where the previewed document has not
    // expressed its own preference. Inserting first (not appending) means any
    // rule the document defines — inline, <style>, or linked — comes later in
    // source order and overrides ours.
    //
    // Both installers share one helper (installPreviewStyle), so the assertion
    // has to be about the ARGUMENT the scrollbar installer passes, not about a
    // bare `doc.head.appendChild` in this file: the helper legitimately appends
    // for the search sheet, which is meant to win. Pinning the whole file
    // against appendChild would forbid that legitimate branch; pinning the call
    // site is what actually says "the scrollbar sheet goes first".
    const src = readWebFile('src/utils/htmlPreview.ts')
    const call = src.match(/installPreviewStyle\([\s\S]*?\n\s*\)/)
    expect(call, 'installPreviewScrollbar must delegate to the shared helper').not.toBeNull()
    expect(call![0], 'the scrollbar sheet must keep the default first=true').not.toMatch(/\bfalse\b/)
  })

  it('paints the preview bar in the app palette, track included', () => {
    // Geometry alone is not "the same scrollbar": without the palette the
    // shared sheet falls back to its neutral grey, which reads as a different
    // app's bar next to the themed one. The track is the panel background by
    // request (the gutter belongs to the app's surface, not to the previewed
    // page's own background), so the palette must carry all three colours and
    // the Firefox gate too.
    const src = readWebFile('src/utils/htmlPreview.ts')
    expect(src, 'the palette must be resolved from the host theme').toMatch(
      /getComputedStyle\(document\.documentElement\)/,
    )
    for (const token of ['--scrollbar-thumb', '--text-muted', '--bg-primary']) {
      expect(src, `the palette must read ${token}`).toContain(token)
    }
    // The palette must be appended to the shared geometry, not replace it —
    // dropping scrollbarCss would lose the width and the arrow-hiding rule.
    expect(src, 'the injected sheet must keep the shared geometry').toMatch(
      /scrollbarCss\s*\+\s*scrollbarPaletteCss\(/,
    )
    for (const rule of ['::-webkit-scrollbar-thumb', '::-webkit-scrollbar-thumb:hover', '::-webkit-scrollbar-track']) {
      expect(src, `the palette must repaint ${rule}`).toContain(rule)
    }
  })

  it('is wired into both preview surfaces, idempotent, and repaints on theme change', () => {
    // Both the full-screen viewer and the quick code-link pane render a preview
    // iframe; both must call the installer on load.
    for (const rel of ['src/components/file/FileViewer.vue', 'src/components/file/HtmlPreviewBody.vue']) {
      const src = readWebFile(rel)
      expect(src, `${rel} must call installPreviewScrollbar`).toContain('installPreviewScrollbar(')
      expect(src, `${rel} must bind it to the iframe load event`).toMatch(/@load="on[A-Za-z]*Load"/)
      // The injected colours are RESOLVED values, so a theme switch while the
      // preview is open would keep the old palette until the document reloads
      // (which may never happen). Both surfaces must re-register the watcher on
      // load and dispose it on unmount.
      expect(src, `${rel} must repaint on theme change`).toContain('watchPreviewTheme(')
      expect(src, `${rel} must dispose the theme watcher`).toMatch(/dispose\w*ThemeWatcher\?\.\(\)/)
    }
    // A reload must not stack copies of the sheet. The attribute is a parameter
    // of the shared helper now, so the guard follows it there.
    expect(readWebFile('src/utils/htmlPreview.ts')).toMatch(
      /querySelector\(`style\[\$\{attr\}\]`\)/,
    )
    // ...and a re-run must REWRITE the existing sheet rather than early-return,
    // or the theme repaint silently keeps the previous palette.
    expect(readWebFile('src/utils/htmlPreview.ts')).toMatch(
      /if\s*\(existing\)\s*\{[\s\S]*?existing\.textContent\s*=\s*css/,
    )
  })
})

describe('the rendered documents keep the custom bar without arrows', () => {
  it('Swagger preview srcdoc inlines the shared bar and gates the standard properties', () => {
    const html = buildSwaggerSrcdoc('{"openapi":"3.0.0"}')
    assertScrollbarSite(html, 'swaggerHtml')
    // The inlined sheet, not a copy: the width and the arrow-hiding rule must
    // be present in the output the iframe actually renders. Comments are
    // stripped first — the rule carries one explaining the whole-pixel value.
    expect(stripComments(html)).toMatch(/::-webkit-scrollbar\s*\{\s*width:\s*10px/)
    expect(html).toContain('--scrollbar-thumb: #c1c1c1')
  })

  it('Swagger preview keeps its per-document colours', () => {
    const html = buildSwaggerSrcdoc('{"openapi":"3.0.0"}', false, '#484f58', '#21262d')
    expect(html).toContain('#484f58')
    expect(html).toContain('#21262d')
  })

  it('LoginView server list gates its scrollbar-width: thin', () => {
    assertAllStandardPropsGated(readWebFile('src/components/LoginView.vue'), 'LoginView.vue')
  })
})

describe('the width is uniform and has no token', () => {
  it('no scrollbar-size token survives anywhere', () => {
    // A token is exactly how a second, machine-dependent width would come back
    // (and it cannot cross into the iframe / export anyway).
    for (const [label, text] of [
      ['variables.css', readWebFile('css/variables.css')],
      [SHARED, readWebFile(SHARED)],
      ['base.css', readWebFile('css/base.css')],
    ] as const) {
      expect(stripComments(text), `${label}: --scrollbar-size must not exist`).not.toContain('--scrollbar-size')
    }
  })

  it('the only webkit scrollbar widths in the sources are the shared set', () => {
    // Any width outside the shared sheet means the copies are back. `display:
    // none` rules (hidden scrollbars) are not widths and are fine. The
    // lookbehind keeps `scrollbar-width` (the Firefox property) from matching
    // as a width.
    const widths: Array<[string, string]> = []
    for (const rel of [
      SHARED,
      'css/base.css',
      'src/utils/swaggerHtml.ts',
      'src/utils/exportMarkdownHtml.ts',
      'src/utils/htmlPreview.ts',
    ]) {
      const clean = stripComments(readWebFile(rel))
      for (const m of clean.matchAll(/::-webkit-scrollbar[^{]*\{[^}]*(?<![-\w])width\s*:\s*([^;}]+)/g)) {
        widths.push([rel, m[1].trim()])
      }
    }
    // Desktop base + coarse-pointer override + the floating-popup thin bar,
    // all in the shared sheet. The popup width is a token so every popup
    // surface (menus, dropdowns, dialog bodies) stays the same thickness.
    expect(widths, 'only the shared sheet may declare the webkit scrollbar width').toEqual([
      [SHARED, '10px'],
      [SHARED, '4px'],
      [SHARED, 'var(--scrollbar-popup-width, 4px)'],
    ])
  })

  it('the floating-popup thin bar has exactly one token and one rule', () => {
    // The popup bar must come from ONE token declared ONCE in variables.css
    // and consumed ONCE in the shared sheet. A second copy of the width in a
    // component is exactly how the popups would drift apart again.
    const vars = stripComments(readWebFile('css/variables.css'))
    expect(vars.match(/--scrollbar-popup-width:/g) || []).toHaveLength(1)
    const shared = stripComments(readWebFile(SHARED))
    expect(shared.match(/--scrollbar-popup-width/g) || []).toHaveLength(2) // width + height
    expect(shared).toContain('--scrollbar-popup-width, 4px')
    // Every popup shell the token covers, and no per-component width rule.
    for (const shell of ['.popup-menu', '.app-menu', '.context-menu', '.toolbar-dropdown']) {
      expect(shared, `the popup rule must cover ${shell}`).toContain(`${shell}::-webkit-scrollbar`)
    }
    // Dialog / sheet bodies are NOT popups here: `.bs-body` is also TabPanel's
    // body, so styling it thinned the left dock panels' bar (regression).
    for (const shell of ['.modal-body', '.bs-body', '.dlg-msg']) {
      expect(shared, `${shell} must keep the regular bar`).not.toContain(`${shell}::-webkit-scrollbar`)
    }
  })
})
