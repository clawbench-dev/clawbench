/**
 * Policy for the in-app browser tab (an Electron `<webview>` in the left dock).
 *
 * Pure module: no `electron` import, so it can be unit-tested. The wiring —
 * turning on `webviewTag`, rewriting every webview's webPreferences, and
 * installing the partition's permission/navigation handlers — lives in
 * `browser.ts` and is pinned by `browserWiring.test.ts`.
 *
 * Why this module exists at all: `<webview>` is a page element, so the renderer
 * owns it and drives it. What must NOT be up to the renderer (or to a user-written
 * app running on the same page) is how a guest page is allowed to behave. Those
 * decisions are made in the main process and derived from the pure functions
 * below.
 */

/** The storage partition the browser tab uses. Persistent, and separate from
 *  the app's own session — the tab must not see ClawBench's login cookies. */
export const BROWSER_PARTITION = 'persist:clawbench-browser'

/** Schemes the browser tab may navigate to. Everything else is refused. */
const ALLOWED_SCHEMES = new Set(['http:', 'https:'])

/**
 * Whether the browser tab may navigate to `targetUrl`.
 *
 * Only http and https: `file:` would read local files as the user, `javascript:`
 * executes in the page, and custom schemes hand the URL to an OS protocol
 * handler (the same reason `urlPolicy.ts` blocks them for the main window).
 */
export function isAllowedBrowserUrl(targetUrl: string): boolean {
  let parsed: URL
  try {
    parsed = new URL(targetUrl)
  } catch {
    return false
  }
  return ALLOWED_SCHEMES.has(parsed.protocol)
}

/**
 * Whether a `<webview>` may be ATTACHED with this `src`.
 *
 * `about:blank` is allowed on top of http/https: a fresh tab has no page yet,
 * so that is what its tag is created with. Refusing it left every new tab
 * unattached, and `loadURL` on an unattached webview rejects ("the WebView
 * must be attached to the DOM and the dom-ready event emitted") — typing an
 * address in a brand-new tab appeared to do nothing at all. It is a local
 * empty document, so nothing is fetched and no file is read.
 */
export function isAllowedBrowserSrc(src: string): boolean {
  if (src === 'about:blank') return true
  return isAllowedBrowserUrl(src)
}

/**
 * The `webPreferences` a guest page is forced into, whatever the `<webview>` tag
 * (or the script that created it) asked for.
 *
 * `will-attach-webview` runs for EVERY webview in the window, and it cannot
 * tell which script created the tag — the app's own page and user-written
 * hosted-app scripts share one document. So the rewrite is unconditional:
 *
 *  - no node integration, no preload (a preload in a guest page would be a
 *    bridge into the main process for arbitrary web content);
 *  - context isolation and sandbox on.
 *
 * The worst case left is "a page can open another web page and read it", never
 * "a page can execute code on this machine".
 */
export interface GuestWebPreferences {
  nodeIntegration: boolean
  nodeIntegrationInSubFrames: boolean
  contextIsolation: boolean
  sandbox: boolean
  webSecurity: boolean
  allowRunningInsecureContent: boolean
  preload?: string
}

export function forcedGuestPreferences(): GuestWebPreferences {
  return {
    nodeIntegration: false,
    nodeIntegrationInSubFrames: false,
    contextIsolation: true,
    sandbox: true,
    webSecurity: true,
    allowRunningInsecureContent: false,
    // Deliberately no `preload` key at all — assigning one is what a malicious
    // tag would try, and deleting it is the point of the rewrite.
  }
}

/**
 * Apply the forced preferences to the object Electron hands to
 * `will-attach-webview`, and strip any preload the tag asked for.
 *
 * Mutates in place (that is how the Electron API works).
 */
export function applyForcedGuestPreferences(prefs: Record<string, unknown>): void {
  Object.assign(prefs, forcedGuestPreferences())
  delete prefs.preload
}

/**
 * Whether a permission a guest page asked for is granted.
 *
 * Nothing is: the browser tab is a plain web page, and a page asking for the
 * camera, microphone, location, notifications or clipboard should get the same
 * answer a browser would give a stranger. The main window's own whitelist
 * (media / display-capture) belongs to the app, not to this partition.
 */
export function isGuestPermissionAllowed(_permission: string): boolean {
  return false
}

/**
 * The screenshot geometry the renderer should use, and the ceiling the result
 * must stay under before it is sent back as base64.
 *
 * Wide captures are scaled down: a 4K screenshot base64-encoded is ~2MB of JSON
 * for one tool result, which buys nothing — the model reads layout, not pixels.
 */
export const SCREENSHOT_MAX_WIDTH = 1280
export const SCREENSHOT_JPEG_QUALITY = 60
export const SCREENSHOT_MAX_BYTES = 1 << 20

/** Scale factor to bring `width` under SCREENSHOT_MAX_WIDTH (1 = no scaling). */
export function screenshotScale(width: number): number {
  if (!Number.isFinite(width) || width <= 0) return 1
  return width > SCREENSHOT_MAX_WIDTH ? SCREENSHOT_MAX_WIDTH / width : 1
}
