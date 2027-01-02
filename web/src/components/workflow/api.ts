/**
 * 工作流（workflow）的前端 API 层与类型。
 *
 * 规格见 `docs/plans/2026-12-09-workflow-design.md` 第 7、10、13 节。
 *
 * 所有组件只依赖这个模块，服务端字段有微调时只改这里。后端的 Go 类型在
 * `internal/plugin/workflow/types.go` / `store.go`，字段名以那边为准。
 */
import { apiDelete, apiGet, apiPatch, apiPost, apiPut } from '@/utils/api'

// ───────────────────────────── 图 ─────────────────────────────

export type NodeType = 'agent'
export type ConditionType = 'none' | 'prompt'

export interface WorkflowNode {
  id: string
  type: NodeType
  name: string
  x: number
  y: number
  // ── agent ──
  agentId?: string
  model?: string
  /** 本步骤的思考深度覆盖（空 = 跟智能体默认）。 */
  thinkingEffort?: string
  /** 本步骤的模式覆盖（空 = 跟智能体默认）。 */
  modeId?: string
  prompt?: string
  /** 节点级「允许提问」开关（缺省 = 开）。只在交互式运行下生效；无人值守一律不许提问。 */
  allowQuestion?: boolean
  /** 节点级「交接前问我」开关（缺省 = 关）。开着：交互式下 AI 写出交接卡后停下来等你点「提交到下一步」；无人值守不问。 */
  confirmBeforeHandoff?: boolean
  // ── 通用 ──
  /** 本步骤的单步超时（秒）。缺省 = 跟随流程默认（WorkflowGraph.defaultTimeoutSec → 1800）。 */
  timeoutSec?: number
}

export interface WorkflowCondition {
  type: ConditionType
  /** 条件提示词：用户写的白话条件。 */
  prompt?: string
}

export interface WorkflowEdge {
  id: string
  from: string
  to: string
  condition: WorkflowCondition
  label?: string
  /** 回边的循环上限（次）。缺省 = 跟随流程默认（WorkflowGraph.defaultMaxLoops → 3）。 */
  maxLoops?: number
}

export interface WorkflowGraph {
  version: number
  /** 工作流级「自动同意审批」开关。 */
  autoApprove?: boolean
  /** 流程级单次运行总时长上限（分钟）。缺省 = 用全局设置。 */
  runTimeoutMin?: number
  /** 流程级同时执行的步骤数上限。缺省 = 用全局设置。 */
  concurrency?: number
  /** 流程级默认单步超时（秒）。节点没填时用；缺省 = 1800。 */
  defaultTimeoutSec?: number
  /** 流程级默认循环上限（次）。回边没填时用；缺省 = 3。 */
  defaultMaxLoops?: number
  nodes: WorkflowNode[]
  edges: WorkflowEdge[]
}

/** 流程级配置（画布头部齿轮 → 右侧面板）。0/空 = 跟随全局设置。 */
export interface WorkflowGraphSettings {
  autoApprove?: boolean
  runTimeoutMin?: number
  concurrency?: number
  defaultTimeoutSec?: number
  defaultMaxLoops?: number
}

// ───────────────────────────── 运行 ─────────────────────────────

export type RunStatus =
  | 'running'
  | 'paused'
  | 'succeeded'
  | 'cancelled'

export type NodeStatus =
  | 'pending'
  | 'running'
  | 'paused'
  | 'succeeded'
  | 'skipped'
  /** 只在显示层出现：已取消的运行里残留的 paused 节点按「已取消」显示（不催你继续）。 */
  | 'cancelled'

export interface RunNode {
  id: string
  runId: string
  nodeId: string
  nodeName: string
  nodeType: string
  agentId: string
  model: string
  iteration: number
  execSeq: number
  status: NodeStatus
  sessionId: string
  messageId: number
  inputPrompt: string
  output: string
  /** 节点暂停时的原因（用户手动暂停/ 超时 / 未写出交接卡 / 交接卡格式错误：…）。 */
  error: string
  startedAt: string
  finishedAt: string
}

