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
    // the ids are stable, so the turn-end reload must not tear the list down.
    expect(listNeedsRebuild([1, 2, 85254], [1, 2, 85254])).toBe(false)
  })

  it('rebuilds when an id is replaced in place (optimistic bubble adopts its DB id)', () => {
    // Same length, one id changed — the shape that used to leave a duplicate
    // bubble behind in some WebView/compositor states.
    expect(listNeedsRebuild([1, 2, 'pending-abc', 9], [1, 2, 85254, 9])).toBe(true)
  })

  it('rebuilds when the list shrank', () => {
    expect(listNeedsRebuild([1, 2, 3], [1, 2])).toBe(true)
    expect(listNeedsRebuild([1, 2, 3], [])).toBe(true)
  })

  it('does nothing for two empty lists', () => {
    expect(listNeedsRebuild([], [])).toBe(false)
  })
})
