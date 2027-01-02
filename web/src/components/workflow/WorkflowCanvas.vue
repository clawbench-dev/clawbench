<script setup lang="ts">
/**
 * The flow editor: palette, Vue Flow canvas, and the node/edge inspector.
 *
 * State ownership:
 *  - `nodes` / `edges` are Vue Flow's reactive arrays (v-model). They are the
 *    single live copy; inspectors edit `node.data` in place.
 *  - `dirty` flips on any structural change (add/connect/delete/drag end) and on
 *    inspector edits (deep watch); saving writes the whole graph.
 *
 * Read-only: a flow provided by a hosted app refuses edits (duplicate it to
 * edit). A run never locks the canvas — each run works on the graph snapshot
 * frozen at start (`workflow_runs.snapshot_json`), so editing only affects the
 * next run. Run colours are not painted in the editor either: a run is read in
 * its session panel, the editor shows the saved graph.
 */
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueFlow, useVueFlow, type Connection, type Edge, type Node } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { Controls, ControlButton } from '@vue-flow/controls'
import { MiniMap } from '@vue-flow/minimap'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/controls/dist/style.css'
import '@vue-flow/minimap/dist/style.css'
import { AlertTriangle, ArrowLeft, ChevronDown, ChevronUp, History, ListChecks, Map as MapIcon, Pencil, Play, Plus, RefreshCw, Save, Settings, SlidersHorizontal, Wand2, X } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import SplitDivider from '@/components/common/SplitDivider.vue'
import { readPanelState, writePanelState } from '@/utils/panelState'
import { appLog } from '@/utils/appLog'
import { getWideScreenState } from '@/composables/useWideScreenLayout'
import { useDialog } from '@/composables/useDialog'
import { useTabPanelScope } from '@/composables/tabPanelScope'
import { hasOpenDrawer } from '@/utils/drawerStack'
import { formatRelativeTime } from '@/utils/format'
import { useToast } from '@/composables/useToast'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { isSummaryModelConfigured } from '@/utils/aiSummaryModel'
import WorkflowNodeView from './WorkflowNode.vue'
import WorkflowEdgeView from './WorkflowEdge.vue'
import { buildWorkflowRenamePromptOptions } from './renamePrompt'
import { askWorkflowRunInput } from './startRunDialog'
import NodeInspector from './NodeInspector.vue'
import WorkflowAvatarStack from './WorkflowAvatarStack.vue'
import EdgeInspector from './EdgeInspector.vue'
import FlowSettingsPanel from './FlowSettingsPanel.vue'

import { registerBackHandler } from '@/composables/useBackHandler'
import WorkflowSnapshotPanel from './WorkflowSnapshotPanel.vue'
import {
  checkWorkflow,
  generateWorkflowName,
  getRun,
  getWorkflow,
  issuesFromError,
  layoutWorkflow,
  saveWorkflow,
  startRun,
  type CheckIssue,
  type WorkflowRun,
  type WorkflowScope,
  type WorkflowEdge,
  type WorkflowGraph,
} from './api'
import {
  createEdge,
  createNode,
  flowToGraphFromRefs,
  graphToFlow,
  isBackEdge as computeIsBackEdge,
  newEdgeId,
  ancestorsOf,
  type FlowNodeData,
} from './graphAdapter'
import { createEditHistory } from './editHistory'
import { displayNodeStatus } from './runStages'
import { nodeExecutions, type NodeExecution } from './nodeChat'
import { useWorkflowRunUpdates } from './runUpdates'

const props = defineProps<{
  workflowId: string
  /** 快照模式：按这次运行冻结的图渲染（只读页），数据来自 GET /api/workflow-runs/{id}。 */
  snapshotRunId?: string
  /**
   * 快照模式可选：宿主已经持有的运行详情（聊天栏里的快照视图由 ChatPanelContent
   * 统一用 useRunPolling 刷新，同一份还喂给运行面板）。传了就用它、不再自己
   * 拉取也不再自己订阅事件；不传（工作流页签里的快照页）照旧自拉自订。
   */
  snapshotRun?: WorkflowRun | null
  /**
   * 快照模式可选（配 snapshotRun 用）：宿主拿不到这条运行的详情了
   * （按会话查运行失败 / 没有运行）。等它的话直接以失败收场，不要停在骨架屏。
   */
  snapshotRunError?: boolean
}>()

const emit = defineEmits<{
  back: []
  'run-started': [sessionId: string]
  deleted: []
  /** 快照面板里点了某条快照 / 某次运行：宿主打开只读快照页。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
  /** 快照页的节点配置面板里点了某一次执行：宿主切到运行会话并进那次执行的节点视图。 */
  'open-exec': [payload: { sessionId: string; nodeId: string; name: string; execId: string }]
}>()

const { t } = useI18n()
const TAG = 'WorkflowCanvas'
const dialog = useDialog()
// 页签常驻挂载（v-show），快捷键要按「本页签是否可见」门控。
const { active: panelActive } = useTabPanelScope()
const toast = useToast()
const { serverConfig } = useSettingsConfig()

// Vue Flow types these as accepting its node/edge props; our SFCs declare only
// the subset they read, so the registry is cast once here instead of widening
// every component to the full (large) library prop surface.
const nodeTypes = { workflowNode: markRaw(WorkflowNodeView) } as unknown as Record<string, Component>
const edgeTypes = { workflowEdge: markRaw(WorkflowEdgeView) } as unknown as Record<string, Component>

const { fitView, addNodes, addEdges, removeNodes, removeEdges, screenToFlowCoordinate, onNodesInitialized, getNodes } = useVueFlow()

// Vue Flow measures nodes AFTER they mount; fitting before that (just
// `nextTick`) reads zero sizes and parks the viewport somewhere tiny, which
// looked like "the canvas is empty" with one node icon at the edge. Fit once
// the graph reports real dimensions, and only for the initial paint — a later
// nodesInitialized (e.g. after adding a node) must not yank the view around.
let pendingFit = false
// 只在节点量到尺寸之后才 fit：fitView 对未测量的节点会静默不做事，所以由
// ResizeObserver 兜住容器最后一次尺寸变化。
function tryFit() {
  if (!pendingFit) return
  const measured = getNodes.value.length > 0 && getNodes.value.every((n) => (n.dimensions?.width ?? 0) > 0)
  if (!measured) return
  pendingFit = false
  fitView({ padding: 0.2 })
}
onNodesInitialized(() => tryFit())
const hostEl = ref<HTMLElement | null>(null)
const bodyEl = ref<HTMLElement | null>(null)

// ── 右侧属性面板宽度（拖拽分隔线，走公共 SplitDivider）──
// 与 TocDock 一样直接以 CSS px 存盘；宽度夹在 [MIN, MAX] 之间。
const WF_INSPECTOR_MIN_WIDTH = 200
const WF_INSPECTOR_MAX_WIDTH = 560
function clampInspectorWidth(w: number): number {
  return Math.min(WF_INSPECTOR_MAX_WIDTH, Math.max(WF_INSPECTOR_MIN_WIDTH, Math.round(w)))
}
const inspectorWidth = ref(clampInspectorWidth(readPanelState<number>('workflowInspectorWidth')))
function onInspectorDrag(clientX: number) {
  const rect = bodyEl.value?.getBoundingClientRect()
  if (!rect || rect.width <= 0) return
  const width = rect.right - clientX
  // 窄屏（浮层）：最宽只到画布宽度的九成，别把画布整个盖住。
  const max = wide.isWideScreen.value
    ? WF_INSPECTOR_MAX_WIDTH
    : Math.max(WF_INSPECTOR_MIN_WIDTH, Math.min(WF_INSPECTOR_MAX_WIDTH, Math.round(rect.width * 0.9)))
  const clamped = Math.min(max, Math.max(WF_INSPECTOR_MIN_WIDTH, Math.round(width)))
  inspectorWidth.value = clamped
  if (!writePanelState('workflowInspectorWidth', clamped)) {
    appLog.w(TAG, 'persist inspector width failed')
  }
}

/** 画布中心（屏幕坐标），新节点落在视口中央（spec 12.3）。 */
function hostWidth(): number {
  return hostEl.value?.clientWidth ?? 300
}
function hostHeight(): number {
  return hostEl.value?.clientHeight ?? 200
}

