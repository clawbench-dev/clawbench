/**
 * HTML preview iframe URL builder — the single source of truth for how an HTML
 * document is loaded into a sandboxed preview iframe (both the full-screen
 * FileViewer and the quick code-link preview pane).
 *
 * Why a URL instead of inlining the content via `srcdoc`: a srcdoc document has
 * no URL of its own and inherits the parent's base, so every relative reference
 * in the document (stylesheets, scripts, images, fonts) resolves against the
 * app root and 404s. Loading through `/api/fs/raw/<dir>/x.html` gives the
 * document its own base URL, so its relative references resolve beside it.
 *
 * This REQUIRES `allow-same-origin` on the iframe sandbox: without it the frame
 * is an opaque origin, its subresource requests are cross-site, and the
 * SameSite=Lax session cookie is withheld — the document still loads (a
 * top-level navigation counts as same-site) but none of its assets do.
 *
 * The cost, accepted deliberately and recorded in fileViewerSandbox.test.ts:
 * with same-origin the previewed HTML runs with the user's session. It can call
 * any authenticated API and read/write the parent document. Previewed HTML is
 * untrusted (AI-written or downloaded), so this is a real trade.
 */

import { isAbsolutePath } from '@/utils/path'
import { buildLocalFileUrl } from '@/utils/download'
import { openExternalUrl } from '@/utils/externalLink'
import { SEARCH_HIGHLIGHT_ACTIVE_NAME, SEARCH_HIGHLIGHT_NAME } from '@/utils/documentSearch'
// The app's own bar (css/scrollbar.css), injected into the preview document so
// its scrollbars follow the same logic as the app. `?raw` because the preview is
// a separate document that cannot link the app's stylesheets.
import scrollbarCss from '../../css/scrollbar.css?raw'

/**
 * Build the iframe URL for an HTML preview.
 *
 * Returns '' for an EXTERNAL (absolute-path) file, which the caller must treat
 * as "fall back to srcdoc". An external file is served as
 * `/api/fs/raw/?target=/abs/dir/index.html`, and the browser strips the query
 * when deriving the base URL — so the document's base becomes `/api/fs/raw/`,
 * and `src="pic.png"` resolves to `/api/fs/raw/pic.png`, i.e. `<project>/pic.png`.
 * That is silently the WRONG file whenever the project root happens to contain
 * one of the same name, so the URL form is worse than useless here. srcdoc keeps
 * the old (also unresolved, but never-wrong) behaviour for this case.
 *
 * `timestamp` is a cache-buster bumped when the file content changes, so a
 * rewritten HTML file re-renders instead of the iframe serving the cached
 * document.
 */
export function buildHtmlPreviewSrc(path: string, timestamp: number): string {
  if (!path) return ''
  if (isAbsolutePath(path)) return ''
  const base = buildLocalFileUrl(path)
  return base + (base.includes('?') ? '&' : '?') + `t=${timestamp}`
}

/**
 * Build the URL for a TRANSLATED preview of an HTML file.
 *
 * The server returns the document with its text replaced and a `<base>` pointing
 * at the original directory, so relative stylesheets and images keep working.
 * `refresh` asks it to bypass its content-hash cache.
 */
export function buildTranslatedHtmlPreviewSrc(
  path: string,
  lang: string,
  timestamp: number,
  refresh = false,
): string {
  if (!path) return ''
  const params = new URLSearchParams({ path, lang, t: String(timestamp) })
  if (refresh) params.set('refresh', '1')
  return `/api/ai/translate/html-preview?${params.toString()}`
}

/** Marks the style element we inject, so a reload does not stack copies. */
const SCROLLBAR_STYLE_ATTR = 'data-clawbench-scrollbar'

/**
 * The colours the preview document's bar is painted with, resolved from the
 * HOST document.
 *
 * A preview document is a separate document, so it never sees the app's
 * `:root`: the shared sheet's `var(--scrollbar-thumb, …)` falls back to its
 * neutral grey, and the bar reads as "some other app's scrollbar" next to the
 * app's own themed one. These three values are therefore read from the host and
 * baked into the injected sheet.
 *
 * `hover` mirrors the app exactly — the shared sheet's hover rule reads
 * `--text-muted`, not `--scrollbar-thumb-hover` — so the two bars brighten the
 * same way under the cursor. `track` is the panel background: the user's
 * choice is that the gutter belongs to the app's surface, not to the previewed
 * page's own background.
 */
