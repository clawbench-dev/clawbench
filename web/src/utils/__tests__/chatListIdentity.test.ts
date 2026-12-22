import { describe, expect, it } from 'vitest'
import { listNeedsRebuild } from '../chatListIdentity'

describe('listNeedsRebuild', () => {
  it('does not rebuild when a message is appended', () => {
    expect(listNeedsRebuild([1, 2, 3], [1, 2, 3, 4])).toBe(false)
  })

  it('does not rebuild when the first batch of messages arrives', () => {
    expect(listNeedsRebuild([], [1, 2, 3])).toBe(false)
  })

  it('does not rebuild when the assistant reply lands (the turn-end case)', () => {
    // stream_start appended the placeholder earlier; by the time `done` arrives
    // the keys are stable, so the turn-end reload must not tear the list down.
    expect(listNeedsRebuild([1, 2, 85254], [1, 2, 85254])).toBe(false)
  })

  it('does not rebuild when the same rows merely reorder', () => {
    // Adopting a DB id moves the optimistic user bubble from the transient tail
    // to its conversational position: the same rows, just moved — Vue moves the
    // existing nodes. Rebuilding here was the every-send flicker.
    expect(listNeedsRebuild(['db-1', 'row-7', 'db-9'], ['db-1', 'db-9', 'row-7'])).toBe(false)
  })

  it('rebuilds when a row key is replaced in place (a real replacement)', () => {
    // Same length, one key vanished — a different row took the slot. That shape
    // is what could leave a duplicate bubble behind in some WebView states.
    expect(listNeedsRebuild([1, 2, 'pending-abc', 9], [1, 2, 85254, 9])).toBe(true)
  })

  it('does not let a duplicated key mask a missing one', () => {
    expect(listNeedsRebuild(['a', 'b'], ['a', 'a'])).toBe(true)
  })

  it('rebuilds when the list shrank', () => {
    expect(listNeedsRebuild([1, 2, 3], [1, 2])).toBe(true)
    expect(listNeedsRebuild([1, 2, 3], [])).toBe(true)
  })

  it('does nothing for two empty lists', () => {
    expect(listNeedsRebuild([], [])).toBe(false)
  })
})
