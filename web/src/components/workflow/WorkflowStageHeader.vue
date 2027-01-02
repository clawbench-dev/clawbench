<template>
  <div class="wf-stage-head" data-role="workflow-run-header">
    <!-- ══ 概览视图：状态 + 分段进度条 + 流程快照（不再有阶段条；时间轴在下面 RunStructure） ══ -->
    <template v-if="isOverview">
      <div class="wf-ov-head" data-role="workflow-statusbar" :data-tone="runStatusTone(phase)">
        <div class="wf-ov-line">
          <span class="wf-run-dot" :class="{ pulse: isWaiting }"></span>
          <span class="wf-run-status-text">{{ statusLabel }}</span>
          <span v-if="run.round > 0" class="wf-run-meta">· {{ t('workflow.run.round', { n: run.round + 1 }) }}</span>
          <span v-if="elapsedLabel" class="wf-run-meta" data-role="workflow-elapsed">· {{ t('workflow.run.totalDuration', { duration: elapsedLabel }) }}</span>
          <button
            v-if="showSnapshot"
            type="button"
            class="wf-stage-snapshot"
            data-action="workflow-view-snapshot"
            @click="emit('open-snapshot', { runId: props.run.id, workflowId: props.run.workflowId })"
          >
            <Eye :size="12" />
            {{ t('workflow.run.viewSnapshot') }}
          </button>
        </div>
        <div class="wf-ov-progress-row">
          <div class="wf-ov-bar">
            <div class="wf-ov-progress" aria-hidden="true">
              <template v-for="(seg, i) in progressSegments" :key="seg.key">
                <span v-if="i > 0" class="wf-ov-tick"></span>
                <span
                  class="wf-ov-seg"
                  :class="`is-${seg.status}`"
                  :data-node-id="seg.nodeId || undefined"
                  v-tip="{ text: seg.tip, tap: true }"
                ></span>
              </template>
            </div>
            <div v-if="showNames" class="wf-ov-names" aria-hidden="true">
              <template v-for="(seg, i) in progressSegments" :key="seg.key">
                <span v-if="i > 0" class="wf-ov-tick"></span>
                <span class="wf-ov-name" :class="`is-${seg.status}`">{{ seg.name }}</span>
              </template>
            </div>
          </div>
          <span class="wf-ov-count" data-role="workflow-progress-count">
            {{ t('workflow.run.progressCount', { done: progressDone, total: progressTotal }) }}
          </span>
        </div>
      </div>
    </template>

    <!-- ══ 节点视图：返回 + 该节点自己那条轴 + 本步命令 ══ -->
    <template v-else>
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
            <!-- 折叠态：前面还有没露出来的格子 -->
            <template v-if="!chainExpanded && chain.hiddenBefore > 0">
              <button
                type="button"
                class="wf-chain-fold"
                data-action="workflow-chain-expand"
                @click="chainExpanded = true"
              >{{ t('workflow.run.chainFold', { n: chain.hiddenBefore }) }}</button>
              <span class="wf-chain-line"></span>
            </template>
            <!-- 展开态：给一个「收起」回到默认窗口 -->
            <template v-else-if="chainExpanded && chain.entries.length > chainWindow * 2 + 1">
              <button
                type="button"
                class="wf-chain-fold"
                data-action="workflow-chain-collapse"
                @click="chainExpanded = false"
              >{{ t('workflow.run.chainCollapse') }}</button>
              <span class="wf-chain-line"></span>
            </template>

            <template v-for="(item, k) in chain.items" :key="item.entry.key">
              <span v-if="k > 0 || chain.foldedBefore" class="wf-chain-line"></span>
              <component
                :is="clickable(item.entry) ? 'button' : 'span'"
                :type="clickable(item.entry) ? 'button' : undefined"
                class="wf-stage-chip"
                :class="{ 'is-viewed': item.isCurrent }"
                :data-status="item.entry.status"
                :data-node-id="item.entry.nodeId"
                :data-exec-id="item.entry.execId"
                :data-current="item.isCurrent ? 'true' : undefined"
                :data-action="clickable(item.entry) ? 'workflow-stage-node' : undefined"
                @click="onChipClick(item.entry)"
              >
                <span class="wf-stage-dot" aria-hidden="true"></span>
                <span class="wf-stage-chip-name">{{ item.entry.name }}</span>
                <span v-if="item.entry.showRound" class="wf-stage-tag">{{ t('workflow.run.round', { n: item.entry.round + 1 }) }}</span>
              </component>
            </template>

            <!-- 折叠态：后面还有没露出来的格子 -->
            <template v-if="!chainExpanded && chain.hiddenAfter > 0">
              <span class="wf-chain-line"></span>
              <button
                type="button"
                class="wf-chain-fold"
                data-action="workflow-chain-expand"
                @click="chainExpanded = true"
              >{{ t('workflow.run.chainFold', { n: chain.hiddenAfter }) }}</button>
            </template>

            <!-- 后面还不确定：一段往右渐隐的虚线 + 两个淡字「待定」 -->
            <template v-if="chain.tailUnknown">
              <span class="wf-chain-dash"></span>
              <span class="wf-chain-unknown" data-role="workflow-chain-unknown">{{ t('workflow.run.chainPending') }}</span>
            </template>

            <!-- 回边（循环）：一行很小的字挂在轴尾。 -->
            <span
              v-for="l in chainLoops"
              :key="`${l.from}>${l.to}`"
              class="wf-stage-loop is-fired"
              data-role="workflow-stage-loop"
            >
              <span class="wf-stage-loop-arrow" aria-hidden="true">↻</span>{{ loopText(l) }}
            </span>
          </div>
        </div>

        <!-- 手机 / 窄栏：收成一行「节点名」，点开竖着看这条轴 -->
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
            <span class="wf-stage-msub">{{ viewedNode.name }}</span>
            <ChevronDown :size="12" class="wf-stage-chev" :class="{ 'is-open': sheetOpen }" />
          </button>
        </div>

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

      <div v-if="sheetOpen" class="wf-stage-sheet" data-role="workflow-stage-sheet">
        <div v-for="item in chain.items" :key="item.entry.key" class="wf-stage-sheet-row">
          <component
            :is="clickable(item.entry) ? 'button' : 'span'"
            :type="clickable(item.entry) ? 'button' : undefined"
            class="wf-stage-chip"
            :class="{ 'is-viewed': item.isCurrent }"
            :data-status="item.entry.status"
            :data-node-id="item.entry.nodeId"
            :data-action="clickable(item.entry) ? 'workflow-stage-node' : undefined"
            @click="onChipClick(item.entry)"
          >
            <span class="wf-stage-dot" aria-hidden="true"></span>
            <span class="wf-stage-chip-name">{{ item.entry.name }}</span>
            <span v-if="item.entry.showRound" class="wf-stage-tag">{{ t('workflow.run.round', { n: item.entry.round + 1 }) }}</span>
          </component>
        </div>
        <span v-if="chain.tailUnknown" class="wf-chain-unknown">{{ t('workflow.run.chainPending') }}</span>
      </div>
    </template>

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
 *  - **概览视图**：只有「这次运行现在怎么样」——状态点 + 状态字 + 轮次 + 右端
 *    「流程快照」胶囊，下面一条分段进度条 + 「已完成 X / Y 节点」。概览内容 = 执行
 *    时间轴 `RunStructure`；消息列表只在节点视图，不再有阶段条。
 *  - **节点视图**：返回圆钮 + **当前节点自己那条轴**（已跑过的上游 + 自己 +
 *    已跑过的下游；别的分支不出现；后面还不确定时接一段渐隐虚线 +「待定」）+
 *    本步命令（「现在交接」「继续这一步」）。
 *  - 最后一行：提示横幅（暂停原因 / 正在看别的节点），有才出现。
 *
 * 窄栏（手机 / 分屏窄窗格）不横铺：收成一行「节点名」，点开竖着看这条轴；
 * 判定用 `@container chat-pane`，不是 @media——分屏时窗格宽度和窗口宽度解耦。
 *
 * 数据全来自运行详情已有的 graph / nodeStatuses / nodes，不新增接口。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { pauseReasonText } from '@/utils/workflowPauseReason'
