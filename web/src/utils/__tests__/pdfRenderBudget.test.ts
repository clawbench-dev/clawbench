import { describe, expect, it } from 'vitest'
import {
  MAX_CANVAS_PIXELS_TOUCH,
  canvasOutputScale,
  containsPdfRegion,
  paddedPdfRegion,
  pickPagesToRelease,
  pinchPreviewTransform,
  visiblePdfRegion,
} from '../pdfRenderBudget'

describe('canvasOutputScale', () => {
  it('uses the device pixel ratio while the page fits the budget', () => {
    // A4 fitted to a ~400px phone column at 3x is ~2.6 MP.
    expect(canvasOutputScale(400, 566, 3, MAX_CANVAS_PIXELS_TOUCH)).toBe(3)
  })

  it('shrinks the backing store of a zoomed page to the pixel budget', () => {
    // The same page at 5x zoom: 2000 x 2830 CSS px would need ~51 MP at 3x.
    const s = canvasOutputScale(2000, 2830, 3, MAX_CANVAS_PIXELS_TOUCH)
    expect(s).toBeLessThan(3)
    const pixels = Math.floor(2000 * s) * Math.floor(2830 * s)
    expect(pixels).toBeLessThanOrEqual(MAX_CANVAS_PIXELS_TOUCH)
    // ...but no smaller than the budget requires.
    expect(pixels).toBeGreaterThan(MAX_CANVAS_PIXELS_TOUCH * 0.99)
  })

  it('falls back to 1 for a missing pixel ratio and tolerates empty pages', () => {
    expect(canvasOutputScale(100, 100, 0, MAX_CANVAS_PIXELS_TOUCH)).toBe(1)
    expect(canvasOutputScale(0, 0, 2, MAX_CANVAS_PIXELS_TOUCH)).toBe(2)
  })

  it('limits the backing-store edge even for a thin page under the pixel budget', () => {
    expect(canvasOutputScale(500, 10_000, 1, MAX_CANVAS_PIXELS_TOUCH)).toBe(0.4096)
  })
})

describe('PDF detail regions', () => {
  it('clips both axes in page coordinates and leaves enough room for a small pan at full DPR', () => {
    const page = { left: -1100, top: -400, right: 1900, bottom: 3800 }
    const view = { left: 0, top: 0, right: 360, bottom: 700 }
    const visible = visiblePdfRegion(page, view)!
    expect(visible).toEqual({ left: 1100, top: 400, right: 1460, bottom: 1100 })
    const padded = paddedPdfRegion(visible, 3000, 4200, 3.5, MAX_CANVAS_PIXELS_TOUCH)
    expect(canvasOutputScale(padded.right - padded.left, padded.bottom - padded.top, 3.5, MAX_CANVAS_PIXELS_TOUCH)).toBe(3.5)
    expect(containsPdfRegion(padded, { ...visible, right: visible.right + 20 })).toBe(true)
    expect(visiblePdfRegion(page, { ...view, left: 2100, right: 2400 })).toBeNull()
  })
})

describe('pickPagesToRelease', () => {
  it('releases nothing while within the budget', () => {
    expect(pickPagesToRelease([1, 2, 3], new Set([2]), 2, 10, 1)).toEqual([])
  })

  it('releases the pages farthest from the current page first', () => {
    const rendered = [1, 2, 3, 4, 5, 6, 7, 8]
    expect(pickPagesToRelease(rendered, new Set([5]), 5, 5, 1)).toEqual([1, 2, 8])
  })

  it('never releases a visible page or a neighbour of the current page', () => {
    // Zoomed out far enough that every rendered page is on screen.
    const rendered = [1, 2, 3, 4, 5, 6]
    expect(pickPagesToRelease(rendered, new Set(rendered), 3, 2, 1)).toEqual([])
    // Neighbours within the keep radius survive even when off screen.
    expect(pickPagesToRelease([4, 5, 6], new Set([5]), 5, 1, 1)).toEqual([])
  })
})

describe('pinchPreviewTransform', () => {
  it('scales around the start midpoint and follows the fingers', () => {
    expect(pinchPreviewTransform({ startX: 100, startY: 200, x: 110, y: 190, ratio: 1.5 }))
      .toBe('translate(10px, -10px) scale(1.5)')
  })
})
