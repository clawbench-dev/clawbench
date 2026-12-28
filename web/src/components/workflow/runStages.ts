/**
 * 运行阶段的「分层步骤条」数据：一列 = 一个阶段（图的层号），同一列里并排的
 * 节点就是并行跑的；走不到的分支留在原位（状态 skipped 划掉），还没轮到的
 * 虚线淡显。数据全部来自运行详情接口已有的字段（graph / nodeStatuses / nodes）。
 */
import type { NodeStatus, RunNode, WorkflowRun } from './api'

export interface StageNode {
  nodeId: string
  name: string
  status: NodeStatus
  /** 这个节点在本运行里跑到的轮次（0 = 第一轮）。 */
  round: number
  /** 本运行里这个节点跑了不止一轮：格子上挂「第 N 轮」。 */
  showRound: boolean
}

export interface StageColumn {
  index: number
  nodes: StageNode[]
}

export type StageEdgeTone = 'ok' | 'bad' | 'warn' | 'muted' | 'gone'

export interface StageEdge {
  from: string
  to: string
  tone: StageEdgeTone
}

export interface RunStages {
  columns: StageColumn[]
  edges: StageEdge[]
  /** nodeId → 列下标（找「第 N 阶段」用）。 */
  layerOf: Record<string, number>
}

/**
 * 按最长路径分层（Kahn 拓扑）。
 *
 * **成环的边先剔掉**：像「评审 → 起草」这种把流程送回上游的线不参与分层。
 * 不剔的话被它指到的节点入度永远不归零，只能靠兜底塞进某一层——串行的
 * 起草 → 评审 → 定稿会被压成同一层，读起来像三个并行步骤。
 * 剔法是最常见的 DFS 回边判定：DFS 时指回「还在栈上」的节点的边就是成环的边。
 * 剩下的图是 DAG，再按最长路径排层；算不到的（理论上不该有）留在第一层，至少不丢。
 */
export function layerizeGraph<T extends { id: string }>(
  nodes: T[],
  edges: Array<{ from: string; to: string }>,
): T[][] {
  const index = new Map(nodes.map((n, i) => [n.id, i]))
  const allNext: number[][] = nodes.map(() => [])
  for (const e of edges) {
    const a = index.get(e.from)
    const b = index.get(e.to)
    if (a === undefined || b === undefined || a === b) continue
    allNext[a].push(b)
  }

  // DFS 标出回边（指回栈上的节点）——它们不参与分层。
  const state = new Array<number>(nodes.length).fill(0) // 0 未访问 / 1 在栈上 / 2 已完成
  const cycleEdges = new Set<string>()
  const dfs = (u: number) => {
    state[u] = 1
    for (const v of allNext[u]) {
      if (state[v] === 1) cycleEdges.add(`${u}>${v}`)
      else if (state[v] === 0) dfs(v)
    }
    state[u] = 2
  }
  for (let i = 0; i < nodes.length; i += 1) if (state[i] === 0) dfs(i)

  const forwardNext: number[][] = nodes.map(() => [])
  const indeg = nodes.map(() => 0)
  for (let a = 0; a < nodes.length; a += 1) {
    for (const b of allNext[a]) {
      if (cycleEdges.has(`${a}>${b}`)) continue
      forwardNext[a].push(b)
      indeg[b] += 1
    }
  }

  const depth = nodes.map(() => 0)
  const queue = nodes.map((_, i) => i).filter((i) => indeg[i] === 0)
  while (queue.length) {
    const i = queue.shift() as number
    for (const j of forwardNext[i]) {
      depth[j] = Math.max(depth[j], depth[i] + 1)
      indeg[j] -= 1
      if (indeg[j] === 0) queue.push(j)
    }
  }

  const byDepth = new Map<number, T[]>()
  nodes.forEach((n, i) => {
    const list = byDepth.get(depth[i]) ?? []
    list.push(n)
    byDepth.set(depth[i], list)
  })
  return [...byDepth.keys()].sort((a, b) => a - b).map((d) => byDepth.get(d) ?? [])
}

/** 一条链路（相邻两列之间）的颜色档：按上游这一步的结局。 */
export function stageEdgeTone(from: NodeStatus, to: NodeStatus): StageEdgeTone {
  if (from === 'skipped' || to === 'skipped') return 'gone'
  if (from === 'failed') return 'bad'
  if (from === 'succeeded') return 'ok'
  if (from === 'running' || from === 'waiting_input') return 'warn'
  return 'muted'
}

/** 某节点最新的一次执行记录（按 iteration / execSeq 取最大）。 */
export function latestExecOf(run: WorkflowRun | null | undefined, nodeId: string): RunNode | undefined {
  let latest: RunNode | undefined
  for (const n of run?.nodes ?? []) {
    if (n.nodeId !== nodeId) continue
    if (!latest || n.iteration > latest.iteration || (n.iteration === latest.iteration && n.execSeq >= latest.execSeq)) {
      latest = n
    }
  }
  return latest
}

/** 把一次运行拆成「阶段列 + 相邻列之间的连线」。 */
export function buildRunStages(run: WorkflowRun | null | undefined): RunStages {
  const graphNodes = run?.graph?.nodes ?? []
  const graphEdges = run?.graph?.edges ?? []
  if (!graphNodes.length) return { columns: [], edges: [], layerOf: {} }

  const statuses = run?.nodeStatuses ?? {}
  const maxIteration = new Map<string, number>()
  for (const n of run?.nodes ?? []) {
    maxIteration.set(n.nodeId, Math.max(maxIteration.get(n.nodeId) ?? 0, n.iteration))
  }

  const columns = layerizeGraph(graphNodes, graphEdges).map((col, index): StageColumn => ({
    index,
    nodes: col.map((gn): StageNode => {
      const exec = latestExecOf(run, gn.id)
      const status: NodeStatus = statuses[gn.id] ?? exec?.status ?? 'pending'
      const round = maxIteration.get(gn.id) ?? 0
      return {
        nodeId: gn.id,
        name: gn.name || exec?.nodeName || gn.id,
        status,
        round,
        showRound: round > 0,
      }
    }),
  }))

  const layerOf: Record<string, number> = {}
  const statusOf = new Map<string, NodeStatus>()
  for (const col of columns) {
    for (const n of col.nodes) {
      layerOf[n.nodeId] = col.index
      statusOf.set(n.nodeId, n.status)
    }
  }

  // 只画相邻列之间的连线（跨列的边会穿过中间的列）；回边天然跨列，不画。
  const edges: StageEdge[] = []
  for (const e of graphEdges) {
    if (layerOf[e.to] !== layerOf[e.from] + 1) continue
    edges.push({
      from: e.from,
      to: e.to,
      tone: stageEdgeTone(statusOf.get(e.from) ?? 'pending', statusOf.get(e.to) ?? 'pending'),
    })
  }

  return { columns, edges, layerOf }
}