export interface PreviewScrollbarPalette {
  thumb: string
  hover: string
  track: string
}

/** Resolve the palette from the app's current theme. */
export function readHostScrollbarPalette(): PreviewScrollbarPalette {
  const style = getComputedStyle(document.documentElement)
  const read = (name: string, fallback: string) =>
    style.getPropertyValue(name).trim() || fallback
  return {
    thumb: read('--scrollbar-thumb', '#c1c1c1'),
    hover: read('--text-muted', '#999'),
    track: read('--bg-primary', '#ffffff'),
  }
}

/**
 * The palette half of the injected sheet, appended AFTER the shared geometry.
 *
 * Concrete colours rather than variables on the document's `:root`: a previewed
 * page is free to define `--scrollbar-thumb` / `--text-muted` for its own
 * palette, and setting them here would either be silently overridden by its own
 * `:root` rule (source order) or — worse — repaint parts of the page that read
 * the same names. Explicit rules can only affect the scrollbar.
 *
 * The Firefox gate is repeated because the shared sheet's copy carries the
 * fallback variables; the later block in the same <style> wins for `*`.
 */
function scrollbarPaletteCss(palette: PreviewScrollbarPalette): string {
  return `
::-webkit-scrollbar-thumb {
    background: ${palette.thumb};
}
::-webkit-scrollbar-thumb:hover {
    background: ${palette.hover};
}
::-webkit-scrollbar-track {
    background: ${palette.track};
}
@supports not selector(::-webkit-scrollbar) {
    * {
        scrollbar-color: ${palette.thumb} ${palette.track};
    }
}
`
}

/**
 * Give the previewed document the app's scrollbar bar, in the app's colours.
 *
 * The preview is a separate document loaded by URL (see buildHtmlPreviewSrc)
 * and cannot link the app's stylesheets, so without this its scrollbars are the
 * browser's native ones — a different bar from the app's, and carrying the ▲/▼
 * arrow buttons the app hides. Called from the iframe's `load` handler; the
 * frame is same-origin (the sandbox deliberately keeps `allow-same-origin`, see
 * the file header), so its document is reachable.
 *
 * The sheet is inserted as the FIRST child of <head>, so any scrollbar rule the
 * previewed document defines itself — inline, in a <style>, or in a linked
 * stylesheet — comes later in source order and wins. That is the deliberate
 * contract: the app's bar applies only where the document has not expressed its
 * own preference. Appending instead would override the document's styling,
 * which is not what a preview should do.
 *
 * The width split (4px on a coarse pointer, 8px otherwise) follows the app,
 * since the media feature is evaluated in this document.
 *
 * Re-running this on a document that already has the sheet REWRITES it with the
 * current palette (see installPreviewStyle) — that is what watchPreviewTheme
 * relies on after a theme switch.
 *
 * Returns true when the sheet is present afterwards (installed now or already
 * there), false when the document was unreachable.
 */
export function installPreviewScrollbar(
  iframe: HTMLIFrameElement | null,
  palette: PreviewScrollbarPalette = readHostScrollbarPalette(),
): boolean {
  return installPreviewStyle(
    iframe,
    SCROLLBAR_STYLE_ATTR,
    scrollbarCss + scrollbarPaletteCss(palette),
  )
}

/**
 * Repaint the preview document's app-supplied sheets when the host theme
 * changes, and return a disposer.
 *
 * The injected colours are resolved values, so a theme switch while a preview is
 * open would leave the bar in the previous theme's palette until the document
 * reloaded (which may be never — the user can sit on one preview). The search
 * highlight is re-installed for the same reason: it inlines the accent.
 *
 * Registered per load (a reload is a new document, but the host listener is
 * unchanged) — the caller disposes the previous registration first, exactly like
 * the other in-frame hooks.
 */
