import type { WorkflowRun } from './api'

/**
 * 某节点在本运行里用过的全部节点会话 id（去重，按 iteration / execSeq 升序）。
 *
 * 一个节点在一次运行里只有一条节点会话（循环多轮、回答提问续跑、手动重跑
 * 都复用）；只有自动失败重试会新开一条。正常情况这里只有 1 个 id，自动重试
 * 多出来的那个也一并收进来，节点视图才能看到完整对话。
 */
export function nodeSessions(run: WorkflowRun | null | undefined, nodeId: string): string[] {
  const rows = (run?.nodes ?? [])
    .filter((n) => n.nodeId === nodeId && n.sessionId)
    .sort((a, b) => a.iteration - b.iteration || a.execSeq - b.execSeq)
  const out: string[] = []
  const seen = new Set<string>()
  for (const n of rows) {
    if (seen.has(n.sessionId)) continue
    seen.add(n.sessionId)
    out.push(n.sessionId)
  }
  return out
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
export function filterMessagesForNode<T extends { agentId?: string; blocks?: Array<{ name?: string }>; content?: string }>(messages: T[], sessionIds: string[]): T[] {
  const wanted = new Set(sessionIds)
  if (wanted.size === 0) return []
  return messages.filter((m) => (m.agentId !== undefined && wanted.has(m.agentId)) || hasWorkflowConfirmBlock(m))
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
