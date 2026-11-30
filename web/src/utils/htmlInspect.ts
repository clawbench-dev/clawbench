/**
 * Element inspector for the HTML preview iframe (the "inspect element" mode).
 *
 * A previewed document is a separate document: its pointer events never reach
 * the host, and the host cannot read its DOM unless it is same-origin (which the
 * preview sandbox guarantees — see buildHtmlPreviewSrc). This module runs
 * INSIDE that document: it draws the hover box and its label there, decides
 * which element is under the pointer, and hands the host a finished quote
 * payload plus an anchor already expressed in host viewport coordinates.
 *
 * Why the box lives in the preview document instead of the host:
 *   - the rects it draws are in the frame's own viewport, so no mapping is
 *     involved and the box cannot lag behind the pointer;
 *   - the host only has to position the quote bar, which is a single mapped
 *     rect (the same mapping the text-selection quote bridge already uses).
 *
 * The host owns everything the user can CLICK (the quote bar): this module only
 * reports selections. Its own nodes are `pointer-events: none`, so
 * elementFromPoint never returns them.
 */

import i18n from '@/i18n'
import type { QuoteData } from '@/composables/useChatContext.ts'
import { mapIframeRectToHost } from '@/utils/iframeSelectionQuote.ts'

/** Visible text cap in the quote (keeps one element from flooding the prompt). */
const MAX_TEXT = 200
/** HTML snippet cap in the quote. */
const MAX_HTML = 300
/** Distance a touch may travel before it counts as a scroll, not a tap. */
const TOUCH_SLOP = 10
/** DevTools' selection blue — recognisable, and readable on any page. */
const ACCENT = '#1a73e8'

export interface ElementIdentity {
  /** Full path from body down, e.g. `main > section.hero > h2.title`. */
  selector: string
  /** Short form for the hover label / bar header: last two segments + size. */
  shortLabel: string
  tag: string
  width: number
  height: number
  /** Visible text, whitespace-collapsed and truncated. */
  text: string
  /** The element's own HTML, whitespace-collapsed and truncated. */
  html: string
}

export interface HtmlElementSelection {
  element: Element
  quote: QuoteData
  /** The element's top edge in HOST viewport coordinates, or null. */
  anchor: DOMRect | null
  /** The identity line the quote bar shows above its actions. */
  contextLabel: string
}

export interface HtmlInspectorCallbacks {
  onSelect: (selection: HtmlElementSelection) => void
  /** Re-reported while the selected element moves (the preview scrolled). */
  onAnchor: (anchor: DOMRect | null) => void
  /** Esc inside the preview, or the document went away. */
  onExit: () => void
}

export interface HtmlInspector {
  /** Select the selected element's parent (stops at body). */
  selectParent: () => void
  /** Drop the locked element and go back to hover-only. */
  clearSelection: () => void
  /**
   * Re-measure the locked element's anchor.
   *
   * The host scrolls the frame ELEMENT (the quick card scrolls its whole body),
   * which moves the element on screen without any scroll inside the document.
   * The bar is `position: fixed`, so it must be told where the element went.
   */
  refreshAnchor: () => void
  dispose: () => void
}

/** Escape a single CSS identifier component (falls back when CSS.escape is absent). */
function escapeIdent(value: string): string {
  const css = (globalThis as { CSS?: { escape?: (v: string) => string } }).CSS
  if (css?.escape) return css.escape(value)
  return value.replace(/[^a-zA-Z0-9_-]/g, (ch) => `\\${ch}`)
}

/** One selector segment: `tag#id`, `tag.class1.class2`, or `tag:nth-child(n)`. */
function segmentFor(el: Element): string {
  const tag = el.tagName.toLowerCase()
  const doc = el.ownerDocument
  // `html` / `body` are unique in a document: a positional suffix there is pure
  // noise (`body:nth-child(2)` — head is the first child).
  if (el === doc.documentElement) return 'html'
  if (el === doc.body) return 'body'
  const id = el.getAttribute('id')
  if (id) return `${tag}#${escapeIdent(id)}`

  const classes = Array.from(el.classList).filter(Boolean).slice(0, 2)
  if (classes.length) return `${tag}.${classes.map(escapeIdent).join('.')}`

  const parent = el.parentElement
  if (!parent) return tag
  const siblings = Array.from(parent.children)
  if (siblings.length <= 1) return tag
  return `${tag}:nth-child(${siblings.indexOf(el) + 1})`
}

/** Full selector path, from body down. */
export function buildElementSelector(el: Element): string {
  const doc = el.ownerDocument
  const parts: string[] = []
  let node: Element | null = el
  while (node && node.nodeType === 1) {
    if (node === doc.documentElement) {
      // `html` is implied; only surface it when it IS the selection.
      if (parts.length === 0) parts.unshift('html')
      break
    }
    parts.unshift(segmentFor(node))
    if (node === doc.body) break
    node = node.parentElement
  }
  return parts.join(' > ') || 'html'
}