// ── State ──
const name = ref('')
const description = ref('')
const nodes = ref<Node<FlowNodeData>[]>([])
const edges = ref<Edge[]>([])
const loading = ref(true)
const relayoutBusy = ref(false)
const loadError = ref(false)
const saving = ref(false)
const dirty = ref(false)
/** 工作流级「自动同意审批」开关。 */
const autoApprove = ref(false)
/** 流程级配置（齿轮打开右侧面板）：运行时长 / 并发 / 默认超时 / 默认循环上限。 */
const runTimeoutMin = ref(0)
const flowConcurrency = ref(0)
const flowDefaultTimeoutSec = ref(0)
const flowDefaultMaxLoops = ref(0)
/** 右侧面板正在显示「流程设置」（而不是节点 / 连线）。 */
const showFlowSettings = ref(false)
/** 作用域：project（项目，默认）或 global（所有项目可见）。 */
const scope = ref<WorkflowScope>('project')
/** 来自应用的工作流只读：能看、能检查、能运行，不能改（要改就复制一份）。 */
const appOwned = ref(false)
/** 流程里有没有节点用到 {{input}}（服务端下发）：决定点「运行」要不要弹输入框。 */
const workflowUsesInput = ref(false)
/** 快照模式（只读页）：按某次运行冻结的图渲染，任何东西都不能改。 */
const snapshotMode = computed(() => !!props.snapshotRunId)
/** 快照页顶部的说明：快照时间（那次运行的开始时间）。 */
const snapshotRun = ref<{ startedAt: string; workflowName: string } | null>(null)
/**
 * 快照页打开的那条运行的完整详情（含 `nodes` 执行记录）。
 * 「执行记录」列表与节点状态都从它来；跟着 workflow_run_update 一起刷新。
 */
const snapshotRunDetail = ref<WorkflowRun | null>(null)
/**
 * 快照页的运行详情由宿主喂（聊天栏里的快照视图）：传了 snapshotRun 这个 prop
 * 就是宿主托管——哪怕暂时是 null（还没拉到），也不自己拉、自己订阅。
 */
const hostManaged = computed(() => snapshotMode.value && props.snapshotRun !== undefined)
const hostSnapshotRun = computed(() => (snapshotMode.value ? (props.snapshotRun ?? null) : null))

/**
 * 快照页的节点状态：来自**打开这次快照的那条运行**（props.snapshotRunId）的
 * `nodeStatuses`，写到节点 data 的 `runStatus` 上，画布节点才能显示「运行中 /
 * 等你回答」的动效。同一张快照可能被多条运行用过，这里只认这一次运行，不混用。
 * 运行还没结束时跟着后端的 `workflow_run_update` 事件静默刷新状态（WS 重连
 * 后补拉一次）。
 */
function applyRunStatuses(run: WorkflowRun | null | undefined) {
  const statuses = run?.nodeStatuses
  for (const n of nodes.value) {
    const data = n.data as FlowNodeData
    const raw = statuses?.[n.id]
    const s = raw ? displayNodeStatus(run, raw) : undefined
    if (s) data.runStatus = s
    else delete data.runStatus
  }
}

/**
 * 宿主托管的运行详情：还没到时等它到（宿主拿到后会触发 watcher 落状态）。
 *
 * 宿主那边可能是「拿不到」而不是「晚点到」（按会话查运行失败 / 没有运行）：
 * 宿主经 `snapshotRunError` 告知，这时立即以 null 结束等待，别让页面永远停在
 * 骨架屏上。卸载时也结束等待（返回 null → loadError）。
 */
function waitForHostSnapshotRun(): Promise<WorkflowRun | null> {
  if (hostSnapshotRun.value) return Promise.resolve(hostSnapshotRun.value)
  if (props.snapshotRunError) return Promise.resolve(null)
  return new Promise((resolve) => {
    let settled = false
    const finish = (run: WorkflowRun | null) => {
      if (settled) return
      settled = true
      stopWatch()
      stopErr()
      resolve(run)
    }
    const stopWatch = watch(hostSnapshotRun, (run) => { if (run) finish(run) })
    const stopErr = watch(() => props.snapshotRunError, (err) => { if (err) finish(null) })
    onBeforeUnmount(() => finish(null))
  })
}

/** 重拉这条快照的运行状态（事件触发 / 重连补刷）。 */
let snapshotRefreshTimer = 0
let snapshotRefreshSeq = 0
async function refreshSnapshotRun() {
  if (!snapshotMode.value || !props.snapshotRunId) return
  const runId = props.snapshotRunId
  const seq = ++snapshotRefreshSeq
  try {
    const run = await getRun(runId)
    // 运行期间用户可能已经切去别的快照页 / 有更新的响应：核对一次再落状态。
    if (seq !== snapshotRefreshSeq) return
    if (!snapshotMode.value || props.snapshotRunId !== run.id) return
    snapshotRunDetail.value = run
    applyRunStatuses(run)
  } catch (err) {
    appLog.w(TAG, 'refresh snapshot run failed', err)
  }
}

// 订阅后端的运行状态变化：快照页只认自己那条运行（重连时补拉一次）。
// 一次状态跃迁可能连发几条事件，防抖合并成一次请求。
const offRunUpdates = useWorkflowRunUpdates((update) => {
  if (!snapshotMode.value || !props.snapshotRunId) return
  // 宿主已经持有这条运行的详情（聊天栏里的快照视图）：刷新由宿主做，这里不自拉。
  if (hostManaged.value) return
  if (update && update.run_id && update.run_id !== props.snapshotRunId) return
  clearTimeout(snapshotRefreshTimer)
  snapshotRefreshTimer = window.setTimeout(() => {
    snapshotRefreshTimer = 0
    void refreshSnapshotRun()
  }, 150)
})
// 宿主喂进来的运行详情变了（状态事件触发的刷新）：节点状态与执行记录跟着更新。
watch(
  hostSnapshotRun,
  (run) => {
    if (!snapshotMode.value || !run) return
    snapshotRunDetail.value = run
    snapshotRun.value = { startedAt: run.startedAt || '', workflowName: run.workflowName || '' }
    applyRunStatuses(run)
  },
)

/** 编辑相关的锁定：来自应用的流程、以及快照页，都只读。 */
const locked = computed(() => appOwned.value || snapshotMode.value)
/** 「历史快照」侧边面板（只在编辑页有）。 */
const showSnapshots = ref(false)
/** True while the in-place edits are programmatic (load / discard), so the
 *  deep watcher does not mark a freshly loaded graph as unsaved. */
let suppressDirty = false

const selectedNodeId = ref<string | null>(null)
const selectedEdgeId = ref<string | null>(null)
/** 快照页选中的节点在打开的那条运行里的全部执行记录（编辑页不传）。 */
const selectedNodeExecutions = computed((): NodeExecution[] | undefined => {
  if (!snapshotMode.value || !selectedNodeId.value) return undefined
  return nodeExecutions(snapshotRunDetail.value, selectedNodeId.value)
})
/** 没选中任何东西时，用户点边缘把手手动拉出空面板。 */
const inspectorPinned = ref(false)
/** 小地图默认收起：按钮在右下角缩放控件那一列的最下面，点一下展开、再点收起。 */
const showMinimap = ref(false)
const hasSelection = computed(() => !!(selectedEdgeId.value || selectedNodeId.value))
const showInspector = computed(() => hasSelection.value || inspectorPinned.value || showFlowSettings.value)
/** 右侧面板此刻是否露出：宽屏看 showInspector；窄屏（浮层）只有选中或打开流程设置时出现。 */
const inspectorOpen = computed(() =>
  wide.isWideScreen.value ? showInspector.value : (hasSelection.value || showFlowSettings.value),
)
function closeInspector() {
  inspectorPinned.value = false
  showFlowSettings.value = false
  clearSelection()
}

/** 流程设置面板就地改的那个对象（保存时进 currentGraph）。 */
const flowSettings = computed(() => ({
  autoApprove: autoApprove.value,
  runTimeoutMin: runTimeoutMin.value,
  concurrency: flowConcurrency.value,
  defaultTimeoutSec: flowDefaultTimeoutSec.value,
  defaultMaxLoops: flowDefaultMaxLoops.value,
}))
function toggleFlowSettings() {
  // 快照页是只读页，但流程配置仍要能点开看（面板内控件由 locked 锁住）；
  // 来自应用的只读流程连看配置的入口也不给（它没有可改的流程配置）。
  if (appOwned.value) return
  showFlowSettings.value = !showFlowSettings.value
  if (showFlowSettings.value) {
    selectedNodeId.value = null
    selectedEdgeId.value = null
  }
}
// 连线 data 对象不在 Vue 的深度追踪里（Vue Flow 内部持有），靠这个计数让
// currentGraph 重新取一次值、让未保存提示亮起来。
const edgeEditTick = ref(0)
const nodeErrors = ref<Record<string, string>>({})
const edgeErrors = ref<Record<string, string>>({})

const issues = ref<CheckIssue[]>([])
const issuesExpanded = ref(false)

