import type { NodeStatus, WorkflowRun } from './api'
import { sortMessages, type ChatMessage } from '@/utils/chatStreamUtils'

/**
 * 工作流运行里「一次节点执行」的一条记录（`workflow_run_nodes` 一行）。
 *
 * **一次执行就是一条会话**：只有「回答提问后续跑」「服务重启后继续」沿用同一条
 * 会话，首次、循环回边都新开一条。所以点进节点的某一
 * 次执行，看到的就是它自己的对话，不会和别的轮次混在一起。
 */
export interface NodeExecution {
  execId: string
  nodeId: string
  sessionId: string
  status: NodeStatus
  iteration: number
  execSeq: number
  output: string
  error: string
  startedAt: string
  finishedAt: string
}

/**
 * 某节点在本运行里的全部执行记录，**按实际发生的先后**（服务端已按 started_at
 * 排好序，这里不重排）。
 */
export function nodeExecutions(run: WorkflowRun | null | undefined, nodeId: string): NodeExecution[] {
  return (run?.nodes ?? [])
    .filter((n) => n.nodeId === nodeId)
    .map((n) => ({
      execId: n.id,
      nodeId: n.nodeId,
      sessionId: n.sessionId,
      status: n.status,
      iteration: n.iteration,
      execSeq: n.execSeq,
      output: n.output,
      error: n.error,
      startedAt: n.startedAt,
      finishedAt: n.finishedAt,
    }))
}

/**
 * 一次执行的**展示口径**（快照页的「执行记录」卡片用）：
 *
 *  - status：已取消的运行里残留的 `paused` 显示成 `cancelled`（同 runStages.displayNodeStatus）。
 *  - error：已取消运行里 `error === 'cancelled'` 的那条不显示（状态字已经是「已取消」，
 *    再显示一遍是重复）——与概览时间轴（原 RunStructure）同一条规则。
 *  - round：第几轮（1 起）。**同一个 iteration 跑了多次**（续跑时原会话已不在，引擎
 *    以同一 iteration 再插一行，execSeq+1）时补「第 N 次」，否则两张卡写一样的轮次分不清。
 */
export interface NodeExecutionView {
  status: NodeStatus
  error: string
  /** 轮次文案键的参数：round = iteration + 1；attempt 只在同轮多次时有值（1 起）。 */
  round: number
  attempt: number | null
}

export function nodeExecutionView(
  run: WorkflowRun | null | undefined,
  exec: NodeExecution,
  siblings: NodeExecution[] = [],
): NodeExecutionView {
  const status = run?.status === 'cancelled' && exec.status === 'paused' ? 'cancelled' : exec.status
  const error = run?.status === 'cancelled' && exec.status === 'paused' ? '' : (exec.error || '')
  const sameRound = siblings.filter((e) => e.iteration === exec.iteration)
  const attempt = sameRound.length > 1 ? sameRound.findIndex((e) => e.execId === exec.execId) + 1 : null
  return { status, error, round: exec.iteration + 1, attempt }
}

/**
 * 这一步交接到下一步之后，下一步的那次执行（节点视图自动跟随用）。
 *
 * 口径只看运行详情，不加接口：`run.nodes` 按实际发生的先后排（服务端按
 * started_at 升序），引擎只有走过边才激活下游、才会新建执行记录——所以
 * 「出边目标里排在这条执行之后、且已经拿到会话的那一条」就是真的交接过去了。
 * 终点节点没有出边，返回 null。
 *
 * 分支 / 并行：
 *   - 条件分支只走命中那条边，没命中的目标压根没有执行记录，不会被选中；
 *     被跳过的节点也没有记录（skipNode 只改状态），同样不会跟过去。
 *   - 并行分支同时开跑（一个节点有多条出边同时走通）：取**最早开跑**的那一条
 *     （列表里排最前），另一条并行的不跟——用户想看它点阶段条上那一格。
 *   - 汇聚节点：上游各自成功时它还排不到 / 没记录，这里返回 null 保留跟随
 *     状态，等它的执行记录出现（所有上游都到齐）再跳过去。
 *   - 回边（循环）回到上游也是出边，新一轮的执行记录排在这条之后，会跟着跳
 *     回去（就是这一步交接到的下一步）；自环（from === to）同理。
 *   - 下一步的记录刚插入、会话 id 还没写回来（startNodeRow 先插再补
 *     setRunNodeSession）时返回 null 等下次刷新，不越过它去找更晚的同目标
 *     记录（环路里会选错轮次）。
 *
 * 依赖的假设：运行详情接口不返回「每条边走没走」，只能靠「出边目标在这条
 * 执行之后有了自己的执行记录」反推（引擎走过边才激活下游、才新建记录）。
 * 改 runDetail 形状时这条要一起看。
 *
 * 只看成功交接：失败节点即使走通失败出边也不跟（用户多半要停下来看报错）。
 */
