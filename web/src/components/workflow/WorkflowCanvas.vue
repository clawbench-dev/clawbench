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
 * Read-only: while the workflow has an active run the canvas refuses edits
 * (spec 12.3「运行中画布只读」). Run colours are not painted in the editor — a
 * run is read in its session panel; the editor only shows the saved graph.
 */
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueFlow, useVueFlow, type Connection, type Edge, type Node } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { Controls } from '@vue-flow/controls'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/controls/dist/style.css'
import { ArrowLeft, ListChecks, Maximize, Pencil, Play, RefreshCw, Save, X } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { appLog } from '@/utils/appLog'
import { getWideScreenState, toggleChatPane } from '@/composables/useWideScreenLayout'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { isSummaryModelConfigured } from '@/utils/aiSummaryModel'
import WorkflowNodeView from './WorkflowNode.vue'
import WorkflowEdgeView from './WorkflowEdge.vue'
import NodePalette from './NodePalette.vue'
import { buildWorkflowRenamePromptOptions } from './renamePrompt'
import NodeInspector from './NodeInspector.vue'
import EdgeInspector from './EdgeInspector.vue'
import IssuePanel from './IssuePanel.vue'
import {
  checkWorkflow,
  generateWorkflowName,
  getWorkflow,
  issuesFromError,
  listRuns,
  saveWorkflow,
  startRun,
  type CheckIssue,
  type WorkflowEdge,
  type WorkflowGraph,
  type NodeType,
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

const props = defineProps<{ workflowId: string }>()

const emit = defineEmits<{
  back: []
  'run-started': [sessionId: string]
  deleted: []
}>()

const { t } = useI18n()
const TAG = 'WorkflowCanvas'
const dialog = useDialog()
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
// 只在节点量到尺寸之后才 fit：fitView 对未测量的节点会静默不做事，而画布的
// 宽度还会因为「自动最大化」再变一次，所以由 ResizeObserver 兜住最后那次尺寸。
function tryFit() {
  if (!pendingFit) return
  const measured = getNodes.value.length > 0 && getNodes.value.every((n) => (n.dimensions?.width ?? 0) > 0)
  if (!measured) return
  pendingFit = false
  fitView({ padding: 0.2 })
}
onNodesInitialized(() => tryFit())
const hostEl = ref<HTMLElement | null>(null)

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
const loadError = ref(false)
const saving = ref(false)
const dirty = ref(false)
const readonly = ref(false)
/** 工作流级「自动同意审批」开关。 */
const autoApprove = ref(false)
/** 来自应用的工作流只读：能看、能检查、能运行，不能改（要改就复制一份）。 */
const appOwned = ref(false)
/** 编辑相关的锁定：运行中只读 或 来自应用。 */
const locked = computed(() => readonly.value || appOwned.value)
/** True while the in-place edits are programmatic (load / discard), so the
 *  deep watcher does not mark a freshly loaded graph as unsaved. */
let suppressDirty = false

const selectedNodeId = ref<string | null>(null)
const selectedEdgeId = ref<string | null>(null)
// 连线 data 对象不在 Vue 的深度追踪里（Vue Flow 内部持有），靠这个计数让
// currentGraph 重新取一次值、让未保存提示亮起来。
const edgeEditTick = ref(0)
const nodeErrors = ref<Record<string, string>>({})
const edgeErrors = ref<Record<string, string>>({})

const issues = ref<CheckIssue[]>([])
const issuesOpen = ref(false)
const checkBtn = ref<HTMLElement | null>(null)
const issuePanelTop = ref(0)
const issuePanelLeft = ref(0)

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
  if (d.when === undefined) d.when = 'success'
  if (d.default === undefined) d.default = false
  if (d.label === undefined) d.label = ''
  if (d.maxLoops === undefined) d.maxLoops = 3
  return d
})

/** The plain graph the server sees (see flowToGraphFromRefs for the cast). */
const currentGraph = computed((): WorkflowGraph => {
  void edgeEditTick.value
  return flowToGraphFromRefs(nodes, edges, autoApprove.value)
})


