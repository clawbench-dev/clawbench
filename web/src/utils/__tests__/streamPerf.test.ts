import { describe, it, expect, vi } from 'vitest'
import { taskChanged, StaticBlockCache } from '../streamPerf'


describe('taskChanged', () => {
  const baseTask = {
    status: 'active',
    name: 'test',
    cronExpr: '0 * * * *',
    runCount: 0,
    lastRunAt: null,
    nextRunAt: '2025-01-01',
    runningCount: 0,
    repeatMode: 'repeat',
    maxRuns: 0,
    agentId: 'agent-1',
  }

  it('returns true when oldTask is null', () => {
    expect(taskChanged(null, baseTask)).toBe(true)
  })

  it('returns true when newTask is null', () => {
    expect(taskChanged(baseTask, null)).toBe(true)
  })

  it('returns true when both are null', () => {
    expect(taskChanged(null, null)).toBe(true)
  })

  it('returns false when all key fields are the same', () => {
    expect(taskChanged(baseTask, { ...baseTask })).toBe(false)
  })

  it('returns false when extra non-key fields differ', () => {
    expect(taskChanged(baseTask, { ...baseTask, extraField: 'different' })).toBe(false)
  })

  it.each([
    ['status', 'paused'],
    ['name', 'renamed'],
    ['cronExpr', '0 0 * * *'],
    ['runCount', 5],
    ['lastRunAt', '2025-06-01'],
    ['nextRunAt', '2025-07-01'],
    ['runningCount', 3],
    ['repeatMode', 'once'],
    ['maxRuns', 10],
    ['agentId', 'agent-2'],
  ] as const)('returns true when %s differs', (key, value) => {
    expect(taskChanged(baseTask, { ...baseTask, [key]: value })).toBe(true)
  })
})

