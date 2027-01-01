<template>
  <div class="wf-stage-head" data-role="workflow-run-header">
    <!-- 桌面：返回（仅节点视图）+ 横向阶段条（一列 = 一个阶段）+ 命令组 -->
    <div class="wf-stage-nav">
      <button
        v-if="!isOverview"
        type="button"
        class="wf-stage-back"
        data-action="workflow-node-back"
        :title="t('workflow.run.backToOverview')"
        :aria-label="t('workflow.run.backToOverview')"
        v-tip
        @click="emit('close-node')"
      >
        <ArrowLeft :size="13" />
      </button>

      <div
        ref="stepperRef"
        class="wf-stage-stepper"
        :class="{ 'more-left': moreLeft, 'more-right': moreRight }"
        @scroll.passive="updateEdges"
      >
        <div class="wf-stage-track">
          <div v-for="col in stages.columns" :key="col.index" class="wf-stage-col">
            <component
              :is="clickable(n.nodeId) ? 'button' : 'span'"
              v-for="n in col.nodes"
              :key="n.nodeId"
              :type="clickable(n.nodeId) ? 'button' : undefined"
              class="wf-stage-chip"
              :class="{ 'is-viewed': n.nodeId === viewedNode.nodeId }"
              :data-status="n.status"
              :data-node-id="n.nodeId"
              :data-action="clickable(n.nodeId) ? 'workflow-stage-node' : undefined"
              @click="onChipClick(n)"
            >
              <span class="wf-stage-dot" aria-hidden="true"></span>
              <span class="wf-stage-chip-name">{{ n.name }}</span>
              <span v-if="n.showRound" class="wf-stage-tag">{{ t('workflow.run.round', { n: n.round + 1 }) }}</span>
            </component>
          </div>
          <!-- 回边（循环）：不参与分层、不画线，就在条尾挂一行很小的字。 -->
          <span
            v-for="l in stages.loops"
            :key="`${l.from}>${l.to}`"
            class="wf-stage-loop"
            :class="{ 'is-fired': l.fired }"
            data-role="workflow-stage-loop"
          >
            <span class="wf-stage-loop-arrow" aria-hidden="true">↻</span>{{ loopText(l) }}
          </span>
        </div>
      </div>

      <!-- 手机 / 窄栏：收成一行「第 N / M 阶段 · 节点名」，点开竖着看整条流程 -->
      <div class="wf-stage-mbar">
        <button
          v-if="!isOverview"
          type="button"
          class="wf-stage-mback"
          data-action="workflow-node-back"
          :title="t('workflow.run.backToOverview')"
          :aria-label="t('workflow.run.backToOverview')"
          v-tip
          @click="emit('close-node')"
        >
          <ArrowLeft :size="13" />
        </button>
        <button
          type="button"
          class="wf-stage-mprogress"
          data-action="workflow-stage-toggle"
          :data-status="viewedStatus"
          :aria-expanded="sheetOpen"
          :title="badgeText"
          @click="sheetOpen = !sheetOpen"
        >
          <span
            class="wf-stage-mdot"
            data-role="workflow-stage-badge"
            :data-status="viewedStatus"
            :aria-label="badgeText"
          ></span>
          <span v-if="stages.columns.length" class="wf-stage-mlabel">{{ t('workflow.run.stageCompact', { n: viewedLayer + 1, total: stages.columns.length }) }}</span>
          <span class="wf-stage-msub">{{ compactSub }}</span>
          <ChevronDown :size="12" class="wf-stage-chev" :class="{ 'is-open': sheetOpen }" />
        </button>
      </div>

      <!-- 无人值守开关（胶囊）：跟阶段条 / 窄栏下拉框同一行，靠右。
           只管这一次运行，整条运行级的模式切换只有这一处入口。 -->
      <button
        v-if="isOverview"
        type="button"
        class="wf-stage-mode"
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

      <!-- 命令：节点视图只有「现在交接」「继续这一步」（本步的事）。
           整条运行的继续 / 暂停 / 中止在底部命令栏 WorkflowRunFooter。 -->
      <div v-if="hasCommands" class="wf-stage-commands" data-role="workflow-run-commands">
        <button
          v-if="canStartHandoff"
          type="button"
          class="fbtn"
          data-action="workflow-start-handoff"
          :disabled="nodeActionBusy"
          :title="t('workflow.run.startHandoffTip')"
          v-tip
          @click="onStartHandoff"
        >{{ handoffBusy ? t('workflow.run.startHandoffRunning') : t('workflow.run.startHandoff') }}</button>
        <button
          v-if="canResumeStep"
          type="button"
          class="fbtn fbtn-primary"
          data-action="workflow-resume-step"
          :disabled="nodeActionBusy"
          :title="t('workflow.run.resumeStepTip')"
          v-tip
          @click="onResumeStep"
        >{{ resumeStepBusy ? t('workflow.run.resumeStepRunning') : t('workflow.run.resumeStep') }}</button>
      </div>
    </div>

    <!-- 第二行：整条运行的状态（只有概览视图有——节点视图只讲这一步）。 -->
    <div
      v-if="isOverview"
      class="wf-stage-status"
      data-role="workflow-statusbar"
      :data-tone="runStatusTone(phase)"
    >
      <span class="wf-run-dot" :class="{ pulse: isWaiting }"></span>
      <span class="wf-run-status-text">{{ statusLabel }}</span>
      <span v-if="run.round > 0" class="wf-run-meta">· {{ t('workflow.run.round', { n: run.round + 1 }) }}</span>
      <span class="wf-run-meta wf-run-breakdown">· {{ breakdownText }}</span>
    </div>

    <div v-if="sheetOpen" class="wf-stage-sheet" data-role="workflow-stage-sheet">
      <div v-for="col in stages.columns" :key="col.index" class="wf-stage-sheet-row">
        <span class="wf-stage-sheet-no">{{ t('workflow.run.stageNo', { n: col.index + 1 }) }}</span>
        <div class="wf-stage-sheet-nodes">
          <component
            :is="clickable(n.nodeId) ? 'button' : 'span'"
            v-for="n in col.nodes"
            :key="n.nodeId"
            :type="clickable(n.nodeId) ? 'button' : undefined"
            class="wf-stage-chip"
            :class="{ 'is-viewed': n.nodeId === viewedNode.nodeId }"
            :data-status="n.status"
            :data-node-id="n.nodeId"
            :data-action="clickable(n.nodeId) ? 'workflow-stage-node' : undefined"
            @click="onChipClick(n)"
          >
            <span class="wf-stage-dot" aria-hidden="true"></span>
            <span class="wf-stage-chip-name">{{ n.name }}</span>
            <span v-if="n.showRound" class="wf-stage-tag">{{ t('workflow.run.round', { n: n.round + 1 }) }}</span>
          </component>
        </div>
      </div>
      <div v-if="stages.loops.length" class="wf-stage-sheet-loops">
        <span v-for="l in stages.loops" :key="`${l.from}>${l.to}`" class="wf-stage-loop" :class="{ 'is-fired': l.fired }">
          <span class="wf-stage-loop-arrow" aria-hidden="true">↻</span>{{ loopText(l) }}
        </span>
      </div>
    </div>

    <div v-if="hint" class="wf-stage-hint" data-role="workflow-stage-hint" :data-tone="hintTone">
      <div class="wf-stage-hint-banner" role="note">
        <Info :size="14" class="wf-stage-hint-icon" aria-hidden="true" />
        <span class="wf-stage-hint-text">{{ hint }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 工作流运行会话的统一头部：概览视图与节点会话视图共用同一个组件。
 *
 *  - 第一行：返回圆钮（只有节点视图有；概览视图没有「返回」可点，直接不渲染）
 *    + 横向阶段条（一列 = 一个阶段，同列并排的就是并行跑的节点）
 *    + 无人值守开关（胶囊，概览视图才有：跟阶段条 / 窄栏下拉框同一行，靠右）
 *    + 命令组：节点视图只有「现在交接」「继续这一步」（本步的事）；
 *    整条运行的 继续 / 暂停 / 中止 在底部命令栏 WorkflowRunFooter。
 *  - 第二行（只有概览视图）：整条运行的状态（状态点 + 状态 + 轮次 + 进度明细）。
 *    节点视图只讲这一步，不显示整条运行的账。
 *  - 最后一行：提示横幅（暂停原因 / 正在看别的节点 / 待开始提示），有才出现。
 *
 * 高亮哪一格：节点视图 = 正在看的那一步；概览视图 = 引擎现在停的那一步
 * （正在跑 / 已暂停），没有就高亮第一格。
 *
 * 窄栏（手机 / 分屏窄窗格）不横铺整条流程：收成一行「第 N / M 阶段 · 节点名」，
 * 点开一张竖着的阶段列表；无人值守开关跟在它右边，命令组另起一行。判定用
 * `@container chat-pane`，不是 @media——分屏时窗格宽度和窗口宽度解耦。
 *
 * 数据全来自运行详情已有的 graph / nodeStatuses / nodes，不新增接口。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { pauseReasonText } from '@/utils/workflowPauseReason'
import { ArrowLeft, Bot, ChevronDown, Info } from 'lucide-vue-next'
import { buildRunStages, displayNodeStatus, latestExecOf, waitingNodes, type StageLoop, type StageNode } from './runStages'
import {
  computeProgress,
  runPhase,
  resumeNode,
  runStatusKey,
  runStatusTone,
  setRunUnattended,
  startHandoff,
  type NodeStatus,
  type WorkflowRun,
} from './api'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  run: WorkflowRun
  /** 正在看的那次节点执行；为空 = 概览视图（整条运行）。 */
  viewed?: { nodeId: string; name: string; execId?: string; sessionId?: string } | null
}>()