// ── Derived ──
const selectedNode = computed((): Node<FlowNodeData> | null => nodes.value.find((n) => n.id === selectedNodeId.value) ?? null)
const selectedNodeData = computed((): FlowNodeData | null => selectedNode.value?.data ?? null)
const selectedEdge = computed((): WorkflowEdge | null => {
  const e = edges.value.find((x) => x.id === selectedEdgeId.value)
  // 直接返回连线自己的 data 对象（不是副本）：EdgeInspector 就地修改它，才能
  // 真正写回画布并触发保存。旧实现每次拼新对象，改什么都像没反应。
  if (!e) return null
  if (!e.data) e.data = { ...createEdge(e.source, e.target), id: e.id }
  const d = e.data as WorkflowEdge
  d.id = e.id
  d.from = e.source
  d.to = e.target
  if (!d.condition) d.condition = { type: 'none', prompt: '' }
  if (d.label === undefined) d.label = ''
  if (d.maxLoops === undefined) d.maxLoops = 0
  return d
})

/** The plain graph the server sees (see flowToGraphFromRefs for the cast). */
const currentGraph = computed((): WorkflowGraph => {
  void edgeEditTick.value
  return flowToGraphFromRefs(nodes, edges, flowSettings.value)
})


const prevNodes = computed(() => {
  if (!selectedNodeId.value) return []
  const g: WorkflowGraph = currentGraph.value
  const anc = ancestorsOf(g, selectedNodeId.value)
  return g.nodes.filter((n) => anc.has(n.id)).map((n) => ({ id: n.id, name: n.name }))
})

// id → name off OUR plain graph. Never `find` over Vue Flow's `nodes` ref:
// its reactive generics are deep enough to blow inference up (TS2589).
const nodeNameById = computed(() => {
  const m = new Map<string, string>()
  for (const n of currentGraph.value.nodes) m.set(n.id, n.name)
  return m
})

const nodeName = (id: string) => nodeNameById.value.get(id) || id

function isBackEdge(e: WorkflowEdge): boolean {
  const g: WorkflowGraph = currentGraph.value
  return computeIsBackEdge(g, e)
}

/** 会拦运行的问题（structure / config）。 */
const blockingIssues = computed(() => issues.value)
const issueCount = computed(() => blockingIssues.value.length)

/** Agent ids the current graph uses (dedupe, node order) — the header stack. */
const graphAgentIds = computed(() => {
  const seen = new Set<string>()
  for (const n of currentGraph.value.nodes) {
    if (n.type === 'agent' && n.agentId) seen.add(n.agentId)
  }
  return [...seen]
})

const canRun = computed(() => {
  if (blockingIssues.value.length === 0) return true
  // Structure errors block a run outright; configuration gaps do too (spec 8.7).
  return false
})
/** Only a blocked run gets a title; a healthy one shows none (an "0 issue(s)" hint is noise). */
const runBlockedHint = computed(() => (canRun.value ? undefined : t('workflow.canvas.fixFirst', { n: blockingIssues.value.length })))

/**
 * 点「运行」被拦：弹一个说明框，把待处理的问题逐条列出来（菜单/悬停里只放
 * 短文案，长说明放在这里）。用户点确定后把横幅展开，方便直接跳过去改。
 */
async function showRunBlockedDialog() {
  const lines = blockingIssues.value.map((it) => `· ${it.message}`).join('\n')
  await dialog.alert(`${t('workflow.canvas.fixFirst', { n: blockingIssues.value.length })}\n\n${lines}`, {
    title: t('workflow.canvas.runBlockedTitle'),
  })
  issuesExpanded.value = true
}

/** 把图里的流程级配置搬到画布状态（加载 / 撤销 / 快照页共用一处）。 */
function applyGraphSettings(g: WorkflowGraph | undefined) {
  autoApprove.value = !!g?.autoApprove
  runTimeoutMin.value = g?.runTimeoutMin || 0
  flowConcurrency.value = g?.concurrency || 0
  flowDefaultTimeoutSec.value = g?.defaultTimeoutSec || 0
  flowDefaultMaxLoops.value = g?.defaultMaxLoops || 0
}

// ── Load ──
async function load() {
  loading.value = true
  loadError.value = false
  // 重新载入图：作废还在飞的 refreshSnapshotRun，免得旧响应把旧状态盖到新图上。
  snapshotRefreshSeq++
  clearTimeout(snapshotRefreshTimer)
  snapshotRefreshTimer = 0
  try {
    let graph: WorkflowGraph
    let runStatuses: WorkflowRun | undefined
    if (snapshotMode.value) {
      // 快照页：图的来源就是那次运行冻结的快照（流程后来删了也还能看）。
      // 宿主喂了运行详情就用它（不自拉）；否则按运行 id 拉一次。
      const run = hostManaged.value
        ? await waitForHostSnapshotRun()
        : await getRun(props.snapshotRunId || '')
      if (!run) {
        // 宿主托管但运行详情拿不到（或等待期间页面卸载了）：显示加载失败。
        loadError.value = true
        return
      }
      graph = run.graph ?? { version: 1, nodes: [], edges: [] }
      name.value = run.workflowName || t('workflow.snapshot.title')
      snapshotRun.value = { startedAt: run.startedAt || '', workflowName: run.workflowName || '' }
      snapshotRunDetail.value = run
      applyGraphSettings(graph)
      appOwned.value = false
      // 只认打开这次快照的那条运行的状态（同一张快照被多条运行用过，不混用）。
      runStatuses = run
    } else {
      const detail = await getWorkflow(props.workflowId)
      name.value = detail.name
      description.value = detail.description
      graph = detail.graph
      applyGraphSettings(detail.graph)
      scope.value = detail.scope === 'global' ? 'global' : 'project'
      appOwned.value = !!detail.sourceApp
      workflowUsesInput.value = detail.usesInput === true
    }
    const flow = graphToFlow(graph)
    suppressDirty = true
    nodes.value = flow.nodes
    edges.value = flow.edges
    // 快照页：把这次运行的节点状态挂到节点 data 上（画布节点据此显示动效）。
    if (snapshotMode.value) applyRunStatuses(runStatuses)
    await nextTick()
    suppressDirty = false
    dirty.value = false
    selectedNodeId.value = null
    selectedEdgeId.value = null
    nodeErrors.value = {}
    edgeErrors.value = {}
    // 快照页只读：不拉检查清单，也不在图上画错误标记。
    if (!snapshotMode.value) await refreshIssues()
    savedGraphSnapshot = saveableSnapshot()
    dirty.value = false
    // 载入新图：撤销/重做从这里重新起算，上一张图的历史不能撤回来。
    clearTimeout(historyTimer)
    historyTimer = 0
    history.reset(savedGraphSnapshot)
    pendingFit = true
    await nextTick()
    // 首次打开等 onNodesInitialized；同一张图再次打开时它不会再发，交给下面的
    // ResizeObserver（observe 时也会回调一次）。
    tryFit()
  } catch (err) {
    appLog.w(TAG, 'load workflow failed', err)
    loadError.value = true
  } finally {
    loading.value = false
  }
}

// 画布是「三栏编辑器」（节点面板 / 画布 / 属性面板），挤在默认宽度的左栏里
// 只剩三百来像素——这是用户自己选的面板宽度，不要替他自动最大化。
const wide = getWideScreenState()
let fitTimer = 0
let ro: ResizeObserver | null = null
onMounted(() => {
  void load()
  if (hostEl.value) {
    ro = new ResizeObserver(() => {
      if (!pendingFit) return
      clearTimeout(fitTimer)
      fitTimer = window.setTimeout(tryFit, 180)
    })
    ro.observe(hostEl.value)
  }
})

// ── Dirty tracking ──
//
// 不能对 nodes/edges 做 deep watch：Vue Flow 会往节点对象上写 selected /
// dimensions / dragging 等内部字段，点选一个节点就会触发「有未保存的修改」，
// 离开时弹保存框、Save 按钮常亮。改成比较「服务端视角的图」——那些内部
// 字段不进 flowToGraph，点选/缩放/量尺寸都不会让它变。
let savedGraphSnapshot = ''
function saveableSnapshot(): string {
  // 名称/描述也属于「保存的内容」，改名同样要提示保存。
  return JSON.stringify({ name: name.value, description: description.value, scope: scope.value, graph: currentGraph.value })
}
watch(
  [currentGraph, name, description, scope],
  () => {
    if (suppressDirty || loading.value || restoringHistory) return
    scheduleHistory()
    if (saveableSnapshot() === savedGraphSnapshot) return
    dirty.value = true
  },
)

// ── Undo / Redo（Ctrl/Cmd+Z、Ctrl/Cmd+Shift+Z、Ctrl+Y）──
//
// 每次改动后的整图快照进历史栈（见 editHistory.ts）。打字/拖动会连续触发
// 上面的 watch，用防抖合并成一步，撤销才不会一个字一个字地退。快照格式和
// saveableSnapshot 一样，撤回就是把旧快照整张放回去。
const HISTORY_DEBOUNCE_MS = 400
const history = createEditHistory()
let historyTimer = 0
let restoringHistory = false

