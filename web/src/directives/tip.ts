/**
 * v-tip — the one tooltip in the app.
 *
 * Replaces the browser's native `title` tooltip, which waits ~1s, draws in the
 * OS's own style, and never renders at all in Android WebView (there is no
 * hover). One chip, one look, one set of gestures:
 *
 *   - pointer hover, after HOVER_DELAY_MS (immediate would flash on every pass)
 *   - keyboard focus, immediately (Tab is already deliberate)
 *   - touch: LONG_PRESS_MS hold, and the touchend is default-prevented so
 *     releasing after a hold does NOT also click the button underneath
 *   - touch with `tap: true` (v-tip="{ text, tap: true }"): a plain tap reveals
 *     the chip immediately and keeps it up until the next tap elsewhere — for
 *     the little "?" help icons, which have no other gesture of their own
 *
 * Placement is preferred, not fixed: the chip flips to the opposite side when
 * the preferred one has no room, and clamps to the viewport on its cross axis
 * (see utils/tooltipPosition.ts). The arrow keeps pointing at the anchor.
 *
 * Three ways to give it the text:
 *
 *   v-tip                       use the element's own `title` attribute
 *   v-tip="text"                explicit text (the element's `title` is suppressed)
 *   v-tip:bottom="text"         the directive ARG is the preferred placement
 *   v-tip="{ text, placement, delay }"   object form
 *
 * On a CONTAINER it delegates: every descendant carrying a `title` gets the
 * chip, which is how an ActionBar's whole row of icon buttons is converted
 * with one attribute and no per-button edit. The `title` attribute itself is
 * never removed from the DOM for good — it is parked in `data-tip-title` only
 * while its chip is on screen, and restored on the way out, so every existing
 * `[title="…"]` selector, the ActionBar's "more" menu and screen readers keep
 * working exactly as before.
 *
 * Usage: <button v-tip="longExplanation" :title="shortLabel">
 */

import type { DirectiveBinding } from 'vue'
import { computeTipBox, type TipPlacement } from '@/utils/tooltipPosition'
import { designToCss } from '@/utils/uiScale'

const HOVER_DELAY_MS = 300
const LONG_PRESS_MS = 450
const MOVE_THRESHOLD_PX = 10
/** Gap between the anchor and the chip, in design px. */
const GAP_DP = 8
/** Keep this far from the viewport edge, in design px. */
const EDGE_DP = 6
/** The arrow is a rotated square; its centre must stay this far inside the chip. */
const ARROW_INSET_DP = 8
const VISIBLE_CLASS = 'is-visible'
const HOLD_ATTR = 'data-tip-title'

export interface TipValue {
  text?: string
  placement?: TipPlacement
  delay?: number
  /** Touch: reveal on a plain tap (not only on a long press). */
  tap?: boolean
}

interface TipState {
  /** Explicit text from the binding; null means "read the anchor's own title". */
  explicitText: string | null
  placement: TipPlacement
  delay: number
  hoverTimer: number | null
  pressTimer: number | null
  /** A long press was recognised: the next click must not reach the element. */
  pressed: boolean
  /** Touch: a plain tap reveals the chip (see `tap` in TipValue). */
  tap: boolean
  /** What this touch started, in tap mode: 'show' / 'hide' / null. */
  tapped: 'show' | 'hide' | null
  startX: number
  startY: number
  /** The element the chip currently describes (null while hidden). */
  anchor: HTMLElement | null
  /** True while the chip on screen belongs to this element. */
  showing: boolean
}

// One chip for the whole page. Rendering one per element would put hundreds of
// hidden nodes in the DOM and still need the same teleport to <body> (an
// ancestor with `overflow: hidden` would otherwise clip it).
let chipEl: HTMLDivElement | null = null
let textEl: HTMLSpanElement | null = null
let arrowEl: HTMLSpanElement | null = null
/** The element the on-screen chip describes. */
let activeAnchor: HTMLElement | null = null
let activePlacement: TipPlacement = 'top'
let watchedViewport = false

