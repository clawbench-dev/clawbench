import { describe, expect, it, vi } from 'vitest'
import { thinkingAutoLoadIds, type ThinkingAutoLoadBlock } from '@/utils/thinkingAutoLoad'

function state(overrides: Partial<Parameters<typeof thinkingAutoLoadIds>[1]> = {}) {
  return {
    streaming: true,
    cachedText: () => undefined,
    isProvisional: () => false,
    hasError: () => false,
    tailCount: 3,
    ...overrides,
  }
}

const streamingThinking = (thinkId = 'th1'): ThinkingAutoLoadBlock =>
  ({ type: 'thinking', think_id: thinkId, in_progress: true })
const doneThinking = (thinkId = 'th1'): ThinkingAutoLoadBlock =>
  ({ type: 'thinking', think_id: thinkId, done: true })

describe('thinkingAutoLoadIds', () => {
  it('fetches a streaming block whose prefix is not cached yet', () => {
    expect(thinkingAutoLoadIds([streamingThinking()], state())).toEqual(['p:th1'])
  })

  it('does not re-fetch a streaming block that already has its prefix', () => {
    // The watcher re-runs on every streamed delta. Re-loading a cached prefix
    // returns the same text and forces a full re-render — one block was
    // "loaded" 7000+ times in a single turn before this guard.
    const cachedText = vi.fn(() => 'prefix')
    expect(thinkingAutoLoadIds([streamingThinking()], state({ cachedText }))).toEqual([])
    expect(cachedText).toHaveBeenCalledWith('th1')
  })

  it('refetches a stale mid-stream snapshot only once the turn is over', () => {
    const opts = { isProvisional: () => true, cachedText: () => 'partial' }
    expect(thinkingAutoLoadIds([doneThinking()], state({ ...opts, streaming: true }))).toEqual([])
    expect(thinkingAutoLoadIds([doneThinking()], state({ ...opts, streaming: false }))).toEqual(['f:th1'])
  })

  it('loads a finished block that was never loaded, but only in the rendered tail', () => {
    const blocks = [
      doneThinking('old'),
      doneThinking('mid'),
      { type: 'text', text: 'x' },
      doneThinking('tail'),
    ]
    // tailCount=2 → only the last two entries are eligible.
    expect(thinkingAutoLoadIds(blocks, state({ tailCount: 2 }))).toEqual(['p:tail'])
  })

  it('does not bulk-load finished blocks that were never loaded', () => {
    // A finished conversation keeps lazy-load-on-click; only the streaming tail
    // is preloaded. (Refetching a stale provisional snapshot is separate.)
    const blocks = [doneThinking('a'), doneThinking('b')]
    expect(thinkingAutoLoadIds(blocks, state({ streaming: false }))).toEqual([])
  })

  it('skips blocks with a failed load, without a think_id, or not thinking', () => {
    const blocks: ThinkingAutoLoadBlock[] = [
      { type: 'thinking', think_id: 'bad', in_progress: true },
      { type: 'thinking', in_progress: true },
      { type: 'text', text: 'hi' },
    ]
    expect(thinkingAutoLoadIds(blocks, state({ hasError: (id) => id === 'bad' }))).toEqual([])
  })

  it('tolerates a missing block list', () => {
    expect(thinkingAutoLoadIds(undefined, state())).toEqual([])
  })
})