const emit = defineEmits<{
  'close-node': []
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
  /** 命令下成功了：让宿主立刻重拉一次运行详情（不等下一次推送）。 */
  refresh: []
}>()

const { t } = useI18n()
const toast = useToast()
const TAG = 'WorkflowStageHeader'
const handoffBusy = ref(false)
const resumeStepBusy = ref(false)
/** 任一节点动作在跑：两颗按钮互锁（但各自的文案不串台）。 */
const nodeActionBusy = computed(() => handoffBusy.value || resumeStepBusy.value)

// ── 无人值守开关（整条运行级，只管这一次运行） ──
const unattended = computed(() => props.run?.unattended === true)
/** 已结束、不能再继续（只有 succeeded）。已取消还能继续，不算终态。 */
function isTerminalStatus(s: string | undefined): boolean {
  return s === 'succeeded'
}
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
  const next = !unattended.value
  try {
    await setRunUnattended(r.id, next)
    toast.show(t(next ? 'workflow.run.unattendedOnToast' : 'workflow.run.unattendedOffToast'), {
      icon: 'success',
      type: 'success',
      duration: 2000,
    })
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'toggle unattended failed', err)
  } finally {
    modeBusy.value = false
  }
}

const isOverview = computed(() => !props.viewed)

const stages = computed(() => buildRunStages(props.run))

