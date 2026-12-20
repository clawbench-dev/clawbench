import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  answerPendingCard,
  clearPendingCards,
  dropPendingCard,
  pendingCardsOf,
  refreshPendingCards,
  resetCardPendingForTesting,
} from '../useCardPending'

const CARD = {
  cardId: 'card-req-1',
  tag: 'confirm',
  title: '删除任务',
  detail: '任务「每日备份」',
  data: { title: '删除任务', options: [{ id: 'allow', label: '允许' }] },
  channel: 'waiter',
  expiresAt: Date.now() + 120000,
}

function mockFetch(status: number, body: unknown) {
  globalThis.fetch = vi.fn().mockResolvedValue({
    ok: status >= 200 && status < 300,
    status,
    json: () => Promise.resolve(body),
  }) as unknown as typeof fetch
}

describe('useCardPending', () => {
  beforeEach(() => {
    resetCardPendingForTesting()
    vi.restoreAllMocks()
  })

  it('loads the pending cards of one session and keeps them apart per session', async () => {
    mockFetch(200, { cards: [CARD] })
    await refreshPendingCards('s1')
    expect(pendingCardsOf('s1')).toHaveLength(1)
    expect(pendingCardsOf('s1')[0].cardId).toBe('card-req-1')
    expect(pendingCardsOf('s2')).toEqual([])
    expect(globalThis.fetch).toHaveBeenCalledWith(
      expect.stringContaining('/api/cards/pending?session_id=s1'),
      expect.objectContaining({ credentials: 'same-origin' }),
    )
  })

  it('treats a failed or 404 response as "no cards" rather than keeping a stale card', async () => {
    mockFetch(200, { cards: [CARD] })
    await refreshPendingCards('s1')
    mockFetch(404, { error: 'not found' })
    await refreshPendingCards('s1')
    expect(pendingCardsOf('s1')).toEqual([])
  })

  it('drops one card locally and clears a session snapshot', async () => {
    mockFetch(200, { cards: [CARD, { ...CARD, cardId: 'card-req-2' }] })
    await refreshPendingCards('s1')
    dropPendingCard('s1', 'card-req-1')
    expect(pendingCardsOf('s1').map((c) => c.cardId)).toEqual(['card-req-2'])
    clearPendingCards('s1')
    expect(pendingCardsOf('s1')).toEqual([])
  })

  it('posts the answer batch and surfaces the HTTP status on failure', async () => {
    mockFetch(200, { ok: true, state: 'settled' })
    await answerPendingCard('s1', 'card-req-1', [{ id: 'decision', selected: ['allow'] }])
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/cards/answer',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ sessionId: 's1', cardId: 'card-req-1', answers: [{ id: 'decision', selected: ['allow'] }] }),
      }),
    )

    mockFetch(409, { error: 'card is no longer open' })
    await expect(answerPendingCard('s1', 'card-req-1', [{ id: 'decision', selected: ['deny'] }]))
      .rejects.toMatchObject({ status: 409 })
  })
})
