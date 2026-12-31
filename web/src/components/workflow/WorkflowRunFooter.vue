<template>
  <!-- 运行概览的底部命令栏：最左侧是会话列表入口（概览页没有输入栏，入口补在这里，
       跟聊天输入栏那枚是同一个 SessionListPill 组件，样式与动效一致）；紧挨着它放
       两颗「看内容 / 切模式」的轻量按钮——查看快照、交互式 / 无人值守（描边幽灵款，
       与右边实心命令胶囊区分开）；右侧放对整条运行下达的命令——暂停 / 继续 / 取消
       运行。待开始的输入在时间轴顶部卡片里。
       进节点会话后整条不渲染（节点视图有自己的输入栏）；终态没有命令时仍留左边的
       会话列表入口（宽屏侧栏已展开时入口自身隐藏，这时整条也不渲染）。 -->
  <div
    v-if="showFooter"
    class="wf-run-footer"
    data-role="workflow-run-footer"
  >
    <div class="wf-run-footer-left">
      <!-- 底栏空间够：触摸屏上也照桌面端保留文字标签（`show-label`）。 -->
      <SessionListPill
        :chat-unread-count="chatUnreadCount"
        :chat-running="chatRunning"
        show-label
        @open="emit('open-session-list')"
      />
      <button
        v-if="showSnapshot"
        type="button"
        class="fbtn fbtn-ghost"
        data-action="workflow-view-snapshot"
        @click="emit('open-snapshot', { runId: props.run!.id, workflowId: props.run!.workflowId })"
      >
        <Eye :size="12" />
        {{ t('workflow.run.viewSnapshot') }}
      </button>
      <button
        v-if="props.run"
        type="button"
        class="fbtn fbtn-ghost"
        :class="{ 'is-on': unattended }"
        data-action="workflow-unattended"
        :aria-pressed="unattended"
        :disabled="modeBusy || !canToggleMode"
        :title="modeTitle"
        :aria-label="unattended ? t('workflow.run.unattended') : t('workflow.run.interactive')"
        @click="toggleUnattended"
      >
        <Bot :size="12" />
        {{ unattended ? t('workflow.run.unattended') : t('workflow.run.interactive') }}
      </button>
    </div>
    <div class="wf-run-footer-actions">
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
import { Bot, Eye } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { appLog } from '@/utils/appLog'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useSessionSidebar } from '@/composables/useSessionSidebar'
import SessionListPill from '@/components/chat/SessionListPill.vue'
import { cancelRun, pauseRun, resumeRun, setRunUnattended, type WorkflowRun } from './api'

const props = defineProps<{
  /** 当前运行详情（null = 还没拉到 / 没有运行）。 */
  run?: WorkflowRun | null
  /** 当前选中的节点会话（有值 = 进了节点视图，整条运行级的命令不显示）。 */
  nodeChat?: { nodeId: string; name: string } | null
  /** 未读会话数（会话列表胶囊的未读小圆点，与聊天输入栏同一份数据）。 */
  chatUnreadCount?: number
  /** 有没有会话正在跑（会话列表胶囊的运行中扫光，与聊天输入栏同一份数据）。 */
  chatRunning?: boolean
}>()

const emit = defineEmits<{
  /** 操作成功：宿主让运行面板立刻重拉一次（不等下一次轮询）。 */
  refresh: []
  /** 点了最左侧的会话列表胶囊：宿主打开会话抽屉。 */
  'open-session-list': []
  /** 点了「查看快照」：宿主切到工作流页签的只读快照页。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunFooter'

function isTerminalStatus(s: string | undefined): boolean {
  return s === 'succeeded' || s === 'cancelled'
}

const ctlBusy = ref(false)

/** 停/继/取消的可显示性：与服务端状态机一致（终态不再有动作）。 */
const showPause = computed(() => {
  const s = props.run?.status
  // 待开始（等用户填初始输入）时没有可暂停的调度。
  return s === 'running'
})
const showResume = computed(() => {
  const s = props.run?.status
  return s === 'paused'
})
const showCancel = computed(() => !!props.run && !isTerminalStatus(props.run.status))

/** 「查看快照」：运行有冻结的图才给（老数据没有 graph 时没有可看的快照）。 */
const showSnapshot = computed(() => !!props.run?.graph)

// ── 模式 chip：交互式 / 无人值守（整条运行级，只管这一次运行） ──
const unattended = computed(() => props.run?.unattended === true)
const canToggleMode = computed(() => !!props.run && !isTerminalStatus(props.run.status))
const modeBusy = ref(false)
const modeTitle = computed(() => {
  if (!canToggleMode.value) return t('workflow.run.modeLockedHint')
  return unattended.value ? t('workflow.run.switchToInteractiveHint') : t('workflow.run.switchToUnattendedHint')
})
async function toggleUnattended() {
  const r = props.run
  if (!r || modeBusy.value || !canToggleMode.value) return
  modeBusy.value = true
  try {
    await setRunUnattended(r.id, !unattended.value)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'toggle unattended failed', err)
  } finally {
    modeBusy.value = false
  }
}

// 宽屏且会话侧栏已展开时，会话列表胶囊自己会隐藏（列表已在屏幕上）；这时
// 若也没有命令可下、没有快照 / 模式按钮，整条底栏就没有东西了，干脆不渲染。
const { isWideScreen } = useWideScreenLayout()
const sessionSidebar = useSessionSidebar()
const sessionListPinned = computed(() => isWideScreen.value && sessionSidebar.open.value)
const hasCommands = computed(() => showPause.value || showResume.value || showCancel.value)
const hasGhost = computed(() => showSnapshot.value || !!props.run)
/** 概览视图才渲染底栏：节点视图有自己的输入栏；终态只剩左边的会话列表入口。 */
const showFooter = computed(() => !props.nodeChat && (hasCommands.value || hasGhost.value || !sessionListPinned.value))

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
/* 底部命令栏：左边会话列表胶囊，右边一排 .fbtn 命令胶囊（靠右），样式照任务
   详情页的 .detail-actions。窄屏横向滚动而不是换行。 */
.wf-run-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: space-between;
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

/* 左侧一组：会话列表胶囊 + 两颗描边幽灵按钮（查看快照 / 交互式·无人值守）。
   它们跟会话列表胶囊等高，跟右边实心命令胶囊区分开。 */
.wf-run-footer-left {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
  min-width: 0;
}

/* 开着无人值守时那枚幽灵按钮点亮成警示色（与单聊那颗 chip 同一套语义）。 */
.wf-run-footer .fbtn-ghost.is-on {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

/* 命令按钮组靠右；会话列表胶囊靠左（space-between 把它顶到最左侧）。 */
.wf-run-footer-actions {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  margin-left: auto;
  flex: none;
}

</style>