export function watchPreviewTheme(
  getIframe: () => HTMLIFrameElement | null,
): () => void {
  const onThemeChange = () => {
    const iframe = getIframe()
    if (!iframe) return
    installPreviewScrollbar(iframe)
    installPreviewSearchStyles(iframe)
  }
  window.addEventListener('clawbench-theme-change', onThemeChange)
  return () => window.removeEventListener('clawbench-theme-change', onThemeChange)
}

/** Marks the search-highlight style element we inject into a preview document. */
const SEARCH_STYLE_ATTR = 'data-clawbench-search'

/**
 * Search-match highlight colours for the previewed document.
 *
 * Mirrors PreviewSearchBar's highlight rules (both the ::highlight() registry
 * entries and the <mark> fallback) so a find in an HTML preview looks exactly
 * like a find in a rendered markdown preview. The mark classes are shared via
 * documentSearch.ts; only the stylesheet lives here, because a preview
 * document cannot link the app's CSS — so the accent is resolved from the host
 * and inlined.
 *
 * The active-match flash needs its own copy of the keyframes: `line-flash`
 * lives in the HOST document (assets/code-viewer.css) and does not apply
 * inside the frame. The name is prefixed so a previewed document that happens
 * to define `line-flash` itself cannot collide with ours.
 */
function searchHighlightCss(accent: string): string {
  return `
::highlight(${SEARCH_HIGHLIGHT_NAME}) {
  background-color: color-mix(in srgb, ${accent} 28%, transparent);
  color: inherit;
}
::highlight(${SEARCH_HIGHLIGHT_ACTIVE_NAME}) {
  background-color: color-mix(in srgb, ${accent} 55%, transparent);
  color: inherit;
}
mark.md-search-match {
  background: color-mix(in srgb, ${accent} 28%, transparent);
  color: inherit;
  padding: 0;
}
mark.md-search-match-active {
  background: color-mix(in srgb, ${accent} 55%, transparent);
}
@keyframes clawbench-search-flash {
  0%, 100% { background: transparent; }
  14%      { background: color-mix(in srgb, ${accent} 40%, transparent); }
  45%      { background: color-mix(in srgb, ${accent} 18%, transparent); }
}
mark.md-search-match.search-match-flash {
  animation: clawbench-search-flash 0.7s ease-out 1;
}
@media (prefers-reduced-motion: reduce) {
  mark.md-search-match.search-match-flash { animation: none !important; }
}
`
}

/** The app's accent, for the preview document's search highlights. */
function hostAccentColor(): string {
  const v = getComputedStyle(document.documentElement).getPropertyValue('--accent-color').trim()
  return v || '#4a90d9'
}

/**
 * Give the previewed document the search-match highlight styles.
 *
 * Appended (not inserted first, unlike the scrollbar sheet): these rules only
 * ever target our own `mark.md-search-match*` elements, which the document
 * itself never produces, so there is nothing to defer to — and appending keeps
 * them last, i.e. they cannot be overridden by a broad `mark { }` rule the
 * previewed document happens to declare.
 *
 * Idempotent, so it can run on every iframe load. `accent` is a parameter for
 * tests; production reads it from the host theme.
 */
export function installPreviewSearchStyles(
  iframe: HTMLIFrameElement | null,
  accent: string = hostAccentColor(),
): boolean {
  return installPreviewStyle(iframe, SEARCH_STYLE_ATTR, searchHighlightCss(accent), false)
}

/**
 * Shared injector for the preview document's app-supplied stylesheets.
 *
 * Idempotent by attribute: a second call REPLACES the existing sheet's text
 * rather than stacking a copy. Rewriting (not returning early) is what lets a
 * theme switch repaint the sheet in place — the resolved colours are baked into
 * the text, so keeping the old node would keep the old palette.
 *
 * A sheet that is already present keeps its original position: `first` decides
 * where a NEW sheet lands, and moving an existing one on every repaint would
 * silently change which rules win against the previewed document's own.
 */
