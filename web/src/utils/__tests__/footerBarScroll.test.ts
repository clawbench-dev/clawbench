import { describe, expect, it, afterEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { applyFooterFade, FOOTER_BAR_CLASSES, FOOTER_BAR_SELECTOR, installFooterBarScroll } from '@/utils/footerBarScroll'

/**
 * Footer action bars: one row, drag / wheel scroll, and an edge fade ONLY on
 * the side that still hides actions. The fade decision is a pure function of
 * the measured scroll geometry, so jsdom (no layout) is enough to pin it.
 */

interface FakeBar {
  scrollLeft: number
  scrollWidth: number
  clientWidth: number
  dataset: DOMStringMap
}

function makeBar(scrollLeft: number, scrollWidth: number, clientWidth: number): FakeBar {
  const dataset: Record<string, string> = {}
  return {
    scrollLeft,
    scrollWidth,
    clientWidth,
    dataset: dataset as unknown as DOMStringMap,
  }
}

describe('applyFooterFade', () => {
  it('stamps nothing when the actions fit — no fade, no grab cursor', () => {
    const bar = makeBar(0, 300, 300)
    applyFooterFade(bar)
    expect(bar.dataset.footerFade).toBeUndefined()
    expect(bar.dataset.footerScroll).toBeUndefined()
  })

  // Sub-pixel rounding can leave a 1px "overflow" that is visually flush.
  it('treats a 1px overflow as fitting', () => {
    const bar = makeBar(0, 301, 300)
    applyFooterFade(bar)
    expect(bar.dataset.footerFade).toBeUndefined()
  })

  it('fades the right edge only, at the scroll origin', () => {
    const bar = makeBar(0, 600, 300)
    applyFooterFade(bar)
    expect(bar.dataset.footerFade).toBe('right')
    expect(bar.dataset.footerScroll).toBe('1')
  })

  it('fades both edges once scrolled into the middle', () => {
    const bar = makeBar(150, 600, 300)
    applyFooterFade(bar)
    expect(bar.dataset.footerFade).toBe('both')
  })

  it('fades the left edge only at the far end', () => {
    const bar = makeBar(300, 600, 300)
    applyFooterFade(bar)
    expect(bar.dataset.footerFade).toBe('left')
  })

  it('clears the flags again when the row stops overflowing', () => {
    const bar = makeBar(150, 600, 300)
    applyFooterFade(bar)
    bar.clientWidth = 600
    applyFooterFade(bar)
    expect(bar.dataset.footerFade).toBeUndefined()
    expect(bar.dataset.footerScroll).toBeUndefined()
  })
})

describe('FOOTER_BAR_CLASSES', () => {
  it('builds a selector that matches every listed bar', () => {
    expect(FOOTER_BAR_SELECTOR).toBe(FOOTER_BAR_CLASSES.map((c) => `.${c}`).join(','))
  })

  // The scrollbar-hiding list in the shared sheet is the source of truth; a bar
  // wired here but missing there would grow a visible scrollbar.
  it('stays in sync with the shared scrollbar-hiding selector list', () => {
    const css = readFileSync(
      join(__dirname, '..', '..', 'assets', 'modal-footer-btn.css'),
      'utf8',
    ).replace(/\/\*[\s\S]*?\*\//g, '')
    const start = css.indexOf('.modal-footer,')
    const list = css.slice(start, css.indexOf('{', start))
    for (const cls of FOOTER_BAR_CLASSES) {
      expect(list, `${cls} must be in the shared scrollbar-hiding list`).toContain(`.${cls},`)
    }
  })
})

describe('installFooterBarScroll', () => {
  let dispose: (() => void) | null = null
  afterEach(() => {
    dispose?.()
    dispose = null
    document.body.innerHTML = ''
  })

  function fakeGeometry(el: HTMLElement, scrollWidth: number, clientWidth: number) {
    let scrollLeft = 0
    Object.defineProperty(el, 'scrollWidth', { configurable: true, get: () => scrollWidth })
    Object.defineProperty(el, 'clientWidth', { configurable: true, get: () => clientWidth })
    Object.defineProperty(el, 'scrollLeft', {
      configurable: true,
      get: () => scrollLeft,
      set: (v: number) => {
        scrollLeft = v
      },
    })
  }

  it('wires bars already in the DOM, and ones that mount later', async () => {
    const bar = document.createElement('div')
    bar.className = 'modal-footer'
    fakeGeometry(bar, 600, 300)
    document.body.appendChild(bar)

    dispose = installFooterBarScroll()
    expect(bar.dataset.footerFade).toBe('right')

    const late = document.createElement('div')
    late.className = 'proxy-footer'
    fakeGeometry(late, 400, 300)
    document.body.appendChild(late)
    // MutationObserver delivers on a microtask, then the scan is batched onto
    // an animation frame.
    await Promise.resolve()
    await new Promise((resolve) => requestAnimationFrame(() => resolve(null)))
    expect(late.dataset.footerFade).toBe('right')
  })

  it('turns a vertical wheel into a horizontal scroll of the bar', () => {
    const bar = document.createElement('div')
    bar.className = 'form-footer'
    fakeGeometry(bar, 600, 300)
    document.body.appendChild(bar)
    dispose = installFooterBarScroll()

    const e = new WheelEvent('wheel', { deltaY: 120, cancelable: true, bubbles: true })
    bar.dispatchEvent(e)
    expect(e.defaultPrevented).toBe(true)
    expect(bar.scrollLeft).toBe(120)
  })

  it('leaves the wheel alone when the bar has nothing to scroll', () => {
    const bar = document.createElement('div')
    bar.className = 'form-footer'
    fakeGeometry(bar, 300, 300)
    document.body.appendChild(bar)
    dispose = installFooterBarScroll()

    const e = new WheelEvent('wheel', { deltaY: 120, cancelable: true, bubbles: true })
    bar.dispatchEvent(e)
    expect(e.defaultPrevented).toBe(false)
    expect(bar.scrollLeft).toBe(0)
  })

  it('updates the fade as the bar scrolls', () => {
    const bar = document.createElement('div')
    bar.className = 'detail-actions'
    fakeGeometry(bar, 600, 300)
    document.body.appendChild(bar)
    dispose = installFooterBarScroll()

    bar.scrollLeft = 300
    bar.dispatchEvent(new Event('scroll'))
    expect(bar.dataset.footerFade).toBe('left')
  })

  it('stops listening once disposed', () => {
    const bar = document.createElement('div')
    bar.className = 'dlg-actions'
    fakeGeometry(bar, 600, 300)
    document.body.appendChild(bar)
    dispose = installFooterBarScroll()
    dispose()
    dispose = null

    bar.scrollLeft = 300
    bar.dispatchEvent(new Event('scroll'))
    expect(bar.dataset.footerFade).toBe('right')
  })
})
