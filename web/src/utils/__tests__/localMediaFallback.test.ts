import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  applyMediaMissingFallback,
  installLocalMediaFallback,
  uninstallLocalMediaFallback,
  mediaPathFromSrc,
  MEDIA_SETTLED_ATTR,
} from '@/utils/localMediaFallback'
import { gt } from '@/composables/useLocale'

// The placeholder is the shared MediaLoadError component, mounted imperatively
// (this module runs on v-html surfaces with no Vue app instance). Assertions
// therefore go through the real i18n instance rather than a stubbed key — a
// missing key would render the key itself and must not pass.
const LOAD_FAILED = gt('media.loadFailed')
/**
 * The placeholder's class, spelled out rather than imported. It is the shared
 * component's root class, so a literal here fails if either side renames it —
 * an imported constant would silently follow the rename and keep passing.
 */
const MEDIA_MISSING_CLASS = 'media-load-error'

/** Build the figure markup the media-block factory produces for a local image. */
function figure(src: string): string {
  return `<div class="image-block-wrapper"><div class="image-block-header">`
    + `<button class="image-block-view-btn"></button></div>`
    + `<span class="lightbox-img-wrap"><img class="chat-img lightbox-img" src="${src}"></span></div>`
}

describe('mediaPathFromSrc', () => {
  it('extracts the target query param', () => {
    expect(mediaPathFromSrc('/api/fs/thumb?target=img/logo.png&w=1200')).toBe('img/logo.png')
    expect(mediaPathFromSrc('/api/fs/raw/?target=/tmp/chart.png')).toBe('/tmp/chart.png')
  })

  it('extracts the path suffix of the relative form', () => {
    expect(mediaPathFromSrc('/api/fs/raw/docs/diagram.png')).toBe('docs/diagram.png')
    // Percent-encoded non-ASCII segments are decoded for display.
    expect(mediaPathFromSrc('/api/fs/raw/%E4%B8%AD%E6%96%87/a.png')).toBe('中文/a.png')
  })

  it('falls back to the URL path for srcs the pipeline has not rewritten', () => {
    // Streaming: the src is still the raw markdown destination.
    expect(mediaPathFromSrc('docs/img/a.png')).toBe('docs/img/a.png')
    // Remote failure: the last path segment is the only name available.
    expect(mediaPathFromSrc('https://example.com/img/a.png?x=1')).toBe('img/a.png')
  })

  it('returns an empty string when nothing can be derived', () => {
    expect(mediaPathFromSrc('')).toBe('')
    // Inline bytes have no filename — the placeholder must not print base64.
    expect(mediaPathFromSrc('data:image/png;base64,AAAA')).toBe('')
    expect(mediaPathFromSrc('blob:https://example.com/abcd')).toBe('')
  })
})