function installPreviewStyle(
  iframe: HTMLIFrameElement | null,
  attr: string,
  css: string,
  first = true,
): boolean {
  if (!iframe) return false
  let doc: Document | null
  try {
    doc = iframe.contentDocument
  } catch {
    // Cross-origin (sandbox lost allow-same-origin) — nothing we can do.
    return false
  }
  if (!doc || !doc.head) return false
  const existing = doc.head.querySelector(`style[${attr}]`)
  if (existing) {
    if (existing.textContent !== css) existing.textContent = css
    return true
  }

  const style = doc.createElement('style')
  style.setAttribute(attr, '')
  style.textContent = css
  if (first) doc.head.insertBefore(style, doc.head.firstChild)
  else doc.head.appendChild(style)
  return true
}

/**
 * Route the previewed document's EXTERNAL links to the system browser.
 *
 * Without this, clicking a link in a rendered HTML preview does nothing at all:
 * the iframe sandbox is `allow-scripts allow-same-origin` and deliberately does
 * NOT grant `allow-popups` (see fileViewerSandbox.test.ts), so `target="_blank"`
 * — which is how essentially every page writes an outbound link — is silently
 * discarded. On Android the situation is worse than in a desktop browser:
 * WebView never calls `setSupportMultipleWindows`, so even with `allow-popups`
 * a popup would be swallowed. The click has to be taken over by us.
 *
 * `openExternalUrl` is the app's existing single entry point for "open this
 * outside the app" (settings About, share links); it knows the three hosts
 * (Android bridge → system browser, Electron bridge → shell, plain browser →
 * anchor). Called from a parent-realm listener, so it acts on the app document.
 *
 * Only cross-origin http(s) activations are taken over:
 *   - Same-origin links keep the default behaviour. They point at the previewed
 *     document's own neighbours (`/api/fs/raw/<dir>/other.html`), which the
 *     frame can navigate to itself — handing those to the OS browser would open
 *     a second copy of the app to show a local file.
 *   - In-page (`#…`) and non-http schemes are left alone. `mailto:`/`tel:` are
 *     rejected by the native bridge's scheme allow-list anyway, and swallowing
 *     them here would turn "nothing happens" into "nothing can ever happen".
 *
 * A script that calls `window.open()` itself is out of scope: the sandbox
 * blocks it, and shimming `window.open` in the previewed document would be a
 * different (and much larger) contract.
 *
 * Returns a disposer. Re-run it on every `load` — a reload is a NEW document,
 * so the previous listener died with the old one (same pattern as the scrollbar
 * and search-style hooks above).
 */
export function installPreviewLinkHandler(
  iframe: HTMLIFrameElement | null,
  open: (url: string) => void = openExternalUrl,
): () => void {
  let doc: Document | null
  try {
    doc = iframe?.contentDocument ?? null
  } catch {
    // Cross-origin (sandbox lost allow-same-origin) — nothing we can do.
    return () => {}
  }
  if (!doc) return () => {}
  // Captured so the closures below keep the narrowed type (a `let` re-widens
  // inside a callback).
  const frameDoc = doc

  const onClick = (event: MouseEvent) => {
    if (event.defaultPrevented) return
    // Middle/right clicks never activate a link; `auxclick` covers those and is
    // not handled here (the sandbox blocks them regardless of what we do).
    if (event.button !== 0) return
    const url = externalLinkUrl(event.target, frameDoc)
    if (!url) return
    event.preventDefault()
    open(url)
  }

  // Bubble phase, deliberately: the previewed document's own handlers run
  // first, so a page that handles its own link (an SPA router, a modal) keeps
  // control — `preventDefault`/`stopPropagation` there means "I've got this"
  // and the handler below stays out of the way. Activation behaviour runs only
  // after dispatch, so preventing the default here still cancels the
  // navigation.
  frameDoc.addEventListener('click', onClick)
  return () => frameDoc.removeEventListener('click', onClick)
}

