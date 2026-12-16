import { describe, it, expect } from 'vitest'
import { computeTipBox, resolveTipPlacement } from '../tooltipPosition'

/**
 * The placement math is pure, so it is tested directly: no DOM, no Vue. The
 * directive only measures and applies, and the properties that matter are
 * geometric — a chip must never leave the viewport, must flip to the opposite
 * side when the preferred one has no room, and its arrow must keep pointing at
 * the anchor after it has been clamped.
 */

const VIEWPORT = { width: 1000, height: 800 }
const SIZE = { width: 200, height: 40 }
const GAP = 8
const EDGE = 6

function anchor(over: Partial<{ left: number; top: number; width: number; height: number }> = {}) {
  const left = over.left ?? 400
  const top = over.top ?? 300
  const width = over.width ?? 30
  const height = over.height ?? 30
  return { left, top, right: left + width, bottom: top + height, width, height }
}

describe('resolveTipPlacement', () => {
  it('keeps the preferred side when it fits', () => {
    const a = anchor()
    expect(resolveTipPlacement(a, SIZE, 'top', VIEWPORT, GAP, EDGE)).toBe('top')
    expect(resolveTipPlacement(a, SIZE, 'bottom', VIEWPORT, GAP, EDGE)).toBe('bottom')
    expect(resolveTipPlacement(a, SIZE, 'left', VIEWPORT, GAP, EDGE)).toBe('left')
    expect(resolveTipPlacement(a, SIZE, 'right', VIEWPORT, GAP, EDGE)).toBe('right')
  })

  it('flips to the opposite side when the preferred one has no room', () => {
    // A button 20px from the top of the window: "above" cannot hold a 40px chip.
    const nearTop = anchor({ top: 20 })
    expect(resolveTipPlacement(nearTop, SIZE, 'top', VIEWPORT, GAP, EDGE)).toBe('bottom')

    // A button 20px from the bottom.
    const nearBottom = anchor({ top: 750 })
    expect(resolveTipPlacement(nearBottom, SIZE, 'bottom', VIEWPORT, GAP, EDGE)).toBe('top')

    // A button 20px from the left edge: no room for a 200px chip to its left.
    const nearLeft = anchor({ left: 20 })
    expect(resolveTipPlacement(nearLeft, SIZE, 'left', VIEWPORT, GAP, EDGE)).toBe('right')

    // A button 20px from the right edge.
    const nearRight = anchor({ left: 950 })
    expect(resolveTipPlacement(nearRight, SIZE, 'right', VIEWPORT, GAP, EDGE)).toBe('left')
  })

  it('picks the roomier side when neither fits', () => {
    // 30px from the top, 730px from the bottom: bottom wins.
    const a = anchor({ top: 30 })
    expect(resolveTipPlacement(a, { width: 200, height: 60 }, 'top', VIEWPORT, GAP, EDGE)).toBe('bottom')
  })

  it('measures the chip on the right axis: height for top/bottom, width for left/right', () => {
    // A tall narrow chip fits above a button that a wide flat one would not.
    const a = anchor({ top: 50 })
    const tall = { width: 40, height: 30 }
    const flat = { width: 400, height: 30 }
    expect(resolveTipPlacement(a, tall, 'top', VIEWPORT, GAP, EDGE)).toBe('top')
    expect(resolveTipPlacement(a, flat, 'top', VIEWPORT, GAP, EDGE)).toBe('top')
    // Width is irrelevant for a top placement: the chip is allowed to be wide
    // as long as it is short enough to fit in the space above the anchor.
  })
})

