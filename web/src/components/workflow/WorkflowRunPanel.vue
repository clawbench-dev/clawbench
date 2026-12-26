<template>
  <div class="wf-run-panel">
    <!-- 吸顶状态条（非运行会话不显示，见 enabled）。
         只读的运行信息（状态、轮次、当前节点、进度明细、等待/暂停说明）+ 两个
         小东西：最左边的会话列表入口（概览页没有输入栏）、最右端的模式 chip
         （交互式 / 无人值守，状态位）。查看快照在时间轴顶部，命令在底部
         WorkflowRunFooter，待开始的输入在时间轴顶部的卡片里。 -->
    <div v-if="enabled" class="wf-run-statusbar" data-role="workflow-statusbar" :data-tone="runStatusTone(status)">
      <template v-if="nodeChat">
        <button class="wf-run-node-back" data-action="workflow-node-back" @click="$emit('close-node')">
          <ArrowLeft :size="13" />
          <span>{{ t('workflow.run.backToOverview') }}</span>
        </button>
        <span class="wf-run-status-text">{{ t('workflow.run.chattingWith', { name: nodeChat.name }) }}</span>
      </template>
      <template v-else>
        <!-- 概览页没有输入栏（会话列表胶囊在输入栏里），这里补一个入口：点开
             会话抽屉，能看列表、切会话、新建。节点视图有自己的输入栏胶囊。 -->
        <button
          v-if="!sessionListPinned"
          type="button"
          class="wf-run-session-btn"
          data-action="workflow-session-list"
          :title="t('chat.actions.actionSession')"
          :aria-label="t('chat.actions.actionSession')"
          v-tip
          @click="$emit('open-session-list')"
        >
          <List :size="13" />
        </button>
        <span class="wf-run-dot" :class="{ pulse: isWaiting }"></span>
        <span class="wf-run-status-text">{{ statusLabel }}</span>
        <template v-if="run">
          <span v-if="run.round > 0" class="wf-run-meta">· {{ t('workflow.run.round', { n: run.round + 1 }) }}</span>
          <span v-if="run.currentNode" class="wf-run-meta">· {{ run.currentNode }}</span>
          <span class="wf-run-meta wf-run-breakdown">· {{ breakdownText }}</span>
        </template>
        <span v-else-if="loading" class="wf-run-meta">· {{ t('common.loading') }}</span>
        <!-- 等待 / 暂停 / 中断的说明：卡在哪一步、要怎么办。 -->
        <span v-if="waitingHint" class="wf-run-meta wf-run-hint" data-role="workflow-run-hint">{{ waitingHint }}</span>
        <!-- 交互式 / 无人值守：这是这次运行的模式（状态位），不是动作，跟「运行中」
             同层信息，所以放在状态条最右端。点它才切换，只管这一次运行。 -->
        <button
          v-if="run"
          type="button"
          class="wf-run-mode-chip"
          :class="{ 'is-on': unattended }"
          data-action="workflow-unattended"
          :aria-pressed="unattended"
          :disabled="modeBusy || !canToggleMode"
          :title="modeTitle"
          :aria-label="unattended ? t('workflow.run.unattended') : t('workflow.run.interactive')"
          @click="toggleUnattended"
        >
          <Bot :size="11" />
          {{ unattended ? t('workflow.run.unattended') : t('workflow.run.interactive') }}
        </button>
      </template>
    </div>

    <!-- 默认视图：节点图全景；点节点后才进入该节点的会话（下面 v-else 的插槽）。 -->
    <template v-if="enabled && !nodeChat">
      <!-- 待开始：初始输入卡片在时间轴最上方（概览页不再挂聊天输入栏）。 -->
      <WorkflowRunStartCard
        v-if="run && run.status === 'pending'"
        :run="run"
        @refresh="reload(true)"
      />
      <RunStructure
        v-if="run"
        class="wf-run-structure"
        :run="run"
        @open-node="onOpenNode"
        @open-snapshot="(p) => emit('open-snapshot', p)"
      />
      <div v-else class="wf-run-overview-empty">{{ resolveError ? t('workflow.run.loadFailed') : t('workflow.run.loading') }}</div>
    </template>
    <div v-else class="wf-run-main">
      <slot />
    </div>

  </div>
