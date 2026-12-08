import { afterEach, describe, expect, it, vi } from 'vitest'
import { isTouchEnvironment, overlayFormFor } from '@/composables/useOverlayForm'

/**
 * The one decision "card or drawer?".
 *
 * It used to be a private helper inside useCodeLinkPreview, so nothing else
 * could ask it — the commit-hash overlay would have grown a second copy and the
 * two surfaces would drift apart on what a phone is. These tests pin the three
 * signals independently.
 */

function stubViewport(width: number): void {
  Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
}

function stubMediaQuery(matches: boolean): void {
  vi.stubGlobal('matchMedia', vi.fn(() => ({
    matches,
    media: '',
    addEventListener: () => {},
    removeEventListener: () => {},
  })))
}

afterEach(() => {
  stubViewport(1024)
  vi.unstubAllGlobals()
})

describe('isTouchEnvironment', () => {
  it('follows the input axis when the pointer is coarse', () => {
    expect(isTouchEnvironment(true)).toBe(true)
  })

  it('opens a card on a wide viewport with a fine pointer', () => {
    stubViewport(1440)
    stubMediaQuery(false)
    expect(isTouchEnvironment(false)).toBe(false)
  })

  it('treats a narrow viewport as touch even with a mouse', () => {
    // A 700px desktop window has no room for a card beside the chip.
    stubViewport(700)
    stubMediaQuery(false)
    expect(isTouchEnvironment(false)).toBe(true)
  })

  it('does not treat exactly 768px as narrow', () => {
    stubViewport(768)
    stubMediaQuery(false)
    expect(isTouchEnvironment(false)).toBe(false)
  })

  it('follows a live coarse-pointer media query (convertible laptops)', () => {
    // The input axis was read at startup; the query catches a pointer that
    // became coarse afterwards.
    stubViewport(1440)
    stubMediaQuery(true)
    expect(isTouchEnvironment(false)).toBe(true)
  })
})

describe('overlayFormFor', () => {
  it('picks the drawer on touch', () => {
    expect(overlayFormFor(true)).toBe('sheet')
  })

  it('picks the floating card on a wide fine-pointer screen', () => {
    stubViewport(1440)
    stubMediaQuery(false)
    expect(overlayFormFor(false)).toBe('card')
  })
})
