import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  ensureToolCallDetail,
  getToolCallDetail,
  resetToolCallDetails,
  toolCallDetailKey,
} from '@/composables/useToolCallDetail'
import { clearShareSessionData, setShareSessionData } from '@/share/shareMode'

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status })
}

describe('useToolCallDetail', () => {
  beforeEach(() => {
    resetToolCallDetails()
    clearShareSessionData()
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('loads a tool call once and serves the rest from the cache', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse({ name: 'mcp__todo__list_todos', input: { a: 1 }, output: '{"todos":[]}', done: true, status: 'success', duration_ms: 120 }),
    )

    const first = await ensureToolCallDetail({ msgId: 9, toolId: 'c1' })
    expect(first?.state).toBe('ready')
    expect(first?.input).toEqual({ a: 1 })
    expect(first?.output).toBe('{"todos":[]}')
    expect(first?.durationMs).toBe(120)
    expect(getToolCallDetail(9, 'c1')).toMatchObject({ state: 'ready', output: '{"todos":[]}' })

    // Second ensure: same key, no network.
    const second = await ensureToolCallDetail({ msgId: 9, toolId: 'c1' })
    expect(second?.state).toBe('ready')
    expect(fetchSpy).toHaveBeenCalledTimes(1)
    expect(fetchSpy).toHaveBeenCalledWith('/api/ai/chat/tool-call?tool_id=c1&message_id=9')
  })

  it('dedupes concurrent ensures for the same tool call', async () => {
    let resolve!: (r: Response) => void
    const pending = new Promise<Response>((r) => { resolve = r })
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockReturnValueOnce(pending as Promise<Response>)

    const a = ensureToolCallDetail({ msgId: 9, toolId: 'c2' })
    const b = ensureToolCallDetail({ msgId: 9, toolId: 'c2' })
    expect(fetchSpy).toHaveBeenCalledTimes(1)

    resolve(jsonResponse({ input: {}, output: 'done!', done: true }))
    const [ra, rb] = await Promise.all([a, b])
    expect(ra?.output).toBe('done!')
    expect(rb?.output).toBe('done!')
    expect(getToolCallDetail(9, 'c2')?.state).toBe('ready')
  })

  it('appends session_id only when one is given', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(jsonResponse({ input: {}, done: true })))
    await ensureToolCallDetail({ msgId: 7, toolId: 'e1', sessionId: 'sess-abc' })
    expect(fetchSpy).toHaveBeenCalledWith('/api/ai/chat/tool-call?tool_id=e1&message_id=7&session_id=sess-abc')
    await ensureToolCallDetail({ msgId: 7, toolId: 'e2' })
    expect(fetchSpy).toHaveBeenCalledWith('/api/ai/chat/tool-call?tool_id=e2&message_id=7')
  })

  // The chat_tool_calls row is written by the executor's periodic flush, so a
  // 404 right after a tool finishes is expected: retry a few times before
  // giving up, and turn ready the moment the row shows up.
  it('retries a 404 and turns ready when the record lands', async () => {
    vi.useFakeTimers()
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(new Response('', { status: 404 }))
      .mockResolvedValueOnce(jsonResponse({ input: { title: 'x' }, output: 'ok', done: true, status: 'success' }))

    const p = ensureToolCallDetail({ msgId: 10, toolId: 'c3' })
    await vi.advanceTimersByTimeAsync(0)
    expect(getToolCallDetail(10, 'c3')?.state).toBe('loading')
    await vi.advanceTimersByTimeAsync(800)
    const entry = await p
    expect(entry?.state).toBe('ready')
    expect(entry?.output).toBe('ok')
    expect(fetchSpy).toHaveBeenCalledTimes(2)
  })

  it('gives up after the retries and reports the record missing', async () => {
    vi.useFakeTimers()
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(new Response('', { status: 404 })))

    const p = ensureToolCallDetail({ msgId: 10, toolId: 'c4' })
    // Flush the first attempt's microtask so its sleep is registered, then let
    // the three waits elapse.
    await vi.advanceTimersByTimeAsync(0)
    await vi.advanceTimersByTimeAsync(800)
    await vi.advanceTimersByTimeAsync(800)
    await vi.advanceTimersByTimeAsync(800)
    const entry = await p
    expect(entry?.state).toBe('missing')
    expect(fetchSpy).toHaveBeenCalledTimes(4)

    // missing / failed are not cache hits — a later caller (opening the
    // drawer, a forced refresh) starts a fresh round.
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse({ input: {}, output: 'arrived', done: true }))
    const retried = await ensureToolCallDetail({ msgId: 10, toolId: 'c4' })
    expect(retried?.state).toBe('ready')
    expect(retried?.output).toBe('arrived')
  })

  it('marks a non-404 failure as failed and logs it once', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(new Response('', { status: 500 }))
    const entry = await ensureToolCallDetail({ msgId: 11, toolId: 'c5' })
    expect(entry?.state).toBe('failed')
    // force retries, so a failed record can be recovered on demand.
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse({ input: {}, output: 'later', done: true }))
    const again = await ensureToolCallDetail({ msgId: 11, toolId: 'c5', force: true })
    expect(again?.state).toBe('ready')
    expect(again?.output).toBe('later')
  })

  // force exists for "the cached copy was fetched while the tool was still
  // running": the completion must not be answered from the half-finished cache.
  it('force refetches a ready entry', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(jsonResponse({ input: {}, output: 'half', done: false }))
      .mockResolvedValueOnce(jsonResponse({ input: {}, output: 'full', done: true }))

    await ensureToolCallDetail({ msgId: 12, toolId: 'c6' })
    expect(getToolCallDetail(12, 'c6')?.output).toBe('half')
    await ensureToolCallDetail({ msgId: 12, toolId: 'c6', force: true })
    expect(getToolCallDetail(12, 'c6')?.output).toBe('full')
    expect(fetchSpy).toHaveBeenCalledTimes(2)
  })

  // Session-share pages inline every tool call; a forced refresh must never hit
  // the authenticated endpoint from there.
  it('reads the share snapshot without touching the network', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    setShareSessionData(new Map(), new Map([
      ['5:sh1', { input: { cmd: 'ls' }, output: 'file.txt', status: 'success', done: true, durationMs: 12 }],
    ]))
    const entry = await ensureToolCallDetail({ msgId: 5, toolId: 'sh1', force: true })
    expect(entry?.state).toBe('ready')
    expect(entry?.input).toEqual({ cmd: 'ls' })
    expect(entry?.output).toBe('file.txt')
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('ignores empty identifiers', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    expect(await ensureToolCallDetail({ msgId: '', toolId: 'x' })).toBeUndefined()
    expect(await ensureToolCallDetail({ msgId: 1, toolId: '' })).toBeUndefined()
    expect(getToolCallDetail('', 'x')).toBeUndefined()
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('reset clears the cache', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse({ input: {}, output: 'v', done: true }))
    await ensureToolCallDetail({ msgId: 13, toolId: 'c7' })
    expect(getToolCallDetail(13, 'c7')?.state).toBe('ready')
    resetToolCallDetails()
    expect(getToolCallDetail(13, 'c7')).toBeUndefined()
  })

  it('builds the cache key the way the share snapshot does', () => {
    expect(toolCallDetailKey(7, 'call_1')).toBe('7:call_1')
  })
})
