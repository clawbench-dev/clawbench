import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { TipDirective } from '../tip'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The chip lives in <body> (teleported by the directive) and is shared by every
 * anchor, so the tests drive the directive directly rather than mounting Vue —
 * the hooks are the whole surface.
 */

function makeTouch(type: string, x: number, y: number): Event {
  const ev = new Event(type, { bubbles: true, cancelable: true })
  Object.defineProperty(ev, 'touches', { value: [{ clientX: x, clientY: y }] })
  return ev
}

function chipEl(): HTMLElement | null {
  return document.body.querySelector('.tip-chip')
}

function chipText(): string | null {
  return chipEl()?.querySelector('.tip-chip-text')?.textContent ?? null
}

function chipVisible(): boolean {
  return !!chipEl()?.classList.contains('is-visible')
}

function hoverMatchMedia(hover: boolean) {
  return (query: string) => ({
    matches: query.includes('hover: hover') ? hover : false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })
}

describe('TipDirective', () => {
  let els: HTMLElement[] = []

  function mountTip(value?: unknown, opts: { arg?: string; title?: string } = {}): HTMLElement {
    const el = document.createElement('button')
    if (opts.title) el.setAttribute('title', opts.title)
    document.body.appendChild(el)
    TipDirective.mounted(el, { value, arg: opts.arg } as never)
    els.push(el)
    return el
  }

  beforeEach(() => {
    // Fake only the timer APIs the directive uses; faking the whole scheduler
    // stalls Vue/queueMicrotask and leaves fork workers unable to exit.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    vi.stubGlobal('matchMedia', hoverMatchMedia(true))
  })

  afterEach(() => {
    for (const el of els) TipDirective.unmounted(el)
    els = []
    vi.clearAllTimers()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  describe('what it shows', () => {
    it('shows an explicit binding after the hover delay, then hides on leave', () => {
      const el = mountTip('A long explanation')

      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(299)
      expect(chipVisible(), 'must not flash on a pass-by').toBe(false)

      vi.advanceTimersByTime(1)
      expect(chipVisible()).toBe(true)
      expect(chipText()).toBe('A long explanation')

      el.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
      expect(chipVisible()).toBe(false)
    })

    it('reads the element’s own title when no value is bound', () => {
      const el = mountTip(undefined, { title: 'Short label' })
      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      expect(chipText()).toBe('Short label')
    })

    it('prefers data-tip over title so one element can carry both strings', () => {
      // The 「总结经验」 split: `title` is the short name (the accessible name
      // and the ActionBar's "more" menu row), `data-tip` the explanation.
      const el = mountTip(undefined, { title: 'Summarize' })
      el.setAttribute('data-tip', 'Pick out what this conversation is worth remembering')
      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      expect(chipText()).toBe('Pick out what this conversation is worth remembering')

      // The short name is only parked while the chip is up (so the OS tooltip
      // does not double up), and comes back exactly as it was.
      el.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
      expect(el.getAttribute('title')).toBe('Summarize')
    })

    it('renders nothing for an empty label', () => {
      const el = mountTip('')
      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(500)
      expect(chipEl()).toBeNull()
    })

    it('follows a value change while the chip is on screen', () => {
      const el = mountTip('Before')
      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      TipDirective.updated!(el, { value: 'After' } as never)
      expect(chipText()).toBe('After')
    })
  })

  describe('container delegation', () => {
    it('gives the chip to whichever descendant title the pointer is over', () => {
      // One `v-tip` on an ActionBar covers the whole row: the buttons are not
      // touched, they just keep their own `title`.
      const bar = mountTip(undefined)
      const one = document.createElement('button')
      one.setAttribute('title', 'First')
      const two = document.createElement('button')
      two.setAttribute('title', 'Second')
      bar.append(one, two)

      one.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      expect(chipText()).toBe('First')

      two.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      expect(chipText()).toBe('Second')
    })

    it('does not restart the clock while moving inside the same anchor', () => {
      const bar = mountTip(undefined)
      const btn = document.createElement('button')
      btn.setAttribute('title', 'Label')
      const inner = document.createElement('span')
      btn.appendChild(inner)
      bar.appendChild(btn)

      btn.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(200)
      // The pointer moved onto the button's own icon — same anchor, same chip.
      inner.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(100)
      expect(chipVisible()).toBe(true)
    })

    it('stays up while the pointer moves between the anchor’s children', () => {
      const bar = mountTip(undefined)
      const btn = document.createElement('button')
      btn.setAttribute('title', 'Label')
      const inner = document.createElement('span')
      btn.appendChild(inner)
      bar.appendChild(btn)

      btn.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      expect(chipVisible()).toBe(true)

      inner.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: btn }))
      expect(chipVisible()).toBe(true)
    })
  })

  describe('parking the native title', () => {
    it('removes the title while the chip is up and puts it back on leave', () => {
      // Both tooltips at once would double up: the OS one is drawn by the
      // browser, so the only way to suppress it is to take the attribute off.
      const el = mountTip('Explanation', { title: 'Short' })
      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)

      expect(el.hasAttribute('title')).toBe(false)
      expect(el.getAttribute('data-tip-title')).toBe('Short')

      el.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
      expect(el.getAttribute('title')).toBe('Short')
      expect(el.hasAttribute('data-tip-title')).toBe(false)
    })

    it('keeps a title that was rewritten while the chip held it', () => {
      // Vue re-patches `title` on a language switch / toggle. Restoring the
      // stale copy would undo that patch.
      const el = mountTip('Explanation', { title: 'Old' })
      el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      vi.advanceTimersByTime(300)
      el.setAttribute('title', 'New')
      el.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
      expect(el.getAttribute('title')).toBe('New')
    })
  })

  describe('keyboard and touch', () => {
    it('shows immediately on keyboard focus', () => {
      const el = mountTip('Label')
      el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipVisible()).toBe(true)
      el.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
      expect(chipVisible()).toBe(false)
    })

    it('ignores focus on touch-only hosts (a tap must not pop a chip)', () => {
      vi.stubGlobal('matchMedia', hoverMatchMedia(false))
      const el = mountTip('Label')
      el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipVisible()).toBe(false)
    })

    it('reveals on a 450ms hold and swallows the release click', () => {
      const el = mountTip('Settings')

      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      vi.advanceTimersByTime(449)
      expect(chipVisible()).toBe(false)

      vi.advanceTimersByTime(1)
      expect(chipVisible()).toBe(true)
      expect(chipText()).toBe('Settings')

      const end = makeTouch('touchend', 10, 10)
      el.dispatchEvent(end)
      // preventDefault on touchend is what stops the synthetic click: a gesture
      // that exists to reveal a name must not also press the button.
      expect(end.defaultPrevented).toBe(true)
      expect(chipVisible()).toBe(false)
    })

    it('treats a short tap as a normal tap', () => {
      const el = mountTip('Label')
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      vi.advanceTimersByTime(200)
      const end = makeTouch('touchend', 10, 10)
      el.dispatchEvent(end)
      vi.advanceTimersByTime(500)
      expect(chipVisible()).toBe(false)
      expect(end.defaultPrevented).toBe(false)
    })

    it('cancels the hold when the finger moves (a scroll, not a hold)', () => {
      const el = mountTip('Label')
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      el.dispatchEvent(makeTouch('touchmove', 10, 40))
      vi.advanceTimersByTime(500)
      expect(chipVisible()).toBe(false)
    })

    it('swallows the contextmenu a hold synthesises, but not a real right-click', () => {
      const el = mountTip('Label')

      const idle = new Event('contextmenu', { bubbles: true, cancelable: true })
      el.dispatchEvent(idle)
      expect(idle.defaultPrevented, 'a right-click without a hold keeps the native menu').toBe(false)

      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      vi.advanceTimersByTime(500)
      const synthesised = new Event('contextmenu', { bubbles: true, cancelable: true })
      el.dispatchEvent(synthesised)
      expect(synthesised.defaultPrevented).toBe(true)
    })

    it('ignores touch frames that carry no touch point', () => {
      const el = mountTip('Label')
      const noPoint = (type: string) => {
        const ev = new Event(type, { bubbles: true, cancelable: true })
        Object.defineProperty(ev, 'touches', { value: [] })
        return ev
      }
      expect(() => el.dispatchEvent(noPoint('touchstart'))).not.toThrow()
      vi.advanceTimersByTime(500)
      expect(chipVisible()).toBe(false)

      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      expect(() => el.dispatchEvent(noPoint('touchmove'))).not.toThrow()
      vi.advanceTimersByTime(500)
      expect(chipVisible()).toBe(true)
    })

    it('drops a pending hold on touchcancel and hides the chip', () => {
      const el = mountTip('Label')
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      vi.advanceTimersByTime(500)
      expect(chipVisible()).toBe(true)
      el.dispatchEvent(makeTouch('touchcancel', 10, 10))
      expect(chipVisible()).toBe(false)

      const end = makeTouch('touchend', 10, 10)
      el.dispatchEvent(end)
      expect(end.defaultPrevented).toBe(false)
    })

    it('hides on click', () => {
      const el = mountTip('Label')
      el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipVisible()).toBe(true)
      el.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      expect(chipVisible()).toBe(false)
    })
  })

  describe('placement', () => {
    function stubRect(el: HTMLElement, rect: { left: number; top: number; width: number; height: number }) {
      el.getBoundingClientRect = () => ({
        x: rect.left, y: rect.top, left: rect.left, top: rect.top,
        right: rect.left + rect.width, bottom: rect.top + rect.height,
        width: rect.width, height: rect.height, toJSON: () => ({}),
      }) as DOMRect
    }

    it('defaults to the top placement and follows the :bottom arg', () => {
      document.documentElement.style.fontSize = '15px'
      const el = mountTip('Label')
      stubRect(el, { left: 400, top: 300, width: 30, height: 30 })

      el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipEl()!.dataset.place).toBe('top')

      TipDirective.unmounted(el)
      els = []
      document.body.innerHTML = ''

      const below = mountTip('Label', { arg: 'bottom' })
      stubRect(below, { left: 400, top: 300, width: 30, height: 30 })
      below.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipEl()!.dataset.place).toBe('bottom')
      document.documentElement.style.fontSize = ''
    })

    it('flips to the opposite side when the preferred one has no room', () => {
      const el = mountTip('Label')
      // 10px from the top of the window: no room above.
      stubRect(el, { left: 400, top: 10, width: 30, height: 30 })
      el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipEl()!.dataset.place).toBe('bottom')
    })

    it('re-places on scroll and drops the chip when the anchor is gone', () => {
      const el = mountTip('Label')
      stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
      el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipVisible()).toBe(true)

      // A hidden anchor (v-show / collapsed panel) reports a 0x0 rect.
      stubRect(el, { left: 0, top: 0, width: 0, height: 0 })
      window.dispatchEvent(new Event('scroll'))
      expect(chipVisible()).toBe(false)
    })

    it('reuses one chip for every anchor', () => {
      const first = mountTip('First')
      const second = mountTip('Second')
      first.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      const chip = chipEl()
      second.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(chipEl()).toBe(chip)
      expect(document.body.querySelectorAll('.tip-chip')).toHaveLength(1)
    })
  })

  it('ignores updated on an element the directive never mounted', () => {
    const stranger = document.createElement('button')
    document.body.appendChild(stranger)
    expect(() => TipDirective.updated!(stranger, { value: 'x' } as never)).not.toThrow()
  })

  it('stops responding after unmount', () => {
    const el = mountTip('Label')
    TipDirective.unmounted(el)
    els = []
    el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(500)
    expect(chipVisible()).toBe(false)
  })
})

describe('the chip is wired into the app', () => {
  const main = readWebFile('src/main.ts')
  const app = readWebFile('src/App.vue')
  const shareMain = readWebFile('src/share/main.ts')

  it('registers the directive and loads its global stylesheet', () => {
    // Without the registration the directive silently does nothing (Vue only
    // warns); without the sheet the chip is an unstyled body-level div.
    expect(main).toContain("app.directive('tip', TipDirective)")
    // The sheet is loaded through App.vue (the component-sheet list), which is
    // where shareStylesheetParity.test.ts compares the app and share entries.
    expect(app).toContain("import './assets/tooltip.css'")
    // The share SPA renders the same ChatMessageItem, whose meta bar carries
    // `v-tip` — it needs both the directive and the sheet.
    expect(shareMain).toContain("app.directive('tip', TipDirective)")
    expect(shareMain).toContain("import '../assets/tooltip.css'")
  })
})
