<template>
  <!-- 运行概览的底部条：只剩三样——最左侧是会话列表入口（概览页没有输入栏，
       入口补在这里，跟聊天输入栏那枚是同一个 SessionListPill 组件，样式与动效
       一致）；紧挨着它放「查看快照」；最右侧是这次运行的「交互式 / 无人值守」
       模式 chip。
       对整条运行下达的命令（继续 / 暂停 / 取消运行）在头部 WorkflowStageHeader
       的命令组里；待开始的输入在时间轴顶部卡片里。
       进节点会话后整条不渲染（节点视图有自己的输入栏）。终态没有模式可切（chip
       禁用）仍保留；宽屏侧栏已展开时会话列表入口自身隐藏，整条也没有别的可隐藏
       就照常渲染（快照与模式 chip 还在）。 -->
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
        size="lg"
        @open="emit('open-session-list')"
      />
      <button
        v-if="showSnapshot"
        type="button"
        class="fbtn fbtn--lg"
        data-action="workflow-view-snapshot"
        @click="emit('open-snapshot', { runId: props.run!.id, workflowId: props.run!.workflowId })"
      >
        <Eye :size="12" />
        {{ t('workflow.run.viewSnapshot') }}
      </button>
    </div>
    <button
      v-if="props.run"
      type="button"
      class="fbtn fbtn--lg wf-run-footer-mode"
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
</template>

<script setup lang="ts">
/**
 * 工作流运行概览的底部条：会话列表 + 查看快照（左）+ 交互式 / 无人值守（右）。
 *
 * 挂载位置：ChatPanelContent 在 ChatInputBar **之后**（整块面板的最底部）。
 * 运行详情由 WorkflowRunPanel 经 `run-change` 交给宿主、再作为 prop 传进来；
 * 操作成功后 emit `refresh` 让面板与历史立刻重拉。
 *
 * 整条运行的命令（继续 / 暂停 / 取消运行）不在这里，在头部
 * WorkflowStageHeader 的命令组里（两种视图共用）。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bot, Eye } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { appLog } from '@/utils/appLog'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useSessionSidebar } from '@/composables/useSessionSidebar'
import SessionListPill from '@/components/chat/SessionListPill.vue'
import { setRunUnattended, type WorkflowRun } from './api'

const props = defineProps<{
  /** 当前运行详情（null = 还没拉到 / 没有运行）。 */
  run?: WorkflowRun | null
  /** 当前选中的节点会话（有值 = 进了节点视图，整条底栏不渲染）。 */
  nodeChat?: { nodeId: string; name: string } | null
  /** 未读会话数（会话列表胶囊的未读小圆点，与聊天输入栏同一份数据）。 */
  chatUnreadCount?: number
  /** 有没有会话正在跑（会话列表胶囊的运行中扫光，与聊天输入栏同一份数据）。 */
  chatRunning?: boolean
}>()

const emit = defineEmits<{
  /** 操作成功：宿主让运行面板立刻重拉一次（不等下一次推送）。 */
  refresh: []
  /** 点了最左侧的会话列表胶囊：宿主打开会话抽屉。 */
  'open-session-list': []
  /** 点了「查看快照」：宿主切到工作流页签的只读快照页。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunFooter'

/** 已结束、不能再继续（只有 succeeded）。已取消还能继续，不算终态。 */
function isTerminalStatus(s: string | undefined): boolean {
  return s === 'succeeded'
}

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
// 若也没有快照 / 模式 chip，整条底栏就没有东西了，干脆不渲染。
const { isWideScreen } = useWideScreenLayout()
const sessionSidebar = useSessionSidebar()
const sessionListPinned = computed(() => isWideScreen.value && sessionSidebar.open.value)
const hasContent = computed(() => showSnapshot.value || !!props.run)
/** 概览视图才渲染底栏：节点视图有自己的输入栏。 */
const showFooter = computed(() => !props.nodeChat && (hasContent.value || !sessionListPinned.value))
</script>

<style scoped>
/* 底部条：左边会话列表胶囊 + 查看快照，右边模式 chip。窄屏横向滚动而不是换行。 */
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

/* 左侧一组：会话列表胶囊 + 「查看快照」次按钮（等高）。 */
.wf-run-footer-left {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
  min-width: 0;
}

/* 开着无人值守时模式 chip 点亮成警示色（与单聊那颗 chip 同一套语义）。 */
.wf-run-footer .fbtn.is-on {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

/* 模式 chip 靠右。 */
.wf-run-footer-mode {
  margin-left: auto;
  flex: none;
}

</style>
