/**
 * Inline HTML preview blocks: the `html-preview` fenced code block the model
 * writes for a lightweight HTML snippet the user should look at.
 *
 * The block is rendered in a sandboxed iframe (srcdoc), NOT in the page: the
 * snippet is model-written HTML and must not run with the app's DOM. The
 * sandbox grants scripts only (`allow-scripts`, no `allow-same-origin`), so the
 * document runs in an opaque origin and cannot touch the app or its APIs.
 *
 * Height: the iframe cannot be measured from outside (opaque origin), so the
 * document itself reports its height back through postMessage and the host
 * sizes the frame once. A fixed default height is used until that arrives.
 *
 * The block wears the same shell as a code block / table block: a header bar
 * (label + copy menu + fullscreen). Copy offers the HTML source or the
 * rendered screenshot, plus a direct download of the .html file.
 *
 * It is rendered only once the turn has settled: while streaming the fence is
 * still growing (and would re-render on every chunk), so the raw <pre> is kept
 * and the caller passes `ready` once the output is complete.
 */

import { gt as translate } from '@/composables/useLocale'
import DOMPurify from 'dompurify'
import { scopeAppCss } from '@/utils/styleScope'

/** Fence language the model writes for an inline HTML snippet. */
export const HTML_PREVIEW_LANG = 'html-preview'

/** Class on the <pre> the marked code renderer emits for this fence. */
export const HTML_PREVIEW_PRE_CLASS = 'html-preview-block'

/** Class of the rendered figure wrapper. */
export const HTML_PREVIEW_FIGURE_CLASS = 'html-preview-figure'

/** Message type the injected snippet posts to its parent. */
const HEIGHT_MESSAGE_TYPE = 'clawbench-html-preview-height'

/** Default height before the document reports its own. */
const DEFAULT_HEIGHT_PX = 320

/** Icon strings (same glyphs the code-block header uses). */
const COPY_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>'
const CHEVRON_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="10" height="10"><path d="M6 9l6 6 6-6"/></svg>'
const MAXIMIZE_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M8 3H5a2 2 0 0 0-2 2v3"/><path d="M21 8V5a2 2 0 0 0-2-2h-3"/><path d="M3 16v3a2 2 0 0 0 2 2h3"/><path d="M16 21h3a2 2 0 0 0 2-2v-3"/></svg>'

/**
 * Base styles for the rendered document: the snippet supplies its own markup
 * and styles; these only reset the frame (no margins, readable defaults) and
 * make the page background transparent so the app theme shows through.
 */
const BASE_CSS = `
html, body { margin: 0; padding: 0; background: transparent; }
body {
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC",
    "Hiragino Sans GB", "Microsoft YaHei", sans-serif;
  font-size: 14px;
  line-height: 1.6;
  padding: 12px;
  overflow-wrap: break-word;
  color: var(--text-primary, #1f2328);
}
img { max-width: 100%; height: auto; }
table { max-width: 100%; }
a { color: var(--accent-color, #0969da); }
`

/**
 * The snippet's scrollHeight reporter. Runs inside the sandboxed document and
 * posts the height to the parent, which matches it to this iframe by
 * `contentWindow`. Re-reports when the document resizes (a late image, a
 * script-written panel).
 */
const HEIGHT_SCRIPT = `
<script>
(function () {
  function post() {
    var h = Math.ceil((document.body && document.body.scrollHeight) || document.documentElement.scrollHeight || 0);
    if (h > 0) window.parent.postMessage({ type: '${HEIGHT_MESSAGE_TYPE}', height: h }, '*');
  }
  window.addEventListener('load', post);
  if (window.ResizeObserver) {
    try { new ResizeObserver(post).observe(document.documentElement); } catch (e) {}
  }
})();
</script>
`

/**
 * Build the srcdoc document for one inline HTML snippet.
 *
 * The snippet is embedded verbatim (it is meant to be rendered, not escaped);
 * the base styles go first so the snippet's own <style> wins, and the height
 * reporter goes last.
 */
export function buildHtmlPreviewSrcdoc(code: string): string {
  return '<!DOCTYPE html><html><head><meta charset="utf-8">'
    + '<style>' + BASE_CSS + '</style>'
    + '</head><body>' + code + HEIGHT_SCRIPT + '</body></html>'
}

