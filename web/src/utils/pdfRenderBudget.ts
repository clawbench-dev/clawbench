/**
 * Render budget for the PDF preview (PdfPreview.vue).
 *
 * Touch hosts (Android, HarmonyOS) paint every page on the main thread at the
 * device pixel ratio, and their screens run at ~3x. Without a budget a zoomed
 * page asks for tens of megapixels per canvas and every visited page keeps its
 * bitmap, which is what made dragging and pinching stutter. These helpers hold
 * the pure parts of that budget so they can be tested without a canvas.
 */

/**
 * Canvas pixel cap per page on touch devices. Same value pdf.js's own viewer
 * uses for mobile browsers (5 MP).
 */
export const MAX_CANVAS_PIXELS_TOUCH = 5242880

/** Canvas pixel cap per page elsewhere (pdf.js viewer default, 32 MP). */
export const MAX_CANVAS_PIXELS = 2 ** 25

/**
 * Backing-store scale for a page drawn at `width` x `height` CSS pixels.
 *
 * Normally the device pixel ratio, so text stays crisp. When that would exceed
 * `maxPixels`, the scale shrinks just enough to fit: the page is then slightly
 * soft at high zoom instead of stalling the GPU.
 */
export function canvasOutputScale(width: number, height: number, dpr: number, maxPixels: number): number {
  const ratio = dpr > 0 ? dpr : 1
  const area = width * height
  if (!(area > 0) || area * ratio * ratio <= maxPixels) return ratio
  return Math.sqrt(maxPixels / area)
}

/**
 * Rendered pages whose canvases should be released to stay within `max`.
 *
 * Pages on screen (`visible`) and within `keepRadius` of the current page are
 * never released; among the rest the farthest from `center` go first.
 */
export function pickPagesToRelease(
  rendered: Iterable<number>,
  visible: ReadonlySet<number>,
  center: number,
  max: number,
  keepRadius: number,
): number[] {
  const all = [...rendered]
  if (all.length <= max) return []
  const candidates = all
    .filter((p) => !visible.has(p) && Math.abs(p - center) > keepRadius)
    .sort((a, b) => Math.abs(b - center) - Math.abs(a - center))
  return candidates.slice(0, all.length - max)
}

export interface PinchPreview {
  /** Finger midpoint when the pinch started (client px). */
  startX: number
  startY: number
  /** Current finger midpoint (client px). */
  x: number
  y: number
  /** Current zoom relative to the scale at pinch start. */
  ratio: number
}

/**
 * CSS transform that previews a pinch without re-laying-out the document.
 *
 * Applied with `transform-origin` at the start midpoint, it scales around the
 * point between the fingers and follows them as they move, so the content
 * under the fingers stays under the fingers.
 */
export function pinchPreviewTransform(p: PinchPreview): string {
  const dx = p.x - p.startX
  const dy = p.y - p.startY
  return `translate(${dx}px, ${dy}px) scale(${p.ratio})`
}
