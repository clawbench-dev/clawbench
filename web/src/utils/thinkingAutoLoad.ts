/**
 * Which thinking blocks the live view should auto-load, and how.
 *
 * Extracted from ContentBlocks' watcher so the selection can be tested without
 * mounting the component. The watcher re-evaluates on every streamed delta
 * (the blocks array is replaced each time), so this runs thousands of times per
 * turn — a returned id must therefore mean "there is actually something new to
 * fetch".
 */

export interface ThinkingAutoLoadBlock {
  type?: string
  think_id?: string
  in_progress?: boolean
  done?: boolean
}

export interface ThinkingAutoLoadState {
  /** The turn is over (the final reasoning rows are complete). */
  streaming: boolean
  /** Cached text for a block, if it was ever loaded. */
  cachedText: (thinkId: string) => string | undefined
  /** Whether the cached text is a mid-stream snapshot. */
  isProvisional: (thinkId: string) => boolean
  /** A failed load; retrying is the click path's job, not ours. */
  hasError: (thinkId: string) => boolean
  /** How many trailing blocks the live view renders open. */
  tailCount: number
}

/**
 * Returns entries to load: `p:<thinkId>` for a provisional (mid-stream)
 * snapshot, `f:<thinkId>` for the final text.
 */
export function thinkingAutoLoadIds(
  blocks: ThinkingAutoLoadBlock[] | undefined,
  state: ThinkingAutoLoadState,
): string[] {
  const list = blocks || []
  const turnOver = !state.streaming
  const tailStart = state.streaming ? Math.max(0, list.length - state.tailCount) : list.length
  const ids: string[] = []

  for (let bi = 0; bi < list.length; bi++) {
    const b = list[bi]
    if (b?.type !== 'thinking' || !b.think_id) continue
    const thinkId = b.think_id
    if (state.hasError(thinkId)) continue
    const cached = state.cachedText(thinkId)
    const provisional = state.isProvisional(thinkId)

    if (b.in_progress) {
      // Fetch the prefix once. After that the render path stitches the cached
      // snapshot with the live deltas, so another load returns the same text
      // and only forces a full re-render — measured: one block "loaded" 7000+
      // times in a single turn, i.e. once per streamed delta.
      if (cached === undefined) ids.push(`p:${thinkId}`)
      continue
    }
    if (!b.done) continue

    // Finished but holding a stale mid-stream snapshot: refetch only once the
    // turn is over, because `done` does not mean the text stopped growing
    // (thinking → thinking_done → content → thinking keeps appending).
    if (provisional) {
      if (turnOver) ids.push(`f:${thinkId}`)
      continue
    }
    if (cached !== undefined) continue

    // Never loaded and finished, but inside the tail the live view renders
    // open. Cached as provisional: the turn can still append to this block.
    if (bi >= tailStart) ids.push(`p:${thinkId}`)
  }

  return ids
}
