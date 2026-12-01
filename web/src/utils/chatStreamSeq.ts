/**
 * 会话事件流：前端侧的断档检测。
 *
 * 为什么需要
 * ----------
 * 一轮回复原来是一条一条「增量」发来的，某些中转环节队列满了就把增量直接丢
 * 掉，界面上表现为「这条回复莫名缺了一块、编号从 1 跳到 4」，而数据库里的正文
 * 是完整的 —— 用户没有任何办法知道少了东西。
 *
 * 服务端现在做两件事：给同一条会话的每个事件编连续的号（`stream_seq`），并把
 * 客户端没收到的帧补发一遍。所以「收到一个号，但中间缺了一段」意味着真正的丢
 * 失；此时的正确反应是去拉一次历史（那里有完整正文），而不是继续渲染一条看不
 * 出破绽的回复。
 *
 * 哪些「跳号」是正常的
 * --------------------
 *   - 合并帧：服务端每 50ms 把同一块的增量合成一帧，这一帧只带其中第一条的号
 *     —— 所以正常情况下每帧都会跳几十到几百号。
 *   - 订阅时补发：中途订阅拿到的 stream_start 用的是服务端单独的一段号。
 *   - 别的会话：会话之间的号隔得很远。
 *
 * 只有「跨过超过一整段」才算缺口，阈值取得比任何一帧能吸收的都大，因此合并帧
 * 永远不会误报；真正的丢失（整批丢掉、一路丢到订阅者队列满）才会跨过这么多。
 */

/** 序号区段的起点（与 Go 侧 streamSeqBase 一致）。 */
export const STREAM_SEQ_BASE = 2 ** 50
/** 会话之间的间隔与每个会话可用的号段（与 Go 侧 streamSeqSpread / LaneSpan 一致）。 */
export const STREAM_SEQ_SPREAD = 2 ** 30
export const STREAM_SEQ_LANE_SPAN = 2 ** 28

/**
 * 单个帧最多能跨过的号数：一帧吸收 50ms 窗口内的增量（实测几百），留足余量。
 * 超过它就只可能是整段丢失。
 */
export const MAX_FRAME_SPAN = 4096

/**
 * 判断 (prev, next) 之间是否丢了一段。
 *
 * - 任一为空 / next 不大于 prev：不是缺口（倒退是重发或重连的痕迹）。
 * - next - prev 超过一轮回复里任何一帧的跨度：缺了一段。
 */
export function isStreamSeqGap(prev: number | null | undefined, next: number | null | undefined): boolean {
  if (!prev || !next) return false
  if (next <= prev) return false
  return next - prev > MAX_FRAME_SPAN
}