/** 引擎现在停在哪一步（运行中 / 等你回答）。并行时优先正在跑的，其次已暂停的。 */
const currentNowId = computed(() => {
  // 已取消的运行：没有「引擎现在停在哪一步」（它停着但不推进），不高亮任何一格。
  if (props.run.status === 'cancelled') return ''
  const statuses = props.run.nodeStatuses ?? {}
  let paused = ''
  for (const [id, s] of Object.entries(statuses)) {
    if (s === 'running') return id
    if (s === 'paused' && !paused) paused = id
  }
  return paused
})
const currentNowName = computed(() => {
  for (const col of stages.value.columns) {
    for (const n of col.nodes) if (n.nodeId === currentNowId.value) return n.name
  }
  return currentNowId.value
})

/** 高亮的那一格：节点视图 = 正在看的那一步；概览视图 = 引擎现在停的那一步。 */
const viewedNode = computed(() => {
  if (props.viewed) return props.viewed
  if (currentNowId.value) return { nodeId: currentNowId.value, name: currentNowName.value }
  // 已取消的运行：引擎没停在任何一步，不高亮任何一格（返回空 nodeId）。
  if (props.run.status === 'cancelled') return { nodeId: '', name: '' }
  const first = stages.value.columns[0]?.nodes[0]
  return { nodeId: first?.nodeId ?? '', name: first?.name ?? '' }
})

const viewedLayer = computed(() => stages.value.layerOf[viewedNode.value.nodeId] ?? 0)
const parallelCount = computed(() => stages.value.columns[viewedLayer.value]?.nodes.length ?? 1)

/** 正在看的那次执行（节点视图按执行选，状态优先取这次执行的记录）。 */
const viewedExec = computed(() => {
  const nodes = props.run.nodes ?? []
  const execId = props.viewed?.execId
  if (execId) {
    const hit = nodes.find((n) => n.id === execId)
    if (hit) return hit
  }
  return latestExecOf(props.run, viewedNode.value.nodeId)
})

