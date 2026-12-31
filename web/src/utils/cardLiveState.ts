/**
 * Live card state pushed by the server's `card_update` event.
 *
 * A card block's outcome lives in the settlement table; history assembly fills
 * it into the block when the page loads. While the page is open the outcome
 * arrives as a broadcast event instead: answering a card, its expiry, or its
 * cancellation all end with one `card_update` {session_id, card_id, state,
 * answers}. CardHost overlays this map on the block so every open view (the
 * chat stream, the detail drawer) turns read-only without a history reload.
 */
import { reactive } from 'vue'

export interface CardLiveState {
  state: string
  answers?: Array<{ id: string; selected: string[]; custom?: string }>
  /** The session that pushed the update; used to drop a session's entries on rewind. */
  sessionId?: string
}

const live = reactive(new Map<string, CardLiveState>())

/** The live state recorded for a card id, or undefined when none arrived. */
export function cardLiveStateOf(cardId: string): CardLiveState | undefined {
  if (!cardId) return undefined
  return live.get(cardId)
}

/** Apply one `card_update` event payload. */
export function applyCardUpdate(data: unknown): void {
  const payload = (data || {}) as Record<string, unknown>
  const cardId = typeof payload.card_id === 'string' ? payload.card_id : ''
  const state = typeof payload.state === 'string' ? payload.state : ''
  if (!cardId || !state) return
  const answers = Array.isArray(payload.answers)
    ? (payload.answers as CardLiveState['answers'])
    : undefined
  const sessionId = typeof payload.session_id === 'string' ? payload.session_id : ''
  live.set(cardId, { state, answers, sessionId })
}

/**
 * Drop every live entry of one session. A rewind deletes the card's
 * settlement server-side; without this the card would stay read-only until
 * the page is reloaded, because the live entry outranks the block's state.
 */
export function clearSessionCardLiveStates(sessionId: string): void {
  if (!sessionId) return
  for (const [cardId, s] of live) {
    if (s.sessionId === sessionId) live.delete(cardId)
  }
}

/** Drop every live entry (tests / logout). */
export function resetCardLiveStates(): void {
  live.clear()
}