function commitHistory() {
  historyTimer = 0
  if (restoringHistory || suppressDirty) return
  history.record(saveableSnapshot())
}

function scheduleHistory() {
  if (suppressDirty || loading.value || restoringHistory) return
  clearTimeout(historyTimer)
  historyTimer = window.setTimeout(commitHistory, HISTORY_DEBOUNCE_MS)
}

/** 防抖还没落盘就按了撤销：先把当前状态记进去，再往回退一步。 */
function flushHistory() {
  if (!historyTimer) return
  clearTimeout(historyTimer)
  historyTimer = 0
  if (!restoringHistory && !suppressDirty) history.record(saveableSnapshot())
}

function applySnapshot(snapshot: string) {
  let parsed: { name: string; description: string; scope: WorkflowScope; graph: WorkflowGraph }
  try {
    parsed = JSON.parse(snapshot)
  } catch (err) {
    appLog.w(TAG, 'restore history snapshot failed', err)
    return
  }
  restoringHistory = true
  name.value = parsed.name
  description.value = parsed.description
  scope.value = parsed.scope === 'global' ? 'global' : 'project'
  applyGraphSettings(parsed.graph)
  const flow = graphToFlow(parsed.graph)
  nodes.value = flow.nodes
  edges.value = flow.edges
  edgeEditTick.value++
  // 选中的节点/连线可能已经被这一步撤回删掉了，清掉悬空的选中。
  if (selectedNodeId.value && !flow.nodes.some((n) => n.id === selectedNodeId.value)) selectedNodeId.value = null
  if (selectedEdgeId.value && !flow.edges.some((e) => e.id === selectedEdgeId.value)) selectedEdgeId.value = null
  // 校验标记（errorText）不在快照里，放回节点上，别让错误角标跟着没了。
  if (issues.value.length) applyIssueMarks(issues.value)
  // 「未保存」按当前状态重算：撤回已保存的样子就不该再亮着。
  dirty.value = saveableSnapshot() !== savedGraphSnapshot
  void nextTick(() => {
    restoringHistory = false
  })
}

function undoEdit() {
  flushHistory()
  const snapshot = history.undo()
  if (snapshot !== null) applySnapshot(snapshot)
}

function redoEdit() {
  flushHistory()
  const snapshot = history.redo()
  if (snapshot !== null) applySnapshot(snapshot)
}

function markDirty() {
  if (!suppressDirty && !locked.value) dirty.value = true
}

// ── Node / edge operations ──
function toggleScope() {
  if (locked.value) return
  scope.value = scope.value === 'global' ? 'project' : 'global'
  toast.show(t(scope.value === 'global' ? 'workflow.canvas.scopeGlobalOn' : 'workflow.canvas.scopeProjectOn'))
}

function addNode() {
  if (locked.value) return
  const pos = screenToFlowCoordinate({ x: hostWidth() / 2, y: hostHeight() / 2 })
  const data = createNode(currentGraph.value.nodes.length + 1)
  const node: Node<FlowNodeData> = { id: data.id, type: 'workflowNode', position: { x: pos.x, y: pos.y }, data }
  addNodes([node])
  selectedNodeId.value = node.id
  selectedEdgeId.value = null
  markDirty()
}

/**
 * 同一对节点之间同方向只允许一条边（A→B 只能有一条；B→A 是另一条）。
 * 画线时挡住，免得反复拖出多条挤在一起的线——判定看 live 的 edges，连完就有。
 *
 * `ignoreId` 是「这条线自己」：Vue Flow 在整组替换连线（载入、撤销/重做）时
 * 会拿新集合逐条回来校验，不排除自己就会把每条线都当成重复边丢掉。
 */
function hasEdgeBetween(source: string, target: string, ignoreId?: string): boolean {
  return edges.value.some((e) => e.id !== ignoreId && e.source === source && e.target === target)
}

/** 传给 Vue Flow：拖线悬停时就不让落在已有同向边的节点上。 */
function isValidConnection(conn: Connection & { id?: string }): boolean {
  if (!conn.source || !conn.target) return false
  return !hasEdgeBetween(conn.source, conn.target, conn.id)
}

function onConnect(conn: Connection) {
  if (locked.value || !conn.source || !conn.target) return
  if (hasEdgeBetween(conn.source, conn.target)) {
    toast.show(t('workflow.canvas.duplicateEdge'), { type: 'error', icon: 'error', duration: 3000 })
    return
  }
  const id = newEdgeId()
  const edge: Edge = {
    id,
    source: conn.source,
    target: conn.target,
    type: 'workflowEdge',
    data: { ...createEdge(conn.source, conn.target), id },
  }
  addEdges([edge])
  markDirty()
}

function onNodeClick(payload: { node: Node<FlowNodeData> }) {
  selectedNodeId.value = payload.node.id
  selectedEdgeId.value = null
  showFlowSettings.value = false
}

/**
 * 快照页的节点配置面板里点了某一次执行：交给宿主切到那条运行会话并打开
 * 这次执行的节点视图。必须带上 execId（同一步多轮执行是不同会话）。
 */
function onOpenExecution(ex: NodeExecution) {
  const run = snapshotRunDetail.value
  const node = selectedNodeData.value
  if (!run?.sessionId || !node || !ex.execId) return
  emit('open-exec', {
    sessionId: run.sessionId,
    nodeId: node.id,
    name: node.name || ex.nodeId,
    execId: ex.execId,
  })
}

function onEdgeClick(payload: { edge: Edge }) {
  selectedEdgeId.value = payload.edge.id
  selectedNodeId.value = null
  showFlowSettings.value = false
}

function clearSelection() {
  selectedNodeId.value = null
  selectedEdgeId.value = null
  showFlowSettings.value = false
  // 点空白处收起：手动拉出的空面板也一并收回去。
  inspectorPinned.value = false
}

function onNodeMoved() {
  markDirty()
}

function onEdgeChanged() {
  edgeEditTick.value++
  markDirty()
}


const confirmDeleteText = computed(() =>
  selectedEdgeId.value
    ? t('workflow.edge.deleteConfirm')
    : t('workflow.node.deleteConfirm', { name: selectedNodeData.value?.name || '' }),
)

async function deleteSelected() {
  if (locked.value) return
  if (!selectedNodeId.value && !selectedEdgeId.value) return
  const ok = await dialog.confirm(confirmDeleteText.value, {
    title: selectedEdgeId.value ? t('workflow.edge.deleteTitle') : t('workflow.node.deleteTitle'),
    confirmText: t('common.delete'),
    cancelText: t('common.cancel'),
    dangerous: true,
  })
  if (!ok) return
  applyDeleteSelected()
}

function applyDeleteSelected() {
  if (selectedEdgeId.value) {
    removeEdges([selectedEdgeId.value])
    selectedEdgeId.value = null
  } else if (selectedNodeId.value) {
    removeNodes([selectedNodeId.value])
    selectedNodeId.value = null
  }
  markDirty()
}

function onKeydown(e: KeyboardEvent) {
  // 页签用 v-show 常驻挂载：切到别的页签时画布还在，不能让后台上画布的快捷键继续生效。
  if (!panelActive.value) return
  // Ctrl/Cmd+S 保存：与头部保存按钮同一条路径，只在这个页签可见时接管，
  // 免得在别的页面按 Ctrl+S 弹出浏览器的「网页另存为」。
  if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 's') {
    // 确认框或任意抽屉（提示词抽屉是 CodeEditorModal → BottomSheet 的 pushDrawer）
    // 开着时不能保存画布：抽屉里的草稿还没提交，保存出去的是一份不含草稿的图。
    if (dialog.state.value.visible || hasOpenDrawer.value) return
    e.preventDefault()
    if (!locked.value && dirty.value) void save()
    return
  }
  if (locked.value) return
  // Ctrl/Cmd+Z 撤销；Ctrl/Cmd+Shift+Z 或 Ctrl+Y 重做。焦点在输入框 / 提示词
  // 编辑器里时不管，让浏览器自己撤文字。
  const key = e.key.toLowerCase()
  if ((e.ctrlKey || e.metaKey) && !e.altKey && (key === 'z' || key === 'y')) {
    if (isEditableKeyTarget(e.target)) return
    if (dialog.state.value.visible || hasOpenDrawer.value) return
    e.preventDefault()
    if (key === 'y' || e.shiftKey) redoEdit()
    else undoEdit()
    return
  }
  // 删除/退格键只在该敲「删节点」的时候算数：焦点在输入框 / 代码编辑器（CodeMirror
  // 的 contenteditable）里时，退格是删字，绝不能拿去删节点；有确认框或抽屉开着
  // 时同理（抽屉里的编辑器文字流回 window 监听时 target 常常已经不是输入框本身）。
  if ((e.key === 'Delete' || e.key === 'Backspace') && (selectedNodeId.value || selectedEdgeId.value)) {
    if (isEditableKeyTarget(e.target)) return
    if (dialog.state.value.visible || hasOpenDrawer.value) return
    e.preventDefault()
    deleteSelected()
  }
}