const viewedStatus = computed<NodeStatus>(() => {
  // 账本 nodeStatuses 才是「这一步现在什么状态」的权威（见 runStages.isWaitingNode）。
  // 同一步被后续轮次跑成功后，早先那条 paused 的执行记录还在 nodes 里——只看
  // 记录会让历史轮次显示成「已暂停」并给出「现在交接」（点了必被后端拒绝）。
  const ledger = props.run.nodeStatuses
  if (ledger && Object.prototype.hasOwnProperty.call(ledger, viewedNode.value.nodeId)) {
    return displayNodeStatus(props.run, ledger[viewedNode.value.nodeId])
  }
  // 已取消的运行里没有「引擎现在停在哪一步」（viewedNode 为空）：别退回 'pending'
  // 让窄栏胶囊写成「还没轮到」，直接显示整条运行的状态。
  if (props.run.status === 'cancelled' && !viewedNode.value.nodeId) return 'cancelled'
  return displayNodeStatus(props.run, viewedExec.value?.status ?? 'pending')
})

const badgeText = computed(() => {
  switch (viewedStatus.value) {
    case 'running':
      return t('workflow.run.stageBadgeRunning')
    case 'paused':
      return t('workflow.run.stageBadgeWaiting')
    case 'succeeded':
      return t('workflow.run.stageBadgeSucceeded')
    case 'skipped':
      return t('workflow.run.stageBadgeSkipped')
    case 'pending':
      return t('workflow.run.stageBadgePending')
    default:
      return t(`workflow.status.${runStatusKey(viewedStatus.value)}`)
  }
})

const compactSub = computed(() => {
  // 已取消的运行：窄栏胶囊只写整条运行的状态，不写节点名（没有「现在停在哪一步」）。
  if (!viewedNode.value.nodeId) return ''
  const parts = [viewedNode.value.name]
  if (parallelCount.value > 1) parts.push(t('workflow.run.stageParallelShort', { n: parallelCount.value }))
  return parts.join(' · ')
})

/** 回边那行小字：「不通过 → 回到 起草」（边没写标签就只写「回到 起草」）。 */
function loopText(l: StageLoop): string {
  const back = t('workflow.run.stageLoopBack', { node: l.toName })
  return l.label ? `${l.label} → ${back}` : back
}

// ── 第二行：整条运行的状态 ──

/** 展示状态（waiting = 还在跑但有节点停住等你处理 → 「部分暂停 · 等你处理」）。 */
const phase = computed(() => runPhase(props.run))
const statusLabel = computed(() => t(`workflow.status.${runStatusKey(phase.value)}`))
const progress = computed(() => computeProgress(props.run))
const breakdownText = computed(() => {
  // 已取消的运行不把残留的 paused 节点算成「已暂停」（它不再催你），并进「待执行」。
  const cancelled = props.run.status === 'cancelled'
  const paused = cancelled ? 0 : progress.value.paused
  return t('workflow.run.breakdown', {
    ok: Math.max(0, progress.value.done - progress.value.skipped),
    skipped: progress.value.skipped,
    paused,
    pending: progress.value.pending + (cancelled ? progress.value.paused : 0),
  })
})
const isWaiting = computed(() => props.run.status === 'paused' || (props.run.pausedCount ?? 0) > 0)

/** 「已暂停 · 等你处理：X：原因」那一串。 */
function pausedNodeList(r: WorkflowRun): string {
  return waitingNodes(r)
    .map((n) => {
      const name = n.nodeName || n.nodeId
      const reason = pauseReasonText(n.error, t).text
      return reason ? `${name}：${reason}` : name
    })
    .join(t('workflow.run.pausedNodeReasonSep'))
}

/** 概览视图的提示：卡在哪一步、要怎么办（原概览状态条那条）。 */
const overviewHint = computed(() => {
  const r = props.run
  if (r.status === 'paused') {
    if (waitingNodes(r).length > 0) return t('workflow.run.pausedNodesOverview', { list: pausedNodeList(r) })
    if (r.waitReason === 'restart') return t('workflow.run.restartHint')
    return t('workflow.run.pausedHint')
  }
  if (r.status === 'cancelled') return t('workflow.run.cancelledHint')
  if ((r.pausedCount ?? 0) > 0 && waitingNodes(r).length > 0) {
    return t('workflow.run.pausedNodesOverview', { list: pausedNodeList(r) })
  }
  return ''
})

const hint = computed(() => {
  if (isOverview.value) return overviewHint.value
  if (props.run.status === 'cancelled') return t('workflow.run.cancelledHint')
  if (viewedStatus.value === 'paused') {
    const err = pauseReasonText(viewedExec.value?.error, t).text.replace(/\s+/g, ' ').trim()
    if (phase.value === 'waiting') {
      return err ? t('workflow.run.stageWaitingRunningHint', { reason: err }) : t('workflow.run.stageWaitingRunningHintNoReason')
    }
    return err ? t('workflow.run.stageStoppedHint', { reason: err }) : t('workflow.run.stageWaitingHint')
  }
  if (currentNowId.value && currentNowId.value !== viewedNode.value.nodeId) {
    return t('workflow.run.stageViewingOther', { node: currentNowName.value })
  }
  return ''
})
const hintTone = computed(() => (viewedStatus.value === 'paused' || isWaiting.value ? 'waiting' : 'accent'))

