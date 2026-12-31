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

  // tap: true — 问号这类没有别的手势的元素：手机上点一下就弹，不用长按 450ms。
  describe('tap mode (v-tip="{ text, tap: true }")', () => {
    it('reveals on a plain tap instead of waiting for a hold', () => {
      const el = mountTip({ text: 'Explanation', tap: true })
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      expect(chipVisible()).toBe(true)
      expect(chipText()).toBe('Explanation')
      // 松手时吞掉合成的 click（否则 click 会立刻把它收起来），气泡保持可见。
      const end = makeTouch('touchend', 10, 10)
      el.dispatchEvent(end)
      expect(end.defaultPrevented).toBe(true)
      expect(chipVisible()).toBe(true)
    })

    it('hides on the next tap on the same anchor', () => {
      const el = mountTip({ text: 'Explanation', tap: true })
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      el.dispatchEvent(makeTouch('touchend', 10, 10))
      expect(chipVisible()).toBe(true)
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      el.dispatchEvent(makeTouch('touchend', 10, 10))
      expect(chipVisible()).toBe(false)
    })

    it('hides when the finger moves (a scroll, not a tap)', () => {
      const el = mountTip({ text: 'Explanation', tap: true })
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      expect(chipVisible()).toBe(true)
      el.dispatchEvent(makeTouch('touchmove', 10, 40))
      expect(chipVisible()).toBe(false)
    })

    it('hides on a tap somewhere else on the page', () => {
      const el = mountTip({ text: 'Explanation', tap: true })
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      el.dispatchEvent(makeTouch('touchend', 10, 10))
      expect(chipVisible()).toBe(true)
      const other = document.createElement('div')
      document.body.appendChild(other)
      other.dispatchEvent(makeTouch('touchstart', 1, 1))
      expect(chipVisible()).toBe(false)
    })

    it('keeps the hold gesture working for elements that did not opt in', () => {
      const el = mountTip('Label')
      el.dispatchEvent(makeTouch('touchstart', 10, 10))
      expect(chipVisible()).toBe(false)
      vi.advanceTimersByTime(450)
      expect(chipVisible()).toBe(true)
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

describe('TipDirective — uncovered paths', () => {
  let els: HTMLElement[] = []

  function mountTip(value?: unknown, opts: { arg?: string; title?: string } = {}): HTMLElement {
    const el = document.createElement('button')
    if (opts.title) el.setAttribute('title', opts.title)
    document.body.appendChild(el)
    TipDirective.mounted(el, { value, arg: opts.arg } as never)
    els.push(el)
    return el
  }

  function stubRect(el: HTMLElement, rect: { left: number; top: number; width: number; height: number }) {
    el.getBoundingClientRect = () => ({
      x: rect.left, y: rect.top, left: rect.left, top: rect.top,
      right: rect.left + rect.width, bottom: rect.top + rect.height,
      width: rect.width, height: rect.height, toJSON: () => ({}),
    }) as DOMRect
  }

  beforeEach(() => {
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

  // 指针移到一个既没有 title 也没有 data-tip 的地方：待显示的那一次要取消，
  // 已经在屏幕上的气泡要收起来 —— 否则离开按钮后气泡会一直挂着。
  it('cancels a pending reveal and drops the chip when the pointer leaves every anchor', () => {
    const bar = mountTip(undefined)
    const btn = document.createElement('button')
    btn.setAttribute('title', 'Label')
    const blank = document.createElement('span')
    bar.append(btn, blank)

    btn.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(150)
    blank.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(500)
    expect(chipVisible(), 'a cancelled hover must not reveal later').toBe(false)

    btn.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(300)
    expect(chipVisible()).toBe(true)
    blank.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    expect(chipVisible(), 'moving off the anchor must hide the chip').toBe(false)
  })

  // 一个既没有 title 也没有 data-tip 的容器：什么都不显示，而不是显示一个空气泡。
  it('shows nothing when the anchor carries no text at all', () => {
    const bar = mountTip(undefined)
    const blank = document.createElement('span')
    bar.appendChild(blank)
    blank.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(500)
    expect(chipEl()).toBeNull()
  })

  // 指针移出到锚点之外的节点时收起；移到锚点的子节点时保持（上面的用例已钉）。
  it('hides on mouseout when the pointer leaves the anchor entirely', () => {
    const el = mountTip('Label')
    el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(300)
    expect(chipVisible()).toBe(true)
    el.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: document.body }))
    expect(chipVisible()).toBe(false)
  })

  // 焦点移入一个没有可显示文字的节点：不弹气泡（键盘用户也不该看到空气泡）。
  it('does not reveal on focus when the focused node carries no text', () => {
    const bar = mountTip(undefined)
    const blank = document.createElement('span')
    bar.appendChild(blank)
    blank.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(chipVisible()).toBe(false)
  })

  // 焦点移出：收起（focusout 与 mouseout 各走一遍，两条路径都要清干净）。
  it('hides on focusout even when nothing was showing yet', () => {
    const el = mountTip('Label')
    expect(() => el.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))).not.toThrow()
    expect(chipVisible()).toBe(false)
  })

  // 长按途中手指没动够阈值：仍然要弹气泡。
  it('keeps the hold when the finger moves less than the threshold', () => {
    const el = mountTip('Label')
    el.dispatchEvent(makeTouch('touchstart', 10, 10))
    el.dispatchEvent(makeTouch('touchmove', 12, 12))
    vi.advanceTimersByTime(450)
    expect(chipVisible()).toBe(true)
  })

  // 没有触摸点时 touchmove 直接返回，不会清掉已经起手的计时器。
  it('ignores a touchmove with no touch point', () => {
    const el = mountTip('Label')
    el.dispatchEvent(makeTouch('touchstart', 10, 10))
    const noPoint = new Event('touchmove', { bubbles: true, cancelable: true })
    Object.defineProperty(noPoint, 'touches', { value: [] })
    el.dispatchEvent(noPoint)
    vi.advanceTimersByTime(450)
    expect(chipVisible()).toBe(true)
  })

  // touchmove 在没有起手计时器时直接返回（没有 hold 可取消）。
  it('ignores a touchmove that never had a hold started', () => {
    const el = mountTip('Label')
    expect(() => el.dispatchEvent(makeTouch('touchmove', 10, 40))).not.toThrow()
    expect(chipVisible()).toBe(false)
  })

  // touchstart 落在一个没有可显示文字的节点上：不起计时器，也就不会弹气泡。
  it('does not start a hold on a node with no text', () => {
    const bar = mountTip(undefined)
    const blank = document.createElement('span')
    bar.appendChild(blank)
    blank.dispatchEvent(makeTouch('touchstart', 10, 10))
    vi.advanceTimersByTime(500)
    expect(chipVisible()).toBe(false)
  })

  // 显式绑定时，指针落在根元素之外的节点上不弹（子树外的目标不属于这个指令）。
  it('ignores a pointer outside the element when the binding is explicit', () => {
    const el = mountTip('Label')
    const outside = document.createElement('span')
    document.body.appendChild(outside)
    outside.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(500)
    expect(chipVisible()).toBe(false)
  })

  // 焦点在显式绑定的元素上但目标在子树外：同样不弹。
  it('ignores focus outside the element when the binding is explicit', () => {
    const el = mountTip('Label')
    const outside = document.createElement('span')
    document.body.appendChild(outside)
    outside.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(chipVisible()).toBe(false)
  })

  // 对象形式的绑定：placement 与 delay 都从值里读，delay 决定多快出现。
  it('reads placement and delay from the object binding', () => {
    const el = mountTip({ text: 'Slow one', placement: 'left', delay: 800 })
    stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
    el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(799)
    expect(chipVisible(), 'the object delay must be honoured').toBe(false)
    vi.advanceTimersByTime(1)
    expect(chipVisible()).toBe(true)
    expect(chipEl()!.dataset.place).toBe('left')
  })

  // 对象绑定里 text 不是字符串（例如只有 placement）：退回到读元素自己的 title。
  it('falls back to the element title when the object binding has no text', () => {
    const el = mountTip({ placement: 'bottom' }, { title: 'From title' })
    stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
    el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(chipText()).toBe('From title')
    expect(chipEl()!.dataset.place).toBe('bottom')
  })

  // 未知的 :arg 值退回 top，而不是把垃圾值当 placement 用。
  it('falls back to the top placement for an unknown arg', () => {
    const el = mountTip('Label', { arg: 'diagonal' })
    stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
    el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(chipEl()!.dataset.place).toBe('top')
  })

  // 锚点已经从 DOM 上移除时，滚动事件把气泡收起来（不再跟一个不存在的节点）。
  it('drops the chip on scroll when the anchor was removed from the DOM', () => {
    const el = mountTip('Label')
    stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
    el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(chipVisible()).toBe(true)
    el.remove()
    window.dispatchEvent(new Event('scroll'))
    expect(chipVisible()).toBe(false)
  })

  // 没有正在显示的锚点时，滚动事件什么都不做（不能因为滚动就 panic）。
  it('ignores scroll and resize when nothing is showing', () => {
    expect(() => window.dispatchEvent(new Event('scroll'))).not.toThrow()
    expect(() => window.dispatchEvent(new Event('resize'))).not.toThrow()
  })

  // resize 也要重新定位（滚动与 resize 都走同一条 reposition）。
  it('re-places on resize', () => {
    const el = mountTip('Label')
    stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
    el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(chipVisible()).toBe(true)
    stubRect(el, { left: 100, top: 200, width: 30, height: 30 })
    window.dispatchEvent(new Event('resize'))
    expect(chipVisible()).toBe(true)
    expect(chipEl()!.style.left).not.toBe('')
  })

  // 显式文本的 updated 在气泡显示期间也要立刻换字并重新定位。
  it('re-places when the text changes while the chip is showing', () => {
    const el = mountTip('Before')
    stubRect(el, { left: 400, top: 300, width: 30, height: 30 })
    el.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    TipDirective.updated!(el, { value: { text: 'After', placement: 'bottom' } } as never)
    expect(chipText()).toBe('After')
    expect(chipEl()!.dataset.place).toBe('bottom')
  })

  // 没有显式文本的 updated 只改状态，不动屏幕上那块（它描述的是别的锚点）。
  it('does not touch the on-screen chip when the updated element is not its anchor', () => {
    const first = mountTip('First')
    stubRect(first, { left: 400, top: 300, width: 30, height: 30 })
    first.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    const second = mountTip(undefined, { title: 'Second' })
    TipDirective.updated!(second, { value: undefined } as never)
    expect(chipText()).toBe('First')
  })
})
