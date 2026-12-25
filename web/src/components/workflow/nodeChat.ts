import type { NodeStatus, WorkflowRun } from './api'
import { sortMessages, type ChatMessage } from '@/utils/chatStreamUtils'

/**
 * 工作流运行里「一次节点执行」的一条记录（`workflow_run_nodes` 一行）。
 *
 * **一次执行就是一条会话**：只有「回答提问后续跑」「服务重启后继续」沿用同一条
 * 会话，首次、循环回边、手动重跑、自动失败重试都新开一条。所以点进节点的某一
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
 * 节点会话视图显示什么：**只显示这一次执行自己的对话**，外加属于这一次执行的
 * 确认卡。
 *
 * 一次执行一条会话之后，节点轮的每条消息都落在节点会话自己身上，聚合接口给每
 * 条消息盖上了它自己的 `sessionId`——所以「是不是这次执行的」直接看它。
 *
 * 确认卡（WorkflowConfirm）是另一回事：它由引擎写在**运行会话**里（跨节点的东
 * 西都放那边），没有 speaker，属于「这一步等你确认」而不属于某个节点会话。只按
 * 会话过滤会把它滤掉，节点视图里就再也点不了「通过 / 打回 / 终止」，流程卡死在
 * 等待态。卡上带着 `execId`（老卡没有），有就只认这一次执行的卡；没有就退回按
 * 节点 id 认——同一节点多次执行时，别的轮次的卡不该一起出现在这里。
 */
export function filterMessagesForNode<
  T extends { agentId?: string; sessionId?: string; blocks?: Array<{ name?: string; input?: unknown }>; content?: string },
>(messages: T[], target: { sessionId?: string; nodeId?: string; execId?: string }): T[] {
  const { sessionId, nodeId, execId } = target
  return messages.filter((m) => {
    if (sessionId) {
      // 聚合接口盖在消息上的归属（一次执行一条会话）。
      if (m.sessionId) {
        if (m.sessionId === sessionId) return true
      } else if (m.agentId === sessionId) {
        // 老数据 / 单会话路径：消息写在运行会话里，靠 speaker 标出属于哪个节点。
        return true
      }
    }
    return isThisExecutionsConfirmCard(m, nodeId, execId)
  })
}

/** 这条消息是不是「这一步、这次执行」的确认卡。 */
function isThisExecutionsConfirmCard(
  m: { blocks?: Array<{ name?: string; input?: unknown }>; content?: string },
  nodeId: string | undefined,
  execId: string | undefined,
): boolean {
  if (!nodeId) return false
  const blocks = Array.isArray(m.blocks) ? m.blocks : parseBlocks(m.content)
  if (!blocks) return false
  for (const b of blocks) {
    if (!b || b.name !== 'WorkflowConfirm') continue
    const input = blockInput(b, m.content)
    if (!input) continue
    if (String(input.nodeId ?? '') !== nodeId) continue
    const cardExec = String(input.execId ?? '')
    if (cardExec && execId) return cardExec === execId
    return true
  }
  return false
}

/**
 * 节点视图的消息 = 按节点会话自己拉到的历史 + 运行聚合里的实时消息。
 *
 * 节点视图的分页（总数 / 还有多少条更早消息 / 加载更多）用的是**这条节点会话
 * 自己的**历史，不再借整条运行聚合的 total——那样会把别的节点的消息也算进来。
 * 但实时流（以及写在运行会话里的确认卡）只在运行聚合里，所以两份按 id 合并：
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

/** 页面上的消息带已解析的 blocks；兜底再试一次 content 里的 JSON 信封。 */
function parseBlocks(content: string | undefined): Array<{ name?: string; input?: unknown }> | null {
  if (!content || typeof content !== 'string') return null
  try {
    const parsed = JSON.parse(content) as { blocks?: Array<{ name?: string; input?: unknown }> }
    return Array.isArray(parsed.blocks) ? parsed.blocks : null
  } catch {
    return null
  }
}

/** 取块的 input（有的块直接把 input 挂在块上，有的只在 content 信封里）。 */
function blockInput(b: { name?: string; input?: unknown }, content: string | undefined): Record<string, unknown> | null {
  const raw = b.input ?? undefined
  if (raw && typeof raw === 'object') return raw as Record<string, unknown>
  for (const cand of parseBlocks(content) ?? []) {
    if (cand.name === b.name && cand.input && typeof cand.input === 'object') {
      return cand.input as Record<string, unknown>
    }
  }
  return null
}