function collapseWhitespace(value: string): string {
  return value.replace(/\s+/g, ' ').trim()
}

function truncate(value: string, max: number): string {
  if (value.length <= max) return value
  return `${value.slice(0, max)}…`
}

/** Rendered text of an element (innerText when available, textContent otherwise). */
function visibleTextOf(el: Element): string {
  const withInner = el as HTMLElement
  const raw = typeof withInner.innerText === 'string' ? withInner.innerText : el.textContent || ''
  return collapseWhitespace(raw)
}

/** Everything the label and the quote need to know about one element. */
export function describeElement(el: Element): ElementIdentity {
  const identity = elementIdentity(el)
  return {
    ...identity,
    text: truncate(visibleTextOf(el), MAX_TEXT),
    html: truncate(collapseWhitespace(el.outerHTML || ''), MAX_HTML),
  }
}

/**
 * The cheap half of `describeElement`: selector, tag and box size only.
 *
 * The hover box needs just this — computing `innerText` and `outerHTML` for the
 * whole page on every pointer move would be wasted work (and on a large
 * document, a visible stall).
 */
export function elementIdentity(el: Element): Omit<ElementIdentity, 'text' | 'html'> {
  const rect = el.getBoundingClientRect()
  const selector = buildElementSelector(el)
  const segments = selector.split(' > ')
  const tail = segments.slice(-2).join(' > ')
  const width = Math.round(rect.width)
  const height = Math.round(rect.height)
  return {
    selector,
    shortLabel: `${tail} · ${width}×${height}`,
    tag: el.tagName.toLowerCase(),
    width,
    height,
  }
}

/** Build the quote text from an already-computed identity. */
function quoteTextFor(filePath: string, identity: ElementIdentity): string {
  const t = i18n.global.t
  const lines = [
    t('file.inspect.quoteSource', { path: filePath }),
    t('file.inspect.quoteElement', { selector: identity.selector }),
    t('file.inspect.quoteSize', { width: identity.width, height: identity.height }),
  ]
  if (identity.text) lines.push(t('file.inspect.quoteText', { text: identity.text }))
  lines.push(t('file.inspect.quoteHtml', { html: identity.html }))
  return lines.join('\n')
}

/**
 * The quote payload for one element.
 *
 * The text is what reaches the AI prompt and the quote card, so it names the
 * source file, the path to the element, its size, its visible text and its own
 * HTML — enough to find the block in the source without a line number (a
 * script-generated element has none).
 */
export function buildElementQuote(filePath: string, el: Element): QuoteData {
  return buildElementQuoteFromIdentity(filePath, describeElement(el))
}

/** The same payload when the identity has already been computed. */
export function buildElementQuoteFromIdentity(filePath: string, identity: ElementIdentity): QuoteData {
  return {
    text: quoteTextFor(filePath, identity),
    filePath,
    language: 'html',
    startLine: 0,
    endLine: 0,
    sourceKind: 'file',
  }
}

/**
 * The selected element's top edge in HOST viewport coordinates.
 *
 * Only the TOP edge is expressed: the bar is placed above the element (or just
 * below its top edge when there is no room), and using the full bounding box of
 * a 2000px-tall section would push the "below" fallback off-screen. The rect is
 * clamped into the frame's viewport so an element scrolled half out of view
 * still yields a usable anchor instead of a negative one.
 */
export function elementAnchorInHost(win: Window, el: Element): DOMRect | null {
  const frame = win.frameElement as HTMLElement | null
  if (!frame || typeof frame.getBoundingClientRect !== 'function') return null
  const frameRect = frame.getBoundingClientRect()
  if (!(frameRect.width > 0) || !(frameRect.height > 0)) return null

  const innerWidth = win.innerWidth || 0
  const innerHeight = win.innerHeight || 0
  if (innerWidth <= 0 || innerHeight <= 0) return null

  const rect = el.getBoundingClientRect()
  const top = Math.max(0, Math.min(rect.top, innerHeight - 1))
  const left = Math.max(0, Math.min(rect.left, innerWidth - 1))
  const width = Math.max(1, Math.min(rect.width, innerWidth - left))

  const mapped = mapIframeRectToHost(
    { top, left, width, height: 1 },
    frameRect,
    { width: innerWidth, height: innerHeight },
  )
  return new DOMRect(mapped.left, mapped.top, mapped.width, mapped.height)
}

function applyStyles(el: HTMLElement, styles: Record<string, string>) {
  for (const [key, value] of Object.entries(styles)) {
    el.style.setProperty(key, value)
  }
}

