<template>
  <div class="wf-structure-wrap">
    <div ref="rootRef" class="wf-structure" @scroll.passive="onScroll">
      <div v-if="run.error" class="wf-structure-error">
        <span class="wf-structure-error-mark" aria-hidden="true">✕</span>
        <span>{{ run.error }}</span>
      </div>

      <!-- 查看快照：看这次运行冻结的整张图（只读画布页）。看的是内容，跟时间轴
           同一个语境，所以放在时间轴顶部这一行，不占底部命令栏。 -->
      <div v-if="run.graph" class="wf-structure-tools">
        <button
          type="button"
          class="wf-structure-tool-btn"
          data-action="workflow-view-snapshot"
          @click="emit('open-snapshot', { runId: run.id, workflowId: run.workflowId })"
        >
          <Eye :size="12" />
          {{ t('workflow.run.viewSnapshot') }}
        </button>
      </div>

      <div class="wf-structure-list">
        <!-- 用户输入：用户这次运行时自己输入的那段话，单独一张卡片排在时间轴最前面。
             样式与节点卡片区分（强调色淡底 + 强调色边框 + 图标标签），但同样落在轴上。 -->
        <div v-if="hasInput" class="wf-timeline-item wf-input-item" data-role="workflow-input-card">
          <div class="wf-timeline-row">
            <div class="wf-timeline-axis" aria-hidden="true">
              <span class="wf-timeline-line is-empty"></span>
              <span class="wf-timeline-dot is-input"></span>
              <span class="wf-timeline-line"></span>
            </div>
            <div class="wf-input-card">
              <div class="wf-input-card-head">
                <MessageSquareText :size="12" class="wf-input-card-icon" />
                <span class="wf-input-card-label">{{ t('workflow.run.userInput') }}</span>
              </div>
              <div class="wf-input-card-body" :class="{ 'is-collapsed': isInputCollapsed }">{{ run.input }}</div>
              <button
                v-if="isLongOutput(run.input)"
                type="button"
                class="wf-fold-bar"
                data-action="workflow-toggle-input"
                :aria-expanded="inputExpanded"
                @click="inputExpanded = !inputExpanded"
              >
                <span>{{ inputExpanded ? t('workflow.run.collapseOutput') : t('workflow.run.expandOutput') }}</span>
                <ChevronUp v-if="inputExpanded" :size="12" class="wf-fold-chevron" />
                <ChevronDown v-else :size="12" class="wf-fold-chevron" />
              </button>
            </div>
          </div>
        </div>
        <!-- 用户输入卡片和第一步之间留出跟节点卡片之间一样的空隙，轴上的竖线从这段空隙
             贯穿过去（没有圆环和链路标签，只是把两张卡片拉开、轴不断）。 -->
        <div v-if="hasInput && rows.length" class="wf-timeline-gap wf-input-gap" aria-hidden="true">
          <div class="wf-timeline-gap-axis">
            <span class="wf-timeline-gap-line"></span>
          </div>
        </div>
        <!-- **一条直线的时间轴：只按真实执行发生的先后排**（服务端按 started_at 排好序，
             这里再用 orderExecutions 兜一次底）。环路里同一个节点跑几遍就列几行，
             顺序就是当时发生的顺序，不按图的结构折回去。
             左边一条轴、圆点对着卡片垂直中央；两张卡片之间横着一条链路标签，说清这一步
             是怎么走过来的（成功 / 失败 / 打回 / 循环），轴的那一段跟标签同色。
             展开 / 收起只看卡片底部那条「展开 / 收起」；进该次执行的会话走右上角那个图标按钮。 -->
        <div
          v-for="row in rows"
          :key="row.key"
          class="wf-timeline-item"
          :data-node-id="row.nodeId"
          :data-exec-id="row.execId"
        >
          <!-- 两张卡片之间的「流转节点」：轴上一颗小圆环（颜色 = 这条链路的结果）+ 右边链路标签。
               竖线从这一行贯穿过去（圆环压在线上），跟上下卡片的轴接成一整条，不留断口。 -->
          <div v-if="row.link" class="wf-timeline-gap" :data-kind="row.link.kind" :data-tone="row.link.tone">
            <div class="wf-timeline-gap-axis" aria-hidden="true">
              <span class="wf-timeline-gap-line" :data-tone="row.link.tone"></span>
              <span class="wf-timeline-gap-dot" :data-tone="row.link.tone"></span>
            </div>
            <div class="wf-timeline-link" :data-kind="row.link.kind" :data-tone="row.link.tone">
              <span class="wf-timeline-link-tag">{{ linkText(row.link) }}</span>
            </div>
          </div>
          <div class="wf-timeline-row">
            <!-- 左边的轴：圆点对着卡片垂直中央，上半段是来路、下半段是去路。 -->
            <div class="wf-timeline-axis" aria-hidden="true">
              <span v-if="row.link" class="wf-timeline-line" :data-tone="row.link.tone"></span>
              <span v-else-if="hasInput" class="wf-timeline-line"></span>
              <span v-else class="wf-timeline-line is-empty"></span>
              <span class="wf-timeline-dot" :data-tone="runStatusTone(row.status)"></span>
              <span v-if="row.nextTone" class="wf-timeline-line" :data-tone="row.nextTone"></span>
              <span v-else class="wf-timeline-line is-empty"></span>
            </div>
            <div
              class="wf-structure-row"
              :class="{ 'wf-running-surface': row.status === 'running', 'wf-waiting-surface': isWaiting(row.status) }"
              :data-status="row.status"
              :data-node-id="row.nodeId"
              :data-exec-id="row.execId"
            >
              <i v-if="row.status === 'running'" class="wf-running-sheen" aria-hidden="true"></i>
              <!-- 第一行：状态点 + 名字 + 状态 + 操作（操作不让出整列宽度）
                   正文在下面占满整张卡片的宽度。 -->
              <div class="wf-structure-row-head">
                <span class="wf-status-dot" :data-tone="runStatusTone(row.status)"></span>
                <span class="wf-structure-row-name">{{ row.name }}</span>
                <span v-if="row.showRound" class="wf-structure-round">{{ t('workflow.run.round', { n: row.iteration + 1 }) }}</span>
                <span class="wf-structure-row-status">
                  <CheckCircle2
                    v-if="row.status === 'succeeded'"
                    class="wf-status-icon"
                    :data-tone="runStatusTone(row.status)"
                    :size="12"
                  />
                  <XCircle
                    v-else-if="row.status === 'failed'"
                    class="wf-status-icon"
                    :data-tone="runStatusTone(row.status)"
                    :size="12"
                  />
                  <CircleMinus
                    v-else-if="row.status === 'skipped'"
                    class="wf-status-icon"
                    :data-tone="runStatusTone(row.status)"
                    :size="12"
                  />
                  {{ t(`workflow.status.${runStatusKey(row.status)}`) }}
                </span>
                <div class="wf-structure-row-actions">
                  <button
                    v-if="canRetryHandoff(row)"
                    type="button"
                    class="wf-retry-handoff-btn"
                    data-action="workflow-retry-handoff"
                    :title="t('workflow.run.retryHandoff')"
                    :aria-label="t('workflow.run.retryHandoff')"
                    @click.stop="retryHandoff(row)"
                  >
                    <RefreshCw :size="12" />
                    <span>{{ t('workflow.run.retryHandoff') }}</span>
                  </button>
                  <button
                    v-if="row.sessionId"
                    type="button"
                    class="wf-open-node-btn"
                    data-action="workflow-open-node"
                    :title="t('workflow.run.openNode')"
                    :aria-label="t('workflow.run.openNode')"
                    v-tip
                    @click.stop="openNode(row)"
                  >
                    <ArrowUpRight :size="14" />
                  </button>
                </div>
              </div>
              <div class="wf-structure-row-main">
                <div class="wf-structure-row-meta">
                  <span v-if="row.agentId">{{ row.agentId }}</span>
                  <span v-if="row.durationMs > 0">{{ formatDuration(row.durationMs) }}</span>
                  <span v-if="row.attempt > 0">{{ t('workflow.run.attempt', { n: row.attempt }) }}</span>
                </div>
                <div v-if="row.output" class="wf-structure-row-output">
                  <div class="wf-output-box" :class="{ 'is-collapsed': isCollapsed(row) }">
                    <div class="wf-output-md markdown-body" v-html="outputHtml(row.output)"></div>
                  </div>
                </div>
                <div
                  v-if="row.error"
                  class="wf-structure-row-error"
                  :class="{ 'is-collapsed': isCollapsed(row) }"
                >{{ row.error }}</div>
              </div>
              <button
                v-if="isFoldable(row)"
                type="button"
                class="wf-fold-bar"
                data-action="workflow-toggle-output"
                :aria-expanded="expandedOutputs.has(row.key)"
                @click.stop="toggleOutput(row.key)"
              >
                <span>{{ expandedOutputs.has(row.key) ? t('workflow.run.collapseOutput') : t('workflow.run.expandOutput') }}</span>
                <ChevronUp v-if="expandedOutputs.has(row.key)" :size="12" class="wf-fold-chevron" />
                <ChevronDown v-else :size="12" class="wf-fold-chevron" />
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 滚动快捷跳转：与会话消息列表同一套口径（向上滚出「回到顶部 / 上一步」，
         向下滚出「回到底部 / 下一步」），滚停 3 秒自动收起，选中文字时不出现。 -->
    <div class="wf-scroll-dock">
      <Transition name="wf-scroll-fab">
        <div
          v-if="(scrolledUp || scrolledDown) && !textSelecting"
          ref="scrollFabRef"
          class="wf-scroll-fab-group"
        >
          <div v-if="scrolledUp" class="wf-scroll-fab-dir">
            <button
              type="button"
              class="wf-scroll-fab-round"
              data-action="workflow-scroll-top"
              :title="t('workflow.run.scrollToTop')"
              :aria-label="t('workflow.run.scrollToTop')"
              @click="scrollToTop"
            >
              <ChevronsUp :size="18" />
            </button>
            <button
              type="button"
              class="wf-scroll-fab-round"
              data-action="workflow-scroll-prev"
              :title="t('workflow.run.scrollToPrev')"
              :aria-label="t('workflow.run.scrollToPrev')"
              @click="scrollToPrevStep"
            >
              <ArrowUp :size="18" />
            </button>
          </div>
          <div v-else class="wf-scroll-fab-dir">
            <button
              type="button"
              class="wf-scroll-fab-round"
              data-action="workflow-scroll-bottom"
              :title="t('workflow.run.scrollToBottom')"
              :aria-label="t('workflow.run.scrollToBottom')"
              @click="scrollToBottomSmooth"
            >
              <ChevronsDown :size="18" />
            </button>
            <button
              type="button"
              class="wf-scroll-fab-round"
              data-action="workflow-scroll-next"
              :title="t('workflow.run.scrollToNext')"
              :aria-label="t('workflow.run.scrollToNext')"
              @click="scrollToNextStep"
            >
              <ArrowDown :size="18" />
            </button>
          </div>
        </div>
      </Transition>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 结构视图（辅助）：时间线，每个节点一行。
 *
 * 数据来自 `workflow_runs` 的节点记录，由 useRunPolling 跟着状态事件静默刷新——这里不
 * 参与消息流，只看结构。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import '@/assets/workflow-running.css'
