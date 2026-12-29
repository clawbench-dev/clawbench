import { reactive, onUnmounted } from 'vue'
import { appLog } from '@/utils/appLog'
import { localConfig, setLocalConfig } from '@/composables/useSettingsConfig'

export interface MatchRange {
  start: number
  end: number
}

export interface ChunkHit {
  chunk_id: number
  chunk_text: string
  match_positions: MatchRange[]
  score: number
  role: string
  message_id: number
  /**
   * The group-chat speaker (member row id) that produced this chunk's message,
   * or absent for a single-agent message. Resolved to a display name via the
   * owning session's group_members roster.
   */
  agent_id?: string
  created_at: string
}

export interface SessionSearchResult {
  session_id: string
  session_title: string
  score: number
  backend: string
  project_path: string
  archived: boolean
  created_at: string
  match_count: number
  chunks: ChunkHit[]
  /** Raw stored value: 'chat' | 'scheduled'. Drives the type badge. */
  session_type: string
  /** The session's title matched the query, not just its message content. */
  title_match: boolean
  /** Rune offsets into session_title, for highlighting the matched words. */
  title_match_positions?: MatchRange[]
  /**
   * Matched on the title alone, so there are no chunks to show. The detail view
   * lazily fetches the first message instead, exactly as browse mode does.
   */
  title_only: boolean
  /**
   * Active-member preview for a group-chat row, mirroring the session list's
   * stacked avatars. Absent for 1:1 and task sessions.
   */
  group_members?: GroupMemberPreview[]
  /**
   * Group member row id → display name, INCLUDING currently disabled members.
   * Resolves a chunk's `agent_id` to a speaker name in the detail view (a disabled
   * member's past speech must still resolve to their own name). Absent for 1:1
   * and task sessions.
   */
  group_speakers?: Record<string, string>
  /**
   * The run + node execution a workflow NODE session (session_type =
   * 'workflow_node') belongs to. A node session is hidden and cannot be opened
   * as a plain chat, so the drawer jumps to this run and opens that node's view
   * instead. Absent for every other session type.
   */
  workflow_target?: WorkflowNodeTarget
}

/** The run/node a workflow NODE session belongs to (see SessionSearchResult). */
export interface WorkflowNodeTarget {
  run_session_id: string
  node_id: string
  node_name?: string
  exec_id?: string
  run_archived?: boolean
}

/** A compact preview of one active group member (see model.GroupMemberPreview). */
export interface GroupMemberPreview {
  id: string
  agentId: string
  name: string
  backend: string
  /** 成员自身头像 SVG（agent_avatar）；缺失时 AvatarStack 回退专家头像。 */
  avatar?: string
  /** The group host; the stack leads with it (leading disc is fully visible). */
  isHost?: boolean
}

interface SessionSearchResponse {
  sessions: SessionSearchResult[]
  total: number
  mode: string
  has_more?: boolean
}

const DEBOUNCE_MS = 300

export type SessionArchiveFilter = 'all' | 'active' | 'archived'
export type SessionSortOrder = 'relevance' | 'newest' | 'oldest'
export type SessionTimeRange = 'all' | 'today' | '7d' | '30d' | 'custom'
// Project scope of the search (issue #883): 'project' = the workspace's
// project only; 'all' = every project (rows then carry project_path and the
// drawer tags them so hits from different projects can be told apart).
export type SessionSearchScope = 'project' | 'all'
// 'task' is the user-facing name for sessions stored as session_type='scheduled'
// (one per task execution); 'group' is an AI group chat; 'workflow' is a
// workflow NODE session (stored as 'workflow_node' — one node execution's own
// conversation, where a workflow actually talks). The concrete types are
// mutually exclusive — 'chat' is a 1:1 conversation only.
export type SessionTypeFilter = 'all' | 'chat' | 'group' | 'task' | 'workflow'

