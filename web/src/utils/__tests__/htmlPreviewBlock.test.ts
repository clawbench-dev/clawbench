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

// Copy-as-image re-renders the snippet in a hidden same-origin iframe at the
// same size and clones its root into the app document with computed styles
// inlined. That clone is OUTSIDE the sandbox, so it must not re-open the hole
// the sandbox closes: scripts/event handlers must be stripped, and the snippet
// must keep its styles (the image is "what you see").
describe('captureHtmlPreviewAsImage', () => {
  async function captureOf(srcdoc: string): Promise<HTMLElement> {
    const { captureHtmlPreviewAsImage } = await import('@/utils/htmlPreviewBlock.ts')
    const figure = document.createElement('div')
    figure.className = 'html-preview-figure'
    const iframe = document.createElement('iframe')
    iframe.className = 'html-preview-frame'
    iframe.style.width = '300px'
    iframe.style.height = '200px'
    iframe.setAttribute('srcdoc', srcdoc)
    figure.appendChild(iframe)
    document.body.appendChild(figure)

    let captured: HTMLElement | null = null
    await captureHtmlPreviewAsImage(figure, (el) => { captured = el })
    figure.remove()
    expect(captured).not.toBeNull()
    // The hidden host is removed after the capture settles.
    expect(document.querySelector('iframe[style*="-99999px"]')).toBeNull()
    return captured!
  }

  it('strips scripts, event handlers and javascript: URLs from the captured clone', async () => {
    const captured = await captureOf(
      '<!DOCTYPE html><html><head><style>.mark{color:red}</style></head>'
      + '<body><img src=x onerror="window.__pwn=1">'
      + '<a id="j" href="javascript:window.__pwn=2">x</a>'
      + '<script>window.__pwn=3</script><div class="mark">hi</div></body></html>')

    expect(captured.querySelector('img')?.getAttribute('onerror')).toBeNull()
    expect(captured.querySelector('a#j')?.getAttribute('href')).toBeNull()
    expect(captured.querySelector('script')).toBeNull()
    expect(captured.querySelector('style')).toBeNull()
    expect(captured.textContent).toContain('hi')
  })

  it('inlines the snippet styles onto the clone so the image is what you see', async () => {
    const captured = await captureOf(
      '<!DOCTYPE html><html><head><style>.card{background:#eef;border-radius:20px}</style></head>'
      + '<body><div class="card">hi</div></body></html>')

    const card = captured.querySelector<HTMLElement>('.card')!
    expect(card).not.toBeNull()
    expect(card.style.backgroundColor).toBe('rgb(238, 238, 255)')
    // The clone is clipped to the frame's box so the image matches what the
    // user sees. (jsdom has no layout, so only check that a size was applied.)
    expect(captured.style.width).toMatch(/^\d+px$/)
    expect(captured.style.height).toMatch(/^\d+px$/)
    expect(captured.style.overflow).toBe('hidden')
  })
})
