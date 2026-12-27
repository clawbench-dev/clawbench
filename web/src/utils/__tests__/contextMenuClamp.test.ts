import { describe, expect, it, vi } from 'vitest'
import {
  clampMenuPosition,
  clampMenuToViewport,
  CONTEXT_MENU_EDGE_PAD,
} from '@/utils/contextMenuClamp'

describe('clampMenuPosition', () => {
  const viewport = { width: 390, height: 844 }
  const size = { width: 140, height: 120 }

  it('leaves a point that already fits untouched', () => {
    expect(clampMenuPosition({ x: 100, y: 200 }, size, viewport)).toEqual({ x: 100, y: 200 })
  })

  it('pulls the menu back from the right edge (the ⋮ button of a card)', () => {
    // Clicking a card's ⋮ at the right edge of a 390px phone: the menu used to
    // be cut in half.
    expect(clampMenuPosition({ x: 380, y: 200 }, size, viewport)).toEqual({
      x: 390 - 140 - CONTEXT_MENU_EDGE_PAD,
      y: 200,
    })
  })

  it('pulls the menu up from the bottom edge', () => {
    expect(clampMenuPosition({ x: 100, y: 830 }, size, viewport)).toEqual({
      x: 100,
      y: 844 - 120 - CONTEXT_MENU_EDGE_PAD,
    })
  })

  it('clamps both axes at once', () => {
    const out = clampMenuPosition({ x: 500, y: 900 }, size, viewport)
    expect(out.x).toBeLessThanOrEqual(viewport.width - size.width)
    expect(out.y).toBeLessThanOrEqual(viewport.height - size.height)
  })

  it('never pushes the menu past the top/left edge', () => {
    expect(clampMenuPosition({ x: -20, y: -50 }, size, viewport)).toEqual({
      x: CONTEXT_MENU_EDGE_PAD,
      y: CONTEXT_MENU_EDGE_PAD,
    })
  })

  it('pins the top on screen when the menu is taller than the viewport', () => {
    const tall = { width: 140, height: 900 }
    expect(clampMenuPosition({ x: 100, y: 400 }, tall, viewport).y).toBe(CONTEXT_MENU_EDGE_PAD)
  })

  it('honours a custom pad', () => {
    expect(clampMenuPosition({ x: 380, y: 0 }, size, viewport, 0).x).toBe(250)
  })
})

describe('clampMenuToViewport', () => {
  it('returns the point unchanged when no menu element is rendered', () => {
    const pos = { x: 380, y: 830 }
    expect(clampMenuToViewport(pos, null)).toBe(pos)
  })

  it('clamps against the element size and the live viewport', () => {
    const original = { width: window.innerWidth, height: window.innerHeight }
    Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 844, configurable: true })
    try {
      const menu = document.createElement('div')
      Object.defineProperty(menu, 'offsetWidth', { value: 140, configurable: true })
      Object.defineProperty(menu, 'offsetHeight', { value: 120, configurable: true })
      expect(clampMenuToViewport({ x: 380, y: 830 }, menu)).toEqual({ x: 242, y: 716 })
    } finally {
      Object.defineProperty(window, 'innerWidth', { value: original.width, configurable: true })
      Object.defineProperty(window, 'innerHeight', { value: original.height, configurable: true })
    }
  })
})

describe('visibleContextMenu lookup', () => {
  it('finds the shared .context-menu.visible element', async () => {
    const { visibleContextMenu } = await import('@/utils/contextMenuClamp')
    const el = document.createElement('div')
    el.className = 'context-menu visible'
    document.body.appendChild(el)
    try {
      expect(visibleContextMenu()).toBe(el)
    } finally {
      el.remove()
    }
  })

  it('returns null when no menu is open', async () => {
    const { visibleContextMenu } = await import('@/utils/contextMenuClamp')
    expect(visibleContextMenu()).toBeNull()
  })
})

vi.restoreAllMocks()
