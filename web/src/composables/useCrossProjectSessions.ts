/**
 * useCrossProjectSessions — global session list (all projects, paginated).
 *
 * Feeds the session list's global flat view: every project's visible
 * non-archived sessions (including the current project), pinned first then
 * ordered by the same time column the per-project list uses
 * (`chat.session_sort_recent`), matching the backend's `/api/ai/sessions/global`
 * ordering. Running / pending / unread are only row markers, never filters.
 *
 * Design notes:
 * - Module-level singleton: SessionList is mounted twice (sidebar + drawer) and
 *   both instances must share ONE snapshot and ONE request stream.
 * - All watchers/WS subscriptions are registered at MODULE TOP LEVEL, never
 *   from inside a component's setup() call path. A watcher created during
 *   setup() binds to that component's effect scope and is destroyed when the
 *   component unmounts — and hot project switching rebuilds the whole component
 *   subtree, so a component-scoped watcher would be killed permanently.
 * - The list is paged with the server's keyset cursor (nextCursor /
 *   nextCursorId / nextCursorPinned). Scroll-to-load appends pages; there is no
 *   total cap — every session is reachable by scrolling.
 */
import { ref, computed, watch } from 'vue'
import { store } from '@/stores/app.ts'
import { appLog } from '@/utils/appLog'
import { baseName, normalizeSlashes } from '@/utils/path.ts'
import { middleEllipsis } from '@/utils/completionMatch.ts'
import { useGlobalEvents } from '@/composables/useGlobalEvents'

const TAG = 'CrossProjectSessions'

/** Max characters for the abbreviated path shown under the project name. */
const DISPLAY_PATH_MAX_LEN = 32
const RELOAD_DEBOUNCE_MS = 400
/** Abort a page fetch after this long so a hung request cannot spin forever. */
const OVERVIEW_TIMEOUT_MS = 5000
export const GLOBAL_PAGE_SIZE = 30

export interface CrossProjectSession {
  id: string
  title: string
  backend?: string
  agentId?: string
  /** Display name of `agentId`, supplied by the server. */
  agentName?: string
  /** Custom avatar SVG for exactly those unresolvable agents (see agentName). */
  agentAvatar?: string
  model?: string
  modelName?: string
  /** 'group' for a group-chat session; drives the group row rendering. */
  sessionType?: string
  /** Active-member preview for a group row (see model.GroupMemberPreview). */
  groupMembers?: GroupMemberPreview[]
  /** Agent stack for a workflow run session, resolved by the server. */
  workflowAgents?: GroupMemberPreview[]
  running: boolean
  pendingCard: boolean
  unreadCount: number
  updatedAt: string
  pinned: boolean
  tags?: Array<{ name: string; scope?: string }>
  /** Absolute project path this session belongs to (identity key). */
  projectPath: string
  /** basename of the project path. */
  projectName: string
  /** Abbreviated project path (homeDir → "~", middle-truncated when long). */
  projectDisplayPath: string
}

/** One active group member in a session-list row (mirrors the Go wire type). */
export interface GroupMemberPreview {
  id: string
  agentId: string
  name: string
  backend: string
  avatar?: string
  isHost?: boolean
}

// ── Module-level singleton state ──
const sessions = ref<CrossProjectSession[]>([])
/** Initial / refresh load (the list may already have rows on a background refresh). */
const loading = ref(false)
/** A next-page fetch is in flight. */
const loadingMore = ref(false)
const hasMore = ref(false)
/** True once a fetch has completed successfully at least once. */
const loaded = ref(false)

let reloadDebounce: ReturnType<typeof setTimeout> | null = null
let cursor = ''
let cursorId = ''
let cursorPinned: number | null = null

/** Total loaded active/all sessions (header count). */
const total = computed(() => sessions.value.length)

export function abbreviatePath(path: string, homeDir: string): string {
  let display = normalizeSlashes(path)
  const home = normalizeSlashes(homeDir || '').replace(/\/+$/, '')
  if (home && (display === home || display.toLowerCase().startsWith(home.toLowerCase() + '/'))) {
    display = '~' + display.slice(home.length)
  }
  return middleEllipsis(display, DISPLAY_PATH_MAX_LEN)
}

function toSession(raw: Record<string, unknown>, homeDir: string): CrossProjectSession {
  const projectPath = String(raw.projectPath ?? '')
  return {
    id: String(raw.id ?? ''),
    title: String(raw.title ?? ''),
    backend: raw.backend ? String(raw.backend) : undefined,
    agentId: raw.agentId ? String(raw.agentId) : undefined,
    agentName: raw.agentName ? String(raw.agentName) : undefined,
    agentAvatar: raw.agentAvatar ? String(raw.agentAvatar) : undefined,
    model: raw.model ? String(raw.model) : undefined,
    modelName: raw.modelName ? String(raw.modelName) : undefined,
    sessionType: raw.sessionType ? String(raw.sessionType) : undefined,
    groupMembers: Array.isArray(raw.groupMembers)
      ? (raw.groupMembers as GroupMemberPreview[])
      : undefined,
    workflowAgents: Array.isArray(raw.workflowAgents)
      ? (raw.workflowAgents as GroupMemberPreview[])
      : undefined,
    running: !!raw.running,
    pendingCard: !!raw.pendingCard,
    unreadCount: Number(raw.unreadCount ?? 0),
    updatedAt: String(raw.updatedAt ?? ''),
    pinned: !!raw.pinned,
    tags: Array.isArray(raw.tags) ? (raw.tags as Array<{ name: string; scope?: string }>) : undefined,
    projectPath,
    projectName: baseName(projectPath),
    projectDisplayPath: abbreviatePath(projectPath, homeDir),
  }
}

