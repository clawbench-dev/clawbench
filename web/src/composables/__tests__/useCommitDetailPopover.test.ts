import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { _resetPlatformForTest, _setPlatformForTest } from '@/composables/usePlatformDetect'
import {
  clearCommitDetailCache,
  closeCommitDetailPopover,
  commitDetailState,
  fetchCommitDetail,
  handleCommitAnnotationClick,
  openCommitDetailPopover,
  prefetchCommitDetail,
  toggleCommitDetailPopover,
  type CommitDetail,
} from '@/composables/useCommitDetailPopover'

/**
 * The chip in a message and the git button beside it used to do the same thing
 * (jump to the commit). They now split: the chip opens the detail card, the
 * button keeps the jump. These tests drive the shared handler that every
 * rendered-markdown surface calls.
 */

function detailFor(sha: string, over: Partial<CommitDetail> = {}): CommitDetail {
  return {
    sha,
    subject: 'fix: something',
    body: 'body text',
    author: 'Tester',
    date: '2026-12-07T09:11:00+08:00',
    refs: ['HEAD'],
    parents: ['1111111'],
    isMerge: false,
    files: [{ path: 'a.ts', type: 'M', added: 2, deleted: 1 }],
    totalFiles: 1,
    added: 2,
    deleted: 1,
    ...over,
  }
}

function makeChip(sha: string, cls = 'chat-commit-hash'): HTMLElement {
  const el = document.createElement('span')
  el.className = cls
  el.setAttribute('data-commit-sha', sha)
  document.body.appendChild(el)
  return el
}

/** Dispatch a real click at `el` so `event.target` is a live DOM node. */
function clickAt(el: HTMLElement): MouseEvent {
  const ev = new MouseEvent('click', { bubbles: true, cancelable: true })
  el.dispatchEvent(ev)
  return ev
}

let fetchMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  _resetPlatformForTest()
  document.body.innerHTML = ''
  closeCommitDetailPopover()
  clearCommitDetailCache()
  fetchMock = vi.fn(async (url: string) => ({
    ok: true,
    json: async () => detailFor(new URL(url, 'http://x').searchParams.get('sha') as string),
  }))
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  _resetPlatformForTest()
})

