import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  answerPendingCard,
  clearPendingCards,
  dropPendingCard,
  pendingCardsOf,
  refreshPendingCards,
  resetCardPendingForTesting,
  respondSecretCard,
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

/** A fetch whose response is held back until the returned release() is called. */
function deferredFetch(status: number, body: unknown) {
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  globalThis.fetch = vi.fn().mockReturnValue(gate.then(() => ({
    ok: status >= 200 && status < 300,
    status,
    json: () => Promise.resolve(body),
  }))) as unknown as typeof fetch
  return release
}

/** Two queued responses, released one at a time in call order. */
function queuedFetch(responses: Array<{ status: number; body: unknown }>) {
  const gates: Array<() => void> = []
  const waits = responses.map(() => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    gates.push(release)
    return gate
  })
  let call = 0
  globalThis.fetch = vi.fn().mockImplementation(() => {
    const slot = call++
    const { status, body } = responses[Math.min(slot, responses.length - 1)]
    return waits[Math.min(slot, waits.length - 1)].then(() => ({
      ok: status >= 200 && status < 300,
      status,
      json: () => Promise.resolve(body),
    }))
  }) as unknown as typeof fetch
  return gates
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

  it('discards a refresh response that was overtaken by dropPendingCard', async () => {
    // 刷新 A 还在飞，卡片先被别的路径结清（card_update → dropPendingCard），
    // A 才带着旧清单回来 —— 它不能把已结清的卡放回列表。
    const release = deferredFetch(200, { cards: [CARD, { ...CARD, cardId: 'card-req-2' }] })
    const inflight = refreshPendingCards('s1')
    dropPendingCard('s1', 'card-req-1')
    release()
    await inflight
    expect(pendingCardsOf('s1')).toEqual([])
  })

  it('discards a refresh response that was overtaken by answering the card', async () => {
    mockFetch(200, { cards: [CARD] })
    await refreshPendingCards('s1')

    const release = deferredFetch(200, { cards: [CARD] })
    const inflight = refreshPendingCards('s1')
    mockFetch(200, { ok: true, state: 'settled' })
    await answerPendingCard('s1', 'card-req-1', [{ id: 'decision', selected: ['allow'] }])
    dropPendingCard('s1', 'card-req-1')
    release()
    await inflight
    expect(pendingCardsOf('s1')).toEqual([])
  })

  it('keeps only the newest refresh snapshot when two refreshes overlap', async () => {
    const gates = queuedFetch([
      { status: 200, body: { cards: [CARD] } },
      { status: 200, body: { cards: [] } },
    ])
    const older = refreshPendingCards('s1')
    const newer = refreshPendingCards('s1')
    gates[1]() // 新的一次先回来：卡片已经被答完，清单为空
    await newer
    gates[0]() // 旧的一次晚回来，带着过期清单
    await older
    expect(pendingCardsOf('s1')).toEqual([])
  })

  it('drops an in-flight refresh after a secret card was answered', async () => {
    mockFetch(200, { cards: [{ ...CARD, tag: 'secret' }] })
    await refreshPendingCards('s1')

    // 旧快照还带着另外一张卡：如果它被采纳，列表就会多出 card-req-2。
    const release = deferredFetch(200, {
      cards: [{ ...CARD, tag: 'secret' }, { ...CARD, cardId: 'card-req-2', tag: 'secret' }],
    })
    const inflight = refreshPendingCards('s1')
    mockFetch(200, { ok: true, state: 'settled' })
    await respondSecretCard('card-req-1', true, 'hunter2')
    release()
    await inflight
    expect(pendingCardsOf('s1').map((c) => c.cardId)).toEqual(['card-req-1'])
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
