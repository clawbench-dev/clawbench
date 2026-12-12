/**
 * The capability bridge a card module gets.
 *
 * A card runs in the chat page (not in a sandbox), so it can talk to the same
 * platform endpoints as a hosted app's backend — it just never has a token of
 * its own. The card host injects this object into `ctx.capabilities` and the
 * card calls the same capability names the manifest declares:
 *
 *     export function mount(el, ctx) {
 *       ctx.capabilities.readFile(st.path)
 *     }
 *
 * Only capabilities the capability table marks "Card" are reachable; the host
 * rejects anything else instead of silently failing. Everything here is a thin
 * wrapper over `host.invoke`, so the page and the card agree on one set of
 * request names.
 */

export interface CardCapabilityHost {
  /** Call a declared platform capability (frontend apps only). */
  invoke: (capability: string, payload?: unknown) => Promise<unknown>
  /** Call the hosted app's own backend through the platform proxy. */
  request: (method: string, path: string, body?: unknown) => Promise<unknown>
  /** Read the record behind a card that only carries an id. */
  readCard: () => Promise<unknown>
}

/** Capability names a card may use (mirrors apphost's table, Card column). */
export const CARD_CAPABILITIES = [
  'app.self',
  'file.read',
  'file.list',
  'ai.ask',
  'notify.write',
  'card.read',
  'net.fetch',
] as const

export type CardCapability = (typeof CARD_CAPABILITIES)[number]

/** The object a card gets as `ctx.capabilities`. */
export interface CardCapabilities {
  /** app.self — who is calling, in which project, with which capabilities. */
  self: () => Promise<unknown>
  /** file.read — read a file inside the current project. */
  readFile: (path: string) => Promise<ReadFileResult>
  /** file.list — list one level of a directory in the current project. */
  listFiles: (path?: string) => Promise<FileListResult>
  /** ai.ask — one question, no session, no chat history. */
  ask: (prompt: string) => Promise<AskResult>
  /** notify.write — append one notification. */
  notify: (title: string, body?: string) => Promise<unknown>
  /** card.read — the record behind an id-only card. */
  readRecord: () => Promise<unknown>
  /**
   * net.fetch — call a service the app declared in its manifest `outbound`.
   *
   * The card never supplies a URL: only the service name it declared. That is
   * what keeps one app's card from reaching an address another app chose.
   */
  outbound: (service: string, options?: OutboundOptions) => Promise<OutboundResult>
}

/** One outbound call. `path` is appended to the declared prefix. */
export interface OutboundOptions {
  method?: string
  path?: string
  query?: Record<string, string | number | boolean>
  headers?: Record<string, string>
  body?: string
}

/** The raw reply. `body` is text — the platform never parses it. */
export interface OutboundResult {
  status: number
  headers: Record<string, string>
  body: string
  truncated: boolean
}

export interface ReadFileResult {
  path: string
  content: string
  truncated: boolean
}

export interface DirEntry {
  name: string
  path: string
  type: string
  size: number
  mtime: number
}

export interface FileListResult {
  path: string
  items: DirEntry[]
  total: number
  truncated: boolean
}

export interface AskResult {
  text: string
  sessionCreated: boolean
}

/** True when a card app declared the capability in its manifest. */
export function cardHasCapability(
  capabilities: readonly string[] | undefined,
  name: string,
): boolean {
  return (capabilities || []).some((c) => c.toLowerCase() === name.toLowerCase())
}

/**
 * Builds the capability bridge for one card. `has(capability)` decides whether
 * the card's manifest declared it; the host enforces the same rule again, so a
 * bad caller gets a clear error instead of a 403 deep in a promise.
 */
export function createCardCapabilities(
  host: CardCapabilityHost,
  has: (capability: string) => boolean,
): CardCapabilities {
  const require = (name: CardCapability): void => {
    if (!has(name)) {
      throw new Error(`capability ${name} is not declared in the app manifest`)
    }
  }
  const call = (name: string, payload?: unknown): Promise<unknown> => host.invoke(name, payload)

  return {
    // app.self
    self: async () => {
      require('app.self')
      return call('app.self', {})
    },
    // file.read
    readFile: async (path: string) => {
      require('file.read')
      return call('file.read', { path }) as Promise<ReadFileResult>
    },
    // file.list
    listFiles: async (path = '') => {
      require('file.list')
      return call('file.list', { path }) as Promise<FileListResult>
    },
    // ai.ask
    ask: async (prompt: string) => {
      require('ai.ask')
      return call('ai.ask', { prompt }) as Promise<AskResult>
    },
    // notify.write
    notify: async (title: string, body = '') => {
      require('notify.write')
      return call('notify.write', { title, body })
    },
    // card.read
    readRecord: async () => {
      require('card.read')
      return host.readCard()
    },
    // net.fetch
    outbound: async (service: string, options: OutboundOptions = {}) => {
      require('net.fetch')
      return call('net.fetch', { service, ...options }) as Promise<OutboundResult>
    },
  }
}
