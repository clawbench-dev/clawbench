import { computed, nextTick, ref, type Ref } from 'vue'
import { designToCss } from '@/utils/uiScale'
import { toFixedCSS, getZoomedViewport } from '@/utils/viewportCoords'
import {
  clampCardPosition,
  getAppHeaderBottom,
  type CardPlacementResult,
} from '@/utils/codeLinkPreview'

/**
 * Drag / resize / clamp mechanics for an anchored floating card.
 *
 * Extracted from CodeLinkPreview.vue so the commit-detail card can be the SAME
 * card rather than a look-alike: the box was shared (assets/anchored-card.css),
 * but the behaviour was not, and "you can drag the file preview but not the
 * commit card" is exactly the kind of difference a user reads as a bug.
 *
 * Everything here is viewport-pixel space, matching `getBoundingClientRect()`
 * and `position: fixed`. Nothing in here knows what the card contains.
 *
 * What the host supplies:
 *   - `cardRef`            the floating element (the drawer/sheet shape does not use this)
 *   - `enabled`            false for shapes that are not draggable (docked pane, drawer)
 *   - `placement`          the anchored position, from the shared placement function
 *   - `updatePlacement`    how to (re)compute it — the host owns the anchor lookup
 *   - `pin`                called when a drag/resize starts (the card should stay put)
 *   - `onDragStart`        host cleanup (hide tooltips, …)
 *   - `growsToAvailableHeight`  media/HTML cards may fill the placement box
 */
export interface UseAnchoredCardOptions {
  cardRef: Ref<HTMLElement | null>
  enabled?: () => boolean
  placement: Ref<CardPlacementResult | null>
  updatePlacement: (anchor: HTMLElement, width: number, height: number) => void
  pin?: () => void
  onDragStart?: () => void
  growsToAvailableHeight?: () => boolean
}

/** Smallest card the user can resize down to, in DESIGN px. */
const MIN_CARD_WIDTH = 320
const MIN_CARD_HEIGHT = 160

/** Edge margin used by the drag bounds and the size clamp. */
const EDGE_MARGIN = 12

/** Double-click / double-tap window on the grip, matching the platform feel. */
const GRIP_DOUBLE_TAP_MS = 350