import '@/assets/workflow-status.css'
import {
  ArrowDown,
  ArrowUp,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  ChevronsDown,
  ChevronsUp,
  CircleMinus,
  Eye,
  MessageSquareText,
  RefreshCw,
  XCircle,
} from 'lucide-vue-next'
import { formatDuration } from '@/utils/format'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { useStickToBottom } from '@/composables/useStickToBottom'
import { useTextSelectionActive } from '@/composables/useTextSelection.ts'
import { flashElement } from '@/utils/domFlash'
import { SCROLL_STOP_MS } from '@/utils/scrollState'
import { buildRunTimeline, type TimelineLink } from './runTimeline'
import {
  runStatusKey,
  runStatusTone,
  type NodeStatus,
  type WorkflowRun,
} from './api'

const props = defineProps<{
  run: WorkflowRun
}>()

const emit = defineEmits<{
  /** 进某一次执行的会话（execId 空 = 老数据没有执行记录，退回按节点进）。 */
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
  /** 打开这次运行冻结的工作流快照（只读画布页）。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
  /** 交接卡解析失败后，让引擎复用当前节点会话重新生成交接卡。 */
  'retry-handoff': [payload: { nodeId: string; execId: string }]
}>()

const { t } = useI18n()

interface Row {
  /** 这一行的 key：一次执行一行，用执行记录的 id（没有记录时退回节点 id）。 */
  key: string
  nodeId: string
  /** 这次执行那行 workflow_run_nodes 的 id（进它的会话时带上）。 */
  execId: string
  name: string
  agentId: string
  status: NodeStatus
  iteration: number
  attempt: number
  durationMs: number
  output: string
  error: string
  failureKind: string
  sessionId: string
  /** 这个节点在本运行里跑了不止一次：行上带「第 N 轮」帮人认出是第几次。 */
  showRound: boolean
  /** 上一步走到这一步的链路（第一步为空）。 */
  link: TimelineLink | null
  /** 下一步离开这一步的链路色档（最后一步为空）；轴的下半段用它上色。 */
  nextTone: TimelineLink['tone'] | null
}

