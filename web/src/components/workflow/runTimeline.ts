/**
 * 运行总览的时间轴：只按**真实执行发生的先后**排，再算出相邻两次执行之间
 * 走的是哪条链路（成功 / 失败 / 打回 / 循环）。
 *
 * 这里不按图的结构排，也不按节点分组：同一节点循环跑几遍就出现几次，位置
 * 永远是当时发生的位置。图只用来给「相邻两步」查那条连线叫什么、是不是回边。
 */
import type { NodeStatus, RunNode, WorkflowGraph } from './api'

export type TimelineLinkKind = 'edge' | 'loop' | 'reject' | 'rerun' | 'next'
export type TimelineLinkTone = 'ok' | 'bad' | 'warning' | 'accent' | 'muted'

export interface TimelineLink {
  kind: TimelineLinkKind
  tone: TimelineLinkTone
  /** 连线在画布上写的显示名（如「通过」「不通过，重写」）；空串用默认文案。 */
  label: string
  /** 走的哪条边；图上没有直接连线时为空。 */
  edgeId: string
  /** 从节点重跑时的起点节点名（kind='rerun' 用）。 */
  nodeName?: string
}

/** 一次执行在时间轴上的位置：记录本身 + 它和上一步之间的链路（第一步为空）。 */
export interface TimelineEntry {
  exec: RunNode
  link: TimelineLink | null
}

/** 按开始时间升序排；时间相同（或缺失）时保留原来的插入顺序。 */
export function orderExecutions(nodes: RunNode[]): RunNode[] {
  return nodes
    .map((n, i) => ({ n, i }))
    .sort((a, b) => {
      const ta = a.n.startedAt || ''
      const tb = b.n.startedAt || ''
      if (ta && tb && ta !== tb) return ta < tb ? -1 : 1
      return a.i - b.i
    })
    .map((x) => x.n)
}

/** 沿有向边往回能到达的全部节点（不含自身）。 */
function ancestorsOf(graph: WorkflowGraph | undefined, nodeId: string): Set<string> {
  const parents = new Map<string, string[]>()
  for (const e of graph?.edges ?? []) {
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
 * 这条边在图上算不算「回边」——按画布上的位置判，与画布画回边的口径一致
 * （`graphAdapter.isBackEdgeToDraw`）：**竖向布局**下目标在源上方（或同一行时在
 * 左侧）才算往回。只按「目标能走回源」判太松：一个环里的每条边都满足，正常往下
 * 的那条边也会被标成循环。节点没有坐标时退回那个宽松判据。
 */
function isBackEdgeDrawn(
  graph: WorkflowGraph | undefined,
  edge: { from: string; to: string },
): boolean {
  if (edge.from === edge.to) return true
  const from = graph?.nodes.find((n) => n.id === edge.from)
  const to = graph?.nodes.find((n) => n.id === edge.to)
  if (!from || !to || typeof from.y !== 'number' || typeof to.y !== 'number') {
    return ancestorsOf(graph, edge.from).has(edge.to)
  }
  if (to.y < from.y) return true
  if (to.y > from.y) return false
  return typeof from.x === 'number' && typeof to.x === 'number' && to.x < from.x
}

function edgeTone(status: string | undefined): TimelineLinkTone {
  if (status === 'failed' || status === 'interrupted') return 'bad'
  return 'ok'
}

/**
 * 相邻两次执行之间的链路。
 *
 * 判断顺序：
 *  1. 上一步被作废（stale）、这一步又正常跑了 → 打回（打回把旧记录标作废，
 *     从退回去的那一步重新往下跑）；
 *  2. 图上有 prev→next 这条边：这条边是画布上的回边、且这一步回到了前面跑过的
 *     节点 → 循环；失败边 → 失败；其余 → 成功；
 *  3. 图上没有直接连线（中间跳过 / 并行 / 旧数据）→ 看上一步的结局。
 *
 * `revisit` 表示 next 这个节点在时间轴上**前面已经跑过**，由 `buildRunTimeline`
 * 按真实先后算好传进来。
 */
export function linkBetween(
  prev: RunNode,
  next: RunNode,
  graph: WorkflowGraph | undefined,
  revisit = false,
): TimelineLink {
  if (prev.status === 'stale' && next.status !== 'stale') {
    return { kind: 'reject', tone: 'warning', label: '', edgeId: '' }
  }
  // 从节点重跑：这一行是引擎手工补的「重跑起点」（origin='rerun'）。不靠图结构猜——
  // 重跑起点可能恰好和上一行有回边连线（从评审那步回起草改），也可能与并行的
  // 兄弟节点没有连线，按图判会两头都错。
  if (next.origin === 'rerun') {
    const name = graph?.nodes.find((n) => n.id === next.nodeId)?.name || next.nodeName || next.nodeId
    return { kind: 'rerun', tone: 'accent', label: '', edgeId: '', nodeName: name }
  }
  const edge = (graph?.edges ?? []).find((e) => e.from === prev.nodeId && e.to === next.nodeId)
  if (edge) {
    const label = (edge.label ?? '').trim()
    // 循环 = 这一步回到了前面已经跑过的节点，**并且**这条边是画布上的回边。
    // 只看「跑过」不够：打回之后从上游重新往下走，顺向边也会命中「跑过」。
    if (revisit && isBackEdgeDrawn(graph, edge)) {
      return { kind: 'loop', tone: 'warning', label, edgeId: edge.id }
    }
    const tone: TimelineLinkTone = edge.when === 'failure' ? 'bad' : 'ok'
    return { kind: 'edge', tone, label, edgeId: edge.id }
  }
  return { kind: 'next', tone: edgeTone(prev.status as NodeStatus | undefined), label: '', edgeId: '' }
}

/** 把一次运行的全部执行记录排成时间轴（第一步的 link 为 null）。 */
export function buildRunTimeline(run: { nodes?: RunNode[]; graph?: WorkflowGraph } | null | undefined): TimelineEntry[] {
  const ordered = orderExecutions(run?.nodes ?? [])
  const seen = new Set<string>()
  return ordered.map((exec, i) => {
    const revisit = seen.has(exec.nodeId)
    seen.add(exec.nodeId)
    return {
      exec,
      link: i === 0 ? null : linkBetween(ordered[i - 1], exec, run?.graph, revisit),
    }
  })
}
