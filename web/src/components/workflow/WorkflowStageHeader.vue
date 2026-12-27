<template>
  <div class="wf-stage-head" :data-tone="tone">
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
        <span class="wf-stage-back-text">{{ t('workflow.run.backToOverview') }}</span>
      </button>

      <div class="wf-stage-stepper">
        <div ref="trackRef" class="wf-stage-track">
          <svg ref="wiresRef" class="wf-stage-wires" aria-hidden="true">
            <path v-for="w in wires" :key="w.key" :d="w.d" :data-tone="w.tone" />
          </svg>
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
              <span v-if="n.status === 'skipped'" class="wf-stage-tag">{{ t('workflow.run.stageNotTaken') }}</span>
              <span v-if="n.nodeId === currentNowId && n.nodeId !== viewed.nodeId" class="wf-stage-tag is-now">
                {{ t('workflow.run.stageNow') }}
              </span>
            </component>
          </div>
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
        :aria-expanded="sheetOpen"
        @click="sheetOpen = !sheetOpen"
      >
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
            <span v-if="n.status === 'skipped'" class="wf-stage-tag">{{ t('workflow.run.stageNotTaken') }}</span>
            <span v-if="n.nodeId === currentNowId && n.nodeId !== viewed.nodeId" class="wf-stage-tag is-now">
              {{ t('workflow.run.stageNow') }}
            </span>
          </component>
        </div>
      </div>
    </div>

    <!-- 大标题区：这一步什么状态 + 节点名 + 第几阶段 + 并行/用时/智能体/轮次 -->
    <div class="wf-stage-title-row">
      <span class="wf-stage-badge" data-role="workflow-stage-badge">
        <span class="wf-stage-pulse" aria-hidden="true"></span>
        {{ badgeText }}
      </span>
      <span class="wf-stage-name" data-role="workflow-stage-name">{{ viewed.name }}</span>
      <span class="wf-stage-index">
        {{ t('workflow.run.stageOf', { n: viewedLayer + 1, total: stages.columns.length }) }}
      </span>
      <span v-if="parallelCount > 1" class="wf-stage-parallel">
        {{ t('workflow.run.stageParallelCount', { n: parallelCount }) }}
      </span>
      <span v-if="metaText" class="wf-stage-meta">{{ metaText }}</span>
    </div>

    <div v-if="hint" class="wf-stage-hint" data-role="workflow-stage-hint" :data-tone="hintTone">{{ hint }}</div>
  </div>
</template>

<script setup lang="ts">
/**
 * 节点会话的「当前阶段」标识：横向阶段条（一列 = 一个阶段，同列并排的就是
 * 并行跑的节点）+ 大标题区。替换原来只有一行小字「正在与「X」对话」的状态条。
 *
 * 窄栏（手机 / 分屏窄窗格）不横铺整条流程：收成一行「第 N / M 阶段 · 节点名」，
 * 点开一张竖着的阶段列表。判定用 `@container chat-pane`，不是 @media——分屏时
 * 窗格宽度和窗口宽度解耦。
 *
 * 数据全来自运行详情已有的 graph / nodeStatuses / nodes，不新增接口。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, ChevronDown } from 'lucide-vue-next'
import { useAgents } from '@/composables/useAgents'
import { formatDuration } from '@/utils/format'
import { buildRunStages, latestExecOf, type StageNode } from './runStages'
import { runStatusKey, type NodeStatus, type WorkflowRun } from './api'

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
const { getAgent, getAgentName } = useAgents()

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
  return viewedExec.value?.status ?? props.run.nodeStatuses?.[props.viewed.nodeId] ?? 'pending'
})

/** 引擎现在停在哪一步（运行中 / 等你回答）。 */
const currentNowId = computed(() => {
  const statuses = props.run.nodeStatuses ?? {}
  for (const [id, s] of Object.entries(statuses)) {
    if (s === 'running' || s === 'waiting_input') return id
  }
  return ''
})
const currentNowName = computed(() => {
  for (const col of stages.value.columns) {
    for (const n of col.nodes) if (n.nodeId === currentNowId.value) return n.name
  }
  return currentNowId.value
})

const tone = computed(() => {
  switch (viewedStatus.value) {
    case 'running':
    case 'waiting_input':
      return 'running'
    case 'succeeded':
      return 'ok'
    case 'failed':
      return 'bad'
    default:
      return 'idle'
  }
})

