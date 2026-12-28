import { ref, reactive, computed, type Ref } from 'vue'
import { apiGet, apiPut } from '@/utils/api'
import { cancelExecution as cancelExecutionAction } from '@/utils/taskExecUtils.ts'
import { useToast } from '@/composables/useToast.ts'
import { useDialog } from '@/composables/useDialog.ts'
import { useTaskTab, recordTaskJumpOrigin } from '@/composables/useTaskTab.ts'
import { useSessionIdentity } from '@/composables/useSessionIdentity.ts'
import { useChatRender } from '@/composables/useChatRender.ts'
import { gt } from '@/composables/useLocale'
import { appLog } from '@/utils/appLog'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout.ts'

const TAG = 'TaskHistory'

interface TaskRef {
  id: number
}

interface TaskExecution {
  id: number
  status: string
  createdAt: string
  sessionId: string
  content: string
  isUnread: boolean
  startedAt?: string
  ID?: number
  blocks?: unknown
  metadata?: unknown
  preview?: string
  /** Forge event that triggered this run, when it was event-triggered. */
  eventUrl?: string
  eventSummary?: string
  /** Gating script result, present only when the task has a script. */
  script?: { exitCode: number; stdout: string; stderr: string; durationMs: number }
  /**
   * Running-execution phase: "script" (the optional pre-AI script) or "ai"
   * (the AI turn). Only present on entries from the in-memory running map
   * (`runningExecutions`); completed DB rows have no phase.
   */
  phase?: string
}

interface UseTaskHistoryOptions {
  task: Ref<TaskRef | null>
}

const PAGE_SIZE = 10