import { formatDuration } from '@/utils/format'
import { ArrowLeft, ChevronDown, Eye, Info } from 'lucide-vue-next'
import { buildNodeChain, displayNodeStatus, latestExecOf, waitingNodes, type ChainEntry, type ChainLoop } from './runStages'
import {
  computeProgress,
  runPhase,
  resumeNode,
  runStatusKey,
  runStatusTone,
  startHandoff,
  type NodeStatus,
  type RunNode,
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
  /** 点了「流程快照」：宿主切到工作流页签的只读快照页。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
}>()

const { t } = useI18n()
const toast = useToast()
const TAG = 'WorkflowStageHeader'
const handoffBusy = ref(false)
const resumeStepBusy = ref(false)
/** 任一节点动作在跑：两颗按钮互锁（但各自的文案不串台）。 */
const nodeActionBusy = computed(() => handoffBusy.value || resumeStepBusy.value)

// ── 流程快照（概览视图） ──
/** 「流程快照」：运行有冻结的图才给（老数据没有 graph 时没有可看的快照）。 */
const showSnapshot = computed(() => !!props.run?.graph)

const isOverview = computed(() => !props.viewed)

/** 高亮 / 参照的那一步：节点视图 = 正在看的那一步；概览 = 引擎现在停的那一步。 */
const viewedNode = computed(() => {
  if (props.viewed) return props.viewed
  const now = currentNowId.value
  if (now) return { nodeId: now, name: currentNowName.value }
  if (props.run.status === 'cancelled') return { nodeId: '', name: '' }
  return { nodeId: '', name: '' }
})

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
  const hit = (props.run.graph?.nodes ?? []).find((n) => n.id === currentNowId.value)
  return hit?.name || currentNowId.value
})

