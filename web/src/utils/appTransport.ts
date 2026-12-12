/**
 * The HTTP side of a same-page app module (a chat card or an agent welcome
 * page).
 *
 * Both module kinds talk to the app the same way: `request()` goes through the
 * platform proxy to a hosted app's own backend, `invoke()` calls a declared
 * platform capability for a frontend-only app. Keeping one implementation means
 * the path guard below cannot drift between the two hosts.
 *
 * These are not new permissions: a module runs in the page and could call the
 * same endpoints itself. The host provides the supported path and the clear
 * error messages.
 */

/** What the transport needs to know about the declaring app at call time. */
export interface AppTransportSource {
  /** Current app id; empty means the declaration is not loaded (yet). */
  appId: () => string
  /** "hosted" or "frontend". */
  kind: () => string
  /** Current locale, sent as X-Locale so the app can answer in the user's language. */
  locale: () => string
}

export interface AppTransport {
  request: (method: string, path: string, body?: unknown) => Promise<unknown>
  invoke: (capability: string, payload?: unknown) => Promise<unknown>
}

/**
 * Normalizes a path the module supplies for `request()`.
 *
 * The module is trusted code, but the app id and path still end up in a URL:
 * an absolute URL, a `..` segment or a backslash would escape the app's proxy
 * prefix. Reject those instead of letting the browser resolve them.
 */
export function normalizeAppPath(path: string): string {
  const raw = String(path || '').trim()
  // Allow both "api/todos" and "/api/todos".
  const clean = raw.replace(/^\/+/, '')
  const decoded = (() => {
    try { return decodeURIComponent(clean) } catch { return clean }
  })()
  if (
    !clean ||
    /^[a-z]+:/i.test(clean) ||
    decoded.includes('..') ||
    decoded.includes('\\') ||
    decoded.includes('//') ||
    clean.includes('\\')
  ) {
    throw new Error('invalid app path')
  }
  return clean
}

/** Reads a response as JSON when possible, otherwise as text. */
async function readBody(resp: Response): Promise<unknown> {
  const text = await resp.text()
  try {
    return JSON.parse(text)
  } catch {
    return text
  }
}

function httpError(status: number, body: unknown): Error {
  const err = new Error(`HTTP ${status}`) as Error & { status?: number; body?: unknown }
  err.status = status
  err.body = body
  return err
}

export function createAppTransport(src: AppTransportSource): AppTransport {
  async function request(method: string, path: string, body?: unknown): Promise<unknown> {
    const appId = src.appId()
    if (!appId) throw new Error('app is not installed')
    if (src.kind() !== 'hosted') throw new Error('request() is only available to hosted apps')
    const resp = await fetch(`/api/apps/${encodeURIComponent(appId)}/${normalizeAppPath(path)}`, {
      method,
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        'X-Locale': src.locale(),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    const parsed = await readBody(resp)
    if (!resp.ok) throw httpError(resp.status, parsed)
    return parsed
  }

  async function invoke(capability: string, payload?: unknown): Promise<unknown> {
    const appId = src.appId()
    if (!appId) throw new Error('app is not installed')
    if (src.kind() === 'hosted') throw new Error('hosted apps call their backend with request()')
    const resp = await fetch(`/api/apps/${encodeURIComponent(appId)}/invoke`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-Locale': src.locale() },
      body: JSON.stringify({ capability, payload: payload || {} }),
    })
    const parsed = await readBody(resp)
    if (!resp.ok) throw httpError(resp.status, parsed)
    return parsed
  }

  return { request, invoke }
}
