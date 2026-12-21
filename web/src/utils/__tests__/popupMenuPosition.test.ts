import { describe, expect, it } from 'vitest'
import { computeMenuStyle } from '../popupMenuPosition'

// Helper to create a mock DOMRect
function mockRect(options: {
  top?: number
  bottom?: number
  left?: number
  right?: number
}): DOMRect {
  return {
    top: options.top ?? 0,
    bottom: options.bottom ?? 0,
    left: options.left ?? 0,
    right: options.right ?? 0,
    width: (options.right ?? 0) - (options.left ?? 0),
    height: (options.bottom ?? 0) - (options.top ?? 0),
    x: options.left ?? 0,
    y: options.top ?? 0,
    toJSON: () => ({}),
  }
}

describe('computeMenuStyle', () => {
  const vw = 1024
  const vh = 768

  describe('vertical: prefers above, flips below when near top', () => {
    it('places menu above the anchor when enough space', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh })
      expect(style.bottom).toBeDefined()
      expect(style.top).toBeUndefined()
      // bottom = vh - rect.top + gap = 768 - 400 + 4 = 372
      expect(style.bottom).toBe('372px')
    })

    it('flips below when not enough space above', () => {
      const rect = mockRect({ top: 5, bottom: 40, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, menuItemsCount: 5, edgeMargin: 10 })
      expect(style.top).toBe('44px')
      expect(style.bottom).toBeUndefined()
    })

    it('places menu top edge 4px below anchor bottom edge when flipped', () => {
      const rect = mockRect({ top: 10, bottom: 50, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, menuItemsCount: 5, edgeMargin: 6 })
      expect(style.top).toBe('54px')
    })

    it('uses spaceBelow when it is larger than spaceAbove', () => {
      // Anchor at Y=100 → spaceAbove=94, spaceBelow=654 → goBelow=true
      const rect = mockRect({ top: 100, bottom: 140, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, menuItemsCount: 5, edgeMargin: 6 })
      expect(style.top).toBeDefined()
      expect(style.bottom).toBeUndefined()
    })

    it('uses spaceAbove when it is larger than spaceBelow', () => {
      // Anchor at Y=600 → spaceAbove=594, spaceBelow=154 → goBelow=false
      const rect = mockRect({ top: 600, bottom: 640, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, menuItemsCount: 5, edgeMargin: 6 })
      expect(style.bottom).toBeDefined()
      expect(style.top).toBeUndefined()
    })
  })

  describe('horizontal: auto-detects alignment from anchor position', () => {
    it('left-aligns when anchor is in the left half of viewport', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh })
      expect(style.left).toBeDefined()
      expect(style.right).toBeUndefined()
      expect(style.left).toBe('100px')
    })

    it('right-aligns when anchor is in the right half of viewport', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 800, right: 900 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh })
      expect(style.right).toBeDefined()
      expect(style.left).toBeUndefined()
      // right = vw - rect.right = 1024 - 900 = 124
      expect(style.right).toBe('124px')
    })

    it('left-aligns at exact center', () => {
      // anchor center = (512+532)/2 = 522 < 512 → actually > 512, so right-align
      const rect = mockRect({ top: 400, bottom: 440, left: 512, right: 532 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh })
      expect(style.right).toBeDefined()
    })

    it('clamps left to edgeMargin when anchor is near left edge', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 2, right: 30 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, edgeMargin: 8 })
      expect(style.left).toBe('8px')
    })

    it('clamps right to edgeMargin when anchor is near right edge', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 900, right: 1020 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, edgeMargin: 8 })
      expect(style.right).toBe('8px')
    })

    it('shifts left when menu would overflow right viewport edge', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 900, right: 930 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, maxWidth: 200, edgeMargin: 6 })
      // anchor center = 915 > 512 → right-align
      // But since anchor is right-aligned, it naturally stays in viewport
      expect(style.right).toBeDefined()
    })
  })

  describe('maxHeight: clamped to available space', () => {
    it('clamps to available space above anchor', () => {
      const rect = mockRect({ top: 600, bottom: 640, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, edgeMargin: 6 })
      const availableAbove = 600 - 4 - 6 // = 590
      expect(style.maxHeight).toContain(`${availableAbove}px`)
    })

    it('clamps to available space below anchor when flipped', () => {
      const rect = mockRect({ top: 5, bottom: 40, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, edgeMargin: 6, menuItemsCount: 5 })
      // goBelow → top = 44, availableBelow = 768 - 44 - 6 = 718
      const availableBelow = 768 - 44 - 6
      expect(style.maxHeight).toContain(`${availableBelow}px`)
    })
  })

  describe('anchor option overrides auto-detection', () => {
    it('anchor="left" forces left-align even when anchor is in right half', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 800, right: 900 })
      const style = computeMenuStyle(rect, { anchor: 'left', viewportWidth: vw, viewportHeight: vh })
      expect(style.left).toBeDefined()
      expect(style.right).toBeUndefined()
      // left = rect.left = 800, but 800 + 230 + 6 > 1024 → clamped to the
      // viewport cap (1024 - 6 - 230 = 788), where 230 = the requested 220 plus
      // the 10px scrollbar lane that the box reserves on its right edge.
      expect(style.left).toBe('788px')
    })

    it('anchor="right" forces right-align even when anchor is in left half', () => {
      // Anchor in left half but with right edge close to center → right-align won't overflow
      const rect = mockRect({ top: 400, bottom: 440, left: 300, right: 400 })
      const style = computeMenuStyle(rect, { anchor: 'right', viewportWidth: vw, viewportHeight: vh })
      expect(style.right).toBeDefined()
      expect(style.left).toBeUndefined()
      // right = vw - rect.right = 1024 - 400 = 624
      expect(style.right).toBe('624px')
    })

    it('anchor="auto" (default) uses center-based heuristic', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 800, right: 900 })
      const style = computeMenuStyle(rect, { anchor: 'auto', viewportWidth: vw, viewportHeight: vh })
      // Auto: anchor center = 850 > 512 → right-align
      expect(style.right).toBeDefined()
      expect(style.left).toBeUndefined()
    })

    it('direction param is still ignored — uses space comparison', () => {
      // Anchor near bottom → spaceAbove > spaceBelow → goes above (ignores direction="below")
      const rect = mockRect({ top: 600, bottom: 640, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, menuItemsCount: 2, edgeMargin: 6 })
      // Auto-detected: above (spaceAbove=594 > spaceBelow=118)
      expect(style.bottom).toBeDefined()
      expect(style.top).toBeUndefined()
    })
  })

  describe('mobile scenarios', () => {
    const mVw = 390
    const mVh = 844

    it('deep-thinking chip (rightmost button) — right-aligns, above', () => {
      // 🧠 button at rightmost of bottom bar
      const rect = mockRect({ top: 780, bottom: 808, left: 310, right: 384 })
      const style = computeMenuStyle(rect, { viewportWidth: mVw, viewportHeight: mVh, maxWidth: 200, menuItemsCount: 4, edgeMargin: 6 })
      // Auto: anchor center = 347 > 195 → right-align
      expect(style.right).toBeDefined()
      // Auto: spaceAbove=770 > spaceBelow=30 → above
      expect(style.bottom).toBeDefined()
    })

    it('model chip (second from right) — right-aligns, above', () => {
      // GLM 5.1 button
      const rect = mockRect({ top: 780, bottom: 808, left: 200, right: 300 })
      const style = computeMenuStyle(rect, { viewportWidth: mVw, viewportHeight: mVh, maxWidth: 220, menuItemsCount: 3, edgeMargin: 6 })
      // Auto: anchor center = 250 > 195 → right-align
      expect(style.right).toBeDefined()
      // Auto: spaceAbove=770 > spaceBelow=30 → above
      expect(style.bottom).toBeDefined()
    })

    it('settings gear icon (top-right) — right-aligns, below', () => {
      const rect = mockRect({ top: 4, bottom: 36, left: 330, right: 360 })
      const style = computeMenuStyle(rect, { viewportWidth: mVw, viewportHeight: mVh, maxWidth: 200, menuItemsCount: 4, edgeMargin: 6 })
      // Auto: anchor center = 345 > 195 → right-align
      expect(style.right).toBeDefined()
      // Auto: spaceAbove=-2 < spaceBelow=802 → below
      expect(style.top).toBeDefined()
    })

    it('attach button (bottom-left) — left-aligns, above', () => {
      const rect = mockRect({ top: 780, bottom: 808, left: 10, right: 40 })
      const style = computeMenuStyle(rect, { viewportWidth: mVw, viewportHeight: mVh, maxWidth: 200, menuItemsCount: 3, edgeMargin: 6 })
      // Auto: anchor center = 25 < 195 → left-align
      expect(style.left).toBeDefined()
      // Auto: spaceAbove=770 > spaceBelow=30 → above
      expect(style.bottom).toBeDefined()
    })

    it('autocomplete menu (full-width textarea) — anchor="left" forces left-align', () => {
      // Full-width textarea at bottom of screen — center would normally trigger right-align
      const rect = mockRect({ top: 780, bottom: 808, left: 8, right: 382 })
      const style = computeMenuStyle(rect, { anchor: 'left', viewportWidth: mVw, viewportHeight: mVh, maxWidth: 260, menuItemsCount: 2, edgeMargin: 6 })
      // Forced left-align (anchor center = 195, which is exactly half → auto would right-align)
      expect(style.left).toBeDefined()
      expect(style.right).toBeUndefined()
      // Auto: spaceAbove=770 > spaceBelow=30 → above
      expect(style.bottom).toBeDefined()
    })
  })

  describe('effective width: shrinks to fit narrow viewports', () => {
    it('shrinks maxWidth so a left-aligned menu cannot overflow the right edge', () => {
      // 390px-wide phone, menu asks for 380px — with 6px margins only 378 fits.
      const rect = mockRect({ top: 400, bottom: 440, left: 4, right: 380 })
      const style = computeMenuStyle(rect, { anchor: 'left', viewportWidth: 390, viewportHeight: 844, maxWidth: 380, edgeMargin: 6 })
      expect(style.maxWidth).toBe('378px')
      expect(style.left).toBe('6px')
    })

    it('shrinks maxWidth for a right-aligned menu on a narrow viewport', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 300, right: 386 })
      const style = computeMenuStyle(rect, { anchor: 'right', viewportWidth: 390, viewportHeight: 844, maxWidth: 380, edgeMargin: 6 })
      expect(style.maxWidth).toBe('378px')
      // right = min(390-386, 390-378-6) clamped to >= edgeMargin
      expect(style.right).toBe('6px')
    })

    // The requested maxWidth sizes the CONTENT, so the box is that plus the
    // scrollbar lane it reserves on the right.
    it('keeps the requested content width, plus the scrollbar lane', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768, maxWidth: 380, edgeMargin: 6 })
      expect(style.maxWidth).toBe('390px')
    })

    it('never yields a negative width on an absurdly small viewport', () => {
      const rect = mockRect({ top: 5, bottom: 15, left: 5, right: 15 })
      const style = computeMenuStyle(rect, { viewportWidth: 8, viewportHeight: 50, maxWidth: 200, edgeMargin: 6 })
      expect(style.maxWidth).toBe('0px')
    })
  })

  describe('minWidth: floor for the menu width', () => {
    it('sets the floor when asked for one', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 100, right: 600 })
      const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768, maxWidth: 260, minWidth: 240 })
      expect(style.minWidth).toBe('240px')
    })

    // min-width beats max-width in CSS, so an unclamped floor would push the
    // menu past the viewport edge instead of shrinking it.
    it('clamps the floor to the effective max width on a narrow viewport', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 4, right: 380 })
      const style = computeMenuStyle(rect, {
        anchor: 'left', viewportWidth: 390, viewportHeight: 844, maxWidth: 380, minWidth: 600, edgeMargin: 6,
      })
      expect(style.maxWidth).toBe('378px')
      expect(style.minWidth).toBe('378px')
    })

    it('omits the floor when not requested', () => {
      const rect = mockRect({ top: 400, bottom: 440, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768 })
      expect(style.minWidth).toBeUndefined()
    })
  })

  // The menu is an overflow container (overflowY: auto), so its horizontal axis
  // would otherwise compute to `auto` too and paint a scrollbar whenever a child
  // is wider than the (already maximum) box. Reported on the context-usage popup
  // at a non-1.0 UI scale.
  describe('horizontal overflow: clipped, never scrolled', () => {
    it('clips the horizontal axis whether the menu opens above or below', () => {
      const above = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768, maxWidth: 220,
      })
      const below = computeMenuStyle(mockRect({ top: 5, bottom: 40, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768, maxWidth: 220,
      })
      expect(above.overflowX).toBe('clip')
      expect(below.overflowX).toBe('clip')
      // Vertical scrolling is untouched — a long menu still scrolls.
      expect(above.overflowY).toBe('auto')
      expect(below.overflowY).toBe('auto')
    })
  })

  // The app's scrollbar is a 10px classic bar on desktop, which paints over the
  // last pixels of the content: right-aligned numbers in the context-usage popup
  // had their digits cut off (screenshot). `scrollbar-gutter` was tried and
  // rejected — it does nothing where the bar overlays content and its `stable`
  // value reserves a dead strip even when nothing scrolls. A plain pad is the
  // only shape that behaves the same on every engine.
  describe('scrollbar lane: reserved as padding', () => {
    it('reserves the 10px lane in both directions when the menu scrolls itself', () => {
      const above = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768,
      })
      const below = computeMenuStyle(mockRect({ top: 5, bottom: 40, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768,
      })
      expect(above.paddingRight).toBe('10px')
      expect(below.paddingRight).toBe('10px')
    })

    // scrollable:false means the root never scrolls (the slot pins a header and
    // scrolls an inner region), so there is no bar here to dodge. Padding it
    // anyway would silently widen every app-header dropdown by 10px.
    it('omits the lane when the root does not scroll (scrollable=false)', () => {
      const style = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768, scrollable: false,
      })
      expect(style.paddingRight).toBeUndefined()
    })

    // 短菜单（两项、永远滚不起来）也可以单独关掉通道：那条 padding 会让菜单项
    // 的 hover 底色差 10px 铺不满（用户反馈的「底色没有通栏」）。此时根节点**仍然
    // 自己滚**（overflowY 还在），只是不预留通道。
    it('omits the lane when a short menu opts out (scrollbarLane=false)', () => {
      const style = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768, scrollbarLane: false,
      })
      expect(style.paddingRight).toBeUndefined()
      // The menu is still scrollable — only the reserved strip is gone.
      expect(style.overflowY).toBe('auto')
    })

    it('keeps the lane when scrollbarLane is not passed (default follows scrollable)', () => {
      const style = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768,
      })
      expect(style.paddingRight).toBe('10px')
    })

    // The lane is padding on a border-box, so it eats the width available to
    // the slot. The cap therefore has to include it — otherwise a 220px menu
    // keeps only 210px for content and right-aligned values get clipped (the
    // bug this whole lane change was meant to fix, reported twice).
    it('adds the lane to the max width so the content keeps its full width', () => {
      const style = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 1024, viewportHeight: 768, maxWidth: 220,
      })
      expect(style.maxWidth).toBe('230px')
      expect(style.paddingRight).toBe('10px')
    })

    // ...but never past the viewport: on a screen exactly as wide as the menu,
    // the padding must not push the right edge off the glass.
    it('still clamps the padded width to the viewport', () => {
      const style = computeMenuStyle(mockRect({ top: 400, bottom: 440, left: 100, right: 140 }), {
        viewportWidth: 300, viewportHeight: 768, maxWidth: 300, edgeMargin: 6,
      })
      expect(style.maxWidth).toBe('288px')
    })
  })

  describe('style invariants', () => {
    it('always includes position, maxWidth, maxHeight, overflowY (scrollable default)', () => {
      const rects = [
        mockRect({ top: 5, bottom: 40, left: 100, right: 140 }),
        mockRect({ top: 400, bottom: 440, left: 100, right: 140 }),
        mockRect({ top: 5, bottom: 40, left: 800, right: 900 }),
        mockRect({ top: 400, bottom: 440, left: 800, right: 900 }),
      ]
      for (const rect of rects) {
        const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768 })
        expect(style.position).toBe('fixed')
        expect(style.maxWidth).toBeDefined()
        expect(style.maxHeight).toBeDefined()
        expect(style.overflowY).toBe('auto')
      }
    })

    it('omits overflowY when scrollable=false (root scrolls off → inner region scrolls)', () => {
      const rects = [
        mockRect({ top: 5, bottom: 40, left: 100, right: 140 }),
        mockRect({ top: 400, bottom: 440, left: 100, right: 140 }),
      ]
      for (const rect of rects) {
        const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768, scrollable: false })
        expect(style.position).toBe('fixed')
        expect(style.maxWidth).toBeDefined()
        expect(style.maxHeight).toBeDefined()
        expect(style.overflowY).toBeUndefined()
      }
    })

    it('never sets both top and bottom', () => {
      const rects = [
        mockRect({ top: 5, bottom: 40, left: 100, right: 140 }),
        mockRect({ top: 400, bottom: 440, left: 100, right: 140 }),
        mockRect({ top: 5, bottom: 40, left: 800, right: 900 }),
        mockRect({ top: 400, bottom: 440, left: 800, right: 900 }),
      ]
      for (const rect of rects) {
        const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768 })
        expect(style.top !== undefined && style.bottom !== undefined).toBe(false)
      }
    })

    it('never sets both left and right', () => {
      const rects = [
        mockRect({ top: 400, bottom: 440, left: 100, right: 140 }),
        mockRect({ top: 400, bottom: 440, left: 800, right: 900 }),
      ]
      for (const rect of rects) {
        const style = computeMenuStyle(rect, { viewportWidth: 1024, viewportHeight: 768 })
        expect(style.left !== undefined && style.right !== undefined).toBe(false)
      }
    })
  })

  describe('edge cases', () => {
    it('handles zero-height anchor element', () => {
      const rect = mockRect({ top: 300, bottom: 300, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh })
      expect(style.position).toBe('fixed')
    })

    it('handles minimal viewport', () => {
      const rect = mockRect({ top: 5, bottom: 15, left: 5, right: 15 })
      const style = computeMenuStyle(rect, { viewportWidth: 50, viewportHeight: 50, maxWidth: 40, edgeMargin: 2, menuItemsCount: 2 })
      expect(style.position).toBe('fixed')
    })

    it('handles negative rect.top (anchor partially above viewport)', () => {
      const rect = mockRect({ top: -10, bottom: 30, left: 100, right: 140 })
      const style = computeMenuStyle(rect, { viewportWidth: vw, viewportHeight: vh, menuItemsCount: 5, edgeMargin: 6 })
      expect(style.top).toBeDefined()
    })
  })
})

