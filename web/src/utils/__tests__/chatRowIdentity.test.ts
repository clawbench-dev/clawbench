import { beforeEach, describe, expect, it } from 'vitest'
import { reactive } from 'vue'
import { listNeedsRebuild } from '../chatListIdentity'
import {
  messageRowKey,
  clearAdoptedRowKeys,
  _resetChatRowIdentityForTest,
} from '../chatRowIdentity'

/** The exact send flow: optimistic bubble adopts its DB id, then the turn-end
 *  snapshot recreates every DB row as a fresh object. */
describe('messageRowKey', () => {
  beforeEach(() => {
    _resetChatRowIdentityForTest()
  })

  it('keeps the key when an optimistic bubble adopts its DB id', () => {
    const pending = { role: 'user', id: 'pending-123-abc' } as { id?: unknown }
    const before = messageRowKey(pending)
    pending.id = 85254
    expect(messageRowKey(pending)).toBe(before)
  })

  it('gives the recreated snapshot row the adopted key', () => {
    const pending = { role: 'user', id: 'pending-123-abc' } as { id?: unknown }
    const liveKey = messageRowKey(pending)
    pending.id = 85254
    // Render pass after the adoption registers the alias.
    expect(messageRowKey(pending)).toBe(liveKey)

    // Turn-end loadHistory: rebuildFromDb builds fresh objects ({ ...db }).
    const snapshotRow = { role: 'user', id: 85254, content: 'hi' }
    expect(messageRowKey(snapshotRow)).toBe(liveKey)
  })

  it('gives a streaming placeholder the same key after its DB id is adopted and after the snapshot row replaces it', () => {
    const placeholder = { role: 'assistant', id: 'drain-456-def', streaming: true } as { id?: unknown }
    const key = messageRowKey(placeholder)
    placeholder.id = 85255 // ws_stream_start
    expect(messageRowKey(placeholder)).toBe(key)
    expect(messageRowKey({ role: 'assistant', id: 85255 })).toBe(key)
  })

  it('keeps a stable key across repeated snapshots of an ordinary DB row', () => {
    const a = { role: 'assistant', id: 101 }
    const b = { role: 'assistant', id: 101 }
    expect(messageRowKey(a)).toBe(messageRowKey(b))
    expect(messageRowKey(a)).toBe('db-101')
  })

  it('mints distinct keys for distinct transient messages', () => {
    const a = { role: 'user', id: 'pending-1' }
    const b = { role: 'user', id: 'pending-2' }
    expect(messageRowKey(a)).not.toBe(messageRowKey(b))
  })

  it('resolves a reactive proxy and its raw object to the same key', () => {
    const raw = { role: 'user', id: 'pending-9' } as { id?: unknown }
    const state = reactive({ msg: raw })
    const viaProxy = messageRowKey(state.msg)
    const viaRaw = messageRowKey(raw)
    expect(viaProxy).toBe(viaRaw)
  })

  it('drops adopted-id aliases when the session is switched', () => {
    const pending = { role: 'user', id: 'pending-42' } as { id?: unknown }
    const adoptedKey = messageRowKey(pending)
    pending.id = 700
    messageRowKey(pending) // register the alias
    clearAdoptedRowKeys()
    // Outside the session that adopted it the id resolves deterministically.
    expect(messageRowKey({ role: 'user', id: 700 })).toBe('db-700')
    expect(adoptedKey).not.toBe('db-700')
  })

  it('keeps the live row key after the alias table is cleared', () => {
    const pending = { role: 'user', id: 'pending-77' } as { id?: unknown }
    const adoptedKey = messageRowKey(pending)
    pending.id = 701
    messageRowKey(pending)
    clearAdoptedRowKeys()
    // The live object still owns its key; only lookups by id forget the alias.
    expect(messageRowKey({ role: 'user', id: 701 })).toBe('db-701')
    expect(messageRowKey(pending)).toBe(adoptedKey)
  })

  it('returns the shared fallback for missing messages and mints a key for an id-less object', () => {
    expect(messageRowKey(null)).toBe('row-missing')
    expect(messageRowKey(undefined)).toBe('row-missing')
    expect(messageRowKey({} as { id?: unknown })).toMatch(/^row-\d+$/)
  })

  it('keeps its key when a transient string id changes to another string id', () => {
    const msg = { role: 'assistant', id: 'drain-1' } as { id?: unknown }
    const key = messageRowKey(msg)
    msg.id = 'drain-2'
    expect(messageRowKey(msg)).toBe(key)
  })

  it('registers the alias when the id is mutated through a reactive proxy', () => {
    const state = reactive({ msg: { role: 'user', id: 'pending-88' } as { id?: unknown } })
    const key = messageRowKey(state.msg)
    state.msg.id = 702
    expect(messageRowKey(state.msg)).toBe(key)
    // The turn-end snapshot is a fresh raw object with the adopted id.
    expect(messageRowKey({ role: 'user', id: 702 })).toBe(key)
  })

  it('resets transient numbering for tests', () => {
    expect(messageRowKey({ role: 'user', id: 'pending-a' })).toBe('row-1')
    _resetChatRowIdentityForTest()
    expect(messageRowKey({ role: 'user', id: 'pending-b' })).toBe('row-1')
  })
})

