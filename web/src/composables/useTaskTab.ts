import { ref, type Ref } from 'vue'
import { store } from '@/stores/app'
import { playNotificationSound } from '@/composables/useNotificationSound'
import { showBrowserNotification } from '@/composables/useNotification'
import { gt } from '@/composables/useLocale'
import { appLog } from '@/utils/appLog'

interface TaskItem {
  id: number
  name: string
  status: string
  unreadCount: number
  runningCount: number
  runCount: number
}

interface TaskExecData {
  id: number
  sessionId?: string
  content?: string
  [key: string]: unknown
}

// Module-level singleton refs (shared across all consumers)
const currentView = ref<'list' | 'settings'>('list')
const selectedTaskId = ref<number | null>(null)
const selectedExecId = ref<string | null>(null)
const selectedExecData = ref<TaskExecData | null>(null)
const execDetailOpen = ref(false)
const formViewOpen = ref(false)
const formMode = ref<'create' | 'edit'>('create')

// Whether the task list has been fetched successfully for the current project.
// The store starts empty, so "task id not in store" is ambiguous between
// "not loaded yet" and "deleted" — only the latter may be reported as missing
// (same rule as useChatRender's empty-list handling). Flipped on the first
// successful loadTasks() and reset on project switch (resetTaskTabState).
const tasksLoaded = ref(false)

const TAG = 'TaskTab'

// AbortController for loadTasks — aborts previous in-flight request
let loadTasksAbortController: AbortController | null = null

// Debounce timer for onTaskEvent — coalesces rapid WS events into single loadTasks()
let onTaskEventDebounceTimer: ReturnType<typeof setTimeout> | null = null

// Guard: when markAllTasksRead is in progress, suppress loadTasks
// from overwriting taskUnreadCount back to non-zero (race condition fix)
let markingReadInProgress = false

// Track per-task running counts to detect completion transitions
const prevRunningCounts = new Map<number, number>()

// Dedup: track task IDs that have already fired completion notification
// to avoid repeated sound/notification on subsequent polls
const notifiedTaskCompletions = new Set<string>()

// Timer for clearing taskJustCompleted flag
let justCompletedTimer: ReturnType<typeof setTimeout> | null = null

// Callback registered by App.vue to switch the main tab
let switchTabCallback: ((tab: string) => void) | null = null

/** Register the switchTab callback from App.vue so notifications can navigate */
export function registerSwitchTab(cb: (tab: string) => void) {
    switchTabCallback = cb
}

/** Reset all task tab navigation state (for project switch) */
export function resetTaskTabState() {
    currentView.value = 'list'
    selectedTaskId.value = null
    selectedExecId.value = null
    selectedExecData.value = null
    execDetailOpen.value = false
    formViewOpen.value = false
    formMode.value = 'create'
    tasksLoaded.value = false
}

/** Called when a task execution completes (runningCount drops to 0) */
function onTaskCompleted(task: TaskItem) {
    // Sound + haptic + system notification. Whether a system notification is
    // actually shown is decided inside showBrowserNotification, gated by the
    // local `desktopNotification` setting and by page focus — NOT by the
    // server-side push_mode (which selects the mobile/IM channel).
    playNotificationSound()
    try {
        showBrowserNotification(task.name || gt('task.title'), {
            body: gt('task.exec.completed'),
            tag: `task-completed-${task.id}`,
            onClick: () => {
                if (switchTabCallback) switchTabCallback('tasks')
            },
            // The native shells (Electron, Android) do not run `onClick` — they
            // deliver a nav payload to the renderer instead. Without this the
            // desktop click did nothing at all: the main process raised the
            // window, the payload had no task id, and the renderer had no event
            // to handle. `taskId` also opens the task's own detail rather than
            // only raising the tasks tab.
            nav: { taskId: String(task.id) },
        })
    } catch {
        // Non-critical
    }
    // Set just-completed flag for dock flash animation
    store.state.taskJustCompleted = true
    if (justCompletedTimer) clearTimeout(justCompletedTimer)
    justCompletedTimer = setTimeout(() => {
        store.state.taskJustCompleted = false
        justCompletedTimer = null
    }, 2000)
}

// --- Module-level data methods ---

/**
 * Value-compare two task records from the list endpoint.
 *
 * The list payload is flat (primitives plus ISO time strings), so a field-by-
 * field comparison is exact. Nested values are compared by value too, so a
 * future array/object field cannot silently reintroduce the reference-equality
 * blind spot.
 */
function sameTask(a: Record<string, unknown>, b: Record<string, unknown>): boolean {
    if (a === b) return true
    const aKeys = Object.keys(a)
    if (aKeys.length !== Object.keys(b).length) return false
    for (const key of aKeys) {
        const av = a[key]
        const bv = b[key]
        if (av === bv) continue
        if (typeof av !== 'object' || typeof bv !== 'object' || av === null || bv === null) return false
        if (JSON.stringify(av) !== JSON.stringify(bv)) return false
    }
    return true
}

