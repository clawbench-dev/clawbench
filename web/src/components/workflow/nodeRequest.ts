import { ref } from 'vue'

/**
 * 「打开某次运行的某个节点会话」的外部请求（会话列表里的工作流行，点它下面
 * 正在执行的节点子行）。聊天面板消费后清空。
 *
 * 走模块级 ref 而不是事件链：发起方在会话列表（可能挂在侧栏，也可能挂在
 * 移动端抽屉），消费方是聊天面板，两者中间隔着 App 与好几个壳组件。
 * 跟 `newRequest.ts` 里那几个请求同一个套路。
 */
export interface OpenWorkflowNodeRequest {
  /** 运行会话 id（= 那条 workflow 会话）。 */
  sessionId: string
  nodeId: string
  /** 节点名（节点视图顶部「正在与：… 对话」显示用）。 */
  name: string
  /** 那次执行的记录 id（`workflow_run_nodes.id`），空 = 该节点最近一次执行。 */
  execId: string
}

export const openWorkflowNodeRequest = ref<OpenWorkflowNodeRequest | null>(null)

export function requestOpenWorkflowNode(req: OpenWorkflowNodeRequest) {
  openWorkflowNodeRequest.value = req
}
