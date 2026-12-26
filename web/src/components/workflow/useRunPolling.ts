/**
 * 运行详情：跟着后端的 `workflow_run_update` 事件刷新（不再定时轮询）。
 *
 * 运行会话的消息流是实时的，但「每个节点现在什么状态、产出摘要」只在
 * `workflow_runs` / `workflow_run_nodes` 里。后端每次把运行/节点状态落库后
 * 广播一条 `workflow_run_update`（见 internal/plugin/workflow/notify.go），
 * 这里收到且是自己的那条运行就静默重拉详情。
 *
 * 事件走临时提示通道（不落库、不重放），所以 WS 重连后补拉一次，避免断线
 * 期间漏掉状态变化。
 *
 * **刷新必须是静默的**：拉取期间不能把视图换成骨架屏（`silent` 形参）——
 * 之前会议详情就因为复用首屏 loading 标志把标题以下整块换成 spinner
 * （memory: poll_must_not_toggle_loading）。
 */
import { onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { getRun, type WorkflowRun } from '@/components/workflow/api'
import { useWorkflowRunUpdates } from './runUpdates'

const TAG = 'WorkflowRun'

export function useRunPolling(
  runId: Ref<string | null>,
  enabled: Ref<boolean>,
): {
  run: Ref<WorkflowRun | null>
  loading: Ref<boolean>
  error: Ref<string>
  reload: (silent?: boolean) => Promise<void>
  stop: () => void
} {
  const run = ref<WorkflowRun | null>(null)
  const loading = ref(false)
  const error = ref('')
  let stopped = false
  let refreshTimer: ReturnType<typeof setTimeout> | null = null

  async function reload(silent = false) {
    const id = runId.value
    if (!id) {
      run.value = null
      return
    }
    if (!silent) loading.value = true
    try {
      const fresh = await getRun(id)
      // 等回来时已经换到别的运行了：旧响应不能覆盖新运行的详情。
      if (id !== runId.value) return
      run.value = fresh
      error.value = ''
    } catch (err) {
      appLog.w(TAG, 'reload run failed', err)
      if (id === runId.value && !run.value) error.value = (err as Error)?.message || 'failed'
    } finally {
      // 过期响应的 finally 不能把「新运行正在 loading」的标志提前关掉。
      if (id === runId.value) loading.value = false
    }
  }

  /** 事件触发的防抖重拉（一次状态跃迁可能连发几条）。 */
  function scheduleRefresh() {
    if (stopped) return
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => {
      refreshTimer = null
      if (!enabled.value || !runId.value) return
      void reload(true)
    }, 150)
  }

  function stop() {
    stopped = true
    if (refreshTimer) {
      clearTimeout(refreshTimer)
      refreshTimer = null
    }
  }

  // 订阅后端的状态变化事件（含 WS 重连补刷）。
  const offUpdates = useWorkflowRunUpdates((update) => {
    if (stopped) return
    // 重连（null）：补拉一次。
    if (!update) {
      scheduleRefresh()
      return
    }
    // 只认当前这条运行；换运行后旧事件忽略。
    if (runId.value && update.run_id && update.run_id !== runId.value) return
    scheduleRefresh()
  })

  // 换运行或重新打开视图：立即拉一次；之后靠事件推进。
  watch(
    () => [runId.value, enabled.value] as const,
    ([id, on]) => {
      if (!id || !on) return
      // 已经是这条运行的旧数据时静默刷新，否则（首次打开）走 loading。
      void reload(run.value?.id === id)
    },
    { immediate: true },
  )

  onBeforeUnmount(() => {
    stop()
    offUpdates()
  })

  return { run, loading, error, reload, stop }
}
