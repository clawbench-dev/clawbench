import { hasInjectionContext, inject, provide, type InjectionKey, type Ref } from 'vue'

/**
 * Overlay scope.
 *
 * A scoped overlay renders inside the element that owns the page (a TabPanel
 * root, or the right-hand chat column) instead of <body>. Because the owning
 * element is positioned and clips its children, the mask/card are bounded by
 * that pane automatically — no rect measurement, no resize listener.
 *
 * Provide/inject follows the component tree, not the DOM, so overlays nested
 * inside a teleported drawer keep the same scope.
 */
export interface OverlayScope {
  /** Element that local overlays should be mounted into and bounded by. */
  target: Readonly<Ref<HTMLElement | null>>
}

export const OVERLAY_SCOPE_KEY: InjectionKey<OverlayScope> = Symbol('overlayScope')

export function provideOverlayScope(target: Ref<HTMLElement | null>): OverlayScope {
  const scope: OverlayScope = { target }
  provide(OVERLAY_SCOPE_KEY, scope)
  return scope
}

export function useOverlayScope(): OverlayScope | null {
  return inject(OVERLAY_SCOPE_KEY, null)
}

/**
 * Snapshot the nearest overlay scope for a caller that opens a root-level
 * singleton dialog later (useDialog). Returns:
 *   - `undefined`: called outside a component setup (caller should fall back
 *     to the last-interaction scope);
 *   - `null`: inside a component that has no overlay scope (explicitly global);
 *   - a getter: the target element of the nearest scope (resolved at open time,
 *     because the panel ref may be assigned after setup).
 */
export function captureOverlayScope(): (() => HTMLElement | null) | null | undefined {
  // hasInjectionContext() is false in event handlers / module-level calls, where
  // inject() would warn and return undefined anyway.
  if (!hasInjectionContext()) return undefined
  const scope = inject(OVERLAY_SCOPE_KEY, null)
  if (!scope) return null
  return () => scope.target.value
}

/** Target is attached to the document (a hidden panel still counts: overlays
 *  mounted inside it should hide with the panel, not jump back to <body>). */
export function isOverlayScopeAttached(el: HTMLElement | null | undefined): el is HTMLElement {
  return !!el && el.isConnected
}

/** Connected and not hidden by v-show — used for remembered interaction scope,
 *  so a panel that has been switched away is not picked up again. */
export function isOverlayScopeVisible(el: HTMLElement | null | undefined): el is HTMLElement {
  if (!isOverlayScopeAttached(el)) return false
  let cur: HTMLElement | null = el
  while (cur) {
    if (cur.style.display === 'none') return false
    cur = cur.parentElement
  }
  return true
}

/** Nearest `[data-overlay-scope]` ancestor of a trigger element. */
export function overlayScopeTargetOf(el: Element | null | undefined): HTMLElement | null {
  const found = el?.closest?.<HTMLElement>('[data-overlay-scope]') ?? null
  return isOverlayScopeAttached(found) ? found : null
}

/** Scope element of a visible tab panel (used by async dialogs that know their
 *  owning tab id, e.g. file-refresh confirmations). Returns null when the panel
 *  is hidden or absent so the dialog falls back to a visible global overlay. */
export function overlayScopeTargetForTab(tabId: string): HTMLElement | null {
  if (typeof document === 'undefined') return null
  for (const el of document.querySelectorAll<HTMLElement>('[data-overlay-scope]')) {
    if (el.dataset.tabId === tabId && isOverlayScopeVisible(el)) return el
  }
  return null
}

// ── Last interaction scope ─────────────────────────────────────
//
// Root-level singleton overlays (useDialog outside setup, upload conflict,
// session picker, translate sheet) are opened from handlers that have no
// component instance. Track the last interaction that happened inside a scope;
// clicking the app header or a global overlay clears it back to global.

let lastInteractionScope: HTMLElement | null = null
let trackerInstalled = false

const GLOBAL_TARGET_SELECTOR = [
  // The quote bar is teleported to <body> and floats above every pane. A
  // picker / sheet opened from it (its "发送到" row, its long-press commit)
  // must mount at the body level too, or it is scoped into whichever panel
  // the selection was made in — a stacking context underneath the bar — and
  // paints behind the bar instead of over it.
  '.quote-question-bar',
  '[data-overlay-global]',
  '.header',
  '.welcome-overlay',
  '.up-overlay',
  '.ug-overlay',
  '.connection-overlay',
  '.lightbox',
  '.block-landscape',
  '.single-tab-block',
  '.install-overlay',
  '.dlg-overlay',
  '.modal-overlay',
  '.bs-overlay',
].join(',')

function updateInteractionScope(target: EventTarget | null): void {
  const el = target instanceof Element ? target : null
  if (!el) return
  const scopeEl = el.closest<HTMLElement>('[data-overlay-scope]')
  if (scopeEl) {
    if (isOverlayScopeVisible(scopeEl)) lastInteractionScope = scopeEl
    return
  }
  // Teleported menus/popovers opened from a panel are NOT marked global and
  // deliberately keep the previous scope. Only real global surfaces clear it.
  if (el.closest(GLOBAL_TARGET_SELECTOR)) lastInteractionScope = null
}

export function installOverlayScopeTracker(): void {
  if (trackerInstalled || typeof document === 'undefined') return
  trackerInstalled = true
  document.addEventListener('pointerdown', (e) => updateInteractionScope(e.target), true)
  document.addEventListener('focusin', (e) => updateInteractionScope(e.target), true)
}

export function getLastOverlayScopeTarget(): HTMLElement | null {
  return isOverlayScopeVisible(lastInteractionScope) ? lastInteractionScope : null
}

/** @internal Reset tracker state — for tests only. */
export function _resetOverlayScopeTrackerForTest(): void {
  lastInteractionScope = null
}
