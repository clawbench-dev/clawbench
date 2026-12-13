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
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import type {
  ApplyResult,
  DecisionKind,
  LastRun,
  SelfImproveStatus,
  SkillHistory,
  Suggestion,
  SuggestionStatus,
  VersionDetail,
} from './types'

const TAG = 'SelfImprove'

/** One minute: a badge that lags a nightly run by a minute is still useful. */
const POLL_MS = 60_000

/** Applying edits skills one at a time; a batch easily outlives the 10s default. */
const APPLY_TIMEOUT_MS = 120_000
/** Reverting rewrites one file and takes a snapshot first — give it a margin. */
const REVERT_TIMEOUT_MS = 30_000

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

export const pending = computed(() => status.value.pending)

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
      const data = await apiGet<Partial<SelfImproveStatus>>(withProject('/api/self-improve/status'))
      status.value = { ...DEFAULT_STATUS, ...data, lastRun: { ...DEFAULT_STATUS.lastRun, ...(data.lastRun ?? {}) } }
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

export async function fetchSuggestions(statusFilter: SuggestionStatus): Promise<Suggestion[]> {
  const data = await apiGet<{ items?: Suggestion[] }>(
    withProject(`/api/self-improve/suggestions?status=${statusFilter}`),
  )
  return Array.isArray(data.items) ? data.items : []
}

export async function decideSuggestion(id: string, decision: DecisionKind): Promise<void> {
  await apiPost(`/api/self-improve/suggestions/${encodeURIComponent(id)}/decision`, {
    decision,
    projectPath: projectRoot,
  })
  await refreshStatus()
}

export async function applyAgreed(): Promise<ApplyResult> {
  const result = await apiPost<ApplyResult>(
    '/api/self-improve/apply',
    { projectPath: projectRoot },
    { timeoutMs: APPLY_TIMEOUT_MS },
  )
  await refreshStatus()
  return result
}

export async function fetchHistory(): Promise<SkillHistory[]> {
  const data = await apiGet<{ skills?: SkillHistory[] }>(withProject('/api/self-improve/history'))
  return Array.isArray(data.skills) ? data.skills : []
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
    refreshStatus,
  }
}

/** Test hook: reset module state between cases. */
export function _resetSelfImproveStore(): void {
  stopSelfImprovePolling()
  status.value = { ...DEFAULT_STATUS }
  statusLoaded.value = false
  projectRoot = ''
  inFlight = false
}