/** 每个节点一共跑了几次（决定行上要不要带轮次标记）。 */
const runsPerNode = computed(() => {
  const counts = new Map<string, number>()
  for (const n of props.run.nodes ?? []) {
    counts.set(n.nodeId, (counts.get(n.nodeId) ?? 0) + 1)
  }
  return counts
})

/**
 * **一条直线的时间轴，一次执行一行，按实际发生的先后排。**
 *
 * 环路里同一个节点跑几遍就列几行，顺序就是当时的先后（服务端按 started_at
 * 排好序，这里再用 orderExecutions 兜一次底），不按节点分组、不按图的结构
 * 折回去。每行还带「上一步 → 这一步」的链路（成功 / 失败 / 打回 / 循环），
 * 在左侧时间轴上显示出来。
 *
 * 还没开始过的节点（图里有、一条记录都没有）不在这里列——详情列表只列实际
 * 发生过的执行；没跑到的节点在只读快照页的整张图里能看到。
 */
const rows = computed<Row[]>(() => {
  const graphNodes = props.run.graph?.nodes ?? []
  const graphName = new Map(graphNodes.map((gn) => [gn.id, gn.name || gn.id]))
  const graphAgent = new Map(graphNodes.map((gn) => [gn.id, gn.agentId || '']))

  return buildRunTimeline(props.run).map(({ exec: n, link }, i, all) => ({
    key: n.id || `${n.nodeId}-${n.iteration}-${n.execSeq}`,
    nodeId: n.nodeId,
    execId: n.id || '',
    name: n.nodeName || graphName.get(n.nodeId) || n.nodeId,
    agentId: n.agentId || graphAgent.get(n.nodeId) || '',
    status: n.status,
    iteration: n.iteration,
    attempt: n.attempt,
    durationMs: n.startedAt && n.finishedAt ? new Date(n.finishedAt).getTime() - new Date(n.startedAt).getTime() : 0,
    output: n.output || '',
    error: n.error || '',
    failureKind: n.failureKind || '',
    sessionId: n.sessionId || '',
    showRound: (runsPerNode.value.get(n.nodeId) ?? 0) > 1 && n.iteration > 0,
    link,
    nextTone: all[i + 1]?.link?.tone ?? null,
  }))
})

/**
 * 运行中跟着往下滚：新的一步出现、当前步骤状态变了、正在输出的内容变长，
 * 都算「有新内容」。只有读者本来就停在底部时才跟；往上翻看旧内容时不打扰，
 * 滚回底部自动恢复（机制与转写页、直播聊天同一套）。
 */