describe('handleCommitAnnotationClick', () => {
  it('opens the detail card for a hash chip instead of navigating away', async () => {
    const chip = makeChip('abc1234')
    const dispatch = vi.spyOn(window, 'dispatchEvent')

    expect(handleCommitAnnotationClick(clickAt(chip))).toBe(true)

    expect(commitDetailState.visible).toBe(true)
    expect(commitDetailState.sha).toBe('abc1234')
    expect(commitDetailState.anchorEl).toBe(chip)
    expect(dispatch.mock.calls.some(([e]) => (e as Event).type === 'navigate-to-commit')).toBe(false)
    await vi.waitFor(() => expect(commitDetailState.status).toBe('ready'))
    dispatch.mockRestore()
  })

  it('keeps the jump for the git button beside the chip', () => {
    const btn = makeChip('abc1234', 'chat-commit-open-btn')
    const dispatch = vi.spyOn(window, 'dispatchEvent')

    expect(handleCommitAnnotationClick(clickAt(btn))).toBe(true)

    const navigated = dispatch.mock.calls
      .map(([e]) => e as CustomEvent)
      .find(e => e.type === 'navigate-to-commit')
    expect(navigated?.detail).toEqual({ sha: 'abc1234' })
    expect(commitDetailState.visible).toBe(false)
    dispatch.mockRestore()
  })

  it('closes the card on a second click on the same chip', () => {
    const chip = makeChip('abc1234')
    handleCommitAnnotationClick(clickAt(chip))
    expect(commitDetailState.visible).toBe(true)

    handleCommitAnnotationClick(clickAt(chip))

    expect(commitDetailState.visible).toBe(false)
    expect(commitDetailState.anchorEl).toBeNull()
  })

  it('switches content when another chip is clicked', async () => {
    const first = makeChip('abc1234')
    const second = makeChip('def5678')
    handleCommitAnnotationClick(clickAt(first))
    await vi.waitFor(() => expect(commitDetailState.status).toBe('ready'))

    handleCommitAnnotationClick(clickAt(second))

    expect(commitDetailState.visible).toBe(true)
    expect(commitDetailState.sha).toBe('def5678')
    expect(commitDetailState.anchorEl).toBe(second)
  })

  it('ignores clicks that are not on a commit annotation', () => {
    const span = document.createElement('span')
    expect(handleCommitAnnotationClick(clickAt(span))).toBe(false)
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe('form (card vs drawer)', () => {
  it('opens as a floating card on a wide fine-pointer screen', () => {
    const chip = makeChip('abc1234')

    handleCommitAnnotationClick(clickAt(chip))

    expect(commitDetailState.form).toBe('card')
  })

  it('opens as a drawer on a touch device', () => {
    // Same decision the file quick-preview makes — one implementation, so the
    // two overlays cannot disagree about what a phone is.
    _setPlatformForTest({ isTouchPrimary: true })
    const chip = makeChip('abc1234')

    handleCommitAnnotationClick(clickAt(chip))

    expect(commitDetailState.form).toBe('sheet')
  })

  it('keeps the form it opened with while the window is resized', () => {
    const chip = makeChip('abc1234')
    handleCommitAnnotationClick(clickAt(chip))
    expect(commitDetailState.form).toBe('card')

    // Turning the phone sideways must not turn the card into a drawer under
    // the user's cursor.
    Object.defineProperty(window, 'innerWidth', { value: 400, configurable: true })

    expect(commitDetailState.form).toBe('card')
  })
})

describe('detail loading', () => {
  it('requests each commit once and serves repeats from the cache', async () => {
    const chip = makeChip('abc1234')
    handleCommitAnnotationClick(clickAt(chip))
    await vi.waitFor(() => expect(commitDetailState.status).toBe('ready'))

    closeCommitDetailPopover()
    handleCommitAnnotationClick(clickAt(chip))
    expect(commitDetailState.status).toBe('ready')
    await Promise.resolve()

    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('reports a failed read as an error rather than an empty card', async () => {
    fetchMock.mockResolvedValueOnce({ ok: false, json: async () => ({}) })
    const chip = makeChip('abc1234')

    handleCommitAnnotationClick(clickAt(chip))

    await vi.waitFor(() => expect(commitDetailState.status).toBe('error'))
    expect(commitDetailState.detail).toBeNull()
  })

  it('survives a transport failure', async () => {
    fetchMock.mockRejectedValueOnce(new Error('offline'))

    await expect(fetchCommitDetail('abc1234')).resolves.toBeNull()
  })

  it('refetches after the cache is cleared (project switch)', async () => {
    const first = await fetchCommitDetail('abc1234')
    expect(first?.sha).toBe('abc1234')

    clearCommitDetailCache()
    await fetchCommitDetail('abc1234')

    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('caches the full SHA too, so a short and a full chip share one entry', async () => {
    const short = await fetchCommitDetail('abc1234')
    expect(short).not.toBeNull()
    const full = await fetchCommitDetail('abc1234')
    expect(full).toBe(short)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})

describe('toggleCommitDetailPopover', () => {
  it('opens for a new anchor and closes for the same one', () => {
    const chip = makeChip('abc1234')

    toggleCommitDetailPopover(chip, 'abc1234')
    expect(commitDetailState.visible).toBe(true)

    toggleCommitDetailPopover(chip, 'abc1234')
    expect(commitDetailState.visible).toBe(false)
  })

  it('does not treat a different chip with the same SHA as a toggle', () => {
    const first = makeChip('abc1234')
    const second = makeChip('abc1234')

    openCommitDetailPopover(first, 'abc1234')
    toggleCommitDetailPopover(second, 'abc1234')

    expect(commitDetailState.visible).toBe(true)
    expect(commitDetailState.anchorEl).toBe(second)
  })
})

describe('prefetch', () => {
  it('shares one request between the hover and the click', async () => {
    const chip = makeChip('abc1234')

    prefetchCommitDetail('abc1234')
    // The click lands while the prefetch is still on the wire.
    openCommitDetailPopover(chip, 'abc1234')

    await vi.waitFor(() => expect(commitDetailState.status).toBe('ready'))
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('does nothing for a commit already in the cache', async () => {
    await fetchCommitDetail('abc1234')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    prefetchCommitDetail('abc1234')
    prefetchCommitDetail('abc1234')
    await Promise.resolve()

    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('ignores an empty SHA', () => {
    prefetchCommitDetail('')
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe('chip loading marker', () => {
  it('spins the chip that was clicked and stops when the data lands', async () => {
    const chip = makeChip('abc1234')

    handleCommitAnnotationClick(clickAt(chip))
    expect(chip.classList.contains('is-loading')).toBe(true)

    await vi.waitFor(() => expect(commitDetailState.status).toBe('ready'))
    expect(chip.classList.contains('is-loading')).toBe(false)
  })

  it('does not spin for a cached commit', async () => {
    await fetchCommitDetail('abc1234')
    const chip = makeChip('abc1234')

    handleCommitAnnotationClick(clickAt(chip))

    expect(commitDetailState.status).toBe('ready')
    expect(chip.classList.contains('is-loading')).toBe(false)
  })

  it('stops spinning when the card is closed before the response arrives', async () => {
    const chip = makeChip('abc1234')
    handleCommitAnnotationClick(clickAt(chip))
    expect(chip.classList.contains('is-loading')).toBe(true)

    closeCommitDetailPopover()

    expect(chip.classList.contains('is-loading')).toBe(false)
  })

  it('moves the marker when the user switches to another chip', async () => {
    const first = makeChip('abc1234')
    const second = makeChip('def5678')

    handleCommitAnnotationClick(clickAt(first))
    handleCommitAnnotationClick(clickAt(second))

    expect(first.classList.contains('is-loading')).toBe(false)
    expect(second.classList.contains('is-loading')).toBe(true)
    await vi.waitFor(() => expect(second.classList.contains('is-loading')).toBe(false))
  })
})
