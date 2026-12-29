/**
 * useCrossProjectSessions — global "active session" overview.
 *
 * Feeds the session list's global flat view: sessions across ALL projects
 * (including the current one) that are running, pending approval, or unread,
 * sorted by most recent activity. The backend endpoint
 * `/api/ai/sessions/overview` already returns exactly that set (it was built
 * for the Android floating window), grouped by project.
 *
 * Design notes:
 * - Module-level singleton: SessionList is mounted twice (sidebar + drawer) and
 *   both instances must share ONE fetched snapshot and ONE request.
 * - All watchers/WS subscriptions are registered at MODULE TOP LEVEL, never
 *   from inside a component's setup() call path. A watcher created during
 *   setup() binds to that component's effect scope and is destroyed when the
 *   component unmounts — and hot project switching rebuilds the whole component
 *   subtree, so a component-scoped watcher would be killed permanently and the
 *   list would silently stop updating.
 * - The backend response is still grouped by project (Android consumes it in
 *   that shape). Flattening, dedupe and global ordering happen here; the
 *   response shape is not changed.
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
/** Abort the overview fetch after this long so a hung request cannot spin forever. */
const OVERVIEW_TIMEOUT_MS = 5000

export interface CrossProjectSession {
  id: string
  title: string
  backend?: string
  agentId?: string
  /**
   * Display name of `agentId`, supplied by the server.
   *
   * The local agent list (GET /api/agents) is scoped to the CURRENT project,
   * but this list spans projects — a row may therefore run an agent scoped to
   * its own project, which the local list does not contain. Without this the
   * row rendered a raw agent id.
   */
  agentName?: string
  /** Custom avatar SVG for exactly those unresolvable agents (see agentName). */
  agentAvatar?: string
  model?: string
  /** 'group' for a group-chat session; drives the group row rendering. */
  sessionType?: string
  /** Active-member preview for a group row (see model.GroupMemberPreview). */
  groupMembers?: GroupMemberPreview[]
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
  /** 成员自身头像 SVG（agent_avatar）；缺失时 AvatarStack 回退专家头像。 */
  avatar?: string
  /** The group host; the row's mode chip is derived from its presence. */
  isHost?: boolean
}

// ── Module-level singleton state ──
const sessions = ref<CrossProjectSession[]>([])
const loading = ref(false)
/** True once a fetch has completed successfully at least once. */
const loaded = ref(false)

let reloadDebounce: ReturnType<typeof setTimeout> | null = null

/** Total active sessions across all projects (header count / badge). */
const total = computed(() => sessions.value.length)

/**
 * Abbreviate an absolute path for display: replace the user's home directory
 * prefix with "~" and middle-truncate when still too long. Handles Windows
 * separators by normalizing before comparison.
 */
export function abbreviatePath(path: string, homeDir: string): string {
  let display = normalizeSlashes(path)
  const home = normalizeSlashes(homeDir || '').replace(/\/+$/, '')
  if (home && (display === home || display.toLowerCase().startsWith(home.toLowerCase() + '/'))) {
    display = '~' + display.slice(home.length)
  }
  return middleEllipsis(display, DISPLAY_PATH_MAX_LEN)
}

function toSession(raw: Record<string, unknown>): CrossProjectSession {
  return {
    id: String(raw.id ?? ''),
    title: String(raw.title ?? ''),
    backend: raw.backend ? String(raw.backend) : undefined,
    agentId: raw.agentId ? String(raw.agentId) : undefined,
    agentName: raw.agentName ? String(raw.agentName) : undefined,
    agentAvatar: raw.agentAvatar ? String(raw.agentAvatar) : undefined,
    // Field-by-field mapping: anything the server adds must be listed here or it
    // silently disappears in this pane.
    model: raw.model ? String(raw.model) : undefined,
    sessionType: raw.sessionType ? String(raw.sessionType) : undefined,
    groupMembers: Array.isArray(raw.groupMembers)
      ? (raw.groupMembers as GroupMemberPreview[])
      : undefined,
    running: !!raw.running,
    pendingCard: !!raw.pendingCard,
    unreadCount: Number(raw.unreadCount ?? 0),
    updatedAt: String(raw.updatedAt ?? ''),
    pinned: !!raw.pinned,
    tags: Array.isArray(raw.tags) ? (raw.tags as Array<{ name: string; scope?: string }>) : undefined,
    projectPath: '',
    projectName: '',
    projectDisplayPath: '',
  }
}

/**
 * Fetch the overview once and rebuild `sessions`:
 * - flatten every project's active sessions, INCLUDING the current project
 * - ignore groups that only carry `lastActiveAt` (recently touched, nothing
 *   active now) — the global active view has no rows for them
 * - dedupe by project path + session id (different projects may reuse an id)
 * - order globally by updatedAt descending; ties fall back to project path and
 *   id so refreshes do not reshuffle equal timestamps
 */
