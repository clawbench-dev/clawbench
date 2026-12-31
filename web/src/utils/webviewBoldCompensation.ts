/**
 * Android WebView bold compensation for EVERY semibold/bold element.
 *
 * Why: on Android WebView `font-weight: 600 / 700` is synthesized by fattening
 * outlines and often renders lighter than the browser — the reason
 * `css/markdown-common.css` already strokes `strong` with a thin
 * `-webkit-text-stroke` under `[data-webview-mode]`. That per-selector list only
 * covered `strong`/`b`, so headings (600), `th` (600), table labels and every
 * other semibold label stayed thin on the phone.
 *
 * CSS cannot select by computed font-weight, so this module stamps a
 * `data-wv-bold` attribute on every element whose computed weight is ≥ 600 and
 * `css/base.css` styles `[data-webview-mode] [data-wv-bold]`. Every bold element
 * is stamped individually (not just the outermost one): the stroke is inherited,
 * so a lone ancestor stamp would also thicken normal-weight descendants such as
 * an inline `code` inside a heading — base.css resets those back to 0. It only
 * runs when the WebView attribute is present: web / desktop / HarmonyOS never
 * get it (`useAppMode.ts` sets it for Android WebView only, and desktop Chromium
 * already renders a real bold face — stroking it there double-darkens glyphs).
 *
 * Cost control: the walk is two-phase (collect candidates with
 * `getComputedStyle`, then write attributes in one go, so writes cannot
 * invalidate styles mid-walk) and mutations are batched into one
 * `requestAnimationFrame`. Text-only mutations (streaming) add no elements and
 * cost nothing.
 */

export const WEBVIEW_BOLD_ATTR = 'data-wv-bold'

/** The WebView-mode attribute on <html> (see composables/useAppMode.ts). */
const WEBVIEW_MODE_ATTR = 'data-webview-mode'

/** `--font-weight-semibold` — the lowest weight that reads as "bold". */
const MIN_BOLD_WEIGHT = 600

let installed = false
let bodyObserver: MutationObserver | null = null
let rootObserver: MutationObserver | null = null
const pending = new Set<Element>()
let flushScheduled = false

function isBold(el: Element): boolean {
  let weight: string
  try {
    weight = getComputedStyle(el).fontWeight
  } catch {
    return false
  }
  if (weight === 'bold' || weight === 'bolder') return true
  const n = Number.parseInt(weight, 10)
  return !Number.isNaN(n) && n >= MIN_BOLD_WEIGHT
}

/**
 * Collect every bold element in `root`'s subtree (phase 1: read only).
 *
 * Every bold element gets its own stamp, not just the outermost one: the
 * stroke is inherited, so a single stamp on an ancestor would also thicken
 * normal-weight descendants (e.g. inline `code` inside a heading). The CSS
 * resets non-bold descendants of a stamped element, and this walk re-evaluates
 * each element so a class change that drops the weight clears the stale stamp.
 */
function collect(root: Element, out: HTMLElement[]): void {
  if (!(root instanceof HTMLElement)) return
  if (isBold(root)) out.push(root)
  for (const child of Array.from(root.children)) collect(child, out)
}

function flush(): void {
  flushScheduled = false
  if (!document.documentElement.hasAttribute(WEBVIEW_MODE_ATTR)) {
    pending.clear()
    return
  }
  const candidates: HTMLElement[] = []
  const roots: Element[] = []
  for (const root of pending) {
    if (!root.isConnected) continue
    roots.push(root)
    collect(root, candidates)
  }
  pending.clear()
  // Phase 2: one write pass — a data attribute matches our CSS selector, so
  // writing it invalidates style; doing it after all reads avoids a thrash.
  const bold = new Set(candidates)
  for (const el of candidates) el.setAttribute(WEBVIEW_BOLD_ATTR, '')
  // Drop stale stamps inside the walked subtrees (an element that was bold
  // when first seen and is not any more).
  for (const root of roots) {
    for (const el of Array.from(root.querySelectorAll(`[${WEBVIEW_BOLD_ATTR}]`))) {
      if (!bold.has(el as HTMLElement) && !isBold(el)) el.removeAttribute(WEBVIEW_BOLD_ATTR)
    }
  }
}

function schedule(root: Element): void {
  pending.add(root)
  if (flushScheduled) return
  flushScheduled = true
  if (typeof requestAnimationFrame === 'function') requestAnimationFrame(flush)
  else setTimeout(flush, 0)
}

/** Full pass over the document body (first run / after the mode turns on). */
function scanDocument(): void {
  if (!document.body) return
  schedule(document.body)
}

/** Drop every stamp (mode turned off — the CSS is gated, this just keeps the DOM clean). */
function clearAll(): void {
  for (const el of Array.from(document.querySelectorAll(`[${WEBVIEW_BOLD_ATTR}]`))) {
    el.removeAttribute(WEBVIEW_BOLD_ATTR)
  }
}

function onModeChange(): void {
  if (document.documentElement.hasAttribute(WEBVIEW_MODE_ATTR)) scanDocument()
  else clearAll()
}

/**
 * Start compensating bold text in Android WebView. Idempotent (main.ts calls it
 * once; tests may call it repeatedly).
 */
export function installWebviewBoldCompensation(): void {
  if (installed || typeof document === 'undefined') return
  installed = true

  if (document.documentElement.hasAttribute(WEBVIEW_MODE_ATTR)) scanDocument()

  rootObserver = new MutationObserver(onModeChange)
  rootObserver.observe(document.documentElement, {
    attributes: true,
    attributeFilter: [WEBVIEW_MODE_ATTR],
  })

  if (typeof MutationObserver !== 'undefined' && document.body) {
    bodyObserver = new MutationObserver((records) => {
      for (const record of records) {
        for (const node of Array.from(record.addedNodes)) {
          if (node.nodeType !== Node.ELEMENT_NODE) continue
          schedule(node as Element)
        }
      }
    })
    bodyObserver.observe(document.body, { childList: true, subtree: true })
  }
}

/** @internal Reset module state — tests only. */
export function _resetWebviewBoldCompensationForTest(): void {
  installed = false
  bodyObserver?.disconnect()
  rootObserver?.disconnect()
  bodyObserver = null
  rootObserver = null
  pending.clear()
  flushScheduled = false
  if (typeof document !== 'undefined') {
    for (const el of Array.from(document.querySelectorAll(`[${WEBVIEW_BOLD_ATTR}]`))) {
      el.removeAttribute(WEBVIEW_BOLD_ATTR)
    }
  }
}

/** @internal 测试用：立即跑完待处理的批次，不等 rAF。 */
export function _flushWebviewBoldCompensationForTest(): void {
  flush()
}