function chip(): HTMLDivElement {
  if (chipEl && chipEl.isConnected) return chipEl
  chipEl = document.createElement('div')
  chipEl.className = 'tip-chip'
  chipEl.setAttribute('role', 'tooltip')
  arrowEl = document.createElement('span')
  arrowEl.className = 'tip-chip-arrow'
  arrowEl.setAttribute('aria-hidden', 'true')
  textEl = document.createElement('span')
  textEl.className = 'tip-chip-text'
  chipEl.append(textEl, arrowEl)
  document.body.appendChild(chipEl)
  if (!watchedViewport) {
    watchedViewport = true
    // The chip is positioned from a rect measured once. Any scroll or resize
    // invalidates it, so re-place rather than leave it pointing at where the
    // anchor used to be; a hidden anchor drops the chip entirely.
    window.addEventListener('scroll', reposition, true)
    window.addEventListener('resize', reposition)
  }
  return chipEl
}

/** One design pixel in CSS px (the root font is 15px * UI scale). */
function dp(): number {
  const one = designToCss(1)
  return Number.isFinite(one) && one > 0 ? one : 1
}

/** Park the anchor's own title while our chip is up, so the OS tooltip never joins it. */
function takeTitle(el: HTMLElement): void {
  const t = el.getAttribute('title')
  if (t === null) return
  el.setAttribute(HOLD_ATTR, t)
  el.removeAttribute('title')
}

/** Put it back — unless something re-wrote `title` while we held it (Vue patch). */
function restoreTitle(el: HTMLElement): void {
  const held = el.getAttribute(HOLD_ATTR)
  if (held === null) return
  el.removeAttribute(HOLD_ATTR)
  if (!el.hasAttribute('title')) el.setAttribute('title', held)
}

/**
 * Move the chip into position for `anchor`.
 *
 * The chip is measured at its resting spot: `visibility: hidden` still lays it
 * out, so `offsetWidth` is the real wrapped size before it is shown.
 */
function place(anchor: HTMLElement, preferred: TipPlacement): void {
  const tip = chip()
  const rect = anchor.getBoundingClientRect()
  const box = computeTipBox(
    rect,
    { width: tip.offsetWidth, height: tip.offsetHeight },
    preferred,
    { width: window.innerWidth, height: window.innerHeight },
    GAP_DP * dp(),
    EDGE_DP * dp(),
    ARROW_INSET_DP * dp(),
  )
  tip.dataset.place = box.placement
  tip.style.left = `${Math.round(box.left)}px`
  tip.style.top = `${Math.round(box.top)}px`
  // The arrow is a rotated square centred on its own offset, sitting on the
  // chip's inner edge — the side facing the anchor.
  const half = (8 * dp()) / 2
  if (arrowEl) {
    if (box.placement === 'top' || box.placement === 'bottom') {
      arrowEl.style.left = `${Math.round(box.arrowOffset - half)}px`
      arrowEl.style.top = ''
    } else {
      arrowEl.style.top = `${Math.round(box.arrowOffset - half)}px`
      arrowEl.style.left = ''
    }
  }
}

function show(anchor: HTMLElement, text: string, preferred: TipPlacement): void {
  if (!text) return
  const tip = chip()
  activeAnchor = anchor
  activePlacement = preferred
  if (textEl) textEl.textContent = text
  takeTitle(anchor)
  // Measured while hidden-but-laid-out (`visibility`, not `display`), so the
  // box exists before the first paint of the chip.
  place(anchor, preferred)
  tip.classList.add(VISIBLE_CLASS)
}

function hide(): void {
  if (activeAnchor) restoreTitle(activeAnchor)
  activeAnchor = null
  chipEl?.classList.remove(VISIBLE_CLASS)
}

/** Scroll/resize: follow the anchor, or drop the chip when the anchor is gone. */
function reposition(): void {
  const anchor = activeAnchor
  if (!anchor) return
  if (!anchor.isConnected) {
    hide()
    return
  }
  const rect = anchor.getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0) {
    hide()
    return
  }
  place(anchor, activePlacement)
}

function hoverCapable(): boolean {
  return typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(hover: hover)').matches
}

interface Host {
  el: HTMLElement
  text: string
}

/**
 * Which element the pointer is describing, and with what text.
 *
 * Explicit binding → the directive's own element (a leaf button).
 * Otherwise → the nearest descendant-or-self carrying a `title` inside the
 * directive's element, which is what makes a container delegate to its row.
 */