async function loadTasks() {
    // Abort previous in-flight request to prevent stale response overwriting fresh data
    if (loadTasksAbortController) {
        loadTasksAbortController.abort()
    }
    const controller = new AbortController()
    loadTasksAbortController = controller

    try {
        const resp = await fetch('/api/tasks', { signal: controller.signal })
        // A non-OK answer is NOT "the project has no tasks": it means we do not
        // know. Leaving `tasksLoaded` false keeps the detail view from claiming
        // "task not found" — the exact misreport after a server restart, when
        // the first request went out before the clawbench_project cookie was
        // restored and came back 403.
        if (!resp.ok) {
            appLog.w(TAG, 'loadTasks failed:', resp.status, resp.statusText)
            return
        }
        const data = await resp.json() as { tasks: TaskItem[] }
        const newTasks: TaskItem[] = data.tasks || []
        // Race condition guard: if markAllTasksRead is in progress,
        // don't let a stale response flip taskUnreadCount back to non-zero
        if (!markingReadInProgress) {
            store.state.taskUnreadCount = newTasks.reduce((sum, t) => sum + (t.unreadCount || 0), 0)
        }
        // Derive running state from runningCount
        const hasRunning = newTasks.some(t => t.runningCount > 0)
        store.state.taskRunning = hasRunning

        // ── Detect task completion (runningCount dropped to 0) ──
        for (const task of newTasks) {
            const id: number = task.id
            const prevCount = prevRunningCounts.get(id) || 0
            const currCount = task.runningCount || 0
            // Completion: was running, now stopped, and has new unread results
            if (prevCount > 0 && currCount === 0) {
                const dedupKey = `${id}-${task.runCount}`
                if (!notifiedTaskCompletions.has(dedupKey)) {
                    notifiedTaskCompletions.add(dedupKey)
                    // Trigger completion effects
                    onTaskCompleted(task)
                }
            }
            prevRunningCounts.set(id, currCount)
        }
        // Clean up dedup set for deleted tasks
        const currentIds = new Set(newTasks.map(t => t.id))
        for (const key of prevRunningCounts.keys()) {
            if (!currentIds.has(key)) prevRunningCounts.delete(key)
        }
        // Clean up notifiedTaskCompletions for tasks no longer running
        // (they will be re-added if the task runs again)
        for (const key of [...notifiedTaskCompletions]) {
            const taskId = parseInt(key.split('-')[0])
            const task = newTasks.find(t => t.id === taskId)
            if (task && task.runningCount === 0) {
                notifiedTaskCompletions.delete(key)
            }
        }

        // Skip the store write only when every task is byte-for-byte equal to
        // what is already there. Comparing a hand-picked subset of fields (as
        // this did before) meant an edit to name/cronExpr/prompt/agentId/
        // repeatMode/triggerMode/eventTypes produced a list that looked
        // "unchanged", so the store kept the pre-edit objects and the detail
        // view — which reads the task out of the store — showed stale values
        // until a full page reload.
        const currentTasks = store.state.tasks as unknown as TaskItem[]
        const tasksUnchanged = currentTasks.length === newTasks.length &&
            currentTasks.every((t, i) => sameTask(t as unknown as Record<string, unknown>, newTasks[i] as unknown as Record<string, unknown>))
        if (!tasksUnchanged) {
            store.state.tasks = newTasks as unknown as Array<Record<string, unknown>>
            // Cards render their own module and read once on mount; tell them
            // the list changed so a deleted task can flip to "已删除" without a
            // page reload.
            window.dispatchEvent(new CustomEvent('clawbench-tasks-changed'))
        }
        // The list is now authoritative for this project: a task absent from it
        // is genuinely deleted, not merely unloaded. The detail view keys its
        // "task no longer exists" fallback on this.
        tasksLoaded.value = true
    } catch (e: unknown) {
        // AbortError is expected when a newer request supersedes this one
        if (e instanceof Error && e.name === 'AbortError') return
        // Network down / server restarting: the list is unknown, not empty, so
        // `tasksLoaded` stays false and the detail view keeps showing the task
        // instead of the "no longer exists" fallback.
        appLog.w(TAG, 'loadTasks error:', e)
    }
}