const badgeText = computed(() => {
  switch (viewedStatus.value) {
    case 'running':
      return t('workflow.run.stageBadgeRunning')
    case 'waiting_input':
      return t('workflow.run.stageBadgeWaiting')
    case 'failed':
      return t('workflow.run.stageBadgeFailed')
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

const metaText = computed(() => {
  const parts: string[] = []
  const exec = viewedExec.value
  if (exec?.startedAt) {
    const end = exec.finishedAt ? new Date(exec.finishedAt).getTime() : Date.now()
    const ms = end - new Date(exec.startedAt).getTime()
    if (ms > 0) parts.push(formatDuration(ms))
  }
  const agentId = exec?.agentId
  if (agentId) parts.push(getAgent(agentId) ? getAgentName(agentId) : agentId)
  if (exec && exec.iteration > 0) parts.push(t('workflow.run.round', { n: exec.iteration + 1 }))
  return parts.join(' · ')
})

const compactSub = computed(() => {
  const parts = [props.viewed.name]
  if (parallelCount.value > 1) parts.push(t('workflow.run.stageParallelShort', { n: parallelCount.value }))
  return parts.join(' · ')
})

const hint = computed(() => {
  if (viewedStatus.value === 'waiting_input') return t('workflow.run.stageWaitingHint')
  if (viewedStatus.value === 'failed') {
    const err = (viewedExec.value?.error ?? '').replace(/\s+/g, ' ').trim()
    return err.length > 120 ? err.slice(0, 120) + '…' : err
  }
  if (currentNowId.value && currentNowId.value !== props.viewed.nodeId) {
    return t('workflow.run.stageViewingOther', { node: currentNowName.value })
  }
  return ''
})
const hintTone = computed(() => {
  if (viewedStatus.value === 'waiting_input') return 'waiting'
  if (viewedStatus.value === 'failed') return 'bad'
  return 'accent'
})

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

// ── 阶段之间的连线（分叉 / 汇聚 / 落选分支虚线）：按真实 DOM 位置画 ──
//
// 线的 <path> 必须走模板（v-for）渲染：scoped 样式会给模板元素挂 data-v 属性，
// JS 里 createElementNS 造出来的 path 拿不到那个属性，`fill: none` / `stroke`
// 全部命中不了，SVG 默认的黑色实心填充就会把曲线填成黑块（直线近乎看不见）。
const trackRef = ref<HTMLElement | null>(null)
const wiresRef = ref<SVGSVGElement | null>(null)
const sheetOpen = ref(false)

interface Wire {
  key: string
  d: string
  tone: string
}
const wires = ref<Wire[]>([])

function drawWires() {
  const track = trackRef.value
  const svg = wiresRef.value
  if (!track || !svg) return
  const tb = track.getBoundingClientRect()
  if (tb.width <= 0 || tb.height <= 0) return
  svg.setAttribute('width', String(tb.width))
  svg.setAttribute('height', String(tb.height))
  svg.setAttribute('viewBox', `0 0 ${tb.width} ${tb.height}`)
  const next: Wire[] = []
  for (const e of stages.value.edges) {
    const a = track.querySelector(`[data-node-id="${e.from}"]`)
    const b = track.querySelector(`[data-node-id="${e.to}"]`)
    if (!a || !b) continue
    const ra = a.getBoundingClientRect()
    const rb = b.getBoundingClientRect()
    const x1 = ra.right - tb.left
    const y1 = ra.top + ra.height / 2 - tb.top
    const x2 = rb.left - tb.left
    const y2 = rb.top + rb.height / 2 - tb.top
    const mx = Math.max(8, (x2 - x1) * 0.5)
    next.push({
      key: `${e.from}>${e.to}`,
      d: `M ${x1} ${y1} C ${x1 + mx} ${y1}, ${x2 - mx} ${y2}, ${x2} ${y2}`,
      tone: e.tone,
    })
  }
  wires.value = next
}

let resizeObserver: ResizeObserver | null = null

watch(
  () => [stages.value, props.viewed.nodeId, props.run.nodeStatuses],
  () => {
    void nextTick(drawWires)
  },
  { immediate: true },
)

onMounted(() => {
  // 容器宽度一变（分屏拖动、展开收起）就要重画；窗口 resize 由它兜住。
  if (typeof ResizeObserver !== 'undefined' && trackRef.value) {
    resizeObserver = new ResizeObserver(() => drawWires())
    resizeObserver.observe(trackRef.value)
  }
  void nextTick(drawWires)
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
  padding: var(--space-4) var(--space-6);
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
  gap: var(--space-1);
  height: calc(26 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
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
}
.wf-stage-stepper::-webkit-scrollbar {
  display: none;
}

.wf-stage-track {
  position: relative;
  display: flex;
  align-items: center;
  width: max-content;
  min-width: 100%;
  min-height: calc(60 * var(--dp));
  padding: var(--space-2) 0;
}

.wf-stage-wires {
  position: absolute;
  inset: 0;
  pointer-events: none;
  overflow: visible;
}
.wf-stage-wires path {
  fill: none;
  stroke-width: 1.5;
}
.wf-stage-wires path[data-tone='ok'] {
  stroke: var(--color-success, #2f9e44);
  opacity: 0.75;
}
.wf-stage-wires path[data-tone='bad'] {
  stroke: var(--color-danger, #d33);
  opacity: 0.75;
}
.wf-stage-wires path[data-tone='warn'] {
  stroke: var(--color-warning, #e08a00);
  opacity: 0.75;
}
.wf-stage-wires path[data-tone='muted'] {
  stroke: var(--border-strong, #999);
  opacity: 0.8;
}
.wf-stage-wires path[data-tone='gone'] {
  stroke: var(--border-strong, #999);
  opacity: 0.5;
  stroke-dasharray: 3 3;
}

.wf-stage-col {
  position: relative;
  z-index: 1;
  flex: none;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: var(--space-2);
  padding: 0 var(--space-5);
}

.wf-stage-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  height: calc(26 * var(--dp));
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
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--border-strong, #999);
}
.wf-stage-chip[data-status='succeeded'] {
  color: var(--text-primary);
}
.wf-stage-chip[data-status='succeeded'] .wf-stage-dot {
  background: var(--color-success, #2f9e44);
}
.wf-stage-chip[data-status='failed'] {
  color: var(--color-danger, #d33);
}
.wf-stage-chip[data-status='failed'] .wf-stage-dot {
  background: var(--color-danger, #d33);
}
.wf-stage-chip[data-status='pending'] {
  opacity: 0.55;
  border-color: var(--border-strong, #999);
  border-style: dashed;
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
.wf-stage-chip[data-status='waiting_input'] {
  color: var(--color-warning, #e08a00);
  font-weight: var(--font-weight-medium);
  background: color-mix(in srgb, var(--color-warning, #e08a00) 12%, var(--bg-primary));
  border-color: color-mix(in srgb, var(--color-warning, #e08a00) 55%, transparent);
}
.wf-stage-chip[data-status='running'] .wf-stage-dot,
.wf-stage-chip[data-status='waiting_input'] .wf-stage-dot {
  background: var(--color-warning, #e08a00);
}
.wf-stage-chip[data-status='running'] .wf-stage-dot {
  animation: wf-stage-pulse 1.2s ease-in-out infinite;
}

/* 「你正在看的这一格」：强调色外圈（和状态色是两回事）。 */
.wf-stage-chip.is-viewed {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.wf-stage-tag {
  font-size: var(--font-size-2xs);
  font-weight: normal;
  padding: 0 var(--space-2);
  line-height: calc(15 * var(--dp));
  border: 1px solid var(--border-strong, #999);
  border-radius: var(--radius-full);
  color: var(--text-muted);
}
.wf-stage-tag.is-now {
  border-color: var(--color-warning, #e08a00);
  background: var(--color-warning, #e08a00);
  color: var(--bg-primary);
}

@keyframes wf-stage-pulse {
  50% {
    opacity: 0.3;
  }
}
@media (prefers-reduced-motion: reduce) {
  .wf-stage-chip[data-status='running'] .wf-stage-dot {
    animation: none;
  }
}

/* ── 大标题区 ── */
.wf-stage-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-4) var(--space-5);
  min-width: 0;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color);
  border-left: calc(3 * var(--dp)) solid var(--border-strong, #999);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}
.wf-stage-head[data-tone='running'] .wf-stage-title-row {
  border-left-color: var(--color-warning, #e08a00);
  background: color-mix(in srgb, var(--color-warning, #e08a00) 10%, var(--bg-secondary));
}
.wf-stage-head[data-tone='ok'] .wf-stage-title-row {
  border-left-color: var(--color-success, #2f9e44);
  background: color-mix(in srgb, var(--color-success, #2f9e44) 10%, var(--bg-secondary));
}
.wf-stage-head[data-tone='bad'] .wf-stage-title-row {
  border-left-color: var(--color-danger, #d33);
  background: color-mix(in srgb, var(--color-danger, #d33) 10%, var(--bg-secondary));
}

.wf-stage-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: calc(1 * var(--dp)) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
}
.wf-stage-head[data-tone='running'] .wf-stage-badge {
  color: var(--color-warning, #e08a00);
  border-color: var(--color-warning, #e08a00);
}
.wf-stage-head[data-tone='ok'] .wf-stage-badge {
  color: var(--color-success, #2f9e44);
  border-color: var(--color-success, #2f9e44);
}
.wf-stage-head[data-tone='bad'] .wf-stage-badge {
  color: var(--color-danger, #d33);
  border-color: var(--color-danger, #d33);
}
.wf-stage-pulse {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: currentColor;
}
.wf-stage-head[data-tone='running'] .wf-stage-pulse {
  animation: wf-stage-pulse 1.2s ease-in-out infinite;
}
@media (prefers-reduced-motion: reduce) {
  .wf-stage-head[data-tone='running'] .wf-stage-pulse {
    animation: none;
  }
}

.wf-stage-name {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-bold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.wf-stage-index {
  flex: none;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.wf-stage-parallel {
  flex: none;
  padding: calc(1 * var(--dp)) var(--space-4);
  border: 1px dashed var(--border-strong, #999);
  border-radius: var(--radius-full);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-stage-meta {
  margin-left: auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-stage-hint {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.wf-stage-hint[data-tone='waiting'] {
  color: var(--color-warning, #e08a00);
  font-weight: var(--font-weight-medium);
}
.wf-stage-hint[data-tone='bad'] {
  color: var(--color-danger, #d33);
  font-weight: var(--font-weight-medium);
}
.wf-stage-hint[data-tone='accent'] {
  color: var(--accent-color);
  font-weight: var(--font-weight-medium);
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
  .wf-stage-meta {
    margin-left: 0;
  }
  /* 窄栏那一行已经写着「第 N / M 阶段」，标题区不再重复一遍。 */
  .wf-stage-index {
    display: none;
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
</style>
