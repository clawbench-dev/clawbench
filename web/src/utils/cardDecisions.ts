/** One recorded user action on a card. */
interface CardDecision {
  cardId: string
  action: string
  title?: string
  phase: string
  data?: Record<string, unknown>
}

const cache = new Map<string, Promise<Record<string, CardDecision>>>()

/** Forget cached decisions after recording a new one. */
export function invalidateCardDecisions(sessionId: string): void {
  cache.delete(sessionId)
}
