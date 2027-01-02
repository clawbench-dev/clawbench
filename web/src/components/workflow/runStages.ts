/**
 * 节点视图头部那条「自己那条轴」的数据。
 *
 * 只取「这一条线上已经跑过的节点」：当前节点 + 它已跑过的上游 + 它已跑过的
 * 下游（按图的有向边能走到的节点），按执行发生的先后排；并行的兄弟分支及其
 * 下游不出现。同一节点循环跑了几轮就出现几格（一次执行一格），靠格子上的
 * 「第 N 轮」区分。数据全部来自运行详情已有的字段（graph / nodeStatuses / nodes）。
 */
import type { NodeStatus, RunNode, WorkflowRun } from './api'

export interface ChainEntry {
  /** 这一格的 key：一次执行一格，用执行记录的 id（没有记录时退回节点 id）。 */
  key: string
  nodeId: string
  /** 这次执行那行 workflow_run_nodes 的 id（进它的会话时带上；还没跑过为空）。 */
  execId: string
  name: string
  status: NodeStatus
  /** 这次执行是第几轮（0 = 第一轮）。 */
  round: number
  /** 这一格跑的不是第一轮：格子上挂「第 N 轮」。 */
  showRound: boolean
  sessionId: string
}

/** 回边（循环）小字：「<边的文字> → 回到 <上游节点>」。 */
export interface ChainLoop {
  from: string
  to: string
  label: string
  toName: string
  /** 这条回边这次运行里真的走过了（目标节点跑到了第 2 轮及以上）。 */
  fired: boolean
}

export interface NodeChain {
  entries: ChainEntry[]
  /** 当前节点那次执行在 entries 里的下标（没有执行记录时指向那一格自己）。 */
  currentIndex: number
  /** 后面接一段「待定」：当前节点还没交接，或它之后的路还没定。 */
  tailUnknown: boolean
  loops: ChainLoop[]
}