/**
 * Stop the previewed document from pulling focus out of the app.
 *
 * A previewed page is arbitrary content, and pages routinely focus themselves:
 * a presentation deck that reclaims focus after a click, a page that focuses
 * its own input on a timer, a carousel that steals focus back. Inside this
 * iframe that is not a local matter — the frame is same-origin (required, see
 * the module header), so `window.focus()` / `el.focus()` from the preview moves
 * the HOST's focus into the frame. The reported symptom: open a deck in the
 * file browser, click the chat box, and the caret is yanked back into the
 * preview ~100ms later, every time — the deck's own `blur` handler doing what
 * it was written to do for a standalone page.
 *
 * The gate: focus may only move while the frame ALREADY has focus. A user
 * clicking inside the preview focuses it first, so everything the page does in
 * response still works (including focusing its own inputs); a frame that lost
 * focus to the app can no longer take it back.
 *
 * Both entry points are wrapped because both steal: `window.focus()` and
 * `HTMLElement.prototype.focus()` were each verified to move host focus into a
 * same-origin frame. Not covered: `SVGElement.focus` (rare) and anything the
 * page re-assigns after this runs.
 *
 * The declarative alternative — `allow="focus-without-user-activation 'none'"`
 * on the iframe — was tested and does NOT work: Chromium parses the policy
 * (`featurePolicy.allowsFeature` reports false) yet still honours the frame's
 * `window.focus()`, so this has to be done in the frame.
 *
 * Re-install on every `load`: a reload is a new realm, so both the patched
 * window and the prototype are gone. The disposer restores only what is still
 * ours — after a reload the old patched function is no longer in place, and
 * writing a dead realm's native `focus` back would break the live document.
 */
export function installPreviewFocusGuard(iframe: HTMLIFrameElement | null): () => void {
  let frameWin: Window
  let frameDoc: Document
  try {
    const win = iframe?.contentWindow
    const doc = iframe?.contentDocument
    if (!win || !doc) return () => {}
    frameWin = win
    frameDoc = doc
  } catch {
    // Cross-origin (sandbox lost allow-same-origin) — nothing we can do.
    return () => {}
  }

  const originalWindowFocus = frameWin.focus
  const guardedWindowFocus = function () {
    if (frameDoc.hasFocus()) originalWindowFocus.call(frameWin)
  }
  frameWin.focus = guardedWindowFocus

  // The frame's realm exposes the global constructors; `Window` alone does not
  // declare them. Same-origin is guaranteed by the sandbox, so this is reachable.
  const realm = frameWin as Window & typeof globalThis
  const proto = realm.HTMLElement?.prototype
  const originalElementFocus = proto?.focus
  let guardedElementFocus: ((this: HTMLElement, options?: FocusOptions) => void) | null = null
  if (proto && originalElementFocus) {
    guardedElementFocus = function (this: HTMLElement, options?: FocusOptions) {
      if (!frameDoc.hasFocus()) return
      originalElementFocus.call(this, options)
    }
    proto.focus = guardedElementFocus
  }

  return () => {
    if (frameWin.focus === guardedWindowFocus) frameWin.focus = originalWindowFocus
    if (proto && guardedElementFocus && proto.focus === guardedElementFocus) {
      proto.focus = originalElementFocus
    }
  }
}

/**
 * The URL an activation should be opened externally with, or null when the
 * frame's own default handling is correct.
 *
 * `target` is the event target, which in a real browser belongs to the frame's
 * realm — so this deliberately duck-types `closest` instead of using
 * `instanceof Element`, which would be false for a same-origin-but-other-realm
 * element in jsdom.
 */
function externalLinkUrl(target: EventTarget | null, doc: Document): string | null {
  const el = target as (Element & { closest?: unknown }) | null
  if (!el || typeof el.closest !== 'function') return null
  const anchor = el.closest('a[href]') as HTMLAnchorElement | null
  if (!anchor) return null

  const href = anchor.getAttribute('href')?.trim()
  // `#…` is an in-page jump; an empty href is the current document.
  if (!href || href.startsWith('#')) return null

  let url: URL
  try {
    // Resolve against the DOCUMENT's base, not the app's: a previewed page may
    // set its own <base>, and that is what its own links mean.
    url = new URL(href, doc.baseURI)
  } catch {
    return null
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return null
  // "External" is measured against the APP's origin, not the frame document's:
  // the previewed document is served by this same server (`/api/fs/raw/…`), and
  // the srcdoc branch inherits the app's origin — while `doc.location.origin`
  // can read `null` for an opaque/about:blank document and would then classify
  // every same-origin link as external.
  if (url.origin === window.location.origin) return null
  return url.href
}
