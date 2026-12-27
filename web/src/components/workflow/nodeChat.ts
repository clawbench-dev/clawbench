import type { NodeStatus, WorkflowRun } from './api'
import { sortMessages, type ChatMessage } from '@/utils/chatStreamUtils'

/**
 * 工作流运行里「一次节点执行」的一条记录（`workflow_run_nodes` 一行）。
 *
 * **一次执行就是一条会话**：只有「回答提问后续跑」「服务重启后继续」沿用同一条
 * 会话，首次、循环回边、自动失败重试都新开一条。所以点进节点的某一
 * 次执行，看到的就是它自己的对话，不会和别的轮次混在一起。
 */
export interface NodeExecution {
  execId: string
  sessionId: string
  status: NodeStatus
  iteration: number
  attempt: number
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
      sessionId: n.sessionId,
      status: n.status,
      iteration: n.iteration,
      attempt: n.attempt,
      execSeq: n.execSeq,
      output: n.output,
      error: n.error,
      startedAt: n.startedAt,
      finishedAt: n.finishedAt,
    }))
}

/** 节点视图里当前选中的那次执行。 */
export interface NodeViewTarget {
  nodeId: string
  name: string
  sessionId: string
  execId: string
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


