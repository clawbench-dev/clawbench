import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { installExternalLinkClick, confirmAndOpenExternalLink } from '@/utils/externalLinkClick'
import { registerLightboxImageOpener } from '@/utils/lightboxOpener'

/**
 * External links are rendered as spans (see markedConfig's `link` renderer) so
 * that a long-press selects the text instead of starting WebView's link gesture.
 * That makes tap handling our responsibility, and the whole point is the
 * ORDERING/capture semantics of a document-level listener — so these tests drive
 * a real listener against real DOM rather than calling the handler directly.
 */

/** Yield the microtask queue (the click handler's work is synchronous+microtask). */
const flushMicrotasks = () => new Promise<void>((r) => queueMicrotask(() => r()))

const mockOpenExternalUrl = vi.fn()
const mockConfirm = vi.fn()
const mockOpenImage = vi.fn()

vi.mock('@/utils/externalLink', () => ({
  openExternalUrl: (url: string) => mockOpenExternalUrl(url),
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockConfirm }),
}))

vi.mock('@/i18n', () => ({
  default: { global: { t: (k: string) => k } },
}))

let dispose: (() => void) | null = null

beforeEach(() => {
  mockOpenExternalUrl.mockReset()
  mockConfirm.mockReset()
  mockOpenImage.mockReset()
  document.body.innerHTML = ''
})

afterEach(() => {
  dispose?.()
  dispose = null
  // The opener is a module singleton; leaving a spy registered would make
  // every later case look like "a viewer is mounted".
  registerLightboxImageOpener(null)
  document.body.innerHTML = ''
})

/** Render a link span into the document and return it. */
function renderSpan(href: string | null = 'https://example.com'): HTMLElement {
  const host = document.createElement('div')
  host.innerHTML = href === null
    ? '<span class="md-external-link" role="link" tabindex="0">no href</span>'
    : `<span class="md-external-link" data-href="${href}" role="link" tabindex="0">${href}</span>`
  document.body.appendChild(host)
  return host.querySelector<HTMLElement>('.md-external-link')!
}

function click(el: Element, opts: MouseEventInit = {}) {
  el.dispatchEvent(new MouseEvent('click', {
    bubbles: true, cancelable: true, button: 0, detail: 1, ...opts,
  }))
}

