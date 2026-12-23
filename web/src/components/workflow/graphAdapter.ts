/**
 * 画布图 ↔ 服务端图 JSON 的转换，以及节点/边的默认值。
 *
 * 服务端图（`WorkflowGraph`）是唯一的持久化形状（规格 7.3）。Vue Flow 要的
 * 是 `{ id, position: {x,y}, data }`，这里只在两层之间搬运坐标和字段，不做
 * 任何语义转换：节点上除了 `x/y` 以外的字段原样放进 `data`。
 */
import type { Edge, Node } from '@vue-flow/core'
import type { Ref } from 'vue'
import type {
  EdgeWhen,
  NodeType,
  WorkflowEdge,
  WorkflowGraph,
  WorkflowNode,
} from './api'
import i18n from '@/i18n'
import { useAgents } from '@/composables/useAgents'

/** 节点 `data` 里放的就是服务端节点字段（除 x/y）。 */
export type FlowNodeData = Omit<WorkflowNode, 'x' | 'y'>

export const CURRENT_GRAPH_VERSION = 1

export function newNodeId(): string {
  return `n${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`
}

export function newEdgeId(): string {
  return `e${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`
}

/** 新建 agent 节点时预填的「完成前自查」模板（规格 12.4，可删）。 */
export const SELF_CHECK_TEMPLATE = `完成前自查：
1. 产出是否覆盖了上一步要求的全部内容
2. 有没有未说明的假设
3. 下游要用的信息是否齐全`

/**
 * 新建 agent 节点时默认选中默认智能体；没设默认（或默认的那个已停用）就用
 * 第一个可用的。目的是新建流程时不用逐个节点去挑智能体，想换再换。
 */
export function defaultAgentIdForNewNode(): string {
  const { defaultAgentId, selectableAgents } = useAgents()
  const usable = selectableAgents.value as Array<{ id: string }>
  if (defaultAgentId.value && usable.some(a => a.id === defaultAgentId.value)) return defaultAgentId.value
  return usable[0]?.id ?? ''
}

export function createNode(type: NodeType, index = 1): FlowNodeData {
  const base: FlowNodeData = {
    id: newNodeId(),
    type,
    name: type === 'agent'
      ? i18n.global.t('workflow.node.defaultAgentName', { n: index })
      : i18n.global.t('workflow.node.defaultScriptName', { n: index }),
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
    confirm: { enabled: false },
  }
  if (type === 'agent') {
    base.agentId = defaultAgentIdForNewNode()
    base.model = ''
    base.prompt = SELF_CHECK_TEMPLATE
    base.allowQuestion = false
  } else {
    base.scriptLanguage = 'shell'
    base.script = ''
    base.timeoutSec = 900
  }
  return base
}

export function createEdge(from: string, to: string): Omit<WorkflowEdge, 'id'> {
  return {
    from,
    to,
    when: 'success',
    condition: { type: 'none', prompt: '' },
    default: false,
    label: '',
    maxLoops: 3,
  }
}

/** 服务端图 → Vue Flow 节点/边。 */
export function graphToFlow(graph: WorkflowGraph): { nodes: Node<FlowNodeData>[]; edges: Edge[] } {
  const nodes: Node<FlowNodeData>[] = (graph.nodes ?? []).map((n) => {
    const data: Partial<FlowNodeData> = { ...n }
    delete data.id
    delete data.type
    delete data.name
    return {
      id: n.id,
      type: 'workflowNode',
      position: { x: n.x ?? 0, y: n.y ?? 0 },
      data: normalizeNodeData({ id: n.id, type: n.type, name: n.name, ...data }),
    }
  })
  const sourceType = new Map((graph.nodes ?? []).map((n) => [n.id, n.type]))
  const edges: Edge[] = (graph.edges ?? []).map((e) => ({
    id: e.id,
    source: e.from,
    target: e.to,
    type: 'workflowEdge',
    // 只有智能体节点会收到「按条件输出标记」的注入说明；脚本为起点的连线
    // 配了条件也不生效（也没入口可改），加载时直接归一成无条件。
    data: normalizeEdgeData(e, sourceType.get(e.from) !== 'script'),
  }))
  return { nodes, edges }
}

/**
 * Vue 的深度响应式泛型作用在 Vue Flow 的 Node/Edge 上会让推断爆炸（TS2589）。
 * 调用方把 v-model 的 ref 原样传进来，这里只取 `.value` 读一份普通数据——不碰
 * 任何响应式机器，所以边界上用 unknown 断开类型推断是安全的。
 */