/** 按开始时间升序排；时间相同（或缺失）时保留原来的插入顺序。 */
function sortByStart(nodes: RunNode[]): RunNode[] {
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

/**
 * 按最长路径分层（Kahn 拓扑）—— 流程形状缩略图（WorkflowShape）用。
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

/** 沿有向边能走到的全部节点（正向 + 反向，不含起点自身）。 */
function reachableFrom(graph: WorkflowRun['graph'], nodeId: string): Set<string> {
  const next = new Map<string, string[]>()
  const prev = new Map<string, string[]>()
  for (const e of graph?.edges ?? []) {
    next.set(e.from, [...(next.get(e.from) ?? []), e.to])
    prev.set(e.to, [...(prev.get(e.to) ?? []), e.from])
  }
  const seen = new Set<string>()
  const walk = (map: Map<string, string[]>) => {
    const stack = [nodeId]
    while (stack.length) {
      const cur = stack.pop() as string
      for (const nx of map.get(cur) ?? []) {
        if (seen.has(nx) || nx === nodeId) continue
        seen.add(nx)
        stack.push(nx)
      }
    }
  }
  walk(next)
  walk(prev)
  return seen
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

/**
 * 节点视图头部那条轴：当前节点所在的那条线（已跑过的上游 + 自己 + 已跑过的下游）。
 *
 * 一条执行一格（循环跑几轮就出现几格）；并行兄弟分支及它们下游不出现。
 * `tailUnknown` 表示后面还要接一段「待定」：当前节点还没交接（在跑 / 已暂停 /
 * 已取消），或交接后走哪条边还不确定 / 下一个节点还没跑完。已交接且只有唯一
 * 出边、目标还没跑过时，把那一个待执行节点补进 entries 再标待定。
 */
export function buildNodeChain(
  run: WorkflowRun | null | undefined,
  viewed: { nodeId: string; execId?: string } | null | undefined,
): NodeChain {
  const empty: NodeChain = { entries: [], currentIndex: -1, tailUnknown: false, loops: [] }
  if (!run || !viewed?.nodeId) return empty
  const graph = run.graph
  const graphNodes = graph?.nodes ?? []
  const graphEdges = graph?.edges ?? []
  const nameOf = new Map(graphNodes.map((n) => [n.id, n.name || n.id]))

  const inLine = reachableFrom(graph, viewed.nodeId)
  inLine.add(viewed.nodeId)

  const rows = sortByStart((run?.nodes ?? []).filter((n) => inLine.has(n.nodeId)))

  const runsPerNode = new Map<string, number>()
  const latestIterOfNode = new Map<string, RunNode>()
  for (const n of rows) {
    runsPerNode.set(n.nodeId, (runsPerNode.get(n.nodeId) ?? 0) + 1)
    const prev = latestIterOfNode.get(n.nodeId)
    if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
      latestIterOfNode.set(n.nodeId, n)
    }
  }

  const ledger = run.nodeStatuses ?? {}
  const statusOf = (n: RunNode): NodeStatus => {
    const isLatest = latestIterOfNode.get(n.nodeId)?.id === n.id
    const raw = isLatest && Object.prototype.hasOwnProperty.call(ledger, n.nodeId) ? ledger[n.nodeId] : n.status
    return displayNodeStatus(run, raw)
  }

  const entries: ChainEntry[] = rows.map((n) => ({
    key: n.id || `${n.nodeId}-${n.iteration}-${n.execSeq}`,
    nodeId: n.nodeId,
    execId: n.id || '',
    name: n.nodeName || nameOf.get(n.nodeId) || n.nodeId,
    status: statusOf(n),
    round: n.iteration,
    showRound: n.iteration > 0,
    sessionId: n.sessionId || '',
  }))

  // 当前节点：按 execId 找那一次执行；没给 execId 就取它最新的一次。
  let currentIndex = -1
  if (viewed.execId) currentIndex = entries.findIndex((e) => e.execId === viewed.execId)
  if (currentIndex < 0) {
    for (let i = entries.length - 1; i >= 0; i -= 1) {
      if (entries[i].nodeId === viewed.nodeId) {
        currentIndex = i
        break
      }
    }
  }
  // 这个节点一次都没跑过：就画它自己一格（还没轮到）。
  if (currentIndex < 0) {
    entries.push({
      key: `pending-${viewed.nodeId}`,
      nodeId: viewed.nodeId,
      execId: '',
      name: nameOf.get(viewed.nodeId) || viewed.nodeId,
      status: displayNodeStatus(run, ledger[viewed.nodeId] ?? 'pending'),
      round: 0,
      showRound: false,
      sessionId: '',
    })
    currentIndex = entries.length - 1
  }

  // 尾部「待定」：当前节点还没交接，或它之后的路还没定。
  let tailUnknown = false
  const last = entries[entries.length - 1]
  if (last) {
    const outs = graphEdges.filter((e) => e.from === last.nodeId)
    const terminal = last.status === 'succeeded' && (outs.length === 0 || run.status === 'succeeded')
    if (!terminal) {
      tailUnknown = true
      // 已交接、只有唯一一条出边、目标还没跑过：那个待执行节点是确定的，补进来。
      if (last.status === 'succeeded' && last.nodeId === viewed.nodeId && outs.length === 1) {
        const target = outs[0].to
        const targetNode = graphNodes.find((n) => n.id === target)
        const alreadyRan = (run.nodes ?? []).some((n) => n.nodeId === target)
        if (targetNode && !alreadyRan) {
          entries.push({
            key: `pending-${target}`,
            nodeId: target,
            execId: '',
            name: targetNode.name || target,
            status: displayNodeStatus(run, ledger[target] ?? 'pending'),
            round: 0,
            showRound: false,
            sessionId: '',
          })
        }
      }
    }
  }

  // 回边小字：目标节点在轴上排在源节点之前、且目标跑到了第 2 轮及以上（真走过了）。
  const firstIndex = new Map<string, number>()
  entries.forEach((e, i) => {
    if (!firstIndex.has(e.nodeId)) firstIndex.set(e.nodeId, i)
  })
  const loops: ChainLoop[] = []
  const seenLoop = new Set<string>()
  for (const e of graphEdges) {
    const fi = firstIndex.get(e.from)
    const ti = firstIndex.get(e.to)
    if (fi === undefined || ti === undefined) continue
    if (ti > fi) continue
    const key = `${e.from}>${e.to}`
    if (seenLoop.has(key)) continue
    seenLoop.add(key)
    const fired = (latestIterOfNode.get(e.to)?.iteration ?? 0) > 0
    if (!fired) continue
    loops.push({
      from: e.from,
      to: e.to,
      label: (e.label ?? '').trim(),
      toName: nameOf.get(e.to) || e.to,
      fired,
    })
  }

  return { entries, currentIndex, tailUnknown, loops }
}