async function fetchPage(useCursor: boolean): Promise<{ rows: CrossProjectSession[]; more: boolean; next: [string, string, number | null] }> {
  const params = new URLSearchParams({ limit: String(GLOBAL_PAGE_SIZE) })
  if (useCursor && cursor && cursorId) {
    params.set('cursor', cursor)
    params.set('cursor_id', cursorId)
    if (cursorPinned !== null) params.set('cursor_pinned', String(cursorPinned))
  }
  const ac = new AbortController()
  const timer = setTimeout(() => ac.abort(), OVERVIEW_TIMEOUT_MS)
  let resp: Response
  try {
    resp = await fetch(`/api/ai/sessions/global?${params.toString()}`, { signal: ac.signal })
  } finally {
    clearTimeout(timer)
  }
  if (!resp.ok) throw new Error(`global sessions HTTP ${resp.status}`)
  const data = await resp.json()
  const homeDir = store.state.homeDir || ''
  const raw: Array<Record<string, unknown>> = data.sessions || []
  const rows = raw.map(r => toSession(r, homeDir))
  return {
    rows,
    more: !!data.hasMore,
    next: [
      String(data.nextCursor ?? ''),
      String(data.nextCursorId ?? ''),
      typeof data.nextCursorPinned === 'number' ? data.nextCursorPinned : null,
    ],
  }
}

/**
 * Refresh the global list from the first page, coalescing concurrent callers.
 * Never rejects: a transient failure keeps the previous snapshot.
 */
let inFlightRefresh: Promise<void> | null = null
let rerunRequested = false

export function refresh(): Promise<void> {
  if (inFlightRefresh) {
    rerunRequested = true
    return inFlightRefresh
  }
  inFlightRefresh = (async () => {
    try {
      do {
        rerunRequested = false
        loading.value = true
        try {
          const { rows, more, next } = await fetchPage(false)
          sessions.value = rows
          hasMore.value = more
          cursor = next[0]
          cursorId = next[1]
          cursorPinned = next[2]
          loaded.value = true
        } catch (err) {
          appLog.e(TAG, 'failed to load global sessions', err)
        } finally {
          loading.value = false
        }
      } while (rerunRequested)
    } finally {
      inFlightRefresh = null
    }
  })()
  return inFlightRefresh
}

/** Fetch the next page and append it. No-op while a page is in flight or at the end. */
export async function loadMore(): Promise<void> {
  if (loadingMore.value || !hasMore.value) return
  if (!cursor || !cursorId) return
  loadingMore.value = true
  try {
    const { rows, more, next } = await fetchPage(true)
    const seen = new Set(sessions.value.map(s => `${s.projectPath}\0${s.id}`))
    const appended = rows.filter(s => {
      const key = `${s.projectPath}\0${s.id}`
      if (seen.has(key)) return false
      seen.add(key)
      return true
    })
    sessions.value = [...sessions.value, ...appended]
    hasMore.value = more
    cursor = next[0]
    cursorId = next[1]
    cursorPinned = next[2]
  } catch (err) {
    appLog.e(TAG, 'failed to load more global sessions', err)
  } finally {
    loadingMore.value = false
  }
}

/** Debounced refresh so bursty WS events (running→completed etc.) coalesce. */
export function scheduleRefresh(): void {
  if (reloadDebounce) clearTimeout(reloadDebounce)
  reloadDebounce = setTimeout(() => {
    reloadDebounce = null
    refresh()
  }, RELOAD_DEBOUNCE_MS)
}

// ── Module top-level side effects (see design note above) ──
watch(
  [() => store.state.sessionListVersion, () => store.state.projectRoot],
  () => { refresh() },
)

const { onEvent } = useGlobalEvents()
onEvent((event) => {
  if (event === 'session_update') scheduleRefresh()
})

// Kick off an initial load at module init so the list is populated even before
// the sidebar mounts.
refresh()

/** @internal Reset all state — for tests only. */
export function resetCrossProjectSessionsForTest(): void {
  if (reloadDebounce) { clearTimeout(reloadDebounce); reloadDebounce = null }
  inFlightRefresh = null
  rerunRequested = false
  cursor = ''
  cursorId = ''
  cursorPinned = null
  sessions.value = []
  loaded.value = false
  loading.value = false
  loadingMore.value = false
  hasMore.value = false
}

export function useCrossProjectSessions() {
  return { sessions, loading, loadingMore, hasMore, loaded, total, refresh, loadMore, scheduleRefresh }
}