// ── 命令组：节点视图的「现在交接」「继续这一步」（整条运行的命令在底部命令栏） ──

/** 节点视图、正在看的那一步已暂停：停着或部分暂停（别的分支在跑）都给「现在交接」。 */
const canStartHandoff = computed(
  () =>
    !isOverview.value &&
    viewedStatus.value === 'paused' &&
    (props.run.status !== 'running' || phase.value === 'waiting') &&
    !!viewedExec.value,
)
/** 节点视图、这一步停住且别的分支还在跑（部分暂停）：可以「继续这一步」。 */
const canResumeStep = computed(
  () =>
    !isOverview.value &&
    viewedStatus.value === 'paused' &&
    phase.value === 'waiting' &&
    !!viewedExec.value,
)
const hasCommands = computed(() => canStartHandoff.value || canResumeStep.value)

async function onResumeStep() {
  const r = props.run
  const exec = viewedExec.value
  if (!r || !exec || nodeActionBusy.value) return
  resumeStepBusy.value = true
  try {
    await resumeNode(r.id, viewedNode.value.nodeId, exec.id || '')
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'resume step failed', err)
    toast.show(t('workflow.run.resumeStepFailed'), { type: 'error', icon: 'error', duration: 3000 })
  } finally {
    resumeStepBusy.value = false
  }
}

async function onStartHandoff() {
  const r = props.run
  const exec = viewedExec.value
  if (!r || !exec || nodeActionBusy.value) return
  handoffBusy.value = true
  try {
    await startHandoff(r.id, viewedNode.value.nodeId, exec.id || '')
    toast.show(t('workflow.run.startHandoff'))
  } catch (err) {
    appLog.w(TAG, 'start handoff failed', err)
    toast.show(t('workflow.run.startHandoffFailed'), { type: 'error', icon: 'error', duration: 3000 })
  } finally {
    handoffBusy.value = false
  }
}

/** 这个节点有没有可进入的会话（有执行记录且带节点会话 id）。 */
function clickable(nodeId: string): boolean {
  const exec = latestExecOf(props.run, nodeId)
  return !!exec?.sessionId
}

function onChipClick(n: StageNode) {
  if (n.nodeId === viewedNode.value.nodeId) return
  const exec = latestExecOf(props.run, n.nodeId)
  if (!exec?.sessionId) return
  emit('open-node', { nodeId: n.nodeId, name: n.name, execId: exec.id })
}

// ── 横向滚动：两端淡出提示 + 把当前格滚进可见区域 ──
//
// 淡出用 mask 而不是背景渐变（设计指南「横向滚动的条」）：半透明 / 壁纸底色下
// 不透明渐变会露出两块。两个标志各自独立，每次 scroll 重算。
const stepperRef = ref<HTMLElement | null>(null)
const sheetOpen = ref(false)
const moreLeft = ref(false)
const moreRight = ref(false)

function updateEdges() {
  const el = stepperRef.value
  if (!el) return
  moreLeft.value = el.scrollLeft > 1
  moreRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
}

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

function scrollViewedIntoView() {
  const stepper = stepperRef.value
  if (!stepper) return
  const chip = stepper.querySelector(`[data-node-id="${viewedNode.value.nodeId}"]`) as HTMLElement | null
  if (!chip || typeof chip.scrollIntoView !== 'function') return
  chip.scrollIntoView({
    block: 'nearest',
    inline: 'center',
    behavior: prefersReducedMotion() ? 'auto' : 'smooth',
  })
}

watch(
  () => [stages.value, viewedNode.value.nodeId],
  () => {
    void nextTick(() => {
      scrollViewedIntoView()
      updateEdges()
    })
  },
  { immediate: true },
)

let resizeObserver: ResizeObserver | null = null

onMounted(() => {
  if (typeof ResizeObserver !== 'undefined' && stepperRef.value) {
    resizeObserver = new ResizeObserver(() => updateEdges())
    resizeObserver.observe(stepperRef.value)
  }
  void nextTick(() => {
    scrollViewedIntoView()
    updateEdges()
  })
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  resizeObserver = null
})
</script>

<style scoped>
.wf-stage-head {
  position: sticky;
  top: 0;
  z-index: 4;
  flex: none;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-6) var(--space-4);
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  min-width: 0;
}