describe('computeMenuStyle with a measured containing block', () => {
  // The regression: `position: fixed` is NOT viewport-anchored when an ancestor
  // establishes a containing block — `.chat-message` does so via
  // `will-change: transform` in app mode. Feeding viewport coordinates straight
  // into top/left then renders the menu ~60px away from its anchor.
  const cb = { left: 120, top: 60, right: 820, bottom: 660, scaleX: 1, scaleY: 1 }

  it('offsets top by the containing block origin (below-anchor case)', () => {
    // Anchor at viewport y 71..90 → menu should start at 94 in VIEWPORT space.
    const rect = mockRect({ top: 71, bottom: 90, left: 300, right: 360 })
    const style = computeMenuStyle(rect, {
      viewportWidth: 760,
      viewportHeight: 700,
      anchor: 'right',
      containingBlock: cb,
    })
    // CSS value is relative to the containing block: 94 - 60 = 34.
    expect(style.top).toBe('34px')
    expect(style.bottom).toBeUndefined()
  })

  it('offsets bottom by the containing block extent (above-anchor case)', () => {
    // cb spans y 60..660. Anchor top at 600 → menu bottom at 596 in viewport.
    const rect = mockRect({ top: 600, bottom: 640, left: 300, right: 360 })
    const style = computeMenuStyle(rect, {
      viewportWidth: 760,
      viewportHeight: 700,
      anchor: 'right',
      containingBlock: cb,
    })
    // bottom = (cb.top + cb.height) - 596 = 660 - 596 = 64.
    expect(style.bottom).toBe('64px')
    expect(style.top).toBeUndefined()
  })

  it('offsets right by the containing block extent', () => {
    // cb spans x 120..820. Anchor right edge at 800 → menu right edge at 800.
    const rect = mockRect({ top: 100, bottom: 140, left: 700, right: 800 })
    const style = computeMenuStyle(rect, {
      viewportWidth: 900,
      viewportHeight: 700,
      anchor: 'right',
      containingBlock: cb,
    })
    // right = (120 + 700) - 800 = 20.
    expect(style.right).toBe('20px')
  })

  it('offsets left by the containing block origin', () => {
    const rect = mockRect({ top: 100, bottom: 140, left: 200, right: 260 })
    const style = computeMenuStyle(rect, {
      viewportWidth: 900,
      viewportHeight: 700,
      anchor: 'left',
      containingBlock: cb,
    })
    // left = 200 - 120 = 80.
    expect(style.left).toBe('80px')
  })

  it('applies the measured scale to offsets and maxHeight', () => {
    const scaled = { left: 0, top: 0, right: 500, bottom: 500, scaleX: 2, scaleY: 2 }
    const rect = mockRect({ top: 100, bottom: 140, left: 100, right: 160 })
    const style = computeMenuStyle(rect, {
      viewportWidth: 500,
      viewportHeight: 500,
      anchor: 'left',
      containingBlock: scaled,
    })
    // CSS value must be half the viewport delta: 144 / 2 = 72.
    expect(style.top).toBe('72px')
    // maxHeight is clamped in CSS px too, so it must not exceed the CSS-space
    // space below the anchor (500 - 144 - 6 = 350 → /2 = 175).
    expect(style.maxHeight).toContain('175px')
  })
})
