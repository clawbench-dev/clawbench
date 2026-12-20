import type { CardCapabilities } from './cardCapabilities'

/**
 * Loads one app module by URL.
 *
 * A module is plain browser JavaScript served from its app directory:
 *
 *   export function mount(el, ctx) { … return () => { … } }
 *
 * It runs in the page, not in a sandbox. That is a deliberate trust decision:
 * app modules are written and installed by the user, like a plugin. The model's
 * payload is still untrusted and must be treated as data.
 *
 * Cards and agent welcome pages share this loader and the `mount` shape; only
 * the context differs. One cache means the same file is fetched and evaluated
 * once even when several cards or several agents point at it.
 */
export interface MountableModule<C> {
  mount: (el: HTMLElement, ctx: C) => void | (() => void)
}

export type CardModule = MountableModule<CardContext>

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
    /** Answerable cards: "" while open, else settled / expired / cancelled. */
    state?: string
    /** Answerable cards: the recorded answer batch, when settled. */
    answers?: Array<{ id: string; selected: string[]; custom?: string }>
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
     * Answer an answerable card (ask). Validated and settled server-side
     * (first write wins); the settled state arrives through card_update.
     */
    answer: (answers: Array<{ id: string; selected: string[]; custom?: string }>) => Promise<void>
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

/** The agent whose new session is showing this welcome page. */
export interface WelcomeAgent {
  /** Platform agent id: app.<app id>.<manifest key>. */
  id: string
  /** The manifest key (agents[].id); stable across renames. */
  key: string
  name: string
  description: string
}

/**
 * What a welcome module gets. It is the card context minus the card record
 * (a welcome page has none) plus `injectChat`, which is how a suggested
 * question reaches the chat input.
 */
export interface WelcomeContext {
  app: string
  kind: string
  agent: WelcomeAgent
  theme: 'dark' | 'light'
  locale: string
  uiScale: number
  capabilities: CardCapabilities
  host: Omit<CardContext['host'], 'readCard' | 'act' | 'answer'> & {
    /**
     * Put text (and optional project-relative attachment paths) into the chat
     * input. It does NOT send: the user can edit and confirm.
     */
    injectChat: (text: string, files?: string[]) => void
  }
}

const cache = new Map<string, Promise<unknown>>()

/**
 * Loads an app module and casts it to the caller's context type. The URL is the
 * cache key; a failed load is not cached, because the app may be fixed without
 * a page reload.
 */
export function loadAppModule<C>(url: string): Promise<MountableModule<C>> {
  let pending = cache.get(url)
  if (!pending) {
    pending = import(/* @vite-ignore */ url)
    cache.set(url, pending)
    pending.catch(() => cache.delete(url))
  }
  return pending as Promise<MountableModule<C>>
}

export function loadCardModule(url: string): Promise<CardModule> {
  return loadAppModule<CardContext>(url)
}

/** Test helper: drop loaded modules so each case starts clean. */
export function resetCardModuleCacheForTest(): void {
  cache.clear()
}