</template>

<script setup lang="ts">
/**
 * 运行会话面板（规格 12.6）。
 *
 * 挂载位置：ChatPanelContent 在 `session_type === 'workflow'` 时用它包住消息
 * 列表，并通过默认插槽把现有的消息区放进来。节点发言靠 speaker（节点会话
 * id）归属，由 App.vue 注入的 `resolveWorkflowSpeaker` 解析——这里不碰消息渲染。
 *
 * 本组件负责：
 *  - 吸顶状态条：只读的运行信息 + 模式 chip（交互式 / 无人值守）+ 会话列表入口
 *  - 结构视图（RunStructure，静默轮询；查看快照在它顶部）
 *  - 待开始时的初始输入卡片（WorkflowRunStartCard）
 *
 * 底部命令栏是独立的 WorkflowRunFooter，由宿主挂在 ChatInputBar 之后
 * （整块面板的最底部），运行详情经 `run-change` 交过去。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, Bot, List } from 'lucide-vue-next'
import { appLog } from '@/utils/appLog'
import { store } from '@/stores/app'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useSessionSidebar } from '@/composables/useSessionSidebar'
import RunStructure from './RunStructure.vue'
import WorkflowRunStartCard from './WorkflowRunStartCard.vue'
import { setWorkflowSpeakerRuns } from './speakers'
import { useRunPolling } from './useRunPolling'
import {
  computeProgress,
  getRunBySession,
  runStatusKey,
  runStatusTone,
  setRunUnattended,
  type WorkflowRun,
} from './api'

const props = defineProps<{
  /** 运行会话 id（= 当前会话）。 */
  sessionId: string
  /** 面板是否可见；不可见时不轮询。 */
  active?: boolean
  /**
   * 这个会话是不是工作流运行。
   *
   * 消息列表是这里的默认插槽，所以组件必须**始终**渲染（不能在外面 v-if），
   * 否则普通单聊/群聊会连消息一起消失。不是运行会话时只透传插槽，状态条、
   * 底部提示、轮询全部关掉。
   */
  enabled?: boolean
  /** 当前选中的那次执行（为空表示看整条运行的时序列表）。 */
  nodeChat?: {
    nodeId: string
    name: string
    /** 那次执行那行 workflow_run_nodes 的 id（定位会话）。 */
    execId?: string
    /** 那次执行的节点会话 id（消息的 speaker）。 */
    sessionId?: string
  } | null
}>()

/**
 * 状态变了让宿主重拉一次消息。
 *
 * 工作流的时间线消息（节点气泡、系统行）由后端写库 + WS 广播；刚
 * `switchSession` 过来的那一小段订阅还没建好，事件会被 hub 以 no_subscribers
 * 丢掉。只靠 WS 的话卡片会「有时出现、有时要切走再切回」；状态变化是一次
 * 可靠的轮询结果，用它兜底重放历史。
 */