const rootRef = ref<HTMLElement | null>(null)
const { onScroll: onStickScroll } = useStickToBottom(rootRef, () => {
  const last = rows.value[rows.value.length - 1]
  return `${rows.value.length}:${last?.key ?? ''}:${last?.status ?? ''}:${last?.output.length ?? 0}`
})

// ── 滚动快捷跳转（与会话消息列表同一套口径）──
// 向上滚出「回到顶部 / 上一步」，向下滚出「回到底部 / 下一步」；离边不足
// SCROLL_FAB_TRIGGER 不出、滚停 3 秒自动收起、选中文字时不出现、点别处收起。
// 「上一步 / 下一步」按时间轴上的卡片定位（一次执行一行），跳过去闪一下主题色。
const SCROLL_FAB_TRIGGER = 200
const SCROLL_FAB_NEAR_TOP = 100
const SCROLL_FAB_DELTA = 10
const SCROLL_FAB_HIDE_DELAY = 3000
const PROGRAMMATIC_MAX_MS = 1500

const scrolledUp = ref(false)
const scrolledDown = ref(false)
const scrollFabRef = ref<HTMLElement | null>(null)
const { active: textSelecting } = useTextSelectionActive()

let scrollUpTimer: ReturnType<typeof setTimeout> | null = null
let scrollDownTimer: ReturnType<typeof setTimeout> | null = null
let scrollStopTimer: ReturnType<typeof setTimeout> | null = null
let programmaticFallbackTimer: ReturnType<typeof setTimeout> | null = null
let pendingFlashTimer: ReturnType<typeof setTimeout> | null = null
let lastScrollTop = 0
let programmaticScrolling = false
let pendingFlashEl: HTMLElement | null = null
let sawScrollWhilePending = false

function hideScrollFab() {
  scrolledUp.value = false
  scrolledDown.value = false
  if (scrollUpTimer) clearTimeout(scrollUpTimer)
  if (scrollDownTimer) clearTimeout(scrollDownTimer)
  scrollUpTimer = null
  scrollDownTimer = null
}

/** 程序滚动期间压住方向判断；没有滚动事件（目标已可见）时由兜底定时器放开。 */
function setProgrammatic(val: boolean) {
  programmaticScrolling = val
  if (programmaticFallbackTimer) clearTimeout(programmaticFallbackTimer)
  programmaticFallbackTimer = null
  if (val) {
    programmaticFallbackTimer = setTimeout(() => {
      programmaticScrolling = false
      programmaticFallbackTimer = null
    }, PROGRAMMATIC_MAX_MS)
  }
}

/** 跳转高亮：等滚动停下来再闪，否则动画在还在移动时就播完了。 */
function flushPendingFlash() {
  if (pendingFlashTimer) clearTimeout(pendingFlashTimer)
  pendingFlashTimer = null
  const el = pendingFlashEl
  pendingFlashEl = null
  if (el && el.isConnected) flashElement(el, { className: 'line-flash' })
}

function queueFlash(el: HTMLElement) {
  if (pendingFlashTimer) clearTimeout(pendingFlashTimer)
  pendingFlashEl = el
  sawScrollWhilePending = false
  pendingFlashTimer = setTimeout(() => {
    if (!sawScrollWhilePending) flushPendingFlash()
  }, SCROLL_STOP_MS + 50)
}

function onScrollStopped() {
  flushPendingFlash()
  if (programmaticScrolling) setProgrammatic(false)
}

function onFabScroll() {
  const el = rootRef.value
  if (!el) return
  if (pendingFlashEl) sawScrollWhilePending = true

  if (scrollStopTimer) clearTimeout(scrollStopTimer)
  scrollStopTimer = setTimeout(onScrollStopped, SCROLL_STOP_MS)

  const prevScrollTop = lastScrollTop
  lastScrollTop = el.scrollTop
  const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight
  const nearBottom = distFromBottom <= SCROLL_FAB_TRIGGER
  const nearTop = el.scrollTop < SCROLL_FAB_NEAR_TOP

  if (programmaticScrolling) {
    if ((nearTop && scrolledUp.value) || nearBottom) hideScrollFab()
    return
  }

  if (nearTop && scrolledUp.value) {
    scrolledUp.value = false
    if (scrollUpTimer) clearTimeout(scrollUpTimer)
  }
  if (nearBottom) hideScrollFab()

  const delta = el.scrollTop - prevScrollTop
  if (Math.abs(delta) < SCROLL_FAB_DELTA) return

  const shouldShowUp = delta < 0 && !nearTop && distFromBottom > SCROLL_FAB_TRIGGER
  const shouldShowDown = delta > 0 && !nearBottom && distFromBottom > SCROLL_FAB_TRIGGER
  if (shouldShowUp) {
    scrolledDown.value = false
    if (scrollDownTimer) clearTimeout(scrollDownTimer)
    scrolledUp.value = true
    if (scrollUpTimer) clearTimeout(scrollUpTimer)
    scrollUpTimer = setTimeout(() => { scrolledUp.value = false }, SCROLL_FAB_HIDE_DELAY)
  } else if (shouldShowDown) {
    scrolledUp.value = false
    if (scrollUpTimer) clearTimeout(scrollUpTimer)
    scrolledDown.value = true
    if (scrollDownTimer) clearTimeout(scrollDownTimer)
    scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_FAB_HIDE_DELAY)
  }
}

function onScroll() {
  onStickScroll()
  onFabScroll()
}

