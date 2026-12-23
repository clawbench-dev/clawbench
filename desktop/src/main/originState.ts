/**
 * Carrying this device's browser preferences across an origin change.
 *
 * The shell itself changes the server's address in one place: the certificate
 * flow turns `http://host:port` into `https://host:port` and calls
 * `native:switch-server-url` / `native:connect-to-server`. Every per-device
 * preference (theme, wallpaper, fonts, dock layout, the dismissed welcome
 * panel) lives in `localStorage`, which Chromium keys by origin — so a scheme
 * change looks like a brand-new install and everything resets.
 *
 * The transfer is one-way and additive: the old origin's entries are captured
 * right before navigating, handed to the new page through the preload (which
 * writes them before the app's bootstrap script runs), and only keys that are
 * missing on the new origin are written. Nothing is deleted, and a failure
 * anywhere just means the new origin starts empty, exactly as before.
 *
 * Pure decisions live here so they can be unit-tested without Electron; the
 * glue is in `bridge.ts` and `preload/index.ts`. The snapshot itself is kept
 * in the desktop store (`pendingOriginState`) so it survives the secure-context
 * relaunch that can sit between capture and load.
 */

/** Origin of a URL (`http://host:port`), or '' when it does not parse. */
export function originOf(url: string): string {
  try {
    return new URL(url).origin
  } catch {
    return ''
  }
}

/**
 * Whether state should be carried from `from` to `to`.
 *
 * Only a scheme change on the SAME host counts: `http://192.168.1.5:20000` →
 * `https://192.168.1.5:20000` is the same server behind a certificate. Two
 * different hosts are two different servers, and their preferences are not
 * each other's business.
 */
export function shouldTransferOriginState(from: string, to: string): boolean {
  try {
    const a = new URL(from)
    const b = new URL(to)
    if (a.origin === b.origin) return false
    if (a.protocol !== 'http:' && a.protocol !== 'https:') return false
    if (b.protocol !== 'http:' && b.protocol !== 'https:') return false
    if (a.protocol === b.protocol) return false
    return a.hostname.toLowerCase() === b.hostname.toLowerCase()
  } catch {
    return false
  }
}

/**
 * Keep only string-valued entries from a snapshot that crossed the renderer
 * boundary (`executeJavaScript` / IPC), where the shape is untrusted.
 */
export function stringEntries(raw: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (!raw || typeof raw !== 'object') return out
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (typeof value === 'string') out[key] = value
  }
  return out
}

/**
 * Entries the new origin is missing.
 *
 * A key the new origin already has wins: the transfer only fills gaps, it
 * never overwrites a choice made on the new address.
 */
export function entriesToRestore(
  snapshot: Readonly<Record<string, unknown>>,
  has: (key: string) => boolean,
): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [key, value] of Object.entries(snapshot)) {
    if (typeof value !== 'string') continue
    if (has(key)) continue
    out[key] = value
  }
  return out
}

/**
 * The snapshot waiting for a page load, keyed by the origin that should claim
 * it. One slot is enough: the shell navigates one window at a time and the
 * next successful load of that origin consumes it.
 */
export interface PendingOriginState {
  origin: string
  data: Record<string, string>
}

/**
 * Take the snapshot for `origin`, or null when none is waiting. Matching clears
 * the slot so the state is restored exactly once (a later reload of the same
 * origin must not keep re-filling keys the user cleared on purpose).
 */
export function consumePendingOriginState(
  pending: PendingOriginState | null,
  origin: string,
): { data: Record<string, string> | null; rest: PendingOriginState | null } {
  if (!pending || !origin || pending.origin !== origin) return { data: null, rest: pending }
  return { data: pending.data, rest: null }
}
