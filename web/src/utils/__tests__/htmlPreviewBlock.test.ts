import { describe, it, expect, beforeAll } from 'vitest'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer.ts'
import { configureMarkedRenderer } from '@/utils/markedConfig.ts'
import {
  HTML_PREVIEW_FIGURE_CLASS,
  buildHtmlPreviewSrcdoc,
  htmlPreviewSource,
} from '@/utils/htmlPreviewBlock.ts'

// NOTE: jsdom serializes an attribute value without escaping `<` when you read
// `innerHTML` back, so a snippet containing `<img>`/`<svg>` looks mangled in
// jsdom (a real browser escapes it as `&lt;img`). Production is fine — the test
// snippets here stay `<div>`-shaped on purpose so the assertions stay true in
// both environments.
//
// The `html-preview` fenced code block is the model's way to hand the user a
// lightweight HTML snippet to browse: it must render as a sandboxed iframe
// (srcdoc), not as an ordinary code block, and never as live in-page HTML.
describe('html-preview fenced block', () => {
  beforeAll(() => configureMarkedRenderer())

  const fence = '```html-preview\n<div id="demo">hi</div>\n```'

  it('renders the fence as a sandboxed iframe figure, not a code block', () => {
    const html = renderMarkdownHtml(fence)
    expect(html).toContain(HTML_PREVIEW_FIGURE_CLASS)
    const doc = new DOMParser().parseFromString(html, 'text/html')
    const iframe = doc.querySelector('iframe.html-preview-frame')
    expect(iframe).not.toBeNull()
    // Same shell as a code block: header bar with label + copy menu + fullscreen.
    expect(doc.querySelector('.html-preview-header')).not.toBeNull()
    expect(doc.querySelector('.html-preview-label')?.textContent).toBe('html')
    const actions = Array.from(doc.querySelectorAll('.block-copy-menu-item')).map(
      (el) => el.getAttribute('data-action'),
    )
    expect(actions).toEqual([
      'html-preview-copy-code',
      'html-preview-copy-image',
      'html-preview-download',
    ])
    expect(doc.querySelector('.html-preview-landscape-btn')).not.toBeNull()
    // Sandbox allows scripts only (opaque origin — cannot touch the app).
    expect(iframe!.getAttribute('sandbox')).toBe('allow-scripts')
    expect(iframe!.getAttribute('srcdoc')).toContain('<div id="demo">hi</div>')
    // The raw <pre> must be gone (it is not an ordinary code block).
    expect(doc.querySelector('pre.html-preview-block')).toBeNull()
  })

  it('does not treat an ordinary html fence as an inline preview', () => {
    const html = renderMarkdownHtml('```html\n<div>x</div>\n```')
    const doc = new DOMParser().parseFromString(html, 'text/html')
    expect(doc.querySelector('iframe.html-preview-frame')).toBeNull()
    expect(doc.querySelector('pre code')).not.toBeNull()
  })

  it('keeps the raw <pre> while streaming (ready = false)', () => {
    const html = renderMarkdownHtml(fence, { skipEnhancements: true, unresolvedLocalImages: true })
    const doc = new DOMParser().parseFromString(html, 'text/html')
    expect(doc.querySelector('iframe.html-preview-frame')).toBeNull()
    expect(doc.querySelector('pre.html-preview-block')).not.toBeNull()
  })

  it('builds a srcdoc with base styles, the snippet verbatim and a height reporter', () => {
    const srcdoc = buildHtmlPreviewSrcdoc('<h1>Hello</h1>')
    expect(srcdoc).toContain('<h1>Hello</h1>')
    expect(srcdoc).toContain('<style>')
    expect(srcdoc).toContain('postMessage')
  })

  it('extracts the snippet source back out of the figure', () => {
    const html = renderMarkdownHtml(fence)
    const doc = new DOMParser().parseFromString(html, 'text/html')
    const figure = doc.querySelector('.' + HTML_PREVIEW_FIGURE_CLASS)!
    const source = htmlPreviewSource(figure)
    expect(source).toBe('<div id="demo">hi</div>')
  })

  it('leaves a normal markdown document untouched', () => {
    const html = renderMarkdownHtml('# Title\n\ntext')
    expect(html).toContain('<h1')
    expect(html).not.toContain(HTML_PREVIEW_FIGURE_CLASS)
  })
})

// The capture path renders model HTML OUTSIDE the sandbox iframe, so it must
// not re-open the hole: DOMPurify strips scripts/event handlers, and the
// snippet's own <style> is scoped to the capture container (a bare
// `body { display: none }` must not blank the app).
describe('captureHtmlPreviewAsImage safety', () => {
  it('sanitizes and scopes the snippet before handing it to the snapshot engine', async () => {
    const { captureHtmlPreviewAsImage } = await import('@/utils/htmlPreviewBlock.ts')
    const figure = document.createElement('div')
    figure.className = 'html-preview-figure'
    const iframe = document.createElement('iframe')
    iframe.className = 'html-preview-frame'
    iframe.setAttribute('srcdoc',
      '<!DOCTYPE html><html><head><style>body{display:none}</style></head>'
      + '<body><img src=x onerror="window.__pwn=1"><div class="mark">hi</div></body></html>')
    figure.appendChild(iframe)
    document.body.appendChild(figure)

    let captured: HTMLElement | null = null
    await captureHtmlPreviewAsImage(figure, (el) => { captured = el })

    expect(captured).not.toBeNull()
    // Sanitized: no event handler, no inline <style> inside the captured tree.
    expect(captured!.querySelector('img')?.getAttribute('onerror')).toBeNull()
    expect(captured!.querySelector('style')).toBeNull()
    expect(captured!.textContent).toContain('hi')
    // The host is removed after the capture settles.
    expect(document.querySelector('.html-preview-capture')).toBeNull()
    figure.remove()
  })

  it('keeps the snippet stylesheet scoped to the capture container', async () => {
    // Regression: DOMPurify drops <style>, so sanitizing before pulling the
    // styles out lost all of the snippet's CSS and the image came out unstyled.
    const { captureHtmlPreviewAsImage } = await import('@/utils/htmlPreviewBlock.ts')
    const figure = document.createElement('div')
    figure.className = 'html-preview-figure'
    const iframe = document.createElement('iframe')
    iframe.className = 'html-preview-frame'
    iframe.setAttribute('srcdoc', buildHtmlPreviewSrcdoc(
      '<!DOCTYPE html><html><head><style>.card{background:#eef;border-radius:20px}</style></head>'
      + '<body><div class="card">hi</div></body></html>'))
    figure.appendChild(iframe)
    document.body.appendChild(figure)

    let captured: HTMLElement | null = null
    await captureHtmlPreviewAsImage(figure, (el) => { captured = el })

    const styleText = captured!.parentElement?.querySelector('style')?.textContent || ''
    expect(styleText).toContain('.html-preview-capture .card{background:#eef;border-radius:20px}')
    figure.remove()
  })
})
