/**
 * useCrossProjectSessions — global session list (all projects, paginated).
 *
 * Feeds the session list's global flat view: every project's visible
 * non-archived sessions (including the current project), pinned first then
 * ordered by the same time column the per-project list uses
 * (`chat.session_sort_recent`), matching `/api/ai/sessions/global`.
 * Running / pending / unread are only row markers, never filters.
 *
 * Module-level singleton: SessionList is mounted twice (sidebar + drawer) and
 * both instances share ONE snapshot and ONE request stream. Watchers/WS
 * subscriptions live at module top level so component unmounts never detach
 * them. Paging state itself comes from the shared usePagedSessionList.
 */
import { computed, ref, watch } from 'vue'
import { store } from '@/stores/app.ts'
import { appLog } from '@/utils/appLog'
import { baseName, normalizeSlashes } from '@/utils/path.ts'
import { middleEllipsis } from '@/utils/completionMatch.ts'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { usePagedSessionList } from '@/composables/usePagedSessionList'
import { useSessionSort } from '@/composables/useSessionSort'
import { globalTagFilter } from '@/composables/useSessionTagFilter'
import type { WorkflowRunBrief } from '@/utils/workflowRow'

const TAG = 'CrossProjectSessions'
const DISPLAY_PATH_MAX_LEN = 32
const RELOAD_DEBOUNCE_MS = 400
const OVERVIEW_TIMEOUT_MS = 5000
export const GLOBAL_PAGE_SIZE = 30

export interface CrossProjectSession {
  id: string
  title: string
  backend?: string
  agentId?: string
  agentName?: string
  agentAvatar?: string
  model?: string
  modelName?: string
  sessionType?: string
  groupMembers?: GroupMemberPreview[]
  workflowAgents?: GroupMemberPreview[]
  /** 工作流运行会话的运行状态（会话列表接口带的，与本项目列表同一份数据）。 */
  workflowRun?: WorkflowRunBrief
  running: boolean
  pendingCard: boolean
  unreadCount: number
  updatedAt: string
  pinned: boolean
  /** No messages yet (a freshly created placeholder); the list sinks it. */
  isEmpty: boolean
  tags?: Array<{ name: string; scope?: string }>
  projectPath: string
  projectName: string
  projectDisplayPath: string
}

export interface GroupMemberPreview {
  id: string
  agentId: string
  name: string
  backend: string
  avatar?: string
  isHost?: boolean
}

let reloadDebounce: ReturnType<typeof setTimeout> | null = null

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
    workflowRun: raw.workflowRun && typeof raw.workflowRun === 'object'
      ? (raw.workflowRun as WorkflowRunBrief)
      : undefined,
    running: !!raw.running,
    pendingCard: !!raw.pendingCard,
    unreadCount: Number(raw.unreadCount ?? 0),
    updatedAt: String(raw.updatedAt ?? ''),
    pinned: !!raw.pinned,
    isEmpty: !!raw.isEmpty,
    tags: Array.isArray(raw.tags) ? (raw.tags as Array<{ name: string; scope?: string }>) : undefined,
    projectPath,
    projectName: baseName(projectPath),
    projectDisplayPath: abbreviatePath(projectPath, homeDir),
  }
}

const sort = useSessionSort()
// Tag filter shared with the footer's filter control ('' = no filter). Part of
// the fetch key so changing it re-fetches from page 1.
const activeTag = globalTagFilter

const pager = usePagedSessionList<CrossProjectSession>({
  fetchPage: async (cursor) => {
    const params = new URLSearchParams({ limit: String(GLOBAL_PAGE_SIZE), ...sort.params.value })
    if (sort.groupByProject.value) params.set('group_by_project', '1')
    if (activeTag.value) params.set('tag', activeTag.value)
    if (cursor) {
      params.set('cursor', cursor.cursor)
      params.set('cursor_id', cursor.cursorId)
      if (cursor.cursorPinned !== null) params.set('cursor_pinned', String(cursor.cursorPinned))
      if (cursor.cursorSortOrder !== null) params.set('cursor_sort_order', String(cursor.cursorSortOrder))
      if (cursor.cursorProjectId != null) params.set('cursor_project_id', String(cursor.cursorProjectId))
      if (cursor.cursorProjectOrder) params.set('cursor_project_order', cursor.cursorProjectOrder)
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
    if (typeof data.hiddenEmptyCount === 'number') hiddenEmptyCount.value = data.hiddenEmptyCount
    else if (!sort.hideEmpty.value) hiddenEmptyCount.value = 0
    return {
      rows: raw.map(r => toSession(r, homeDir)),
      hasMore: !!data.hasMore,
      nextCursor: String(data.nextCursor ?? ''),
      nextCursorId: String(data.nextCursorId ?? ''),
      nextCursorPinned: typeof data.nextCursorPinned === 'number' ? data.nextCursorPinned : null,
      nextCursorSortOrder: typeof data.nextCursorSortOrder === 'number' ? data.nextCursorSortOrder : null,
      nextCursorProjectId: typeof data.nextCursorProjectId === 'number' ? data.nextCursorProjectId : null,
      nextCursorProjectOrder: typeof data.nextCursorProjectOrder === 'string' ? data.nextCursorProjectOrder : '',
    }
  },
  keyOf: s => `${s.projectPath}\0${s.id}`,
  onError: (err) => appLog.e(TAG, 'failed to load global sessions', err),
})

const sessions = pager.items
const loading = pager.loading
const loadingMore = pager.loadingMore
const hasMore = pager.hasMore
const loaded = pager.loaded
const total = computed(() => sessions.value.length)
/** 「隐藏空会话」开着时被隐藏掉的数量（服务端随列表返回）。 */
const hiddenEmptyCount = ref(0)

export function refresh(): Promise<void> {
  return pager.loadFirst()
}

export function loadMore(): Promise<void> {
  return pager.loadMore()
}

export function scheduleRefresh(): void {
  if (reloadDebounce) clearTimeout(reloadDebounce)
  reloadDebounce = setTimeout(() => {
    reloadDebounce = null
    refresh()
  }, RELOAD_DEBOUNCE_MS)
}

watch(
  [() => store.state.sessionListVersion, () => store.state.projectRoot, () => sort.mode.value, () => sort.hideEmpty.value, () => sort.groupByProject.value, () => activeTag.value],
  () => { refresh() },
)

const { onEvent } = useGlobalEvents()
onEvent((event) => {
  if (event === 'session_update') scheduleRefresh()
})

refresh()

/** @internal Reset all state — for tests only. */
export function resetCrossProjectSessionsForTest(): void {
  if (reloadDebounce) { clearTimeout(reloadDebounce); reloadDebounce = null }
  pager.reset()
}

export function useCrossProjectSessions() {
  return { sessions, loading, loadingMore, hasMore, loaded, total, hiddenEmptyCount, refresh, loadMore, scheduleRefresh, activeTag }
}
