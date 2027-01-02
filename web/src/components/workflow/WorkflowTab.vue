<template>
  <div class="workflow-tab" v-show="active">
    <WorkflowList
      v-if="!editing && !snapshotRunId"
      ref="listRef"
      @open="openEditor"
      @created="onCreated"
    />
    <WorkflowCanvas
      v-else-if="snapshotRunId"
      :key="`snap-${snapshotRunId}`"
      :workflow-id="snapshotWorkflowId"
      :snapshot-run-id="snapshotRunId"
      @back="closeSnapshot"
      @open-exec="openExecution"
    />
    <WorkflowCanvas
      v-else
      :key="editing ?? ''"
      ref="canvasRef"
      :workflow-id="editing as string"
      @back="closeEditor"
      @run-started="onRunStarted"
      @deleted="onDeleted"
      @open-snapshot="openSnapshot"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * Workflow dock tab: switches between the flow library and the canvas.
 *
 * The library → canvas choice is owned HERE rather than inside either child so
 * "back from the canvas" and "a template was just created" both land on the
 * same, single piece of state; neither child needs to know the other exists.
 */
import { ref, watch } from 'vue'
import { useDataRefresh } from '@/composables/useDataRevision'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { usePanelBack } from '@/composables/useBackHandler'
import WorkflowList from '@/components/workflow/WorkflowList.vue'
import WorkflowCanvas from '@/components/workflow/WorkflowCanvas.vue'
import { openWorkflowRequest } from './newRequest'
import { requestOpenWorkflowNode } from './nodeRequest'

const props = defineProps<{ active: boolean }>()

const sessionIdentity = useSessionIdentity()
const emit = defineEmits<{
  /** A manual run was created: the host should open its session. */
  'run-started': [sessionId: string]
}>()

const editing = ref<string | null>(null)
const canvasRef = ref<InstanceType<typeof WorkflowCanvas> | null>(null)
const listRef = ref<InstanceType<typeof WorkflowList> | null>(null)
/** 只读快照页：看的是这次运行冻结的图（snapshotRunId 为空 = 不在快照页）。 */
const snapshotRunId = ref<string | null>(null)
const snapshotWorkflowId = ref<string>('')

// 画布是列表页的下钻页：内滑/安卓返回等同点画布左上角的返回箭头（先过未保存守卫）。
usePanelBack('workflow', {
  active: () => props.active,
  canGoBack: () => !!editing.value || !!snapshotRunId.value,
  goBack: () => {
    if (snapshotRunId.value) void closeSnapshot()
    else void canvasRef.value?.requestBack?.()
  },
})

function openEditor(id: string) {
  editing.value = id
}

function closeEditor() {
  editing.value = null
}

/**
 * 打开某次运行的只读快照页（从画布头部的「历史快照」侧边面板进来）。
 *
 * 进快照页会卸载编辑画布（两个分支 v-else-if / v-else），所以先过它的未保存
 * 守卫：有未保存修改就弹「保存 / 放弃 / 取消」，取消就留在原地不动。
 */
async function openSnapshot(payload: { runId: string; workflowId: string }) {
  if (!payload?.runId) return
  if (editing.value && !snapshotRunId.value) {
    const ok = await canvasRef.value?.confirmLeave?.()
    if (ok === false) return
  }
  snapshotWorkflowId.value = payload.workflowId || editing.value || ''
  snapshotRunId.value = payload.runId
}

/** 快照页返回：回流程画布（没流程 id 时回列表）。 */
function closeSnapshot() {
  snapshotRunId.value = null
  if (!snapshotWorkflowId.value) editing.value = null
}

function onCreated(id: string) {
  editing.value = id
}

/**
 * 快照页的节点配置面板里点了某一次执行：切到那条运行会话并请聊天面板进那次
 * 执行的节点视图（带 execId，同一步多轮是不同会话）。
 */
async function openExecution(payload: { sessionId: string; nodeId: string; name: string; execId: string }) {
  if (!payload?.sessionId || !payload?.nodeId) return
  requestOpenWorkflowNode({
    sessionId: payload.sessionId,
    nodeId: payload.nodeId,
    name: payload.name || payload.nodeId,
    execId: payload.execId || '',
  })
  try {
    if (sessionIdentity.currentSessionId.value !== payload.sessionId) {
      // 这条运行可能是归档的（或定时触发的隐藏运行会话）：不带 includeArchived
      // 时 GET /api/ai/chat 会 404，被当成「会话没了」甩到别的会话去。跟
      // App.vue 里从任务执行跳会话同一个写法。
      await sessionIdentity.switchSession(payload.sessionId, undefined, { includeArchived: true })
    }
    sessionIdentity.openChatPanel()
  } catch {
    // 切换失败也不阻断：会话与节点视图的请求都还在，用户可以从会话列表点进去。
  }
}

/**
 * 「运行」成功后直接切到这条运行会话：它就是一条普通会话，用户应该在右边
 * 立刻看到它跑起来，而不是还停在画布上。
 *
 * 走会话本身的正式入口 `switchSession`（换身份 + 拉历史 + 订阅流），再把
 * 聊天面板激活。**不要打开会话抽屉**：抽屉会盖住运行会话本身，等你回答 /
 * 回答时用户点不到卡片。
 */
async function onRunStarted(sessionId: string) {
  editing.value = null
  snapshotRunId.value = null
  if (!sessionId) return
  try {
    await sessionIdentity.switchSession(sessionId)
    sessionIdentity.openChatPanel()
  } catch {
    // 切换失败也不阻断：会话已经建好，用户可以从会话列表点进去。
  }
  emit('run-started', sessionId)
}

function onDeleted() {
  editing.value = null
}

// 外部（应用详情页 / 应用页面）要求打开某个流程：直接进它的画布。
// immediate：页签是懒挂载的，请求可能先于组件挂载到达。
watch(
  openWorkflowRequest,
  (id) => {
    if (!id) return
    snapshotRunId.value = null
    editing.value = id
    openWorkflowRequest.value = ''
  },
  { immediate: true },
)

// 页签开着时一轮 AI 结束可能改了工作流（AI 用工具新建/修改流程）：重取列表。
// 只在列表页（没进画布、没在快照页）时拉，画布里的未保存修改不受影响。
useDataRefresh(['project'], () => {
  if (!props.active || editing.value || snapshotRunId.value) return
  void listRef.value?.reload?.()
})
</script>

<style scoped>
.workflow-tab {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
</style>