function onDocumentClick(e: MouseEvent) {
  const fab = scrollFabRef.value
  if (!fab) return
  if (!fab.contains(e.target as Node)) hideScrollFab()
}

function scrollToTop() {
  const el = rootRef.value
  if (!el) return
  if (scrollUpTimer) clearTimeout(scrollUpTimer)
  scrollUpTimer = setTimeout(() => { scrolledUp.value = false }, SCROLL_FAB_HIDE_DELAY)
  setProgrammatic(true)
  el.scrollTo({ top: 0, behavior: 'smooth' })
}

function scrollToBottomSmooth() {
  const el = rootRef.value
  if (!el) return
  if (scrollDownTimer) clearTimeout(scrollDownTimer)
  scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_FAB_HIDE_DELAY)
  setProgrammatic(true)
  el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
}

function scrollToStep(item: HTMLElement) {
  setProgrammatic(true)
  // 闪的是卡片本身（节点卡片 .wf-structure-row / 最上面的用户输入卡片
  // .wf-input-card），不是整条时间轴行——行还包着左边的轴、圆点和上下留白，
  // 闪整行会把卡片背景下面那一整条也一起闪了。
  const card = item.querySelector<HTMLElement>('.wf-structure-row, .wf-input-card') ?? item
  queueFlash(card)
  item.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

/** 上一张执行卡片：底边在视口顶之上最近的那张；没有就回顶部。 */
function scrollToPrevStep() {
  const el = rootRef.value
  if (!el) return
  if (scrollUpTimer) clearTimeout(scrollUpTimer)
  scrollUpTimer = setTimeout(() => { scrolledUp.value = false }, SCROLL_FAB_HIDE_DELAY)
  const items = el.querySelectorAll<HTMLElement>('.wf-timeline-item')
  const containerRect = el.getBoundingClientRect()
  for (let i = items.length - 1; i >= 0; i--) {
    if (items[i].getBoundingClientRect().bottom < containerRect.top + 8) {
      scrollToStep(items[i])
      return
    }
  }
  el.scrollTo({ top: 0, behavior: 'smooth' })
}

/** 下一张执行卡片：顶边在视口底之下最近的那张；没有就回底部。 */
function scrollToNextStep() {
  const el = rootRef.value
  if (!el) return
  if (scrollDownTimer) clearTimeout(scrollDownTimer)
  scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_FAB_HIDE_DELAY)
  const items = el.querySelectorAll<HTMLElement>('.wf-timeline-item')
  const containerRect = el.getBoundingClientRect()
  for (let i = 0; i < items.length; i++) {
    if (items[i].getBoundingClientRect().top > containerRect.bottom - 8) {
      scrollToStep(items[i])
      return
    }
  }
  setProgrammatic(false)
  scrollToBottomSmooth()
}

