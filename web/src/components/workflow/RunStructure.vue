<template>
  <div class="wf-structure">
    <div v-if="run.error" class="wf-structure-error">{{ run.error }}</div>

    <!-- 运行全景图：节点图关系 + 当前状态（按节点取最近一次执行的状态）。 -->
    <RunGraph v-if="hasGraph" :run="run" :rows="latestRows" @open-node="openNode" />

    <div class="wf-structure-list">
      <!-- **一次执行一行，按实际发生的先后排**（服务端按 started_at 排好序）。
           环路里同一个节点跑几遍就列几行，顺序就是当时发生的顺序。
           点卡片本身只展开/收起它的产出；进该次执行的会话走右上角「进入会话」。 -->
      <div
        v-for="row in rows"
        :key="row.key"
        class="wf-structure-row"
        :class="{ 'has-expandable-output': isLongOutput(row.output), 'wf-running-surface': row.status === 'running' }"
        :data-status="row.status"
        :data-node-id="row.nodeId"
        :data-exec-id="row.execId"
        @click="onRowClick(row)"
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
              v-if="row.sessionId"
              class="wf-structure-btn wf-structure-btn-small"
              data-action="workflow-open-node"
              @click.stop="openNode(row)"
            >
              {{ t('workflow.run.openNode') }}
            </button>
            <span v-if="canRetry(row.status)" class="wf-structure-retry">
              <button
                class="wf-structure-btn wf-structure-btn-small"
                data-action="workflow-retry-node"
                @click.stop="retry(row.nodeId)"
              >
                {{ t('workflow.run.retry') }}
              </button>
              <FieldHelp :text="t('workflow.run.retryHint')" />
            </span>
          </div>
        </div>
        <div class="wf-structure-row-main">
          <div class="wf-structure-row-meta">
            <span v-if="row.agentId">{{ row.agentId }}</span>
            <span v-if="row.durationMs > 0">{{ formatDuration(row.durationMs) }}</span>
            <span v-if="row.attempt > 0">{{ t('workflow.run.attempt', { n: row.attempt }) }}</span>
          </div>
          <div v-if="row.output" class="wf-structure-row-output" @click="onOutputClick">
            <div class="wf-output-box" :class="{ 'is-collapsed': isCollapsed(row) }">
              <div class="wf-output-md markdown-body" v-html="outputHtml(row.output)"></div>
            </div>
            <button
              v-if="isLongOutput(row.output)"
              class="wf-output-toggle"
              data-action="workflow-toggle-output"
              @click.stop="toggleOutput(row.key)"
            >
              {{ expandedOutputs.has(row.key) ? t('workflow.run.collapseOutput') : t('workflow.run.expandOutput') }}
            </button>
          </div>
          <div v-if="row.error" class="wf-structure-row-error">{{ truncate(row.error) }}</div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 结构视图（辅助）：时间线，每个节点一行。
 *
 * 数据来自 `workflow_runs` 的节点记录，由 useRunPolling 静默刷新——这里不
 * 参与消息流，只看结构。重跑按钮旁必带一句「会重新执行这一步；已写入的文件
 * 不回滚」（spec 12.7 吸收 #8：说明放按钮旁，不弹窗）。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import '@/assets/workflow-running.css'
import '@/assets/workflow-status.css'
import { CheckCircle2, CircleMinus, XCircle } from 'lucide-vue-next'
import { appLog } from '@/utils/appLog'
import { formatDuration } from '@/utils/format'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import RunGraph from './RunGraph.vue'
import FieldHelp from './FieldHelp.vue'
import {
  retryNode as apiRetryNode,
  runStatusKey,
  runStatusTone,
  type NodeStatus,
  type RunNode,
  type WorkflowRun,
} from './api'

const props = defineProps<{
  run: WorkflowRun
}>()

const emit = defineEmits<{
  refresh: []
  /** 进某一次执行的会话（execId 空 = 老数据没有执行记录，退回按节点进）。 */
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
}>()

const { t } = useI18n()
const TAG = 'RunStructure'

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
  sessionId: string
  /** 这个节点在本运行里跑了不止一次：行上带「第 N 轮」帮人认出是第几次。 */
  showRound: boolean
}

/** 每个节点最近一次执行（全景图按节点上色只认这一条）。 */
const latestByNode = computed(() => {
  const latest = new Map<string, RunNode>()
  for (const n of props.run.nodes ?? []) {
    const prev = latest.get(n.nodeId)
    if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
      latest.set(n.nodeId, n)
    }
  }
  return latest
})

/** 每个节点一共跑了几次（决定行上要不要带轮次标记）。 */
const runsPerNode = computed(() => {
  const counts = new Map<string, number>()
  for (const n of props.run.nodes ?? []) {
    counts.set(n.nodeId, (counts.get(n.nodeId) ?? 0) + 1)
  }
  return counts
})

/**
 * **一次执行一行，按实际发生的先后排。**
 *
 * 环路里同一个节点跑几遍就列几行，顺序就是当时的先后（服务端按 started_at
 * 排好序，这里不重排、不按节点分组）。还没开始过的节点（图里有、一条记录都
 * 没有）补一行 pending，摆在该节点**第一次**执行的位置——没有就排在末尾。
 */