async function fetchOverview(): Promise<void> {
  // Bound the request: a hung server response must not leave the list spinning
  // forever (issue #826). On timeout the caller keeps the previous snapshot and
  // logs the failure instead of clearing the section. (The abort covers waiting
  // for the response; the overview handler sends its whole body in one write.)
  const ac = new AbortController()
  const timer = setTimeout(() => ac.abort(), OVERVIEW_TIMEOUT_MS)
  let resp: Response
  try {
    resp = await fetch('/api/ai/sessions/overview', { signal: ac.signal })
  } finally {
    clearTimeout(timer)
  }
  if (!resp.ok) throw new Error(`overview HTTP ${resp.status}`)
  const data = await resp.json()
  const rawProjects: Array<Record<string, unknown>> = data.projects || []
  const homeDir = store.state.homeDir || ''

  const byKey = new Map<string, CrossProjectSession>()
  for (const p of rawProjects) {
    const projectPath = String(p.name ?? '')
    if (!projectPath) continue
    const rawSessions: Array<Record<string, unknown>> = (p.sessions as Array<Record<string, unknown>>) || []
    if (rawSessions.length === 0) continue
    const projectName = baseName(projectPath)
    const projectDisplayPath = abbreviatePath(projectPath, homeDir)
    for (const raw of rawSessions) {
      const s = toSession(raw)
      s.projectPath = projectPath
      s.projectName = projectName
      s.projectDisplayPath = projectDisplayPath
      const key = `${projectPath}\0${s.id}`
      if (!byKey.has(key)) byKey.set(key, s)
    }
  }

  const next = Array.from(byKey.values())
  next.sort((a, b) => {
    const byTime = (b.updatedAt || '').localeCompare(a.updatedAt || '')
    if (byTime !== 0) return byTime
    const byProject = a.projectPath.localeCompare(b.projectPath)
    if (byProject !== 0) return byProject
    return a.id.localeCompare(b.id)
  })

  sessions.value = next
  loaded.value = true
}

/**
 * The in-flight refresh, if any, plus whether another pass was requested while
 * it ran.
 *
 * Three independent triggers feed this composable — a `sessionListVersion`
 * bump, a `projectRoot` change, and WS `session_update` events — and a single
 * project switch fires several of them at once. Without coalescing each one
 * started its own fetch: a measured project switch issued `/api/ai/sessions/
 * overview` five times, four of them redundant.
 *
 * Concurrent callers now share one request. A caller that arrives mid-flight
 * sets `rerunRequested` instead of racing a second request, so an update that
 * lands during a fetch is still picked up — N concurrent triggers cost at most
 * two requests (the in-flight one plus one trailing pass), not N.
 */
let inFlightRefresh: Promise<void> | null = null
let rerunRequested = false

/**
 * Refresh the cross-project overview, coalescing concurrent callers.
 *
 * Never rejects: a transient failure keeps the previous snapshot (see below)
 * and is logged, so callers need not guard.
 */
export function refresh(): Promise<void> {
  if (inFlightRefresh) {
    // Already fetching. Data may have changed since it started — ask for one
    // trailing pass rather than issuing a parallel request.
    rerunRequested = true
    return inFlightRefresh
  }

  inFlightRefresh = (async () => {
    try {
      do {
        rerunRequested = false
        loading.value = true
        try {
          await fetchOverview()
        } catch (err) {
          // Keep the previous snapshot — a transient failure must not blank the list.
          appLog.e(TAG, 'failed to load cross-project overview', err)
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

/** Debounced refresh so bursty WS events (running→completed etc.) coalesce. */
export function scheduleRefresh(): void {
  if (reloadDebounce) clearTimeout(reloadDebounce)
  reloadDebounce = setTimeout(() => {
    reloadDebounce = null
    refresh()
  }, RELOAD_DEBOUNCE_MS)
}

// ── Module top-level side effects (see design note above) ──
// Re-fetch when the session list version bumps (create/archive/read/completion)
// or the current project changes (the current project's rows are included, but
// the project-scoped views may have changed).
//
// Both signals fire from the same project switch, and Vue batches a watcher
// whose sources change together — so watching them as one array yields a single
// refresh where two separate watchers produced two concurrent requests.
watch(
  [() => store.state.sessionListVersion, () => store.state.projectRoot],
  () => { refresh() },
)

// WS session lifecycle events are broadcast globally (not project-scoped), so
// this also covers activity happening in other projects.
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
  // Drop the coalescing state too: a test that leaves a request "in flight"
  // would otherwise make the next test's refresh() join a stale promise and
  // never issue its own fetch.
  inFlightRefresh = null
  rerunRequested = false
  sessions.value = []
  loaded.value = false
  loading.value = false
}

export function useCrossProjectSessions() {
  return { sessions, loading, loaded, total, refresh, scheduleRefresh }
}