onMounted(() => {
  lastScrollTop = rootRef.value?.scrollTop ?? 0
  document.addEventListener('click', onDocumentClick, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('click', onDocumentClick, true)
  hideScrollFab()
  if (scrollStopTimer) clearTimeout(scrollStopTimer)
  if (programmaticFallbackTimer) clearTimeout(programmaticFallbackTimer)
  if (pendingFlashTimer) clearTimeout(pendingFlashTimer)
})

/** 用户这次运行自己输入的提示词（初始提示词卡片）。空串就不画那张卡。 */
const hasInput = computed(() => (props.run.input ?? '').trim() !== '')
const inputExpanded = ref(false)
const isInputCollapsed = computed(() => isLongOutput(props.run.input ?? '') && !inputExpanded.value)

/** 节点之间那条链路的文字：边上写了名字就用名字，否则按流转类型说白话。 */
function linkText(link: TimelineLink): string {
  if (link.label) return link.label
  if (link.kind === 'reject') return t('workflow.run.linkReject')
  if (link.kind === 'loop') return t('workflow.run.linkLoop')
  if (link.kind === 'rerun') return t('workflow.run.linkRerun', { name: link.nodeName || '' })
  if (link.kind === 'next') {
    return link.tone === 'bad'
      ? t('workflow.run.linkAfterFail')
      : t('workflow.run.linkNext')
  }
  return link.tone === 'bad'
    ? t('workflow.run.linkFail')
    : t('workflow.run.linkOk')
}

/** 这一步是不是「交接卡解析失败」、且整条运行正停在这个失败上：可重新生成交接卡。 */
function isLatestRowOfNode(row: Row): boolean {
  const same = rows.value.filter((r) => r.nodeId === row.nodeId)
  return same.length === 0 || same[same.length - 1].key === row.key
}

function canRetryHandoff(row: Row): boolean {
  return (
    row.status === 'failed' &&
    row.failureKind === 'handoff_parse' &&
    props.run.status === 'failed' &&
    !props.run.unattended &&
    isLatestRowOfNode(row)
  )
}

/** 重新生成交接卡（交给父组件调接口并刷新运行详情）。 */
function retryHandoff(row: Row) {
  emit('retry-handoff', { nodeId: row.nodeId, execId: row.execId })
}

/** 进入某一次执行的会话（带上 execId，节点视图只显示这一次的对话与产出）。 */
function openNode(n: { nodeId: string; name: string; sessionId?: string; execId?: string }) {
  if (n.sessionId === '') return
  emit('open-node', { nodeId: n.nodeId, name: n.name, execId: n.execId || '' })
}

/** 「等你回答」：整张卡片缓慢呼吸闪烁（.wf-waiting-surface）。 */
function isWaiting(status: NodeStatus): boolean {
  return status === 'waiting_input'
}

// ── 节点产出：Markdown 渲染 + 长文折叠 ──
//
// 预览复用聊天/任务页那套渲染（renderMarkdownHtml），但跳过聊天增强
// （文件路径 chip、媒体块）——这里只是结构视图里的摘要卡片，不需要验证
// 路径、也不需要嵌播放器。渲染结果按原文缓存：运行中状态一变就重渲染一次，
// run 对象整个换新，不缓存就会反复重跑 marked。
const RENDER_CACHE_LIMIT = 50
const outputHtmlCache = new Map<string, string>()

function outputHtml(text: string): string {
  const hit = outputHtmlCache.get(text)
  if (hit !== undefined) return hit
  const html = renderMarkdownHtml(text, { skipEnhancements: true })
  if (outputHtmlCache.size >= RENDER_CACHE_LIMIT) {
    const oldest = outputHtmlCache.keys().next().value
    if (oldest !== undefined) outputHtmlCache.delete(oldest)
  }
  outputHtmlCache.set(text, html)
  return html
}

/** 短输出（一两条结果）不折叠；超过几行或较长才给「展开」。 */
function isLongOutput(text: string): boolean {
  return text.length > 240 || text.split('\n').length > 4
}

const expandedOutputs = ref(new Set<string>())

/** 这一行有没有可折叠的长正文（输出或错误）。短内容不显示底部折叠条。 */
function isFoldable(row: Row): boolean {
  // 交接卡解析失败时原始回复里可能带一大段 cb-card 源码：默认折叠，点开再看。
  if (row.failureKind === 'handoff_parse') return true
  return isLongOutput(row.output) || isLongOutput(row.error)
}

/** 展开状态按**这一次执行**记（同节点跑多遍是多个独立折叠项）。 */
function isCollapsed(row: Row): boolean {
  return isFoldable(row) && !expandedOutputs.value.has(row.key)
}

function toggleOutput(key: string) {
  const next = new Set(expandedOutputs.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedOutputs.value = next
}
</script>

<style scoped>
.wf-structure-wrap {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
}

.wf-structure {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

/* 滚动快捷跳转：浮在时间轴底部居中，样式与会话消息列表那套一致。 */
.wf-scroll-dock {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 3;
  display: flex;
  justify-content: center;
  padding: var(--space-3) 0;
  pointer-events: none;
}

.wf-scroll-fab-group {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  pointer-events: none;
}

.wf-scroll-fab-dir {
  display: flex;
  align-items: center;
  gap: var(--space-6);
}

.wf-scroll-fab-round {
  pointer-events: auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
  background: var(--bg-primary);
  color: var(--text-secondary);
  border: 1px solid var(--border-color, rgba(128, 128, 128, 0.35));
  border-radius: 50%;
  cursor: pointer;
  box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.18);
  opacity: 1;
  transition: background var(--duration-base), color var(--duration-base), transform var(--duration-base), border-color var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}

.wf-scroll-fab-round:focus-visible {
  background: var(--bg-tertiary);
}

.wf-scroll-fab-round:active {
  transform: scale(0.93);
}

@media (hover: hover) {
  .wf-scroll-fab-round:hover {
    background: var(--bg-tertiary);
    color: var(--accent-color);
    border-color: var(--accent-color);
  }
}

.wf-scroll-fab-enter-active {
  transition: opacity 0.25s ease-out, transform 0.25s cubic-bezier(0.34, 1.56, 0.64, 1);
}
.wf-scroll-fab-leave-active {
  transition: opacity var(--duration-slow) ease-in, transform var(--duration-slow) ease-in;
}
.wf-scroll-fab-enter-from {
  opacity: 0;
  transform: translateY(calc(16 * var(--dp))) scale(0.9);
}
.wf-scroll-fab-leave-to {
  opacity: 0;
  transform: translateY(calc(10 * var(--dp))) scale(0.9);
}

/* 时间轴顶部一行工具行：查看快照。轻量小按钮，不抢时间轴的视觉。 */
.wf-structure-tools {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-structure-tool-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: calc(24 * var(--dp));
  padding: 0 var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: 999px;
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  cursor: pointer;
  flex: none;
}

.wf-structure-tool-btn:hover {
  color: var(--text-primary);
  border-color: var(--text-muted);
}

.wf-retry-handoff-btn {
  height: calc(28 * var(--dp));
  padding: 0 10px;
  border: 1px solid var(--border-color);
  border-radius: 999px;
  background: var(--bg-primary);
  color: var(--accent-color);
  font-size: var(--font-size-xs);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
  transition: background var(--duration-base), border-color var(--duration-base);
}

@media (hover: hover) {
  .wf-retry-handoff-btn:hover {
    border-color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 12%, var(--bg-primary));
  }
}

.wf-retry-handoff-btn:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.wf-open-node-btn {
  /* 节点卡片右上角的「进入会话」：圆形图标按钮，28dp、带边框和底色、图标居中，
     文字只在悬停提示（v-tip）与 aria-label 里。 */
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--accent-color);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
  transition: background var(--duration-base), border-color var(--duration-base);
}

@media (hover: hover) {
  .wf-open-node-btn:hover {
    border-color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 12%, var(--bg-primary));
  }
}

.wf-open-node-btn:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.wf-status-dot {
  flex: none;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
}