export function flowToGraphFromRefs(
  nodesRef: unknown,
  edgesRef: unknown,
  autoApprove = false,
): WorkflowGraph {
  const ns = (nodesRef as Ref<Node<FlowNodeData>[]>).value
  const es = (edgesRef as Ref<Edge[]>).value
  return flowToGraph(ns, es, autoApprove)
}

/** Vue Flow 节点/边 → 服务端图（坐标写进 x/y，其余从 data 搬回）。 */
export function flowToGraph(nodes: Node<FlowNodeData>[], edges: Edge[], autoApprove = false): WorkflowGraph {
  return {
    version: CURRENT_GRAPH_VERSION,
    autoApprove: autoApprove || undefined,
    nodes: nodes.map((n) => {
      // errorText 是「检查问题」画上去的临时标记（applyIssueMarks 写进 data），
      // 不是图的一部分：保存时带上它，服务端会拒（未知键），而且保存后标记一
      // 清，dirty 快照就跟着变了——「刚保存完又显示未保存」。这里剥掉。
      const nodeData = { ...(n.data as FlowNodeData & { errorText?: string }) }
      delete nodeData.errorText
      return {
        ...nodeData,
        id: n.id,
        x: Math.round(n.position?.x ?? 0),
        y: Math.round(n.position?.y ?? 0),
      }
    }),
    edges: edges.map((e) => {
      const edgeData = { ...(e.data as WorkflowEdge & { errorText?: string }) }
      delete edgeData.errorText
      return {
        ...edgeData,
        id: e.id,
        from: e.source,
        to: e.target,
      }
    }),
  }
}

/**
 * 补齐服务端可能省略的字段。后端用 `omitempty`，读回来的节点可能没有
 * `confirm` / `maxRetries` 等键；data 里必须有完整形状，配置面板才不用到处判空。
 */
export function normalizeNodeData(data: Partial<FlowNodeData> & { id: string; type: NodeType; name: string }): FlowNodeData {
  return {
    id: data.id,
    type: data.type,
    name: data.name || data.id,
    agentId: data.agentId ?? '',
    model: data.model ?? '',
    thinkingEffort: data.thinkingEffort ?? '',
    modeId: data.modeId ?? '',
    prompt: data.prompt ?? '',
    allowQuestion: data.allowQuestion ?? false,
    scriptLanguage: data.scriptLanguage ?? 'shell',
    script: data.script ?? '',
    maxRetries: data.maxRetries ?? 0,
    retryDelaySec: data.retryDelaySec ?? 2,
    timeoutSec: data.timeoutSec ?? (data.type === 'script' ? 900 : 1800),
    confirm: { enabled: data.confirm?.enabled ?? false },
  }
}

export function normalizeEdgeData(e: WorkflowEdge, conditionSupported = true): WorkflowEdge {
  // 旧版「标签匹配」在界面里统一呈现为「条件提示词」：把原来的标签拼成一句
  // 可编辑的条件，保存后就是新的 prompt 条件。
  let condition: WorkflowEdge['condition']
  if (!conditionSupported) {
    condition = { type: 'none', prompt: '' }
  } else if (e.condition?.type === 'route') {
    condition = { type: 'prompt', prompt: (e.condition.values ?? []).join(' 或 ') }
  } else if (e.condition?.type === 'prompt') {
    condition = { type: 'prompt', prompt: e.condition.prompt ?? '' }
  } else {
    condition = { type: 'none', prompt: '' }
  }
  return {
    id: e.id,
    from: e.from,
    to: e.to,
    when: (e.when ?? 'success') as EdgeWhen,
    condition,
    default: e.default ?? false,
    label: e.label ?? '',
    maxLoops: e.maxLoops ?? 3,
  }
}

/** 边在画布上显示的文字：有名字用名字，否则用「什么时候走」。 */
export function edgeDisplayLabel(e: WorkflowEdge, t: (key: string) => string): string {
  if (e.label) return e.label
  if (e.default) return t('workflow.edge.whenAlways') + ' · ' + t('workflow.edge.isDefault')
  if (e.condition?.type === 'prompt' && e.condition.prompt?.trim()) {
    const cond = e.condition.prompt.trim()
    return cond.length > 16 ? cond.slice(0, 16) + '…' : cond
  }
  if (e.condition?.type === 'route' && e.condition.values?.length) {
    return t('workflow.edge.condRoute') + ' ' + e.condition.values.join('/')
  }
  if (e.when === 'failure') return t('workflow.edge.whenFailure')
  return t('workflow.edge.whenSuccess')
}