/** Build the header bar (label + copy menu + fullscreen), same shell as code blocks. */
function buildHeader(doc: Document): HTMLElement {
  const gt = translate
  const header = doc.createElement('div')
  header.className = 'html-preview-header'

  const label = doc.createElement('span')
  label.className = 'html-preview-label'
  label.textContent = 'html'
  header.appendChild(label)

  const actions = doc.createElement('span')
  actions.className = 'html-preview-header-actions'

  const dropdown = doc.createElement('span')
  dropdown.className = 'block-copy-dropdown'
  const copyBtn = doc.createElement('button')
  copyBtn.className = 'html-preview-copy-btn'
  copyBtn.setAttribute('data-action', 'open-copy-menu')
  copyBtn.setAttribute('title', gt('common.copy'))
  copyBtn.setAttribute('aria-label', gt('common.copy'))
  copyBtn.setAttribute('aria-haspopup', 'true')
  copyBtn.setAttribute('aria-expanded', 'false')
  copyBtn.setAttribute('type', 'button')
  copyBtn.innerHTML = COPY_ICON_SVG + CHEVRON_ICON_SVG
  dropdown.appendChild(copyBtn)

  const menu = doc.createElement('div')
  menu.className = 'block-copy-menu'
  menu.setAttribute('role', 'menu')
  menu.style.display = 'none'
  for (const item of [
    { action: 'html-preview-copy-code', label: gt('codeBlock.copyCode') },
    { action: 'html-preview-copy-image', label: gt('codeBlock.copyImage') },
    { action: 'html-preview-download', label: gt('common.download') },
  ]) {
    const menuItem = doc.createElement('button')
    menuItem.className = 'block-copy-menu-item'
    menuItem.setAttribute('data-action', item.action)
    menuItem.setAttribute('role', 'menuitem')
    menuItem.setAttribute('type', 'button')
    menuItem.textContent = item.label
    menu.appendChild(menuItem)
  }
  dropdown.appendChild(menu)
  actions.appendChild(dropdown)

  const landscapeBtn = doc.createElement('button')
  landscapeBtn.className = 'html-preview-landscape-btn'
  landscapeBtn.setAttribute('data-action', 'html-preview-landscape')
  landscapeBtn.setAttribute('title', gt('codeBlock.landscape'))
  landscapeBtn.setAttribute('aria-label', gt('codeBlock.landscape'))
  landscapeBtn.setAttribute('type', 'button')
  landscapeBtn.innerHTML = MAXIMIZE_ICON_SVG
  actions.appendChild(landscapeBtn)

  header.appendChild(actions)
  return header
}

/**
 * Replace every raw `<pre class="html-preview-block">` with a sandboxed iframe
 * figure (header bar + iframe).
 *
 * Runs AFTER DOMPurify: the sanitizer strips `<iframe>` (it is in the default
 * forbid list), so the frame has to be injected once the sanitize pass is
 * done. The source text is read from the <pre>'s textContent (the marked code
 * renderer emitted it HTML-escaped), and the srcdoc attribute is set through
 * the DOM so it is escaped exactly once.
 *
 * `ready` false leaves the raw <pre> untouched (streaming: the fence is still
 * growing and the iframe would reload on every chunk).
 */
export function annotateHtmlPreviewBlocksIn(doc: Document, ready = true): void {
  if (!ready) return
  const pres = doc.querySelectorAll('pre.' + HTML_PREVIEW_PRE_CLASS)
  for (const pre of Array.from(pres)) {
    const code = pre.querySelector('code')?.textContent ?? pre.textContent ?? ''
    if (!code.trim()) continue

    const figure = doc.createElement('div')
    figure.className = HTML_PREVIEW_FIGURE_CLASS

    const iframe = doc.createElement('iframe')
    iframe.className = 'html-preview-frame'
    iframe.setAttribute('sandbox', 'allow-scripts')
    iframe.setAttribute('title', 'HTML preview')
    iframe.setAttribute('loading', 'lazy')
    iframe.style.height = DEFAULT_HEIGHT_PX + 'px'
    iframe.setAttribute('srcdoc', buildHtmlPreviewSrcdoc(code))

    figure.appendChild(buildHeader(doc))
    figure.appendChild(iframe)
    pre.replaceWith(figure)
  }
}

let heightListenerInstalled = false

/**
 * Install the global height listener once: an inline preview iframe posts its
 * document height, and the matching frame (same contentWindow) is resized.
 */
