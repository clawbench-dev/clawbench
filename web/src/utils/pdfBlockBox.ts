/**
 * 译文栏 ↔ PDF 页面之间的段落几何。
 *
 * 一个段落块（来自 /api/fs/pdf-text）带的是 PDF 坐标（点，y 朝上，页面未旋转
 * 的用户空间）；页面元素用的是 CSS 像素（y 朝下）。换算只在这一个地方做，
 * 画高亮框和「点了一下页面，点中的是哪一段」共用同一份，两边才不会错位。
 *
 * 全是纯函数，不碰 DOM。
 */

export interface PdfBlockBox {
  /** 页面宽度的百分比 */
  left: number
  /** 页面高度的百分比 */
  top: number
  width: number
  height: number
}

export interface PdfBlockLike {
  x?: number
  x2?: number
  y?: number
  y2?: number
}

export interface PdfViewportLike {
  width?: number
  height?: number
}

/** 一块有没有可用的坐标（图片页认字出来的整页块没有）。 */
export function blockHasBox(block: PdfBlockLike | null | undefined): boolean {
  if (!block) return false
  return ['x', 'x2', 'y', 'y2'].every((k) => {
    const v = (block as Record<string, unknown>)[k]
    return typeof v === 'number' && Number.isFinite(v)
  })
}

/**
 * Map a server-side block box (PDF points, y UP, the page's UNROTATED user
 * space) to percentages of the displayed page box (viewer top-left origin,
 * after the page's /Rotate has been applied).
 *
 * pdf.js's viewport.transform encodes exactly that mapping; we apply it by
 * hand so the geometry stays pure and testable. For rotation 0 this reduces
 * to the plain `x / width`, `(height - y2) / height` formula.
 */
export function blockBoxPercent(
  block: PdfBlockLike,
  vp: PdfViewportLike,
  rotationDeg: number,
): PdfBlockBox {
  const rotation = ((rotationDeg % 360) + 360) % 360
  // Displayed viewport size: rotation 90/270 swaps the page's width and height.
  // The viewport passed in (page.getViewport({scale:1})) already carries the
  // rotated dimensions, so derive the unrotated page size from the rotation:
  // for 90/270 the viewport's width IS the page height.
  const swapped = rotation === 90 || rotation === 270
  const displayW = vp.width || 1
  const displayH = vp.height || 1
  const pageW = swapped ? displayH : displayW
  const pageH = swapped ? displayW : displayH
  const { x = 0, x2 = 0, y = 0, y2 = 0 } = block
  let left: number
  let top: number
  let width: number
  let height: number
  switch (rotation) {
    case 90:
      // pdf.js PageViewport transform for rotation 90 (v = pageH - y):
      // u = v, v' = pageW - x; the displayed box is pageH wide, pageW tall.
      left = (pageH - y2) / displayW
      width = (y2 - y) / displayW
      top = (pageW - x2) / displayH
      height = (x2 - x) / displayH
      break
    case 180:
      // u = pageW - x, v' = v.
      left = (pageW - x2) / displayW
      width = (x2 - x) / displayW
      top = (pageH - y2) / displayH
      height = (y2 - y) / displayH
      break
    case 270:
      // u = pageH - v = y, v' = x; the displayed box is pageH wide, pageW tall.
      left = y / displayW
      width = (y2 - y) / displayW
      top = x / displayH
      height = (x2 - x) / displayH
      break
    default:
      left = x / displayW
      width = (x2 - x) / displayW
      top = (pageH - y2) / displayH
      height = (y2 - y) / displayH
      break
  }
  return { left: left * 100, top: top * 100, width: width * 100, height: height * 100 }
}

/**
 * 点击落在段落外面多少（页面的百分比）以内，仍然算「点到了这一段」。
 *
 * 段落之间本来就有空隙，按像素量一个固定值会随缩放飘；按页面的比例算，
 * 任何缩放下手感都一样。2% 大约是 A4 页上 16pt 的留白 —— 够把段落之间的
 * 空当算进来，又不至于隔着图跳到远处的段。
 */
export const BLOCK_HIT_SLACK_PCT = 2

/**
 * 在页面上点了一下（xPct / yPct 是点击点占页面宽高的百分比），点中的是哪一段。
 *
 * 命中顺序：正好落在框里的段落优先；都只落在框外的话，取离得最近的那段；
 * 都超出留白范围就返回 null（点的是图、空白页边，不该跳）。
 */
export function blockAtPoint<T extends PdfBlockLike>(
  blocks: T[] | null | undefined,
  vp: PdfViewportLike | null | undefined,
  rotationDeg: number,
  xPct: number,
  yPct: number,
): T | null {
  if (!Array.isArray(blocks) || !blocks.length || !vp) return null
  if (!(xPct >= 0 && xPct <= 100) || !(yPct >= 0 && yPct <= 100)) return null
  let best: T | null = null
  let bestMiss = Infinity
  let bestArea = Infinity
  for (const block of blocks) {
    if (!blockHasBox(block)) continue
    const box = blockBoxPercent(block, vp, rotationDeg)
    const dx = xPct < box.left ? box.left - xPct
      : xPct > box.left + box.width ? xPct - (box.left + box.width) : 0
    const dy = yPct < box.top ? box.top - yPct
      : yPct > box.top + box.height ? yPct - (box.top + box.height) : 0
    if (dx > BLOCK_HIT_SLACK_PCT || dy > BLOCK_HIT_SLACK_PCT) continue
    const miss = dx + dy
    const area = box.width * box.height
    // 都命中时取更小的一块：两个框重叠处，点的是那个窄的（比如表格里的
    // 一小格），不是包住它的整段。
    if (miss < bestMiss || (miss === bestMiss && area < bestArea)) {
      best = block
      bestMiss = miss
      bestArea = area
    }
  }
  return best
}
