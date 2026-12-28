/**
 * 引擎标记不该出现在气泡里：群聊的结束 / 完成块。这些是 cb-schedule 围栏 + JSON 的引擎私有调度块（见 blockFence.ts），
 * 服务端解析完会从库里删掉，但流式那一小段（以及旧数据）仍会把原文送到
 * 前端，所以渲染前再兜一层。
 *
 * 只处理「状态块」（没有正文）；group-mention 这类带 target / text 的由
 * 各自的渲染逻辑处理，不能在这里一刀切。
 */
import {
  SCHED_GOAL_SATISFIED,
  SCHED_GROUP_END,
  SCHEDULE_LANGUAGE,
  stripBlocks,
} from '@/utils/blockFence.ts'

const STATUS_SIGNALS = new Set([SCHED_GOAL_SATISFIED, SCHED_GROUP_END])

export function stripEngineTags(text: string): string {
  if (!text || !text.toLowerCase().includes(SCHEDULE_LANGUAGE)) return text
  const out = stripBlocks(text, SCHEDULE_LANGUAGE, (b) => STATUS_SIGNALS.has(b.name))
  return out === text ? text : out.trim()
}
