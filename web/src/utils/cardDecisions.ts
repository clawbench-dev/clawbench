import { apiGet } from '@/utils/api'

/** One recorded user action on a card. */
export interface CardDecision {
  cardId: string
  action: string
  title?: string
  phase: string
  data?: Record<string, unknown>
}

const cache = new Map<string, Promise<Record<string, CardDecision>>>()

/** Decisions of one session, loaded once per page. */
export function loadCardDecisions(sessionId: string): Promise<Record<string, CardDecision>> {
  if (!sessionId) return Promise.resolve({})
  let pending = cache.get(sessionId)
  if (!pending) {
    pending = apiGet<{ decisions?: Record<string, CardDecision> }>(
      `/api/cards/decisions?session_id=${encodeURIComponent(sessionId)}`,
    )
      .then((resp) => resp.decisions || {})
      .catch(() => ({}))
    cache.set(sessionId, pending)
  }
  return pending
}

/** Forget cached decisions after recording a new one. */
export function invalidateCardDecisions(sessionId: string): void {
  cache.delete(sessionId)
}

/** Test helper. */
export function resetCardDecisionsForTest(): void {
  cache.clear()
}
