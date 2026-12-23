/**
 * 运行详情的轮询：只驱动「结构视图」的节点状态与进度。
 *
 * 为什么要有它：运行会话的消息流是实时的，但「每个节点现在什么状态、耗时
 * 多少、产出摘要」只在 `workflow_runs` / `workflow_run_nodes` 里，服务端不
 * 会把这些逐条推给前端。等用户在结构视图里盯着的时候，每 3 秒拉一次就够，
 * 状态结束后停掉。
 *
 * **刷新必须是静默的**：拉取期间不能把视图换成骨架屏（`silent` 形参）——
 * 之前会议详情就因为复用首屏 loading 标志把标题以下整块换成 spinner
 * （memory: poll_must_not_toggle_loading）。
 */
import { onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { getRun, isActiveRun, type WorkflowRun } from '@/components/workflow/api'

const TAG = 'WorkflowRunPoll'
const INTERVAL_MS = 3000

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
  let timer: ReturnType<typeof setTimeout> | null = null
  let stopped = false

  async function reload(silent = false) {
    const id = runId.value
    if (!id) {
      run.value = null
      return
    }
    if (!silent) loading.value = true
    try {
      run.value = await getRun(id)
      error.value = ''
    } catch (err) {
      appLog.w(TAG, 'reload run failed', err)
      if (!run.value) error.value = (err as Error)?.message || 'failed'
    } finally {
      loading.value = false
    }
  }

  function schedule() {
    if (timer) clearTimeout(timer)
    if (stopped) return
    timer = setTimeout(async () => {
      timer = null
      if (!enabled.value || !runId.value) {
        schedule()
        return
      }
      // 只有还在跑才需要轮询；结束的运行状态不会再变。
      if (run.value && !isActiveRun(run.value.status)) {
        schedule()
        return
      }
      await reload(true)
      schedule()
    }, INTERVAL_MS)
  }

  function stop() {
    stopped = true
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  // 换运行或重新打开视图：立即拉一次，然后进入轮询。
  watch(
    () => [runId.value, enabled.value] as const,
    ([id, on]) => {
      if (!id || !on) return
      // 已经是这条运行的旧数据时静默刷新，否则（首次打开）走 loading。
      void reload(run.value?.id === id)
      schedule()
    },
    { immediate: true },
  )

  onBeforeUnmount(stop)

  return { run, loading, error, reload, stop }
}