export interface WorkflowProgress {
  total: number
  done: number
  skipped: number
  paused: number
  pending: number
}

/** 服务端 `runDetail.counts`（按快照节点状态计数）。 */
export interface RunCounts {
  succeeded?: number
  skipped?: number
  paused?: number
  pending?: number
  running?: number
}

export interface WorkflowRun {
  id: string
  workflowId: string
  workflowName: string
  projectId: number
  input: string
  status: RunStatus
  /** 展示口径（服务端派生）：running 且有节点停住等你处理时是 waiting（「部分暂停 · 等你处理」），其余等于 status。 */
  phase?: string
  /** 暂停来源：manual（用户点了暂停）/ restart（服务重启打断）/ node（某个节点停住等你处理）。 */
  waitReason: string
  trigger: string
  /** 这次运行是无人值守（审批自动通过、提问跳过、流转不确认）。定时触发默认 true。 */
  unattended?: boolean
  sessionId: string
  totalNodes: number
  doneNodes: number
  skippedNodes: number
  currentNode: string
  round: number
  error: string
  /** 运行详情才有：停在「已暂停、等你处理」的节点数（运行并行时仍是 running）。 */
  pausedCount?: number
  startedAt: string
  finishedAt: string
  updatedAt?: string
  /** 详情接口才有：按快照节点状态计数。 */
  counts?: RunCounts
  /** 「总耗时」：实际在跑的累计毫秒数（不含停在提问 / 确认上的等待），服务端算好给。 */
  elapsedMs?: number
  /** 详情接口才有：节点执行记录。 */
  nodes?: RunNode[]
  /** 详情接口才有：运行快照图（只读快照页与运行头像栈用）。 */
  graph?: WorkflowGraph
  /** 详情接口才有：快照里每个节点当前状态（含跳过的节点）。 */
  nodeStatuses?: Record<string, NodeStatus>
  /** 由 `counts` 现算的进度分解（见 computeProgress）。 */
  progress?: WorkflowProgress
}

/** 流程列表项。字段以 `internal/plugin/workflow/routes.go` 的 `workflowSummary` 为准。 */
/** 列表卡片的形状图：节点（类型）与连线，不含坐标——卡片上按层压扁显示。 */
export interface WorkflowPreviewNode {
  id: string
  type: string
}

export interface WorkflowPreviewEdge {
  from: string
  to: string
}

/** 最近一次运行的摘要（卡片上显示状态与进度）。 */
export interface WorkflowLastRun {
  status: string
  doneNodes: number
  totalNodes: number
  startedAt: string
}

export interface WorkflowSummary {
  id: string
  name: string
  description: string
  nodeCount: number
  edgeCount: number
  /** 图里用到的智能体 id（去重）。 */
  agents: string[]
  preview?: { nodes: WorkflowPreviewNode[]; edges: WorkflowPreviewEdge[] }
  lastRun?: WorkflowLastRun
  /** 流程里有没有节点用到 {{input}}：点「运行」时据此决定要不要弹初始输入框。 */
  usesInput?: boolean
  /** 非空表示来自托管应用（只读，卸载应用时收回）。 */
  sourceApp?: string
  sourceKey?: string
  /** 作用域：project（项目，只属于当前项目，默认）或 global（所有项目可见）。 */
  scope: WorkflowScope
  /** 「还不能运行」的完整清单（结构 + 配置 + 变量引用）；空 = 能跑。 */
  issues?: CheckIssue[]
  updatedAt: string
}

export type WorkflowScope = 'project' | 'global'

export interface WorkflowDetail extends WorkflowSummary {
  graph: WorkflowGraph
}

export interface CheckIssue {
  nodeId?: string
  edgeId?: string
  message: string
  /** `structure`（保存时拦）/ `config`（运行前拦）。 */
  kind?: 'structure' | 'config'
}