const emit = defineEmits<{
  'refresh-history': []
  'waiting-change': [boolean]
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
  /** 查看这次运行冻结的工作流快照（只读画布页）。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
  /** 打开会话抽屉（概览页没有输入栏，会话列表入口在这里）。 */
  'open-session-list': []
  'close-node': []
  'run-change': [run: WorkflowRun | null]
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunPanel'

// 宽屏且会话侧栏已展开时，列表已经在屏幕上，入口按钮藏起来（与输入栏的
// 会话列表胶囊同一口径：同一个 useSessionSidebar，两边不会打架）。
const { isWideScreen } = useWideScreenLayout()
const sessionSidebar = useSessionSidebar()
const sessionListPinned = computed(() => isWideScreen.value && sessionSidebar.open.value)

const runId = ref<string | null>(null)
const resolveError = ref(false)

/** 先用 sessionId 换 runId；换到后交给轮询按 runId 拉详情。 */
async function resolveRun(sessionId: string) {
  runId.value = null
  resolveError.value = false
  if (!props.enabled || !sessionId) return
  try {
    const found = await getRunBySession(sessionId)
    runId.value = found?.id ?? null
  } catch (err) {
    appLog.w(TAG, 'resolve run by session failed', err)
    resolveError.value = true
  }
}

watch(
  [() => props.sessionId, () => props.enabled],
  ([sid]) => {
    void resolveRun(sid)
  },
  { immediate: true },
)

// 轮询只在「面板可见 + 拿到 runId」时跑；结构视图也要它，所以不按视图切换 gate。
const pollEnabled = computed(() => props.active !== false && !!runId.value)
const { run, loading, reload } = useRunPolling(runId, pollEnabled)

/** 正在等用户回答（入口澄清 / 提问）。宿主据此决定是否放出输入框。 */
const waitingInput = computed(() => run.value?.status === 'waiting_input')
watch(waitingInput, (v) => emit('waiting-change', v), { immediate: true })

// ── 状态位：交互式 / 无人值守（只管这一次运行，在状态条右端） ──
const unattended = computed(() => run.value?.unattended === true)
/** 已结束的运行不能再切模式。 */
const canToggleMode = computed(() => !!run.value && !isTerminalStatus(run.value.status))
const modeBusy = ref(false)
const modeTitle = computed(() => {
  if (!canToggleMode.value) return t('workflow.run.modeLockedHint')
  return unattended.value ? t('workflow.run.switchToInteractiveHint') : t('workflow.run.switchToUnattendedHint')
})
function isTerminalStatus(s: string | undefined): boolean {
  return s === 'succeeded' || s === 'failed' || s === 'cancelled'
}
async function toggleUnattended() {
  const r = run.value
  if (!r || modeBusy.value || !canToggleMode.value) return
  modeBusy.value = true
  try {
    await setRunUnattended(r.id, !unattended.value)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'toggle unattended failed', err)
  } finally {
    modeBusy.value = false
  }
}

// 把 run 详情里的节点记录交给发言人缓存：运行会话里所有消息的 speaker 都是
// 节点会话 id，只有这张表能把它们翻成节点名 + 智能体（见 speakers.ts）。
watch(
  run,
  (r) => {
    if (r && props.sessionId) setWorkflowSpeakerRuns(props.sessionId, r)
    emit('run-change', r ?? null)
  },
  { immediate: true },
)

// 运行状态一变就让会话列表行刷新进度。列表只在 store.sessionListVersion
// 变化时重拉（WS 生命周期事件走的就是这条路），工作流的进度变化没有对应的
// WS 事件，这里补一个同式的信号，不另起一套事件通道。
watch(
  () => run.value?.status,
  (status, prev) => {
    if (status === prev) return
    store.state.sessionListVersion++
    // running / pending 不重放：那一小段还在实时流里，重拉会把正在输出的气泡
    // 换成快照。等待态与终态才需要（第一次拿到就已经是等待态也要，这正是
    // 「切过来时订阅还没建好、卡片事件被丢」的那个窗口）。
    if (status === 'running' || status === 'pending') return
    emit('refresh-history')
  },
)

/** 运行状态的说明条：卡在哪一步、要怎么办（跟状态、进度一起在吸顶状态条上）。 */
const waitingHint = computed(() => {
  const r = run.value
  if (!r) return ''
  if (r.status === 'waiting_input') {
    if (props.nodeChat) {
      return r.currentNode ? t('workflow.run.waitingInputAt', { node: r.currentNode }) : t('workflow.run.waitingInput')
    }
    return r.currentNode
      ? t('workflow.run.waitingInputOverview', { node: r.currentNode })
      : t('workflow.run.waitingInputOverviewNoNode')
  }
  if (r.status === 'pending') return t('workflow.run.pendingHint')
  if (r.status === 'paused') return t('workflow.run.pausedHint')
  if (r.status === 'interrupted') return t('workflow.run.interruptedHint')
  return ''
})

const status = computed(() => run.value?.status ?? 'pending')
const progress = computed(() => (run.value ? computeProgress(run.value) : { total: 0, done: 0, skipped: 0, failed: 0, pending: 0 }))
const isWaiting = computed(() => run.value?.status === 'waiting_input')

