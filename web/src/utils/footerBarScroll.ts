/**
 * Footer action bars: one row, drag / wheel scroll, edge fade only on overflow.
 *
 * Every footer bar (dialog footers, the settings page's persistent footer, the
 * task / proxy / meeting / chat footers) is one nowrap row of `.fbtn` pills
 * that scrolls sideways when the row does not fit. Three affordances make that
 * usable with a plain mouse, and they are wired here ONCE for every bar instead
 * of being re-declared per component:
 *
 *   - drag-to-scroll (utils/dragScroll) — the scrollbar is hidden, so a mouse
 *     has no other way to move the row sideways;
 *   - horizontal wheel (utils/horizontalWheelScroll) — a vertical wheel over a
 *     horizontal strip would otherwise scroll the page instead of the strip;
 *   - an edge fade (assets/modal-footer-btn.css) on the side that still hides
 *     actions — stamped from the measured geometry, so a bar whose actions fit
 *     never shows a fade.
 *
 * Bars are found by class name (FOOTER_BAR_SELECTOR) and re-scanned on DOM
 * mutations: footers are plain markup in ~20 components, several of them
 * teleported into a slot that is filled later, so a scan at install time alone
 * would miss most of them. Same approach as utils/svgMediaFit.ts.
 */
import { attachDragScroll } from './dragScroll'
import { onHorizontalWheel } from './horizontalWheelScroll'

/**
 * The footer bars that scroll sideways.
 *
 * Must stay in sync with the two selector lists in assets/modal-footer-btn.css
 * (hidden scrollbar + edge fade) — footerScroll.test.ts pins the pair.
 */
export const FOOTER_BAR_CLASSES = [
  'modal-footer',
  'bs-footer',
  'meeting-footer',
  'detail-actions',
  'form-footer',
  'settings-page__footer-panel',
  'dlg-actions',
  'kcd-footer',
  'ad-footer-actions',
  'ug-footer',
  'detail-footer-row',
  'queued-bar-footer',
  'proxy-footer',
  'chat-readonly-footer',
  'si-footer',
  'market-detail__footer',
  'mail-compose__actions',
  'create-agent-wizard__actions',
] as const

export const FOOTER_BAR_SELECTOR = FOOTER_BAR_CLASSES.map((c) => `.${c}`).join(',')

/** The measured geometry the fade decision needs. */
export interface FooterBarGeometry {
  scrollLeft: number
  scrollWidth: number
  clientWidth: number
  dataset: DOMStringMap
}

/**
 * Stamp the fade / scroll flags for one bar from its measured scroll geometry.
 *
 * Exported so the decision is testable on its own: jsdom has no layout, the
 * unit test hands it a hand-set scrollLeft / scrollWidth / clientWidth.
 *
 * A bar that fits gets neither attribute — no fade, no grab cursor.
 */
export function applyFooterFade(el: FooterBarGeometry): void {
  // 1px tolerance for sub-pixel rounding, same as ActionBar / horizontalWheelScroll.
  const overflowing = el.scrollWidth > el.clientWidth + 1
  if (!overflowing) {
    delete el.dataset.footerFade
    delete el.dataset.footerScroll
    return
  }
  el.dataset.footerScroll = '1'
  const hiddenLeft = el.scrollLeft > 1
  const hiddenRight = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
  el.dataset.footerFade = hiddenLeft && hiddenRight ? 'both' : hiddenLeft ? 'left' : hiddenRight ? 'right' : 'none'
}

function asElement(node: Node): Element | null {
  return node.nodeType === 1 ? (node as Element) : null
}

/**
 * Wire every footer bar under `root`, and keep wiring the ones that appear
 * later. Returns a disposer (used by the tests; the app installs it once).
 */
export function installFooterBarScroll(root: ParentNode | null = null): () => void {
  const base: ParentNode | null = root ?? (typeof document === 'undefined' ? null : document)
  if (!base) return () => {}

  const wired = new Map<HTMLElement, () => void>()
  const resizeObserver =
    typeof ResizeObserver === 'function'
      ? new ResizeObserver((entries) => {
          for (const entry of entries) applyFooterFade(entry.target as HTMLElement)
        })
      : null

  function wire(el: HTMLElement): void {
    if (wired.has(el)) return
    const stopDrag = attachDragScroll(el)
    const onWheel = (e: WheelEvent) => onHorizontalWheel(e)
    const onScroll = () => applyFooterFade(el)
    el.addEventListener('wheel', onWheel, { passive: false })
    el.addEventListener('scroll', onScroll, { passive: true })
    // Conditional actions appear / disappear without resizing the bar, and a
    // teleported row lands after the bar is already in the DOM.
    const childObserver =
      typeof MutationObserver === 'function' ? new MutationObserver(() => applyFooterFade(el)) : null
    childObserver?.observe(el, { childList: true, subtree: true })
    resizeObserver?.observe(el)
    applyFooterFade(el)
    wired.set(el, () => {
      stopDrag()
      el.removeEventListener('wheel', onWheel)
      el.removeEventListener('scroll', onScroll)
      childObserver?.disconnect()
      resizeObserver?.unobserve(el)
    })
  }

  function scan(node: Node): void {
    const el = asElement(node)
    if (!el) return
    if (el.matches(FOOTER_BAR_SELECTOR)) wire(el as HTMLElement)
    for (const hit of Array.from(el.querySelectorAll(FOOTER_BAR_SELECTOR))) wire(hit as HTMLElement)
  }

  function unwire(node: Node): void {
    const el = asElement(node)
    if (!el) return
    const gone = Array.from(el.querySelectorAll(FOOTER_BAR_SELECTOR))
    if (el.matches(FOOTER_BAR_SELECTOR)) gone.unshift(el)
    for (const hit of gone) {
      const dispose = wired.get(hit as HTMLElement)
      if (dispose && !(hit as HTMLElement).isConnected) {
        dispose()
        wired.delete(hit as HTMLElement)
      }
    }
  }

  if (base instanceof Element && base.matches(FOOTER_BAR_SELECTOR)) wire(base as HTMLElement)
  for (const hit of Array.from(base.querySelectorAll(FOOTER_BAR_SELECTOR))) wire(hit as HTMLElement)

  let docObserver: MutationObserver | null = null
  const observeTarget: Node | null =
    typeof Document !== 'undefined' && base instanceof Document
      ? (base.body ?? base.documentElement)
      : (base as Node)
  if (typeof MutationObserver === 'function' && observeTarget) {
    // Batched per animation frame: the transcript replaces its innerHTML on
    // every streaming frame, and scanning each added node synchronously would
    // run a class-matching query per streaming tick.
    const pendingAdded: Node[] = []
    const pendingRemoved: Node[] = []
    let frame = 0
    const flush = () => {
      frame = 0
      for (const node of pendingRemoved.splice(0)) unwire(node)
      for (const node of pendingAdded.splice(0)) scan(node)
    }
    docObserver = new MutationObserver((records) => {
      for (const record of records) {
        for (const node of Array.from(record.addedNodes)) pendingAdded.push(node)
        for (const node of Array.from(record.removedNodes)) pendingRemoved.push(node)
      }
      if (frame) return
      if (typeof requestAnimationFrame === 'function') frame = requestAnimationFrame(flush)
      else flush()
    })
    docObserver.observe(observeTarget, { childList: true, subtree: true })
  }

  return () => {
    docObserver?.disconnect()
    for (const dispose of wired.values()) dispose()
    wired.clear()
  }
}
