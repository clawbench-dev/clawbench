/**
 * Whether the message list's DOM must be rebuilt from scratch.
 *
 * The list container used to be keyed on `sessionId|count|firstId|lastId`, so
 * EVERY new message also tore down and rebuilt the whole list. On Android that
 * is 1–1.5s of blocked main thread, and it landed exactly when the AI reply
 * finished — the stall the jank log showed on every turn end.
 *
 * The rebuild exists for a real defect: when a transient message's id changes
 * (`pending-xxx` → numeric DB id), Vue's keyed patch can leave a stale DOM node
 * behind in some WebView/compositor states, which renders a duplicate bubble
 * that survives a refresh. So that case must keep rebuilding.
 *
 * Rebuild when:
 *  - the list SHRANK — rows disappeared (a reload dropped a transient bubble)
 *    and the container must not keep the stale tail;
 *  - the length is unchanged and an id CHANGED — an in-place replacement, i.e.
 *    exactly the id-adoption shape above.
 *
 * A pure append (every new turn, every streamed message) keeps all previous ids
 * at their index, so it returns false: Vue's per-message keys patch it
 * incrementally. Streaming text updates never reach here at all (same array,
 * same ids).
 */
export function listNeedsRebuild(
  prevIds: ReadonlyArray<unknown>,
  nextIds: ReadonlyArray<unknown>,
): boolean {
  if (nextIds.length < prevIds.length) return true
  if (nextIds.length > prevIds.length) return false
  for (let i = 0; i < prevIds.length; i++) {
    if (nextIds[i] !== prevIds[i]) return true
  }
  return false
}