describe('installExternalLinkClick', () => {
  it('delegates a tap on an unannotated localhost notice with its full URL', () => {
    const href = 'http://127.0.0.1:23456/dashboard/preview/?level=all&lang=zh&s=sample#details'
    const routed: string[] = []
    dispose = installExternalLinkClick(event => {
      const span = (event.target as Element).closest<HTMLElement>('.md-external-link')
      if (!span?.dataset.href) return false
      routed.push(span.dataset.href)
      event.stopPropagation()
      return true
    })
    const link = renderSpan(href)
    const hostClick = vi.fn()
    link.parentElement!.addEventListener('click', hostClick)
    click(link)
    expect(routed).toEqual([href])
    expect(hostClick).not.toHaveBeenCalled()
    expect(mockConfirm).not.toHaveBeenCalled()
  })

  it('still asks before opening when the localhost delegate declines', async () => {
    // App.vue installs a delegate that only claims localhost URLs. Every other
    // external link must keep its normal confirm-then-open path — the delegate
    // returning false must not swallow the tap.
    const delegate = vi.fn().mockReturnValue(false)
    dispose = installExternalLinkClick(delegate)
    const span = renderSpan('https://example.com/ordinary')

    mockConfirm.mockResolvedValue(false)
    click(span)
    await vi.waitFor(() => expect(mockConfirm).toHaveBeenCalled())
    expect(delegate).toHaveBeenCalledTimes(1)
    expect(mockConfirm).toHaveBeenCalledWith('https://example.com/ordinary', expect.any(Object))
  })

  it('asks before opening, and opens only AFTER confirmation', async () => {
    dispose = installExternalLinkClick()
    const span = renderSpan('https://example.com/a')

    // Hold the confirmation open so we can assert nothing has opened yet.
    let resolveConfirm!: (v: boolean) => void
    mockConfirm.mockReturnValue(new Promise<boolean>((r) => { resolveConfirm = r }))

    click(span)
    await vi.waitFor(() => expect(mockConfirm).toHaveBeenCalled())
    // The dialog must have been shown with the URL itself, so the user can see
    // where they are going (and copy it if that was the real intent).
    expect(mockConfirm).toHaveBeenCalledWith('https://example.com/a', expect.any(Object))
    // Still pending: opening here would defeat the confirmation entirely.
    expect(mockOpenExternalUrl, 'must not open while the dialog is open').not.toHaveBeenCalled()

    resolveConfirm(true)
    await vi.waitFor(() => expect(mockOpenExternalUrl).toHaveBeenCalledWith('https://example.com/a'))
  })

  it('does not open when the dialog is cancelled', async () => {
    dispose = installExternalLinkClick()
    const span = renderSpan()

    mockConfirm.mockResolvedValue(false)
    click(span)
    await vi.waitFor(() => expect(mockConfirm).toHaveBeenCalled())
    expect(mockOpenExternalUrl).not.toHaveBeenCalled()
  })

  it('never navigates on the click itself — the page must not be disturbed', () => {
    dispose = installExternalLinkClick()
    const span = renderSpan()

    mockConfirm.mockResolvedValue(false)
    const ev = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    span.dispatchEvent(ev)

    // preventDefault + stopPropagation: a host that still expects an anchor
    // (the local-link guard) must not also act on this tap.
    expect(ev.defaultPrevented).toBe(true)
  })

  it('ignores clicks that are not on an external link', () => {
    dispose = installExternalLinkClick()
    const host = document.createElement('div')
    host.innerHTML = '<span class="other">plain</span>'
    document.body.appendChild(host)

    click(host.querySelector('.other')!)
    expect(mockConfirm).not.toHaveBeenCalled()
  })

  it('ignores a span with no data-href', () => {
    dispose = installExternalLinkClick()
    click(renderSpan(null))
    expect(mockConfirm).not.toHaveBeenCalled()
  })

  it('ignores modified clicks (ctrl/cmd/shift/alt)', () => {
    dispose = installExternalLinkClick()
    const span = renderSpan()

    click(span, { ctrlKey: true })
    click(span, { metaKey: true })
    click(span, { shiftKey: true })
    click(span, { altKey: true })

    expect(mockConfirm).not.toHaveBeenCalled()
  })

  // A localhost URL means "a port on the SERVER" in the App; the system
  // browser resolves it against the DEVICE and shows a dead page. This capture
  // layer runs before the host's own handler, so it must step aside — both for
  // the dialog AND for stopPropagation, or the host never sees the click.
  it('lets localhost spans through to the host handler (no dialog, no stopPropagation)', () => {
    dispose = installExternalLinkClick()
    const host = document.createElement('div')
    host.innerHTML = '<span class="md-external-link" data-href="http://localhost:5173" data-localhost role="link" tabindex="0">http://localhost:5173</span>'
    document.body.appendChild(host)
    const span = host.querySelector<HTMLElement>('.md-external-link')!

    let hostSaw = false
    host.addEventListener('click', () => { hostSaw = true })

    const ev = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0, detail: 1 })
    span.dispatchEvent(ev)

    expect(hostSaw, 'the event must reach the bubble-phase host handler').toBe(true)
    expect(ev.defaultPrevented, 'the capture layer must not consume the click').toBe(false)
    expect(mockConfirm, 'no external-open dialog for a tunnel URL').not.toHaveBeenCalled()
  })

  it('still opens a non-localhost span (marker is specific)', async () => {
    dispose = installExternalLinkClick()
    const span = renderSpan('https://example.com/x')
    mockConfirm.mockResolvedValue(true)
    click(span)
    await vi.waitFor(() => expect(mockConfirm).toHaveBeenCalled())
  })

  it('ignores a click already suppressed by the drag guard', () => {
    dispose = installExternalLinkClick()
    const span = renderSpan()

    // dragClickGuard (installed before this layer) preventDefaults a click that
    // ended a text selection; honouring the flag keeps selecting the URL from
    // opening the dialog.
    const ev = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    ev.preventDefault()
    span.dispatchEvent(ev)

    expect(mockConfirm).not.toHaveBeenCalled()
  })

  it('activates from the keyboard (Enter / Space)', async () => {
    dispose = installExternalLinkClick()
    const span = renderSpan()

    mockConfirm.mockResolvedValue(true)
    span.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await vi.waitFor(() => expect(mockConfirm).toHaveBeenCalled())

    mockConfirm.mockClear()
    span.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true, cancelable: true }))
    await vi.waitFor(() => expect(mockConfirm).toHaveBeenCalled())
  })

  /**
   * `data-href` is NOT covered by DOMPurify's URI allowlist (that inspects
   * `href`/`src` only), and raw HTML in an AI message is a legal markdown token.
   * So a `javascript:` value can reach this listener — the sink must refuse it.
   */
  it('refuses to open a non-external scheme planted in data-href', async () => {
    dispose = installExternalLinkClick()
    const span = renderSpan('javascript:alert(1)')

    mockConfirm.mockResolvedValue(true)
    click(span)

    // No dialog and no navigation: the value never leaves the page.
    await flushMicrotasks()
    expect(mockConfirm).not.toHaveBeenCalled()
    expect(mockOpenExternalUrl).not.toHaveBeenCalled()
  })

  it('refuses data:, file: and other non-external schemes', async () => {
    dispose = installExternalLinkClick()
    mockConfirm.mockResolvedValue(true)

    for (const bad of ['data:text/html,<script>alert(1)</script>', 'file:///etc/passwd', 'vbscript:x']) {
      click(renderSpan(bad))
    }
    await flushMicrotasks()

    expect(mockConfirm).not.toHaveBeenCalled()
    expect(mockOpenExternalUrl).not.toHaveBeenCalled()
  })

  it('stops listening after dispose', () => {
    const off = installExternalLinkClick()
    off()

    click(renderSpan())
    expect(mockConfirm).not.toHaveBeenCalled()
  })
})