// ── 节点视图那条轴 ──

const chainRaw = computed(() => buildNodeChain(props.run, props.viewed))
/** 默认收起时，当前节点前后各露几个。 */
const chainWindow = 3
const chainExpanded = ref(false)

const chain = computed(() => {
  const all = chainRaw.value.entries
  const cur = chainRaw.value.currentIndex
  const showAll = chainExpanded.value || all.length <= chainWindow * 2 + 1
  if (showAll) {
    return {
      entries: all,
      items: all.map((entry, i) => ({ entry, isCurrent: i === cur })),
      hiddenBefore: 0,
      hiddenAfter: 0,
      foldedBefore: false,
      tailUnknown: chainRaw.value.tailUnknown,
    }
  }
  const c = Math.min(Math.max(cur, 0), all.length - 1)
  const start = Math.max(0, c - chainWindow)
  const end = Math.min(all.length, c + chainWindow + 1)
  const slice = all.slice(start, end)
  return {
    entries: all,
    items: slice.map((entry, k) => ({ entry, isCurrent: start + k === cur })),
    hiddenBefore: start,
    hiddenAfter: all.length - end,
    foldedBefore: start > 0,
    tailUnknown: chainRaw.value.tailUnknown,
  }
})

const chainLoops = computed<ChainLoop[]>(() => chainRaw.value.loops)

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

/** 回边那行小字：「不通过 → 回到 起草」（边没写标签就只写「回到 起草」）。 */
function loopText(l: ChainLoop): string {
  const back = t('workflow.run.stageLoopBack', { node: l.toName })
  return l.label ? `${l.label} → ${back}` : back
}

// ── 概览：整条运行的状态 + 分段进度条 ──

/** 展示状态（waiting = 还在跑但有节点停住等你处理 → 「部分暂停 · 等你处理」）。 */
const phase = computed(() => runPhase(props.run))
const statusLabel = computed(() => t(`workflow.status.${runStatusKey(phase.value)}`))

/**
 * 进度按**快照里的节点数**算（不按执行次数算，循环不增加节点数）。
 * 有账本 `nodeStatuses` 就用账本（能分出「正在跑」和「还没轮到」），
 * 没有账本（老数据）退回 computeProgress 的口径。
 */
const progressCounts = computed(() => {
  const ledger = props.run.nodeStatuses
  const keys = ledger ? Object.keys(ledger) : []
  if (keys.length > 0) {
    const c = { ok: 0, skipped: 0, paused: 0, running: 0, pending: 0 }
    for (const id of keys) {
      const st = displayNodeStatus(props.run, ledger![id])
      if (st === 'succeeded') c.ok += 1
      else if (st === 'skipped') c.skipped += 1
      else if (st === 'paused') c.paused += 1
      else if (st === 'running') c.running += 1
      else c.pending += 1
    }
    return c
  }
  const p = computeProgress(props.run)
  return {
    ok: Math.max(0, p.done - p.skipped),
    skipped: p.skipped,
    paused: props.run.status === 'cancelled' ? 0 : p.paused,
    running: 0,
    pending: p.pending + (props.run.status === 'cancelled' ? p.paused : 0),
  }
})

