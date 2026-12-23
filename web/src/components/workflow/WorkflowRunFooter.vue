<template>
  <!-- 运行会话的底部操作栏：会话列表胶囊 + 状态提示 + 停止 / 继续 / 取消。
       它必须渲染在输入框的下面（工作流运行会话也是「上面是对话，下面是输入
       框，最下面是操作栏」），所以从 WorkflowRunPanel 里拆出来，由
       ChatPanelContent 放在 ChatInputBar 之后。外观照定时任务详情页的底部
       操作栏（.detail-actions + .fbtn 胶囊）。 -->
  <div class="wf-run-footer" data-role="workflow-run-footer">
    <button
      class="fbtn"
      data-action="open-session-list"
      :title="t('chat.actions.actionSession')"
      :aria-label="t('chat.actions.actionSession')"
      @click="$emit('open-session-list')"
    >
      <List :size="14" />
      <span class="action-text">{{ t('chat.actions.actionSession') }}</span>
    </button>
    <span class="wf-run-footer-hint">
      <template v-if="waitingHint">
        <MessageCircleQuestion v-if="isWaiting" :size="14" class="wf-run-footer-icon" />
        <span class="wf-run-footer-text">{{ waitingHint }}</span>
      </template>
      <template v-else-if="run && run.status === 'paused'">
        <span class="wf-run-footer-text">{{ t('workflow.run.pausedHint') }}</span>
      </template>
      <template v-else-if="run && run.status === 'interrupted'">
        <AlertTriangle :size="14" class="wf-run-footer-icon" />
        <span class="wf-run-footer-text">{{ t('workflow.run.interruptedHint') }}</span>
      </template>
      <template v-else-if="!run">
        <span class="wf-run-footer-text">{{ t('workflow.run.noRun') }}</span>
      </template>
    </span>
    <button
      v-if="showContinue"
      class="fbtn fbtn-primary"
      data-action="workflow-run-resume"
      @click="resume"
    >{{ t('workflow.run.resume') }}</button>
    <button
      v-if="showStop"
      class="fbtn fbtn-danger"
      data-action="workflow-run-pause"
      @click="pause"
    >{{ t('workflow.run.pause') }}</button>
    <button
      v-if="showCancel"
      class="fbtn"
      data-action="workflow-run-cancel"
      @click="cancel"
    >{{ t('workflow.run.cancel') }}</button>
  </div>
</template>

<script setup lang="ts">
/**
 * 工作流运行会话的底部操作栏（规格 12.6）。
 *
 * 挂载位置：ChatPanelContent 在 `session_type === 'workflow'` 时放在
 * ChatInputBar 之后——输入框在它上面，而不是反过来。
 *
 * 运行详情（run）由 WorkflowRunPanel 轮询后经 `run-change` 交给宿主，再作为
 * prop 传进来；暂停 / 继续 / 取消成功后 emit `refresh`，宿主让面板立刻重拉
 * 一次（不等下一次轮询）。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, List, MessageCircleQuestion } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { appLog } from '@/utils/appLog'
import { cancelRun, pauseRun, resumeRun, type WorkflowRun } from './api'

const props = defineProps<{
  /** 当前运行详情（null = 还没拉到 / 没有运行）。`undefined` 表示宿主尚未
   *  提供（非运行会话），整条栏不渲染。 */
  run?: WorkflowRun | null
  /** 当前选中的节点会话（为空表示看整条运行）。只影响等待提示的措辞和
   *  暂停态下是否还能暂停。 */
  nodeChat?: {
    nodeId: string
    name: string
    sessionIds: string[]
  } | null
}>()

const emit = defineEmits<{
  'open-session-list': []
  refresh: []
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunFooter'

const isWaiting = computed(() => props.run?.status === 'waiting_input' || props.run?.status === 'waiting_approval')
const showContinue = computed(() => props.run?.status === 'paused' || props.run?.status === 'interrupted')
const showStop = computed(() => !!props.run && (['pending', 'running', 'waiting_input', 'waiting_approval'].includes(props.run.status) || (props.run.status === 'paused' && !!props.nodeChat)))
const showCancel = computed(() => !!props.run && !['succeeded', 'failed', 'cancelled'].includes(props.run.status))

/**
 * 等待提示：说明卡在哪一步、要怎么继续。
 * 提问/确认卡片本身由消息内容渲染，这里只说明入口。
 */
const waitingHint = computed(() => {
  const r = props.run
  if (!r) return ''
  if (r.status === 'waiting_input') {
    if (!props.nodeChat) {
      return r.currentNode
        ? t('workflow.run.waitingInputOverview', { node: r.currentNode })
        : t('workflow.run.waitingInputOverviewNoNode')
    }
    return r.currentNode
      ? t('workflow.run.waitingInputAt', { node: r.currentNode })
      : t('workflow.run.waitingInput')
  }
  if (r.status === 'waiting_approval') {
    if (!props.nodeChat) {
      return r.currentNode
        ? t('workflow.run.waitingApprovalOverview', { node: r.currentNode })
        : t('workflow.run.waitingApprovalOverviewNoNode')
    }
    return r.currentNode
      ? t('workflow.run.waitingApprovalAt', { node: r.currentNode })
      : t('workflow.run.waitingApproval')
  }
  return ''
})

async function resume() {
  const r = props.run
  if (!r) return
  try {
    await resumeRun(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'resume failed', err)
  }
}

async function pause() {
  const r = props.run
  if (!r) return
  try {
    await pauseRun(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'pause failed', err)
  }
}

async function cancel() {
  const r = props.run
  if (!r) return
  try {
    await cancelRun(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'cancel failed', err)
  }
}
</script>

<style scoped>
.wf-run-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: var(--space-3);
  flex: none;
  /* Same bar as the task detail page's .detail-actions: one row of .fbtn pills
     above a top border that scrolls horizontally instead of wrapping.
     Guarded by chatContentMeasure.css.test.ts (composer gutter) and
     footerScroll.test.ts (nowrap scroller). */
  padding: var(--space-3) var(--chat-content-gutter);
  border-top: 1px solid var(--border-color);
  background: var(--bg-primary, #ffffff);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  flex-shrink: 0;
  overflow-x: auto;
  overflow-y: hidden;
}

.wf-run-footer-icon {
  flex: none;
  color: var(--color-warning, #e08a00);
}

/* The hint takes the slack between the session pill and the action pills; it is
   the only shrinkable child and must not push the buttons off the row. */
.wf-run-footer-hint {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}

.wf-run-footer-text {
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
}

.action-text {
  line-height: 1;
}
</style>