describe('applyMediaMissingFallback', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
  })

  it('replaces a failed local image with a labelled placeholder', () => {
    document.body.innerHTML = figure('/api/fs/raw/docs/diagram.png')
    const img = document.querySelector('img') as HTMLImageElement

    expect(applyMediaMissingFallback(img)).toBe(true)

    // The <img> is hidden, not removed, so the fallback stays reversible.
    expect(img.classList.contains('local-media-hidden')).toBe(true)
    expect(img.getAttribute('data-media-missing')).toBe('1')

    const ph = document.querySelector(`.${MEDIA_MISSING_CLASS}`)
    expect(ph).not.toBeNull()
    // The failure is explained AND names the file the reader expected.
    expect(ph!.textContent).toContain(LOAD_FAILED)
    expect(ph!.textContent).toContain('diagram.png')
    // The placeholder is the shared component, not a bespoke DOM blob — that is
    // what keeps this path and the Vue media surfaces visually identical.
    expect(ph!.classList.contains('media-load-error')).toBe(true)
    expect(ph!.querySelector('.media-load-error-icon')).not.toBeNull()
  })

  it('hides the figure toolbar, which would open a lightbox onto nothing', () => {
    document.body.innerHTML = figure('/api/fs/raw/a.png')
    const img = document.querySelector('img') as HTMLImageElement
    applyMediaMissingFallback(img)

    expect(document.querySelector('.image-block-wrapper')!.classList.contains('image-block-missing')).toBe(true)
  })

  it('is idempotent — a repeated error does not stack placeholders', () => {
    document.body.innerHTML = figure('/api/fs/raw/a.png')
    const img = document.querySelector('img') as HTMLImageElement

    expect(applyMediaMissingFallback(img)).toBe(true)
    expect(applyMediaMissingFallback(img)).toBe(false)

    expect(document.querySelectorAll(`.${MEDIA_MISSING_CLASS}`)).toHaveLength(1)
  })

  it('gives a failed remote image the same card instead of the browser glyph', () => {
    // A remote URL has no local file to name, but the broken glyph is the same
    // ugly gap — the placeholder is for every failing content image.
    document.body.innerHTML = figure('https://example.com/a.png')
    const img = document.querySelector('img') as HTMLImageElement

    expect(applyMediaMissingFallback(img)).toBe(true)
    expect(img.classList.contains('local-media-hidden')).toBe(true)

    const ph = document.querySelector(`.${MEDIA_MISSING_CLASS}`)!
    expect(ph.textContent).toContain(LOAD_FAILED)
    expect(ph.textContent).toContain('a.png')
  })

  it('uses the quiet variant while the message is still streaming', () => {
    // Streaming: the local path has not been resolved yet, so "failed" would be
    // a verdict on something that was never properly tried. The card keeps the
    // icon and the name but drops the verdict text.
    document.body.innerHTML = `<div class="chat-message" data-streaming="true">${figure('docs/a.png')}</div>`
    const img = document.querySelector('img') as HTMLImageElement

    expect(applyMediaMissingFallback(img)).toBe(true)

    const ph = document.querySelector(`.${MEDIA_MISSING_CLASS}`)!
    expect(ph.classList.contains('media-load-error--streaming')).toBe(true)
    expect(ph.querySelector('.media-load-error-text')).toBeNull()
    expect(ph.querySelector('.media-load-error-name')!.textContent).toBe('a.png')
  })

  it('uses the labelled card once the turn has settled', () => {
    // Same src, no streaming marker: the request was made properly and failed.
    document.body.innerHTML = `<div class="chat-message">${figure('docs/a.png')}</div>`
    const img = document.querySelector('img') as HTMLImageElement

    applyMediaMissingFallback(img)

    const ph = document.querySelector(`.${MEDIA_MISSING_CLASS}`)!
    expect(ph.classList.contains('media-load-error--streaming')).toBe(false)
    expect(ph.querySelector('.media-load-error-text')!.textContent).toBe(LOAD_FAILED)
  })

  it('restores the image if it later loads successfully', async () => {
    // The file may be created after the message rendered (a turn names a file
    // before writing it, or the user fixes it). useMediaWatch bumps the ?t=
    // version and the browser retries — the fallback must then stand down.
    document.body.innerHTML = figure('/api/fs/raw/later.png')
    const img = document.querySelector('img') as HTMLImageElement
    applyMediaMissingFallback(img)

    img.dispatchEvent(new Event('load'))

    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
    expect(img.classList.contains('local-media-hidden')).toBe(false)
    expect(img.hasAttribute('data-media-missing')).toBe(false)
    expect(document.querySelector('.image-block-wrapper')!.classList.contains('image-block-missing')).toBe(false)
  })

  it('leaves no orphaned placeholder node behind after recovery', () => {
    // The placeholder is a mounted Vue component, so restoring the image must
    // UNMOUNT it, not merely detach its element — a leaked component instance
    // (and its DOM) would accumulate on every rewrite of the file.
    // The host is inserted next to the <img>, inside `.lightbox-img-wrap`.
    document.body.innerHTML = figure('/api/fs/raw/later.png')
    const img = document.querySelector('img') as HTMLImageElement
    applyMediaMissingFallback(img)

    const cell = document.querySelector('.lightbox-img-wrap')!
    expect(cell.childElementCount, 'img + placeholder host').toBe(2)
    // Hold the host itself: after removal it is detached, so asserting on the
    // tree would pass even if the component were never unmounted.
    const host = cell.children[1] as HTMLElement
    expect(host.querySelector('.media-load-error')).not.toBeNull()

    img.dispatchEvent(new Event('load'))

    // Back to just the <img>, and the host is EMPTY — proving `render(null, …)`
    // ran rather than the element merely being detached.
    expect(cell.childElementCount).toBe(1)
    expect(host.childElementCount, 'placeholder component must be unmounted').toBe(0)
    expect(host.textContent).toBe('')
  })

  it('escapes a file name that looks like markup', () => {
    // The placeholder is built with textContent, never innerHTML, so a crafted
    // src cannot inject nodes into the conversation.
    document.body.innerHTML = figure('/api/fs/raw/%3Cimg%20src%3Dx%20onerror%3Dalert(1)%3E.png')
    const img = document.querySelector('img') as HTMLImageElement
    applyMediaMissingFallback(img)

    const ph = document.querySelector(`.${MEDIA_MISSING_CLASS}`)!
    expect(ph.querySelector('img')).toBeNull()
    expect(ph.textContent).toContain('<img src=x onerror=alert(1)>.png')
  })
})

