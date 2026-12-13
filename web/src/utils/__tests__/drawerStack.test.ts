import { describe, expect, it, beforeEach } from 'vitest'
import {
  _resetDrawerStack,
  hasOpenDrawer,
  nextDrawerId,
  pushDrawer,
  removeDrawer,
} from '@/utils/drawerStack'

/**
 * `hasOpenDrawer` drives the bottom dock's top seam (App.vue): the dock must
 * not draw its 1px separator while a bottom drawer covers that edge, or the
 * line sits between the drawer and the dock and reads as a gap.
 */
describe('hasOpenDrawer', () => {
  beforeEach(() => {
    _resetDrawerStack()
  })

  it('is false when nothing is open', () => {
    expect(hasOpenDrawer.value).toBe(false)
  })

  it('is true once a drawer opens and false again when it closes', () => {
    const seq = nextDrawerId()
    pushDrawer(seq)
    expect(hasOpenDrawer.value).toBe(true)

    removeDrawer(seq)
    expect(hasOpenDrawer.value).toBe(false)
  })

  it('stays true while any of several drawers is still open', () => {
    const a = nextDrawerId()
    const b = nextDrawerId()
    pushDrawer(a)
    pushDrawer(b)

    removeDrawer(b)
    expect(hasOpenDrawer.value).toBe(true)

    removeDrawer(a)
    expect(hasOpenDrawer.value).toBe(false)
  })

  it('is not re-counted when the same drawer is pushed twice', () => {
    const seq = nextDrawerId()
    pushDrawer(seq)
    pushDrawer(seq)

    removeDrawer(seq)
    expect(hasOpenDrawer.value).toBe(false)
  })
})
