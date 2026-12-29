/**
 * Shared first-page + scroll-more paging state for the project session list
 * and the global session list. Each caller supplies only how to fetch a page
 * (endpoint, filters, ordering) and how to map/store the rows; cursor state,
 * coalescing of concurrent first-page loads, append dedupe and the loading
 * flags live here once.
 */
import { ref } from 'vue'

export interface PagedCursor {
  cursor: string
  cursorId: string
  cursorPinned: number | null
}

export interface PagedPage<T> {
  rows: T[]
  hasMore: boolean
  nextCursor: string
  nextCursorId: string
  nextCursorPinned: number | null
}

export interface UsePagedSessionListOptions<T> {
  fetchPage: (cursor: PagedCursor | null) => Promise<PagedPage<T>>
  keyOf: (item: T) => string
  /** Called after the list is replaced (first page) or appended (more). */
  onPage?: (items: T[], replaced: boolean) => void
  onError?: (err: unknown, replaced: boolean) => void
  /** Project list shows its skeleton only when empty; global list always sets it. */
  loadingOnlyWhenEmpty?: boolean
  /** Project list clears its rows on a first-page failure. */
  clearOnError?: boolean
}

export function usePagedSessionList<T>(options: UsePagedSessionListOptions<T>) {
  const items = ref<T[]>([]) as { value: T[] }
  const loading = ref(false)
  const loadingMore = ref(false)
  const hasMore = ref(false)
  const loaded = ref(false)

  let cursor = ''
  let cursorId = ''
  let cursorPinned: number | null = null
  let inFlightFirst: Promise<void> | null = null
  let rerunRequested = false

  function applyCursor(page: PagedPage<T>) {
    cursor = page.nextCursor || ''
    cursorId = page.nextCursorId || ''
    cursorPinned = page.nextCursorPinned
    hasMore.value = page.hasMore
  }

  function loadFirst(): Promise<void> {
    if (inFlightFirst) {
      rerunRequested = true
      return inFlightFirst
    }
    inFlightFirst = (async () => {
      try {
        do {
          rerunRequested = false
          loading.value = options.loadingOnlyWhenEmpty ? items.value.length === 0 : true
          try {
            const page = await options.fetchPage(null)
            items.value = page.rows
            applyCursor(page)
            loaded.value = true
            options.onPage?.(items.value, true)
          } catch (err) {
            options.onError?.(err, true)
            if (options.clearOnError) {
              items.value = []
              hasMore.value = false
              cursor = ''
              cursorId = ''
              cursorPinned = null
              options.onPage?.(items.value, true)
            }
          } finally {
            loading.value = false
          }
        } while (rerunRequested)
      } finally {
        inFlightFirst = null
      }
    })()
    return inFlightFirst
  }

  async function loadMore(): Promise<void> {
    if (loadingMore.value || !hasMore.value || !cursor || !cursorId) return
    loadingMore.value = true
    try {
      const page = await options.fetchPage({ cursor, cursorId, cursorPinned })
      const seen = new Set(items.value.map(options.keyOf))
      const appended = page.rows.filter((row) => {
        const key = options.keyOf(row)
        if (seen.has(key)) return false
        seen.add(key)
        return true
      })
      items.value = [...items.value, ...appended]
      applyCursor(page)
      options.onPage?.(items.value, false)
    } catch (err) {
      options.onError?.(err, false)
    } finally {
      loadingMore.value = false
    }
  }

  function reset() {
    inFlightFirst = null
    rerunRequested = false
    cursor = ''
    cursorId = ''
    cursorPinned = null
    items.value = []
    loading.value = false
    loadingMore.value = false
    hasMore.value = false
    loaded.value = false
  }

  return { items, loading, loadingMore, hasMore, loaded, loadFirst, loadMore, reset }
}