/** 键盘事件的目标是不是「正在输入文字」的控件：输入框 / 文本域 / 下拉框 / 任何可编辑区。 */
function isEditableKeyTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el) return false
  const tag = el.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  // CodeMirror 把焦点放在 .cm-content（contenteditable）上；jsdom 没有
  // isContentEditable 属性，所以还要认 closest('.cm-content')。
  if (el.isContentEditable) return true
  return !!(el.closest && el.closest('.cm-content'))
}

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  unregisterIssuesBack()
  offRunUpdates()
  clearTimeout(snapshotRefreshTimer)
  clearTimeout(fitTimer)
  clearTimeout(historyTimer)
  ro?.disconnect()
})

// ── Validation ──
// 检查只有服务端一份（checkWorkflow）：画布不再自己算一份再合并，避免两边
// 措辞/条数不一致（多入口曾因此显示成 3 行）。有未保存修改时把当前图 POST
// 过去查；没改过就查库里保存的那份。
function applyIssueMarks(list: CheckIssue[]) {
  const nErr: Record<string, string> = {}
  const eErr: Record<string, string> = {}
  for (const it of list) {
    if (it.nodeId && !nErr[it.nodeId]) nErr[it.nodeId] = it.message
    if (it.edgeId && !eErr[it.edgeId]) eErr[it.edgeId] = it.message
  }
  nodeErrors.value = nErr
  edgeErrors.value = eErr
  // Paint the marks onto the live nodes/edges so the canvas can show them.
  for (const n of nodes.value) {
    if (!n.data) continue
    ;(n.data as FlowNodeData & { errorText?: string }).errorText = nErr[n.id]
  }
  for (const e of edges.value) {
    ;(e.data as WorkflowEdge & { errorText?: string }).errorText = eErr[e.id]
  }
}

async function refreshIssues() {
  let list: CheckIssue[] = []
  try {
    list = await checkWorkflow(props.workflowId, dirty.value ? currentGraph.value : undefined)
  } catch (err) {
    appLog.w(TAG, 'check failed', err)
  }
  issues.value = list
  applyIssueMarks(list)
}

/**
 * 检查清单就展开在画布顶部的横幅里（不另起浮层）：这是画布里的一个可折叠
 * 区域，所以返回键的语义不变——有展开的清单时先收起它，再按一次才离开画布。
 *
 * Unregistered on unmount: the canvas is remounted per workflow / per snapshot
 * (`:key` in WorkflowTab), and a leaked `inFlow` handler would outrank the
 * page-level one and swallow a press on a ref nobody is rendering any more.
 */
const unregisterIssuesBack = registerBackHandler({
  id: 'workflow-issues',
  canGoBack: () => panelActive.value && issuesExpanded.value,
  goBack: () => { issuesExpanded.value = false },
  tier: 'inFlow',
})

async function toggleIssues() {
  if (issuesExpanded.value) {
    issuesExpanded.value = false
    return
  }
  await refreshIssues()
  if (issues.value.length === 0) {
    // 没有问题时横幅根本不渲染（没什么可展开的），给一句 toast 作反馈。
    toast.show(t('workflow.check.ok'), { type: 'success', icon: 'success', duration: 2000 })
    return
  }
  issuesExpanded.value = true
}

function locateIssue(issue: CheckIssue) {
  issuesExpanded.value = false
  if (issue.nodeId) {
    selectedNodeId.value = issue.nodeId
    selectedEdgeId.value = null
    fitView({ nodes: [issue.nodeId], padding: 1.4, duration: 250 })
  } else if (issue.edgeId) {
    selectedEdgeId.value = issue.edgeId
    selectedNodeId.value = null
  }
}

// ── Save / run ──
async function save(): Promise<boolean> {
  if (saving.value || locked.value) return false
  const trimmedName = name.value.trim()
  if (!trimmedName) {
    // 空名不能把占位文案（`workflow.list.namePlaceholder`）当成真名落库。
    toast.show(t('kb.nameRequired'), { type: 'error', icon: 'error' })
    return false
  }
  saving.value = true
  try {
    const detail = await saveWorkflow(props.workflowId, {
      name: trimmedName,
      description: description.value,
      scope: scope.value,
      graph: currentGraph.value,
    })
    workflowUsesInput.value = detail?.usesInput === true
    savedGraphSnapshot = saveableSnapshot()
    dirty.value = false
    // 保存成功也可能带着问题（半成品能存）：以服务端返回的权威清单为准，
    // 有问题就在横幅里展开，一眼看到还要改什么。
    issues.value = detail?.issues ?? []
    applyIssueMarks(issues.value)
    if (issues.value.length > 0) issuesExpanded.value = true
    return true
  } catch (err) {
    const list = issuesFromError(err)
    appLog.w(TAG, 'save rejected', err)
    issues.value = list
    applyIssueMarks(list)
    issuesExpanded.value = true
    return false
  } finally {
    saving.value = false
  }
}

const starting = ref(false)

/**
 * 点「运行」：流程里有节点用到 `{{input}}` 时先弹窗填本次输入（留空 = 不填），
 * 填好带进创建请求直接开跑；没用到 input 的流程不弹窗，直接开始。
 *
 * 弹窗在保存之后才弹：保存返回的详情带最新的 usesInput（刚在画布上给节点
 * 加上的 `{{input}}` 不该被旧标记漏掉）。
 */
async function startRunNow() {
  if (starting.value) return
  await refreshIssues()
  if (!canRun.value) {
    await showRunBlockedDialog()
    return
  }
  if (dirty.value && !(await save())) return
  // 保存后才拿到权威清单（本地检查漏了悬空边、变量引用这类问题）：
  // 半成品照样存下来了，但运行前要拦。
  if (!canRun.value) {
    await showRunBlockedDialog()
    return
  }
  const input = await askWorkflowRunInput(workflowUsesInput.value)
  if (input === null) return
  starting.value = true
  try {
    const { sessionId } = await startRun(props.workflowId, input)
    dirty.value = false
    emit('run-started', sessionId)
  } catch (err) {
    appLog.w(TAG, 'start run failed', err)
  } finally {
    starting.value = false
  }
}

async function renameFromCanvas() {
  if (locked.value) return
  const opts = buildWorkflowRenamePromptOptions({
    currentName: name.value,
    summaryConfigured: isSummaryModelConfigured(serverConfig.value, 'auto_rename'),
    labels: {
      title: t('common.rename'),
      placeholder: t('workflow.list.namePlaceholder'),
      confirmText: t('common.save'),
      cancelText: t('common.cancel'),
      generateText: t('workflow.list.generateName'),
    },
    generate: () => generateWorkflowName(props.workflowId),
    onError: (err) => {
      if (err) appLog.w(TAG, 'generate workflow name failed', err)
      toast.show(t('workflow.list.generateFailed'), { type: 'error', icon: 'error', duration: 3000 })
    },
  })
  const next = await dialog.prompt(t('workflow.list.renamePrompt'), opts)
  if (!next || !next.trim() || next.trim() === name.value) return
  name.value = next.trim()
}

async function refreshCanvas() {
  if (dirty.value && !locked.value) {
    const ok = await dialog.confirm(t('workflow.canvas.refreshDirtyConfirm'), {
      title: t('workflow.canvas.refresh'),
      confirmText: t('workflow.canvas.refresh'),
      cancelText: t('common.cancel'),
      dangerous: true,
    })
    if (!ok) return
  }
  await load()
}

/**
 * 「自动重排」：按服务端的竖向排版（internal/plugin/workflow/layout.go）把当前
 * 图的节点重新摆一遍。只动坐标，不改结构；算未保存修改（保存后才落库），可以撤销。
 * 排版算法只有服务端一份，这里只负责发当前图、把坐标摆上去。
 */
async function relayoutVertical() {
  if (locked.value || relayoutBusy.value) return
  relayoutBusy.value = true
  try {
    const pos = await layoutWorkflow(props.workflowId, currentGraph.value)
    for (const n of nodes.value) {
      const p = pos[n.id]
      if (p) n.position = { x: p.x, y: p.y }
    }
    markDirty()
    void nextTick(() => fitView({ padding: 0.2 }))
  } catch (err) {
    appLog.w(TAG, 'relayout workflow failed', err)
    toast.show(t('workflow.canvas.relayoutFailed'), { type: 'error', icon: 'error', duration: 3000 })
  } finally {
    relayoutBusy.value = false
  }
}

