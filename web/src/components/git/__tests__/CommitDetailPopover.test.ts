import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string, p?: Record<string, unknown>) => (p ? `${k}:${JSON.stringify(p)}` : k), locale: { value: 'en' } }),
  createI18n: () => ({
    global: { locale: { value: 'en' }, t: (k: string) => k },
    install() {},
  }),
}))

const copyTextMock = vi.hoisted(() => vi.fn((_text: string, done?: () => void) => done?.()))
vi.mock('@/utils/clipboard', () => ({ copyText: copyTextMock }))

import { _resetPlatformForTest, _setPlatformForTest } from '@/composables/usePlatformDetect'
import CommitDetailPopover from '@/components/git/CommitDetailPopover.vue'
import {
  clearCommitDetailCache,
  closeCommitDetailPopover,
  commitDetailState,
  openCommitDetailPopover,
  type CommitDetail,
} from '@/composables/useCommitDetailPopover'

function detail(over: Partial<CommitDetail> = {}): CommitDetail {
  return {
    sha: '45b0f9c1a3d2761358e4f0c2b7d9a16e5c3f0d48',
    subject: 'fix(chat): hash chip 对比度',
    body: '第一段\n\n第二段',
    author: '泷泽',
    date: '2026-12-07T09:11:00+08:00',
    refs: ['HEAD', 'main'],
    parents: ['1a2b3c4'],
    isMerge: false,
    files: [
      { path: 'web/src/a.css', type: 'M', added: 18, deleted: 6 },
      { path: 'web/src/b.ts', type: 'A', added: 38, deleted: 0 },
      { path: 'docs/c.md', type: 'D', added: 0, deleted: 8 },
      { path: 'assets/logo.bin', type: 'M', added: 0, deleted: 0, binary: true },
    ],
    totalFiles: 4,
    added: 56,
    deleted: 14,
    ...over,
  }
}

/** A chip-shaped anchor in the document, so placement has a real rect. */
function makeAnchor(sha = 'a3d2761'): HTMLElement {
  const el = document.createElement('span')
  el.className = 'chat-commit-hash'
  el.dataset.commitSha = sha
  el.textContent = sha
  document.body.appendChild(el)
  return el
}

function card(): HTMLElement | null {
  return document.body.querySelector('.commit-detail-pop')
}

/** The drawer shape — the same BottomSheet container the file preview uses. */
function drawer(): HTMLElement | null {
  return document.body.querySelector('.bs-panel.commit-detail-sheet-panel')
}

let fetchMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  _resetPlatformForTest()
  document.body.innerHTML = ''
  closeCommitDetailPopover()
  clearCommitDetailCache()
  copyTextMock.mockClear()
  fetchMock = vi.fn(async () => ({ ok: true, json: async () => detail() }))
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  closeCommitDetailPopover()
  _resetPlatformForTest()
  vi.unstubAllGlobals()
})

async function mountOpen(sha = 'a3d2761') {
  const anchor = makeAnchor()
  const wrapper = mount(CommitDetailPopover, { attachTo: document.body })
  openCommitDetailPopover(anchor, sha)
  await vi.waitFor(() => expect(card()).not.toBeNull())
  await vi.waitFor(() => expect(card()!.textContent).toContain('git.commitDetail.fileCount'))
  return { wrapper, anchor }
}

