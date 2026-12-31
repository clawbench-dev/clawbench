import { describe, expect, it, vi } from 'vitest'
import { usePagedSessionList } from '@/composables/usePagedSessionList'

function page(rows: Array<{ id: string }>, hasMore = false, next = ['', '', null] as [string, string, number | null]) {
  return {
    rows,
    hasMore,
    nextCursor: next[0],
    nextCursorId: next[1],
    nextCursorPinned: next[2],
  }
}

describe('usePagedSessionList', () => {
  it('replaces on first load and appends/dedupes on loadMore', async () => {
    const fetchPage = vi.fn()
      .mockResolvedValueOnce(page([{ id: 'a' }], true, ['t1', 'a', 0]))
      .mockResolvedValueOnce(page([{ id: 'a' }, { id: 'b' }], false))
    const pager = usePagedSessionList({
      fetchPage,
      keyOf: (row: { id: string }) => row.id,
    })
    await pager.loadFirst()
    expect(pager.items.value.map(r => r.id)).toEqual(['a'])
    expect(pager.hasMore.value).toBe(true)
    expect(pager.loaded.value).toBe(true)

    await pager.loadMore()
    expect(pager.items.value.map(r => r.id)).toEqual(['a', 'b'])
    expect(pager.hasMore.value).toBe(false)
    expect(fetchPage).toHaveBeenLastCalledWith({
      cursor: 't1',
      cursorId: 'a',
      cursorPinned: 0,
      cursorSortOrder: null,
      cursorProjectId: null,
      cursorProjectOrder: '',
    })
  })

  it('coalesces concurrent first-page loads into at most two requests', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    const fetchPage = vi.fn()
      .mockReturnValueOnce(new Promise(r => { resolveFirst = r }))
      .mockResolvedValue(page([]))
    const pager = usePagedSessionList({
      fetchPage,
      keyOf: (row: { id: string }) => row.id,
    })
    const a = pager.loadFirst()
    const b = pager.loadFirst()
    resolveFirst(page([], false))
    await Promise.all([a, b])
    expect(fetchPage).toHaveBeenCalledTimes(2)
  })

  it('can clear on first-page error and keeps the list otherwise', async () => {
    const fetchPage = vi.fn()
      .mockRejectedValueOnce(new Error('boom'))
      .mockResolvedValueOnce(page([{ id: 'a' }]))
      .mockRejectedValueOnce(new Error('boom2'))
    const clearPager = usePagedSessionList({
      fetchPage,
      keyOf: (row: { id: string }) => row.id,
      clearOnError: true,
    })
    await clearPager.loadFirst()
    expect(clearPager.items.value).toEqual([])
    expect(clearPager.hasMore.value).toBe(false)

    const keepPager = usePagedSessionList({
      fetchPage: vi.fn()
        .mockResolvedValueOnce(page([{ id: 'a' }]))
        .mockRejectedValueOnce(new Error('boom')),
      keyOf: (row: { id: string }) => row.id,
    })
    await keepPager.loadFirst()
    await keepPager.loadFirst()
    expect(keepPager.items.value.map(r => r.id)).toEqual(['a'])
  })

  it('does not issue loadMore when there is no next page', async () => {
    const fetchPage = vi.fn().mockResolvedValue(page([{ id: 'a' }], false))
    const pager = usePagedSessionList({ fetchPage, keyOf: (row: { id: string }) => row.id })
    await pager.loadFirst()
    fetchPage.mockClear()
    await pager.loadMore()
    expect(fetchPage).not.toHaveBeenCalled()
  })
})