// ── Leave guard ──
// Three-way save / discard / cancel goes through the shared confirm dialog's
// `extraText` slot (the second destructive action behind a two-step click) —
// the same shape the file editors use, instead of a ModalDialog with a header
// and footer for one line of text.
/**
 * 「能不能离开这个画布」的三选一守卫：有未保存修改时弹「保存 / 放弃 / 取消」。
 * 返回 true = 可以走（没改过、已保存、或用户选了放弃），false = 用户取消。
 * 离开（返回列表）与去快照页（画布会被卸载）共用同一个框、同一个判断。
 */
async function confirmLeave(): Promise<boolean> {
  // 快照页永远没有未保存修改（只读），直接放行。
  if (snapshotMode.value || !dirty.value || locked.value) return true
  const choice = await dialog.confirm(t('workflow.canvas.unsavedDesc'), {
    title: t('workflow.canvas.unsavedTitle'),
    confirmText: t('common.save'),
    cancelText: t('common.cancel'),
    extraText: t('workflow.canvas.discard'),
    extraPrimedText: t('common.confirm'),
    onExtraAction: () => {
      suppressDirty = true
      dirty.value = false
    },
  })
  if (choice === true) return await save()
  return choice === null
}

async function requestBack() {
  if (await confirmLeave()) emit('back')
}

// ── Drag & drop from the palette (future-proof; the rail today is click-only) ──
function onDrop(e: DragEvent) {
  const type = e.dataTransfer?.getData('application/workflow-node')
  if (type === 'agent') addNode()
}

// 返回箭头的动作交给宿主（WorkflowTab）的返回处理复用：内滑返回和点箭头走同一套
// 「有未保存修改先问保存/放弃」的离开守卫。
defineExpose({ requestBack, confirmLeave })
</script>

<template>
  <div class="wf-canvas-shell">
    <!-- Header：名称区（动态占用，有最小值）+ 右侧工具栏（ActionBar 图标行）。
         工具栏只留左边一条竖线做分隔：名称被压到最短时，两边仍是
         「文字标题 | 工具栏」两块，中间没有别的框和底色。 -->
    <div class="wf-canvas-header">
      <button class="wf-icon-btn" :title="t('common.back')" :aria-label="t('common.back')" data-action="workflow-back" @click="requestBack" v-tip>
        <ArrowLeft :size="16" />
      </button>
      <!-- Same stacked-agent preview as the group chat header: the agents this
           flow's graph uses, recomputed live as nodes are added/removed. -->
      <WorkflowAvatarStack :agentIds="graphAgentIds" size="md" />
      <button
        v-if="!snapshotMode"
        class="wf-name-btn"
        :disabled="locked"
        :title="t('workflow.list.renamePrompt')"
        @click="renameFromCanvas"
      >
        <span class="wf-name-text">{{ name || t('workflow.list.namePlaceholder') }}</span>
        <Pencil v-if="!locked" :size="12" />
      </button>
      <span v-else class="wf-snapshot-name" :title="name">{{ name }}</span>
      <span v-if="snapshotMode && snapshotRun" class="wf-snapshot-badge" data-role="workflow-snapshot-badge">
        {{ t('workflow.snapshot.badge', { time: formatRelativeTime(snapshotRun.startedAt) }) }}
      </span>
      <span v-if="dirty" class="wf-dirty-dot" :title="t('workflow.canvas.unsaved')" v-tip></span>

      <div class="wf-header-toolbar">
        <ActionBar class="wf-header-actions" mode="menu" align="end" size="header" v-tip>
          <!-- 只读横幅是 ActionBar 的「非按钮子元素」：放在栏里而不是栏外，
             这样它永远紧贴着按钮（栏右侧对齐），不会在栏变宽后漂到左边。
             ActionBar 量宽时会把非按钮子元素钉在原宽并从可用宽度里扣掉。 -->
          <span v-if="appOwned" class="wf-run-banner" :title="t('workflow.canvas.appReadonlyHint')">{{ t('workflow.canvas.appReadonly') }}</span>
          <span v-if="snapshotMode" class="wf-run-banner" :title="t('workflow.snapshot.readonlyHint')">{{ t('workflow.snapshot.readonly') }}</span>
          <button
            v-if="!snapshotMode"
            type="button"
            data-action="workflow-refresh"
            :title="t('workflow.canvas.refresh')"
            :aria-label="t('workflow.canvas.refresh')"
            @click="refreshCanvas"
          >
            <RefreshCw :size="14" />
          </button>
          <button
            v-if="!snapshotMode"
            type="button"
            data-action="workflow-relayout"
            :disabled="locked || relayoutBusy"
            :title="t('workflow.canvas.relayout')"
            :aria-label="t('workflow.canvas.relayout')"
            @click="relayoutVertical"
          >
            <Wand2 :size="14" />
          </button>
          <button
            v-if="!snapshotMode"
            type="button"
            :class="{ active: showSnapshots }"
            data-action="workflow-snapshots"
            :aria-pressed="showSnapshots"
            :title="t('workflow.snapshot.title')"
            :aria-label="t('workflow.snapshot.title')"
            @click="showSnapshots = !showSnapshots"
          >
            <History :size="14" />
          </button>
          <!-- 快照页也能看流程配置（只读）：面板里的控件被 locked 锁住，
               作用域行在快照页隐藏（快照里没有作用域数据）。 -->
          <button
            type="button"
            :class="{ active: showFlowSettings }"
            data-action="workflow-flow-settings"
            :disabled="appOwned"
            :aria-pressed="showFlowSettings"
            :title="t('workflow.settings.title')"
            :aria-label="t('workflow.settings.title')"
            @click="toggleFlowSettings"
          >
            <Settings :size="14" />
          </button>
          <template v-if="!appOwned && !snapshotMode">
            <button
              type="button"
              data-action="workflow-check"
              :disabled="saving"
              :title="issueCount ? `${t('workflow.check.button')} (${issueCount})` : t('workflow.check.button')"
              :aria-label="t('workflow.check.button')"
              @click="toggleIssues"
            >
              <ListChecks :size="14" />
            </button>
            <button
              v-if="!appOwned"
              type="button"
              data-action="workflow-save"
              :disabled="saving || !dirty"
              :title="saving ? t('workflow.canvas.saving') : t('common.save')"
              :aria-label="t('common.save')"
              @click="save"
            >
              <Save :size="14" />
            </button>
            <button
              type="button"
              class="is-primary"
              data-action="workflow-run"
              :data-menu-label="t('workflow.canvas.run')"
              :disabled="saving"
              :title="runBlockedHint || t('workflow.canvas.run')"
              :aria-label="t('workflow.canvas.run')"
              @click="startRunNow"
            >
              <Play :size="14" />
            </button>
          </template>
        </ActionBar>
      </div>
    </div>

    <PanelSkeleton v-if="loading && nodes.length === 0 && edges.length === 0" class="wf-canvas-loading" variant="text" :rows="10" :label="t('common.loading')" />
    <div v-else-if="loadError" class="wf-canvas-error">
      <span>{{ t('workflow.canvas.loadFailed') }}</span>
      <button class="wf-btn" @click="load">{{ t('common.retry') }}</button>
    </div>

    <div v-else class="wf-canvas-body" ref="bodyEl">
      <!-- 问题横幅：这条流程能保存、但不能运行。点一下在横幅内联展开清单
           （可收缩），不另起浮层；点某一条跳到对应节点。 -->
      <div
        v-if="!snapshotMode && issueCount > 0"
        class="wf-pending-banner"
        :class="{ 'is-expanded': issuesExpanded }"
        data-role="workflow-pending-banner"
      >
        <button
          type="button"
          class="wf-pending-banner-head"
          data-action="workflow-pending-banner"
          :aria-expanded="issuesExpanded"
          @click="toggleIssues"
        >
          <AlertTriangle :size="14" />
          <span class="wf-pending-banner-text">{{ t('workflow.canvas.pendingBanner', { n: issueCount }) }} · {{ blockingIssues[0]?.message }}</span>
          <!-- 展开 / 收起用箭头图标（跟运行总览里的折叠箭头同一套），文字只进悬停提示。 -->
          <span class="wf-pending-banner-toggle" :title="issuesExpanded ? t('workflow.check.collapse') : t('workflow.check.title')" :aria-label="issuesExpanded ? t('workflow.check.collapse') : t('workflow.check.title')">
            <ChevronUp v-if="issuesExpanded" :size="14" />
            <ChevronDown v-else :size="14" />
          </span>
        </button>
        <div v-if="issuesExpanded" class="wf-pending-issues" data-role="workflow-issues">
          <button
            v-for="(issue, i) in issues"
            :key="i"
            type="button"
            class="wf-issue-item"
            :data-kind="issue.kind || 'structure'"
            @click="locateIssue(issue)"
          >
            <span class="wf-issue-badge" :data-kind="issue.kind || 'structure'">{{ issue.kind === 'config' ? t('workflow.check.config') : t('workflow.check.structure') }}</span>
            <span class="wf-issue-msg">{{ issue.message }}</span>
          </button>
        </div>
      </div>
      <WorkflowSnapshotPanel
        v-if="showSnapshots && !snapshotMode"
        :workflow-id="workflowId"
        @close="showSnapshots = false"
        @open-snapshot="(p) => { showSnapshots = false; emit('open-snapshot', p) }"
      />
      <!-- 创建节点：画布左上角的圆形加号悬浮按钮，点一下直接在画布中央加一个专家节点。 -->
      <button
        type="button"
        class="wf-add-fab"
        data-action="workflow-add-node"
        :disabled="locked"
        :title="t('workflow.node.add')"
        :aria-label="t('workflow.node.add')"
        v-tip
        @click.stop="addNode()"
      >
        <Plus :size="16" />
      </button>

      <div ref="hostEl" class="wf-vueflow-host" @drop="onDrop" @dragover.prevent>
        <VueFlow
          v-model:nodes="nodes"
          v-model:edges="edges"
          :node-types="nodeTypes"
          :edge-types="edgeTypes"
          :nodes-draggable="!locked"
          :nodes-connectable="!locked"
          :edges-updatable="false"
          :elements-selectable="true"
          :delete-key-code="null"
          :min-zoom="0.2"
          :max-zoom="2"
          :is-valid-connection="isValidConnection"
          class="wf-vueflow"
          @connect="onConnect"
          @node-click="onNodeClick"
          @edge-click="onEdgeClick"
          @pane-click="clearSelection"
          @node-drag-stop="onNodeMoved"
        >
          <Background :gap="18" :size="1" />
          <Controls position="bottom-right" :show-interactive="false">
            <ControlButton
              class="wf-minimap-toggle"
              :class="{ active: showMinimap }"
              :title="showMinimap ? t('workflow.canvas.hideMinimap') : t('workflow.canvas.showMinimap')"
              :aria-label="showMinimap ? t('workflow.canvas.hideMinimap') : t('workflow.canvas.showMinimap')"
              :aria-pressed="showMinimap"
              data-action="workflow-minimap-toggle"
              @click="showMinimap = !showMinimap"
            >
              <MapIcon :size="12" />
            </ControlButton>
          </Controls>
          <MiniMap
            v-if="showMinimap"
            class="wf-minimap"
            position="bottom-right"
            :width="180"
            :height="120"
            pannable
          />
        </VueFlow>
      </div>

      <!-- 宽屏：画布与面板之间的分隔条（可拖拽调宽）。 -->
      <SplitDivider
        v-if="wide.isWideScreen.value && showInspector"
        orientation="horizontal"
        :title="t('common.dragToResize')"
        @dragmove="onInspectorDrag"
      />

      <!-- 未选中任何节点/连线时右侧面板收起来，画布占满。边缘留一个小把手，
           想手工打开空面板看提示时可以拉出来。 -->
      <button
        v-if="wide.isWideScreen.value && !showInspector"
        type="button"
        class="wf-inspector-expand"
        data-action="workflow-inspector-open"
        :title="t('workflow.canvas.openInspector')"
        :aria-label="t('workflow.canvas.openInspector')"
        @click="inspectorPinned = true"
      >
        <SlidersHorizontal :size="14" />
      </button>

      <!-- 窄屏（浮层）：面板左边同样有一条可拖拽的分隔条，贴着面板实际宽度走。 -->
      <SplitDivider
        v-if="!wide.isWideScreen.value && inspectorOpen"
        class="wf-inspector-divider is-overlay"
        orientation="horizontal"
        :title="t('common.dragToResize')"
        :style="{ right: `min(${inspectorWidth}px, 90%)` }"
        @dragmove="onInspectorDrag"
      />

      <!-- 宽屏：选中或手动展开时才占一列；窄屏（手机）：只有选中或打开流程设置时
           以覆盖层出现，否则会把画布挤成 0 宽。 -->
      <div
        v-if="inspectorOpen"
        class="wf-inspector-slot"
        :class="{ 'is-overlay': !wide.isWideScreen.value }"
        :style="{ width: wide.isWideScreen.value ? `${inspectorWidth}px` : `min(${inspectorWidth}px, 90%)` }"
      >
        <button
          v-if="!wide.isWideScreen.value && !showFlowSettings"
          class="wf-inspector-overlay-close"
          :title="t('common.close')"
          @click="clearSelection"
        >
          <X :size="15" />
        </button>
        <FlowSettingsPanel
          v-if="showFlowSettings"
          :settings="flowSettings"
          :readonly="locked"
          :scope="scope"
          :hide-scope="snapshotMode"
          @change="markDirty"
          @toggle-scope="toggleScope"
          @close="showFlowSettings = false"
        />
        <EdgeInspector
          v-else-if="selectedEdge"
          :edge="selectedEdge"
          :from-name="nodeName(selectedEdge.from)"
          :to-name="nodeName(selectedEdge.to)"
          :is-back-edge="isBackEdge(selectedEdge)"
          :readonly="locked"
          :default-max-loops="flowDefaultMaxLoops"
          @delete="deleteSelected"
          @change="onEdgeChanged"
        />
        <NodeInspector
          v-else-if="selectedNodeData"
          :node="selectedNodeData"
          :prev-nodes="prevNodes"
          :readonly="locked"
          :run-status="selectedNodeData.runStatus"
          :default-timeout-sec="flowDefaultTimeoutSec"
          :executions="selectedNodeExecutions"
          :exec-run="snapshotRunDetail"
          @delete="deleteSelected"
          @open-exec="onOpenExecution"
        />
        <div v-else class="wf-inspector-empty">
          <p class="wf-inspector-empty-text">{{ t('workflow.canvas.selectHint') }}</p>
          <button
            v-if="wide.isWideScreen.value"
            type="button"
            class="wf-inspector-collapse"
            @click="closeInspector"
          >
            {{ t('workflow.canvas.hideInspector') }}
          </button>
        </div>
      </div>
    </div>

  </div>
