import type { CardCapabilities } from './cardCapabilities'

/**
 * Loads one card module by URL.
 *
 * A card module is plain browser JavaScript served from its app directory:
 *
 *   export function mount(el, ctx) { … return () => { … } }
 *
 * The module runs in the page, not in a sandbox. That is a deliberate trust
 * decision: card apps are written and installed by the user, like a plugin.
 * The model's payload is still untrusted and must be treated as data.
 */
export interface CardModule {
  mount: (el: HTMLElement, ctx: CardContext) => void | (() => void)
}

export interface CardContext {
  /** The app that declared this card. */
  app: string
  /** "hosted" or "frontend"; decides which host transport works. */
  kind: string
  data: Record<string, unknown>
  card: {
    action: string
    title: string
    brief: string
    details: Record<string, unknown>
  }
  theme: 'dark' | 'light'
  locale: string
  uiScale: number
  /**
   * Platform capabilities in one place, using the same names as the manifest
   * (`ctx.capabilities.readFile(...)`). Only the ones the app declared work;
   * the rest throw with the same wording the backend uses.
   */
  capabilities: CardCapabilities
  /** Older, lower-level bridge. Kept for existing card modules. */
  host: {
    readCard: () => Promise<unknown>
    /** Call the hosted app's own backend through the platform proxy. */
    request: (method: string, path: string, body?: unknown) => Promise<unknown>
    /** Call a declared platform capability (frontend apps only). */
    invoke: (capability: string, payload?: unknown) => Promise<unknown>
    open: (target: { tab?: string; id?: string | number; app?: string }) => void
    isVisible: () => boolean
    onVisible: (fn: (visible: boolean) => void) => () => void
    /** Record a user action on this card (currently "dismiss"). */
    act: (verb: string, payload?: Record<string, unknown>) => Promise<void>
    /**
     * Tell the platform this card just changed the app's data, so the app's own
     * left-dock page refetches. Call it after a successful mutation; the data
     * itself lives in the app's backend, the platform only relays "changed".
     */
    dataChanged: () => void
    /**
     * Subscribe to "the app's data may have changed" (an AI turn finished, or
     * the app's left-dock page changed something). Refetch and re-render.
     * Returns an unsubscribe function.
     */
    onDataChange: (fn: () => void) => () => void
    /** Observe theme changes; called immediately with the current theme. */
    onTheme: (fn: (theme: 'dark' | 'light') => void) => () => void
  }
}

const cache = new Map<string, Promise<CardModule>>()

export function loadCardModule(url: string): Promise<CardModule> {
  let pending = cache.get(url)
  if (!pending) {
    pending = import(/* @vite-ignore */ url) as Promise<CardModule>
    cache.set(url, pending)
    // A failed load is not cached: the app may be fixed without a reload.
    pending.catch(() => cache.delete(url))
  }
  return pending
}

/** Test helper: drop loaded modules so each case starts clean. */
export function resetCardModuleCacheForTest(): void {
  cache.clear()
}
