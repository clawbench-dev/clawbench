/**
 * Global back navigation handler for drill-down pages.
 *
 * When the user swipes from the screen edge (or presses Android back), each
 * feature can register a "can go back" check and a "go back" action.
 *
 * Handlers are dispatched by **tier**, then by registration order:
 *
 *   dialog  — modal dialogs, popup menus, the lightbox
 *   drawer  — a BottomSheet closing itself
 *   inFlow  — a panel-level overlay drawn inside the page (file search, TOC)
 *   page    — a drill-down page (settings, git history, tasks…)
 *
 * Within one tier the most recently registered handler wins. Dialogs, menus,
 * drawers and the lightbox all register when they OPEN and unregister when they
 * close, so registration order IS open order — which is also paint order. That
 * is why there is no numeric priority left anywhere: a magic number per
 * component (and the "outrank the drawer shell by 0.001" arithmetic that used
 * to live in BottomSheet) was how the stacking order drifted apart from the
 * back order in the first place.
 *
 * `rank` exists for the handful of handlers that register at MOUNT time rather
 * than on open (the file view's in-flow panels), where registration order says
 * nothing about which one is on top.
 *
 * If no feature handles back, the system back gesture proceeds normally
 * (which on Android would exit the app).
 */

import { onMounted, onBeforeUnmount } from 'vue'

/**
 * Event the platform (Android `onBackPressed`) and the web edge-swipe gesture
 * dispatch to ask the app to go back. The handler must set
 * `window.__clawbenchBackHandled` synchronously — see useAndroidBackPress.
 */
export const BACK_PRESS_EVENT = 'clawbench-back-press'

/**
 * Dispatch tiers, highest first.
 *
 * A dialog opened from inside a drawer must win the press (it paints above the
 * drawer), and an in-flow panel inside a page is only reachable once no drawer
 * absorbed the press (a drawer's scrim covers it).
 */
export type BackTier = 'dialog' | 'drawer' | 'inFlow' | 'page'

const TIER_ORDER: Record<BackTier, number> = {
    dialog: 4,
    drawer: 3,
    inFlow: 2,
    page: 1,
}

export type BackHandler = {
    /** Unique ID for the handler (e.g., 'file-overlay', 'browse', 'settings') */
    id: string
    /** Returns true if this feature can navigate back */
    canGoBack: () => boolean
    /** Perform the back navigation */
    goBack: () => void
    /** Dispatch tier — see the file header. */
    tier: BackTier
    /**
     * Tie-break inside a tier, for handlers registered at mount time rather
     * than on open. Higher wins; absent = 0.
     */
    rank?: number
}

const handlers: BackHandler[] = []

/** @internal Reset all handlers — for tests only */
export function _resetHandlers() {
    handlers.length = 0
}

/**
 * Register a back navigation handler for a feature.
 * Returns an unregister function.
 */
export function registerBackHandler(handler: BackHandler): () => void {
    handlers.push(handler)
    return () => {
        const idx = handlers.indexOf(handler)
        if (idx !== -1) handlers.splice(idx, 1)
    }
}

/**
 * Attempt to handle a back navigation event.
 * Returns true if a handler consumed the event (navigated back).
 *
 * Iterates handlers by tier (highest first), then rank, then reverse
 * registration order — the newest registration wins a tie, so an overlay that
 * was opened last is closed first.
 */
export function handleBackNavigation(minTier: BackTier = 'page'): boolean {
    const floor = TIER_ORDER[minTier]
    const sorted = handlers
        .filter(h => TIER_ORDER[h.tier] >= floor)
        .map((h, idx) => ({ h, idx }))
        .sort((a, b) => TIER_ORDER[b.h.tier] - TIER_ORDER[a.h.tier]
            || (b.h.rank ?? 0) - (a.h.rank ?? 0)
            || b.idx - a.idx)

    for (const { h } of sorted) {
        if (h.canGoBack()) {
            h.goBack()
            return true
        }
    }
    return false
}

/**
 * Check if any registered handler at or above minTier can navigate back.
 */
export function canNavigateBack(minTier: BackTier = 'page'): boolean {
    const floor = TIER_ORDER[minTier]
    return handlers.some(h => TIER_ORDER[h.tier] >= floor && h.canGoBack())
}

/** Check if any overlay-tier handler (a dialog, a drawer or an in-flow panel) can navigate back */
export function canNavigateBackOverlay(): boolean {
    return canNavigateBack('inFlow')
}

/** Attempt to handle back navigation for overlay-tier handlers */
export function handleBackNavigationOverlay(): boolean {
    return handleBackNavigation('inFlow')
}

export interface PanelBackOptions {
    /**
     * Whether this page is the one on screen. Panels are kept alive by v-show,
     * so a handler that skips this would steal a back press from the visible
     * tab (or claim one while wide-screen shows another column).
     */
    active: () => boolean
    /** Whether the page has a level to go back to. */
    canGoBack: () => boolean
    /** Perform the page's own back action (reuse its back button's). */
    goBack: () => void
    /** Tie-break inside the page tier; absent = 0. */
    rank?: number
}

/**
 * Register a drill-down page's back handler.
 *
 * `active` is folded into the predicate HERE rather than left to each caller:
 * the visibility check used to be hand-written into eight components, and
 * forgetting it is invisible until a hidden tab swallows a swipe.
 */
export function usePanelBack(id: string, options: PanelBackOptions) {
    let unregister: (() => void) | null = null

    onMounted(() => {
        unregister = registerBackHandler({
            id,
            canGoBack: () => options.active() && options.canGoBack(),
            goBack: options.goBack,
            tier: 'page',
            rank: options.rank,
        })
    })

    onBeforeUnmount(() => {
        if (unregister) {
            unregister()
            unregister = null
        }
    })
}

// --- Exit confirmation (double-back-to-exit) ---

const EXIT_CONFIRM_TIMEOUT = 2000 // ms — second back must be within this window
let lastExitRequestTime = 0

/**
 * Request exit confirmation. Returns true if this is the second request
 * within the timeout window (meaning the user wants to actually exit).
 *
 * On the first call, returns false (user should see a "swipe again to exit" tip).
 * On the second call within EXIT_CONFIRM_TIMEOUT ms, returns true.
 */
export function requestExitConfirm(): boolean {
    const now = Date.now()
    if (now - lastExitRequestTime < EXIT_CONFIRM_TIMEOUT) {
        lastExitRequestTime = 0
        return true // confirmed — proceed to exit
    }
    lastExitRequestTime = now
    return false // first press — show tip, don't exit
}

/** @internal Reset exit state — for tests only */
export function _resetExitConfirm() {
    lastExitRequestTime = 0
}