describe('send flow never trips the list rebuild', () => {
  beforeEach(() => {
    _resetChatRowIdentityForTest()
  })

  it('append → adopt ids (with reorders) → snapshot all leave listNeedsRebuild false', () => {
    const history = [
      { role: 'assistant', id: 1 },
      { role: 'assistant', id: 2 },
    ] as Array<{ id?: unknown }>
    const keys = (list: Array<{ id?: unknown }>) => list.map((m) => messageRowKey(m))

    const k0 = keys(history)
    const optimistic = { role: 'user', id: 'pending-1', seq: 100 } as { id?: unknown; seq?: number }
    const k1 = keys([...history, optimistic])
    expect(listNeedsRebuild(k0, k1)).toBe(false)

    // stream_start gives the assistant placeholder its DB id (4) BEFORE the
    // user bubble adopts its own (3): the transient user row sorts after the
    // DB-backed placeholder, so the order becomes [1, 2, 4, pending].
    const placeholder = { role: 'assistant', id: 'drain-1' } as { id?: unknown }
    const k2 = keys([...history, placeholder])
    placeholder.id = 4
    const orderWithPlaceholder = [...history, placeholder, optimistic]
    expect(keys(orderWithPlaceholder)).toEqual([k1[0], k1[1], k2[2], k1[2]])
    expect(listNeedsRebuild(k1, keys(orderWithPlaceholder))).toBe(false)

    // POST response: the user bubble adopts 3 and moves back before the reply.
    const beforeAdoptKeys = keys(orderWithPlaceholder)
    optimistic.id = 3
    const afterAdopt = [history[0], history[1], optimistic, placeholder]
    expect(listNeedsRebuild(beforeAdoptKeys, keys(afterAdopt))).toBe(false)

    // Turn-end loadHistory: rebuildFromDb recreates every DB-backed row as a
    // fresh object with the same numeric id.
    const snapshot = [
      { role: 'assistant', id: 1 },
      { role: 'assistant', id: 2 },
      { role: 'user', id: 3 },
      { role: 'assistant', id: 4 },
    ]
    const kFinal = keys(snapshot)
    expect(listNeedsRebuild(keys(afterAdopt), kFinal)).toBe(false)
    // Every row kept its DOM key through the whole flow.
    expect(kFinal).toEqual(keys(afterAdopt))
    // And the adopted rows did not collapse onto the plain `db-<id>` key.
    expect(kFinal[2]).not.toBe('db-3')
    expect(kFinal[3]).not.toBe('db-4')
  })
})
