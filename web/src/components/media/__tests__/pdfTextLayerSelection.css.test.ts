import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * The PDF text layer's glyphs must stay invisible while SELECTED.
 *
 * The layer is a fallback-font approximation of the canvas: its letter advances
 * drift from the rendered page. Browsers repaint selected text with the
 * highlight colour, so without an explicit override a selection paints those
 * drifted glyphs on top of the canvas ones — invisible where the highlight is
 * opaque (desktop Chrome), but a clearly doubled, offset copy on Android, whose
 * highlight is translucent and whose selected text stays dark. jsdom cannot
 * reproduce selection painting, so this is a source guard; the reasoning lives
 * in the comment above the rule.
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

describe('pdf text layer selection', () => {
  const src = readWebFile('src/components/media/PdfPreview.vue')

  it('declares an explicit ::selection rule on .pdf-text-layer', () => {
    const idx = src.indexOf('.pdf-text-layer ::selection')
    expect(idx).toBeGreaterThan(0)
    const rule = src.slice(idx, src.indexOf('}', idx))
    // Selected glyphs must be unpaintable, or the drifted fallback-font copy
    // shows over the canvas (the "重影" report from Android).
    expect(rule).toContain('color: transparent')
    // An author ::selection rule replaces the platform highlight entirely —
    // without a background the selection would not be visible at all.
    expect(rule).toContain('background:')
  })
})