const upstreamAgents = computed(() => {
  if (!selectedNodeId.value) return []
  const anc = ancestorsOf(currentGraph.value, selectedNodeId.value)
  return currentGraph.value.nodes
    .filter((n) => n.type === 'agent' && anc.has(n.id))
    .map((n) => ({ id: n.id, name: n.name }))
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

function nodeName(id: string): string {
  return nodeNameById.value.get(id) || id
}

function isBackEdge(e: WorkflowEdge): boolean {
  const g: WorkflowGraph = currentGraph.value
  return computeIsBackEdge(g, e)
}

const issueCount = computed(() => issues.value.length)

const canRun = computed(() => {
  if (issues.value.length === 0) return true
  // Structure errors block a run outright; configuration gaps do too (spec 8.7).
  return false
})
/** Only a blocked run gets a title; a healthy one shows none (an "0 issue(s)" hint is noise). */
const runBlockedHint = computed(() => (canRun.value ? undefined : t('workflow.canvas.fixFirst', { n: issues.value.length })))

// ── Load ──
async function load() {
  loading.value = true
  loadError.value = false
  try {
    const detail = await getWorkflow(props.workflowId)
    name.value = detail.name
    description.value = detail.description
    autoApprove.value = !!detail.graph?.autoApprove
    appOwned.value = !!detail.sourceApp
    const flow = graphToFlow(detail.graph)
    suppressDirty = true
    nodes.value = flow.nodes
    edges.value = flow.edges
    await nextTick()
    suppressDirty = false
    dirty.value = false
    selectedNodeId.value = null
    selectedEdgeId.value = null
    nodeErrors.value = {}
    edgeErrors.value = {}
    await refreshIssues()
    await checkActiveRun()
    savedGraphSnapshot = saveableSnapshot()
    dirty.value = false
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

/** 运行中只读：该流程有未结束的运行。 */
async function checkActiveRun() {
  try {
    const runs = await listRuns({ workflowId: props.workflowId })
    readonly.value = runs.some((r) =>
      ['pending', 'running', 'waiting_input', 'waiting_approval', 'interrupted', 'paused'].includes(r.status),
    )
  } catch {
    readonly.value = false
  }
}

// 画布是「三栏编辑器」（节点面板 / 画布 / 属性面板），挤在默认宽度的左栏里
// 只剩三百来像素，fitView 会把整张图缩到看不清。进入画布时如果太窄就自动把
// 面板最大化（等同用户点标题栏的 □），返回列表时恢复。
const wide = getWideScreenState()
let autoMaximized = false
let fitTimer = 0
let runPollTimer = 0
let ro: ResizeObserver | null = null
onMounted(() => {
  void load()
  if (wide.isWideScreen.value && !wide.chatCollapsed.value && hostWidth() < 480) {
    toggleChatPane()
    autoMaximized = true
  }
  if (hostEl.value) {
    ro = new ResizeObserver(() => {
      if (!pendingFit) return
      clearTimeout(fitTimer)
      fitTimer = window.setTimeout(tryFit, 180)
    })
    ro.observe(hostEl.value)
  }
  // 运行停止/结束后画布要恢复可编辑：没有刷新按钮时用户只能退出重进。
  // 只读期间每 5 秒悄悄核对一次运行状态。
  runPollTimer = window.setInterval(() => {
    if (readonly.value) void checkActiveRun()
  }, 5000)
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
  return JSON.stringify({ name: name.value, description: description.value, graph: currentGraph.value })
}
watch(
  [currentGraph, name, description],
  () => {
    if (suppressDirty || loading.value) return
    if (saveableSnapshot() === savedGraphSnapshot) return
    dirty.value = true
  },
)

function markDirty() {
  if (!suppressDirty && !locked.value) dirty.value = true
}

// ── Node / edge operations ──
function addNode(type: NodeType) {
  if (locked.value) return
  const pos = screenToFlowCoordinate({ x: hostWidth() / 2, y: hostHeight() / 2 })
  const agentCount = currentGraph.value.nodes.filter((n) => n.type === 'agent').length
  const scriptCount = currentGraph.value.nodes.filter((n) => n.type === 'script').length
  const data = createNode(type, type === 'agent' ? agentCount + 1 : scriptCount + 1)
  const node: Node<FlowNodeData> = { id: data.id, type: 'workflowNode', position: { x: pos.x, y: pos.y }, data }
  addNodes([node])
  selectedNodeId.value = node.id
  selectedEdgeId.value = null
  markDirty()
}

function onConnect(conn: Connection) {
  if (locked.value || !conn.source || !conn.target) return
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
}

function onEdgeClick(payload: { edge: Edge }) {
  selectedEdgeId.value = payload.edge.id
  selectedNodeId.value = null
}

function clearSelection() {
  selectedNodeId.value = null
  selectedEdgeId.value = null
}

function onNodeMoved() {
  markDirty()
}

function onEdgeChanged() {
  edgeEditTick.value++
  markDirty()
}


const confirmDeleteOpen = ref(false)
const confirmDeleteText = computed(() =>
  selectedEdgeId.value
    ? t('workflow.edge.deleteTitle')
    : t('workflow.node.deleteConfirm', { name: selectedNodeData.value?.name || '' }),
)

function deleteSelected() {
  if (locked.value) return
  if (!selectedNodeId.value && !selectedEdgeId.value) return
  confirmDeleteOpen.value = true
}

function confirmDelete() {
  if (selectedEdgeId.value) {
    removeEdges([selectedEdgeId.value])
    selectedEdgeId.value = null
  } else if (selectedNodeId.value) {
    removeNodes([selectedNodeId.value])
    selectedNodeId.value = null
  }
  confirmDeleteOpen.value = false
  markDirty()
}

function onKeydown(e: KeyboardEvent) {
  if (locked.value) return
  const tag = (e.target as HTMLElement)?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  if ((e.key === 'Delete' || e.key === 'Backspace') && (selectedNodeId.value || selectedEdgeId.value)) {
    e.preventDefault()
    deleteSelected()
  }
}

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  clearTimeout(fitTimer)
  clearInterval(runPollTimer)
  ro?.disconnect()
  if (autoMaximized && wide.chatCollapsed.value) toggleChatPane()
})

// ── Validation ──
async function collectIssues(): Promise<CheckIssue[]> {
  const out: CheckIssue[] = []
  const graph = currentGraph.value
  const hasIncoming = new Set(graph.edges.map((e) => e.to))
  if (!graph.nodes.some((n) => !hasIncoming.has(n.id))) {
    out.push({ message: t('workflow.check.noEntry'), kind: 'structure' })
  }
  // Clientside structure checks let the error badges show before saving; the
  // server re-checks and returns the authoritative list on save/check.
  for (const n of graph.nodes) {
    if (n.type === 'agent') {
      if (!n.agentId) out.push({ nodeId: n.id, message: t('workflow.check.missingAgent', { name: n.name }), kind: 'config' })
      else if (!n.prompt?.trim()) out.push({ nodeId: n.id, message: t('workflow.check.missingPrompt', { name: n.name }), kind: 'config' })
    } else if (!n.script?.trim()) {
      out.push({ nodeId: n.id, message: t('workflow.check.missingScript', { name: n.name }), kind: 'config' })
    }
  }
  return out
}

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
  let server: CheckIssue[] = []
  if (!dirty.value) {
    try {
      server = await checkWorkflow(props.workflowId)
    } catch (err) {
      appLog.w(TAG, 'check failed', err)
    }
  }
  const local = await collectIssues()
  // Merge by (nodeId/edgeId + message) so the same gap from both sides is one row.
  const seen = new Set<string>()
  const merged: CheckIssue[] = []
  for (const it of [...local, ...server]) {
    const key = `${it.nodeId || it.edgeId || ''}|${it.message}`
    if (seen.has(key)) continue
    seen.add(key)
    merged.push(it)
  }
  issues.value = merged
  applyIssueMarks(merged)
}

function positionIssuePanel() {
  const el = checkBtn.value
  if (!el) return
  const r = el.getBoundingClientRect()
  issuePanelTop.value = r.bottom + 4
  issuePanelLeft.value = Math.max(8, Math.min(r.right - 280, window.innerWidth - 288))
}

async function toggleIssues() {
  if (issuesOpen.value) {
    issuesOpen.value = false
    return
  }
  await refreshIssues()
  positionIssuePanel()
  issuesOpen.value = true
}

function locateIssue(issue: CheckIssue) {
  issuesOpen.value = false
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
  saving.value = true
  try {
    await saveWorkflow(props.workflowId, {
      name: name.value.trim() || t('workflow.list.namePlaceholder'),
      description: description.value,
      graph: currentGraph.value,
    })
    savedGraphSnapshot = saveableSnapshot()
    dirty.value = false
    await refreshIssues()
    return true
  } catch (err) {
    const list = issuesFromError(err)
    appLog.w(TAG, 'save rejected', err)
    issues.value = list
    applyIssueMarks(list)
    issuesOpen.value = true
    await nextTick()
    positionIssuePanel()
    return false
  } finally {
    saving.value = false
  }
}

const starting = ref(false)

/**
 * 点「运行」直接开始：不再弹输入框。
 *
 * 工作流跑起来就是一条会话，入口节点会先开口问你要什么，输入是聊出来的，
 * 不是填表填出来的（规格 9.5.1）。不需要澄清的流程（第一步不是澄清节点）
 * 也就没有输入这回事，直接跑。
 */
async function startRunFromCanvas() {
  if (starting.value) return
  await refreshIssues()
  if (!canRun.value) {
    issuesOpen.value = true
    await nextTick()
    positionIssuePanel()
    return
  }
  if (dirty.value && !(await save())) return
  starting.value = true
  try {
    const { sessionId } = await startRun(props.workflowId, '')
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

// ── Leave guard ──
const leaveDialogOpen = ref(false)

function requestBack() {
  if (dirty.value && !locked.value) {
    leaveDialogOpen.value = true
    return
  }
  emit('back')
}

function cancelLeave() {
  leaveDialogOpen.value = false
}

function leaveWithoutSaving() {
  leaveDialogOpen.value = false
  suppressDirty = true
  dirty.value = false
  emit('back')
}

async function saveAndLeave() {
  if (await save()) {
    leaveDialogOpen.value = false
    emit('back')
  }
}

// ── Drag & drop from the palette (future-proof; the rail today is click-only) ──
function onDrop(e: DragEvent) {
  const type = e.dataTransfer?.getData('application/workflow-node')
  if (type === 'agent' || type === 'script') addNode(type as NodeType)
}
</script>

<template>
  <div class="wf-canvas-shell">
    <!-- Header -->
    <div class="wf-canvas-header">
      <button class="wf-icon-btn" :title="t('common.back')" data-action="workflow-back" @click="requestBack">
        <ArrowLeft :size="16" />
      </button>
      <button
        class="wf-name-btn"
        :disabled="locked"
        :title="t('workflow.list.renamePrompt')"
        @click="renameFromCanvas"
      >
        <span class="wf-name-text">{{ name || t('workflow.list.namePlaceholder') }}</span>
        <Pencil v-if="!locked" :size="12" />
      </button>
      <span v-if="dirty" class="wf-dirty-dot" :title="t('workflow.canvas.unsaved')"></span>

      <div class="wf-header-actions">
        <span v-if="readonly" class="wf-run-banner">{{ t('workflow.canvas.runReadonly') }}</span>
        <span v-else-if="appOwned" class="wf-run-banner" :title="t('workflow.canvas.appReadonlyHint')">{{ t('workflow.canvas.appReadonly') }}</span>
        <button class="wf-btn" data-action="workflow-refresh" :title="t('workflow.canvas.refresh')" @click="refreshCanvas">
          <RefreshCw :size="13" />
          <span>{{ t('workflow.canvas.refresh') }}</span>
        </button>
        <label v-if="!appOwned" class="wf-auto-approve" :title="t('workflow.canvas.autoApproveHint')">
          <input v-model="autoApprove" type="checkbox" :disabled="locked" data-role="workflow-auto-approve" />
          <span>{{ t('workflow.canvas.autoApprove') }}</span>
        </label>
        <template v-if="!readonly">
          <button ref="checkBtn" class="wf-btn" data-action="workflow-check" :disabled="saving" @click="toggleIssues">
            <ListChecks :size="13" />
            <span>{{ t('workflow.check.button') }}</span>
            <span v-if="issueCount" class="wf-badge-count">{{ issueCount }}</span>
          </button>
          <button v-if="!appOwned" class="wf-btn" data-action="workflow-save" :disabled="saving || !dirty" @click="save">
            <Save :size="13" />
            <span>{{ saving ? t('workflow.canvas.saving') : t('common.save') }}</span>
          </button>
          <button
            class="wf-btn wf-btn-primary"
            data-action="workflow-run"
            :disabled="saving"
            :title="runBlockedHint"
            @click="startRunFromCanvas"
          >
            <Play :size="13" />
            <span>{{ t('workflow.canvas.run') }}</span>
            <span v-if="!canRun" class="wf-badge-count">{{ issueCount }}</span>
          </button>
        </template>
      </div>
    </div>

    <PanelSkeleton v-if="loading" class="wf-canvas-loading" variant="text" :rows="10" :label="t('common.loading')" />
    <div v-else-if="loadError" class="wf-canvas-error">
      <span>{{ t('workflow.canvas.loadFailed') }}</span>
      <button class="wf-btn" @click="load">{{ t('common.retry') }}</button>
    </div>

    <div v-else class="wf-canvas-body">
      <NodePalette :readonly="locked" @add="addNode" />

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
          class="wf-vueflow"
          @connect="onConnect"
          @node-click="onNodeClick"
          @edge-click="onEdgeClick"
          @pane-click="clearSelection"
          @node-drag-stop="onNodeMoved"
        >
          <Background :gap="18" :size="1" />
          <Controls position="bottom-right" :show-interactive="false" />
        </VueFlow>
        <button class="wf-fit-btn" :title="t('workflow.canvas.fitView')" @click="fitView({ padding: 0.2 })">
          <Maximize :size="14" />
        </button>
      </div>

      <!-- 窄屏（手机）不给空属性面板留一列：它会把画布挤成 0 宽。选中节点后
           面板以覆盖层出现，画布仍占满。 -->
      <div
        v-if="wide.isWideScreen.value || selectedEdge || selectedNodeData"
        class="wf-inspector-slot"
        :class="{ 'is-overlay': !wide.isWideScreen.value }"
      >
        <button
          v-if="!wide.isWideScreen.value"
          class="wf-inspector-overlay-close"
          :title="t('common.close')"
          @click="clearSelection"
        >
          <X :size="15" />
        </button>
        <EdgeInspector
          v-if="selectedEdge"
          :edge="selectedEdge"
          :from-name="nodeName(selectedEdge.from)"
          :to-name="nodeName(selectedEdge.to)"
          :is-back-edge="isBackEdge(selectedEdge)"
          :readonly="locked"
          @delete="deleteSelected"
          @change="onEdgeChanged"
        />
        <NodeInspector
          v-else-if="selectedNodeData"
          :node="selectedNodeData"
          :upstream-agents="upstreamAgents"
          :prev-nodes="prevNodes"
          :readonly="locked"
          @delete="deleteSelected"
        />
        <div v-else class="wf-inspector-empty">{{ t('workflow.canvas.selectHint') }}</div>
      </div>
    </div>

    <IssuePanel
      :visible="issuesOpen"
      :issues="issues"
      :panel-top="issuePanelTop"
      :panel-left="issuePanelLeft"
      @close="issuesOpen = false"
      @locate="locateIssue"
    />

    <!-- Unsaved-changes guard -->
    <ModalDialog :open="leaveDialogOpen" :title="t('workflow.canvas.unsavedTitle')" @close="leaveDialogOpen = false">
      <p class="wf-dialog-text">{{ t('workflow.canvas.unsavedDesc') }}</p>
      <template #footer>
        <button class="fbtn" @click="cancelLeave">{{ t('common.cancel') }}</button>
        <button class="fbtn" data-action="workflow-discard" @click="leaveWithoutSaving">{{ t('workflow.canvas.discard') }}</button>
        <button class="fbtn fbtn-primary" data-action="workflow-save-leave" :disabled="saving" @click="saveAndLeave">{{ t('common.save') }}</button>
      </template>
    </ModalDialog>

    <ModalDialog :open="confirmDeleteOpen" :title="t('workflow.node.deleteTitle')" @close="confirmDeleteOpen = false">
      <p class="wf-dialog-text">{{ confirmDeleteText }}</p>
      <template #footer>
        <button class="fbtn" @click="confirmDeleteOpen = false">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-danger" data-action="workflow-delete-confirm" @click="confirmDelete">{{ t('common.delete') }}</button>
      </template>
    </ModalDialog>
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
  flex: 0 1 calc(220 * var(--dp));
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  padding: calc(3 * var(--dp)) var(--space-2);
  cursor: pointer;
}

.wf-name-btn:hover:not(:disabled),
.wf-name-btn:focus-visible {
  border-color: var(--border-color);
  background: var(--bg-hover);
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

.wf-dirty-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--accent-color);
  flex: none;
}

.wf-header-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-left: auto;
}

.wf-run-banner {
  font-size: var(--font-size-xs);
  color: var(--color-warning, #e08a00);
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
  background: var(--bg-hover);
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

.wf-vueflow-host {
  flex: 1;
  min-width: 0;
  position: relative;
  background: var(--bg-primary);
}

.wf-vueflow {
  width: 100%;
  height: 100%;
}

.wf-fit-btn {
  position: absolute;
  right: var(--space-3);
  bottom: calc(var(--space-3) + calc(90 * var(--dp)));
  z-index: 5;
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  padding: 4px;
  cursor: pointer;
}

.wf-inspector-slot {
  width: calc(280 * var(--dp));
  flex: none;
  border-left: 1px solid var(--border-color);
  background: var(--bg-secondary);
  min-height: 0;
  overflow: hidden;
}

.wf-inspector-slot.is-overlay {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: min(calc(320 * var(--dp)), 86%);
  z-index: 6;
  box-shadow: -8px 0 24px rgba(0, 0, 0, 0.22);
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

.wf-dialog-text {
  margin: 0;
  padding: var(--space-3) var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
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
</style>