export function installHtmlPreviewHeightListener(): void {
  if (heightListenerInstalled || typeof window === 'undefined') return
  heightListenerInstalled = true
  window.addEventListener('message', (event: MessageEvent) => {
    const data = event.data as { type?: string; height?: number } | null
    if (!data || data.type !== HEIGHT_MESSAGE_TYPE) return
    const height = Number(data.height)
    if (!Number.isFinite(height) || height <= 0) return
    const frames = document.querySelectorAll('iframe.html-preview-frame')
    for (const frame of Array.from(frames) as HTMLIFrameElement[]) {
      if (frame.contentWindow !== event.source) continue
      // Cap so a broken report cannot make one message swallow the page.
      const capped = Math.min(height, 4000)
      frame.style.height = capped + 'px'
      break
    }
  })
}

/**
 * The snippet's own HTML (body only, our wrapper stripped) — what the model
 * wrote. Used for "copy source" and "download .html".
 */
export function htmlPreviewSource(figure: Element): string {
  const srcdoc = figure.querySelector('iframe.html-preview-frame')?.getAttribute('srcdoc') || ''
  const bodyMatch = srcdoc.match(/<body[^>]*>([\s\S]*)<\/body>/i)
  let body = bodyMatch ? bodyMatch[1] : srcdoc
  // Drop the trailing height-reporter script we appended (it ends the body).
  const scriptAt = body.lastIndexOf('<script>')
  if (scriptAt >= 0 && body.indexOf('clawbench-html-preview-height', scriptAt) >= 0) {
    body = body.slice(0, scriptAt)
  }
  return body.trim()
}

/**
 * Render the snippet into a detached, same-origin container and hand it to the
 * shared snapshot engine — the iframe itself cannot be rasterized (an iframe
 * inside an SVG foreignObject does not paint), so copy-as-image captures the
 * snippet's DOM instead.
 *
 * ⚠️ This path renders model-written HTML OUTSIDE the sandbox iframe, so it must
 * not re-open the hole the sandbox exists to close: the snippet goes through
 * DOMPurify first (drops <script>, event handlers like onerror/onload), and any
 * <style> it carries is scoped to the capture container (scopeAppCss) so a
 * `body { display: none }` cannot blank the app while the snapshot runs.
 *
 * The element handed to `capture` is a STATIC inner container, never the
 * off-screen fixed host: the snapshot engine copies each element's computed
 * style into the clone, so capturing a `position: fixed; left: -99999px` node
 * would paint it outside the canvas (a blank image).
 */
export async function captureHtmlPreviewAsImage(
  figure: Element,
  capture: (el: HTMLElement) => Promise<unknown> | void,
): Promise<void> {
  const width = Math.ceil(figure.getBoundingClientRect().width || 0) || 600

  // Pull the snippet's own <style> blocks out BEFORE sanitizing: DOMPurify
  // strips <style> (not in its default allowlist), so sanitizing first loses
  // the whole stylesheet and the capture comes out unstyled. The styles are
  // scoped to the capture container and live in a <style> that is a SIBLING of
  // the captured subtree (computed styles still apply, but it is not part of
  // the image).
  const parsed = document.createElement('div')
  parsed.innerHTML = htmlPreviewSource(figure)
  let scopedCss = ''
  for (const st of Array.from(parsed.querySelectorAll('style'))) {
    scopedCss += scopeAppCss(st.textContent || '', {
      scope: '.html-preview-capture',
      keyframesPrefix: 'hp-',
    })
    st.remove()
  }

  // Sanitize the markup: same trust level as the iframe, just rendered inline.
  const clean = String(DOMPurify.sanitize(parsed.innerHTML, {
    FORBID_TAGS: ['script', 'iframe', 'frame', 'frameset', 'object', 'embed', 'base', 'link', 'meta'],
  }))
  parsed.innerHTML = clean

  const host = document.createElement('div')
  host.style.cssText = 'position:fixed;left:-99999px;top:0;pointer-events:none;'
  const style = document.createElement('style')
  // BASE_CSS carries `body { … }` rules for the iframe document — it must be
  // scoped here too, or it would restyle the app's own <body> while the
  // snapshot runs (a visible layout jump).
  style.textContent = scopeAppCss(BASE_CSS, {
    scope: '.html-preview-capture',
    keyframesPrefix: 'hp-base-',
  }) + '\n' + scopedCss
  const inner = document.createElement('div')
  inner.className = 'html-preview-capture'
  inner.style.cssText = `width:${width}px;padding:12px;box-sizing:border-box;`
  inner.innerHTML = parsed.innerHTML
  host.appendChild(style)
  host.appendChild(inner)
  document.body.appendChild(host)

  // `capture` must be called synchronously (the clipboard write has to happen
  // inside the click gesture), so start it before awaiting anything.
  const pending = capture(inner)
  try {
    await pending
  } finally {
    host.remove()
  }
}
