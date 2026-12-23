import type { WorkflowRun } from './api'

export interface NodeRound {
  iteration: number
  sessionId: string
  status?: string
}

/**
 * 某节点历次执行的轮次列表（每轮一个节点会话）。
 * 同一轮次取 execSeq 最大的一条；按轮次升序返回，最后一项就是最新一轮。
 */
export function nodeRounds(run: WorkflowRun | null | undefined, nodeId: string): NodeRound[] {
  const byIter = new Map<number, { iteration: number; sessionId: string; status?: string; execSeq: number }>()
  for (const n of run?.nodes ?? []) {
    if (n.nodeId !== nodeId || !n.sessionId) continue
    const prev = byIter.get(n.iteration)
    if (!prev || n.execSeq >= prev.execSeq) {
      byIter.set(n.iteration, { iteration: n.iteration, sessionId: n.sessionId, status: n.status, execSeq: n.execSeq })
    }
  }
  return [...byIter.values()]
    .sort((a, b) => a.iteration - b.iteration)
    .map(({ iteration, sessionId, status }) => ({ iteration, sessionId, status }))
}

/**
 * 节点会话视图显示：归属该节点会话（speaker）的消息，加上运行会话里的
 * 确认卡消息。
 *
 * 确认卡（WorkflowConfirm）是引擎写在运行会话里的一条 assistant 消息，没有
 * speaker（agent_id 为空）——它属于「这一步等你确认」，不属于某个节点会话。
 * 只按 speaker 过滤会把它滤掉，而总览视图又是节点图全景（不渲染消息列表），
 * 于是这张卡在界面上哪儿都看不到，流程就卡在「等你确认」动不了。
 *
 * 只额外放行「带 WorkflowConfirm 块」的消息：其它无 speaker 的系统行
 * （「第 N 步 · …」「等你回答」）仍然只在运行总览里看。
 */
export function filterMessagesForNode<T extends { agentId?: string; blocks?: Array<{ name?: string }>; content?: string }>(messages: T[], sessionId: string): T[] {
  return messages.filter((m) => m.agentId === sessionId || hasWorkflowConfirmBlock(m))
}

/** 一条消息里有没有 WorkflowConfirm 卡片块（它是引擎写的，没有 speaker）。 */
function hasWorkflowConfirmBlock(m: { blocks?: Array<{ name?: string }>; content?: string }): boolean {
  // 页面上的消息带已解析的 blocks；兜底再试一次 content 里的 JSON 信封。
  if (Array.isArray(m.blocks)) {
    return m.blocks.some((b) => b && b.name === 'WorkflowConfirm')
  }
  const raw = m.content
  if (!raw || typeof raw !== 'string') return false
  try {
    const parsed = JSON.parse(raw) as { blocks?: Array<{ name?: string }> }
    return Array.isArray(parsed.blocks) && parsed.blocks.some((b) => b && b.name === 'WorkflowConfirm')
  } catch {
    return false
  }
}
