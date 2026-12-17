/**
 * Tooltip placement math — the pure half of the shared tooltip.
 *
 * The chip is a `position: fixed` element teleported to `<body>`, so its
 * position has to be computed from the anchor's viewport rect and its own
 * measured size. All of that is arithmetic, so it lives here (no DOM, no Vue)
 * and is pinned by unit tests; the directive only measures and applies.
 *
 * Four placements, and the three rules that make "auto" feel automatic:
 *   1. the preferred side wins when the chip fits there;
 *   2. otherwise the OPPOSITE side is tried (a button near the top of the
 *      window must not have its tooltip cut off above the viewport);
 *   3. when neither side fits, the side with more room wins, and the chip is
 *      still clamped to the viewport on its cross axis.
 *
 * The arrow always points at the anchor's centre — clamped so it can never
 * slide off the chip's own rounded corner.
 */

export type TipPlacement = 'top' | 'bottom' | 'left' | 'right'

export interface TipAnchorRect {
  left: number
  top: number
  right: number
  bottom: number
  width: number
  height: number
}

export interface TipSize {
  width: number
  height: number
}

export interface TipViewport {
  width: number
  height: number
}

export interface TipBox {
  left: number
  top: number
  /** The side the chip actually ended up on (may differ from the preferred one). */
  placement: TipPlacement
  /**
   * Offset of the arrow's CENTRE along the chip's cross axis, in CSS px, from
   * the chip's left edge (top/bottom placements) or top edge (left/right).
   */
  arrowOffset: number
}

const OPPOSITE: Record<TipPlacement, TipPlacement> = {
  top: 'bottom',
  bottom: 'top',
  left: 'right',
  right: 'left',
}

/** How much room is left on one side of the anchor, after the gap and the edge margin. */
function roomOn(
  anchor: TipAnchorRect,
  viewport: TipViewport,
  place: TipPlacement,
  gap: number,
  edge: number,
): number {
  switch (place) {
    case 'top': return anchor.top - edge - gap
    case 'bottom': return viewport.height - anchor.bottom - edge - gap
    case 'left': return anchor.left - edge - gap
    default: return viewport.width - anchor.right - edge - gap
  }
}

/** How much room the chip needs on a side — its height for top/bottom, its width for left/right. */
function needOn(place: TipPlacement, size: TipSize): number {
  return place === 'top' || place === 'bottom' ? size.height : size.width
}

/** Pick the side to draw on: preferred → opposite → the roomier of the two. */
export function resolveTipPlacement(
  anchor: TipAnchorRect,
  size: TipSize,
  preferred: TipPlacement,
  viewport: TipViewport,
  gap: number,
  edge: number,
): TipPlacement {
  const preferredRoom = roomOn(anchor, viewport, preferred, gap, edge)
  if (preferredRoom >= needOn(preferred, size)) return preferred
  const other = OPPOSITE[preferred]
  const otherRoom = roomOn(anchor, viewport, other, gap, edge)
  if (otherRoom >= needOn(other, size)) return other
  return otherRoom > preferredRoom ? other : preferred
}

function clamp(value: number, min: number, max: number): number {
  // `max < min` happens on a viewport narrower than the chip + its two edge
  // margins; pinning to `min` keeps the chip's near edge readable instead of
  // letting it slide off the other side.
  if (max < min) return min
  return Math.min(Math.max(value, min), max)
}

/**
 * Where the chip goes, given the anchor, the chip's measured size, and the side
 * we would like to use.
 */
export function computeTipBox(
  anchor: TipAnchorRect,
  size: TipSize,
  preferred: TipPlacement,
  viewport: TipViewport,
  gap: number,
  edge: number,
  /** Half the arrow's own size, so the arrow can be kept inside the rounded corner. */
  arrowInset: number = 8,
): TipBox {
  const placement = resolveTipPlacement(anchor, size, preferred, viewport, gap, edge)

  const anchorCenterX = anchor.left + anchor.width / 2
  const anchorCenterY = anchor.top + anchor.height / 2

  let left: number
  let top: number
  let arrowOffset: number

  if (placement === 'top' || placement === 'bottom') {
    left = clamp(anchorCenterX - size.width / 2, edge, viewport.width - size.width - edge)
    top = placement === 'top' ? anchor.top - size.height - gap : anchor.bottom + gap
    arrowOffset = clamp(anchorCenterX - left, arrowInset, Math.max(arrowInset, size.width - arrowInset))
  } else {
    top = clamp(anchorCenterY - size.height / 2, edge, viewport.height - size.height - edge)
    left = placement === 'left' ? anchor.left - size.width - gap : anchor.right + gap
    arrowOffset = clamp(anchorCenterY - top, arrowInset, Math.max(arrowInset, size.height - arrowInset))
  }

  return { left, top, placement, arrowOffset }
}