describe('installLocalMediaFallback', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    uninstallLocalMediaFallback()
  })
  afterEach(() => {
    uninstallLocalMediaFallback()
  })

  it('catches a resource error on a content image (capture phase)', () => {
    // Resource errors do not bubble, so the listener must be installed in the
    // capture phase; a bubbling one would never fire.
    installLocalMediaFallback()
    document.body.innerHTML = figure('/api/fs/raw/missing.png')
    const img = document.querySelector('img') as HTMLImageElement

    img.dispatchEvent(new Event('error'))

    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).not.toBeNull()
  })

  it('ignores an <img> that is not content media (no lightbox-img marker)', () => {
    // The file manager's own thumbnails have a component-level @error that
    // falls back to a type icon; two fallbacks must not fight over them.
    installLocalMediaFallback()
    document.body.innerHTML = '<img src="/api/fs/thumb?target=a.png&w=80">'
    const img = document.querySelector('img') as HTMLImageElement

    img.dispatchEvent(new Event('error'))

    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
  })

  it('catches a bare <img> inside a streaming message (no marker class yet)', () => {
    // Streaming renders skip the enhancement block — the one that stamps
    // `lightbox-img` — so the marker is absent for the whole turn. The picture
    // is content all the same, and it is exactly the one that 404s (the local
    // path is not resolved until the message settles).
    installLocalMediaFallback()
    document.body.innerHTML = '<div class="chat-message" data-streaming="true"><p><img src="docs/a.png"></p></div>'
    const img = document.querySelector('img') as HTMLImageElement

    img.dispatchEvent(new Event('error'))

    const ph = document.querySelector(`.${MEDIA_MISSING_CLASS}`)
    expect(ph).not.toBeNull()
    expect(ph!.classList.contains('media-load-error--streaming')).toBe(true)
  })

  it('is idempotent and uninstall stops handling', () => {
    const first = installLocalMediaFallback()
    installLocalMediaFallback() // second install must be a no-op

    document.body.innerHTML = figure('/api/fs/raw/a.png')
    const img = document.querySelector('img') as HTMLImageElement
    img.dispatchEvent(new Event('error'))
    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).not.toBeNull()

    // After teardown a new failure must not be handled.
    first()
    document.body.innerHTML = figure('/api/fs/raw/b.png')
    ;(document.querySelector('img') as HTMLImageElement).dispatchEvent(new Event('error'))
    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
  })
})

