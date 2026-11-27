import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
  apiDelete: vi.fn(),
  apiPatch: vi.fn(),
}))

import { apiDelete, apiGet, apiPatch } from '@/utils/api'
import { _resetScheduledMessagesForTest, useScheduledMessages } from '../useScheduledMessages'

const pendingRow = (overrides = {}) => ({
  id: 1,
  sessionId: 's1',
  text: 'do a review',
  sendAt: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
  status: 'pending',
  ...overrides,
})

describe('useScheduledMessages', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    _resetScheduledMessagesForTest()
    vi.useRealTimers()
  })

  // The composable arms a timer for the nearest send time; leaving it armed
  // keeps a live handle after the test ends (vitest reports it as a leak).
  afterEach(() => { _resetScheduledMessagesForTest() })

  it('loads the session list and exposes only pending entries', async () => {
    apiGet.mockResolvedValue({
      items: [
        pendingRow({ id: 1 }),
        pendingRow({ id: 2, status: 'sent', error: '' }),
      ],
    })
    const { items, pending, refresh } = useScheduledMessages()

    await refresh('s1')

    expect(apiGet).toHaveBeenCalledWith('/api/ai/scheduled?session_id=s1')
    expect(items.value).toHaveLength(2)
    expect(pending.value.map(m => m.id)).toEqual([1])
  })

  it('clears the list when the session id is empty (no session open)', async () => {
    apiGet.mockResolvedValue({ items: [pendingRow()] })
    const { items, refresh } = useScheduledMessages()
    await refresh('s1')
    expect(items.value).toHaveLength(1)

    await refresh('')
    expect(items.value).toEqual([])
    expect(apiGet).toHaveBeenCalledTimes(1)
  })

  it('keeps the current list when a refresh fails', async () => {
    apiGet.mockResolvedValueOnce({ items: [pendingRow()] })
    const { items, refresh } = useScheduledMessages()
    await refresh('s1')

    apiGet.mockRejectedValueOnce(new Error('offline'))
    await refresh('s1')

    // A failed refresh must not blank the bar: the messages are still scheduled
    // on the server, and hiding them would read as "they were lost".
    expect(items.value).toHaveLength(1)
  })

  it('cancels by id and reloads', async () => {
    apiGet.mockResolvedValue({ items: [pendingRow()] })
    apiDelete.mockResolvedValue({ ok: true })
    const { refresh, cancel } = useScheduledMessages()
    await refresh('s1')

    const ok = await cancel(1)

    expect(ok).toBe(true)
    expect(apiDelete).toHaveBeenCalledWith('/api/ai/scheduled?session_id=s1&id=1')
    expect(apiGet).toHaveBeenCalledTimes(2)
  })

  it('reports a failed cancel (already sent) and still reloads', async () => {
    apiGet.mockResolvedValue({ items: [pendingRow({ status: 'sent' })] })
    apiDelete.mockRejectedValue(Object.assign(new Error('gone'), { status: 409 }))
    const { refresh, cancel } = useScheduledMessages()
    await refresh('s1')

    const ok = await cancel(1)

    expect(ok).toBe(false)
    // The reload is what turns the stale row into "已发送"; skipping it would
    // leave a row the user keeps trying to cancel.
    expect(apiGet).toHaveBeenCalledTimes(2)
  })

  it('reschedules with the ISO instant the picker produced', async () => {
    apiGet.mockResolvedValue({ items: [pendingRow()] })
    apiPatch.mockResolvedValue({ ok: true })
    const { refresh, reschedule } = useScheduledMessages()
    await refresh('s1')

    const sendAt = new Date(Date.now() + 3 * 60 * 60 * 1000).toISOString()
    const ok = await reschedule(1, sendAt)

    expect(ok).toBe(true)
    expect(apiPatch).toHaveBeenCalledWith('/api/ai/scheduled?session_id=s1&id=1', { sendAt })
  })
})
