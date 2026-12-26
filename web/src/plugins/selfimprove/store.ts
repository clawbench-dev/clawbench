/**
 * Shared self-improvement state for the dock plugin.
 *
 * One module-level store serves the panel (and the background status poller).
 * It owns the ONLY network access the plugin has.
 *
 * Scope is the project ROOT PATH, not the server's integer project id: the
 * server accepts `project_path=` (and the `clawbench_project` cookie for older
 * builds), and a path is what the shell actually has — an unregistered folder
 * has id 0, which cannot tell two folders apart.
 */
import { computed, readonly, ref } from 'vue'
import { apiDelete, apiGet, apiPatch, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { bumpDataRevision } from '@/composables/useDataRevision'
import type {
  DeletedSkill,
  MemoryEntry,
  ManagedSkill,
  RunNowResult,
  SelfImproveStatus,
  SessionSummary,
} from './types'

const TAG = 'SelfImprove'

/** One minute: a status that lags a nightly run by a minute is still useful. */
const POLL_MS = 60_000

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
 * server's pass keeps running to completion on its own.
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
  lastRun: { status: 'never', suggestions: 0, applied: 0 },
  modelConfigured: false,
  managedSkills: 0,
  progress: null,
  canStop: false,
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
let statusSeq = 0
let inFlightRefresh: Promise<StatusRead> = Promise.resolve({ ok: true, status: status.value })

/**
 * Manual-run watcher. `runNow()` flips the local flag IMMEDIATELY instead of
 * waiting for the next status poll: a 2s poll interval against a 60s badge
 * poll means the button would otherwise sit idle for up to a minute after a
 * click that already started the pass.
 */
const manualRunning = ref(false)
let watchToken = 0
/** Pending timers of the watcher(s) currently armed; a superseded watcher clears its own. */
const watchTimers = new Set<ReturnType<typeof setTimeout>>()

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

export async function refreshStatus(): Promise<SelfImproveStatus> {
  const r = await refreshStatusShared(false)
  return r.ok ? r.status : status.value
}

export type StatusRead = { ok: true; status: SelfImproveStatus } | { ok: false }

/**
 * Panel-facing read: tells a failed request apart from a valid "disabled"
 * status. Joins an in-flight background poll instead of duplicating it; when
 * that shared request fails this one retries once so the answer is its own.
 */
export async function fetchStatusStrict(): Promise<StatusRead> {
  if (inFlight) {
    const joined = await inFlightRefresh
    if (joined.ok) return joined
  }
  return refreshStatusShared(true)
}

function refreshStatusShared(strict: boolean): Promise<StatusRead> {
  // A concurrent caller joins the in-flight request instead of issuing a
  // second one; `inFlightRefresh` is that shared wait.
  if (inFlight) return inFlightRefresh
  inFlight = true
  const root = projectRoot
  const seq = ++statusSeq
  inFlightRefresh = (async (): Promise<StatusRead> => {
    try {
      const data = await apiGet<Partial<SelfImproveStatus>>(withProject('/api/self-improve/status'))
      // A reset or project switch while this was in flight: the answer is for
      // the old state — do not write it into the new one.
      if (seq !== statusSeq || projectRoot !== root) {
        return strict ? { ok: false } : { ok: true, status: status.value }
      }
      status.value = adopt(data)
      statusLoaded.value = true
      return { ok: true, status: status.value }
    } catch (e) {
      // A poll is not worth an error toast; keep the last known value and let
      // the panel tell "off" from "could not read".
      appLog.d(TAG, 'status refresh failed', e)
      return { ok: false }
    } finally {
      inFlight = false
    }
  })()
  return inFlightRefresh
}

/**
 * A server response over the defaults.
 *
 * Nothing from the PREVIOUS `status.value` may be carried over: the server
 * sends the whole `Summary` every time, and several fields are `omitempty`
 * (`progress`, `model`, `nextRunAt`, `maxSessions`, and the `lastRun` internals
 * `stopped` / `error` / `sessions` / `durationMs`). Merging over the old value
 * would keep a finished pass's `progress` forever — the panel would sit on
 * 「正在整理… 本轮 17 / 20」 long after the pass ended — and keep a previous
 * `lastRun.stopped: true` on every later success.
 */
function adopt(data: Partial<SelfImproveStatus>): SelfImproveStatus {
  return {
    ...DEFAULT_STATUS,
    ...data,
    lastRun: { ...DEFAULT_STATUS.lastRun, ...(data.lastRun ?? {}) },
    // Absent `progress` means "nothing in flight" — say so explicitly instead
    // of leaving the previous pass's bar on screen.
    progress: data.progress ?? null,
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
 * Delete a managed skill. Like a memory delete, this only marks the skill as
 * deleted: it leaves the list at once but stays recoverable for the retention
 * window (default 7 days), after which it is thrown away for good.
 */
export async function deleteSkill(name: string): Promise<void> {
  await apiDelete(withProject(`/api/self-improve/skills/${encodeURIComponent(name)}`))
}

/**
 * Move one managed skill between 项目 and 全局 — the card's 升为全局 / 降为项目
 * button. Same shape as moveMemoryScope: a move, not a copy; `scope` is the
 * target, which also fixes the source.
 */
export async function moveSkillScope(name: string, scope: 'global' | 'project'): Promise<ManagedSkill> {
  return apiPost<ManagedSkill>(
    withProject(`/api/self-improve/skills/${encodeURIComponent(name)}/scope`),
    { scope },
  )
}

/** Deleted skills still inside their retention window (the 回收站 section). */
export async function fetchDeletedSkills(): Promise<DeletedSkill[]> {
  const data = await apiGet<{ items?: DeletedSkill[] }>(withProject('/api/self-improve/deleted-skills'))
  return Array.isArray(data.items) ? data.items : []
}

/** Bring a deleted skill back, while its retention window is still open. */
export async function restoreDeletedSkill(name: string): Promise<void> {
  await apiPost(withProject(`/api/self-improve/deleted-skills/${encodeURIComponent(name)}/restore`), {})
}

/**
 * Empty the 回收站 skill section: every deleted skill is thrown away at once,
 * without waiting for the retention window.
 */
export async function clearDeletedSkills(): Promise<void> {
  await apiPost(withProject('/api/self-improve/deleted-skills/clear'), {})
}

/**
 * Throw ONE deleted skill away for good — the per-card 删除 button in the trash.
 * Unlike deleteSkill (which only moves it into the trash) this cannot be undone.
 */
export async function purgeDeletedSkill(name: string): Promise<void> {
  await apiPost(withProject(`/api/self-improve/deleted-skills/${encodeURIComponent(name)}/purge`), {})
}

// ── Memory ─────────────────────────────────────────────────────────────────

/**
 * Size of the injected memory block as the server computed it (the exact text
 * the prompt gets): characters + estimated tokens. Shown in the memory tab so
 * the user can see how much room memories take on every turn.
 */
export interface MemoryInjectSize {
  chars: number
  tokens: number
}

const memoryInjectSize = ref<MemoryInjectSize>({ chars: 0, tokens: 0 })

export function useMemoryInjectSize() {
  return readonly(memoryInjectSize)
}

/**
 * Every stored memory for the active project plus globals (design 7.11).
 *
 * The server returns both scopes INCLUDING archived / merged entries — "delete"
 * is an archive and the list has to be able to show what is there. Filtering
 * to what is injected is `isLiveMemory` at the display layer, so the raw list
 * stays lossless.
 */
export async function fetchMemories(): Promise<MemoryEntry[]> {
  const data = await apiGet<{
    global?: MemoryEntry[]
    project?: MemoryEntry[]
    inject_chars?: number
    inject_tokens?: number
  }>(withProject('/api/self-improve/memory'))
  memoryInjectSize.value = {
    chars: Number(data?.inject_chars) || 0,
    tokens: Number(data?.inject_tokens) || 0,
  }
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

/** Bring a deleted memory back, while its retention window (default 7 days) is
 * still open. Once the purge has run there is nothing left to restore.
 */
export async function restoreMemory(id: string): Promise<void> {
  await apiPost(withProject(`/api/self-improve/memory/${encodeURIComponent(id)}/restore`), {})
}

/**
 * Move one memory between 项目 and 全局 — the card's 升为全局 / 降为项目 button.
 *
 * It is a move, not a copy: the entry leaves the source scope's file. The scope
 * rides in the query (like every other memory call) so a project switch cannot
 * point it at the wrong project.
 */
export async function moveMemoryScope(id: string, scope: 'global' | 'project'): Promise<MemoryEntry> {
  return apiPost<MemoryEntry>(
    withProject(`/api/self-improve/memory/${encodeURIComponent(id)}/scope`),
    { scope },
  )
}

/**
 * 钉住 / 取消钉住一条记忆（卡片上的图钉按钮）。钉住 = 锁定：用户和 AI 都删不掉，
 * AI 也不能改它的内容；只有用户自己能改内容或取消钉住。
 */
export async function setMemoryPinned(id: string, pinned: boolean): Promise<MemoryEntry> {
  return apiPost<MemoryEntry>(
    withProject(`/api/self-improve/memory/${encodeURIComponent(id)}/pin`),
    { pinned },
  )
}

/**
 * Empty the 回收站 memory section: every deleted entry is thrown away at once,
 * without waiting for the retention window.
 */
export async function clearDeletedMemory(): Promise<void> {
  await apiPost(withProject('/api/self-improve/memory/clear-deleted'), {})
}

/**
 * Throw ONE deleted memory away for good — the per-card 删除 button in the
 * trash. Unlike deleteMemory (an archive, restorable during the retention
 * window) this cannot be undone.
 */
export async function purgeDeletedMemory(id: string): Promise<void> {
  await apiPost(withProject(`/api/self-improve/memory/${encodeURIComponent(id)}/purge`), {})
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
 *
 * `limit` is how many sessions THIS pass takes on (the run dialog's number);
 * omitted ⇒ the server uses the configured max_sessions_per_run.
 */
export async function runNow(limit?: number): Promise<RunNowResult> {
  const before = status.value.lastRun?.at ?? null
  manualRunning.value = true
  const token = ++watchToken
  try {
    await apiPost(
      '/api/self-improve/run',
      { projectPath: projectRoot, ...(limit && limit > 0 ? { limit } : {}) },
      { timeoutMs: RUN_TIMEOUT_MS },
    )
    return await watchRun(token, before)
  } catch (e) {
    if (token === watchToken) manualRunning.value = false
    throw e
  }
}

/**
 * Stop the pass in flight (the panel's 停止 button).
 *
 * The server cancels the current pass: what has been processed keeps its
 * ledger rows, the rest stays pending. Resolves with `stopped: false` when the
 * click landed after the pass had already ended on its own — not an error.
 */
export async function stopRun(): Promise<{ stopped: boolean }> {
  const data = await apiPost<{ stopped?: boolean }>('/api/self-improve/run/stop', {})
  return { stopped: data?.stopped === true }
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
    // Superseded (reset, or a second click) — the newer watcher owns the flag
    // and the status. This watcher only lets its caller exit; it writes nothing.
    let timer: ReturnType<typeof setTimeout> | null = null
    const arm = (delay: number): void => {
      timer = setTimeout(() => {
        if (timer !== null) watchTimers.delete(timer)
        timer = null
        void tick()
      }, delay)
      watchTimers.add(timer)
    }
    const tick = async (): Promise<void> => {
      if (token !== watchToken) {
        resolve({ run: status.value.lastRun, added: 0 })
        return
      }
      try {
        const next = adopt(await apiGet<Partial<SelfImproveStatus>>(withProject('/api/self-improve/status')))
        // Re-check after the await: a reset or second run may have landed
        // while the request was in flight; its status must not be overwritten.
        if (token !== watchToken) {
          resolve({ run: status.value.lastRun, added: 0 })
          return
        }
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
      arm(RUN_POLL_MS)
    }
    // The server starts the pass in a goroutine, so an immediate read still
    // says `running: false` with LAST night's state — which would read as
    // "finished". Wait a beat before the first read.
    arm(RUN_FIRST_POLL_MS)
  })
}

export function useSelfImprove() {
  return {
    status: readonly(status),
    statusLoaded: readonly(statusLoaded),
    running,
    refreshStatus,
  }
}

/** Test hook: reset module state between cases. */
export function _resetSelfImproveStore(): void {
  stopSelfImprovePolling()
  watchToken++
  for (const t of watchTimers) clearTimeout(t)
  watchTimers.clear()
  manualRunning.value = false
  status.value = { ...DEFAULT_STATUS }
  memoryInjectSize.value = { chars: 0, tokens: 0 }
  statusLoaded.value = false
  projectRoot = ''
  statusSeq++
  inFlight = false
  inFlightRefresh = Promise.resolve({ ok: true, status: status.value })
}