describe('StaticBlockCache', () => {
  it('returns undefined for cache miss', () => {
    const cache = new StaticBlockCache()
    expect(cache.get('msg1', 0, 'hello')).toBeUndefined()
  })

  it('stores and retrieves a value', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'hello', '<p>hello</p>')
    expect(cache.get('msg1', 0, 'hello')).toBe('<p>hello</p>')
  })

  it('clears all entries', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'a', '<p>a</p>')
    cache.set('msg2', 0, 'b', '<p>b</p>')
    cache.clear()
    expect(cache.get('msg1', 0, 'a')).toBeUndefined()
    expect(cache.get('msg2', 0, 'b')).toBeUndefined()
  })

  // ── Undefined text must not throw ──
  //
  // A text block persisted with empty content has NO `text` key at all:
  // ContentBlock.Text is `omitempty` in Go, so `{type:"text", text:""}` is
  // serialized as `{type:"text"}`. ContentBlocks.getBlockHtml passes
  // `block.text` straight through, so the key builder received undefined and
  // threw on `.length` — during render, which blanked the whole message
  // bubble (message 65835). The cache must tolerate it.
  it('tolerates undefined text without throwing', () => {
    const cache = new StaticBlockCache()
    expect(() => cache.get('msg1', 0, undefined as unknown as string)).not.toThrow()
    expect(() => cache.set('msg1', 0, undefined as unknown as string, '<p></p>')).not.toThrow()
    expect(cache.get('msg1', 0, undefined as unknown as string)).toBe('<p></p>')
  })

  it('keys undefined text the same as empty text', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, undefined as unknown as string, '<p></p>')
    expect(cache.get('msg1', 0, '')).toBe('<p></p>')
  })

  // ── Bounded retention (LRU) ──
  //
  // The cache is deliberately NOT cleared on session/project switch (keys are
  // globally-unique DB message ids), so it needs a bound. These tests pin the
  // eviction policy: least-recently-USED, not simply oldest-inserted.

  it('retains entries across a simulated session switch (no clear)', () => {
    const cache = new StaticBlockCache()
    cache.set('session-a-msg', 0, 'text', '<p>from session A</p>')

    // A session switch no longer calls clear(); the old entry must survive.
    cache.set('session-b-msg', 0, 'text', '<p>from session B</p>')

    expect(cache.get('session-a-msg', 0, 'text')).toBe('<p>from session A</p>')
    expect(cache.get('session-b-msg', 0, 'text')).toBe('<p>from session B</p>')
  })

  it('evicts least-recently-used entries once over the cap', () => {
    const cache = new StaticBlockCache()
    const MAX = 3000

    for (let i = 0; i < MAX; i++) {
      cache.set(`msg${i}`, 0, 'text', `<p>${i}</p>`)
    }
    expect(cache.size).toBe(MAX)

    // Refresh msg0 so it becomes the most recently used.
    expect(cache.get('msg0', 0, 'text')).toBe('<p>0</p>')

    // One more insert pushes us over the cap.
    cache.set('msg-overflow', 0, 'text', '<p>new</p>')
    expect(cache.size).toBe(MAX)

    // msg0 was touched, so it must survive; msg1 (next oldest) is evicted.
    expect(cache.get('msg0', 0, 'text')).toBe('<p>0</p>')
    expect(cache.get('msg1', 0, 'text')).toBeUndefined()
    expect(cache.get('msg-overflow', 0, 'text')).toBe('<p>new</p>')
  })

  it('re-setting an existing key refreshes its recency and does not grow the cache', () => {
    const cache = new StaticBlockCache()
    const MAX = 3000

    for (let i = 0; i < MAX; i++) {
      cache.set(`msg${i}`, 0, 'text', `<p>${i}</p>`)
    }

    // Overwrite the oldest entry — same key, new value.
    cache.set('msg0', 0, 'text', '<p>updated</p>')
    expect(cache.size).toBe(MAX)

    cache.set('msg-overflow', 0, 'text', '<p>new</p>')
    expect(cache.size).toBe(MAX)

    // msg0 was re-set (most recent), so msg1 is the eviction victim.
    expect(cache.get('msg0', 0, 'text')).toBe('<p>updated</p>')
    expect(cache.get('msg1', 0, 'text')).toBeUndefined()
  })

  it('eviction also drops the deferred flag for the evicted key', () => {
    const cache = new StaticBlockCache()
    const MAX = 3000

    cache.set('oldest', 0, 'text', '<p>old</p>', true)
    expect(cache.isDeferred('oldest', 0, 'text')).toBe(true)

    for (let i = 0; i < MAX; i++) {
      cache.set(`msg${i}`, 0, 'text', `<p>${i}</p>`)
    }

    // 'oldest' was evicted, so its deferred flag must be gone too — otherwise
    // scheduleUpgrade would keep chasing a key that is no longer cached.
    expect(cache.isDeferred('oldest', 0, 'text')).toBe(false)
    expect(cache.deferredCount).toBe(0)
  })

  it('differentiates by msgId', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'text', '<p>A</p>')
    cache.set('msg2', 0, 'text', '<p>B</p>')
    expect(cache.get('msg1', 0, 'text')).toBe('<p>A</p>')
    expect(cache.get('msg2', 0, 'text')).toBe('<p>B</p>')
  })

  it('differentiates by blockIdx', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'text', '<p>A</p>')
    cache.set('msg1', 1, 'text', '<p>B</p>')
    expect(cache.get('msg1', 0, 'text')).toBe('<p>A</p>')
    expect(cache.get('msg1', 1, 'text')).toBe('<p>B</p>')
  })

  it('differentiates by text content', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'hello', '<p>hello</p>')
    expect(cache.get('msg1', 0, 'world')).toBeUndefined()
  })

  it('makeKey uses text length as part of key', () => {
    const cache = new StaticBlockCache()
    // Two strings with same prefix/suffix but different length
    const short = 'ab'
    const long = 'a123456789012345678901234567890b'
    cache.set('msg1', 0, short, '<p>short</p>')
    cache.set('msg1', 0, long, '<p>long</p>')
    expect(cache.get('msg1', 0, short)).toBe('<p>short</p>')
    expect(cache.get('msg1', 0, long)).toBe('<p>long</p>')
  })

  it('makeKey omits prefix when text length <= 40', () => {
    const cache = new StaticBlockCache()
    const text40 = 'a'.repeat(40)
    const text41 = 'a'.repeat(41)
    // Both have same length-based suffix behavior, but different text.length (40 vs 41)
    // so keys differ
    cache.set('msg1', 0, text40, '<p>40</p>')
    cache.set('msg1', 0, text41, '<p>41</p>')
    expect(cache.get('msg1', 0, text40)).toBe('<p>40</p>')
    expect(cache.get('msg1', 0, text41)).toBe('<p>41</p>')
  })

  it('makeKey includes prefix for text length > 40', () => {
    const cache = new StaticBlockCache()
    // 42 chars: first 20 differ, last 20 same
    const textA = 'aaaaaaaaaaaaaaaaaaaa' + 'x'.repeat(2) + 'bbbbbbbbbbbbbbbbbbbb' // prefix=aaa..., suffix=bbb...
    const textB = 'cccccccccccccccccccc' + 'x'.repeat(2) + 'bbbbbbbbbbbbbbbbbbbb' // prefix=ccc..., suffix=bbb...
    cache.set('msg1', 0, textA, '<p>A</p>')
    expect(cache.get('msg1', 0, textB)).toBeUndefined()
  })

  it('accepts numeric msgId', () => {
    const cache = new StaticBlockCache()
    cache.set(42, 0, 'text', '<p>ok</p>')
    expect(cache.get(42, 0, 'text')).toBe('<p>ok</p>')
  })

  // ── Deferred enhancement support ──

  it('tracks deferred entries', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'text', '<p>basic</p>', true)
    expect(cache.isDeferred('msg1', 0, 'text')).toBe(true)
    expect(cache.deferredCount).toBe(1)
  })

  it('non-deferred entries are not tracked as deferred', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'text', '<p>full</p>', false)
    expect(cache.isDeferred('msg1', 0, 'text')).toBe(false)
    expect(cache.deferredCount).toBe(0)
  })

  it('markUpgraded removes entry from deferred set', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'text', '<p>basic</p>', true)
    expect(cache.isDeferred('msg1', 0, 'text')).toBe(true)

    cache.markUpgraded('msg1', 0, 'text')
    expect(cache.isDeferred('msg1', 0, 'text')).toBe(false)
    expect(cache.deferredCount).toBe(0)
  })

  it('setUpgradeFn and scheduleUpgrade invoke the fn', async () => {
    const cache = new StaticBlockCache()
    const upgradeFn = vi.fn()
    cache.setUpgradeFn(upgradeFn)

    cache.set('msg1', 0, 'text', '<p>basic</p>', true)
    cache.scheduleUpgrade()

    // Wait for the idle callback (rAF in jsdom) to run the upgrade.
    await vi.waitFor(() => {
      expect(upgradeFn).toHaveBeenCalledTimes(1)
    })
  })

  it('scheduleUpgrade does nothing when no deferred entries', async () => {
    const cache = new StaticBlockCache()
    const upgradeFn = vi.fn()
    cache.setUpgradeFn(upgradeFn)

    cache.scheduleUpgrade()

    // Deliberate: asserts the ABSENCE of the idle callback, so there is no
    // condition to wait for — give the scheduler a couple of frames instead.
    await new Promise(r => setTimeout(r, 50))

    expect(upgradeFn).not.toHaveBeenCalled()
  })

  it('scheduleUpgrade does not double-schedule', async () => {
    const cache = new StaticBlockCache()
    const upgradeFn = vi.fn()
    cache.setUpgradeFn(upgradeFn)

    cache.set('msg1', 0, 'text', '<p>basic</p>', true)
    cache.scheduleUpgrade()
    cache.scheduleUpgrade() // second call should be a no-op

    await vi.waitFor(() => {
      expect(upgradeFn).toHaveBeenCalledTimes(1)
    })
    // Still exactly one call after the scheduler has settled.
    await new Promise(r => setTimeout(r, 20))
    expect(upgradeFn).toHaveBeenCalledTimes(1)
  })

  it('clear resets deferred state', () => {
    const cache = new StaticBlockCache()
    cache.set('msg1', 0, 'text', '<p>basic</p>', true)
    expect(cache.deferredCount).toBe(1)

    cache.clear()
    expect(cache.deferredCount).toBe(0)
    expect(cache.isDeferred('msg1', 0, 'text')).toBe(false)
  })
})