/** 状态栏里的进度明细：成功/跳过/失败/待执行，只在这一处显示。 */
const breakdownText = computed(() =>
  t('workflow.run.breakdown', {
    ok: okCount.value,
    skipped: progress.value.skipped,
    failed: progress.value.failed,
    pending: progress.value.pending,
  }),
)
const okCount = computed(() => Math.max(0, progress.value.done - progress.value.skipped - progress.value.failed))

const statusLabel = computed(() => {
  if (!run.value) return resolveError.value ? t('workflow.run.loadFailed') : t('workflow.run.loading')
  return t(`workflow.status.${runStatusKey(run.value.status)}`)
})

function onOpenNode(payload: { nodeId: string; name: string }) {
  emit('open-node', payload)
}

/**
 * 提问卡片的答案要喂回"正在等回答的那个节点"：组件只知道自己的 run，
 * 对外给出 { runId, nodeId } 即可。不在等待时返回 null（宿主就会走普通发送）。
 */
function waitingAnswerTarget(): { runId: string; nodeId: string } | null {
  const r = run.value
  if (!r || r.status !== 'waiting_input') return null
  const waiting = (r.nodes ?? []).find((n) => n.status === 'waiting_input')
  if (!waiting) return null
  return { runId: r.id, nodeId: waiting.nodeId }
}

defineExpose({ run, reload, waitingAnswerTarget })
</script>

<style scoped>
.wf-run-panel {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
}

.wf-run-statusbar {
  position: sticky;
  top: 0;
  z-index: 4;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 5px;
  flex: none;
  padding: var(--space-2) var(--space-4);
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  min-width: 0;
}

.wf-run-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
  flex: none;
}

.wf-run-statusbar[data-tone='running'] .wf-run-dot,
.wf-run-statusbar[data-tone='waiting'] .wf-run-dot {
  background: var(--color-warning, #e08a00);
}

.wf-run-statusbar[data-tone='waiting'] .wf-run-dot.pulse {
  animation: wf-pulse 1.2s ease-in-out infinite;
}

.wf-run-statusbar[data-tone='ok'] .wf-run-dot {
  background: var(--color-success, #2f9e44);
}

.wf-run-statusbar[data-tone='bad'] .wf-run-dot {
  background: var(--color-danger, #d33);
}

@keyframes wf-pulse {
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .wf-run-statusbar[data-tone='waiting'] .wf-run-dot.pulse {
    animation: none;
  }
}

.wf-run-status-text {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.wf-run-statusbar[data-tone='running'] .wf-run-status-text,
.wf-run-statusbar[data-tone='waiting'] .wf-run-status-text {
  color: var(--color-warning, #e08a00);
}

.wf-run-statusbar[data-tone='ok'] .wf-run-status-text {
  color: var(--color-success, #2f9e44);
}

.wf-run-statusbar[data-tone='bad'] .wf-run-status-text {
  color: var(--color-danger, #d33);
}

.wf-run-meta {
  white-space: nowrap;
}

.wf-run-structure-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
  flex: none;
}

.wf-run-main {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.wf-run-structure {
  flex: 1;
  min-height: 0;
}

.wf-run-overview-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.wf-run-node-back {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
  flex: none;
}

/* 概览页的会话列表入口：纯图标按钮，文字在 v-tip 与 aria-label 里。 */
.wf-run-session-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-secondary);
  cursor: pointer;
  flex: none;
}

.wf-run-session-btn:hover {
  color: var(--text-primary);
}

/* 状态位 chip：交互式 / 无人值守（跟群聊的无人值守 chip 同一套语言）。 */
.wf-run-mode-chip {
  margin-left: auto;
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: 999px;
  font-size: var(--font-size-xs);
  padding: 1px var(--space-3);
  cursor: pointer;
  white-space: nowrap;
}

.wf-run-mode-chip.is-on {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

.wf-run-mode-chip:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* 等待 / 暂停 / 中断的说明条：跟在状态与进度后面，窄屏可折行。 */
.wf-run-hint {
  flex: 1 1 100%;
  color: var(--text-muted);
}

</style>