/** 快照下面挂的一条运行（快照列表里展开后看到的行）。 */
export interface SnapshotRun {
  id: string
  status: RunStatus | string
  trigger: string
  sessionId: string
  startedAt: string
  finishedAt: string
}

/** 一份按内容去重的运行快照（`GET /api/workflows/{id}/snapshots`）。 */
export interface WorkflowSnapshot {
  /** 内容指纹：同一份图永远同一个 key。 */
  key: string
  graph: WorkflowGraph
  nodeCount: number
  edgeCount: number
  agents: string[]
  runCount: number
  firstUsedAt: string
  lastUsedAt: string
  runs: SnapshotRun[]
}

export async function listWorkflowSnapshots(workflowId: string): Promise<WorkflowSnapshot[]> {
  const data = await apiGet<Record<string, unknown>>(`/api/workflows/${encodeURIComponent(workflowId)}/snapshots`)
  return asArray<WorkflowSnapshot>(data, 'snapshots')
}

/**
 * 后端返回的形状在不同阶段略有出入，这里统一归一化：
 * - 列表可能是裸数组，也可能是 `{ workflows: [...] }`
 * - 详情可能把节点数放在 `nodes` 里或按 `graph` 现算
 */
function asArray<T>(data: unknown, key: string): T[] {
  if (Array.isArray(data)) return data as T[]
  const obj = data as Record<string, unknown> | null
  if (obj && Array.isArray(obj[key])) return obj[key] as T[]
  return []
}

function summarize(detail: Record<string, unknown>): WorkflowSummary {
  const graph = (detail.graph ?? null) as WorkflowGraph | null
  const graphNodes = graph?.nodes ?? []
  return {
    id: String(detail.id ?? ''),
    name: String(detail.name ?? ''),
    description: String(detail.description ?? ''),
    nodeCount: Number(detail.nodeCount ?? graphNodes.length),
    edgeCount: Number(detail.edgeCount ?? graph?.edges?.length ?? 0),
    agents: Array.isArray(detail.agents)
      ? (detail.agents as string[])
      : [...new Set(graphNodes.filter((n) => n.type === 'agent' && n.agentId).map((n) => n.agentId as string))],
    preview: (detail.preview as WorkflowSummary['preview']) ?? previewFromGraph(graph),
    lastRun: (detail.lastRun as WorkflowLastRun) ?? undefined,
    usesInput: detail.usesInput === true,
    sourceApp: typeof detail.sourceApp === 'string' && detail.sourceApp ? detail.sourceApp : undefined,
    sourceKey: typeof detail.sourceKey === 'string' && detail.sourceKey ? detail.sourceKey : undefined,
    scope: detail.scope === 'global' ? 'global' : 'project',
    issues: Array.isArray(detail.issues) ? (detail.issues as CheckIssue[]) : [],
    updatedAt: String(detail.updatedAt ?? ''),
  }
}

/** 详情接口不带形状图（它本来就有整张图），按图现压一份，卡片与列表共用同一渲染。 */
function previewFromGraph(graph: WorkflowGraph | null): WorkflowSummary['preview'] {
  if (!graph || graph.nodes.length === 0) return undefined
  return {
    nodes: graph.nodes.map((n) => ({ id: n.id, type: n.type })),
    edges: graph.edges.map((e) => ({ from: e.from, to: e.to })),
  }
}

// ───────────────────────────── 流程 ─────────────────────────────

export async function listWorkflows(): Promise<WorkflowSummary[]> {
  const data = await apiGet('/api/workflows')
  return asArray<Record<string, unknown>>(data, 'workflows').map(summarize)
}

export async function getWorkflow(id: string): Promise<WorkflowDetail> {
  const detail = await apiGet<Record<string, unknown>>(`/api/workflows/${encodeURIComponent(id)}`)
  const graph = (detail.graph ?? { version: 1, nodes: [], edges: [] }) as WorkflowGraph
  return { ...summarize(detail), graph }
}