async function markAllTasksRead() {
    const unreadTasks = store.state.tasks.filter(t => (t as unknown as TaskItem).unreadCount > 0)
    if (unreadTasks.length === 0) return
    markingReadInProgress = true
    try {
        await Promise.all(
            unreadTasks.map(t =>
                fetch(`/api/tasks/${(t as unknown as TaskItem).id}`, {
                    method: 'PUT',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ action: 'read' }),
                }).then(r => {
                    if (!r.ok) throw new Error(`mark read failed: ${r.status}`)
                })
            )
        )
        // Optimistically clear unread counts in local store
        for (const t of store.state.tasks) {
            if ((t as unknown as TaskItem).unreadCount > 0) {
                (t as Record<string, unknown>).unreadCount = 0
            }
        }
        store.state.taskUnreadCount = 0
    } catch {
        // Mark-read failed — don't clear badge, next poll will correct
    } finally {
        markingReadInProgress = false
    }
}

// --- WS event handler ---

// Called from WS task_update event
export function onTaskEvent(data: { task_id?: string; status?: string; execution_id?: string } | undefined) {
    if (!data) return
    // Debounce: coalesce rapid WS events into a single loadTasks() call
    if (onTaskEventDebounceTimer) clearTimeout(onTaskEventDebounceTimer)
    onTaskEventDebounceTimer = setTimeout(() => {
        onTaskEventDebounceTimer = null
        loadTasks()
    }, 200)
}

export function useTaskTab() {
    // --- Navigation methods ---

    function navigateToTaskSettings(taskId: number) {
        selectedTaskId.value = taskId
        currentView.value = 'settings'
        execDetailOpen.value = false
        formViewOpen.value = false
        // Opening a task deliberately does NOT clear its unread history. Unread
        // is per execution: opening one run marks that run read. Clearing the
        // whole task here is what made the badge number impossible to act on —
        // it vanished before the user could find which run it referred to.
    }

    function goBack() {
        if (formViewOpen.value) {
            formViewOpen.value = false
        } else if (execDetailOpen.value) {
            execDetailOpen.value = false
            selectedExecId.value = null
        } else {
            currentView.value = 'list'
            selectedTaskId.value = null
        }
    }

    function navigateToList() {
        formViewOpen.value = false
        execDetailOpen.value = false
        selectedExecId.value = null
        currentView.value = 'list'
        selectedTaskId.value = null
    }

    function openExecDetail(execId: string, execData?: unknown) {
        selectedExecId.value = execId
        selectedExecData.value = (execData as TaskExecData | null) ?? null
        execDetailOpen.value = true
        // Always refresh from API — the list data may lack content/sessionId,
        // and running executions need the latest content for live preview
        refreshExecDetail()
    }

    function closeExecDetail() {
        execDetailOpen.value = false
        selectedExecId.value = null
        selectedExecData.value = null
    }

    /** Refresh the currently-viewed execution detail by re-fetching from API */
    async function refreshExecDetail() {
        if (!selectedTaskId.value || !selectedExecId.value) return
        try {
            const resp = await fetch(`/api/tasks/${selectedTaskId.value}/executions?limit=50`)
            if (!resp.ok) return
            const data = await resp.json() as { executions: TaskExecData[] }
            const exec = (data.executions || []).find(e => String(e.id) === String(selectedExecId.value) || String(e.sessionId) === String(selectedExecId.value))
            if (exec) {
                // Preserve existing content/blocks/metadata/preview if API returns null
                // (LEFT JOIN may return null content when chat_history has no matching row)
                // eslint-disable-next-line @typescript-eslint/no-unused-vars
                const { content: _execContent, ...safeFields } = exec
                const merged = { ...selectedExecData.value, ...safeFields }
                // Only overwrite content if API returned a non-null value
                if (exec.content != null) merged.content = exec.content
                // Only set messageId if it's a valid DB ID (Go int64 zero-value = 0 is invalid)
                if (!exec.messageId) delete merged.messageId
                selectedExecData.value = merged
            }
        } catch {
            // Silently ignore
        }
    }

    function openCreateForm() {
        formMode.value = 'create'
        formViewOpen.value = true
    }

    function openEditForm() {
        formMode.value = 'edit'
        formViewOpen.value = true
    }

    function closeForm() {
        formViewOpen.value = false
    }

    return {
        // Navigation state
        currentView: currentView as Ref<'list' | 'settings'>,
        selectedTaskId,
        selectedExecId,
        selectedExecData,
        execDetailOpen,
        formViewOpen,
        formMode: formMode as Ref<'create' | 'edit'>,
        // True once the list has loaded successfully for the current project —
        // callers use it to tell "deleted" apart from "not fetched yet".
        tasksLoaded,

        // Navigation methods
        navigateToTaskSettings,
        navigateToList,
        goBack,
        openExecDetail,
        closeExecDetail,
        refreshExecDetail,
        openCreateForm,
        openEditForm,
        closeForm,

        // Data methods
        loadTasks,
        markAllTasksRead,
    }
}