export function useAnchoredCard(options: UseAnchoredCardOptions) {
  const { cardRef, placement } = options
  const isEnabled = () => options.enabled?.() !== false

  // ── Dragging (viewport pixels) ───────────────────────────────────────────
  const dragX = ref<number | null>(null)
  const dragY = ref<number | null>(null)
  const isDraggingCard = ref(false)
  let isDragging = false
  let isDragMoved = false
  let cachedCardWidth = 0
  let cachedCardHeight = 0
  let dragTarget: HTMLElement | null = null
  let dragPointerId: number | null = null
  let startPointerX = 0
  let startPointerY = 0
  let startCardX = 0
  let startCardY = 0
  let dragEffectiveMaxY = 0
  let dragEffectiveMinY = 0
  let dragEffectiveMaxX = 0
  let dragEffectiveMinX = 0
  let dragRafId: number | null = null
  let pendingPointerX = 0
  let pendingPointerY = 0

  // ── User resize (bottom-right grip) ─────────────────────────────────────
  // Both axes are stored in viewport pixels and converted through toFixedCSS on
  // the way into CSS, so the size survives a UI-scale change like every other
  // inline coordinate. `null` means "not user-sized yet" — the card keeps its
  // content-driven size and the stylesheet caps apply.
  const cardW = ref<number | null>(null)
  const cardH = ref<number | null>(null)
  const isResizingCard = ref(false)

  /**
   * Floor for a resized card, in DESIGN px.
   *
   * Design px, not viewport px: the card's own header/rows are sized through
   * `--dp`, so they grow with the UI scale while the viewport does not. Compared
   * raw against `vp.width` (CSS px), a 200% user could drag the card down to
   * 320 CSS px = 160 design px and the title row would collide with the tool row.
   */
  const minCardWidth = () => designToCss(MIN_CARD_WIDTH)
  const minCardHeight = () => designToCss(MIN_CARD_HEIGHT)

  let resizeStartWidth = 0
  let resizeStartHeight = 0
  let resizeStartPointerX = 0
  let resizeStartPointerY = 0
  let resizePointerId: number | null = null
  let resizeTarget: HTMLElement | null = null
  let resizeRafId: number | null = null
  let pendingResizeX = 0
  let pendingResizeY = 0
  /** Timestamp of the previous grip pointerdown, for the double-click reset. */
  let lastGripDownAt = 0
  /** Whether the previous grip gesture actually resized (a tap must not reset). */
  let lastGripMoved = false

  const viewport = () => (typeof window !== 'undefined' ? getZoomedViewport() : { width: 1024, height: 768 })
  const topSafe = () => (typeof window !== 'undefined' ? getAppHeaderBottom() : 40) + EDGE_MARGIN

  /** True once the user has chosen a size on either axis. */
  const isUserSized = computed(() => cardW.value !== null || cardH.value !== null)

  // ── Placement sync ──────────────────────────────────────────────────────
  const syncPlacementWithCard = (force = false) => {
    if (!isEnabled()) return
    if (!cardRef.value || dragX.value !== null || dragY.value !== null) return
    const cardRect = cardRef.value.getBoundingClientRect()
    if (cardRect.width <= 0 || cardRect.height <= 0) return

    // A pinned card that already has a placement keeps its spot, so it does not
    // jump on document scroll. Exceptions: forced (content just measured) or
    // the card now pokes out of the viewport.
    if (!force && placement.value) {
      const vp = viewport()
      const overflowing = cardRect.bottom > vp.height - EDGE_MARGIN
        || cardRect.right > vp.width - EDGE_MARGIN
      if (!overflowing) return
    }

    const anchor = placementAnchor()
    if (!anchor) return
    options.updatePlacement(anchor, cardRect.width, cardRect.height)
  }

  /** The anchor element, resolved by the host through `updatePlacement`'s owner. */
  let anchorProvider: (() => HTMLElement | null | undefined) | null = null
  function placementAnchor(): HTMLElement | null {
    return anchorProvider?.() ?? null
  }
  /** @internal — set by `bindAnchor` so `syncPlacementWithCard` can measure. */
  function bindAnchor(provider: () => HTMLElement | null | undefined) {
    anchorProvider = provider
  }

  /** Re-derive the size/position after the viewport changed (resize, rotation). */
  const clampCurrentPosition = () => {
    if (!isEnabled()) return
    if (!cardRef.value) return

    // Clamp the SIZE first so the position clamp below measures the box the card
    // will actually have.
    if (cardW.value !== null || cardH.value !== null) {
      const vp = viewport()
      const left = dragX.value ?? EDGE_MARGIN
      const top = dragY.value ?? topSafe()
      if (cardW.value !== null) {
        cardW.value = Math.round(Math.min(cardW.value, Math.max(minCardWidth(), vp.width - left - EDGE_MARGIN)))
      }
      if (cardH.value !== null) {
        cardH.value = Math.round(Math.min(cardH.value, Math.max(minCardHeight(), vp.height - top - EDGE_MARGIN)))
      }
    }

    const cardRect = cardRef.value.getBoundingClientRect()
    if (dragX.value !== null && dragY.value !== null) {
      const clamped = clampCardPosition(dragX.value, dragY.value, cardRect.width, cardRect.height)
      dragX.value = clamped.viewportX
      dragY.value = clamped.viewportY
    } else {
      syncPlacementWithCard()
    }
  }

  /** Reset a user-sized card back to its content-driven size (grip dblclick). */
  const resetCardSize = () => {
    cardW.value = null
    cardH.value = null
    nextTick(() => {
      // Placement was computed against the old box; re-derive it so the card
      // does not stay clamped to a size it no longer has.
      syncPlacementWithCard(true)
    })
  }

  /** Back to the anchored position and content size (card closed / retargeted). */
  const resetCard = () => {
    dragX.value = null
    dragY.value = null
    cardW.value = null
    cardH.value = null
    stopDragging()
    stopResizing()
  }

  // ── Resize handlers ─────────────────────────────────────────────────────
  const updateResizeSize = () => {
    resizeRafId = null
    if (!isResizingCard.value) return

    const vp = viewport()
    const left = dragX.value ?? EDGE_MARGIN
    const top = dragY.value ?? topSafe()
    // Never grow past the viewport from the card's own origin: the card is
    // anchored top-left, so the room it has is what is left to its right/bottom.
    const maxW = Math.max(minCardWidth(), vp.width - left - EDGE_MARGIN)
    const maxH = Math.max(minCardHeight(), vp.height - top - EDGE_MARGIN)

    const nextW = resizeStartWidth + (pendingResizeX - resizeStartPointerX)
    const nextH = resizeStartHeight + (pendingResizeY - resizeStartPointerY)
    cardW.value = Math.round(Math.min(Math.max(nextW, minCardWidth()), maxW))
    cardH.value = Math.round(Math.min(Math.max(nextH, minCardHeight()), maxH))
  }

  const onResizePointerDown = (e: PointerEvent) => {
    if (!isEnabled()) return
    if (e.button !== 0 && e.button !== undefined) return
    if (!cardRef.value) return
    // The grip sits inside the card, whose outside-click handler would otherwise
    // close it on pointerdown. Stop the propagation and the text selection a
    // pointer drag would otherwise start.
    e.preventDefault()
    e.stopPropagation()

    // Double-click (or double-tap on a coarse pointer) resets the box. Handled
    // here rather than with @dblclick because a touch device never fires it: the
    // first tap of the pair goes through this same pointerdown path.
    const now = Date.now()
    if (now - lastGripDownAt < GRIP_DOUBLE_TAP_MS && !lastGripMoved) {
      lastGripDownAt = 0
      lastGripMoved = false
      resetCardSize()
      return
    }
    lastGripDownAt = now
    lastGripMoved = false

    options.onDragStart?.()
    // Resizing implies the user wants this card to stay put.
    options.pin?.()

    const rect = cardRef.value.getBoundingClientRect()
    resizeStartWidth = rect.width
    resizeStartHeight = rect.height
    resizeStartPointerX = e.clientX
    resizeStartPointerY = e.clientY
    pendingResizeX = e.clientX
    pendingResizeY = e.clientY
    // Anchor the card where it currently sits so the pinned size has a fixed
    // origin; a still-anchored card would otherwise re-place itself mid-drag.
    if (dragX.value === null) dragX.value = rect.left
    if (dragY.value === null) dragY.value = rect.top

    isResizingCard.value = true
    resizeTarget = e.currentTarget as HTMLElement
    resizePointerId = e.pointerId
    try {
      resizeTarget?.setPointerCapture?.(e.pointerId)
    } catch {
      // ignore
    }

    resizeTarget?.addEventListener('pointerup', onResizePointerUp, { once: true })
    resizeTarget?.addEventListener('pointercancel', onResizePointerUp, { once: true })
    window.addEventListener('pointermove', onResizePointerMove)
    window.addEventListener('pointerup', onResizePointerUp, { once: true })
    window.addEventListener('pointercancel', onResizePointerUp, { once: true })

    document.body.classList.add('code-preview-resizing')
  }

  const onResizePointerMove = (e: PointerEvent) => {
    if (!isResizingCard.value) return
    // A gesture that moves is a resize, never the first half of a double-tap.
    if (Math.abs(e.clientX - resizeStartPointerX) > 2 || Math.abs(e.clientY - resizeStartPointerY) > 2) {
      lastGripMoved = true
    }
    pendingResizeX = e.clientX
    pendingResizeY = e.clientY
    if (resizeRafId === null) {
      resizeRafId = requestAnimationFrame(updateResizeSize)
    }
  }

  const stopResizing = (e?: PointerEvent) => {
    if (!isResizingCard.value) return
    isResizingCard.value = false
    document.body.classList.remove('code-preview-resizing')
    window.removeEventListener('pointermove', onResizePointerMove)
    if (resizeRafId !== null) {
      cancelAnimationFrame(resizeRafId)
      resizeRafId = null
    }

    const target = (e?.currentTarget as HTMLElement) || resizeTarget
    const pointerId = e?.pointerId ?? resizePointerId
    if (target && pointerId !== null) {
      try {
        target?.releasePointerCapture?.(pointerId)
      } catch {
        // ignore
      }
    }
    resizeTarget = null
    resizePointerId = null
  }

  const onResizePointerUp = (e: PointerEvent) => {
    stopResizing(e)
  }

  // ── Drag handlers ───────────────────────────────────────────────────────
  const updateDragPosition = () => {
    dragRafId = null
    if (!cardRef.value || !isDragging) return
    const nextX = startCardX + (pendingPointerX - startPointerX)
    const nextY = startCardY + (pendingPointerY - startPointerY)

    const vp = viewport()
    const safeTop = topSafe()
    const normalMaxY = Math.max(safeTop, vp.height - cachedCardHeight - EDGE_MARGIN)
    const normalMaxX = Math.max(EDGE_MARGIN, vp.width - cachedCardWidth - EDGE_MARGIN)

    // Monotonic convergence towards the normal bounds: no step jump on the first
    // frame when the card already sat outside the safe area.
    if (nextY <= normalMaxY) dragEffectiveMaxY = normalMaxY
    else dragEffectiveMaxY = Math.min(dragEffectiveMaxY, Math.max(normalMaxY, nextY))

    if (nextY >= safeTop) dragEffectiveMinY = safeTop
    else dragEffectiveMinY = Math.max(dragEffectiveMinY, Math.min(safeTop, nextY))

    if (nextX <= normalMaxX) dragEffectiveMaxX = normalMaxX
    else dragEffectiveMaxX = Math.min(dragEffectiveMaxX, Math.max(normalMaxX, nextX))

    if (nextX >= EDGE_MARGIN) dragEffectiveMinX = EDGE_MARGIN
    else dragEffectiveMinX = Math.max(dragEffectiveMinX, Math.min(EDGE_MARGIN, nextX))

    dragX.value = Math.min(Math.max(nextX, dragEffectiveMinX), dragEffectiveMaxX)
    dragY.value = Math.min(Math.max(nextY, dragEffectiveMinY), dragEffectiveMaxY)
  }

  const onDragPointerDown = (e: PointerEvent) => {
    if (!isEnabled()) return
    if (e.button !== 0 && e.button !== undefined) return
    if (!cardRef.value) return

    // Ignore clicks on actionable controls — a button inside the header/drag
    // handle must not start a drag.
    const targetEl = e.target as HTMLElement | null
    if (targetEl?.closest('button, input, a, .code-preview-btn')) return

    options.onDragStart?.()
    options.pin?.()

    const cardRect = cardRef.value.getBoundingClientRect()
    cachedCardWidth = cardRect.width
    cachedCardHeight = cardRect.height
    startPointerX = e.clientX
    startPointerY = e.clientY
    pendingPointerX = e.clientX
    pendingPointerY = e.clientY
    startCardX = dragX.value !== null ? dragX.value : cardRect.left
    startCardY = dragY.value !== null ? dragY.value : cardRect.top

    dragX.value = startCardX
    dragY.value = startCardY
    isDragging = true
    isDraggingCard.value = true
    isDragMoved = false

    const vp = viewport()
    const safeTop = topSafe()
    const normalMaxY = Math.max(safeTop, vp.height - cachedCardHeight - EDGE_MARGIN)
    const normalMaxX = Math.max(EDGE_MARGIN, vp.width - cachedCardWidth - EDGE_MARGIN)

    dragEffectiveMaxY = Math.max(normalMaxY, startCardY)
    dragEffectiveMinY = Math.min(safeTop, startCardY)
    dragEffectiveMaxX = Math.max(normalMaxX, startCardX)
    dragEffectiveMinX = Math.min(EDGE_MARGIN, startCardX)

    dragTarget = e.currentTarget as HTMLElement
    dragPointerId = e.pointerId
    try {
      dragTarget?.setPointerCapture?.(e.pointerId)
    } catch {
      // ignore
    }

    dragTarget?.addEventListener('pointerup', onDragPointerUp, { once: true })
    dragTarget?.addEventListener('pointercancel', onDragPointerCancel, { once: true })
    window.addEventListener('pointermove', onDragPointerMove)
    window.addEventListener('pointerup', onDragPointerUp, { once: true })
    window.addEventListener('pointercancel', onDragPointerCancel, { once: true })

    document.body.classList.add('code-preview-dragging')
  }

  const onDragPointerMove = (e: PointerEvent) => {
    if (!isDragging || !cardRef.value) return
    pendingPointerX = e.clientX
    pendingPointerY = e.clientY
    if (!isDragMoved && (Math.abs(e.clientX - startPointerX) > 5 || Math.abs(e.clientY - startPointerY) > 5)) {
      isDragMoved = true
    }
    if (dragRafId === null) dragRafId = requestAnimationFrame(updateDragPosition)
  }

  const stopDragging = (e?: PointerEvent) => {
    if (!isDragging) return
    isDragging = false
    isDraggingCard.value = false
    document.body.classList.remove('code-preview-dragging')
    window.removeEventListener('pointermove', onDragPointerMove)

    if (dragRafId !== null) {
      cancelAnimationFrame(dragRafId)
      dragRafId = null
    }

    const target = (e?.currentTarget as HTMLElement) || dragTarget
    const pointerId = e?.pointerId ?? dragPointerId
    if (target && pointerId !== null) {
      try {
        target?.releasePointerCapture?.(pointerId)
      } catch {
        // ignore
      }
    }
    dragTarget = null
    dragPointerId = null
  }

  const onDragPointerUp = (e: PointerEvent) => {
    stopDragging(e)
  }

  const onDragPointerCancel = (e: PointerEvent) => {
    stopDragging(e)
  }

  // ── Inline geometry ─────────────────────────────────────────────────────
  const maxHeightCss = (clampPx: number) =>
    options.growsToAvailableHeight?.()
      ? `${clampPx}px`
      : `min(65vh, calc(480 * var(--dp)), ${clampPx}px)`

  /**
   * The card's inline box: user size, drag position, then the anchored
   * placement, then a fixed fallback. Identical for every consumer — this is
   * what makes two cards behave the same, not just look the same.
   */
  const cardStyle = computed<Record<string, string>>(() => {
    if (!isEnabled()) return {}

    const style: Record<string, string> = {}
    const userSized = isUserSized.value
    // A user-chosen size is authoritative on the axis it was set: the
    // stylesheet caps are content-driven defaults, and an inline `height` alone
    // would still be clipped by them. Only the viewport remains as a bound.
    if (cardW.value !== null) {
      style.width = `${toFixedCSS(cardW.value)}px`
      style.maxWidth = `calc(100vw - ${EDGE_MARGIN * 2}px)`
    }
    if (cardH.value !== null) {
      style.height = `${toFixedCSS(cardH.value)}px`
      style.maxHeight = `calc(100vh - ${EDGE_MARGIN * 2}px)`
    }

    if (dragX.value !== null && dragY.value !== null) {
      style.left = `${toFixedCSS(dragX.value)}px`
      style.top = `${toFixedCSS(dragY.value)}px`
      // While dragging, freeze the height so the card translates as one rigid
      // box instead of stretching at the bottom on every frame.
      if (isDraggingCard.value && cachedCardHeight > 0) {
        style.height = `${toFixedCSS(cachedCardHeight)}px`
        style.maxHeight = `${toFixedCSS(cachedCardHeight)}px`
      } else if (!userSized) {
        const vp = viewport()
        const availableBelow = Math.max(120, vp.height - dragY.value - EDGE_MARGIN)
        const plcMaxHeight = placement.value?.maxHeight
        const dynamicMaxHeight = plcMaxHeight
          ? Math.min(availableBelow, Math.max(plcMaxHeight, availableBelow))
          : availableBelow
        style.maxHeight = maxHeightCss(toFixedCSS(dynamicMaxHeight))
      }
      return style
    }

    const plc = placement.value
    if (plc) {
      style.left = plc.cssLeft
      style.top = plc.cssTop
      if (!userSized && plc.maxHeight && plc.maxHeight > 0) {
        style.maxHeight = maxHeightCss(toFixedCSS(plc.maxHeight))
      }
      return style
    }

    style.left = '16px'
    style.top = '60px'
    return style
  })

  return {
    // state
    dragX,
    dragY,
    cardW,
    cardH,
    isDraggingCard,
    isResizingCard,
    isUserSized,
    cachedCardWidth: () => cachedCardWidth,
    // geometry
    cardStyle,
    minCardWidth,
    minCardHeight,
    // handlers
    onDragPointerDown,
    onResizePointerDown,
    resetCardSize,
    resetCard,
    syncPlacementWithCard,
    clampCurrentPosition,
    bindAnchor,
  }
}
