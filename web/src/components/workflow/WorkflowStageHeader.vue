<template>
  <div class="wf-stage-head">
    <!-- 桌面：返回 + 横向阶段条（一列 = 一个阶段）+ 模式 chip -->
    <div class="wf-stage-nav">
      <button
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
              :class="{ 'is-viewed': n.nodeId === viewed.nodeId }"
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

      <slot name="mode-chip" />
    </div>

    <!-- 手机 / 窄栏：收成一行「第 N / M 阶段 · 节点名」，点开竖着看整条流程 -->
    <div class="wf-stage-mbar">
      <button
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
        <span class="wf-stage-mlabel">{{ t('workflow.run.stageCompact', { n: viewedLayer + 1, total: stages.columns.length }) }}</span>
        <span class="wf-stage-msub">{{ compactSub }}</span>
        <ChevronDown :size="12" class="wf-stage-chev" :class="{ 'is-open': sheetOpen }" />
      </button>
      <slot name="mode-chip" />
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
            :class="{ 'is-viewed': n.nodeId === viewed.nodeId }"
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

    <div v-if="hint || canStartHandoff" class="wf-stage-hint" data-role="workflow-stage-hint" :data-tone="hintTone">
      <div v-if="hint" class="wf-stage-hint-banner" role="note">
        <Info :size="14" class="wf-stage-hint-icon" aria-hidden="true" />
        <span class="wf-stage-hint-text">{{ hint }}</span>
      </div>
      <button
        v-if="canStartHandoff"
        type="button"
        class="wf-stage-action-btn"
        data-action="workflow-start-handoff"
        :disabled="nodeActionBusy"
        :title="t('workflow.run.startHandoffTip')"
        v-tip
        @click="onStartHandoff"
      >{{ nodeActionBusy ? t('workflow.run.startHandoffRunning') : t('workflow.run.startHandoff') }}</button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 节点会话的「当前阶段」标识：一条紧凑的横向阶段条（一列 = 一个阶段，同列
 * 并排的就是并行跑的节点）+ 下面一行当前节点状态。替换原来只有一行小字
 * 「正在与「X」对话」的状态条，以及更早那版占一大块圆角矩形的大标题区。
 *
 * 窄栏（手机 / 分屏窄窗格）不横铺整条流程：收成一行「第 N / M 阶段 · 节点名」，
 * 点开一张竖着的阶段列表。判定用 `@container chat-pane`，不是 @media——分屏时
 * 窗格宽度和窗口宽度解耦。
 *
 * 图很宽时阶段条横向滚动：两端用 mask 淡出提示还有内容（设计指南「横向滚动的
 * 条」），并在切换 / 自动跳到某个节点时把那一格滚进可见区域。
 *
 * 数据全来自运行详情已有的 graph / nodeStatuses / nodes，不新增接口。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { pauseReasonText } from '@/utils/workflowPauseReason'
import { ArrowLeft, ChevronDown, Info } from 'lucide-vue-next'
import { buildRunStages, latestExecOf, type StageLoop, type StageNode } from './runStages'
import { runStatusKey, startHandoff, type NodeStatus, type WorkflowRun } from './api'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'

const props = defineProps<{
  run: WorkflowRun
  /** 正在看的这一次执行。 */
  viewed: { nodeId: string; name: string; execId?: string; sessionId?: string }
}>()

const emit = defineEmits<{
  'close-node': []
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
}>()

const { t } = useI18n()
const toast = useToast()
const TAG = 'WorkflowStageHeader'
const nodeActionBusy = ref(false)

const stages = computed(() => buildRunStages(props.run))
const viewedLayer = computed(() => stages.value.layerOf[props.viewed.nodeId] ?? 0)
const parallelCount = computed(() => stages.value.columns[viewedLayer.value]?.nodes.length ?? 1)

/** 正在看的那次执行（节点视图按执行选，状态优先取这次执行的记录）。 */
const viewedExec = computed(() => {
  const nodes = props.run.nodes ?? []
  if (props.viewed.execId) {
    const hit = nodes.find((n) => n.id === props.viewed.execId)
    if (hit) return hit
  }
  return latestExecOf(props.run, props.viewed.nodeId)
})