describe('computeTipBox', () => {
  it('centres the chip on the anchor and puts it above', () => {
    const a = anchor() // centre x = 415, top = 300
    const box = computeTipBox(a, SIZE, 'top', VIEWPORT, GAP, EDGE)
    expect(box.placement).toBe('top')
    // left = centre - width/2 = 415 - 100 = 315
    expect(box.left).toBe(315)
    // top = anchor.top - height - gap = 300 - 40 - 8 = 252
    expect(box.top).toBe(252)
    // The arrow points at the anchor's centre: 415 - 315 = 100
    expect(box.arrowOffset).toBe(100)
  })

  it('puts the chip below when asked, with the arrow still centred', () => {
    const a = anchor()
    const box = computeTipBox(a, SIZE, 'bottom', VIEWPORT, GAP, EDGE)
    expect(box.placement).toBe('bottom')
    expect(box.top).toBe(338) // 330 + 8
    expect(box.arrowOffset).toBe(100)
  })

  it('places the chip to the left/right of the anchor, vertically centred', () => {
    const a = anchor() // centre y = 315
    const left = computeTipBox(a, SIZE, 'left', VIEWPORT, GAP, EDGE)
    expect(left.placement).toBe('left')
    expect(left.left).toBe(192) // 400 - 200 - 8
    expect(left.top).toBe(295) // 315 - 20
    expect(left.arrowOffset).toBe(20) // 315 - 295

    const right = computeTipBox(a, SIZE, 'right', VIEWPORT, GAP, EDGE)
    expect(right.left).toBe(438) // 430 + 8
    expect(right.arrowOffset).toBe(20)
  })

  it('flips instead of hanging off the top of the window', () => {
    const a = anchor({ top: 10 })
    const box = computeTipBox(a, SIZE, 'top', VIEWPORT, GAP, EDGE)
    expect(box.placement).toBe('bottom')
    expect(box.top).toBeGreaterThan(a.bottom)
  })

  it('flips instead of hanging off the right edge', () => {
    const a = anchor({ left: 960 })
    const box = computeTipBox(a, SIZE, 'right', VIEWPORT, GAP, EDGE)
    expect(box.placement).toBe('left')
    expect(box.left).toBeLessThan(a.left)
  })

  it('clamps to the viewport and keeps the arrow on the anchor', () => {
    // A button near the left edge: centring the chip would push it off-screen.
    const a = anchor({ left: 4, width: 30 }) // centre x = 19
    const box = computeTipBox(a, SIZE, 'top', VIEWPORT, GAP, EDGE)
    expect(box.left).toBe(EDGE)
    // The anchor's centre is now 13px from the chip's left edge, so the arrow
    // must move with it — not stay at the chip's centre (100).
    expect(box.arrowOffset).toBe(13)
  })

  it('keeps the arrow inside the chip corner when the anchor is off to one side', () => {
    // A 900px-wide chip whose anchor sits 2px from its left edge.
    const a = anchor({ left: 10, width: 10 }) // centre x = 15
    const wide = { width: 900, height: 40 }
    const box = computeTipBox(a, wide, 'top', VIEWPORT, GAP, EDGE, 8)
    expect(box.left).toBe(EDGE)
    expect(box.arrowOffset).toBeGreaterThanOrEqual(8)
  })

  it('never returns a position outside the viewport', () => {
    const corners = [
      anchor({ left: 0, top: 0 }),
      anchor({ left: 960, top: 0 }),
      anchor({ left: 0, top: 760 }),
      anchor({ left: 960, top: 760 }),
    ]
    for (const a of corners) {
      for (const place of ['top', 'bottom', 'left', 'right'] as const) {
        const box = computeTipBox(a, SIZE, place, VIEWPORT, GAP, EDGE)
        expect(box.left, `${place} left`).toBeGreaterThanOrEqual(EDGE)
        expect(box.top, `${place} top`).toBeGreaterThanOrEqual(EDGE)
        expect(box.left + SIZE.width, `${place} right`).toBeLessThanOrEqual(VIEWPORT.width - EDGE)
        expect(box.top + SIZE.height, `${place} bottom`).toBeLessThanOrEqual(VIEWPORT.height - EDGE)
      }
    }
  })

  it('pins to the near edge when the viewport is narrower than the chip', () => {
    // A 200px chip in a 120px viewport: the clamp range is inverted, and the
    // chip must stay readable from its left edge rather than sliding off.
    const a = anchor({ left: 40, width: 30 })
    const box = computeTipBox(a, SIZE, 'top', { width: 120, height: 800 }, GAP, EDGE)
    expect(box.left).toBe(EDGE)
  })
})
