import { describe, expect, it } from 'vitest'
import { createEditHistory } from '../editHistory'

describe('createEditHistory', () => {
  it('undo / redo walk the recorded snapshots', () => {
    const h = createEditHistory()
    h.reset('A')
    h.record('B')
    h.record('C')
    expect(h.canUndo()).toBe(true)
    expect(h.canRedo()).toBe(false)
    expect(h.undo()).toBe('B')
    expect(h.undo()).toBe('A')
    expect(h.undo()).toBeNull()
    expect(h.canRedo()).toBe(true)
    expect(h.redo()).toBe('B')
    expect(h.redo()).toBe('C')
    expect(h.redo()).toBeNull()
  })

  it('ignores a record identical to the current entry', () => {
    const h = createEditHistory()
    h.reset('A')
    h.record('A')
    expect(h.undo()).toBeNull()
    h.record('B')
    h.undo()
    // Recording the state we just restored to must not create a phantom step.
    h.record('A')
    expect(h.redo()).toBe('B')
  })

  it('recording after undo drops the redo branch', () => {
    const h = createEditHistory()
    h.reset('A')
    h.record('B')
    h.record('C')
    h.undo()
    h.record('D')
    expect(h.redo()).toBeNull()
    expect(h.undo()).toBe('B')
    expect(h.undo()).toBe('A')
  })

  it('drops the oldest entries past the limit', () => {
    const h = createEditHistory(3)
    h.reset('A')
    h.record('B')
    h.record('C')
    h.record('D')
    expect(h.undo()).toBe('C')
    expect(h.undo()).toBe('B')
    expect(h.undo()).toBeNull()
  })

  it('reset clears both directions', () => {
    const h = createEditHistory()
    h.reset('A')
    h.record('B')
    h.undo()
    h.reset('X')
    expect(h.canUndo()).toBe(false)
    expect(h.canRedo()).toBe(false)
    expect(h.undo()).toBeNull()
    expect(h.redo()).toBeNull()
  })
})