</template>

<style scoped>
.wf-canvas-shell {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

/* 和列表页、任务面板同一条 36dp 横条：高度 / 左右内缩 / 底色 / 分隔线一致，
   否则从列表进画布时头部会突然变矮、变透明。 */
.wf-canvas-header {
  /* 头部底色是 --bg-primary，头像堆叠的透明分隔环跟着它走。 */
  --avatar-ring: var(--bg-primary);
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  flex: none;
}

.wf-icon-btn {
  flex: none;
  border: none;
  background: none;
  color: var(--text-secondary);
  cursor: pointer;
  padding: 2px;
}

.wf-name-btn {
  /* 宽度跟名称走：占多少内容就多宽，不再固定 220dp。空间不够时由
     flex-shrink 压到 min-width 为止，再长就省略号。 */
  flex: 0 1 auto;
  min-width: calc(80 * var(--dp));
  max-width: 100%;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  padding: calc(3 * var(--dp)) var(--space-2);
  cursor: pointer;
}

.wf-name-btn:hover:not(:disabled),
.wf-name-btn:focus-visible {
  border-color: var(--border-color);
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
  outline: none;
}

.wf-name-btn:disabled {
  cursor: default;
}

.wf-name-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-name-btn > svg {
  flex: none;
  color: var(--text-secondary);
}

/* 快照页头部：流程名只读文本 + 「快照 · 时间」小徽标（与只读横幅同一组位置）。 */
.wf-snapshot-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.wf-snapshot-badge {
  flex: none;
  padding: 1px 6px;
  border: 1px solid var(--border-color);
  border-radius: 999px;
  font-size: calc(10 * var(--dp));
  line-height: 1.5;
  color: var(--text-secondary);
  background: var(--bg-secondary);
  white-space: nowrap;
}

.wf-dirty-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--accent-color);
  flex: none;
}

/* 右侧工具栏：只有左边一条竖线做分隔，不再有外框 / 底色 / 圆角。
   `align-self: stretch` 让这条线撑满整条 header 的高度。

   `flex: 1 1 auto`（不是 `0 1 auto`）：工具栏必须跟着容器一起变宽。
   写成 `0 1 auto` 时，拉窄 → ActionBar 折叠 → 工具栏的内容宽度缩到只剩
   「一个按钮 + 更多」→ 工具栏自己也缩到那么宽；再拉宽时它不长回去，
   ActionBar 永远量到折叠后的那点宽度，按钮就再也回不来了。 */
