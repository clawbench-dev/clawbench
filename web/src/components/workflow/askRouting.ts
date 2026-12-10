/**
 * 工作流运行会话里「提问卡片」的回答路由。
 *
 * 普通会话：提问卡片的 `send-message` 把答案当一条聊天消息发出去，那个回合就是
 * 被阻塞的回合。工作流运行会话不是这样——运行会话只承载消息，真正的阻塞方是
 * workflow 引擎里某个节点，答案必须走 `POST /api/workflow-runs/{id}/answer`
 * 喂回那一轮。这条规则放成纯函数，宿主（ChatPanelContent）只做 IO，方便单测。
 */
export interface WorkflowAnswerTarget {
  runId: string
  nodeId: string
}

/**
 * 判断一段要发出去的文本里是否有提问卡片的答案。
 *
 * 卡片提交会把每个问题拼成 "**1. 问题**" + 答案行。普通聊天里这段文本也照常
 * 发送，所以只有工作流会话需要额外分流；这里只回答「有没有答案」。
 */
export function looksLikeAskAnswer(text: string): boolean {
  if (!text.trim()) return false
  if (/^\*\*\s*1\.\s/m.test(text)) return true
  const markdownSections = text.split(/\n{2,}/).filter((s) => /^\*\*\s*\d+\./.test(s.trim()))
  if (markdownSections.length > 0) return true
  // 旧式文本标记的提问（<clawbench-ask-question>）已随卡片体系下线，
  // 不再有解析器可调；这里只认编号答案那两种形状。
  return false
}

/**
 * 卡片答案 → 喂给引擎的一句文本。
 *
 * 引擎侧按「最后一条用户消息」作为答案内容，所以这里只去掉卡片自己的渲染外壳
 * （markdown 提问栅栏），保留 "1. 问题：答案" 的结构——运行会话里以后回看也读得懂。
 */
export function normalizeAskAnswer(text: string): string {
  return text.trim()
}

/**
 * 解析这次 `send-message` 该发到哪。
 *
 * @param isWorkflowSession 当前会话是不是工作流运行会话
 * @param target 当前运行的目标（runId + 正在等回答的节点）
 * @param text 待发送文本
 * @returns 目标；`null` 表示照常走聊天发送（普通会话，或工作流里不是卡片答案）
 */
export function resolveWorkflowAskTarget(
  isWorkflowSession: boolean,
  target: WorkflowAnswerTarget | null,
  text: string,
): WorkflowAnswerTarget | null {
  if (!isWorkflowSession) return null
  if (!target || !target.runId || !target.nodeId) return null
  if (!looksLikeAskAnswer(text)) return null
  return target
}