/* ── 桌面：返回 + 阶段条 + 命令组 ── */
.wf-stage-nav {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  min-width: 0;
}

.wf-stage-back {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-secondary);
  cursor: pointer;
}
.wf-stage-back:hover {
  color: var(--text-primary);
  border-color: var(--text-muted);
}

.wf-stage-stepper {
  flex: 1;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
  --wf-stage-fade-l: 0px;
  --wf-stage-fade-r: 0px;
}
.wf-stage-stepper::-webkit-scrollbar {
  display: none;
}
/* 两端还有没露出来的内容时淡出提示（mask，不是背景渐变）：两个标志各自独立，
   一边滚到头只淡另一边。 */
.wf-stage-stepper.more-left {
  --wf-stage-fade-l: calc(20 * var(--dp));
}
.wf-stage-stepper.more-right {
  --wf-stage-fade-r: calc(20 * var(--dp));
}
.wf-stage-stepper.more-left,
.wf-stage-stepper.more-right {
  -webkit-mask-image: linear-gradient(
    to right,
    transparent 0,
    #000 var(--wf-stage-fade-l),
    #000 calc(100% - var(--wf-stage-fade-r)),
    transparent 100%
  );
  mask-image: linear-gradient(
    to right,
    transparent 0,
    #000 var(--wf-stage-fade-l),
    #000 calc(100% - var(--wf-stage-fade-r)),
    transparent 100%
  );
}

.wf-stage-track {
  display: flex;
  align-items: center;
  width: max-content;
  min-width: 100%;
  min-height: calc(28 * var(--dp));
}

.wf-stage-col {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--space-1, 2px);
  padding: 0 2px;
}
/* 相邻两列之间一小段连线（同列里的并行节点之间没有线）。 */
.wf-stage-col + .wf-stage-col::before {
  content: '';
  width: calc(14 * var(--dp));
  height: 1px;
  margin-right: 2px;
  background: var(--border-strong, #999);
  flex: none;
}

.wf-stage-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: calc(22 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid transparent;
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-muted);
  font: inherit;
  font-size: var(--font-size-sm);
  white-space: nowrap;
}
button.wf-stage-chip {
  cursor: pointer;
}
button.wf-stage-chip:hover {
  background: var(--bg-hover);
}