export function useTaskHistory(options: UseTaskHistoryOptions) {
  const { task } = options
  const toast = useToast()
  const dialog = useDialog()
  const { loadTasks } = useTaskTab()
  const identity = useSessionIdentity()
  const { isWideScreen } = useWideScreenLayout()

  const chatRender = useChatRender({ messages: ref([]), theme: ref('light'), currentSessionId: ref('') })

  const loading = ref(false)
  const loadingMore = ref(false)
  const hasMore = ref(false)
  /**
   * Append failure: the rows already loaded stay on screen and only the list
   * footer shows the problem. While set the infinite-scroll sentinel stays
   * disarmed, otherwise the still-visible sentinel would re-fire loadMore in
   * a loop. Cleared on the next successful page / retry.
   */
  const loadMoreError = ref('')
  const executions = ref<TaskExecution[]>([])
  const runningExecutions = ref<TaskExecution[]>([])

  // Unified list: running executions first (normalized to same shape), then completed
  // Filter out running records from DB list to avoid duplication with runningExecutions
  // (runningExecutions comes from in-memory map via GET /api/tasks/{id},
  //  executions comes from DB via GET /api/tasks/{id}/executions which also includes running records)
  const allExecutions = computed(() => {
    const running = runningExecutions.value.map(exec => ({
      ...exec,
      status: 'running',
      createdAt: exec.startedAt,
      sessionId: exec.id, // RunningExecutionView.id is the session ID
    }))
    const completed = executions.value.filter(exec => exec.status !== 'running')
    return [...running, ...completed]
  })

  function isRunning(exec: TaskExecution): boolean {
    return exec.status === 'running'
  }

  /**
   * A running entry belonging to the pre-AI script phase rather than an AI
   * turn. The backend keys a script-phase run by a synthetic `script-<taskID>`
   * id and marks it `phase: "script"`; the AI phase uses the session id.
   */
  function isScriptPhase(exec: TaskExecution): boolean {
    return exec.phase === 'script'
  }

  // Track previous running count to detect completions.
  // Counts the AI phase only: a script-phase run is a precondition, not an AI
  // execution, and its end must not look like a completed AI run.
  let prevRunningCount = 0
  // Total running count (both phases), used only to know when the DB history
  // gained a row — a finished script leaves a `skipped`/`cancelled` record that
  // would otherwise never be fetched.
  let prevTotalRunning = 0
  // Last-seen task runCount. A fast skip (`git diff --quiet`, `test -f`) can
  // start AND finish between two 5s ticks, so it is never observed as running
  // and the count heuristic above misses it entirely. runCount is bumped by the
  // backend for every finished run, including script-only skips, so a change
  // is a precise "the DB history gained a row" signal.
  let prevRunCount: number | null = null

  // Track just-completed execution IDs for entry animation
  const justCompletedIds = reactive(new Set<string>())

  // Timers for auto-clearing just-completed IDs
  const justCompletedTimers = new Map<string, ReturnType<typeof setTimeout>>()

  // ISS-015: Track locally-read execution IDs to prevent unread flash-back
  const locallyReadIds = reactive(new Set<number>())

  // ISS-016: AbortController for cancelling in-flight requests on task change/unmount
  let abortController = new AbortController()

  // Concurrency guard: prevent overlapping loadExecutions() calls
  let loadExecutionsInFlight = false

  function getSignal(): AbortSignal {
    return abortController.signal
  }

  /** Called when task ID changes — aborts in-flight requests and resets state */
  function onTaskChange(): void {
    abortController.abort()
    abortController = new AbortController()
    prevRunningCount = 0
    prevTotalRunning = 0
    prevRunCount = null
    loadExecutionsInFlight = false
    // Clear just-completed tracking
    for (const timer of justCompletedTimers.values()) {
      clearTimeout(timer)
    }
    justCompletedTimers.clear()
    justCompletedIds.clear()
    // 行内展开的脚本结果属于上一个任务的行，切任务时清掉，否则可能命中同 id 的行。
    expandedScriptExecId.value = null
  }

  function isUnreadDisplay(exec: TaskExecution): boolean {
    return exec.isUnread && !locallyReadIds.has(exec.id)
  }

  function isJustCompleted(exec: TaskExecution): boolean {
    // Running executions use 'id' (session ID), completed use 'sessionId'
    const sessionId = exec.sessionId || String(exec.id)
    return !!sessionId && justCompletedIds.has(sessionId)
  }

  function parseExecution(exec: TaskExecution): TaskExecution {
    const { blocks, metadata } = chatRender.parseAssistantContent(exec.content)
    const preview = extractPreview(exec)
    return { ...exec, blocks, metadata, preview }
  }

  /** Initial load: fetch the first page of executions */
  async function loadExecutions(): Promise<void> {
    if (!task.value?.id) return
    if (loadExecutionsInFlight) return
    loadExecutionsInFlight = true
    loading.value = true
    try {
      const data = await apiGet<{ executions: TaskExecution[]; hasMore?: boolean }>(
        `/api/tasks/${task.value.id}/executions?limit=${PAGE_SIZE}`,
        { signal: abortController.signal },
      )
      const rawExecutions = data.executions || []
      executions.value = rawExecutions.map(parseExecution)
      hasMore.value = !!data.hasMore
      loadMoreError.value = ''
    } catch (err: unknown) {
      // Don't report AbortError (expected when switching tasks)
      if (err instanceof Error && err.name !== 'AbortError') {
        appLog.e(TAG, 'Failed to load executions:', err)
      }
    } finally {
      loading.value = false
      loadExecutionsInFlight = false
    }
  }

  /** Load the next page of executions (appended to existing list) */
  async function loadMoreExecutions(): Promise<void> {
    if (!task.value?.id || loadingMore.value || !hasMore.value) return
    loadingMore.value = true
    try {
      // Derive cursor from the last completed execution
      const completed = executions.value.filter(exec => exec.status !== 'running')
      const last = completed[completed.length - 1]
      if (!last) return
      const cursor = encodeURIComponent(last.createdAt)
      const cursorId = encodeURIComponent(last.id)
      const data = await apiGet<{ executions: TaskExecution[]; hasMore?: boolean }>(
        `/api/tasks/${task.value.id}/executions?limit=${PAGE_SIZE}&cursor=${cursor}&cursor_id=${cursorId}`,
        { signal: abortController.signal },
      )
      const more = (data.executions || []).map(parseExecution)
      if (more.length > 0) {
        // Only append non-running completed executions (running come from in-memory map)
        executions.value = [...executions.value, ...more.filter(e => e.status !== 'running')]
      }
      hasMore.value = !!data.hasMore
      loadMoreError.value = ''
    } catch (err: unknown) {
      if (err instanceof Error && err.name !== 'AbortError') {
        appLog.e(TAG, 'Failed to load more executions:', err)
        // Surface the failure instead of swallowing it: hasMore stays true, so
        // the still-visible sentinel would otherwise retry in an endless loop.
        loadMoreError.value = gt('task.exec.loadMoreFailed')
      }
    } finally {
      loadingMore.value = false
    }
  }

  /** Retry a failed append page (footer button): clear the guard, fetch again. */
  async function retryLoadMoreExecutions(): Promise<void> {
    loadMoreError.value = ''
    await loadMoreExecutions()
  }

  /** Full reload: fetch all executions from scratch (used after delete/cancel) */
  async function reloadExecutions(): Promise<void> {
    if (!task.value?.id) return
    try {
      const data = await apiGet<{ executions: TaskExecution[]; hasMore?: boolean }>(
        `/api/tasks/${task.value.id}/executions?limit=${PAGE_SIZE}`,
        { signal: abortController.signal },
      )
      const rawExecutions = data.executions || []
      executions.value = rawExecutions.map(parseExecution)
      hasMore.value = !!data.hasMore
      loadMoreError.value = ''
    } catch (err: unknown) {
      if (err instanceof Error && err.name !== 'AbortError') {
        appLog.e(TAG, 'Failed to reload executions:', err)
      }
    }
  }

  async function loadRunningStatus(): Promise<void> {
    if (!task.value?.id) return
    try {
      const data = await apiGet<{ runningExecutions: TaskExecution[]; runCount?: number }>(
        `/api/tasks/${task.value.id}`,
        { signal: abortController.signal },
      )
      const newRunning = data.runningExecutions || []
      // Completion bookkeeping is AI-only: a script-phase entry is not an AI
      // execution, so it must never fire the "just completed" flash/refresh.
      const newCount = newRunning.filter(exec => !isScriptPhase(exec)).length
      const newTotal = newRunning.length
      // A runCount change means a run finished and wrote a history row — the
      // only reliable signal for a script that started and finished between
      // two ticks (never observed as running). The count heuristics below
      // still handle the AI phase, whose completion drives the flash.
      const runCountChanged = prevRunCount !== null && data.runCount !== undefined && data.runCount !== prevRunCount
      // When running count decreases, an execution just completed — refresh the completed list
      if (prevRunningCount > 0 && newCount < prevRunningCount) {
        // Mark previous running executions as just-completed for entry animation
        for (const exec of runningExecutions.value) {
          // A script-phase entry has no session to match against a DB row, and
          // its end is not an AI completion — skip it.
          if (isScriptPhase(exec)) continue
          const execId = String(exec.id || exec.ID || '')
          if (execId && !justCompletedIds.has(execId)) {
            justCompletedIds.add(execId)
            // Auto-clear after 3s
            const timer = setTimeout(() => {
              justCompletedIds.delete(execId)
              justCompletedTimers.delete(execId)
            }, 3000)
            justCompletedTimers.set(execId, timer)
          }
        }
        reloadExecutions()
      } else if (runCountChanged) {
        // No running entry was ever seen, but the run count moved: a fast skip
        // (or any run that came and went inside one poll interval) left a DB
        // row that no task_update event will announce for the script phase.
        reloadExecutions()
      } else if (prevTotalRunning > 0 && newTotal < prevTotalRunning) {
        // A script-phase run ended without an AI phase ever starting (it was
        // skipped or cancelled). No completion effect — the run never notified
        // — but its DB row (`skipped` / `cancelled`) must be pulled in, and no
        // task_update event is emitted for the script phase to do it for us.
        reloadExecutions()
      }
      prevRunningCount = newCount
      prevTotalRunning = newTotal
      if (data.runCount !== undefined) prevRunCount = data.runCount
      runningExecutions.value = newRunning
    } catch {
      // Silently ignore — polling will retry
    }
  }

  async function cancelExecution(execId: string): Promise<void> {
    if (!task.value?.id) return
    const cancelled = await cancelExecutionAction({
      taskId: task.value.id,
      executionId: execId,
    })
    if (cancelled) await loadRunningStatus()
  }

  async function deleteExecution(execId: number): Promise<void> {
    if (!task.value?.id) return
    if (!await dialog.confirm(gt('task.exec.confirmDeleteExecution'))) return
    try {
      await apiPut(`/api/tasks/${task.value.id}`, {
        action: 'deleteExecution',
        executionId: String(execId),
      })
      toast.show(gt('task.exec.executionDeleted'), { icon: 'success', type: 'success' })
    } catch {
      toast.show(gt('task.actionFailed'), { icon: 'error', type: 'error' })
      return
    }
    await reloadExecutions()
  }

  async function deleteAllExecutions(): Promise<void> {
    if (!task.value?.id) return
    if (!await dialog.confirm(gt('task.exec.confirmDeleteAll'), { dangerous: true })) return
    try {
      await apiPut(`/api/tasks/${task.value.id}`, {
        action: 'deleteAllExecutions',
      })
      toast.show(gt('task.exec.allExecutionsDeleted'), { icon: 'success', type: 'success' })
    } catch {
      toast.show(gt('task.actionFailed'), { icon: 'error', type: 'error' })
      return
    }
    await reloadExecutions()
  }

  /**
   * Mark every finished execution of this task as read (the backend's
   * "mark all read": `action: "read"` with no executionId writes read_at on
   * each non-running row).
   *
   * The flag is flipped locally instead of reloading: reloadExecutions() only
   * refetches the first page, so a user who scrolled deep would have the list
   * collapse to 10 rows just for marking things read. The mirror of the
   * backend's rule is deliberate — `skipped` is excluded because a
   * content-free skip is never counted as unread in the first place
   * (see scanExecutionRow in internal/handler/scheduler.go).
   */
  async function markAllRead(): Promise<void> {
    if (!task.value?.id) return
    try {
      await apiPut(`/api/tasks/${task.value.id}`, { action: 'read' })
    } catch {
      toast.show(gt('task.actionFailed'), { icon: 'error', type: 'error' })
      return
    }
    for (const exec of executions.value) {
      if (exec.status !== 'running' && exec.status !== 'skipped') exec.isUnread = false
    }
    // The task list's per-task badge comes from its own fetch, not from this
    // list, so refresh it — otherwise the list view keeps the old count until
    // the next unrelated reload.
    await loadTasks()
  }

  async function markExecRead(execId: string): Promise<void> {
    if (!task.value?.id || !execId) return
    try {
      await apiPut(`/api/tasks/${task.value.id}`, {
        action: 'read',
        executionId: execId,
      })
    } catch {
      // Silently ignore read-mark failures
    }
  }

  /** 当前在行内展开脚本结果的那次执行（只有无会话的执行会用到）。 */
  const expandedScriptExecId = ref<number | null>(null)

  /**
   * 一次执行原本没有独立的「执行详情页」——它就是一条会话（会话内执行绑定到
   * 用户的对话、独立执行是每跑一次新建的 ⏰ 会话、工作流执行挂在运行会话上）。
   * 所以点开 = 切到那条会话，由聊天面板渲染（定时任务会话与归档会话走只读壳）。
   *
   * 脚本阶段 skipped / cancelled 的执行没有会话（脚本没通过门控，AI 从没跑）：
   * 这类没有可跳的目标，改为在行内展开脚本结果（退出码 + stdout/stderr）。
   */
  async function openDetail(exec: TaskExecution): Promise<void> {
    if (exec.isUnread && !locallyReadIds.has(exec.id)) {
      locallyReadIds.add(exec.id)
      markExecRead(String(exec.id))
    }
    // 脚本阶段：完成的 skipped/cancelled 行没有 sessionId，运行中的那一行则把
    // `script-<taskID>` 当 sessionId 填着（见 allExecutions）——它不是会话，拿去
    // 切会话会 404，loadHistory 的 404 分支会把用户甩到别的会话。一律走行内展开。
    if (!exec.sessionId || isScriptPhase(exec) || String(exec.sessionId).startsWith('script-')) {
      expandedScriptExecId.value = expandedScriptExecId.value === exec.id ? null : exec.id
      return
    }
    // The session opens in the chat panel, which on a narrow screen switches
    // the tab away from the task detail — record the task panel as the origin
    // so Back returns there instead of falling through to "swipe again to
    // exit". On a wide screen the task panel stays in the left column, where
    // its own back handler already unwinds a level: recording there would only
    // make returnToOrigin() a no-op that eats a press.
    if (!isWideScreen.value) recordTaskJumpOrigin()
    await identity.switchSession(exec.sessionId, undefined, { includeArchived: true })
    identity.openChatPanel()
  }

  /** Extract a short preview string for the execution list. */
  function extractPreview(exec: TaskExecution): string {
    const { blocks } = chatRender.parseAssistantContent(exec.content)
    for (const block of blocks) {
      if (block.type === 'text' && block.text) {
        const text = String(block.text)
        const clean = text
          .replace(/<scheduled-task\s+id="[^"]+"\s*\/>/g, '')
          .replace(/[#*`_~[\]()]/g, '')
          .trim()
        if (clean) {
          return clean.length > 120 ? clean.substring(0, 120) + '...' : clean
        }
      }
    }
    return ''
  }

  return {
    loading,
    loadingMore,
    hasMore,
    loadMoreError,
    executions,
    runningExecutions,
    allExecutions,
    isRunning,
    isScriptPhase,
    isJustCompleted,
    locallyReadIds,
    loadExecutions,
    loadMoreExecutions,
    retryLoadMoreExecutions,
    reloadExecutions,
    loadRunningStatus,
    cancelExecution,
    deleteExecution,
    deleteAllExecutions,
    markAllRead,
    markExecRead,
    openDetail,
    expandedScriptExecId,
    isUnreadDisplay,
    getSignal,
    onTaskChange,
  }
}