.wf-header-toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-left: auto;
  flex: 1 1 auto;
  min-width: 0;
  align-self: stretch;
  padding-left: var(--space-3);
  border-left: 1px solid var(--border-color);
}

.wf-header-actions {
  flex: 1 1 auto;
  min-width: 0;
}

.wf-run-banner {
  font-size: var(--font-size-xs);
  color: var(--color-warning, #e08a00);
  white-space: nowrap;
  flex: none;
}

.wf-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: calc(4 * var(--dp)) var(--space-3);
  cursor: pointer;
}

.wf-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
}

.wf-btn:disabled {
  opacity: 0.5;
  cursor: default;
}

.wf-btn-primary {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}

.wf-btn-primary:hover:not(:disabled) {
  background: var(--accent-hover, var(--accent-color));
  border-color: var(--accent-hover, var(--accent-color));
}

.wf-badge-count {
  background: var(--color-danger, #d33);
  color: #fff;
  border-radius: var(--radius-full);
  font-size: calc(9 * var(--dp));
  padding: 0 4px;
  line-height: 1.5;
}

.wf-canvas-loading {
  flex: 1;
  padding: var(--space-4);
}

.wf-canvas-error {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-8);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.wf-canvas-body {
  flex: 1;
  min-height: 0;
  display: flex;
  position: relative;
}

/* 问题横幅：贴在画布顶部居中，浮在画布之上，不挤占画布宽度。
   收起时是一颗胶囊（只写「还不能运行 · N 个问题待处理 · 第一条」）；
   点一下就地展开完整清单，再点收起——不另起浮层。 */
.wf-pending-banner {
  position: absolute;
  top: var(--space-2);
  left: 50%;
  transform: translateX(-50%);
  z-index: 5;
  display: flex;
  flex-direction: column;
  max-width: calc(100% - 2 * var(--space-4));
  border: 1px solid color-mix(in srgb, var(--color-warning, #e08a00) 45%, var(--border-color));
  border-radius: var(--radius-full, 999px);
  background: color-mix(in srgb, var(--color-warning, #e08a00) 12%, var(--bg-secondary));
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  box-shadow: var(--shadow-sm);
  overflow: hidden;
}

.wf-pending-banner.is-expanded {
  border-radius: var(--radius-md);
}

.wf-pending-banner-head {
  display: inline-flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  min-width: 0;
  padding: calc(5 * var(--dp)) var(--space-3);
  border: none;
  background: none;
  color: inherit;
  font-size: inherit;
  cursor: pointer;
}

.wf-pending-banner-head > svg {
  flex: none;
  color: var(--color-warning, #e08a00);
}

.wf-pending-banner-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-pending-banner-toggle {
  flex: none;
  display: inline-flex;
  align-items: center;
  color: var(--color-warning, #e08a00);
}

/* 展开的清单：横幅自己的下半截，行内滚动，最多占半屏高。 */
.wf-pending-issues {
  max-height: 40vh;
  overflow-y: auto;
  border-top: 1px solid color-mix(in srgb, var(--color-warning, #e08a00) 25%, var(--border-color));
  padding: var(--space-1) 0;
  background: var(--bg-secondary);
}

.wf-issue-item {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  width: 100%;
  border: none;
  background: none;
  text-align: left;
  padding: var(--space-1) var(--space-3);
  cursor: pointer;
  color: var(--text-primary);
  font-size: var(--font-size-xs);
}

.wf-issue-item:hover {
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
}

.wf-issue-badge {
  flex: none;
  font-size: calc(9 * var(--dp));
  padding: 0 4px;
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-primary) 10%, transparent);
  color: var(--text-muted);
}

.wf-issue-item[data-kind='structure'] .wf-issue-badge {
  color: var(--color-danger, #d33);
}

.wf-issue-item[data-kind='config'] .wf-issue-badge {
  color: var(--color-warning, #e08a00);
}

.wf-issue-msg {
  line-height: 1.4;
}

.wf-vueflow-host {
  flex: 1;
  min-width: 0;
  position: relative;
  background: var(--bg-primary);
}

/* 画布左上角的圆形加号悬浮按钮。 */
.wf-add-fab {
  position: absolute;
  top: var(--space-3);
  left: var(--space-3);
  /* 只压住画布（.vue-flow 自成一层，z-index: 0），不能高过右侧配置面板：
     窄屏时面板是覆盖层（.wf-inspector-slot.is-overlay，z-index: 6），
     悬浮按钮要钻到它下面去，否则会盖在面板上。 */
  z-index: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-full);
  background: var(--accent-color);
  color: #fff;
  cursor: pointer;
  box-shadow: 0 4px 14px rgba(0, 0, 0, 0.25);
}

.wf-add-fab:hover:not(:disabled) {
  background: var(--accent-hover, var(--accent-color));
}

.wf-add-fab:disabled {
  opacity: 0.5;
  cursor: default;
}

.wf-vueflow {
  width: 100%;
  height: 100%;
}

.wf-inspector-slot {
  /* 宽度由内联样式给出（拖拽 SplitDivider 写入），默认与原来的 280dp 一致。
     不再画 border-left：分隔线由拖拽条自己画，留着会是双线。 */
  width: calc(280 * var(--dp));
  flex: none;
  background: var(--bg-secondary);
  min-height: 0;
  overflow: hidden;
  /* position: relative 只为了让 z-index 生效（static 元素上的 z-index 不起作用）：
     宽屏并排排布时面板也要压住画布上的悬浮按钮（.wf-add-fab 是 z-index: 1），
     左栏被压窄、面板挤到按钮上方时，按钮不能画到面板上。 */
  position: relative;
  z-index: 2;
}

.wf-inspector-slot.is-overlay {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  /* 宽度由内联样式给出（min(拖出来的宽度, 90%)），这里不再写死。 */
  z-index: 6;
  box-shadow: -8px 0 24px rgba(0, 0, 0, 0.22);
}

/* 窄屏浮层的拖拽条：绝对定位贴在面板左边缘（right 由内联样式给出）。
   宽度、悬停/拖拽的 2px 高亮全部沿用 SplitDivider 自己
   的几何（跟别处一模一样），这里只负责定位和层级——浮层要压住面板（6）。 */
.wf-inspector-divider.is-overlay {
  position: absolute;
  top: 0;
  bottom: 0;
  z-index: 7;
}

/* 右边缘的小把手：没选中节点/连线、面板收起来时贴在画布右边缘，点一下拉出空面板。 */
.wf-inspector-expand {
  position: absolute;
  top: 50%;
  right: 0;
  transform: translateY(-50%);
  z-index: 5;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(44 * var(--dp));
  padding: 0;
  border: 1px solid var(--border-color);
  border-right: none;
  border-radius: var(--radius-sm) 0 0 var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  cursor: pointer;
}

.wf-inspector-expand:hover {
  color: var(--text-primary);
  /* 不要 --bg-hover：那个值是半透明的 rgba，盖上去反而让实底按钮变透明。
     用「在面板底色上压 10% 文字色」的不透明叠色，36 个主题都有效。 */
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
}

.wf-inspector-overlay-close {
  position: absolute;
  top: 6px;
  right: 6px;
  z-index: 2;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-secondary);
  cursor: pointer;
}

.wf-inspector-empty {
  padding: var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.6;
}

.wf-inspector-empty-text {
  margin: 0 0 var(--space-3);
}

.wf-inspector-collapse {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  padding: calc(4 * var(--dp)) var(--space-3);
  cursor: pointer;
}

.wf-inspector-collapse:hover {
  color: var(--text-primary);
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-primary));
}

/* Vue Flow's dark surfaces come from CSS variables; keep node/edge chrome on
   the app's own tokens instead of the library's default greys. */
:deep(.vue-flow__controls) {
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
}

:deep(.vue-flow__controls-button) {
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
  fill: var(--text-secondary);
}

:deep(.wf-minimap-toggle.active) {
  color: var(--accent-color);
  fill: var(--accent-color);
}

/* 小地图贴在右下角控件那一列的左边、底边齐平：控件面板固定离边 15px，一列
   宽 26px + 左右边框 2px，再空一个 --space-2。 */
:deep(.wf-minimap.vue-flow__minimap) {
  margin: 0;
  right: calc(15px + 28px + var(--space-2));
  bottom: 15px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

:deep(.wf-minimap .vue-flow__minimap-node) {
  fill: var(--text-muted);
}

:deep(.wf-minimap .vue-flow__minimap-mask) {
  fill: color-mix(in srgb, var(--bg-primary) 62%, transparent);
}
</style>