const progressTotal = computed(() => {
  const c = progressCounts.value
  const sum = c.ok + c.skipped + c.paused + c.running + c.pending
  return sum || props.run.totalNodes || 0
})
/** 已完成 = 成功 + 已跳过（走不到的分支也算走完了）。 */
const progressDone = computed(() => progressCounts.value.ok + progressCounts.value.skipped)

/**
 * 进度条：**一个节点一格**（快照里的节点数，不随回环变多），段间留一道断点，
 * 下面一行是节点名（窄了自动省略号）；悬停看名字 + 状态 + 这一步的耗时。
 * 状态取账本 `nodeStatuses`（没有账本退回该节点最新一次执行）。
 * 老数据没有快照图（`graph` 空）时退回按状态桶画一条（没有节点名）。
 */
const latestExecByNode = computed(() => {
  const m = new Map<string, RunNode>()
  for (const n of props.run.nodes ?? []) {
    const prev = m.get(n.nodeId)
    if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
      m.set(n.nodeId, n)
    }
  }
  return m
})

const progressSegments = computed(() => {
  const graphNodes = props.run.graph?.nodes ?? []
  if (graphNodes.length === 0) {
    const c = progressCounts.value
    const bucketStatus = { ok: 'succeeded', skipped: 'skipped', running: 'running', paused: 'paused', pending: 'pending' } as const
    return (['ok', 'skipped', 'running', 'paused', 'pending'] as const)
      .filter((k) => c[k] > 0)
      .map((k) => ({
        key: k,
        nodeId: '',
        name: '',
        status: bucketStatus[k],
        tip: '',
      }))
  }
  const ledger = props.run.nodeStatuses
  const execs = latestExecByNode.value
  return graphNodes.map((n) => {
    const name = n.name || n.id
    const exec = execs.get(n.id)
    const raw: NodeStatus = ledger && Object.prototype.hasOwnProperty.call(ledger, n.id)
      ? ledger[n.id]
      : (exec?.status ?? 'pending')
    const status = displayNodeStatus(props.run, raw)
    const statusText = t(`workflow.status.${runStatusKey(status)}`)
    const ms = exec?.startedAt && exec.finishedAt
      ? new Date(exec.finishedAt).getTime() - new Date(exec.startedAt).getTime()
      : 0
    const tip = ms > 0 ? `${name} · ${statusText} · ${formatDuration(ms)}` : `${name} · ${statusText}`
    return { key: n.id, nodeId: n.id, name, status, tip }
  })
})
/** 有一行节点名可显示（有快照图、且不是按状态桶的兜底）。 */
const showNames = computed(() => (props.run.graph?.nodes ?? []).length > 0)

const isWaiting = computed(() => props.run.status === 'paused' || (props.run.pausedCount ?? 0) > 0)

/**
 * 「总耗时」：服务端给的累计非等待毫秒数（不含停在提问 / 确认上的等待）。
 * 运行中每秒把「上次拉取到现在」的增量折进去（不额外发请求）；收到新详情后
 * 以服务端值为准重新起算。暂停 / 已结束不涨。
 */
const elapsedTick = ref(Date.now())
const elapsedBaseAt = ref(Date.now())
let elapsedTimer: ReturnType<typeof setInterval> | null = null
watch(
  () => props.run,
  () => {
    elapsedBaseAt.value = Date.now()
  },
)
watch(
  () => props.run.status === 'running' && !isWaiting.value,
  (live) => {
    if (elapsedTimer) {
      clearInterval(elapsedTimer)
      elapsedTimer = null
    }
    if (!live) return
    elapsedTick.value = Date.now()
    elapsedTimer = setInterval(() => {
      elapsedTick.value = Date.now()
    }, 1000)
  },
  { immediate: true },
)
const elapsedLabel = computed(() => {
  const base = props.run.elapsedMs ?? 0
  // 暂停 / 部分暂停（有节点停住等你处理）时服务端不计时，这里也不加增量。
  const live = props.run.status === 'running' && !isWaiting.value
    ? Math.max(0, elapsedTick.value - elapsedBaseAt.value)
    : 0
  const ms = base + live
  return ms > 0 ? formatDuration(ms) : ''
})

