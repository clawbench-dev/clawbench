/**
 * Shared self-improvement state for the dock plugin.
 *
 * One module-level store serves the badge (read on every dock render) and the
 * panel. It also owns the ONLY network access the plugin has, so both surfaces
 * agree on what "pending" means instead of each counting on its own.
 *
 * Scope is the project ROOT PATH, not the server's integer project id: the
 * server accepts `project_path=` (and the `clawbench_project` cookie for older
 * builds), and a path is what the shell actually has — an unregistered folder
 * has id 0, which cannot tell two folders apart.
 *
 * The badge reads `pending`, so anything that resolves a suggestion (accept /
 * reject / apply) calls `refreshStatus()` — a stale count on the tab is the
 * one thing the user will notice.
 */
import { computed, readonly, ref } from 'vue'
import { apiDelete, apiGet, apiPatch, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { bumpDataRevision } from '@/composables/useDataRevision'
import type {
  DeletedSkill,
  LastRun,
  MemoryCheckup,
  MemoryEntry,
  MemoryHistoryGroup,
  MemoryScope,
  ManagedSkill,
  SkillCheckup,
  RunNowResult,
  SelfImproveStatus,
  SessionSummary,
  SkillHistory,
  VersionDetail,
} from './types'

const TAG = 'SelfImprove'

/** One minute: a badge that lags a nightly run by a minute is still useful. */
const POLL_MS = 60_000

/** Reverting rewrites one file and takes a snapshot first — give it a margin. */
const REVERT_TIMEOUT_MS = 30_000
/** Memory revert replaces one memory file (tiny); same order of work. */
const MEMORY_REVERT_TIMEOUT_MS = 30_000
/**
 * A manual pass reads up to `max_sessions_per_run` archived sessions, one model
 * call each — minutes, not seconds. The request itself returns immediately
 * (202), so this only has to cover the usual network margin.
 */
const RUN_TIMEOUT_MS = 30_000
/**
 * Summarizing one conversation is a single model call made while the user
 * waits on the chat Action Bar, so the wait is honest but bounded: the same
 * order as one session inside a nightly pass, with room for a slow provider.
 *
 * Deliberately shorter than the server's own `max_duration` bound: if the
 * model is that slow the user gets an answer now rather than a spinner, and the
 * server's pass keeps running to completion on its own (its result still lands
 * in the queue, and the dock badge picks it up).
 */
const SESSION_SUMMARY_TIMEOUT_MS = 180_000
/** How often the manual-run watcher asks the server whether the pass ended. */
const RUN_POLL_MS = 2_000
/** Gap before the watcher's FIRST status read; see `watchRun`. */
const RUN_FIRST_POLL_MS = 300
/** Give up after this long; the server still bounds the pass by max_duration. */
const RUN_WATCH_MS = 35 * 60_000

export const DEFAULT_STATUS: SelfImproveStatus = {
  enabled: false,
  running: false,
  pending: 0,
  agreed: 0,
  rejected: 0,
  lastRun: { status: 'never', suggestions: 0, applied: 0 },
  modelConfigured: false,
  managedSkills: 0,
}

const status = ref<SelfImproveStatus>({ ...DEFAULT_STATUS })
const statusLoaded = ref(false)


/**
 * The active project root, adopted from the panel.
 *
 * The plugin's background poller has no access to the shell's store, so it
 * relies on `setSelfImproveProjectRoot`, called by the panel (which does see
 * the store) whenever it loads or the project switches — the next poll then
 * follows the new project.
 */
let projectRoot = ''
let timer: ReturnType<typeof setInterval> | null = null
let inFlight = false
let inFlightRefresh: Promise<SelfImproveStatus> = Promise.resolve(status.value)

/**
 * Manual-run watcher. `runNow()` flips the local flag IMMEDIATELY instead of
 * waiting for the next status poll: a 2s poll interval against a 60s badge
 * poll means the button would otherwise sit idle for up to a minute after a
 * click that already started the pass.
 */
const manualRunning = ref(false)
let watchToken = 0
let watchTimer: ReturnType<typeof setTimeout> | null = null

export const pending = computed(() => status.value.pending)
/** True while today's pass is in progress, whether it started here or on the timer. */
export const running = computed(() => manualRunning.value || status.value.running)

/** Append the project scope to any `/api/self-improve/...` URL. */
function withProject(path: string): string {
  if (!projectRoot) return path
  return `${path}${path.includes('?') ? '&' : '?'}project_path=${encodeURIComponent(projectRoot)}`
}

/**
 * Adopt the active project root. A no-op when unchanged, so the poller does
 * not re-fetch on every panel render.
 */
export function setSelfImproveProjectRoot(root: string): void {
  if (root === projectRoot) return
  projectRoot = root
  void refreshStatus()
}

export function getSelfImproveProjectRoot(): string {
  return projectRoot
}

export async function refreshStatus(): Promise<SelfImproveStatus> {
  // A concurrent caller joins the in-flight request instead of issuing a
  // second one; `inFlightRefresh` is that shared wait.
  if (inFlight) return inFlightRefresh
  inFlight = true
  inFlightRefresh = (async () => {
    try {
      status.value = adopt(await apiGet<Partial<SelfImproveStatus>>(withProject('/api/self-improve/status')))
      statusLoaded.value = true
    } catch (e) {
      // A badge is not worth an error toast; keep the last known value.
      appLog.d(TAG, 'status refresh failed', e)
    } finally {
      inFlight = false
    }
    return status.value
  })()
  return inFlightRefresh
}

/** A server response over the current defaults, nested `lastRun` included. */
function adopt(data: Partial<SelfImproveStatus>): SelfImproveStatus {
  return {
    ...DEFAULT_STATUS,
    ...status.value,
    ...data,
    lastRun: { ...DEFAULT_STATUS.lastRun, ...status.value.lastRun, ...(data.lastRun ?? {}) },
  }
}

/** Idempotent: every mount site may call it. */
export function startSelfImprovePolling(): void {
  if (timer !== null) return
  void refreshStatus()
  timer = setInterval(() => void refreshStatus(), POLL_MS)
}

export function stopSelfImprovePolling(): void {
  if (timer !== null) {
    clearInterval(timer)
    timer = null
  }
}

export async function fetchHistory(): Promise<SkillHistory[]> {
  const data = await apiGet<{ skills?: SkillHistory[] }>(withProject('/api/self-improve/history'))
  return Array.isArray(data.skills) ? data.skills : []
}

/**
 * The managed skills (the ones the loop may edit) visible to this project.
 *
 * The skill tab lists these the same way the memory tab lists memory entries:
 * "what is stored here" is the tab, and the version timeline is one level down
 * (a dialog per skill). Without this list the tab only had history, which read
 * as "技能 = 历史" and made the two tabs asymmetric.
 */
export async function fetchSkills(): Promise<ManagedSkill[]> {
  const data = await apiGet<{ items?: ManagedSkill[] }>(withProject('/api/self-improve/skills'))
  return Array.isArray(data.items) ? data.items : []
}

/**
 * Edit one managed skill's description and/or its directory name.
 *
 * Same shape as updateMemory: the scope rides in the query, the change in the
 * body. An empty `name` keeps the current one (the form only exposes it when
 * the user is renaming).
 */
export async function updateSkill(name: string, patch: { name?: string; description?: string }): Promise<ManagedSkill> {
  return apiPatch<ManagedSkill>(withProject(`/api/self-improve/skills/${encodeURIComponent(name)}`), patch)
}

/**
 * Delete a managed skill. Like a memory delete, this only marks the skill as
 * deleted: it leaves the list at once but stays recoverable for the retention
 * window (default 7 days), after which it is thrown away for good.
 */
export async function deleteSkill(name: string): Promise<void> {
  await apiDelete(withProject(`/api/self-improve/skills/${encodeURIComponent(name)}`))
}

/** Deleted skills still inside their retention window (the 已删除 section). */
export async function fetchDeletedSkills(): Promise<DeletedSkill[]> {
  const data = await apiGet<{ items?: DeletedSkill[] }>(withProject('/api/self-improve/deleted-skills'))
  return Array.isArray(data.items) ? data.items : []
}

/** Bring a deleted skill back, while its retention window is still open. */
export async function restoreDeletedSkill(name: string): Promise<void> {
  await apiPost(withProject(`/api/self-improve/deleted-skills/${encodeURIComponent(name)}/restore`), {})
}

/** The skill health report: long-untouched, description/body mismatch, duplicates. */
export async function fetchSkillCheckup(): Promise<SkillCheckup> {
  const data = await apiGet<SkillCheckup>(withProject('/api/self-improve/skills/checkup'))
  return {
    at: data.at ?? null,
    total: data.total ?? 0,
    global: data.global ?? 0,
    project: data.project ?? 0,
    stale: Array.isArray(data.stale) ? data.stale : [],
    mismatched: Array.isArray(data.mismatched) ? data.mismatched : [],
    duplicates: Array.isArray(data.duplicates) ? data.duplicates : [],
    staleCount: data.staleCount ?? 0,
    neverEdited: data.neverEdited ?? 0,
  }
}

export async function fetchVersion(skill: string, versionId: string): Promise<VersionDetail> {
  return apiGet<VersionDetail>(
    withProject(`/api/self-improve/history/${encodeURIComponent(skill)}?version=${encodeURIComponent(versionId)}`),
  )
}

export async function revertSkill(skill: string, version: string): Promise<void> {
  await apiPost(
    '/api/self-improve/history/revert',
    { skill, version, projectPath: projectRoot },
    { timeoutMs: REVERT_TIMEOUT_MS },
  )
}

// ── Memory ─────────────────────────────────────────────────────────────────

/**
 * Every stored memory for the active project plus globals (design 7.11).
 *
 * The server returns both scopes INCLUDING archived / merged entries — "delete"
 * is an archive and the list has to be able to show what is there. Filtering
 * to what is injected is `isLiveMemory` at the display layer, so the raw list
 * stays lossless.
 */
export async function fetchMemories(): Promise<MemoryEntry[]> {
  const data = await apiGet<{ global?: MemoryEntry[]; project?: MemoryEntry[] }>(
    withProject('/api/self-improve/memory'),
  )
  return [...(Array.isArray(data.global) ? data.global : []), ...(Array.isArray(data.project) ? data.project : [])]
}

/** Edit one entry's text (and optionally its subject). Bumps its version. */
export async function updateMemory(id: string, patch: { content?: string; subject?: string }): Promise<MemoryEntry> {
  // Scope goes in the QUERY, like every other endpoint: the server ignores a
  // projectPath in the body, and without it the cookie decides — which points
  // at whatever project the browser last opened.
  return apiPatch<MemoryEntry>(withProject(`/api/self-improve/memory/${encodeURIComponent(id)}`), patch)
}

/**
 * Remove (archive) one entry — it leaves injection but stays in history, which
 * is why the UI asks first. The server scopes by the query (`project_path`),
 * not the body.
 */
export async function deleteMemory(id: string): Promise<void> {
  await apiDelete(withProject(`/api/self-improve/memory/${encodeURIComponent(id)}`))
}

/**
 * Bring a deleted memory back, while its retention window (default 7 days) is
 * still open. Once the purge has run there is nothing left to restore.
 */
export async function restoreMemory(id: string): Promise<void> {
  await apiPost(withProject(`/api/self-improve/memory/${encodeURIComponent(id)}/restore`), {})
}

/** The weekly checkup: stale / merge / promote hints plus per-scope counts. */
export async function fetchCheckup(): Promise<MemoryCheckup> {
  const data = await apiGet<MemoryCheckup>(withProject('/api/self-improve/memory/checkup'))
  return {
    at: data.at ?? null,
    global: data.global,
    project: data.project,
    stale: Array.isArray(data.stale) ? data.stale : [],
    mergeHints: Array.isArray(data.mergeHints) ? data.mergeHints : [],
    promoteHints: Array.isArray(data.promoteHints) ? data.promoteHints : [],
  }
}

/**
 * Snapshot timelines for both scopes (design 7.10).
 *
 * v1 only restores a WHOLE scope: per-entry diffs are out of scope, so a
 * snapshot row carries a summary ("12 条") instead of a diff.
 */
export async function fetchMemoryHistory(): Promise<MemoryHistoryGroup[]> {
  const data = await apiGet<{ memories?: MemoryHistoryGroup[] }>(
    withProject('/api/self-improve/memory/history'),
  )
  return Array.isArray(data.memories) ? data.memories : []
}

/** The entries a snapshot contained, for the read-only preview. */
export async function fetchMemorySnapshot(version: string, scope: MemoryScope): Promise<MemoryEntry[]> {
  const data = await apiGet<{ entries?: MemoryEntry[] }>(
    withProject(`/api/self-improve/memory/history/${encodeURIComponent(version)}?scope=${encodeURIComponent(scope)}`),
  )
  return Array.isArray(data.entries) ? data.entries : []
}

/**
 * Restore a whole scope to one snapshot. The scope names WHICH file is
 * replaced (so it rides in the body); the project path still goes along for
 * the same reason it does on every other call.
 */
export async function revertMemory(scope: MemoryScope, version: string): Promise<void> {
  await apiPost(
    '/api/self-improve/memory/history/revert',
    { scope, version, projectPath: projectRoot },
    { timeoutMs: MEMORY_REVERT_TIMEOUT_MS },
  )
  await refreshStatus()
}

// ── Manual run ─────────────────────────────────────────────────────────────

/**
 * Start one pass now and wait until it ends.
 *
 * The server returns as soon as the pass is started (a pass takes minutes), so
 * this polls `status` until `running` flips back. `added` is derived from the
 * run state the pass just wrote (`suggestions` = how many it produced), which
 * is what "新增 N 条 / 没有新建议" reports. A failed pass resolves too — with
 * `run.status === 'failed'` and the server's reason — rather than rejecting:
 * "the run crashed" is the result the caller must display, not an exception.
 */
export async function runNow(): Promise<RunNowResult> {
  const before = status.value.lastRun?.at ?? null
  manualRunning.value = true
  const token = ++watchToken
  try {
    await apiPost(
      '/api/self-improve/run',
      { projectPath: projectRoot },
      { timeoutMs: RUN_TIMEOUT_MS },
    )
    return await watchRun(token, before)
  } catch (e) {
    manualRunning.value = false
    throw e
  }
}

/**
 * Summarize ONE conversation on demand — the chat Action Bar's「总结经验」.
 *
 * Unlike `runNow` this is synchronous on the server (one session = one model
 * call), so there is nothing to watch: the promise resolves with what that one
 * pass produced. The badge is refreshed before resolving, because the count
 * changing is the only visible sign that anything happened.
 *
 * It also bumps the `selfimprove` data scope: the panel keeps its own copy of
 * the four lists, so a badge refresh alone leaves an open panel showing the
 * old queue — and the new suggestion is exactly what the user went there to
 * read. The panel subscribes to that scope and refetches only while it is on
 * screen.
 *
 * Failures arrive as a `msgKey` on the error (the server localises its `error`
 * field too, but its Accept-Language is not necessarily the interface locale) —
 * the caller maps the key to its own copy. See the chat input bar's
 * `summarizeErrorText`.
 */
export async function summarizeSession(sessionId: string): Promise<SessionSummary> {
  const result = await apiPost<SessionSummary>(
    `/api/self-improve/sessions/${encodeURIComponent(sessionId)}/summary`,
    { projectPath: projectRoot },
    { timeoutMs: SESSION_SUMMARY_TIMEOUT_MS },
  )
  await refreshStatus()
  // After the status refresh: the panel's own refetch also reads status first,
  // so bumping second keeps that read from racing this one.
  bumpDataRevision('selfimprove')
  return {
    suggestions: result?.suggestions ?? 0,
    skills: result?.skills ?? 0,
    memory: result?.memory ?? 0,
    confirmed: result?.confirmed ?? 0,
  }
}

function watchRun(token: number, beforeAt: string | null): Promise<RunNowResult> {
  const startedAt = Date.now()
  return new Promise((resolve, reject) => {
    const tick = async (): Promise<void> => {
      if (token !== watchToken) {
        // Superseded (reset, or a second click) — the newer watcher owns the flag.
        resolve({ run: status.value.lastRun, added: 0 })
        return
      }
      try {
        const next = adopt(await apiGet<Partial<SelfImproveStatus>>(withProject('/api/self-improve/status')))
        status.value = next
        statusLoaded.value = true
        // The pass may not have flipped `running` yet on the very first tick
        // (RunNow spawns a goroutine); only trust `false` once the run state
        // moved past the previous pass.
        const finished = !next.running && (next.lastRun.at ?? null) !== beforeAt
        if (finished) {
          manualRunning.value = false
          resolve({ run: next.lastRun, added: next.lastRun.suggestions })
          return
        }
      } catch (e) {
        appLog.d(TAG, 'run watch poll failed', e)
      }
      if (Date.now() - startedAt > RUN_WATCH_MS) {
        manualRunning.value = false
        reject(new Error('run did not finish in time'))
        return
      }
      watchTimer = setTimeout(() => void tick(), RUN_POLL_MS)
    }
    // The server starts the pass in a goroutine, so an immediate read still
    // says `running: false` with LAST night's state — which would read as
    // "finished". Wait a beat before the first read.
    watchTimer = setTimeout(() => void tick(), RUN_FIRST_POLL_MS)
  })
}

/**
 * Whether the last nightly pass should be surfaced as a problem.
 *
 * `failed` is the only state the badge must not swallow (design 7.8): the user
 * would otherwise read "nothing to learn" into a run that crashed.
 */
export function lastRunNeedsAttention(run: LastRun): boolean {
  return run.status === 'failed'
}

export function useSelfImprove() {
  return {
    status: readonly(status),
    statusLoaded: readonly(statusLoaded),
    pending,
    running,
    refreshStatus,
  }
}

/** Test hook: reset module state between cases. */
export function _resetSelfImproveStore(): void {
  stopSelfImprovePolling()
  watchToken++
  if (watchTimer !== null) {
    clearTimeout(watchTimer)
    watchTimer = null
  }
  manualRunning.value = false
  status.value = { ...DEFAULT_STATUS }
  statusLoaded.value = false
  projectRoot = ''
  inFlight = false
}