.wf-stage-dot {
  flex: none;
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: var(--border-strong, #999);
}
.wf-stage-chip[data-status='succeeded'] {
  color: var(--text-primary);
}
.wf-stage-chip[data-status='succeeded'] .wf-stage-dot {
  background: var(--color-success, #2f9e44);
}
.wf-stage-chip[data-status='paused'] {
  color: var(--color-warning, #e08a00);
}
.wf-stage-chip[data-status='paused'] .wf-stage-dot {
  background: var(--color-warning, #e08a00);
}
.wf-stage-chip[data-status='cancelled'] {
  color: var(--text-muted);
}
.wf-stage-chip[data-status='cancelled'] .wf-stage-dot {
  background: var(--text-muted);
}
.wf-stage-chip[data-status='pending'] {
  opacity: 0.55;
}
.wf-stage-chip[data-status='pending'] .wf-stage-dot {
  background: transparent;
  border: 1px solid var(--border-strong, #999);
  box-sizing: border-box;
}
.wf-stage-chip[data-status='skipped'] {
  opacity: 0.55;
}
.wf-stage-chip[data-status='skipped'] .wf-stage-chip-name {
  text-decoration: line-through;
}
.wf-stage-chip[data-status='skipped'] .wf-stage-dot {
  background: transparent;
  border: 1px solid var(--border-strong, #999);
  box-sizing: border-box;
}
.wf-stage-chip[data-status='running'],
.wf-stage-chip[data-status='paused'] {
  color: var(--color-warning, #e08a00);
  font-weight: var(--font-weight-medium);
  background: color-mix(in srgb, var(--color-warning, #e08a00) 12%, var(--bg-primary));
}
.wf-stage-chip[data-status='running'] .wf-stage-dot,
.wf-stage-chip[data-status='paused'] .wf-stage-dot {
  background: var(--color-warning, #e08a00);
}
.wf-stage-chip[data-status='running'] .wf-stage-dot {
  animation: wf-stage-pulse 1.2s ease-in-out infinite;
}
/* 「正在执行」的那一格整格呼吸（底色 + 边框一起明暗）：只闪 6px 小圆点，
   一眼扫过去和「已完成」分不出来。与画布节点/结构视图同口径，不 opt-out
   prefers-reduced-motion——这是「在跑」唯一的动感通道。 */
.wf-stage-chip[data-status='running'] {
  animation: wf-stage-breathe 1.6s ease-in-out infinite;
}
@keyframes wf-stage-breathe {
  0%, 100% {
    background-color: color-mix(in srgb, var(--color-warning, #e08a00) 12%, var(--bg-primary));
    border-color: transparent;
  }
  50% {
    background-color: color-mix(in srgb, var(--color-warning, #e08a00) 32%, var(--bg-primary));
    border-color: color-mix(in srgb, var(--color-warning, #e08a00) 60%, transparent);
  }
}

/* 「你正在看的这一格」：强调色外圈（和状态色是两回事）。 */
.wf-stage-chip.is-viewed {
  outline: 1.5px solid var(--accent-color);
  outline-offset: 0;
}

/* 「第 N 轮」：这一格跑过不止一轮（环路）。 */
.wf-stage-tag {
  font-size: var(--font-size-2xs);
  font-weight: normal;
  padding: 0 var(--space-2);
  line-height: calc(14 * var(--dp));
  border: 1px solid var(--border-strong, #999);
  border-radius: var(--radius-full);
  color: var(--text-muted);
}
.wf-stage-chip[data-status='running'] .wf-stage-tag,
.wf-stage-chip[data-status='paused'] .wf-stage-tag {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

/* 回边（循环）：一行很小的字挂在阶段条最右。 */
.wf-stage-loop {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
  padding: 0 var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}
.wf-stage-loop-arrow {
  color: var(--accent-color);
}
.wf-stage-loop.is-fired {
  color: var(--color-warning, #e08a00);
}
.wf-stage-loop.is-fired .wf-stage-loop-arrow {
  color: var(--color-warning, #e08a00);
}

@keyframes wf-stage-pulse {
  50% {
    opacity: 0.3;
  }
}

/* ── 无人值守开关（胶囊）：跟阶段条 / 窄栏下拉框同一行，靠右；形状照窄栏
     那颗「第 N / M 阶段」胶囊（28dp 高、radius-full），开关状态用警示色点亮
     （与单聊那颗 chip 同一套语义）。 ── */
.wf-stage-mode {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: calc(28 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font: inherit;
  font-size: var(--font-size-sm);
  white-space: nowrap;
  cursor: pointer;
}
.wf-stage-mode:hover:not(:disabled) {
  color: var(--text-primary);
  border-color: var(--text-muted);
}
.wf-stage-mode:disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}
.wf-stage-mode.is-on {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

/* ── 命令组（节点视图的本步动作）：靠右 ── */
.wf-stage-commands {
  flex: none;
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}

/* ── 第二行：整条运行的状态（只有概览视图有） ── */
.wf-stage-status {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 5px;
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

.wf-stage-status[data-tone='running'] .wf-run-dot,
.wf-stage-status[data-tone='waiting'] .wf-run-dot {
  background: var(--color-warning, #e08a00);
}

.wf-stage-status[data-tone='waiting'] .wf-run-dot.pulse {
  animation: wf-pulse 1.2s ease-in-out infinite;
}

.wf-stage-status[data-tone='ok'] .wf-run-dot {
  background: var(--color-success, #2f9e44);
}

@keyframes wf-pulse {
  50% {
    opacity: 0.35;
  }
}

.wf-run-status-text {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.wf-stage-status[data-tone='running'] .wf-run-status-text,
.wf-stage-status[data-tone='waiting'] .wf-run-status-text {
  color: var(--color-warning, #e08a00);
}

.wf-stage-status[data-tone='ok'] .wf-run-status-text {
  color: var(--color-success, #2f9e44);
}

.wf-run-meta {
  white-space: nowrap;
}

/* ── 窄栏那一行里的状态圆点：状态直接长在胶囊按钮上，下面不再单起一行 ──
   与宽屏阶段条同口径：正在跑橙色并整格呼吸（只闪 6px 圆点一眼看不出在跑），
   等你回答橙色常亮，完成绿色，没轮到空心灰点。 */
.wf-stage-mdot {
  flex: none;
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: var(--border-strong, #999);
  box-sizing: border-box;
}
.wf-stage-mdot[data-status='running'],
.wf-stage-mdot[data-status='paused'] {
  background: var(--color-warning, #e08a00);
}
.wf-stage-mdot[data-status='running'] {
  animation: wf-stage-pulse 1.2s ease-in-out infinite;
}
.wf-stage-mdot[data-status='succeeded'] {
  background: var(--color-success, #2f9e44);
}
.wf-stage-mdot[data-status='cancelled'] {
  background: var(--text-muted);
}
.wf-stage-mdot[data-status='pending'],
.wf-stage-mdot[data-status='skipped'] {
  background: transparent;
  border: 1px solid var(--border-strong, #999);
}

.wf-stage-hint {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
/* 信息区：一条横幅（图标 + 文字），同 NodeInspector 的 .wf-info-banner 口径。 */
.wf-stage-hint-banner {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary, #f5f5f5);
  color: var(--text-secondary, #666);
  line-height: 1.5;
}
.wf-stage-hint-icon {
  flex-shrink: 0;
  margin-top: 2px;
  color: var(--accent-color, #0066cc);
}
.wf-stage-hint[data-tone='waiting'] .wf-stage-hint-banner {
  background: color-mix(in srgb, var(--color-warning, #e08a00) 10%, var(--bg-primary));
  color: var(--text-primary);
}
.wf-stage-hint[data-tone='waiting'] .wf-stage-hint-icon {
  color: var(--color-warning, #e08a00);
}
.wf-stage-hint-text {
  min-width: 0;
  word-break: break-word;
}

/* ── 窄栏（手机 / 分屏窄窗格 / 三栏布局的聊天列） ──
   chat-pane 是 ChatPanelContent 上的 size container；用 @container 而不是
   @media，分屏时窗格宽度和窗口宽度是解耦的。40rem = 600 设计 px：三栏布局里
   聊天窗格通常只有 ~460px，横向阶段条在那里只剩 200px 出头、要横向滚，读不清；
   600px 以上（宽屏两栏 / 只看聊天）才横铺整条流程。 */
.wf-stage-mbar,
.wf-stage-sheet {
  display: none;
}

@container chat-pane (max-width: 40rem) {
  .wf-stage-nav {
    flex-wrap: wrap;
    gap: var(--space-3);
  }
  .wf-stage-back,
  .wf-stage-stepper {
    display: none;
  }
  .wf-stage-mbar {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    flex: 1;
    min-width: 0;
  }
  /* 命令组另起一行，从左排起（窄栏放不下就横向滚动，不换行）。 */
  .wf-stage-commands {
    flex: 1 1 100%;
    margin-left: 0;
    justify-content: flex-start;
    overflow-x: auto;
    scrollbar-width: none;
  }
  .wf-stage-commands::-webkit-scrollbar {
    display: none;
  }
  .wf-stage-sheet {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    max-height: 45vh;
    overflow-y: auto;
    padding: var(--space-4) var(--space-5);
    border: 1px solid var(--border-color);
    border-radius: var(--radius-sm);
    background: var(--bg-secondary);
  }
  .wf-stage-hint {
    padding-left: 0;
  }
}

.wf-stage-mback {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-secondary);
  cursor: pointer;
}

/* 模式 chip 跟左边那行「第 N / M 阶段」等高，别一高一矮。 */
.wf-stage-mprogress {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  height: calc(28 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
}
.wf-stage-mlabel {
  flex: none;
  font-weight: var(--font-weight-medium);
  font-variant-numeric: tabular-nums;
}
.wf-stage-msub {
  flex: 1;
  min-width: 0;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 当前节点名跟着状态上色（与宽屏阶段条同口径），不能一直灰着：
   正在跑 / 等你回答是橙色，已完成是正常字色，还没轮到才淡。 */
.wf-stage-mprogress[data-status='running'] .wf-stage-msub,
.wf-stage-mprogress[data-status='paused'] .wf-stage-msub {
  color: var(--color-warning, #e08a00);
  font-weight: var(--font-weight-medium);
}
.wf-stage-mprogress[data-status='succeeded'] .wf-stage-msub {
  color: var(--text-primary);
}
.wf-stage-mprogress[data-status='cancelled'] .wf-stage-msub {
  color: var(--text-muted);
}
.wf-stage-mprogress[data-status='pending'] .wf-stage-msub,
.wf-stage-mprogress[data-status='skipped'] .wf-stage-msub {
  opacity: 0.55;
}
.wf-stage-chev {
  flex: none;
  color: var(--text-muted);
  transition: transform var(--duration-fast, 0.15s);
}
.wf-stage-chev.is-open {
  transform: rotate(180deg);
}

.wf-stage-sheet-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
}
.wf-stage-sheet-no {
  flex: none;
  width: calc(48 * var(--dp));
  padding-top: var(--space-2);
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.wf-stage-sheet-nodes {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  min-width: 0;
}
.wf-stage-sheet-loops {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
</style>
