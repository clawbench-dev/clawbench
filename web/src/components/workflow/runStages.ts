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

/**
 * 回边（指回上游 / 自己指自己的循环线）。阶段条不画它，只在条尾挂一行小字
 * 「<边的文字> → 回到 <上游节点>」；`fired` = 这条回边这次运行里真的走过了
 * （目标节点跑到了第 2 轮及以上）。
 */
export interface StageLoop {
  from: string
  to: string
  /** 边的文字（用户给的「不通过」之类）；空 = 只写「回到 X」。 */
  label: string
  toName: string
  fired: boolean
}

export interface RunStages {
  columns: StageColumn[]
  /** 回边（循环）。 */
  loops: StageLoop[]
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

/**
 * 某一步现在是不是停在「已暂停、等你处理」上——**以账本 `nodeStatuses` 为准**。
 *
 * 引擎推进状态改的是账本；`run.nodes` 是执行记录的历史（同一步的每次执行一行）。
 * 同一步被后续轮次跑成功后，早先那条 `paused` 的执行记录还留在 `nodes` 里，
 * 只看记录会把历史当成「现在在等你」（状态条写「等你处理：X：…」、给出
 * 「去处理」「现在交接」，点了又被后端以「这一步不在暂停状态」拒绝）。
 * 没有账本（老数据）时才退回看执行记录自己的状态。
 */
export function isWaitingNode(run: WorkflowRun | null | undefined, nodeId: string): boolean {
  // 已取消的运行停着但不再催你：里面的节点不算「等你处理」（能点「继续」接着跑）。
  if (run?.status === 'cancelled') return false
  const ledger = run?.nodeStatuses
  if (ledger && Object.prototype.hasOwnProperty.call(ledger, nodeId)) return ledger[nodeId] === 'paused'
  return (run?.nodes ?? []).some((n) => n.nodeId === nodeId && n.status === 'paused')
}

/**
 * 节点状态的**显示值**：已取消的运行里残留的 paused 节点显示成「已取消」，
 * 不再是「已暂停 / 等你处理」。数据（账本）里仍是 paused —— 那是「停在这一步」
 * 的事实，点「继续」就从这里接着跑。
 */
export function displayNodeStatus(run: WorkflowRun | null | undefined, raw: NodeStatus): NodeStatus {
  if (run?.status === 'cancelled' && raw === 'paused') return 'cancelled'
  return raw
}

/**
 * 现在真的停在「等你处理」的那些执行行（同一步只取最新那一次）。
 *
 * 以账本 `nodeStatuses` 为准（见 runStages.isWaitingNode）：同一步被后续轮次跑
 * 成功后，早先那条 paused 的执行记录还留在 nodes 里，只看记录会把历史当现状。
 */
export function waitingNodes(r: WorkflowRun | null | undefined): RunNode[] {
  // 同一步只取最新那一次执行（一个节点在账本里只有一个状态；rows 按时间升序）。
  const byNode = new Map<string, RunNode>()
  for (const n of r?.nodes ?? []) {
    if (!isWaitingNode(r, n.nodeId)) continue
    const prev = byNode.get(n.nodeId)
    if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
      byNode.set(n.nodeId, n)
    }
  }
  return [...byNode.values()]
}

/**
 * 当前运行在等回答的那个节点（提问卡片的答案要喂回它）。
 *
 * 并行分支同时停在已暂停时有多条 paused 记录：取**最新的一条**
 * （iteration / execSeq 最大）。运行不在跑 / 不在暂停时返回 null。
 * 哪些节点算「停在等你处理」以账本 nodeStatuses 为准（见 waitingNodes）。
 */
export function waitingAnswerTargetOf(run: WorkflowRun | null | undefined): { runId: string; nodeId: string } | null {
  if (!run || !(run.status === 'paused' || run.status === 'running')) return null
  const waiting = waitingNodes(run)
    .sort((a, b) => b.iteration - a.iteration || b.execSeq - a.execSeq)[0]
  if (!waiting) return null
  return { runId: run.id, nodeId: waiting.nodeId }
}

/** 把一次运行拆成「阶段列 + 相邻列之间的连线 + 回边」。 */
export function buildRunStages(run: WorkflowRun | null | undefined): RunStages {
  const graphNodes = run?.graph?.nodes ?? []
  const graphEdges = run?.graph?.edges ?? []
  if (!graphNodes.length) return { columns: [], loops: [], layerOf: {} }

  const statuses = run?.nodeStatuses ?? {}
  const maxIteration = new Map<string, number>()
  for (const n of run?.nodes ?? []) {
    maxIteration.set(n.nodeId, Math.max(maxIteration.get(n.nodeId) ?? 0, n.iteration))
  }

  const columns = layerizeGraph(graphNodes, graphEdges).map((col, index): StageColumn => ({
    index,
    nodes: col.map((gn): StageNode => {
      const exec = latestExecOf(run, gn.id)
      const status: NodeStatus = displayNodeStatus(run, statuses[gn.id] ?? exec?.status ?? 'pending')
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
  for (const col of columns) {
    for (const n of col.nodes) layerOf[n.nodeId] = col.index
  }

  // 回边（目标不在后面的列：指回上游或指回自己）不画线，只在条尾挂一行小字。
  // `fired` = 目标节点已经跑到第 2 轮及以上（这条回边这次运行里真的走过了）。
  const nameOf = new Map(graphNodes.map((n) => [n.id, n.name || n.id]))
  const loops: StageLoop[] = []
  for (const e of graphEdges) {
    const a = layerOf[e.from]
    const b = layerOf[e.to]
    if (a === undefined || b === undefined || b > a) continue
    loops.push({
      from: e.from,
      to: e.to,
      label: (e.label ?? '').trim(),
      toName: nameOf.get(e.to) || e.to,
      fired: (maxIteration.get(e.to) ?? 0) > 0,
    })
  }

  return { columns, loops, layerOf }
}