export interface CreateWorkflowInput {
  name: string
  description?: string
  graph: WorkflowGraph
  scope?: WorkflowScope
}

export async function createWorkflow(input: CreateWorkflowInput): Promise<WorkflowDetail> {
  const detail = await apiPost<Record<string, unknown>>('/api/workflows', input)
  return getWorkflow(String(detail.id))
}

export async function saveWorkflow(id: string, input: { name?: string; description?: string; graph: WorkflowGraph; scope?: WorkflowScope }): Promise<WorkflowDetail> {
  const detail = await apiPut<Record<string, unknown>>(`/api/workflows/${encodeURIComponent(id)}`, input)
  const graph = (detail?.graph ?? input.graph) as WorkflowGraph
  return { ...summarize(detail ?? {}), id, graph }
}

/** 只改作用域（项目 / 全局）：后端 PATCH 只动传了的字段，不用带图。 */
export async function setWorkflowScope(id: string, scope: WorkflowScope): Promise<void> {
  await apiPatch(`/api/workflows/${encodeURIComponent(id)}`, { scope })
}

export async function deleteWorkflow(id: string): Promise<void> {
  await apiDelete(`/api/workflows/${encodeURIComponent(id)}`)
}

/**
 * 只重命名：后端没有 PATCH，PUT 要整张图，所以先读回详情再带同一张图保存。
 * 读和写之间有人在别的设备上改了图时，这里会用旧图覆盖——本地单用户场景可接受，
 * 后端补 PATCH 后改成直接 PATCH 即可。
 */
export async function renameWorkflow(id: string, name: string): Promise<void> {
  await apiPatch(`/api/workflows/${encodeURIComponent(id)}`, { name })
}

export async function generateWorkflowName(id: string): Promise<string> {
  const data = await apiPost<{ name?: string }>(`/api/workflows/${encodeURIComponent(id)}/generate-name`, {})
  return String(data?.name ?? '').trim()
}

export async function duplicateWorkflow(id: string, name: string): Promise<WorkflowDetail> {
  const src = await getWorkflow(id)
  // 复制出来的是自己项目里的流程（不改到共享的全局流程）。
  return createWorkflow({ name, description: src.description, graph: src.graph, scope: 'project' })
}

/**
 * 「自动重排」：把当前图（可以含未保存的修改）发给服务端算竖向坐标，
 * 返回 id → 坐标。只算坐标、不落库——排版算法只有服务端一份
 * （internal/plugin/workflow/layout.go）。
 */
export async function layoutWorkflow(id: string, graph: WorkflowGraph): Promise<Record<string, { x: number; y: number }>> {
  const data = await apiPost<{ positions?: Record<string, { x: number; y: number }> }>(
    `/api/workflows/${encodeURIComponent(id)}/layout`,
    { graph },
  )
  return data?.positions ?? {}
}

/**
 * 「检查」：结构 + 配置缺失 + 变量引用，规则只有服务端一份（checkWorkflow）。
 * 不带 graph 查库里保存的图（GET）；带 graph 查这张还没保存的图（POST，
 * 画布上有未保存修改时用）。服务端 shape 为 `{ issues: [...], runnable }`。
 */
export async function checkWorkflow(id: string, graph?: WorkflowGraph): Promise<CheckIssue[]> {
  const path = `/api/workflows/${encodeURIComponent(id)}/check`
  const data = graph ? await apiPost(path, { graph }) : await apiGet(path)
  const obj = data as Record<string, unknown>
  if (Array.isArray(obj.issues)) return obj.issues as CheckIssue[]
  return []
}

/**
 * 保存/检查接口在 400 时把结构错误放在 `details` 里（规格 13）。
 * 这里把各种「错误对象」的 detail 统一成 CheckIssue[]，供表单展示。
 */
