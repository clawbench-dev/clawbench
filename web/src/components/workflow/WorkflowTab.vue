<template>
  <div class="workflow-tab" v-show="active">
    <WorkflowList
      v-if="!editing"
      @open="openEditor"
      @created="onCreated"
    />
    <WorkflowCanvas
      v-else
      ref="canvasRef"
      :workflow-id="editing"
      @back="closeEditor"
      @run-started="onRunStarted"
      @deleted="onDeleted"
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
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { useFeatureBackHandler, PRIORITY_PAGE } from '@/composables/useEdgeSwipeBack'
import WorkflowList from '@/components/workflow/WorkflowList.vue'
import WorkflowCanvas from '@/components/workflow/WorkflowCanvas.vue'
import { openWorkflowRequest } from './newRequest'

const props = defineProps<{ active: boolean }>()

const sessionIdentity = useSessionIdentity()

const emit = defineEmits<{
  /** A manual run was created: the host should open its session. */
  'run-started': [sessionId: string]
}>()

const editing = ref<string | null>(null)
const canvasRef = ref<InstanceType<typeof WorkflowCanvas> | null>(null)

// 画布是列表页的下钻页：内滑/安卓返回等同点画布左上角的返回箭头（先过未保存守卫）。
useFeatureBackHandler(
  'workflow',
  () => props.active && !!editing.value,
  () => { void canvasRef.value?.requestBack?.() },
  PRIORITY_PAGE,
)

function openEditor(id: string) {
  editing.value = id
}

function closeEditor() {
  editing.value = null
}

function onCreated(id: string) {
  editing.value = id
}

/**
 * 「运行」成功后直接切到这条运行会话：它就是一条普通会话，用户应该在右边
 * 立刻看到它跑起来，而不是还停在画布上。
 *
 * 走会话本身的正式入口 `switchSession`（换身份 + 拉历史 + 订阅流），再把
 * 聊天面板激活。**不要打开会话抽屉**：抽屉会盖住运行会话本身，等待确认 /
 * 回答时用户点不到卡片。
 */
async function onRunStarted(sessionId: string) {
  editing.value = null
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
    editing.value = id
    openWorkflowRequest.value = ''
  },
  { immediate: true },
)
</script>

<style scoped>
.workflow-tab {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
</style>