describe('CommitDetailPopover — content', () => {
  it('shows the commit it was opened for, not a blank card', async () => {
    const { wrapper } = await mountOpen()
    const text = card()!.textContent ?? ''

    expect(text).toContain('a3d2761')
    expect(text).toContain('fix(chat): hash chip 对比度')
    expect(text).toContain('第一段')
    expect(text).toContain('泷泽')
    // Refs render as badges, with HEAD called out.
    expect(card()!.querySelector('.cdp-ref.is-head')?.textContent).toBe('HEAD')
    // Totals and per-file counts.
    expect(text).toContain('+56')
    expect(text).toContain('-14')
    expect(card()!.querySelectorAll('.cdp-file')).toHaveLength(4)
    wrapper.unmount()
  })

  it('mutes the line counts for a binary file instead of printing +0/-0', async () => {
    const { wrapper } = await mountOpen()
    const binaryRow = [...card()!.querySelectorAll('.cdp-file')]
      .find(row => row.textContent?.includes('logo.bin'))

    expect(binaryRow?.querySelector('.cdp-file-num')).toBeNull()
    wrapper.unmount()
  })

  it('marks a merge commit and lists both parents', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => detail({ isMerge: true, parents: ['1a2b3c4', 'd91f0b7'] }),
    })
    const { wrapper } = await mountOpen()

    expect(card()!.textContent).toContain('git.commitDetail.merge')
    expect(card()!.textContent).toContain('1a2b3c4, d91f0b7')
    wrapper.unmount()
  })

  it('caps the file list and says how many are left', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => detail({ totalFiles: 40 }),
    })
    const { wrapper } = await mountOpen()

    expect(card()!.querySelectorAll('.cdp-file')).toHaveLength(4)
    expect(card()!.textContent).toContain('git.commitDetail.moreFiles')
    wrapper.unmount()
  })

  it('explains a failed read instead of showing an empty shell', async () => {
    fetchMock.mockResolvedValueOnce({ ok: false, json: async () => ({}) })
    const anchor = makeAnchor()
    const wrapper = mount(CommitDetailPopover, { attachTo: document.body })

    openCommitDetailPopover(anchor, 'a3d2761')

    await vi.waitFor(() => expect(card()!.textContent).toContain('git.commitDetail.loadFailed'))
    expect(card()!.querySelector('.cdp-foot')).toBeNull()
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — dismissal and actions', () => {
  it('closes on Escape', async () => {
    const { wrapper } = await mountOpen()

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()

    expect(card()).toBeNull()
    wrapper.unmount()
  })

  it('closes when the pointer goes down outside the card', async () => {
    const { wrapper } = await mountOpen()

    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await nextTick()

    expect(card()).toBeNull()
    wrapper.unmount()
  })

  it('closes itself when the chip it is anchored to is gone', async () => {
    const { wrapper, anchor } = await mountOpen()

    anchor.remove()
    window.dispatchEvent(new Event('scroll'))
    await nextTick()
    await nextTick()

    expect(card()).toBeNull()
    wrapper.unmount()
  })

  it('jumps to the commit files from the meta-row action', async () => {
    const { wrapper } = await mountOpen()
    const dispatch = vi.spyOn(window, 'dispatchEvent')

    card()!.querySelector<HTMLButtonElement>('.code-preview-meta .code-preview-btn')!.click()
    await nextTick()

    const navigated = dispatch.mock.calls
      .map(([e]) => e as CustomEvent)
      .find(e => e.type === 'navigate-to-commit')
    expect(navigated?.detail).toEqual({ sha: '45b0f9c1a3d2761358e4f0c2b7d9a16e5c3f0d48' })
    expect(card()).toBeNull()
    dispatch.mockRestore()
    wrapper.unmount()
  })

  it('copies the full SHA, not the abbreviated one on screen', async () => {
    const { wrapper } = await mountOpen()

    card()!.querySelectorAll<HTMLButtonElement>('.cdp-icon-btn')[0].click()
    await nextTick()

    expect(copyTextMock).toHaveBeenCalledWith('45b0f9c1a3d2761358e4f0c2b7d9a16e5c3f0d48', expect.any(Function))
    expect(card()!.querySelector('.cdp-icon-btn.is-done')).not.toBeNull()
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — drawer on touch / narrow screens', () => {
  // A phone-sized viewport, so BottomSheet renders its NARROW bottom drawer
  // rather than the wide centred card it falls back to on a big screen. The
  // wide-screen flag is a module singleton that recomputes on resize, so the
  // width has to be restored for the card tests that follow.
  beforeEach(() => {
    Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true })
    window.dispatchEvent(new Event('resize'))
  })

  afterEach(() => {
    Object.defineProperty(window, 'innerWidth', { value: 1024, configurable: true })
    window.dispatchEvent(new Event('resize'))
  })

  /** Open the overlay in the shape a phone gets. */
  async function mountSheet(sha = 'a3d2761') {
    _setPlatformForTest({ isTouchPrimary: true })
    const anchor = makeAnchor()
    const wrapper = mount(CommitDetailPopover, { attachTo: document.body })
    openCommitDetailPopover(anchor, sha)
    await vi.waitFor(() => expect(drawer()).not.toBeNull())
    await vi.waitFor(() => expect(drawer()!.textContent).toContain('git.commitDetail.fileCount'))
    return { wrapper, anchor }
  }

  it('renders a drawer instead of the floating card', async () => {
    const { wrapper } = await mountSheet()

    expect(drawer()).not.toBeNull()
    expect(card()).toBeNull()
    // The narrow bottom drawer, not the wide centred card: on a phone the
    // drawer slides up from the bottom edge.
    expect(drawer()!.classList.contains('bs-wide-auto')).toBe(false)
    wrapper.unmount()
  })

  it('shows the same commit content the card shows', async () => {
    const { wrapper } = await mountSheet()
    const text = drawer()!.textContent ?? ''

    expect(text).toContain('a3d2761')
    expect(text).toContain('fix(chat): hash chip 对比度')
    expect(text).toContain('第一段')
    expect(drawer()!.querySelectorAll('.cdp-file')).toHaveLength(4)
    wrapper.unmount()
  })

  it('puts the subject in the drawer header and the short SHA first', async () => {
    const { wrapper } = await mountSheet()

    expect(drawer()!.querySelector('.commit-detail-sheet-title')?.textContent).toBe('a3d2761')
    expect(drawer()!.querySelector('.commit-detail-sheet-subject')?.textContent)
      .toContain('fix(chat): hash chip 对比度')
    wrapper.unmount()
  })

  it('leaves dismissal to the drawer rather than double-handling Escape', async () => {
    const { wrapper } = await mountSheet()

    // BottomSheet owns the drawer's own dismissal (overlay tap / header tap /
    // Esc / back gesture). The card's document listeners must stay out of it,
    // or the drawer would be closed twice and the second close would race.
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()

    expect(drawer()).not.toBeNull()
    wrapper.unmount()
  })

  it('jumps to the commit files from the drawer footer', async () => {
    const { wrapper } = await mountSheet()
    const dispatch = vi.spyOn(window, 'dispatchEvent')

    drawer()!.querySelector<HTMLButtonElement>('.fbtn.fbtn-primary')!.click()
    await nextTick()

    const navigated = dispatch.mock.calls
      .map(([e]) => e as CustomEvent)
      .find(e => e.type === 'navigate-to-commit')
    expect(navigated?.detail).toEqual({ sha: '45b0f9c1a3d2761358e4f0c2b7d9a16e5c3f0d48' })
    dispatch.mockRestore()
    wrapper.unmount()
  })

  it('renders no footer bar while the commit is still loading', async () => {
    _setPlatformForTest({ isTouchPrimary: true })
    let resolveFetch: (v: unknown) => void = () => {}
    fetchMock.mockImplementationOnce(() => new Promise((r) => { resolveFetch = r }))
    const anchor = makeAnchor()
    const wrapper = mount(CommitDetailPopover, { attachTo: document.body })

    openCommitDetailPopover(anchor, 'a3d2761')
    await vi.waitFor(() => expect(drawer()).not.toBeNull())

    // An always-present footer slot would leave an empty bar under the
    // skeleton on the narrow drawer.
    expect(drawer()!.querySelector('.bs-footer')).toBeNull()

    resolveFetch({ ok: true, json: async () => detail() })
    await vi.waitFor(() => expect(drawer()!.querySelector('.bs-footer')).not.toBeNull())
    wrapper.unmount()
  })

  it('still copies the full SHA from the drawer', async () => {
    const { wrapper } = await mountSheet()

    drawer()!.querySelector<HTMLButtonElement>('.cdp-icon-btn')!.click()
    await nextTick()

    expect(copyTextMock).toHaveBeenCalledWith('45b0f9c1a3d2761358e4f0c2b7d9a16e5c3f0d48', expect.any(Function))
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — the message body is Markdown', () => {
  it('renders paragraphs, bold, lists and inline code', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => detail({ body: '**重要**\n\n- 一\n- 二\n\n`code`' }),
    })
    const { wrapper } = await mountOpen()

    const body = card()!.querySelector('.cdp-message')!
    expect(body.classList.contains('markdown-body')).toBe(true)
    expect(body.querySelector('strong')?.textContent).toBe('重要')
    expect(body.querySelectorAll('li')).toHaveLength(2)
    expect(body.querySelector('code')?.textContent).toBe('code')
    // The source must not survive as visible text.
    expect(body.textContent).not.toContain('**')
    wrapper.unmount()
  })

  it('keeps a soft-wrapped paragraph on one block, not one line per sentence', async () => {
    // The old plain-text rendering used `white-space: pre-wrap`, which turned
    // every hard newline into a visible line break. Markdown joins them.
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => detail({ body: 'first line\nsecond line' }),
    })
    const { wrapper } = await mountOpen()

    const body = card()!.querySelector('.cdp-message')!
    // One paragraph, no hard break: markdown joins a soft-wrapped line. (The
    // text node keeps the source newline, which the browser renders as a
    // space — a `<br>` is what would make it two visible lines.)
    expect(body.querySelectorAll('p')).toHaveLength(1)
    expect(body.querySelector('br')).toBeNull()
    expect(body.textContent).toContain('first line')
    expect(body.textContent).toContain('second line')
    wrapper.unmount()
  })

  it('keeps a fenced block as code rather than collapsing it into prose', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => detail({ body: '```ts\nconst a = 1\n```' }),
    })
    const { wrapper } = await mountOpen()

    const body = card()!.querySelector('.cdp-message')!
    expect(body.querySelector('pre code')?.textContent).toContain('const a = 1')
    wrapper.unmount()
  })

  it('shows nothing at all when there is no body', async () => {
    fetchMock.mockResolvedValueOnce({ ok: true, json: async () => detail({ body: '' }) })
    const { wrapper } = await mountOpen()

    expect(card()!.querySelector('.cdp-message')).toBeNull()
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — file rows', () => {
  it('splits each file into a name line and a directory line', async () => {
    const { wrapper } = await mountOpen()

    const rows = [...card()!.querySelectorAll('.cdp-file')]
    const css = rows.find(r => r.textContent?.includes('a.css'))!

    // The name is the identifying part and must never be the thing that gets
    // ellipsised — a single path-first line cut exactly there.
    expect(css.querySelector('.cdp-file-name')?.textContent).toBe('a.css')
    expect(css.querySelector('.cdp-file-dir')?.textContent).toBe('web/src')
    // The row is a button now, so its label names the file it opens.
    expect(css.getAttribute('title')).toContain('web/src/a.css')
    wrapper.unmount()
  })

  it('omits the directory line for a root-level file', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => detail({ files: [{ path: 'README.md', type: 'M', added: 1, deleted: 0 }], totalFiles: 1 }),
    })
    const { wrapper } = await mountOpen()

    const row = card()!.querySelector('.cdp-file')!
    expect(row.querySelector('.cdp-file-name')?.textContent).toBe('README.md')
    expect(row.querySelector('.cdp-file-dir')).toBeNull()
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — loading feedback', () => {
  /** Open with a request that stays pending until the test resolves it. */
  async function mountPending() {
    let resolveFetch: (v: unknown) => void = () => {}
    fetchMock.mockImplementationOnce(() => new Promise((r) => { resolveFetch = r as (v: unknown) => void }))
    const anchor = makeAnchor()
    const wrapper = mount(CommitDetailPopover, { attachTo: document.body })
    openCommitDetailPopover(anchor, 'a3d2761')
    await vi.waitFor(() => expect(card()).not.toBeNull())
    return { wrapper, anchor, resolve: (v: unknown) => resolveFetch(v) }
  }

  it('shows a spinner and says it is loading, not just grey bars', async () => {
    const { wrapper, resolve } = await mountPending()

    // Grey placeholder bars alone read as a broken card; the ring + wording
    // are what tell the user the request is actually running.
    expect(card()!.querySelector('.cdp-spinner')).not.toBeNull()
    expect(card()!.textContent).toContain('git.commitDetail.loading')

    resolve({ ok: true, json: async () => detail() })
    await vi.waitFor(() => expect(card()!.querySelector('.cdp-spinner')).toBeNull())
    wrapper.unmount()
  })

  it('marks the chip while its commit is being read, and clears it after', async () => {
    const { wrapper, anchor, resolve } = await mountPending()

    expect(anchor.classList.contains('is-loading')).toBe(true)

    resolve({ ok: true, json: async () => detail() })
    await vi.waitFor(() => expect(anchor.classList.contains('is-loading')).toBe(false))
    wrapper.unmount()
  })

  it('drops the chip marker when the card is dismissed mid-load', async () => {
    const { wrapper, anchor, resolve } = await mountPending()

    closeCommitDetailPopover()
    await nextTick()

    // A chip left spinning forever would claim work that is no longer happening.
    expect(anchor.classList.contains('is-loading')).toBe(false)

    // Settle the request so the test leaves no pending promise behind.
    resolve({ ok: true, json: async () => detail() })
    await Promise.resolve()
    wrapper.unmount()
  })

  it('prefetches on hover so the click does not wait for the request', async () => {
    const anchor = makeAnchor()
    const wrapper = mount(CommitDetailPopover, { attachTo: document.body })

    anchor.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }))
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))

    // The click reuses the request the hover already started: same one fetch,
    // and the card is ready without a skeleton.
    openCommitDetailPopover(anchor, 'a3d2761')
    await vi.waitFor(() => expect(commitDetailState.status).toBe('ready'))

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(card()!.querySelector('.cdp-spinner')).toBeNull()
    wrapper.unmount()
  })

  it('does not prefetch from the git button beside the chip', async () => {
    const btn = document.createElement('button')
    btn.className = 'chat-commit-open-btn'
    btn.dataset.commitSha = 'abc1234'
    document.body.appendChild(btn)
    const wrapper = mount(CommitDetailPopover, { attachTo: document.body })

    btn.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }))
    // Deliberate wait: asserts the ABSENCE of a prefetch (the hover prefetch is
    // debounced), so there is no condition to wait on.
    await new Promise(r => setTimeout(r, 200))

    // That button jumps to the commit instead of opening the card.
    expect(fetchMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — scrolling never moves the card', () => {
  /** Record the card's inline position so a move is observable. */
  function pos() {
    const el = card()!
    return `${el.style.left}|${el.style.top}|${el.style.maxHeight}`
  }

  it('keeps its position when the message list scrolls', async () => {
    const { wrapper } = await mountOpen()
    const before = pos()

    // The anchor scrolls away (its rect changes), the card must not chase it —
    // this is exactly the up-and-down flicker the file quick-preview never had.
    const chat = document.createElement('div')
    document.body.appendChild(chat)
    chat.dispatchEvent(new Event('scroll'))
    window.dispatchEvent(new Event('scroll'))
    await nextTick()
    await nextTick()

    expect(pos()).toBe(before)
    wrapper.unmount()
  })

  it('does not re-place itself when the content arrives', async () => {
    const { wrapper, anchor } = await (async () => {
      // Open with a pending request so the first paint is the skeleton.
      let resolveFetch: (v: unknown) => void = () => {}
      fetchMock.mockImplementationOnce(() => new Promise((r) => { resolveFetch = r as (v: unknown) => void }))
      const anchor = makeAnchor()
      const wrapper = mount(CommitDetailPopover, { attachTo: document.body })
      openCommitDetailPopover(anchor, 'a3d2761')
      await vi.waitFor(() => expect(card()).not.toBeNull())
      const before = card()!.style.left
      resolveFetch({ ok: true, json: async () => detail() })
      await vi.waitFor(() => expect(card()!.querySelector('.cdp-spinner')).toBeNull())
      // Same spot: the card grows downward instead of jumping.
      expect(card()!.style.left).toBe(before)
      return { wrapper, anchor }
    })()

    expect(anchor.isConnected).toBe(true)
    wrapper.unmount()
  })
})