.wf-status-dot[data-tone='running'],
.wf-status-dot[data-tone='waiting'] {
  background: var(--color-warning, #e08a00);
}

.wf-status-dot[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-status-dot[data-tone='bad'] {
  background: var(--color-danger, #d33);
}

.wf-status-dot[data-tone='muted'] {
  background: var(--border-strong, #999);
}

.wf-structure-error {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  padding: var(--space-2) var(--space-3);
}

/* 顶部错误横幅的淡红底 + 淡红描边与失败卡片同一配方，声明在全局
   workflow-status.css 里（.wf-structure-error.wf-structure-error 压过 scoped 基规则）。 */

/* 顶部错误横幅：红色只留在这个小 ✕ 上，正文用普通文字色。 */
.wf-structure-error-mark {
  flex: none;
  color: var(--color-danger, #d33);
  font-weight: var(--font-weight-bold);
}

/* 用户输入卡片：用户自己输入的那段话，排在时间轴最前面。
   样式与节点卡片区分开——强调色淡底 + 强调色边框，左边轴上的圆点也用强调色。 */
.wf-input-card {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--accent-color) 55%, var(--border-color));
  background: color-mix(in srgb, var(--accent-color) 8%, var(--bg-secondary));
}

.wf-input-card-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--accent-color);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
}

.wf-input-card-icon {
  flex: none;
}

.wf-input-card-body {
  font-size: var(--font-size-xs);
  color: var(--text-primary);
  line-height: 1.45;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.wf-input-card-body.is-collapsed {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
  overflow: hidden;
}

.wf-timeline-dot.is-input {
  background: var(--accent-color);
}

.wf-structure-list {
  display: flex;
  flex-direction: column;
  gap: 0;
  margin-top: var(--space-3);
}

/* 时间轴的一条 = 「两张卡片之间的链路行」+「节点卡片行」。
   条目本身不分 gap，靠链路行自己的上下留白撑开距离。 */
.wf-timeline-item {
  display: flex;
  flex-direction: column;
  gap: 0;
}

/* 两张卡片之间的「流转节点」：轴上一颗小圆环（颜色 = 这条链路的结果）+ 右边链路标签。
   上下留白比卡片内部大一档，让过渡描述不贴着卡片；轴那一列绝对定位撑满整行（含留白），
   竖线从这里贯穿过去，圆环压在线上，整条轴连成一根、不留断口。 */
.wf-timeline-gap {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-5) 0 var(--space-5) calc(14 * var(--dp) + var(--space-3));
}

.wf-timeline-gap-axis {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  width: calc(14 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
}

/* 贯穿这一行的竖线：不留圆角、顶到行上下边缘，跟相邻两段的轴严丝合缝。 */
.wf-timeline-gap-line {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 50%;
  transform: translateX(-50%);
  width: calc(2 * var(--dp));
  background: var(--border-strong, #999);
}

.wf-timeline-gap-line[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-timeline-gap-line[data-tone='bad'] {
  background: var(--color-danger, #d33);
}

.wf-timeline-gap-line[data-tone='warning'] {
  background: var(--color-warning, #e08a00);
}

/* 从节点重跑：强调色（蓝），跟「通过 / 失败 / 循环」区分开。 */
.wf-timeline-gap-line[data-tone='accent'] {
  background: var(--accent-color, #2563eb);
}

/* 流转节点本身：一颗空心小圆环（节点卡片是实心大圆点，两者一眼分得开）。
   底色盖住穿过来的竖线，看起来就是线从圆环上下两端接上。 */
.wf-timeline-gap-dot {
  position: relative;
  z-index: 1;
  flex: none;
  width: calc(9 * var(--dp));
  height: calc(9 * var(--dp));
  box-sizing: border-box;
  border-radius: 50%;
  border: calc(2 * var(--dp)) solid var(--border-strong, #999);
  background: var(--bg-primary);
}

.wf-timeline-gap-dot[data-tone='ok'] {
  border-color: var(--color-success, #2f9e44);
}

.wf-timeline-gap-dot[data-tone='bad'] {
  border-color: var(--color-danger, #d33);
}

.wf-timeline-gap-dot[data-tone='accent'] {
  border-color: var(--accent-color, #2563eb);
}

.wf-timeline-gap-dot[data-tone='warning'] {
  border-color: var(--color-warning, #e08a00);
}

/* 节点卡片行：圆点对着卡片垂直中央，所以轴上下两段各占一半高度。 */
.wf-timeline-row {
  display: flex;
  align-items: stretch;
  gap: var(--space-3);
}

.wf-timeline-axis {
  flex: none;
  width: calc(14 * var(--dp));
  display: flex;
  flex-direction: column;
  align-items: center;
}

/* 圆点上面那一段（来路）/ 下面那一段（去路）：都吃 flex:1，圆点自然落在卡片中线上。
   不留圆角，两段与相邻行（卡片间那条链路）的竖线严丝合缝。 */
.wf-timeline-line {
  flex: 1;
  width: calc(2 * var(--dp));
  min-height: calc(10 * var(--dp));
  background: var(--border-strong, #999);
}

.wf-timeline-line[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-timeline-line[data-tone='bad'] {
  background: var(--color-danger, #d33);
}

.wf-timeline-line[data-tone='accent'] {
  background: var(--accent-color, #2563eb);
}

.wf-timeline-line[data-tone='warning'] {
  background: var(--color-warning, #e08a00);
}

/* 没有来路（第一步）/ 没有去路（最后一步）：留空，不画线。 */
.wf-timeline-line.is-empty {
  background: transparent;
}

.wf-timeline-dot {
  flex: none;
  width: calc(10 * var(--dp));
  height: calc(10 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
}

.wf-timeline-dot[data-tone='running'],
.wf-timeline-dot[data-tone='waiting'] {
  background: var(--color-warning, #e08a00);
}

.wf-timeline-dot[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-timeline-dot[data-tone='bad'] {
  background: var(--color-danger, #d33);
}

.wf-timeline-dot[data-tone='muted'] {
  background: var(--border-strong, #999);
}

/* 节点之间的链路标签：说明这一步是怎么走过来的。 */
.wf-timeline-link {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-1);
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  padding-left: calc(2 * var(--dp));
}

.wf-timeline-link-tag {
  display: inline-flex;
  align-items: center;
  padding: calc(1 * var(--dp)) var(--space-3);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  line-height: 1.5;
}

.wf-timeline-link[data-tone='ok'] .wf-timeline-link-tag {
  border-color: var(--color-success, #2f9e44);
  color: var(--color-success, #2f9e44);
}

.wf-timeline-link[data-tone='bad'] .wf-timeline-link-tag {
  border-color: var(--color-danger, #d33);
  color: var(--color-danger, #d33);
}

.wf-timeline-link[data-tone='warning'] .wf-timeline-link-tag {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

.wf-timeline-link[data-tone='accent'] .wf-timeline-link-tag {
  border-color: var(--accent-color, #2563eb);
  color: var(--accent-color, #2563eb);
}

.wf-structure-row {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
}

.wf-structure-row[data-status='skipped'] {
  opacity: 0.65;
}

.wf-structure-row[data-status='stale'] {
  opacity: 0.5;
}

/* 减少动画时的跳转高亮：全局 .line-flash 的 reduced-motion 规则只给
   background 静态染色，而卡片自己的状态底色选择器更具体（.wf-structure-row
   .wf-structure-row[data-status=…]），会把那层染色压掉——等于没有反馈。
   这里补一圈主题色描边，不跟底色抢属性。flashElement 会在 REDUCED_FLASH_MS
   后摘掉 line-flash，描边随之消失。 */
@media (prefers-reduced-motion: reduce) {
  .wf-structure-row.line-flash,
  .wf-input-card.line-flash {
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent-color) 60%, transparent);
  }
}

.wf-structure-row-main {
  flex: 1;
  min-width: 0;
}

/* 标题行含操作按钮，只占一行高；下面的正文（输出 / 错误）不在它会让出的
   窄列里排，直接占满卡片宽度。 */
.wf-structure-row-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.wf-structure-row-name {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-structure-round,
.wf-structure-row-status {
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  flex: none;
}

.wf-structure-row-status {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
}

.wf-structure-row-meta {
  display: flex;
  gap: var(--space-2);
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  margin-top: 1px;
}

.wf-structure-row-output {
  margin-top: 3px;
  position: relative;
}

.wf-output-box {
  position: relative;
}

/* 折叠态：只露 4 行、行尾省略号，点卡片或「展开」看全文。 */
.wf-output-box.is-collapsed .wf-output-md {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
  overflow: hidden;
  /* 与展开态一致：折叠不靠固定 height 硬切，否则会把第 5 行切成半个字。 */
  max-height: none;
}

/* 复用全局 .markdown-body 的排版，但去掉它作为页面根节点的那套几何
   （max-width / 居中 / 内边距 / 自己的滚动），这里只是卡片里一小块正文。 */
.wf-structure-row-output .wf-output-md {
  flex: none;
  max-width: none;
  width: auto;
  margin: 0;
  padding: 0;
  overflow: visible;
  /* 长路径 / 长 URL 这类没有空格的词必须在卡片里折行：这里把 .markdown-body
     自带的 overflow-x: hidden 换成了 visible，又不继承聊天气泡的
     overflow-wrap 兜底，否则一个长词会把整条时间轴撑宽、出现横向滚动条。 */
  overflow-wrap: anywhere;
  min-height: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: 1.45;
}

.wf-structure-row-output .wf-output-md > :first-child {
  margin-top: 0;
}

.wf-structure-row-output .wf-output-md > :last-child {
  margin-bottom: 0;
}

/* 卡片底部那条展开 / 收起：同聊天工具调用底部那条「收起」，收起态写「展开」、
   展开态写「收起」，位置始终在卡片最底部。 */
.wf-fold-bar {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  width: 100%;
  margin-top: var(--space-2);
  padding: var(--space-2) 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  background: none;
  border: none;
  border-top: 1px solid color-mix(in srgb, var(--text-muted) 32%, var(--border-color));
  cursor: pointer;
  transition: color var(--duration-base);
}

.wf-fold-bar:hover {
  color: var(--text-secondary);
}

.wf-fold-bar:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: -2px;
}

.wf-fold-chevron {
  flex: none;
}

.wf-structure-row-error {
  margin-top: 3px;
  font-size: var(--font-size-xs);
  /* 失败卡片里的错误正文用普通文字色：失败由上面的 ✕ 状态与左侧红竖条表达。 */
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.wf-structure-row-error.is-collapsed {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
  overflow: hidden;
}

.wf-structure-row-actions {
  flex: none;
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
</style>
