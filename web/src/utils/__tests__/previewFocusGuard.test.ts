import { afterEach, describe, expect, it, vi } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'
import { installPreviewFocusGuard } from '@/utils/htmlPreview'

/**
 * The guard keeps a previewed document from pulling focus out of the app.
 *
 * The reported defect: a deck opened in the file browser registers
 * `window.addEventListener('blur', () => setTimeout(() => window.focus(), 100))`
 * — sensible for a standalone page, ruinous when it is embedded, because
 * clicking the chat box blurs the frame and the frame then takes the caret back.
 *
 * jsdom has no real focus model, so `hasFocus` is stubbed: what is under test is
 * the gate (only a frame that already has focus may move focus), not jsdom's
 * notion of which document is active.
 */
describe('installPreviewFocusGuard', () => {
  const frames: HTMLIFrameElement[] = []

  afterEach(() => {
    for (const frame of frames.splice(0)) frame.remove()
  })

  /** An iframe plus spies standing in for the realm's native focus entry points. */
  function makeFrame() {
    const iframe = document.createElement('iframe')
    document.body.appendChild(iframe)
    frames.push(iframe)
    const win = iframe.contentWindow!
    const doc = iframe.contentDocument!
    let hasFocus = false
    doc.hasFocus = () => hasFocus
    const windowFocus = vi.fn()
    win.focus = windowFocus
    const elementFocus = vi.fn()
    win.HTMLElement.prototype.focus = elementFocus
    return {
      iframe,
      win,
      doc,
      windowFocus,
      elementFocus,
      setFocus: (v: boolean) => { hasFocus = v },
    }
  }

  it('blocks window.focus() while the frame does not have focus', () => {
    const f = makeFrame()
    const dispose = installPreviewFocusGuard(f.iframe)
    f.win.focus()
    expect(f.windowFocus).not.toHaveBeenCalled()
    dispose()
  })

  it('lets window.focus() through once the frame has focus', () => {
    // A click inside the preview focuses it first, so the page's own focus
    // handling (reclaiming focus from a nested frame, say) must keep working.
    const f = makeFrame()
    const dispose = installPreviewFocusGuard(f.iframe)
    f.setFocus(true)
    f.win.focus()
    expect(f.windowFocus).toHaveBeenCalledTimes(1)
    dispose()
  })

  it('blocks element.focus() while the frame does not have focus', () => {
    // element.focus() steals host focus just like window.focus() does — a page
    // that focuses an input on a timer reproduces the defect on its own.
    const f = makeFrame()
    const dispose = installPreviewFocusGuard(f.iframe)
    const input = f.doc.createElement('input')
    f.doc.body.appendChild(input)
    input.focus()
    expect(f.elementFocus).not.toHaveBeenCalled()
    dispose()
  })

  it('lets element.focus() through when the frame has focus, forwarding options', () => {
    const f = makeFrame()
    const dispose = installPreviewFocusGuard(f.iframe)
    const input = f.doc.createElement('input')
    f.doc.body.appendChild(input)
    f.setFocus(true)
    input.focus({ preventScroll: true })
    expect(f.elementFocus).toHaveBeenCalledTimes(1)
    expect(f.elementFocus.mock.calls[0][0]).toEqual({ preventScroll: true })
    dispose()
  })

  it('restores both entry points on dispose', () => {
    const f = makeFrame()
    const dispose = installPreviewFocusGuard(f.iframe)
    dispose()
    f.win.focus()
    expect(f.windowFocus).toHaveBeenCalledTimes(1)
    const input = f.doc.createElement('input')
    f.doc.body.appendChild(input)
    input.focus()
    expect(f.elementFocus).toHaveBeenCalledTimes(1)
  })

  it('does not clobber a function the page installed itself after the guard', () => {
    // Re-running on every load means a stale disposer may fire after a reload
    // replaced the realm. It must only undo what is still ours.
    const f = makeFrame()
    const dispose = installPreviewFocusGuard(f.iframe)
    const later = vi.fn()
    f.win.focus = later
    dispose()
    f.win.focus()
    expect(later).toHaveBeenCalledTimes(1)
    expect(f.windowFocus).not.toHaveBeenCalled()
  })

  it('is a no-op for a missing or unreachable frame', () => {
    expect(() => installPreviewFocusGuard(null)()).not.toThrow()
  })
})

/**
 * Both HTML preview hosts must arm the guard on load. They build their own
 * iframes (the quick preview card and the full-screen viewer), so a guard wired
 * into only one of them would leave the other stealing focus.
 */
describe('HTML preview hosts wire the focus guard', () => {
  function bodyOf(source: string, signature: string): string {
    const body = source.slice(source.indexOf(signature))
    return body.slice(0, body.indexOf('\n}'))
  }

  it('the quick preview body installs it on every load and disposes it', () => {
    const src = readWebFile('src/components/file/HtmlPreviewBody.vue')
    expect(bodyOf(src, 'function onLoad()')).toContain('installPreviewFocusGuard(iframe)')
    expect(bodyOf(src, 'function disposeAll()')).toContain('disposeFocusGuard?.()')
  })

  it('the full-screen viewer installs it on every load and disposes it', () => {
    const src = readWebFile('src/components/file/FileViewer.vue')
    expect(bodyOf(src, 'function onHtmlPreviewLoad()')).toContain(
      'installPreviewFocusGuard(htmlPreviewRef.value)',
    )
    // Anchored on the scroll-restore teardown: this component has more than one
    // `onBeforeUnmount`, and the edit-mode one is not the preview's.
    const unmount = src.slice(src.indexOf('scrollRestore.dispose()'))
    expect(unmount.slice(0, unmount.indexOf('\n})'))).toContain('disposeHtmlFocusGuard?.()')
  })
})
