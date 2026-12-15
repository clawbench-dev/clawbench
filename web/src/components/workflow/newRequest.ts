import { ref } from 'vue'

/**
 * 「新建流程」的外部请求（新建会话抽屉里选了「工作流 → 新建流程」）。
 *
 * 用递增计数而不是布尔：连点两次也要各自生效。工作流页签是懒挂载的，请求
 * 可能先于组件挂载到达，所以消费方要用 immediate watch，挂载后补一次。
 */
export const newWorkflowRequest = ref(0)

export function requestNewWorkflow() {
  newWorkflowRequest.value += 1
}

/**
 * 「打开某个已有流程」的外部请求（应用详情页、应用页面点了自带的流程）。
 * 空串表示没有待处理的请求；消费方读到后清空，避免下次挂载又自动打开一遍。
 */
export const openWorkflowRequest = ref('')

export function requestOpenWorkflow(id: string) {
  openWorkflowRequest.value = id
}
