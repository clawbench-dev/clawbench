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

  it('shows which colour swatch is selected', () => {
    // `#bar button { border: none }` used to beat the bare `.swatch` rule, so
    // the selected colour had no visible cue at all.
    expect(html).toContain('#bar button.swatch {')
    expect(html).toContain('#bar button.swatch.on {')
    expect(html).toMatch(/#bar button\.swatch\.on \{[^}]*box-shadow:/)
    expect(html).toMatch(/#bar button\.swatch\.on \{[^}]*var\(--accent\)/)
  })

  it('offers the Snipaste tool set', () => {
    for (const tool of ['select', 'rect', 'ellipse', 'arrow', 'pen', 'text', 'number', 'mosaic']) {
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
    // The circle under the pointer shows the size before the stroke is made,
    // with a small cross at its centre so the exact point is visible.
    expect(html).toContain('updateBrushCursor')
    expect(html).toContain('showWidthHud')
    expect(html).toMatch(/#brushCursor::before,\s*#brushCursor::after \{[^}]*background: #fff/)
    expect(html).toMatch(/#brushCursor::before \{[^}]*height: 1px/)
    expect(html).toMatch(/#brushCursor::after \{[^}]*width: 1px/)
  })

  it('drops a numbered badge per click with an increasing counter', () => {
    // Snipaste-style numbered circles: one click = the next number (1, 2, 3…),
    // used to tell the reader the step order.
    expect(html).toContain('data-tool="number"')
    // The icon draws a circled 1 (a bare vertical stroke read as a switch).
    expect(html).toMatch(/data-tool="number"[\s\S]{0,200}M10 10l2\.5-2\.5v10/)
    expect(html).toContain('let nextNumber = 1')
    expect(html).toContain("type: 'number'")
    expect(html).toContain('number: nextNumber++')
    expect(html).toContain("a.type === 'number'")
    // The badge is a filled circle with the number centred in white.
    expect(html).toContain('ctx.arc(cx, cy, r, 0, Math.PI * 2)')
    // The wheel resizes the badge itself (both the disc and the digit).
    expect(html).toContain("if (a.type === 'number') {")
    expect(html).toContain('const nr = clamp(r + delta, 6, 200)')
    // Undo gives the number back instead of leaving a gap.
    expect(html).toContain('function syncNextNumber()')
    const undoFn = /function undo\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(undoFn, 'missing undo').toBeTruthy()
    expect(undoFn![0]).toContain('syncNextNumber()')
    // The ink is centred, not the em box ('middle' left 7 visibly high).
    expect(html).toContain('actualBoundingBoxAscent')
    expect(html).toContain("ctx.textBaseline = 'alphabetic'")
    expect(html).toContain('cy + (asc - desc) / 2')
    expect(html).toContain('const text = String(a.number)')
    // Its hit test is the circle (not the bounding square), so it stays easy
    // to grab without blocking whatever is in the square's corners.
    expect(html).toContain('Math.hypot(p.x - cx, p.y - cy) <= r')
    // The n shortcut selects it, and the badge is resizable/re-grabbable.
    expect(html).toContain("n: 'number'")
    expect(html).toContain("new Set(['rect', 'ellipse', 'arrow', 'text', 'number'])")
  })

  it('paints the mosaic as a brush stroke, not a rectangle', () => {
    expect(html).toContain('drawMosaicStroke')
    // Mosaic and pen share the point-based path; only rect/ellipse/arrow keep
    // the x1/y1/x2/y2 drag shape.
    expect(html).toMatch(/tool === 'pen' \|\| tool === 'mosaic'/)
    expect(html).not.toContain('function drawMosaic(')
  })

  it('paints the mosaic under every annotation, never over them', () => {
    // The mosaic pixelates the frozen picture only. It is drawn first in
    // drawInk so a mosaic stroke added later never covers annotations that
    // were already placed on top of it.
    const fn = /function drawInk\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing drawInk').toBeTruthy()
    expect(fn![0]).toContain("a.type === 'mosaic' ? below : above")
    expect(fn![0]).toMatch(/for \(const a of below\) drawAnnotation\(ctx, a\)\n\s*for \(const a of above\) drawAnnotation\(ctx, a\)/)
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
    // Square, tight corners: a pill bar reads as a toy next to the
    // straight-edged selection it belongs to.
    expect(html).toMatch(/#bar \{[^}]*border-radius: 3px/)
    expect(html).toMatch(/#bar button \{[^}]*border-radius: 2px/)
  })

  it('lets every placed annotation be dragged, not only text', () => {
    expect(html).toContain('function annotationAt(')
    expect(html).toContain('function moveAnnotation(')
    expect(html).toContain("mode = 'movingAnnotation'")
    expect(html).toContain('function hitAnnotation(')
    expect(html).toContain('function boundsOf(')
    // The hit box must use the same font as the painted text.
    expect(html).toContain('function textFont(')
  })

  it('wraps a committed text annotation by character, like the editor', () => {
    // A Chinese sentence has no spaces, so it arrives as one token; the first
    // version only broke tokens that followed another token and painted the
    // whole paragraph as a single row running off the picture.
    expect(html).toContain('const breakByChar = (segment)')
    expect(html).toContain('lines.push(breakByChar(')
  })

  it('stops the arrow shaft short of the tip so the point stays sharp', () => {
    expect(html).toContain('const shaft = head * 0.6')
    expect(html).toMatch(/ctx\.lineTo\(a\.x2 - Math\.cos\(angle\) \* shaft/)
  })

  it('picks the colour under the pointer with a magnified preview', () => {
    expect(html).toContain('id="pik"')
    expect(html).toContain('id="pikCanvas"')
    expect(html).toContain('function updatePicker(')
    expect(html).toContain('function formatColor(')
    expect(html).toContain('function copyPickedColor(')
    // The sampled pixel comes from the frozen picture, not the dimmed canvas.
    expect(html).toContain('preparePicker()')
    expect(html).toContain('imageSmoothingEnabled = false')
    // Shift switches the format, C copies the value.
    expect(html).toContain("e.key === 'Shift' && picked")
    expect(html).toContain("e.key === 'c' || e.key === 'C'")
    // The magnifier is compact: it tags along beside the pointer and must not
    // hide the surface being sampled.
    expect(html).toContain('const PICK_SIZE = 108')
    expect(html).toMatch(/#pikCanvas \{[^}]*width: 108px/)
    expect(html).toMatch(/#pikCanvas \{[^}]*height: 108px/)
    // The eyedropper belongs to the pointer tool and to the region only.
    expect(html).toContain("tool !== 'select' || !inside(p)")
    expect(html).toContain("if (next !== 'select') hidePicker()")
  })

  it('changes a hovered annotation with the wheel, the brush when off one', () => {
    expect(html).toContain('function adjustAnnotationWeight(')
    expect(html).toContain('adjustAnnotationWeight(targetEl,')
    // The brush path is still there for the empty area.
    expect(html).toContain('setLineWidth(lineWidth + (e.deltaY < 0 ? 1 : -1)')
  })

  it('shows a hover cue on the element under the pointer', () => {
    expect(html).toContain('id="hoverBox"')
    expect(html).toContain('function updateHoverBox(')
    expect(html).toContain('hoverIndex = hit ? hit.index : -1')
  })

  it('lets a picked shape or text be stretched by its handles, not freehand ink', () => {
    expect(html).toContain('id="elBox"')
    expect(html).toContain('function selectAnnotation(')
    expect(html).toContain('function resizeAnnotation(')
    expect(html).toContain("mode = 'resizingAnnotation'")
    expect(html).toContain("const RESIZABLE = new Set(['rect', 'ellipse', 'arrow', 'text', 'number'])")
    // All eight handles must exist: the resize dies silently without them.
    for (const eh of ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w']) {
      expect(html, `missing element handle ${eh}`).toContain(`data-eh="${eh}"`)
    }
    // Pen and mosaic strokes have no box to stretch.
    expect(html).toContain("elBox.classList.toggle('plain', !RESIZABLE.has(a.type))")
    // The handles are hidden for those, so nothing looks draggable that is not.
    expect(html).toMatch(/#elBox\.plain \.ehandle \{[^}]*display: none/)
    // Both overlay boxes must be click-through, or they would swallow the
    // press that is meant for the drawing surface underneath.
    expect(html).toMatch(/#elBox \{[^}]*pointer-events: none/)
    expect(html).toMatch(/#hoverBox \{[^}]*pointer-events: none/)
    // A small round dot, smaller and lighter than the region's 9px square
    // handles: the region's own handles stay the heavy ones, the element's
    // read as secondary. Hovering one brings it up to full weight.
    const eh = /\n      \.ehandle \{([^}]*)\}/.exec(html)
    expect(eh, 'missing .ehandle').toBeTruthy()
    expect(eh![0]).toMatch(/width: 7px/)
    expect(eh![0]).toMatch(/height: 7px/)
    expect(eh![0]).toMatch(/border-radius: 50%/)
    expect(eh![0]).toMatch(/background: rgba\(255, 255, 255, 0\.6\)/)
    expect(eh![0]).toMatch(/border: 1px solid rgba\(77, 163, 255, 0\.75\)/)
    expect(html).toMatch(/\.ehandle:hover \{[^}]*background: #fff/)
    // The region's handles are unchanged: solid white squares, full strength.
    const handle = /\.handle \{[^}]*\}/.exec(html)
    expect(handle, 'missing .handle').toBeTruthy()
    expect(handle![0]).toMatch(/width: 9px/)
    expect(handle![0]).toMatch(/background: #fff/)
    expect(handle![0]).toMatch(/border: 1px solid var\(--accent\)/)
  })

  it('drops the pick when a drawing tool starts and clears stale indices', () => {
    // The handles sit above the stage, so a leftover pick would swallow the
    // first press of the new shape.
    expect(html).toContain("if (next !== 'select') deselectAnnotation()")
    expect(html).toContain('if (selectedIndex >= annotations.length) selectedIndex = -1')
    // A lost pointer must end the gesture instead of leaving it live — and
    // end it properly: a half-drawn shape cleared, a zero-size region dropped.
    expect(html).toContain("addEventListener('pointercancel'")
    expect(html).toContain("addEventListener('lostpointercapture'")
    const end = /function endGesture\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(end, 'missing endGesture').toBeTruthy()
    expect(end![0]).toContain('current = null')
    expect(end![0]).toContain('sel = sel && sel.w >= 4 && sel.h >= 4 ? sel : null')
    expect(end![0]).toContain('placeBar()')
    // Ending the gesture means the drag is really over: without these the
    // pointer would keep dragging on the next move.
    expect(end![0]).toContain('drag = null')
    expect(end![0]).toContain("mode = 'idle'")
  })

  it('never loops forever on a character wider than the wrap width', () => {
    // A single huge glyph in a narrow box left `cut` at 0, pushed an empty
    // line and looped forever — the whole picker froze.
    expect(html).toMatch(/let cut = Math\.max\(1,\s*chars\.length - 1\)/)
  })

  it('keeps the region resize handles above a picked element', () => {
    // A picked element that fills the region puts its box exactly on the
    // region's. Two things keep both sets of handles reachable: the region's
    // sit above (`z-index`), and the element's are inset inside its box.
    expect(html).toMatch(/#sel\s*\{[^}]*z-index:\s*4/)
    // Inset, not centred on the border: a centred handle would sit under the
    // region's own handle and could not be grabbed. All eight must be inset —
    // one that is not drags the box edge onto the region's handle. A 7px dot
    // inset 5px: the offsets are 5px in from each edge, minus the 7px size.
    const insets = {
      nw: '5px 0 0 5px',
      n: '5px 0 0 -3.5px',
      ne: '5px 0 0 -12px',
      e: '-3.5px 0 0 -12px',
      se: '-12px 0 0 -12px',
      s: '-12px 0 0 -3.5px',
      sw: '-12px 0 0 5px',
      w: '-3.5px 0 0 5px',
    }
    for (const [eh, margin] of Object.entries(insets)) {
      expect(html, `handle ${eh} is not inset`).toMatch(
        new RegExp(`\\.ehandle\\[data-eh='${eh}'\\] \\{[^}]*margin: ${margin}`),
      )
    }
    // A box too small for eight inset dots (they need ~31px) moves them
    // OUTSIDE the border: on the border they would sit under the region's own
    // handle, and inset they would pile on top of each other.
    expect(html).toContain("elBox.classList.toggle('tiny', boxW < 32 || b.h < 32)")
    const outsets = {
      nw: '-12px 0 0 -12px',
      n: '-12px 0 0 -3.5px',
      ne: '-12px 0 0 5px',
      e: '-3.5px 0 0 5px',
      se: '5px 0 0 5px',
      s: '5px 0 0 -3.5px',
      sw: '5px 0 0 -12px',
      w: '-3.5px 0 0 -12px',
    }
    for (const [eh, margin] of Object.entries(outsets)) {
      expect(html, `tiny handle ${eh} is not outside the border`).toMatch(
        new RegExp(`#elBox\\.tiny \\.ehandle\\[data-eh='${eh}'\\] \\{[^}]*margin: ${margin}`),
      )
    }
  })

  it('hides the hover cue as soon as an element is picked', () => {
    // Without a mouse move after the click the cue stayed on screen next to
    // the dashed box.
    const sel = /function selectAnnotation\(index\) \{[\s\S]*?\n        \}/.exec(html)
    const desel = /function deselectAnnotation\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(sel, 'missing selectAnnotation').toBeTruthy()
    expect(desel, 'missing deselectAnnotation').toBeTruthy()
    expect(sel![0]).toContain('updateHoverBox()')
    expect(desel![0]).toContain('updateHoverBox()')
  })

  it('ignores a second press while a gesture is in flight', () => {
    // The capture redirects the press to the stage; the "press outside the
    // region" branch would then wipe every annotation.
    const down = /stage\.addEventListener\('pointerdown'[\s\S]*?\n        \}\)/.exec(html)
    expect(down, 'missing the stage pointerdown listener').toBeTruthy()
    expect(down![0]).toContain('if (drag) return')
  })

  it('only changes an element with the wheel under the pointer tool', () => {
    // With a drawing tool the wheel is the brush size, even when the pointer
    // happens to rest on something already drawn.
    const wheel = /'wheel',[\s\S]*?\n        \)/.exec(html)
    expect(wheel, 'missing the wheel listener').toBeTruthy()
    expect(wheel![0]).toContain("const hit = tool === 'select' && sel && inside(at) ? annotationAt(at) : null")
  })

  it('changes the PICKED element with the wheel, wherever the pointer is', () => {
    // The pick is the user's statement of what they are working on, and the
    // pointer drifts off it all the time. Before this the wheel went back to
    // the brush as soon as the pointer left the element, so a picked element
    // could only be resized with the pointer parked on top of it.
    // A drawing tool being active does not cancel the pick: the wheel still
    // changes the picked element, and only falls back to the brush when
    // nothing is picked.
    const wheel = /'wheel',[\s\S]*?\n        \)/.exec(html)
    expect(wheel, 'missing the wheel listener').toBeTruthy()
    expect(wheel![0]).toContain('const picked = sel ? annotations[selectedIndex] : null')
    expect(wheel![0]).not.toContain("tool === 'select' && sel ? annotations[selectedIndex]")
    expect(wheel![0]).toContain('const targetEl = picked || (hit ? hit.a : null)')
    // One branch for both, so the picked element wins over the hovered one and
    // the brush path is still reached on empty space.
    expect(wheel![0]).toContain('if (targetEl) {')
    expect(wheel![0]).not.toContain('if (hit) {')
    expect(wheel![0]).toContain('adjustAnnotationWeight(targetEl,')
    expect(wheel![0]).toContain('setLineWidth(lineWidth + (e.deltaY < 0 ? 1 : -1)')
  })

  it('sizes a picked text box by its wrap column, so the handle follows the pointer', () => {
    const box = /function updateElBox\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(box, 'missing updateElBox').toBeTruthy()
    expect(box![0]).toContain('boxW = Math.max(b.w, Math.min(a.maxWidth || b.w, right0 - b.x))')
  })

  it('never inverts a resize clamp on an element thinner than the minimum', () => {
    // A straight horizontal arrow has b.h === 0; `bottom - MIN` is then above
    // `top0`, and a bare clamp returned the inverted bound — the element
    // jumped 8px OUT of the region.
    const fn = /function resizeAnnotation\(p\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing resizeAnnotation').toBeTruthy()
    expect(fn![0]).toContain('clamp(b.y + dy, top0, Math.max(top0, bottom - MIN))')
    expect(fn![0]).toContain('clamp(b.x + dx, left0, Math.max(left0, right - MIN))')
    expect(fn![0]).toContain('clamp(b.y + b.h + dy, Math.min(bottom0, top + MIN), bottom0)')
    expect(fn![0]).toContain('clamp(b.x + b.w + dx, Math.min(right0, left + MIN), right0)')
  })

  it('refuses a text drag that would overflow the region, unless it already did', () => {
    const fn = /function resizeAnnotation\(p\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing resizeAnnotation').toBeTruthy()
    // Refusing the whole drag means putting all four fields back.
    expect(fn![0]).toContain('if (textOverflowsRegion(a) && !originOverflowed)')
    expect(fn![0]).toContain('a.maxWidth = o.maxWidth')
    expect(fn![0]).toContain('a.size = o.size')
    // Whether it overflowed BEFORE the drag is measured from the origin
    // geometry, not from the live one.
    expect(fn![0]).toContain('const originOverflowed = textOverflowsRegion({')
  })

  it('does not undo in the middle of a gesture', () => {
    // pop() would re-point drag.index at a different element and the rest of
    // the drag would move THAT one.
    const fn = /function undo\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing undo').toBeTruthy()
    expect(fn![0]).toContain('if (drag || annotations.length === 0) return')
  })

  it('deletes the picked element on Delete / Backspace', () => {
    // Undo removes the last element added; the picked one (dashed box) is what
    // Delete removes, and it must not fire in the middle of a gesture.
    const fn = /function deleteSelected\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing deleteSelected').toBeTruthy()
    expect(fn![0]).toContain('if (drag) return')
    expect(fn![0]).toContain('annotations.splice(selectedIndex, 1)')
    expect(fn![0]).toContain('syncNextNumber()')
    expect(html).toContain("e.key === 'Delete' || e.key === 'Backspace'")
    expect(html).toContain('deleteSelected()')
  })

  it('returns from the wheel branch after changing an element', () => {
    // Without the return the wheel would change the element AND the brush.
    const wheel = /'wheel',[\s\S]*?\n        \)/.exec(html)
    expect(wheel, 'missing the wheel listener').toBeTruthy()
    const branch = /if \(targetEl\) \{[\s\S]*?return\n\s*\}/.exec(wheel![0])
    expect(branch, 'the wheel branch must return after adjustAnnotationWeight').toBeTruthy()
    expect(branch![0]).toContain('adjustAnnotationWeight(targetEl,')
    // The brush path must still be there for the empty area.
    expect(wheel![0]).toContain('setLineWidth(lineWidth + (e.deltaY < 0 ? 1 : -1)')
  })

  it('refuses to grow a text block past the region bottom', () => {
    // Silently accepting an overflowing block would clip its last lines out of
    // the exported picture — and a wheel that does nothing looks broken, so
    // the size is restored and the caller told the change was refused.
    const wheel = /function adjustAnnotationWeight\(a, delta\) \{[\s\S]*?\n        \}/.exec(html)
    expect(wheel, 'missing adjustAnnotationWeight').toBeTruthy()
    expect(wheel![0]).toContain('const overflowedBefore = textOverflowsRegion(a)')
    expect(wheel![0]).toContain('if (delta > 0 && !overflowedBefore && textOverflowsRegion(a))')
    expect(wheel![0]).toContain('a.size = before')
    // Shrinking is never refused, and an already-overflowing block may grow.
    expect(wheel![0]).not.toContain('fitTextToRegion')
  })

  it('never shrinks the font just because the wrap column changed', () => {
    // A horizontal handle drag only moves the wrap width. Shrinking the font
    // to make the block fit silently changed the text the user typed.
    expect(html).not.toContain('fitTextToRegion')
    const fn = /function resizeAnnotation\(p\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing resizeAnnotation').toBeTruthy()
    expect(fn![0]).not.toContain('Math.floor(a.size')
  })

  it('measures text overflow from the annotation, not from a throwaway copy', () => {
    // A `{ ...a }` copy used to be passed to the memoised bounds: it missed
    // every time and re-wrapped the text on every pointer move.
    const fn = /function textOverflowsRegion\(a\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing textOverflowsRegion').toBeTruthy()
    expect(fn![0]).toContain('const box = textBounds(a, ink.getContext(\'2d\'))')
    expect(fn![0]).toContain('return box.y + box.h > sel.y + sel.h + 0.5')
  })

  it('never paints the overlay boxes into the exported picture', () => {
    const fn = /function exportDataUrl\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(fn, 'missing exportDataUrl').toBeTruthy()
    expect(fn![0]).not.toContain('elBox')
    expect(fn![0]).not.toContain('hoverBox')
    expect(fn![0]).toMatch(/ctx\.drawImage\(\s*ink/)
  })

  it('batches repaints to one per frame instead of one per pointer event', () => {
    // A 120Hz mouse reports several moves inside one frame; each handler used
    // to repaint immediately, so dragging a region redrew three full-screen
    // layers per visible frame. The scheduled runs collapse into one.
    expect(html).toContain('function scheduleFrame(')
    expect(html).toContain('function scheduleInk(')
    expect(html).toContain('const pendingPaints = new Set()')
    expect(html).toContain('for (const run of runs) run()')
    // A direct call must drop itself from the queue, or the same paint would
    // run twice in one frame.
    expect(html).toMatch(/function drawInk\(\) \{\s*pendingPaints\.delete\(drawInk\)/)
    expect(html).toMatch(/function drawDim\(\) \{\s*pendingPaints\.delete\(drawDim\)/)
    // The drag path schedules instead of painting inline.
    const move = /window\.addEventListener\('pointermove'[\s\S]*?\n        \}\)/.exec(html)
    expect(move, 'missing the pointermove listener').toBeTruthy()
    expect(move![0]).not.toContain('drawDim()')
    expect(move![0]).not.toContain('drawInk()')
    expect(move![0]).toContain('scheduleInk()')
    // Freehand drawing repaints through the scheduler too.
    const draw = /function updateDraw\(p\) \{[\s\S]*?\n        \}/.exec(html)
    expect(draw, 'missing updateDraw').toBeTruthy()
    expect(draw![0]).toContain('scheduleInk()')
  })

  it('masks the area outside the region with boxes, not a full-screen canvas', () => {
    // Repainting a full-screen canvas on every move was the most expensive
    // part of dragging the region.
    expect(html).not.toContain('<canvas id="dim">')
    for (const id of ['dimTop', 'dimBottom', 'dimLeft', 'dimRight']) {
      expect(html, `missing ${id}`).toContain(`id="${id}"`)
    }
    expect(html).toMatch(/\.dimBox \{[^}]*background: rgba\(0, 0, 0, 0\.45\)/)
    const dim = /function drawDim\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(dim, 'missing drawDim').toBeTruthy()
    // Four boxes around the hole: the selection stays clear.
    expect(dim![0]).toContain('dimTop.style.height')
    expect(dim![0]).toContain('dimRight.style.left')
    // The ink canvas is still the only canvas to resize.
    expect(html).toContain('for (const canvas of [ink])')
  })

  it('samples the eyedropper once per frame and only when the pixel changed', () => {
    // 81 pixels read back from the GPU plus 81 cell fills, several times per
    // frame, was the hover cost.
    expect(html).toContain('function paintPicker(')
    const pick = /function updatePicker\(e, p\) \{[\s\S]*?\n        \}/.exec(html)
    expect(pick, 'missing updatePicker').toBeTruthy()
    expect(pick![0]).toContain('scheduleFrame(paintPicker)')
    expect(pick![0]).not.toContain('getImageData')
    const paint = /function paintPicker\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(paint, 'missing paintPicker').toBeTruthy()
    expect(paint![0]).toContain('if (key !== pickSampleKey)')
    expect(paint![0]).toContain('pickSampleKey = key')
    // Hiding drops a queued repaint, or the box would come back for one frame.
    const hide = /function hidePicker\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(hide, 'missing hidePicker').toBeTruthy()
    expect(hide![0]).toContain('pendingPaints.delete(paintPicker)')
  })

  it('rejects far-away strokes before walking their segments', () => {
    // Hit testing runs for every annotation on every pointer move; a long
    // stroke has hundreds of segments.
    const hit = /function hitAnnotation\(a, p, ctx\) \{[\s\S]*?\n        \}/.exec(html)
    expect(hit, 'missing hitAnnotation').toBeTruthy()
    const stroke = /if \(a\.type === 'pen' \|\| a\.type === 'mosaic'\) \{[\s\S]*?\n          \}/.exec(hit![0])
    expect(stroke, 'missing the stroke branch').toBeTruthy()
    expect(stroke![0]).toContain('const box = boundsOf(a, ctx)')
    expect(stroke![0]).toContain('p.x < box.x - pad')
    // The bounding box is memoised too, keyed by point count and brush width.
    expect(html).toContain('const penBoundsCache = new WeakMap()')
    expect(html).toContain('const sig = `${a.points.length}|${a.width}`')
  })

  it('takes its toolbar icons from the project icon set', () => {
    // The document is loaded outside the bundle, so the shape data is copied
    // from lucide-vue-next rather than hand-drawn; the mosaic tool has no
    // equivalent and is a filled checkerboard.
    expect(html).toContain('lucide-vue-next')
    expect(html).toMatch(/data-tool="select"[\s\S]*?M4\.037 4\.688/)
    expect(html).toMatch(/data-action="pin"[\s\S]*?M12 17v5/)
    expect(html).toContain('class="checker"')
  })

  it('offers window picking (no control level)', () => {
    // The overlay covers the whole display, so the target can only come from
    // the OS through the preload bridge; every step of that chain is pinned:
    // host call -> hover outline -> label.
    expect(html).toContain('host.probeWindow(')
    expect(html).toContain('id="pickBox"')
    expect(html).toContain('id="pickLabel"')
    expect(html).toContain('function screenRectToPage(')
    expect(html).toContain('function pagePointToScreen(')
    expect(html).toContain('function probeWindowAtPoint(')
    expect(html).toContain('function commitHoverClick(')
    // Hover outlines at once (Snipaste), and a plain click selects — there is
    // no "arm the picker" step left.
    expect(html).toContain('function updateHoverAt(')
    expect(html).not.toContain('pickMode')
    expect(html).not.toContain('startPicking(')
    // Control-level picking was removed: no button, no Tab switch, no probe.
    expect(html).not.toContain('data-action="pick"')
    expect(html).not.toContain('probeElements')
    expect(html).not.toContain('setPickLevel')
    expect(html).not.toContain("e.key === 'Tab'")
    // The probe is gated on the machine having the helper; without it the
    // picker is the original drag-a-region tool.
    expect(html).toContain('canPick = data.pick === true')
    expect(html).toContain('if (canPick)')
    // A late probe reply must not overwrite a newer hover.
    expect(html).toContain('hoverWindowSeq')
    // One probe in flight at a time: a fast move would queue dozens.
    expect(html).toContain('hoverProbing')
    expect(html).toContain('hoverPendingPoint')
    // A click with no drag commits the hovered window; a real drag stays the
    // manual region selection.
    expect(html).toContain('void commitHoverClick(p).then(')
    // A committed region is final: hover stops, a press outside the region
    // does not start a new selection, and only right-click clearing the region
    // brings the hover picker back.
    expect(html).toContain('if (sel || (drag && mode === \'selecting\')) {')
    expect(html).toMatch(/function updateHoverAt\(p\) \{[^}]*if \(sel\) return/)
    expect(html).toMatch(/if \(sel\) \{\n\s*if \(!inside\(p\)\) \{/)
    expect(html).toContain('if (canPick && lastPointer) updateHoverAt(lastPointer)')
    // Hover highlight is a lit hole in the dim mask, not an outline: the
    // pickBox carries no border, and the dim mask reads the hover target as
    // its hole when nothing is selected yet (Snipaste-style).
    expect(html).toMatch(/#pickBox \{[^}]*pointer-events: none/)
    expect(html).not.toMatch(/#pickBox \{[^}]*border:\s*1px dashed/)
    expect(html).toContain('function activeHole()')
    expect(html).toContain('if (hoverTarget) return hoverTarget.rect')
    // With no window under the pointer the whole screen is the candidate, so
    // a click selects fullscreen instead of reporting "nothing here".
    expect(html).toContain('function screenTarget()')
    expect(html).toContain('hoverTarget = screenTarget()')
    expect(html).toMatch(/#pickLabel \{[^}]*pointer-events: none/)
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
