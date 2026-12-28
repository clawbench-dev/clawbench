import { useGlobalEvents } from '@/composables/useGlobalEvents'

/**
 * `workflow_run_update` 事件：后端在运行/节点状态落库后广播的一条轻量提示
 * （`internal/plugin/workflow/notify.go`）。前端收到后自己重拉对应运行。
 *
 * 走的是「临时提示」通道：不落库、不进断线重放。所以断线期间漏掉的事件靠
 * 重连时的 `clawbench-reconnect` 补一次（回调收到 `null` 表示「重连了，全部
 * 重拉一遍」）。
 */
export interface WorkflowRunUpdate {
  run_id: string
  workflow_id: string
  session_id: string
  status: string
}

/**
 * 订阅工作流运行状态变化。回调参数：`null` = WS 重连（补刷），否则是具体
 * 那条运行的更新。返回取消订阅的函数。
 */
export function useWorkflowRunUpdates(onUpdate: (update: WorkflowRunUpdate | null) => void): () => void {
  const { onEvent } = useGlobalEvents()
  const off = onEvent((event, data) => {
    if (event !== 'workflow_run_update') return
    // 坏载荷（没有 data）直接忽略，别当成「重连」触发一次全量补拉。
    if (!data || typeof data !== 'object') return
    onUpdate(data as unknown as WorkflowRunUpdate)
  })
  const onReconnect = () => onUpdate(null)
  window.addEventListener('clawbench-reconnect', onReconnect)
  return () => {
    off?.()
    window.removeEventListener('clawbench-reconnect', onReconnect)
  }
}
