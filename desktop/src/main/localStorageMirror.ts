/**
 * The shell's per-origin mirror of the page's `clawbench*` localStorage.
 *
 * Every per-device preference — theme, wallpaper, fonts, UI scale, dock layout,
 * the dismissed welcome panel — lives in Chromium's localStorage, which is a
 * different store from the shell's settings file (`clawbench.json`) and keyed
 * by origin. Two things have made it disappear before:
 *
 *  - a scheme change (http → https after a certificate was generated) moves
 *    the window to a new origin, and the new origin starts empty;
 *  - the Chromium profile itself is lost (a profile path change, a copied
 *    profile, a crashed leveldb) — the layout reads back as defaults while the
 *    shell's own settings file is intact.
 *
 * Both are handled by one thing: the main process keeps a copy of the page's
 * `clawbench*` keys per origin in `clawbench.json` (`localStorageMirror`), and
 * the preload fills missing keys from it at document start (a value the page
 * already has always wins). A scheme change additionally copies the old
 * origin's entries to the new origin's slot, so the new origin has something
 * to restore from.
 *
 * Pure decisions live here so they can be unit-tested without Electron; the
 * glue is in `bridge.ts` and `preload/index.ts`.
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

/** `origin -> {key: value}` for the app's own keys. */
export type LocalStorageMirror = Record<string, Record<string, string>>

/** The mirrored keys for `origin`, or `{}`. */
export function mirrorFor(mirror: LocalStorageMirror | null | undefined, origin: string): Record<string, string> {
  if (!mirror || !origin) return {}
  return mirror[origin] || {}
}

/**
 * The mirror with `origin`'s entry replaced. An empty `data` removes the entry
 * rather than storing an empty object, so a cleared origin leaves no residue.
 */
export function withMirrorEntry(
  mirror: LocalStorageMirror | null | undefined,
  origin: string,
  data: Record<string, string>,
): LocalStorageMirror {
  const next: LocalStorageMirror = { ...(mirror || {}) }
  if (!origin) return next
  if (Object.keys(data).length === 0) delete next[origin]
  else next[origin] = data
  return next
}

/**
 * Entries the target is missing.
 *
 * A key the target already has wins: the mirror only fills gaps, it never
 * overwrites a choice made on the new address.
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
 * Carry the source origin's mirrored entries into the target origin's slot
 * when the shell moves the window to a different origin on the same host
 * (http → https). Returns the same mirror object when nothing changes, so the
 * caller can skip the write.
 */
export function carryAcrossOrigin(
  mirror: LocalStorageMirror | null | undefined,
  fromUrl: string,
  toUrl: string,
): LocalStorageMirror {
  const current = mirror || {}
  if (!shouldTransferOriginState(fromUrl, toUrl)) return current
  const from = originOf(fromUrl)
  const to = originOf(toUrl)
  const source = mirrorFor(current, from)
  if (!to || Object.keys(source).length === 0) return current
  const existing = mirrorFor(current, to)
  const merged: Record<string, string> = { ...existing }
  for (const [key, value] of Object.entries(source)) {
    if (!(key in merged)) merged[key] = value
  }
  return { ...current, [to]: merged }
}