export function issuesFromError(err: unknown): CheckIssue[] {
  const detail = (err as { detail?: unknown })?.detail
  if (Array.isArray(detail)) {
    return detail
      .map((d) => {
        const it = d as Record<string, unknown>
        return {
          nodeId: it.nodeId ? String(it.nodeId) : undefined,
          edgeId: it.edgeId ? String(it.edgeId) : undefined,
          message: String(it.message ?? ''),
          kind: 'structure' as const,
        }
      })
      .filter((i) => i.message)
  }
  const message = (err as { message?: string })?.message
  return message ? [{ message }] : [{ message: 'unknown' }]
}

// ───────────────────────────── 运行 ─────────────────────────────

/**
 * 按会话 id 查运行：会话列表行需要在这条会话是工作流时拿到进度。
 *
 * 后端 `GET /api/workflow-runs` 目前只接受 workflowId/status 过滤，sessionId
 * 过滤在加（team-lead 已提）。这边同时认两种形状：坏掉或没加时返回空，
 * 行仍照常渲染会话本身。
 */
export async function getRunBySession(sessionId: string): Promise<WorkflowRun | null> {
  if (!sessionId) return null
  try {
    const data = await apiGet(`/api/workflow-runs?sessionId=${encodeURIComponent(sessionId)}`)
    const runs = asArray<WorkflowRun>(data, 'runs')
    return runs.find((r) => r.sessionId === sessionId) ?? null
  } catch {
    return null
  }
}

export async function listRuns(params: { workflowId?: string; sessionId?: string; status?: string } = {}): Promise<WorkflowRun[]> {
  const q = new URLSearchParams()
  if (params.workflowId) q.set('workflowId', params.workflowId)
  if (params.sessionId) q.set('sessionId', params.sessionId)
  if (params.status) q.set('status', params.status)
  const suffix = q.toString() ? `?${q.toString()}` : ''
  const data = await apiGet(`/api/workflow-runs${suffix}`)
  return asArray<WorkflowRun>(data, 'runs')
}

export async function getRun(id: string): Promise<WorkflowRun> {
  return apiGet<WorkflowRun>(`/api/workflow-runs/${encodeURIComponent(id)}`)
}

export async function startRun(workflowId: string, input = ''): Promise<{ runId: string; sessionId: string }> {
  return apiPost(`/api/workflows/${encodeURIComponent(workflowId)}/run`, { input })
}

export async function cancelRun(runId: string): Promise<void> {
  await apiPost(`/api/workflow-runs/${encodeURIComponent(runId)}/cancel`, {})
}

export async function pauseRun(runId: string): Promise<void> {
  await apiPost(`/api/workflow-runs/${encodeURIComponent(runId)}/pause`, {})
}

/**
 * 在某个节点上追问（发给它那次执行的会话）。
 *
 * `execId` 可选：给了就定位到那次具体执行的会话（同一个节点跑过多轮时，点开
 * 较早那次执行发消息不能写进最新那条）；不给由服务端取该节点最近一次执行。
 */
export async function chatWithNode(
  runId: string,
  nodeId: string,
  message: string,
  files: unknown[] = [],
  execId = '',
): Promise<void> {
  const body: Record<string, unknown> = { message, files }
  if (execId) body.execId = execId
  await apiPost(`/api/workflow-runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/chat`, body)
}

export async function resumeRun(runId: string): Promise<void> {
  await apiPost(`/api/workflow-runs/${encodeURIComponent(runId)}/resume`, {})
}

/** 切换本次运行的无人值守模式（只管这一次运行，不写回流程配置）。 */
export async function setRunUnattended(runId: string, enabled: boolean): Promise<void> {
  await apiPost(`/api/workflow-runs/${encodeURIComponent(runId)}/unattended`, { enabled })
}

export async function answerQuestion(runId: string, nodeId: string, answer: string): Promise<void> {
  await apiPost(`/api/workflow-runs/${encodeURIComponent(runId)}/answer`, { nodeId, answer })
}

/** 单节点暂停（节点视图的终止按钮）：中断这条节点会话当前轮，记成「用户手动暂停」。 */
export async function stopNode(runId: string, nodeId: string, execId = ''): Promise<void> {
  await apiPost(
    `/api/workflow-runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/stop`,
    execId ? { execId } : {},
  )
}

