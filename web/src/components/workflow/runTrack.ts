/**
 * 会话行上的运行进度轨道：一个点代表一步，点之间用短线连起来。
 *
 * 节点数不多时点与节点一一对应；超过上限就按比例折算，避免一行塞几十个点。
 * 这里只算「每个点是什么状态」，怎么画交给 CSS。
 */
export type RunTrackDotState = 'done' | 'active' | 'failed' | 'todo'

export interface RunTrackDot {
  state: RunTrackDotState
}

/** 一行最多画几个点。再多就按比例折算，最后一个点代表剩下的几步。 */
export const MAX_TRACK_DOTS = 8

/** 还在推进、当前节点值得标出来的状态。 */
const ACTIVE_STATUSES = new Set(['running', 'waiting_input', 'waiting_approval'])

/** 停在某个节点上没走完的状态（该点标红）。 */
const FAILED_STATUSES = new Set(['failed', 'interrupted', 'stale'])

export function buildRunTrack(
  run: { status?: string; totalNodes?: number; doneNodes?: number } | null | undefined,
): RunTrackDot[] {
  const total = run?.totalNodes || 0
  if (!run || total <= 0) return []

  const done = Math.max(0, Math.min(run.doneNodes || 0, total))
  const shown = Math.min(total, MAX_TRACK_DOTS)
  const active = ACTIVE_STATUSES.has(run.status || '')
  const failed = FAILED_STATUSES.has(run.status || '')

  const dots: RunTrackDot[] = []
  for (let i = 0; i < shown; i++) {
    // 节点多于上限时第 i 个点代表 [start, next) 这一段；否则就是一个节点。
    const start = total <= MAX_TRACK_DOTS ? i : Math.floor((i * total) / shown)
    let state: RunTrackDotState = 'todo'
    if (start < done) state = 'done'
    else if (start === done && active) state = 'active'
    else if (start === done && failed) state = 'failed'
    dots.push({ state })
  }
  return dots
}
