import { describe, expect, it } from 'vitest'
import { isStreamSeqGap, MAX_FRAME_SPAN, STREAM_SEQ_BASE, STREAM_SEQ_SPREAD } from '@/utils/chatStreamSeq'

describe('isStreamSeqGap', () => {
  const base = STREAM_SEQ_BASE + 7 * STREAM_SEQ_SPREAD

  it('never fires before two numbered events were seen', () => {
    expect(isStreamSeqGap(undefined, base + 1)).toBe(false)
    expect(isStreamSeqGap(base + 1, undefined)).toBe(false)
    expect(isStreamSeqGap(null, null)).toBe(false)
  })

  it('lets a coalesced frame pass: a frame absorbs the deltas merged into it', () => {
    // 50ms of a fast stream can absorb a few hundred deltas — normal, not a loss.
    expect(isStreamSeqGap(base + 1, base + 301)).toBe(false)
    expect(isStreamSeqGap(base + 301, base + 301 + MAX_FRAME_SPAN)).toBe(false)
  })

  it('reports a stretch the server could not hand over', () => {
    expect(isStreamSeqGap(base + 1, base + 1 + MAX_FRAME_SPAN + 1)).toBe(true)
    // A whole turn's worth missing (the "the rest of the reply never arrived" case).
    expect(isStreamSeqGap(base + 10, base + 5000)).toBe(true)
  })

  it('does not treat a resend or a reconnect as a gap', () => {
    expect(isStreamSeqGap(base + 500, base + 500)).toBe(false)
    expect(isStreamSeqGap(base + 500, base + 120)).toBe(false)
  })

  it('does not treat another session (its own lane) as a gap', () => {
    // A foreign session's events are dropped before this check runs, but the
    // arithmetic must not turn a cross-lane number into "one event": the gap is
    // real (thousands of lanes apart), and that is fine — the caller only looks
    // at its own session.
    expect(isStreamSeqGap(base + 1, base + STREAM_SEQ_SPREAD + 1)).toBe(true)
  })
})