describe('CommitDetailPopover — drag and resize (same mechanics as the file preview)', () => {
  /** jsdom has no layout, so a card rect has to be faked for the drag maths. */
  function fakeRect(el: HTMLElement, rect: { left: number; top: number; width: number; height: number }) {
    el.getBoundingClientRect = () => ({
      ...rect,
      right: rect.left + rect.width,
      bottom: rect.top + rect.height,
      x: rect.left,
      y: rect.top,
      toJSON: () => ({}),
    }) as DOMRect
  }

  async function pointer(type: string, target: EventTarget, init: PointerEventInit = {}) {
    target.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, ...init }))
    await nextTick()
  }

  it('moves the card when the header is dragged', async () => {
    const { wrapper } = await mountOpen()
    const el = card()!
    fakeRect(el, { left: 200, top: 300, width: 720, height: 260 })

    await pointer('pointerdown', el.querySelector('.code-preview-header')!, { clientX: 210, clientY: 310 })
    await pointer('pointermove', window, { clientX: 260, clientY: 360 })
    // One animation frame for the rAF-throttled position update.
    await new Promise(r => requestAnimationFrame(() => r(null)))
    await nextTick()
    await pointer('pointerup', window)

    // The card is now placed by the drag, not by the anchor.
    expect(el.style.left).not.toBe('')
    expect(parseFloat(el.style.left)).toBeGreaterThan(200)
    wrapper.unmount()
  })

  it('does not start a drag from a button inside the header', async () => {
    const { wrapper } = await mountOpen()
    const el = card()!
    fakeRect(el, { left: 200, top: 300, width: 720, height: 260 })
    const before = el.style.left

    await pointer('pointerdown', el.querySelector('.code-preview-header .code-preview-btn')!, { clientX: 210, clientY: 310 })
    await pointer('pointermove', window, { clientX: 400, clientY: 500 })
    await nextTick()

    expect(el.style.left).toBe(before)
    wrapper.unmount()
  })

  it('resizes the card from the corner grip', async () => {
    const { wrapper } = await mountOpen()
    const el = card()!
    fakeRect(el, { left: 100, top: 100, width: 720, height: 300 })

    const grip = el.querySelector('.code-preview-resize-grip')!
    expect(grip).not.toBeNull()
    await pointer('pointerdown', grip, { clientX: 800, clientY: 400 })
    await pointer('pointermove', window, { clientX: 900, clientY: 520 })
    await new Promise(r => requestAnimationFrame(() => r(null)))
    await nextTick()
    await pointer('pointerup', window)

    // An explicit inline size means the user now owns the box.
    expect(el.style.width).not.toBe('')
    expect(el.style.height).not.toBe('')
    expect(el.classList.contains('is-user-sized')).toBe(true)
    wrapper.unmount()
  })

  it('forgets the dragged position and size when it closes', async () => {
    const { wrapper, anchor } = await mountOpen()
    const el = card()!
    fakeRect(el, { left: 100, top: 100, width: 720, height: 300 })
    await pointer('pointerdown', el.querySelector('.code-preview-header')!, { clientX: 110, clientY: 110 })
    await pointer('pointermove', window, { clientX: 300, clientY: 300 })
    await new Promise(r => requestAnimationFrame(() => r(null)))
    await pointer('pointerup', window)

    closeCommitDetailPopover()
    await nextTick()
    expect(card()).toBeNull()

    // Re-opening starts from the anchor again, not from the dropped box.
    openCommitDetailPopover(anchor, 'a3d2761')
    await vi.waitFor(() => expect(card()).not.toBeNull())
    expect(card()!.style.width).toBe('')
    wrapper.unmount()
  })
})