/** 「已暂停 · 等你处理：X：原因」那一串。 */
function pausedNodeList(r: WorkflowRun): string {
  return waitingNodes(r)
    .map((n) => {
      const name = n.nodeName || n.nodeId
      const reason = pauseReasonText(n.error, t).text
      return reason ? t('workflow.run.pausedNodeEntry', { node: name, reason }) : name
    })
    .join(t('workflow.run.pausedNodeReasonSep'))
}

/** 概览视图的提示：卡在哪一步、要怎么办。
 *
 * 有节点停住等你处理 → 列节点名 + 原因；否则用运行级原因 `run.error`
 * （运行超时 / 循环超限 / 调度停滞 / 定时运行等待超时）——这些暂停没有
 * paused 节点，原因只在这一列里。 */
const overviewHint = computed(() => {
  const r = props.run
  if (r.status === 'paused') {
    if (waitingNodes(r).length > 0) return t('workflow.run.pausedNodesOverview', { list: pausedNodeList(r) })
    if (r.waitReason === 'restart') return t('workflow.run.restartHint')
    const reason = pauseReasonText(r.error, t).text
    if (reason) return reason
    return t('workflow.run.pausedHint')
  }
  if (r.status === 'cancelled') {
    return pauseReasonText(r.error, t).text || t('workflow.run.cancelledHint')
  }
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

/** 这一格有没有可进入的会话（有执行记录且带节点会话 id）。 */
function clickable(e: ChainEntry): boolean {
  return !!e.execId && !!e.sessionId
}

function onChipClick(e: ChainEntry) {
  if (!clickable(e)) return
  emit('open-node', { nodeId: e.nodeId, name: e.name, execId: e.execId })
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
  const chip = stepper.querySelector('[data-current="true"]') as HTMLElement | null
  if (!chip || typeof chip.scrollIntoView !== 'function') return
  chip.scrollIntoView({
    block: 'nearest',
    inline: 'center',
    behavior: prefersReducedMotion() ? 'auto' : 'smooth',
  })
}

watch(
  () => [chain.value.entries, viewedNode.value.nodeId],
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
  if (elapsedTimer) {
    clearInterval(elapsedTimer)
    elapsedTimer = null
  }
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

/* ══ 概览头部：状态行 + 分段进度条 + 流程快照 ══ */
.wf-ov-head {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
}
.wf-ov-line {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}
.wf-ov-line .wf-run-status-text {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}
.wf-ov-line .wf-run-meta {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}
.wf-ov-line .wf-stage-snapshot {
  margin-left: auto;
}
.wf-ov-progress-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}
.wf-ov-bar {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.wf-ov-progress {
  display: flex;
  align-items: center;
  min-width: 0;
}
/* 每个节点一段、等宽；段间一道断点（白缝）。 */
.wf-ov-seg {
  flex: 1 1 0;
  min-width: 0;
  height: calc(4 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
}
.wf-ov-seg.is-succeeded {
  background: var(--color-success, #2f9e44);
}
.wf-ov-seg.is-skipped {
  background: var(--border-strong, #999);
}
.wf-ov-seg.is-paused {
  background: var(--color-warning, #e08a00);
}
.wf-ov-seg.is-running {
  background: color-mix(in srgb, var(--color-warning, #e08a00) 70%, transparent);
  animation: wf-ov-pulse 1.4s ease-in-out infinite;
}
.wf-ov-seg.is-cancelled {
  background: var(--text-muted, #999);
}
.wf-ov-seg.is-pending {
  background: var(--bg-tertiary);
}
.wf-ov-tick {
  flex: none;
  width: calc(2 * var(--dp));
  height: calc(10 * var(--dp));
  border-radius: calc(1 * var(--dp));
  background: var(--bg-primary);
  margin: 0 calc(1 * var(--dp));
}
@keyframes wf-ov-pulse {
  50% {
    opacity: 0.35;
  }
}
.wf-ov-names {
  display: flex;
  align-items: flex-start;
  min-width: 0;
}
.wf-ov-name {
  flex: 1 1 0;
  min-width: 0;
  text-align: center;
  font-size: var(--font-size-2xs, 10px);
  line-height: 1.2;
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wf-ov-name.is-succeeded {
  color: var(--text-primary);
}
.wf-ov-name.is-running,
.wf-ov-name.is-paused {
  color: var(--color-warning, #e08a00);
  font-weight: var(--font-weight-medium);
}
.wf-ov-name.is-skipped {
  text-decoration: line-through;
}
.wf-ov-count {
  flex: none;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

/* ── 桌面：返回 + 节点轴 + 命令组 ── */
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
  /* 左右留 2dp：第一格 / 最后一格的强调色外圈（outline 1.5px）在
     overflow-x: auto 的容器里会被裁掉一侧，留一点余量才画得圆。 */
  padding: 0 calc(2 * var(--dp));
  box-sizing: border-box;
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
  flex: none;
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
   一眼扫过去和「已完成」分不出来。与画布节点同口径，不 opt-out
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

/* 轴上的连线：走过的实线（14dp × 1px，与旧列间连线同款）。 */
.wf-chain-line {
  flex: none;
  width: calc(14 * var(--dp));
  height: 1px;
  margin-right: 2px;
  background: var(--border-strong, #999);
}

/* 未知下游：一段往右渐隐的虚线 + 末尾两个淡字「待定」（同格子高 22dp）。 */
.wf-chain-dash {
  flex: none;
  width: calc(34 * var(--dp));
  height: 1px;
  margin-right: var(--space-2);
  background: repeating-linear-gradient(to right, var(--border-strong, #999) 0 4px, transparent 4px 8px);
  -webkit-mask-image: linear-gradient(to right, #000 0%, transparent 100%);
  mask-image: linear-gradient(to right, #000 0%, transparent 100%);
}
.wf-chain-unknown {
  flex: none;
  display: inline-flex;
  align-items: center;
  height: calc(22 * var(--dp));
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  white-space: nowrap;
  opacity: 0.85;
}

/* 折叠胶囊：「… 还有 N 个」/「收起」，本身就是按钮。 */
.wf-chain-fold {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: calc(22 * var(--dp));
  padding: 0 var(--space-4);
  border: none;
  border-radius: var(--radius-full);
  background: var(--bg-secondary);
  color: var(--text-muted);
  font: inherit;
  font-size: var(--font-size-sm);
  white-space: nowrap;
  cursor: pointer;
}
.wf-chain-fold:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
}

/* 回边（循环）：一行很小的字挂在轴尾。 */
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

/* ── 流程快照（胶囊）：跟状态行同一行，靠右；形状照窄栏那颗胶囊（28dp 高、radius-full）。 ── */
.wf-stage-snapshot {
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
.wf-stage-snapshot:hover {
  color: var(--text-primary);
  border-color: var(--text-muted);
}

/* ── 命令组（节点视图的本步动作）：靠右 ── */
.wf-stage-commands {
  flex: none;
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}

.wf-run-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
  flex: none;
}

.wf-ov-head[data-tone='running'] .wf-run-dot,
.wf-ov-head[data-tone='waiting'] .wf-run-dot {
  background: var(--color-warning, #e08a00);
}

.wf-ov-head[data-tone='waiting'] .wf-run-dot.pulse {
  animation: wf-pulse 1.2s ease-in-out infinite;
}

.wf-ov-head[data-tone='ok'] .wf-run-dot {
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

.wf-ov-head[data-tone='running'] .wf-run-status-text,
.wf-ov-head[data-tone='waiting'] .wf-run-status-text {
  color: var(--color-warning, #e08a00);
}

.wf-ov-head[data-tone='ok'] .wf-run-status-text {
  color: var(--color-success, #2f9e44);
}

.wf-run-meta {
  white-space: nowrap;
}

/* ── 窄栏那一行里的状态圆点：状态直接长在胶囊按钮上，下面不再单起一行 ── */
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
   @media，分屏时窗格宽度和窗口宽度是解耦的。 */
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
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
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

/* 模式 chip 跟左边那行胶囊等高，别一高一矮。 */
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
.wf-stage-msub {
  flex: 1;
  min-width: 0;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 当前节点名跟着状态上色（与宽屏格子同口径）：正在跑 / 等你回答是橙色，
   已完成是正常字色，还没轮到才淡。 */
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
  align-items: center;
}
</style>
