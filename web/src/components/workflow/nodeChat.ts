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

/** 节点会话视图只显示归属该节点会话（speaker）的消息。 */
export function filterMessagesForNode<T extends { agentId?: string }>(messages: T[], sessionId: string): T[] {
  return messages.filter((m) => m.agentId === sessionId)
}
