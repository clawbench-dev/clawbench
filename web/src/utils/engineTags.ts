/**
 * 引擎标记不该出现在气泡里：工作流的路由标签、入口澄清的结束标记、群聊的
 * 结束信号。服务端解析完会从库里删掉，但流式那一小段（以及旧数据）仍会把
 * 原文送到前端，所以渲染前再兜一层。
 *
 * 只处理「自闭合、没有正文」的标记；`<clawbench-mention>` 这类带正文的由
 * 各自的渲染逻辑处理，不能在这里一刀切。
 */
const RE_ENGINE_TAG = /<clawbench-(?:route|clarify-done|goal-satisfied|group-end)\b[^>]*>/gu

export function stripEngineTags(text: string): string {
  if (!text || !text.includes('<clawbench-')) return text
  return text.replace(RE_ENGINE_TAG, '').trim()
}