describe('streaming re-render (placeholder must not flicker)', () => {
  // A streaming turn rewrites its block through `v-html` on every chunk, so the
  // placeholder built for the previous frame is destroyed and the next chunk
  // inserts a brand-new <img>. The observations below are the invariant that
  // keeps Android WebView (and any slow renderer) from blinking: the placeholder
  // comes back in the same microtask, before the frame is painted.
  const flushMutations = () => new Promise<void>((resolve) => queueMicrotask(() => queueMicrotask(() => resolve())))

  let host: HTMLElement

  beforeEach(() => {
    uninstallLocalMediaFallback()
    document.body.innerHTML = ''
    host = document.createElement('div')
    host.className = 'chat-message'
    host.setAttribute('data-streaming', 'true')
    document.body.appendChild(host)
  })
  afterEach(() => {
    uninstallLocalMediaFallback()
  })

  /** One `v-html` write for the next streaming chunk. */
  const nextChunk = (markup: string) => { host.innerHTML = markup }

  it('re-applies the placeholder to the replacement <img> without a second error', async () => {
    installLocalMediaFallback()
    nextChunk('<p><img src="https://example.com/a.png"></p>')
    ;(host.querySelector('img') as HTMLImageElement).dispatchEvent(new Event('error'))
    expect(host.querySelectorAll(`.${MEDIA_MISSING_CLASS}`)).toHaveLength(1)

    nextChunk('<p><img src="https://example.com/a.png"></p>')
    const replacement = host.querySelector('img') as HTMLImageElement
    // The new node has not fired `error` (and in jsdom never would) — the
    // placeholder has to come from the remembered failure alone.
    await flushMutations()

    expect(replacement.getAttribute('data-media-missing')).toBe('1')
    expect(replacement.classList.contains('local-media-hidden')).toBe(true)
    // Exactly one card, in the same place: not zero (the gap that flickers) and
    // not two (a stacked duplicate).
    expect(host.querySelectorAll(`.${MEDIA_MISSING_CLASS}`)).toHaveLength(1)
    expect(replacement.nextElementSibling!.querySelector(`.${MEDIA_MISSING_CLASS}`)).not.toBeNull()
  })

  it('keeps the quiet streaming variant on the re-applied card', async () => {
    installLocalMediaFallback()
    nextChunk('<p><img src="https://example.com/a.png"></p>')
    ;(host.querySelector('img') as HTMLImageElement).dispatchEvent(new Event('error'))

    nextChunk('<p><img src="https://example.com/a.png"></p>')
    await flushMutations()

    const ph = host.querySelector(`.${MEDIA_MISSING_CLASS}`)!
    expect(ph.classList.contains('media-load-error--streaming')).toBe(true)
    expect(ph.querySelector('.media-load-error-text')).toBeNull()
  })

  it('does not touch an image whose src has not failed', async () => {
    installLocalMediaFallback()
    nextChunk('<p><img src="https://example.com/broken.png"><img src="https://example.com/other.png"></p>')
    ;(host.querySelector('img') as HTMLImageElement).dispatchEvent(new Event('error'))

    nextChunk('<p><img src="https://example.com/other.png"></p>')
    await flushMutations()

    const img = host.querySelector('img') as HTMLImageElement
    expect(img.hasAttribute('data-media-missing')).toBe(false)
    expect(host.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
  })

  it('lets a settled message retry the resolved URL', async () => {
    // After the turn ends the pipeline rewrites local paths into served URLs.
    // Pre-applying the old failure there would hide an image that is about to
    // load, so the memory is only consulted inside a streaming message.
    installLocalMediaFallback()
    nextChunk('<p><img src="docs/a.png"></p>')
    ;(host.querySelector('img') as HTMLImageElement).dispatchEvent(new Event('error'))

    host.removeAttribute('data-streaming')
    nextChunk('<p><img src="/api/fs/raw/docs/a.png"></p>')
    await flushMutations()

    const img = host.querySelector('img') as HTMLImageElement
    expect(img.hasAttribute('data-media-missing')).toBe(false)
    expect(host.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
  })

  it('forgets a failure once the image loads, so later chunks do not hide it', async () => {
    installLocalMediaFallback()
    nextChunk('<p><img src="https://example.com/later.png"></p>')
    const img = host.querySelector('img') as HTMLImageElement
    img.dispatchEvent(new Event('error'))
    expect(host.querySelector(`.${MEDIA_MISSING_CLASS}`)).not.toBeNull()

    // The file was written mid-turn: the browser retried and succeeded.
    img.dispatchEvent(new Event('load'))
    expect(host.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()

    nextChunk('<p><img src="https://example.com/later.png"></p>')
    await flushMutations()

    expect((host.querySelector('img') as HTMLImageElement).hasAttribute('data-media-missing')).toBe(false)
    expect(host.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
  })

  it('paints the quiet card for a parked destination, with no request at all', async () => {
    // The streaming pipeline never puts an unresolved local path in `src` (see
    // mediaSrc.ts) — there is no request to wait for, so the card must appear
    // without any `error` event, on the very first chunk.
    installLocalMediaFallback()
    nextChunk('<p><img data-local-src="docs/chart.png" alt="图"></p>')
    await flushMutations()

    const img = host.querySelector('img') as HTMLImageElement
    expect(img.hasAttribute('src'), 'no src → no request').toBe(false)
    expect(img.classList.contains('local-media-hidden')).toBe(true)

    const ph = host.querySelector(`.${MEDIA_MISSING_CLASS}`)!
    expect(ph.classList.contains('media-load-error--streaming')).toBe(true)
    expect(ph.querySelector('.media-load-error-name')!.textContent).toBe('chart.png')
  })

  it('re-parks on every chunk without stacking cards', async () => {
    installLocalMediaFallback()
    for (let i = 0; i < 3; i++) {
      nextChunk(`<p>chunk ${i}<img data-local-src="docs/chart.png"></p>`)
      await flushMutations()
    }

    expect(host.querySelectorAll(`.${MEDIA_MISSING_CLASS}`)).toHaveLength(1)
    expect((host.querySelector('img') as HTMLImageElement).hasAttribute('src')).toBe(false)
  })
})

describe('pending media placeholder (data-media-settled)', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    uninstallLocalMediaFallback()
  })
  afterEach(() => {
    uninstallLocalMediaFallback()
  })

  it('stamps a load, which is what ends the pending state', () => {
    // The stylesheet shows the shimmer while `data-media-settled` is ABSENT, so
    // this attribute is the whole transition — nothing else can express it,
    // because `load` is a DOM event and no render pipeline sees it.
    installLocalMediaFallback()
    document.body.innerHTML = figure('/api/fs/raw/a.png')
    const img = document.querySelector('img') as HTMLImageElement
    expect(img.hasAttribute(MEDIA_SETTLED_ATTR)).toBe(false)

    img.dispatchEvent(new Event('load'))

    expect(img.getAttribute(MEDIA_SETTLED_ATTR)).toBe('1')
  })

  it('stamps every <img>, not just content media', () => {
    // The attribute is document-wide on purpose: the surface whitelist lives in
    // media-block.css, and keeping a second copy here is how the two drift.
    // Nothing styles a non-content image by it, so stamping is harmless.
    installLocalMediaFallback()
    document.body.innerHTML = '<img src="/api/fs/thumb?target=a.png&w=80">'
    const img = document.querySelector('img') as HTMLImageElement

    img.dispatchEvent(new Event('load'))

    expect(img.getAttribute(MEDIA_SETTLED_ATTR)).toBe('1')
  })

  it('catches an image that finished before the listener existed', () => {
    // `load` fires once. An image that finished decoding before this module ran
    // — a cached image painted on the first render — would never be stamped and
    // would keep the placeholder for the rest of the session.
    document.body.innerHTML = figure('/api/fs/raw/cached.png')
    const img = document.querySelector('img') as HTMLImageElement
    Object.defineProperty(img, 'complete', { value: true, configurable: true })
    Object.defineProperty(img, 'naturalWidth', { value: 64, configurable: true })

    installLocalMediaFallback()

    expect(img.getAttribute(MEDIA_SETTLED_ATTR)).toBe('1')
  })

  it('does not treat a src-less or never-decoded image as settled', () => {
    // jsdom reports `complete === true` for both, so `complete` alone would mark
    // them settled — and a failed image would lose its placeholder.
    document.body.innerHTML = '<img class="lightbox-img">'
    const img = document.querySelector('img') as HTMLImageElement
    Object.defineProperty(img, 'complete', { value: true, configurable: true })
    Object.defineProperty(img, 'naturalWidth', { value: 0, configurable: true })

    installLocalMediaFallback()

    expect(img.hasAttribute(MEDIA_SETTLED_ATTR)).toBe(false)
  })

  it('a recovered image is stamped settled after the fallback stands down', () => {
    // The fallback hides the <img> and inserts a card. When the file appears the
    // card must go AND the pending shimmer must not come back in its place.
    installLocalMediaFallback()
    document.body.innerHTML = figure('/api/fs/raw/later.png')
    const img = document.querySelector('img') as HTMLImageElement
    img.dispatchEvent(new Event('error'))
    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).not.toBeNull()

    img.dispatchEvent(new Event('load'))

    expect(img.getAttribute(MEDIA_SETTLED_ATTR)).toBe('1')
    expect(img.hasAttribute('data-media-missing')).toBe(false)
    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).toBeNull()
  })

  it('a remote failure also ends the pending state and gets the card', () => {
    // Leaving the shimmer on would promise a load that is never coming; the
    // card is what replaces the browser's broken glyph for remote media too.
    installLocalMediaFallback()
    document.body.innerHTML = figure('https://example.com/a.png')
    const img = document.querySelector('img') as HTMLImageElement

    img.dispatchEvent(new Event('error'))

    expect(img.getAttribute(MEDIA_SETTLED_ATTR)).toBe('1')
    expect(document.querySelector(`.${MEDIA_MISSING_CLASS}`)).not.toBeNull()
  })
})