/**
 * Attach the inspector to a preview document.
 *
 * Every listener is registered on that document (pointer events do not bubble
 * out of a frame), and the returned `dispose` removes all of them plus the
 * overlay nodes. A reload creates a NEW document, so the caller re-attaches
 * rather than reusing this instance.
 */
export function attachHtmlInspector(
  win: Window,
  filePath: () => string,
  callbacks: HtmlInspectorCallbacks,
): HtmlInspector {
  const doc = win.document
  const root = doc.documentElement

  let selected: Element | null = null
  let hovered: Element | null = null
  let disposed = false
  let touchStart: { x: number; y: number } | null = null
  let touchMoved = false

  const box = doc.createElement('div')
  box.setAttribute('data-clawbench-inspect-box', '')
  applyStyles(box, {
    position: 'fixed',
    'z-index': '2147483647',
    'pointer-events': 'none',
    display: 'none',
    'box-sizing': 'border-box',
    border: `2px solid ${ACCENT}`,
    'border-radius': '2px',
    background: 'rgba(26, 115, 232, 0.06)',
  })

  const label = doc.createElement('div')
  label.setAttribute('data-clawbench-inspect-label', '')
  applyStyles(label, {
    position: 'fixed',
    'z-index': '2147483647',
    'pointer-events': 'none',
    display: 'none',
    background: ACCENT,
    color: '#fff',
    font: '500 11px/18px ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif',
    padding: '0 6px',
    'border-radius': '3px',
    'white-space': 'nowrap',
    'max-width': '90vw',
    overflow: 'hidden',
    'text-overflow': 'ellipsis',
  })

  const style = doc.createElement('style')
  style.setAttribute('data-clawbench-inspect-style', '')
  style.textContent = `
html, html * {
  cursor: crosshair !important;
  -webkit-user-select: none !important;
  user-select: none !important;
}
`

  root.appendChild(style)
  root.appendChild(box)
  root.appendChild(label)

  function hideBox() {
    box.style.setProperty('display', 'none')
    label.style.setProperty('display', 'none')
  }

  function placeBox(el: Element, locked: boolean) {
    if (!el.isConnected) {
      hideBox()
      return
    }
    const rect = el.getBoundingClientRect()
    box.style.setProperty('display', 'block')
    box.style.setProperty('left', `${rect.left}px`)
    box.style.setProperty('top', `${rect.top}px`)
    box.style.setProperty('width', `${rect.width}px`)
    box.style.setProperty('height', `${rect.height}px`)
    box.style.setProperty('background', locked ? 'rgba(26, 115, 232, 0.12)' : 'rgba(26, 115, 232, 0.06)')

    if (locked) {
      // The quote bar shows the same identity line; two copies would collide.
      label.style.setProperty('display', 'none')
      return
    }
    const text = elementIdentity(el).shortLabel
    label.textContent = text
    label.style.setProperty('display', 'block')
    const labelHeight = label.offsetHeight || 18
    const above = rect.top - labelHeight - 2
    label.style.setProperty('top', `${above >= 0 ? above : rect.top + 1}px`)
    const maxLeft = Math.max(0, (win.innerWidth || 0) - 200)
    label.style.setProperty('left', `${Math.max(0, Math.min(rect.left, maxLeft))}px`)
  }

  function hitTest(x: number, y: number): Element | null {
    // `elementFromPoint` is missing in jsdom and may throw for a detached doc.
    if (typeof doc.elementFromPoint !== 'function') return null
    try {
      return doc.elementFromPoint(x, y)
    } catch {
      return null
    }
  }

  function select(el: Element) {
    selected = el
    hovered = el
    placeBox(el, true)
    // One full read (text + HTML) per selection: the hover path above only
    // computed the cheap identity.
    const identity = describeElement(el)
    callbacks.onSelect({
      element: el,
      quote: buildElementQuoteFromIdentity(filePath(), identity),
      anchor: elementAnchorInHost(win, el),
      contextLabel: identity.shortLabel,
    })
  }

  function clearSelection() {
    selected = null
    hideBox()
    if (hovered && hovered.isConnected) placeBox(hovered, false)
  }

  function selectParent() {
    const parent = selected?.parentElement
    if (!parent || parent === doc.documentElement) return
    select(parent)
  }

  // ── Pointer ────────────────────────────────────────────────────────────
  function onPointerMove(e: PointerEvent) {
    if (disposed || selected) return
    if (e.pointerType === 'touch') return
    const el = hitTest(e.clientX, e.clientY)
    if (!el || el === hovered) return
    hovered = el
    placeBox(el, false)
  }

  /**
   * Block the page's own press handling.
   *
   * A press is what navigates a link or activates a button; without this,
   * "clicking an element to quote it" would also leave the page. Touch is
   * exempt from preventDefault — that is what scrolling is made of — but its
   * synthetic click is blocked at `touchend` instead.
   */
  function onPointerDown(e: PointerEvent) {
    if (disposed) return
    e.stopImmediatePropagation()
    if (e.pointerType !== 'touch') e.preventDefault()
  }

  function onMouseDown(e: MouseEvent) {
    if (disposed) return
    e.preventDefault()
    e.stopImmediatePropagation()
  }

  function onClick(e: MouseEvent) {
    if (disposed) return
    e.preventDefault()
    e.stopImmediatePropagation()
    const el = hitTest(e.clientX, e.clientY)
    if (el) select(el)
  }

  function onSubmit(e: Event) {
    if (disposed) return
    e.preventDefault()
    e.stopImmediatePropagation()
  }

  function onTouchStart(e: TouchEvent) {
    if (disposed) return
    const touch = e.touches[0]
    if (!touch) return
    touchStart = { x: touch.clientX, y: touch.clientY }
    touchMoved = false
  }

  function onTouchMove(e: TouchEvent) {
    if (disposed || !touchStart) return
    const touch = e.touches[0]
    if (!touch) return
    if (Math.hypot(touch.clientX - touchStart.x, touch.clientY - touchStart.y) > TOUCH_SLOP) {
      touchMoved = true
    }
  }

  function onTouchEnd(e: TouchEvent) {
    if (disposed) return
    const start = touchStart
    const moved = touchMoved
    touchStart = null
    touchMoved = false
    if (!start || moved) return
    // A tap: claim it so the page does not also receive a click.
    e.preventDefault()
    e.stopImmediatePropagation()
    const el = hitTest(start.x, start.y)
    if (el) select(el)
  }

  /** A cancelled touch (the browser took over for scrolling) is never a tap. */
  function onTouchCancel() {
    touchStart = null
    touchMoved = false
  }

  function onKeyDown(e: KeyboardEvent) {
    if (disposed || e.key !== 'Escape') return
    e.preventDefault()
    e.stopImmediatePropagation()
    callbacks.onExit()
  }

  function onScroll() {
    if (disposed) return
    if (selected) {
      if (!selected.isConnected) {
        clearSelection()
        return
      }
      placeBox(selected, true)
      callbacks.onAnchor(elementAnchorInHost(win, selected))
      return
    }
    if (hovered && hovered.isConnected) placeBox(hovered, false)
  }

  function onResize() {
    if (disposed) return
    if (selected && selected.isConnected) {
      placeBox(selected, true)
      callbacks.onAnchor(elementAnchorInHost(win, selected))
    } else if (hovered && hovered.isConnected) {
      placeBox(hovered, false)
    }
  }

  doc.addEventListener('pointermove', onPointerMove as EventListener, true)
  doc.addEventListener('pointerdown', onPointerDown as EventListener, true)
  doc.addEventListener('mousedown', onMouseDown as EventListener, true)
  doc.addEventListener('click', onClick as EventListener, true)
  doc.addEventListener('submit', onSubmit as EventListener, true)
  doc.addEventListener('touchstart', onTouchStart as EventListener, { capture: true, passive: true })
  doc.addEventListener('touchmove', onTouchMove as EventListener, { capture: true, passive: true })
  doc.addEventListener('touchend', onTouchEnd as EventListener, { capture: true, passive: false })
  doc.addEventListener('touchcancel', onTouchCancel as EventListener, { capture: true, passive: true })
  doc.addEventListener('keydown', onKeyDown as EventListener, true)
  // Capture: the document itself rarely scrolls; an inner container usually does.
  doc.addEventListener('scroll', onScroll, true)
  win.addEventListener('resize', onResize)

  return {
    selectParent,
    clearSelection,
    refreshAnchor() {
      if (!selected || !selected.isConnected) return
      callbacks.onAnchor(elementAnchorInHost(win, selected))
    },
    dispose() {
      if (disposed) return
      disposed = true
      doc.removeEventListener('pointermove', onPointerMove as EventListener, true)
      doc.removeEventListener('pointerdown', onPointerDown as EventListener, true)
      doc.removeEventListener('mousedown', onMouseDown as EventListener, true)
      doc.removeEventListener('click', onClick as EventListener, true)
      doc.removeEventListener('submit', onSubmit as EventListener, true)
      doc.removeEventListener('touchstart', onTouchStart as EventListener, true)
      doc.removeEventListener('touchmove', onTouchMove as EventListener, true)
      doc.removeEventListener('touchend', onTouchEnd as EventListener, true)
      doc.removeEventListener('touchcancel', onTouchCancel as EventListener, true)
      doc.removeEventListener('keydown', onKeyDown as EventListener, true)
      doc.removeEventListener('scroll', onScroll, true)
      win.removeEventListener('resize', onResize)
      box.remove()
      label.remove()
      style.remove()
      selected = null
      hovered = null
    },
  }
}
