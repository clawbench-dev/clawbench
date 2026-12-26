<template>
  <!-- 运行概览的底部命令栏：只放对整条运行下达的命令——暂停 / 继续 / 取消运行。
       查看快照在时间轴顶部，交互式 / 无人值守在顶部状态条，待开始的输入在时间轴
       顶部卡片里（四类东西各在各家）。没有可下的命令（终态）时整条不渲染。 -->
  <div
    v-if="!nodeChat && (showPause || showResume || showCancel)"
    class="wf-run-footer"
    data-role="workflow-run-footer"
  >
    <button
      v-if="showResume"
      type="button"
      class="fbtn fbtn-primary"
      data-action="workflow-run-resume"
      :disabled="ctlBusy"
      @click="doResume"
    >{{ t('workflow.run.resume') }}</button>
    <button
      v-if="showPause"
      type="button"
      class="fbtn fbtn-warn"
      data-action="workflow-run-pause"
      :disabled="ctlBusy"
      @click="doPause"
    >{{ t('workflow.run.pause') }}</button>
    <button
      v-if="showCancel"
      type="button"
      class="fbtn fbtn-danger"
      data-action="workflow-run-cancel"
      :disabled="ctlBusy"
      @click="doCancel"
    >{{ t('workflow.run.cancel') }}</button>
  </div>
</template>

<script setup lang="ts">
/**
 * 工作流运行概览的底部命令栏。
 *
 * 挂载位置：ChatPanelContent 在 ChatInputBar **之后**（整块面板的最底部）。
 * 运行详情由 WorkflowRunPanel 经 `run-change` 交给宿主、再作为 prop 传进来；
 * 操作成功后 emit `refresh` 让面板与历史立刻重拉。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import '@/assets/modal-footer-btn.css'
import { appLog } from '@/utils/appLog'
import { cancelRun, pauseRun, resumeRun, type WorkflowRun } from './api'

const props = defineProps<{
  /** 当前运行详情（null = 还没拉到 / 没有运行）。 */
  run?: WorkflowRun | null
  /** 当前选中的节点会话（有值 = 进了节点视图，整条运行级的命令不显示）。 */
  nodeChat?: { nodeId: string; name: string } | null
}>()

const emit = defineEmits<{
  /** 操作成功：宿主让运行面板立刻重拉一次（不等下一次轮询）。 */
  refresh: []
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunFooter'

function isTerminalStatus(s: string | undefined): boolean {
  return s === 'succeeded' || s === 'failed' || s === 'cancelled'
}

const ctlBusy = ref(false)

/** 停/继/取消的可显示性：与服务端状态机一致（终态不再有动作）。 */
const showPause = computed(() => {
  const s = props.run?.status
  // 待开始（等用户填初始输入）时没有可暂停的调度。
  return s === 'running' || s === 'waiting_input' || s === 'interrupted'
})
const showResume = computed(() => {
  const s = props.run?.status
  return s === 'paused' || s === 'interrupted'
})
const showCancel = computed(() => !!props.run && !isTerminalStatus(props.run.status))

async function doResume() {
  const r = props.run
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await resumeRun(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'resume run failed', err)
  } finally {
    ctlBusy.value = false
  }
}

async function doPause() {
  const r = props.run
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await pauseRun(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'pause run failed', err)
  } finally {
    ctlBusy.value = false
  }
}

async function doCancel() {
  const r = props.run
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await cancelRun(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'cancel run failed', err)
  } finally {
    ctlBusy.value = false
  }
}
</script>

<style scoped>
/* 底部命令栏：一排 .fbtn 胶囊（靠右），样式照任务详情页的 .detail-actions。
   窄屏横向滚动而不是换行。 */
.wf-run-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-3);
  flex: none;
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border-color);
  background: var(--bg-primary, #ffffff);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.wf-run-footer::-webkit-scrollbar {
  display: none;
}

</style>
