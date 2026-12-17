import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createQrPollLoop } from '@/composables/useQrLoginPoll'

function httpError(status: number) {
  return Object.assign(new Error(`HTTP ${status}`), { status })
}

describe('createQrPollLoop', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('polls until onView returns true', async () => {
    const loop = createQrPollLoop()
    const fetch = vi.fn()
      .mockResolvedValueOnce({ state: 'pending' })
      .mockResolvedValueOnce({ state: 'success' })
    const onView = vi.fn((v: { state: string }) => v.state === 'success')
    const p = loop.run({ interval: 100, fetch, onView })
    await vi.advanceTimersByTimeAsync(100)
    expect(onView).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(100)
    await p
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(onView).toHaveBeenCalledTimes(2)
  })

  it('stop() interrupts an in-flight sleep immediately', async () => {
    const loop = createQrPollLoop()
    const fetch = vi.fn().mockResolvedValue({ state: 'pending' })
    const p = loop.run({ interval: 10_000, fetch, onView: () => false })
    loop.stop()
    await p // resolves without waiting for the full interval
    expect(fetch).not.toHaveBeenCalled()
  })

  it('a superseding loop makes the old one exit without calling fetch', async () => {
    const loop = createQrPollLoop()
    const oldFetch = vi.fn()
    const newFetch = vi.fn().mockResolvedValue({ state: 'success' })
    const oldRun = loop.run({ interval: 100, fetch: oldFetch, onView: () => false })
    const newRun = loop.run({ interval: 100, fetch: newFetch, onView: () => true })
    await vi.advanceTimersByTimeAsync(100)
    await Promise.all([oldRun, newRun])
    expect(oldFetch).not.toHaveBeenCalled()
    expect(newFetch).toHaveBeenCalledTimes(1)
  })

  it('gives up after maxFailures consecutive errors, resetting on success', async () => {
    const loop = createQrPollLoop()
    const fetch = vi.fn()
      .mockRejectedValueOnce(new Error('net'))
      .mockRejectedValueOnce(new Error('net'))
      .mockResolvedValueOnce({ state: 'pending' }) // resets the counter
      .mockRejectedValueOnce(new Error('net'))
      .mockRejectedValueOnce(new Error('net'))
      .mockRejectedValueOnce(new Error('net'))
    const onGiveUp = vi.fn()
    const p = loop.run({ interval: 100, fetch, maxFailures: 3, onView: () => false, onGiveUp })
    await vi.advanceTimersByTimeAsync(600)
    await p
    expect(onGiveUp).toHaveBeenCalledWith(3)
    expect(fetch).toHaveBeenCalledTimes(6)
  })

  it('routes 4xx errors to onClientError; true stops, false retries', async () => {
    const loop = createQrPollLoop()
    const fetch = vi.fn()
      .mockRejectedValueOnce(httpError(404))
      .mockRejectedValueOnce(httpError(400))
      .mockResolvedValueOnce({ state: 'pending' })
    const onClientError = vi.fn()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true)
    const onView = vi.fn(() => false)
    const p = loop.run({ interval: 100, fetch, onClientError, onView, onGiveUp: () => {} })
    await vi.advanceTimersByTimeAsync(300)
    await p
    expect(onClientError).toHaveBeenNthCalledWith(1, 404, expect.any(Error))
    expect(onClientError).toHaveBeenNthCalledWith(2, 400, expect.any(Error))
    expect(onView).not.toHaveBeenCalled()
  })

  it('dispose() cancels the loop and blocks a pending onView result', async () => {
    const loop = createQrPollLoop()
    let releaseFetch!: (v: { state: string }) => void
    const fetch = vi.fn(() => new Promise<{ state: string }>(r => { releaseFetch = r }))
    const onView = vi.fn()
    const p = loop.run({ interval: 100, fetch, onView, onGiveUp: () => {} })
    await vi.advanceTimersByTimeAsync(100)
    expect(fetch).toHaveBeenCalledTimes(1)
    loop.dispose()
    expect(loop.cancelled).toBe(true)
    releaseFetch({ state: 'pending' })
    await p
    expect(onView).not.toHaveBeenCalled()
  })
})
