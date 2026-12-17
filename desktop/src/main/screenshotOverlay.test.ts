import { describe, expect, it } from 'vitest'
import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Source guards for the two standalone screenshot documents.
 *
 * They cannot be mounted in a test (no bundler, inline scripts), but a missing
 * tool, a missing host call, or an accidental external resource would only show
 * up on a real desktop — after a release. These assertions are deliberately
 * about the contract the main process relies on, not about pixel layout.
 */

function readAsset(name: string): string {
  const candidates = [
    resolve(process.cwd(), `desktop/assets/${name}`),
    resolve(process.cwd(), `assets/${name}`),
  ]
  const found = candidates.find((p) => existsSync(p))
  if (!found) throw new Error(`none of these exist (cwd=${process.cwd()}):\n${candidates.join('\n')}`)
  return readFileSync(found, 'utf8')
}

describe('screenshot picker document', () => {
  const html = readAsset('screenshot.html')

  it('offers the Snipaste tool set', () => {
    for (const tool of ['select', 'rect', 'ellipse', 'arrow', 'pen', 'text', 'mosaic']) {
      expect(html, `missing tool ${tool}`).toContain(`data-tool="${tool}"`)
    }
  })

  it('offers copy / save / pin / cancel as the four outcomes', () => {
    for (const action of ['copy', 'save', 'pin', 'cancel']) {
      expect(html, `missing action ${action}`).toContain(`data-action="${action}"`)
    }
  })

  it('exports a cropped PNG and hands it to the host', () => {
    expect(html).toContain("toDataURL('image/png')")
    expect(html).toContain('host.copy(')
    expect(html).toContain('host.save(')
    expect(html).toContain('host.pin(')
  })

  it('has eight resize handles around the selection', () => {
    for (const h of ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w']) {
      expect(html, `missing handle ${h}`).toContain(`data-h="${h}"`)
    }
  })

  it('keeps the keyboard contract the hint advertises', () => {
    expect(html).toContain("e.key === 'Escape'")
    expect(html).toContain("e.key === 'Enter'")
    expect(html).toContain("e.key === 'F3'")
  })

  it('is self-contained: no network resources', () => {
    expect(html).not.toMatch(/https?:\/\//)
    expect(html).not.toContain('<link ')
    expect(html).not.toContain('@import')
  })

  it('locks the document down with a CSP that allows no network or code from elsewhere', () => {
    const meta = /<meta http-equiv="Content-Security-Policy" content="([^"]+)"/.exec(html)
    expect(meta, 'missing CSP meta').toBeTruthy()
    const policy = meta![1]
    expect(policy).toContain("default-src 'none'")
    expect(policy).toContain('img-src data: blob:')
    expect(policy).toContain("script-src 'unsafe-inline'")
    expect(policy).not.toMatch(/https?:|\*|'self'|file:/)
  })

  it('adjusts the brush width with a slider and the mouse wheel', () => {
    expect(html).toContain('id="width"')
    expect(html).toMatch(/addEventListener\(\s*'wheel'/)
    expect(html).toContain('id="brushCursor"')
    // The circle under the pointer shows the size before the stroke is made.
    expect(html).toContain('updateBrushCursor')
    expect(html).toContain('showWidthHud')
  })

  it('paints the mosaic as a brush stroke, not a rectangle', () => {
    expect(html).toContain('drawMosaicStroke')
    // Mosaic and pen share the point-based path; only rect/ellipse/arrow keep
    // the x1/y1/x2/y2 drag shape.
    expect(html).toMatch(/tool === 'pen' \|\| tool === 'mosaic'/)
    expect(html).not.toContain('function drawMosaic(')
  })

  it('grows the text box with its content and sizes the font from the brush width', () => {
    // A contenteditable div grows with its text and wraps at the max width;
    // an <input> would need manual sizing and cannot wrap.
    expect(html).toContain('contenteditable="plaintext-only"')
    expect(html).toContain('function fontSizeForWidth')
    expect(html).toContain('function wrapText')
    // The width control drives the font size while the text tool is active.
    expect(html).toContain('widthDisplayValue')
  })

  it('keeps the text editor inside the selection', () => {
    // The export clips the ink to the selection; a box that could grow past it
    // would show text the saved picture cuts off.
    expect(html).toContain('const bottom = sel ? sel.y + sel.h : window.innerHeight')
    expect(html).toMatch(/Math\.max\(minH, bottom - top\)/)
    expect(html).not.toContain('window.innerHeight - p.y - 8')
  })

  it('keeps the toolbar compact', () => {
    // The picker sits on top of the user's screen; a 40px-tall bar hides more
    // of the picture than it needs to.
    expect(html).toMatch(/#bar button \{[^}]*height: 24px/)
    expect(html).toMatch(/#bar svg \{[^}]*width: 14px/)
    expect(html).toMatch(/\.swatch \{[^}]*width: 14px/)
  })

  it('lets a placed text annotation be dragged', () => {
    expect(html).toContain('function textAt(')
    expect(html).toContain('function moveText(')
    expect(html).toContain("mode = 'textMoving'")
    // The hit box must use the same font as the painted text.
    expect(html).toContain('function textFont(')
  })

  it('uses icon-only action buttons', () => {
    for (const action of ['copy', 'save', 'pin', 'cancel']) {
      const button = new RegExp(
        `<button[^>]*data-action="${action}"[^>]*>([\\s\\S]*?)</button>`,
      ).exec(html)
      expect(button, `missing action ${action}`).toBeTruthy()
      // Strip the SVG and only whitespace may remain: the label is a tooltip,
      // not visible text.
      const withoutIcon = button![1].replace(/<svg[\s\S]*?<\/svg>/g, '').trim()
      expect(withoutIcon, `${action} still has visible text`).toBe('')
    }
  })
})

describe('pinned picture document', () => {
  const html = readAsset('pin.html')

  it('reports every gesture to the main process', () => {
    expect(html).toContain('host.dragStart(')
    expect(html).toContain('host.dragEnd(')
    expect(html).toContain('host.zoom(')
    expect(html).toContain('host.opacity(')
    expect(html).toContain('host.context(')
    expect(html).toContain('host.close(')
  })

  it('closes on double-click and Esc', () => {
    expect(html).toContain("addEventListener('dblclick'")
    expect(html).toContain("e.key === 'Escape'")
  })

  it('is self-contained: no network resources', () => {
    expect(html).not.toMatch(/https?:\/\//)
    expect(html).not.toContain('<link ')
  })

  it('locks the document down with a CSP that allows no network or code from elsewhere', () => {
    const meta = /<meta http-equiv="Content-Security-Policy" content="([^"]+)"/.exec(html)
    expect(meta, 'missing CSP meta').toBeTruthy()
    const policy = meta![1]
    expect(policy).toContain("default-src 'none'")
    expect(policy).toContain('img-src data: blob:')
    expect(policy).not.toMatch(/https?:|\*|'self'|file:/)
  })

  it('ends a drag on capture loss as well as pointerup/cancel/blur', () => {
    // A showInactive window never blurs, and moving the window under the
    // cursor can drop pointer capture on Windows; the page must still tell
    // main the drag is over.
    expect(html).toContain("addEventListener('lostpointercapture'")
    expect(html).toContain("window.addEventListener('pointerup'")
    expect(html).toContain("window.addEventListener('pointercancel'")
  })
})
