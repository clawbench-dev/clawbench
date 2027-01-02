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

/**
 * 「查看某次运行的快照」的外部请求（运行详情头部的「流程快照」入口）。
 * 快照页在工作流页签里打开，按运行 id 定位（图的来源就是这次运行的冻结快照，
 * 流程后来被删了也照样能看）。消费方读到后清空。
 */
export const openSnapshotRequest = ref<{ runId: string; workflowId: string } | null>(null)

export function requestOpenSnapshot(runId: string, workflowId: string) {
  openSnapshotRequest.value = { runId, workflowId }
}