function hostFor(root: HTMLElement, target: EventTarget | null, state: TipState): Host | null {
  if (!(target instanceof Element)) return null
  if (state.explicitText !== null) {
    if (target !== root && !root.contains(target)) return null
    return { el: root, text: state.explicitText }
  }
  // `data-tip` is how one element carries two different strings: the short
  // `title` (the accessible name, the ActionBar's "more" menu row) and the
  // longer explanation the chip shows on hover.
  // `data-tip-title` is where a shown anchor's own title was parked, so the
  // same element keeps resolving while its chip is on screen.
  const found = target.closest('[title],[data-tip],[data-tip-title]') as HTMLElement | null
  if (!found) return null
  if (found !== root && !root.contains(found)) return null
  const text = found.getAttribute('data-tip')
    ?? found.getAttribute('title')
    ?? found.getAttribute(HOLD_ATTR)
    ?? ''
  return text.trim() ? { el: found, text } : null
}

function readBinding(binding: DirectiveBinding<TipValue | string>): {
  text: string | null
  placement: TipPlacement
  delay: number
  tap: boolean
} {
  const arg = binding.arg as TipPlacement | undefined
  const placement: TipPlacement =
    arg === 'top' || arg === 'bottom' || arg === 'left' || arg === 'right' ? arg : 'top'
  const value = binding.value
  if (typeof value === 'string') {
    return { text: value, placement, delay: HOVER_DELAY_MS, tap: false }
  }
  if (value && typeof value === 'object') {
    return {
      text: typeof value.text === 'string' ? value.text : null,
      placement: value.placement ?? placement,
      delay: value.delay ?? HOVER_DELAY_MS,
      tap: value.tap === true,
    }
  }
  // No value at all: read the element's own `title`.
  return { text: null, placement, delay: HOVER_DELAY_MS, tap: false }
}

