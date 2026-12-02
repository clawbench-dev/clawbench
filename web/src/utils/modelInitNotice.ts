/**
 * Decide what the "model sync failed" notice should say.
 *
 * Extracted from the chat panel so the dismissal rules can be tested without
 * mounting the whole chat tree. The rules are small but easy to get wrong:
 *
 *   - A reason is shown only once the attempt has SETTLED (not while pending),
 *     because a probe that fails in milliseconds may finish before the client
 *     ever observes `pending === true`.
 *   - A verdict the user dismissed (or that auto-withdrew) stays hidden for
 *     THAT attempt — not forever. Auth failures are deterministic, so a retry
 *     that fails with the same message is exactly the case the notice exists
 *     for. The server's attempt counter is part of the key, which also covers
 *     the fast-failure case where the client never sees `pending` at all.
 */

export function modelInitFailureKey(agentId: string, reason: string, attempt: number): string {
  return reason ? `${agentId}|${attempt}|${reason}` : ''
}

export interface ModelInitFailureInput {
  agentId: string
  /** A probe is running right now. */
  pending: boolean
  /** The server's recorded reason for the LAST attempt, '' if none. */
  reason: string
  /** The server's attempt counter for `reason` (changes on every probe start). */
  attempt: number
  /** `<agent>|<attempt>|<reason>` already dismissed by the user or the timer. */
  dismissedKey: string
}

export interface ModelInitFailureDecision {
  /** The dismissal to remember after this decision. */
  dismissedKey: string
  /** The reason to render, '' when nothing should be shown. */
  show: string
}

export function decideModelInitFailure(input: ModelInitFailureInput): ModelInitFailureDecision {
  const { agentId, pending, reason, attempt, dismissedKey } = input
  if (!agentId) return { dismissedKey, show: '' }

  // A new attempt supersedes whatever the previous one concluded, INCLUDING a
  // dismissal. The attempt counter in the key already makes a retry distinct;
  // clearing here also stops a dismissed verdict from lingering while the new
  // attempt is still running.
  if (pending) return { dismissedKey: '', show: '' }

  // Settled cleanly, or switched to an agent with nothing to report: the
  // previous agent's failure must not linger on this one.
  if (!reason) return { dismissedKey, show: '' }

  const key = modelInitFailureKey(agentId, reason, attempt)
  if (key === dismissedKey) return { dismissedKey, show: '' }
  return { dismissedKey, show: reason }
}