export function nextHandoffExecution(
  run: WorkflowRun | null | undefined,
  nodeId: string,
  execId: string,
): { execId: string; sessionId: string; nodeId: string; name: string } | null {
  const list = run?.nodes ?? []
  const at = list.findIndex((n) => n.id === execId)
  if (at < 0) return null
  const targets = new Set(
    (run?.graph?.edges ?? []).filter((e) => e.from === nodeId).map((e) => e.to),
  )
  if (targets.size === 0) return null
  const graphName = new Map((run?.graph?.nodes ?? []).map((n) => [n.id, n.name || n.id]))
  for (let i = at + 1; i < list.length; i += 1) {
    const n = list[i]
    if (!targets.has(n.nodeId)) continue
    // 目标记录已经有了但会话 id 还没写回来：等下次刷新，别越过它去找更晚的。
    if (!n.sessionId) return null
    return {
      execId: n.id,
      sessionId: n.sessionId,
      nodeId: n.nodeId,
      name: n.nodeName || graphName.get(n.nodeId) || n.nodeId,
    }
  }
  return null
}

/** 节点视图里当前选中的那次执行。 */
export interface NodeViewTarget {
  nodeId: string
  name: string
  sessionId: string
  execId: string
}

/**
 * 节点视图「自动跟随」的状态（宿主 `ChatPanelContent` 里那两个普通 let 的
 * 位置；抽成纯函数是为了能被单测直接跑——这段状态机曾经因为 `execId`
 * 取错字段而整条链路静默失效，纯函数 + 测试才拦得住）。
 */
export interface NodeFollowState {
  /** 刚交接走、还在等下一步开跑的那次执行 id（空 = 没在等）。 */
  armedExecId: string
  /** 上次看到的这次执行的状态（判「刚交接走」用）。 */
  lastStatus: string
}

export const EMPTY_NODE_FOLLOW: NodeFollowState = { armedExecId: '', lastStatus: '' }

/**
 * 当前节点视图正在看的那次执行（没记 execId 时取该节点最近一次）。
 *
 * 统一走 nodeExecutions 的 `{ execId, status, ... }` 形状：`run.nodes` 是后端
 * RunNode 直出，字段叫 `id` 不叫 `execId`，两种形状混用会让 execId 变成
 * undefined。
 */
export function viewedExecOfRun(
  run: WorkflowRun | null | undefined,
  node: { nodeId: string; execId?: string } | null | undefined,
): NodeExecution | null {
  if (!run || !node) return null
  const list = nodeExecutions(run, node.nodeId)
  if (node.execId) {
    const hit = list.find((e) => e.execId === node.execId)
    if (hit) return hit
  }
  return list[list.length - 1] ?? null
}

/**
 * 运行详情刷新时推进一步「自动跟随」：正在看的这次执行从「运行中 / 等你回答」
 * 变成「成功」就跳到下一步；下一步已经连着跑完几步就一路跟到底。
 *
 * 返回 `next` 非空表示要换到那个节点视图（宿主负责赋给 `workflowNode`）；
 * 为空表示留在原地。`state` 要原样存回去。
 */
export function advanceNodeFollow(
  run: WorkflowRun | null | undefined,
  viewed: { nodeId: string; name: string; execId?: string; sessionId?: string } | null | undefined,
  state: NodeFollowState,
): { next: NodeViewTarget | null; state: NodeFollowState } {
  if (!run || !viewed) return { next: null, state: EMPTY_NODE_FOLLOW }
  const exec = viewedExecOfRun(run, viewed)
  if (!exec) return { next: null, state }

  if (state.armedExecId === exec.execId) {
    const jumped = followToNext(run, exec)
    return jumped.next
      ? { next: jumped.next, state: { armedExecId: '', lastStatus: jumped.status } }
      : { next: null, state: { armedExecId: exec.execId, lastStatus: exec.status } }
  }

  const prev = state.lastStatus
  if (exec.status !== 'succeeded') {
    return { next: null, state: { armedExecId: '', lastStatus: exec.status } }
  }
  // 只有「刚才还在跑 / 等你回答」→ 成功才算刚交接走。
  // 起点为空（详情晚到，点进来时还没拿到状态）时看运行本身是否还在跑：
  // 运行已结束 = 在回看历史节点，不跟随。
  const armed = prev === 'running' || prev === 'paused'
  const lateArrival = prev === '' && (run.status === 'running' || run.status === 'paused')
  if (!armed && !lateArrival) {
    return { next: null, state: { armedExecId: '', lastStatus: exec.status } }
  }
  const jumped = followToNext(run, exec)
  return jumped.next
    ? { next: jumped.next, state: { armedExecId: '', lastStatus: jumped.status } }
    : { next: null, state: { armedExecId: exec.execId, lastStatus: exec.status } }
}

