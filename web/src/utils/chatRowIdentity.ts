/**
 * Stable DOM row identity for the chat message list.
 *
 * Every transcript row is keyed for Vue by `messageRowKey(msg)`. The key must
 * survive the moment a bubble learns its database id:
 *
 *   - an optimistic user bubble is pushed as `pending-<ts>-<rand>` and adopts
 *     its numeric DB id (POST response / `user_message` echo) a moment later;
 *   - a streaming assistant placeholder starts as `drain-...` and adopts its
 *     numeric DB id from `ws_stream_start`;
 *   - `rebuildFromDb` merges a DB id onto a preserved live object;
 *   - the turn-end `loadHistory` then recreates every DB-backed row as a fresh
 *     object (`{ ...db }`) holding the same numeric id.
 *
 * Keying the v-for on `msg.id` changed the row's key at each of those steps,
 * so Vue's keyed patch replaced the DOM node. The list container compensated by
 * tearing down and rebuilding the whole list (`listKey`), which is what users
 * saw as a flicker on every send — the list was re-laid-out and the scroll
 * position was corrected against a height that had not settled yet ("the
 * messages jump down and back, and sometimes the view lands somewhere above").
 *
 * This module gives each message ONE key for its whole life:
 *
 *   - a numeric (DB) id resolves deterministically to `db-<id>`, so a later
 *     `{ ...db }` object with the same id gets the very same key and the row
 *     is patched in place, not remounted;
 *   - any other message (transient string id, or none) gets a minted `row-<n>`
 *     remembered against the OBJECT, so mutating its id does not move the key;
 *   - an adopted numeric id is remembered as an alias of the key it was
 *     adopted from (`adoptedKeyByDbId`), so the snapshot row that replaces the
 *     live object keeps the same key — and therefore the same DOM node.
 *
 * The alias table is cleared on a session switch: message ids are globally
 * unique, so an alias can only ever be matched again inside the session that
 * created it (and a switch forces a full container rebuild anyway).
 */
import { toRaw } from 'vue'

/** WeakMap: message object → its one row key. Keyed by the RAW object so a
 *  reactive proxy and its raw target resolve to the same identity. */
const keyByMessage = new WeakMap<object, string>()
/** Numeric DB id → the row key of the live bubble that adopted it. */
const adoptedKeyByDbId = new Map<string, string>()
let nextRowNumber = 0

function dbRowKey(id: number | string): string {
  return `db-${id}`
}

/**
 * The stable v-for key of one message row.
 *
 * Reads `msg.id` through the given (possibly reactive) object so a rendering
 * caller tracks the id, and compares object identity through `toRaw` so proxy
 * wrappers cannot mint a second key for the same message.
 */
export function messageRowKey(msg: { id?: unknown } | null | undefined): string {
  if (!msg || typeof msg !== 'object') return 'row-missing'
  const id = (msg as { id?: unknown }).id
  const target = toRaw(msg)
  const known = keyByMessage.get(target)
  if (known !== undefined) {
    // The live bubble has adopted a DB id since this key was minted: remember
    // the alias so the snapshot row replacing this object keeps the key.
    if (typeof id === 'number' && known !== dbRowKey(id)) {
      adoptedKeyByDbId.set(String(id), known)
    }
    return known
  }
  if (typeof id === 'number') {
    const adopted = adoptedKeyByDbId.get(String(id))
    if (adopted !== undefined) {
      keyByMessage.set(target, adopted)
      return adopted
    }
    const key = dbRowKey(id)
    keyByMessage.set(target, key)
    return key
  }
  nextRowNumber += 1
  const key = `row-${nextRowNumber}`
  keyByMessage.set(target, key)
  return key
}

/** Drop the adopted-id aliases (session switch — see the module docblock). */
export function clearAdoptedRowKeys(): void {
  adoptedKeyByDbId.clear()
}

/** @internal Reset all module state — for tests only. */
export function _resetChatRowIdentityForTest(): void {
  adoptedKeyByDbId.clear()
  nextRowNumber = 0
}