const viewedStatus = computed<NodeStatus>(() => {
  // 账本 nodeStatuses 才是「这一步现在什么状态」的权威（见 runStages.isWaitingNode）。
  // 同一步被后续轮次跑成功后，早先那条 paused 的执行记录还在 nodes 里——只看
  // 记录会让历史轮次显示成「已暂停」并给出「现在交接」（点了必被后端拒绝）。
  const ledger = props.run.nodeStatuses
  if (ledger && Object.prototype.hasOwnProperty.call(ledger, props.viewed.nodeId)) {
    return ledger[props.viewed.nodeId]
  }
  return viewedExec.value?.status ?? 'pending'
})

/** 引擎现在停在哪一步（运行中 / 等你回答）。 */
const currentNowId = computed(() => {
  const statuses = props.run.nodeStatuses ?? {}
  for (const [id, s] of Object.entries(statuses)) {
    if (s === 'running' || s === 'paused') return id
  }
  return ''
})
const currentNowName = computed(() => {
  for (const col of stages.value.columns) {
    for (const n of col.nodes) if (n.nodeId === currentNowId.value) return n.name
  }
  return currentNowId.value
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
  const parts = [props.viewed.name]
  if (parallelCount.value > 1) parts.push(t('workflow.run.stageParallelShort', { n: parallelCount.value }))
  return parts.join(' · ')
})

/** 回边那行小字：「不通过 → 回到 起草」（边没写标签就只写「回到 起草」）。 */
function loopText(l: StageLoop): string {
  const back = t('workflow.run.stageLoopBack', { node: l.toName })
  return l.label ? `${l.label} → ${back}` : back
}

const hint = computed(() => {
  if (viewedStatus.value === 'paused') {
    const err = pauseReasonText(viewedExec.value?.error, t).text.replace(/\s+/g, ' ').trim()
    return err || t('workflow.run.stageWaitingHint')
  }
  if (currentNowId.value && currentNowId.value !== props.viewed.nodeId) {
    return t('workflow.run.stageViewingOther', { node: currentNowName.value })
  }
  return ''
})
const hintTone = computed(() => {
  if (viewedStatus.value === 'paused') return 'waiting'
  return 'accent'
})

/** 这一看的那次执行是「已暂停」且运行没在跑：给「现在交接」。 */
const canStartHandoff = computed(
  () => viewedStatus.value === 'paused' && props.run.status !== 'running' && !!viewedExec.value,
)

async function onStartHandoff() {
  const r = props.run
  const exec = viewedExec.value
  if (!r || !exec || nodeActionBusy.value) return
  nodeActionBusy.value = true
  try {
    await startHandoff(r.id, props.viewed.nodeId, exec.id || '')
    toast.show(t('workflow.run.startHandoff'))
  } catch (err) {
    appLog.w(TAG, 'start handoff failed', err)
    toast.show(t('workflow.run.startHandoffFailed'), { type: 'error', icon: 'error', duration: 3000 })
  } finally {
    nodeActionBusy.value = false
  }
}

/** 这个节点有没有可进入的会话（有执行记录且带节点会话 id）。 */
function clickable(nodeId: string): boolean {
  const exec = latestExecOf(props.run, nodeId)
  return !!exec?.sessionId
}

function onChipClick(n: StageNode) {
  if (n.nodeId === props.viewed.nodeId) return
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
  const chip = stepper.querySelector(`[data-node-id="${props.viewed.nodeId}"]`) as HTMLElement | null
  if (!chip || typeof chip.scrollIntoView !== 'function') return
  chip.scrollIntoView({
    block: 'nearest',
    inline: 'center',
    behavior: prefersReducedMotion() ? 'auto' : 'smooth',
  })
}

watch(
  () => [stages.value, props.viewed.nodeId],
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

/* ── 桌面：返回 + 阶段条 + 模式 chip ── */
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
.wf-stage-mdot[data-status='pending'],
.wf-stage-mdot[data-status='skipped'] {
  background: transparent;
  border: 1px solid var(--border-strong, #999);
}

.wf-stage-hint {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding-left: calc(34 * var(--dp));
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
/* 按钮靠右，左侧整条留给信息横幅。 */
.wf-stage-action-btn {
  flex: none;
  margin-left: auto;
  padding: 3px 12px;
  border: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 72%, black);
  border-radius: var(--radius-xs);
  background: var(--accent-color, #0066cc);
  color: #fff;
  font: inherit;
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.wf-stage-action-btn:hover {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 85%, black);
}
.wf-stage-action-btn:disabled {
  opacity: 0.5;
  cursor: default;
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
    display: none;
  }
  .wf-stage-mbar {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-width: 0;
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
.wf-stage-mbar :deep(.wf-run-mode-chip) {
  height: calc(28 * var(--dp));
}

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