/**
 * 从这次执行往后跟：下一步已经有记录就跳过去，它已经成功就继续往后跟。
 * 下一步还没开跑（返回 null）时把 armedExecId 留给调用方，等下次刷新再试。
 *
 * 一路都是已完成的步骤、走到某一步后面还没有记录时，返回**最后跳到的那个
 * 已完成步骤**（那里才是流程停下的地方），别把用户留在最开始那一步。
 */
function followToNext(
  run: WorkflowRun,
  exec: { nodeId: string; execId: string },
): { next: NodeViewTarget | null; status: string } {
  let cur = exec
  let visited: { target: NodeViewTarget; status: string } | null = null
  for (;;) {
    const next = nextHandoffExecution(run, cur.nodeId, cur.execId)
    if (!next) return visited ? { next: visited.target, status: visited.status } : { next: null, status: '' }
    const nextExec = viewedExecOfRun(run, { nodeId: next.nodeId, execId: next.execId })
    const target: NodeViewTarget = {
      nodeId: next.nodeId,
      name: next.name,
      execId: next.execId,
      sessionId: next.sessionId,
    }
    const status = nextExec?.status ?? ''
    visited = { target, status }
    if (nextExec?.status !== 'succeeded') return { next: target, status }
    cur = { nodeId: next.nodeId, execId: next.execId }
  }
}

/**
 * 节点会话视图显示什么：**只显示这一次执行自己的对话**。
 *
 * 一次执行一条会话之后，节点轮的每条消息都落在节点会话自己身上，聚合接口给每
 * 条消息盖上了它自己的 `sessionId`——所以「是不是这次执行的」直接看它。
 * 交接卡（handoff）是 AI 写在它那条回复里的 `card` 块，随消息一起属于这次执行，
 * 不再需要单独过滤；旧的 WorkflowConfirm 确认卡已经删除。
 */
export function filterMessagesForNode<
  T extends { agentId?: string; sessionId?: string },
>(messages: T[], target: { sessionId?: string; nodeId?: string; execId?: string }): T[] {
  const { sessionId } = target
  if (!sessionId) return []
  return messages.filter((m) => {
    // 聚合接口盖在消息上的归属（一次执行一条会话）。
    if (m.sessionId) return m.sessionId === sessionId
    // 老数据 / 单会话路径：消息写在运行会话里，靠 speaker 标出属于哪个节点。
    return m.agentId === sessionId
  })
}

/**
 * 节点视图的消息 = 按节点会话自己拉到的历史 + 运行聚合里的实时消息。
 *
 * 节点视图的分页（总数 / 还有多少条更早消息 / 加载更多）用的是**这条节点会话
 * 自己的**历史，不再借整条运行聚合的 total——那样会把别的节点的消息也算进来。
 * 但实时流只在运行聚合里，所以两份按 id 合并：
 * 同 id 以聚合里那份为准（流式内容更新），按 chat_history.id 排序。
 */
export function mergeNodeMessages(history: ChatMessage[], live: ChatMessage[]): ChatMessage[] {
  const byId = new Map<string, ChatMessage>()
  for (const m of history) byId.set(String(m.id), m)
  for (const m of live) byId.set(String(m.id), m)
  const merged = [...byId.values()]
  sortMessages(merged)
  return merged
}

/** 一条会话自己的历史分页（节点视图用）：从列表里取最旧/最新的数据库 id。 */
export function oldestDbMessageId(msgs: Array<{ id?: unknown }>): number | null {
  let oldest: number | null = null
  for (const m of msgs) {
    if (typeof m.id !== 'number') continue
    if (oldest === null || m.id < oldest) oldest = m.id
  }
  return oldest
}