const rows = computed<Row[]>(() => {
  const nodes = props.run.nodes ?? []
  const graphNodes = props.run.graph?.nodes ?? []
  const graphName = new Map(graphNodes.map((gn) => [gn.id, gn.name || gn.id]))
  const graphAgent = new Map(graphNodes.map((gn) => [gn.id, gn.agentId || '']))

  const out: Row[] = nodes.map((n) => ({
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
    sessionId: n.sessionId || '',
    showRound: (runsPerNode.value.get(n.nodeId) ?? 0) > 1 && n.iteration > 0,
  }))

  // 还没跑到的节点补一行（含被跳过的：跳过也没有执行记录）。
  for (const gn of graphNodes) {
    if (runsPerNode.value.has(gn.id)) continue
    const status = (props.run.nodeStatuses?.[gn.id] ?? 'pending') as NodeStatus
    out.push({
      key: `pending-${gn.id}`,
      nodeId: gn.id,
      execId: '',
      name: gn.name || gn.id,
      agentId: gn.agentId || '',
      status,
      iteration: 0,
      attempt: 0,
      durationMs: 0,
      output: '',
      error: '',
      sessionId: '',
      showRound: false,
    })
  }
  return out
})

/** 全景图用：每个节点一行（取最近一次执行的状态），图里的所有节点都在。 */
const latestRows = computed<Row[]>(() =>
  (props.run.graph?.nodes ?? []).map((gn) => {
    const n = latestByNode.value.get(gn.id)
    return {
      key: gn.id,
      nodeId: gn.id,
      execId: n?.id || '',
      name: n?.nodeName || gn.name || gn.id,
      agentId: n?.agentId || gn.agentId || '',
      status: (n?.status ?? props.run.nodeStatuses?.[gn.id] ?? 'pending') as NodeStatus,
      iteration: n?.iteration ?? 0,
      attempt: n?.attempt ?? 0,
      durationMs: 0,
      output: '',
      error: n?.error || '',
      sessionId: n?.sessionId || '',
      showRound: false,
    }
  }),
)

const hasGraph = computed(() => !!props.run.graph?.nodes?.length)

/** 进入某一次执行的会话（带上 execId，节点视图只显示这一次的对话与产出）。 */
function openNode(n: { nodeId: string; name: string; sessionId?: string; execId?: string }) {
  if (n.sessionId === '') return
  emit('open-node', { nodeId: n.nodeId, name: n.name, execId: n.execId || '' })
}

function canRetry(status: NodeStatus): boolean {
  return status === 'succeeded' || status === 'failed' || status === 'stale'
}

function truncate(text: string, max = 200): string {
  const oneLine = text.replace(/\s+/g, ' ').trim()
  return oneLine.length > max ? oneLine.slice(0, max) + '…' : oneLine
}

// ── 节点产出：Markdown 渲染 + 长文折叠 ──
//
// 预览复用聊天/任务页那套渲染（renderMarkdownHtml），但跳过聊天增强
// （文件路径 chip、媒体块）——这里只是结构视图里的摘要卡片，不需要验证
// 路径、也不需要嵌播放器。渲染结果按原文缓存：运行中每 3 秒轮询一次，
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

/** 展开状态按**这一次执行**记（同节点跑多遍是多个独立折叠项）。 */
function isCollapsed(row: Row): boolean {
  return isLongOutput(row.output) && !expandedOutputs.value.has(row.key)
}

function toggleOutput(key: string) {
  const next = new Set(expandedOutputs.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedOutputs.value = next
}

function onRowClick(row: Row) {
  // 整张卡片点击 = 展开 / 收起产出；要进节点会话点右上角「进入会话」。
  if (isLongOutput(row.output)) toggleOutput(row.key)
}

/** 点输出里的链接 / 按钮（如「展开」「进入会话」）不要再触发卡片自己的展开切换。 */
function onOutputClick(event: MouseEvent) {
  const target = event.target as Element | null
  if (target?.closest('a, .md-external-link, button')) event.stopPropagation()
}

async function retry(nodeId: string) {
  try {
    await apiRetryNode(props.run.id, nodeId)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'retry node failed', err)
  }
}
</script>

<style scoped>
.wf-structure {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  height: 100%;
  overflow-y: auto;
}

.wf-structure-btn {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: 2px var(--space-3);
  cursor: pointer;
}

.wf-structure-btn-small {
  /* 节点卡片里的行内按钮（进入会话 / 重跑）：24dp 只是底部基准，但 11dp 字号
     + 6dp 左右内边距看起来仍是碎块；放大到 28dp 高、12dp 字、10dp 左右内边距，
     和卡片里正文的字号保持同一视觉重量的层级。 */
  min-height: calc(28 * var(--dp));
  font-size: var(--font-size-sm);
  padding: 0 var(--space-5);
  line-height: 1.2;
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
  font-size: var(--font-size-xs);
  color: var(--color-danger, #d33);
  background: var(--bg-secondary);
  border: 1px solid var(--color-danger, #d33);
  border-radius: var(--radius-sm);
  padding: var(--space-2) var(--space-3);
}

.wf-overview {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
}

.wf-overview-node {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: 2px 6px;
  cursor: default;
}

.wf-overview-node.is-clickable {
  cursor: pointer;
}

.wf-overview-node.is-clickable:hover {
  border-color: var(--accent-color);
}

.wf-overview-node.is-current {
  border-color: var(--color-warning, #e08a00);
  background: var(--bg-hover);
}

.wf-overview-name {
  max-width: 110px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-structure-row.has-expandable-output {
  cursor: pointer;
}

.wf-structure-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  margin-top: var(--space-3);
}

.wf-structure-row {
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

.wf-output-toggle {
  display: inline-flex;
  align-items: center;
  margin-top: var(--space-1);
  padding: 0;
  border: none;
  background: none;
  color: var(--accent-color);
  font-size: var(--font-size-xs);
  cursor: pointer;
}

.wf-output-toggle:hover {
  text-decoration: underline;
}

.wf-structure-row-error {
  margin-top: 3px;
  font-size: var(--font-size-xs);
  color: var(--color-danger, #d33);
}

.wf-structure-row-actions {
  flex: none;
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-structure-retry {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
}
</style>
