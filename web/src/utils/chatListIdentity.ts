/**
 * Whether the message list's DOM must be rebuilt from scratch.
 *
 * Inputs are the per-row DOM identity keys of the previous and the next array
 * (`messageRowKey` in `chatRowIdentity.ts`) — NOT the raw message ids: a bubble
 * that adopts its database id keeps its row key, so the adoption never shows
 * up as a replacement here.
 *
 * The rebuild exists for a real defect: when a row's v-for key CHANGES (or a
 * row is replaced), Vue's keyed patch can leave a stale DOM node behind in
 * some WebView/compositor states, which renders a duplicate bubble that
 * survives a refresh. So a genuine replacement still rebuilds:
 *
 *  - the list SHRANK — rows disappeared, and the container must not keep a
 *    stale tail;
 *  - the length is unchanged but a row key vanished — one row was replaced in
 *    place.
 *
 * It deliberately does NOT rebuild for:
 *
 *  - an APPEND (every new message, every streamed placeholder): the previous
 *    rows keep their keys at their indices, so Vue patches incrementally;
 *  - a REORDER of the same rows: adopting a DB id moves the optimistic user
 *    bubble from the transient tail to its conversational position — the same
 *    rows, just moved, which Vue does by moving the existing nodes.
 *
 * Rebuilding on either of those is what caused the "every send flickers and
 * the scroll jumps" report: `listKey` changed on every send, the whole list was
 * re-laid-out, and the scroll pin was corrected against a height that had not
 * settled.
 */
export function listNeedsRebuild(
  prevKeys: ReadonlyArray<unknown>,
  nextKeys: ReadonlyArray<unknown>,
): boolean {
  if (nextKeys.length < prevKeys.length) return true
  if (nextKeys.length > prevKeys.length) return false
  if (prevKeys.length === 0) return false
  // Same length: rebuild only when the SET of rows changed (a replacement),
  // not when the same rows merely moved. Count occurrences so a duplicated key
  // cannot mask a missing one.
  const prevCounts = new Map<string, number>()
  for (const key of prevKeys) {
    const k = String(key)
    prevCounts.set(k, (prevCounts.get(k) ?? 0) + 1)
  }
  for (const key of nextKeys) {
    const k = String(key)
    const left = prevCounts.get(k)
    if (left === undefined || left === 0) return true
    prevCounts.set(k, left - 1)
  }
  return false
}