/** 单节点继续：按暂停原因发续跑 / 催卡那一句，跑在原会话上。 */
export async function resumeNode(runId: string, nodeId: string, execId = ''): Promise<void> {
  await apiPost(
    `/api/workflow-runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/resume`,
    execId ? { execId } : {},
  )
}

/** 启动交接：在这条节点会话里发一句催卡提示跑一轮；出卡就走边，没出卡留已暂停并写原因。 */
export async function startHandoff(runId: string, nodeId: string, execId = ''): Promise<void> {
  await apiPost(
    `/api/workflow-runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/handoff`,
    execId ? { execId } : {},
  )
}

// ───────────────────────────── 运行状态展示 ─────────────────────────────

/**
 * 运行的展示状态：服务端下发 `phase`（waiting = 还在跑但有节点停住等你处理），
 * 没下发时（老数据 / 测试夹具）按 status + pausedCount 现算一份，口径与后端一致。
 */
export function runPhase(run: Pick<WorkflowRun, 'status' | 'phase' | 'pausedCount'> | null | undefined): string {
  if (!run) return ''
  if (run.phase) return run.phase
  if (run.status === 'running' && (run.pausedCount ?? 0) > 0) return 'waiting'
  return run.status
}

/** 状态 → i18n key（`workflow.status.<key>`）。列表行与状态条共用。 */
export function runStatusKey(status: RunStatus | NodeStatus | string): string {
  switch (status) {
    case 'pending':
      return 'pending'
    case 'running':
      return 'running'
    case 'waiting':
      return 'waiting'
    case 'paused':
      return 'paused'
    case 'succeeded':
      return 'succeeded'
    case 'cancelled':
      return 'cancelled'
    case 'skipped':
      return 'skipped'
    default:
      return 'pending'
  }
}

/** 状态色档：`running` / `waiting` / `ok` / `muted`（没有「失败」档了）。 */
export function runStatusTone(status: RunStatus | NodeStatus | string): 'running' | 'waiting' | 'ok' | 'muted' {
  switch (status) {
    case 'running':
      return 'running'
    case 'waiting':
    case 'paused':
      return 'waiting'
    case 'succeeded':
      return 'ok'
    default:
      return 'muted'
  }
}

export function isActiveRun(status: RunStatus | string): boolean {
  return status === 'running' || status === 'paused'
}


/** 进度分解：优先用服务端的 `counts`（按快照节点计），没有节点记录时按记录现算。 */
export function computeProgress(run: WorkflowRun): WorkflowProgress {
  if (run.progress) return run.progress
  const total = run.totalNodes || (run.counts ? Object.values(run.counts).reduce((a, b) => a + (b || 0), 0) : 0)
  if (run.counts) {
    const succeeded = run.counts.succeeded ?? 0
    const skipped = run.counts.skipped ?? 0
    const paused = run.counts.paused ?? 0
    const pending = (run.counts.pending ?? 0) + (run.counts.running ?? 0)
    // 分子 = 成功 + 跳过（已暂停不是终态，不计入进度分子）。
    return { total, done: succeeded + skipped, skipped, paused, pending }
  }
  const latest = new Map<string, RunNode>()
  for (const n of run.nodes ?? []) {
    // 只保留该节点最新一次执行的记录（iteration 大者优先，其次 execSeq）
    const prev = latest.get(n.nodeId)
    if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
      latest.set(n.nodeId, n)
    }
  }
  let succeeded = 0
  let skipped = 0
  let paused = 0
  for (const n of latest.values()) {
    if (n.status === 'succeeded') succeeded++
    else if (n.status === 'skipped') skipped++
    else if (n.status === 'paused') paused++
  }
  return {
    total: total || latest.size,
    done: succeeded + skipped,
    skipped,
    paused,
    pending: Math.max(0, (total || latest.size) - succeeded - skipped - paused),
  }
}