/**
 * An image link is content, not a destination: it must be shown in the in-app
 * viewer, without asking about the browser. Anything that is not displayable
 * keeps the confirmation step — leaving the app is the only way to see it.
 */
describe('installExternalLinkClick — image links', () => {
  it('shows an image link in the viewer instead of asking about the browser', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)
    const span = renderSpan('https://example.com/chart.png')

    click(span)

    expect(mockOpenImage).toHaveBeenCalledWith('https://example.com/chart.png')
    expect(mockConfirm, 'no browser dialog for something we can display').not.toHaveBeenCalled()
    expect(mockOpenExternalUrl).not.toHaveBeenCalled()
  })

  it('classifies on the path, so a query string does not hide the extension', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)

    click(renderSpan('https://example.com/chart.svg?raw=1'))

    expect(mockOpenImage).toHaveBeenCalledWith('https://example.com/chart.svg?raw=1')
    expect(mockConfirm).not.toHaveBeenCalled()
  })

  it('still asks for a link the viewer cannot display', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)
    mockConfirm.mockResolvedValue(false)

    click(renderSpan('https://example.com/report.pdf'))

    expect(mockOpenImage).not.toHaveBeenCalled()
    expect(mockConfirm).toHaveBeenCalled()
  })

  it('asks instead of swallowing the click when no viewer is mounted', () => {
    dispose = installExternalLinkClick()
    mockConfirm.mockResolvedValue(false)

    click(renderSpan('https://example.com/chart.png'))

    expect(mockConfirm).toHaveBeenCalledWith('https://example.com/chart.png', expect.any(Object))
  })

  it('consumes the click, so a host handler cannot also act on it', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)
    const span = renderSpan('https://example.com/chart.png')

    const ev = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0, detail: 1 })
    span.dispatchEvent(ev)

    expect(ev.defaultPrevented).toBe(true)
  })

  it('opens from the keyboard too', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)
    const span = renderSpan('https://example.com/chart.png')

    span.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))

    expect(mockOpenImage).toHaveBeenCalledWith('https://example.com/chart.png')
  })

  // `data-href` can be planted by raw HTML in an AI message, and it is not
  // covered by DOMPurify's URI allowlist — so the scheme must be vetted before
  // the value reaches an <img>. A trailing image extension must not be enough.
  it('refuses a planted non-external scheme even with an image extension', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)

    click(renderSpan('javascript:alert(1).png'))

    expect(mockOpenImage).not.toHaveBeenCalled()
    expect(mockConfirm).not.toHaveBeenCalled()
  })

  // localhost means "a port on the server" (tunnel-only); that rule outranks
  // the image rule, and the host's own handler must still see the click.
  it('leaves a localhost image to the tunnel handler', () => {
    dispose = installExternalLinkClick()
    registerLightboxImageOpener(mockOpenImage)
    const host = document.createElement('div')
    host.innerHTML = '<span class="md-external-link" data-href="http://localhost:5173/a.png" data-localhost role="link" tabindex="0">x</span>'
    document.body.appendChild(host)
    let hostSaw = false
    host.addEventListener('click', () => { hostSaw = true })

    click(host.querySelector('.md-external-link')!)

    expect(mockOpenImage).not.toHaveBeenCalled()
    expect(hostSaw).toBe(true)
  })
})

/**
 * The terminal draws its links on an xterm canvas, so the document-level
 * listener above never sees them; the terminal's link provider calls this
 * function directly. It must keep the same two guarantees: ask first, and
 * refuse schemes that are not allowed to leave the app.
 */
describe('confirmAndOpenExternalLink', () => {
  it('asks before opening and opens only after confirmation', async () => {
    mockConfirm.mockResolvedValue(true)

    await confirmAndOpenExternalLink('https://example.com/build')

    expect(mockConfirm).toHaveBeenCalledWith('https://example.com/build', expect.any(Object))
    expect(mockOpenExternalUrl).toHaveBeenCalledWith('https://example.com/build')
  })

  it('does not open when the dialog is cancelled', async () => {
    mockConfirm.mockResolvedValue(false)

    await confirmAndOpenExternalLink('https://example.com/build')

    expect(mockOpenExternalUrl).not.toHaveBeenCalled()
  })

  it('refuses a non-external scheme without even asking', async () => {
    await confirmAndOpenExternalLink('javascript:alert(1)')

    expect(mockConfirm).not.toHaveBeenCalled()
    expect(mockOpenExternalUrl).not.toHaveBeenCalled()
  })
})