function mounted(el: HTMLElement, binding: DirectiveBinding<TipValue | string>): void {
  const parsed = readBinding(binding)
  const state: TipState = {
    explicitText: parsed.text,
    placement: parsed.placement,
    delay: parsed.delay,
    hoverTimer: null,
    pressTimer: null,
    pressed: false,
    tap: parsed.tap,
    tapped: null,
    startX: 0,
    startY: 0,
    anchor: null,
    showing: false,
  }

  function clearHover() {
    if (state.hoverTimer !== null) {
      clearTimeout(state.hoverTimer)
      state.hoverTimer = null
    }
  }

  function clearPress() {
    if (state.pressTimer !== null) {
      clearTimeout(state.pressTimer)
      state.pressTimer = null
    }
  }

  function reveal(host: Host) {
    state.anchor = host.el
    state.showing = true
    show(host.el, host.text, state.placement)
  }

  function dismiss() {
    state.anchor = null
    state.showing = false
    hide()
  }

  function onOver(e: MouseEvent) {
    const host = hostFor(el, e.target, state)
    if (!host) {
      clearHover()
      if (state.showing) dismiss()
      return
    }
    // Moving between children of the same anchor must not restart the clock.
    if (host.el === state.anchor && (state.hoverTimer !== null || state.showing)) return
    clearHover()
    if (state.showing) dismiss()
    state.anchor = host.el
    state.hoverTimer = window.setTimeout(() => {
      state.hoverTimer = null
      reveal(host)
    }, state.delay)
  }

  function onOut(e: MouseEvent) {
    const related = e.relatedTarget as Node | null
    if (related && state.anchor && state.anchor.contains(related)) return
    clearHover()
    if (state.showing || state.anchor) dismiss()
  }

  function onFocusIn(e: FocusEvent) {
    // Touch taps focus the element too; only a real pointer gets an instant chip.
    if (!hoverCapable()) return
    const host = hostFor(el, e.target, state)
    if (!host) return
    clearHover()
    reveal(host)
  }

  function onFocusOut() {
    clearHover()
    if (state.showing || state.anchor) dismiss()
  }

  function onClick() {
    clearHover()
    if (state.showing || state.anchor) dismiss()
  }

  function onTouchStart(e: TouchEvent) {
    state.pressed = false
    const touch = e.touches[0]
    if (!touch) return
    state.startX = touch.clientX
    state.startY = touch.clientY
    const host = hostFor(el, e.target, state)
    clearPress()
    if (!host) return
    if (state.tap) {
      // 点一下（不是长按）就弹；再点一下收起。问号这类元素没有别的手势，
      // 手机上长按 450ms 是没人会想到的。
      state.pressed = true
      if (state.showing && state.anchor === host.el) {
        state.tapped = 'hide'
      } else {
        reveal(host)
        state.tapped = 'show'
      }
      return
    }
    state.pressTimer = window.setTimeout(() => {
      state.pressTimer = null
      state.pressed = true
      reveal(host)
    }, LONG_PRESS_MS)
  }

  function onTouchMove(e: TouchEvent) {
    const touch = e.touches[0]
    if (!touch) return
    const moved =
      Math.abs(touch.clientX - state.startX) > MOVE_THRESHOLD_PX
      || Math.abs(touch.clientY - state.startY) > MOVE_THRESHOLD_PX
    if (state.tap) {
      // 点着屏幕滑动 = 在滚页面，不是点问号。
      if (moved && state.tapped) {
        state.tapped = null
        state.pressed = false
        if (state.showing || state.anchor) dismiss()
      }
      return
    }
    if (state.pressTimer === null) return
    if (moved) {
      clearPress()
      if (state.showing || state.anchor) dismiss()
    }
  }

  function onTouchEnd(e: TouchEvent) {
    if (state.tap) {
      const action = state.tapped
      state.tapped = null
      state.pressed = false
      clearPress()
      if (action) {
        // Swallow the synthetic click so a tap that reveals the chip does not
        // also count as a click (which would dismiss it again).
        e.preventDefault()
        if (action === 'hide') dismiss()
      }
      return
    }
    const held = state.pressTimer === null && state.pressed
    clearPress()
    if (held) {
      // Swallow the synthetic click the release would otherwise produce: a
      // gesture that exists to reveal a name must not also press the button.
      e.preventDefault()
      dismiss()
    }
    state.pressed = false
  }

  function onTouchCancel() {
    clearPress()
    state.pressed = false
    state.tapped = null
    if (state.showing || state.anchor) dismiss()
  }

  /** Tap mode: a tap anywhere outside this element hides the chip. */
  function onDocTouchStart(e: TouchEvent) {
    if (!state.tap || !state.showing) return
    const target = e.target
    if (target instanceof Node && (target === el || el.contains(target))) return
    dismiss()
  }

  function onContextMenu(e: Event) {
    // Android/iOS synthesise a contextmenu ~500ms into a hold; the chip is the
    // only thing this gesture should produce.
    if (state.pressed) e.preventDefault()
  }

  el.addEventListener('mouseover', onOver)
  el.addEventListener('mouseout', onOut)
  el.addEventListener('focusin', onFocusIn)
  el.addEventListener('focusout', onFocusOut)
  el.addEventListener('click', onClick)
  el.addEventListener('touchstart', onTouchStart, { passive: true })
  el.addEventListener('touchmove', onTouchMove, { passive: true })
  el.addEventListener('touchend', onTouchEnd, { passive: false })
  el.addEventListener('touchcancel', onTouchCancel, { passive: true })
  el.addEventListener('contextmenu', onContextMenu, { passive: false })
  if (state.tap) document.addEventListener('touchstart', onDocTouchStart, { passive: true, capture: true })

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  ;(el as any)._tipState = state
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  ;(el as any)._tipCleanup = () => {
    clearHover()
    clearPress()
    el.removeEventListener('mouseover', onOver)
    el.removeEventListener('mouseout', onOut)
    el.removeEventListener('focusin', onFocusIn)
    el.removeEventListener('focusout', onFocusOut)
    el.removeEventListener('click', onClick)
    el.removeEventListener('touchstart', onTouchStart)
    el.removeEventListener('touchmove', onTouchMove)
    el.removeEventListener('touchend', onTouchEnd)
    el.removeEventListener('touchcancel', onTouchCancel)
    el.removeEventListener('contextmenu', onContextMenu)
    if (state.tap) document.removeEventListener('touchstart', onDocTouchStart, { capture: true })
    if (state.showing || state.anchor) dismiss()
  }
}

function updated(el: HTMLElement, binding: DirectiveBinding<TipValue | string>): void {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const state = (el as any)._tipState as TipState | undefined
  if (!state) return
  const parsed = readBinding(binding)
  state.explicitText = parsed.text
  state.placement = parsed.placement
  state.delay = parsed.delay
  state.tap = parsed.tap
  // A chip that is already on screen has to follow a language switch / a
  // toggle that changes its own wording, not wait for the next hover.
  if (state.showing && state.anchor === el && state.explicitText !== null) {
    if (textEl) textEl.textContent = state.explicitText
    place(el, state.placement)
  }
}

function unmounted(el: HTMLElement): void {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  ;(el as any)._tipCleanup?.()
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  delete (el as any)._tipCleanup
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  delete (el as any)._tipState
}

export const TipDirective = { mounted, updated, unmounted }