/**
 * 上游节点集合：从 `to` 反向沿边能到达的节点（不含自身）。
 * 用于「打回目标只列上游 agent 节点」「循环上限只对回边显示」。
 */
export function ancestorsOf(graph: Pick<WorkflowGraph, 'nodes' | 'edges'>, nodeId: string): Set<string> {
  const parents = new Map<string, string[]>()
  for (const e of graph.edges) {
    const list = parents.get(e.to) ?? []
    list.push(e.from)
    parents.set(e.to, list)
  }
  const seen = new Set<string>()
  const stack = [...(parents.get(nodeId) ?? [])]
  while (stack.length) {
    const cur = stack.pop()!
    if (seen.has(cur) || cur === nodeId) continue
    seen.add(cur)
    for (const p of parents.get(cur) ?? []) stack.push(p)
  }
  return seen
}

/**
 * 这条边在图上算不算「回边」（与服务端 `graphIndex.isBackEdge` 一致）：目标能沿
 * 有向边走回源，或自环。
 *
 * 这个判据比较松：一个环里的每条边、二元互指的两条边都满足。画布要挑出真正
 * 往回画的那一条，见 `isBackEdgeToDraw`。
 */
export function isLoopEdge(
  edges: Array<{ from: string; to: string }>,
  from: string,
  to: string,
): boolean {
  if (from === to) return true
  const children = new Map<string, string[]>()
  for (const e of edges) {
    const list = children.get(e.from) ?? []
    list.push(e.to)
    children.set(e.from, list)
  }
  const seen = new Set<string>()
  const stack = [...(children.get(to) ?? [])]
  while (stack.length) {
    const cur = stack.pop()!
    if (cur === from) return true
    if (seen.has(cur)) continue
    seen.add(cur)
    for (const nxt of children.get(cur) ?? []) stack.push(nxt)
  }
  return false
}

/**
 * 画布上要不要把这条边画成「绕下面回去」的回边：图上算回边，且目标确实在源的
 * 上游一侧（自环除外）。
 *
 * 只按图上判据的话，二元互指（动手实现 ⇄ 代码评审）两条边都会绕行、都画虚线，
 * 往下的那条普通连线就被误标成回边。这里按位置挑：目标在源左边（或同列时在
 * 上方）才算往回；否则按普通连线画。
 */
export function isBackEdgeToDraw(
  edges: Array<{ from: string; to: string }>,
  edge: { from: string; to: string },
  pos: { fromX?: number; fromY?: number; toX?: number; toY?: number },
): boolean {
  if (!isLoopEdge(edges, edge.from, edge.to)) return false
  if (edge.from === edge.to) return true
  const { fromX, fromY, toX, toY } = pos
  if (fromX === undefined || toX === undefined) return true
  if (toX < fromX) return true
  if (toX > fromX) return false
  if (fromY === undefined || toY === undefined) return true
  return toY < fromY
}

/** 目标在上游 = 这条边是回边（spec 8.4 「目标能走回源」的近似：源是目标的祖先）。 */
export function isBackEdge(graph: Pick<WorkflowGraph, 'nodes' | 'edges'>, edge: Pick<WorkflowEdge, 'from' | 'to'>): boolean {
  if (edge.from === edge.to) return true
  return ancestorsOf(graph, edge.from).has(edge.to)
}

/**
 * 同一对节点之间同方向只允许一条边（A→B 只有一条；B→A 是另一条）。
 * 返回多出来的那些边（第一条保留，之后同向的都算重复）。
 */
export function duplicateDirectedEdges(
  edges: Array<{ id: string; from: string; to: string }>,
): Array<{ id: string; from: string; to: string; firstId: string }> {
  const first = new Map<string, string>()
  const out: Array<{ id: string; from: string; to: string; firstId: string }> = []
  for (const e of edges) {
    const key = `${e.from}->${e.to}`
    const prev = first.get(key)
    if (prev) out.push({ ...e, firstId: prev })
    else first.set(key, e.id)
  }
  return out
}

/** 自环边（from === to）在 Vue Flow 里需要显式的 handle 才能画出弧线。 */
export const SELF_LOOP_CONDITION_HANDLE = 'loop'
