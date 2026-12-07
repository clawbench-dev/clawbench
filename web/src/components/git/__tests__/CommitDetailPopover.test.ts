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
function makeAnchor(): HTMLElement {
  const el = document.createElement('span')
  el.className = 'chat-commit-hash'
  el.textContent = 'a3d2761'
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

  it('jumps to the commit files from the footer button', async () => {
    const { wrapper } = await mountOpen()
    const dispatch = vi.spyOn(window, 'dispatchEvent')

    card()!.querySelector<HTMLButtonElement>('.cdp-btn.primary')!.click()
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

    drawer()!.querySelector<HTMLButtonElement>('.cdp-btn.primary')!.click()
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