// formatLocalDate renders a Date as "YYYY-MM-DD" in local time. Using
// toISOString() here would shift the day for users east/west of UTC, so the
// components are read directly.
function formatLocalDate(d: Date): string {
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

// resolveTimeRange converts a preset/custom selection into the date-only
// "from"/"to" bounds the API accepts (the backend expands them to the start and
// end of the selected days). An unset custom bound is omitted, so the user can
// pick only one side of the range.
//
// An inverted custom range (from > to) is swapped rather than sent as-is: the
// backend would otherwise match nothing and the UI would show an unexplained
// empty list. ISO dates compare lexicographically, so a string compare suffices.
export function resolveTimeRange(
  range: SessionTimeRange,
  customFrom: string,
  customTo: string,
): { from: string; to: string } {
  if (range === 'custom') {
    const from = customFrom.trim()
    const to = customTo.trim()
    if (from && to && from > to) return { from: to, to: from }
    return { from, to }
  }
  if (range === 'all') {
    return { from: '', to: '' }
  }
  const now = new Date()
  const to = formatLocalDate(now)
  const start = new Date(now)
  // Presets are inclusive of today, so "7d" spans today plus the previous six.
  const daysBack = range === 'today' ? 0 : range === '7d' ? 6 : 29
  start.setDate(start.getDate() - daysBack)
  return { from: formatLocalDate(start), to }
}

// fetchSessionFirstMessage lazily loads a session's earliest message for the
// browse-mode detail preview. The browse list omits message content for
// performance, so this is called only when a session's detail view is opened.
// projectPath is the session's own project: a cross-project ("all" scope) hit
// belongs to another project than the workspace cookie, so the request must
// name it (the server only accepts an exact match).
export async function fetchSessionFirstMessage(sessionId: string, projectPath?: string): Promise<ChunkHit | null> {
  try {
    const projectQuery = projectPath ? `&project_path=${encodeURIComponent(projectPath)}` : ''
    const res = await fetch(`/api/rag/session-first-message?session_id=${encodeURIComponent(sessionId)}${projectQuery}`)
    if (!res.ok) return null
    const data = await res.json()
    if (!data || !data.content) return null
    return {
      chunk_id: data.message_id ?? 0,
      chunk_text: data.content,
      match_positions: [],
      score: 0,
      role: data.role ?? '',
      message_id: data.message_id ?? 0,
      agent_id: data.agent_id || undefined,
      created_at: data.created_at ?? '',
    }
  } catch (err: unknown) {
    appLog.e('SessionSearch', 'first message fetch error', err instanceof Error ? err.message : String(err))
    return null
  }
}

export function useSessionSearch() {
  const state = reactive({
    query: '',
    results: [] as SessionSearchResult[],
    total: 0,
    loading: false,
    loadingMore: false,
    hasMore: false,
    error: null as string | null,
    searchMode: '',
    preferMode: 'hybrid' as 'hybrid' | 'fts',
    archivedFilter: 'all' as SessionArchiveFilter,
    typeFilter: 'all' as SessionTypeFilter,
    sortOrder: 'relevance' as SessionSortOrder,
    scope: (localConfig.sessionSearchScope === 'all' ? 'all' : 'project') as SessionSearchScope,
    timeRange: 'all' as SessionTimeRange,
    customFrom: '',
    customTo: '',
  })

  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let abortController: AbortController | null = null
  let loadMoreController: AbortController | null = null

  function cancelPending() {
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    if (abortController !== null) {
      abortController.abort()
      abortController = null
    }
    if (loadMoreController !== null) {
      loadMoreController.abort()
      loadMoreController = null
    }
  }

  function clear() {
    cancelPending()
    state.query = ''
    state.results = []
    state.total = 0
    state.loading = false
    state.loadingMore = false
    state.hasMore = false
    state.error = null
    state.searchMode = ''
  }

  function requestBody(q: string, cursor?: string, cursorId?: string) {
    const body: Record<string, string> = {
      q,
      prefer_mode: state.preferMode,
      archived: state.archivedFilter,
      session_type: state.typeFilter,
      sort: state.sortOrder,
      scope: state.scope,
    }
    const { from, to } = resolveTimeRange(state.timeRange, state.customFrom, state.customTo)
    if (from) body.from = from
    if (to) body.to = to
    if (cursor && cursorId) {
      body.cursor = cursor
      body.cursor_id = cursorId
    }
    return body
  }

  async function doFetch(q: string) {
    cancelPending()
    state.loading = true
    state.loadingMore = false
    state.error = null

    abortController = new AbortController()

    try {
      const res = await fetch('/api/rag/session-search', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(requestBody(q)),
        signal: abortController.signal,
      })

      if (!res.ok) {
        const text = await res.text().catch(() => '')
        state.error = text || `Search failed: ${res.status}`
        state.loading = false
        return
      }

      const data: SessionSearchResponse = await res.json()
      state.results = data.sessions
      state.total = data.total
      state.searchMode = data.mode
      state.hasMore = !!data.has_more
      state.loading = false
    } catch (err: unknown) {
      if (err instanceof DOMException && err.name === 'AbortError') return
      const message = err instanceof Error ? err.message : String(err)
      appLog.e('SessionSearch', 'search error', message)
      state.error = message
      state.loading = false
    }
  }

  // Browse all sessions when there is no query to search for. In browse mode
  // the list is paginated: loadMore appends the next page on scroll.
  function browse() {
    return doFetch('')
  }

  // Append the next page of browse results. Only meaningful in browse mode —
  // search results are ranked and not paginated.
  async function loadMore() {
    if (state.loading || state.loadingMore || !state.hasMore) return
    if (state.searchMode !== 'recent') return
    const last = state.results[state.results.length - 1]
    if (!last) return

    loadMoreController = new AbortController()
    state.loadingMore = true
    try {
      const res = await fetch('/api/rag/session-search', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(requestBody('', last.created_at, last.session_id)),
        signal: loadMoreController.signal,
      })
      if (!res.ok) {
        state.loadingMore = false
        return
      }
      const data: SessionSearchResponse = await res.json()
      // Guard against duplicates if the same page is somehow returned twice.
      const seen = new Set(state.results.map(r => r.session_id))
      const fresh = (data.sessions || []).filter(s => !seen.has(s.session_id))
      state.results = [...state.results, ...fresh]
      state.hasMore = !!data.has_more
      state.loadingMore = false
    } catch (err: unknown) {
      if (err instanceof DOMException && err.name === 'AbortError') return
      const message = err instanceof Error ? err.message : String(err)
      appLog.e('SessionSearch', 'load more error', message)
      state.loadingMore = false
    }
  }

  function search(q: string) {
    return doFetch(q.trim())
  }

  function setQuery(q: string) {
    state.query = q
    cancelPending()
    if (!q.trim()) {
      // Empty query → browse all sessions newest-first instead of a stale list.
      browse()
      return
    }
    debounceTimer = setTimeout(() => {
      search(q)
    }, DEBOUNCE_MS)
  }

  // Apply a type/archive filter, sort order and/or time range, then re-run the
  // current query (or browse) so the visible list reflects the new selection
  // immediately. Time-range changes always re-fetch, even when the selection is
  // unchanged, because the custom bounds may have moved.
  function setFilters(filters: {
    type?: SessionTypeFilter
    archived?: SessionArchiveFilter
    sort?: SessionSortOrder
    timeRange?: SessionTimeRange
    customFrom?: string
    customTo?: string
    scope?: SessionSearchScope
  }) {
    if (filters.type !== undefined) state.typeFilter = filters.type
    if (filters.archived !== undefined) state.archivedFilter = filters.archived
    if (filters.sort !== undefined) state.sortOrder = filters.sort
    if (filters.timeRange !== undefined) state.timeRange = filters.timeRange
    if (filters.customFrom !== undefined) state.customFrom = filters.customFrom
    if (filters.customTo !== undefined) state.customTo = filters.customTo
    if (filters.scope !== undefined) {
      state.scope = filters.scope
      // Remembered per device, like the list's sort menu.
      setLocalConfig('sessionSearchScope', filters.scope)
    }
    if (state.query.trim()) {
      search(state.query)
    } else {
      browse()
    }
  }

  onUnmounted(() => {
    cancelPending()
  })

  return { state, setQuery, search, browse, clear, setFilters, loadMore }
}
