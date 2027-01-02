import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick, ref } from 'vue'
import ActionBar from '@/components/common/ActionBar.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en: { nav: { more: 'More' }, common: { back: 'Back' } } },
})

/**
 * ActionBar is the single control behind every icon row: it decides the folding
 * (menu mode) and the drag/fade (scroll mode). jsdom has no layout, so the
 * widths are supplied by hand — the point of these tests is the DECISION, which
 * is exactly the part that used to be duplicated per bar.
 *
 * Buttons are icons only and carry their wording in `title`; that is also what
 * the "more" menu lists, so the mount helper gives every button one.
 */

interface Sizes {
  /** Width one button needs. */
  icon: number
  /** Room the bar has. */
  available: number
}

function mountBar(opts: {
  mode?: 'menu' | 'scroll'
  sizes?: Sizes
  count?: number
  alwaysMore?: boolean
  /** Give every button a title (default). Turn off to cover untitled buttons. */
  titled?: boolean
  /** Second level for a folded row (see ActionBar's `submenu`). */
  submenu?: (el: HTMLElement) => { label: string; run: () => void }[] | null
} = {}) {
  const count = opts.count ?? 3
  const titled = opts.titled ?? true
  const sizes: Sizes = opts.sizes ?? { icon: 100, available: 500 }

  const barRef = ref<{ measure: () => void } | null>(null)

  const Comp = defineComponent({
    render() {
      return h(
        ActionBar,
        { ref: barRef, mode: opts.mode ?? 'menu', alwaysMore: opts.alwaysMore, submenu: opts.submenu },
        {
          default: () => Array.from({ length: count }, (_, i) =>
            h('button', { class: 'btn', title: titled ? `Action ${i + 1}` : undefined }, [h('span', { class: 'icon' })]),
          ),
          'menu-extra': () => h('button', { class: 'dropdown-item' }, 'Delete'),
        },
      )
    },
  })

  const wrapper = mount(Comp, { global: { plugins: [i18n] } })
  const bar = wrapper.element as HTMLElement

  Object.defineProperty(bar, 'clientWidth', { configurable: true, value: sizes.available })
  // jsdom reports 0 for scrollWidth; the row's icon total is what scroll mode
  // compares against its own width.
  Object.defineProperty(bar, 'scrollWidth', { configurable: true, value: sizes.icon })
  const buttons = Array.from(bar.children).filter(
    (el): el is HTMLElement => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more'),
  )
  const perIcon = sizes.icon / Math.max(1, buttons.length)
  buttons.forEach((b, i) => {
    b.getBoundingClientRect = () =>
      ({ left: i * perIcon, right: (i + 1) * perIcon, width: perIcon, top: 0, bottom: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
  })

  return { wrapper, bar, measure: () => barRef.value?.measure() }
}

afterEach(() => {
  document.body.innerHTML = ''
  // Tests here stub getComputedStyle / ResizeObserver / requestAnimationFrame.
  // Without this, one test's fake silently decides the next test's layout.
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('ActionBar — buttons are icons only', () => {
  // A `.action-label` inside a button used to be shown when the row had room.
  // It is gone: the bar never adds a label class and never measures one. This
  // pins the removal, because re-introducing the class silently brings back the
  // whole "measure the labelled width" machinery the fold no longer does.
  it('never adds a label or measuring class to the bar', async () => {
    const { bar, measure } = mountBar({ sizes: { icon: 90, available: 500 } })
    measure()
    await nextTick()
    expect(bar.className).not.toContain('ab--labels')
    expect(bar.className).not.toContain('ab-measuring')
  })
})

describe('ActionBar — the bar cannot see past its parent', () => {
  // `min-width: min-content` puts a floor under the row, so a bar squeezed
  // inside a narrower parent keeps reporting its floor while what it paints
  // spills out and gets clipped. The parent's content box is the honest
  // ceiling, and ignoring it folded nothing (measured on the session-list
  // header: 220px sidebar, bar still reporting 236px).
  it('uses the parent’s width when the bar reports more than it has', async () => {
    // 5 × 100 = 500 in a 500px bar, so nothing is folded to begin.
    const { bar, measure } = mountBar({ count: 5, sizes: { icon: 500, available: 500 } })
    const hiddenCount = () => Array.from(bar.children).filter(
      el => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more') && el.style.display === 'none',
    ).length
    measure()
    await nextTick()
    expect(hiddenCount()).toBe(0)

    const parent = bar.parentElement as HTMLElement
    Object.defineProperty(parent, 'clientWidth', { configurable: true, value: 220 })
    // The bar itself keeps lying about its width, exactly like the real one.
    measure()
    await nextTick()
    expect(hiddenCount(), 'the bar must fold down to the room its parent really gives it').toBeGreaterThan(0)
  })

  it('ignores a parent that has no layout (jsdom, a hidden pane)', async () => {
    const { bar, measure } = mountBar({ count: 3, sizes: { icon: 90, available: 500 } })
    const parent = bar.parentElement as HTMLElement
    Object.defineProperty(parent, 'clientWidth', { configurable: true, value: 0 })
    measure()
    await nextTick()
    const hidden = Array.from(bar.children).filter(el => (el as HTMLElement).style.display === 'none')
    expect(hidden.length).toBe(0)
  })
})

describe('ActionBar — the room a bar has', () => {
  it('subtracts the bar’s own padding from the room it has', async () => {
    // Padding is not room the buttons can use; counting it lets the row
    // overflow by exactly that much.
    // 5 × 100 = 500 in a 500px bar: fits with no padding, must fold with 40px.
    const { bar, measure } = mountBar({ count: 5, sizes: { icon: 500, available: 500 } })
    vi.spyOn(window, 'getComputedStyle').mockReturnValue({
      paddingLeft: '20px',
      paddingRight: '20px',
      columnGap: '0px',
      fontSize: '15px',
    } as unknown as CSSStyleDeclaration)
    measure()
    await nextTick()
    const hidden = Array.from(bar.children).filter(
      el => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more') && el.style.display === 'none',
    )
    expect(hidden.length).toBeGreaterThan(0)
  })
})

describe('ActionBar — folding (menu mode)', () => {
  it('folds the tail into the more button when the icons alone overflow', async () => {
    // 5 buttons × 60 = 300 > 200 available.
    const { bar, wrapper, measure } = mountBar({
      count: 5,
      sizes: { icon: 300, available: 200 },
    })
    measure()
    await nextTick()
    expect(wrapper.find('[data-ab-more]').exists()).toBe(true)
    const hidden = Array.from(bar.children).filter(
      el => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more') && el.style.display === 'none',
    )
    expect(hidden.length).toBeGreaterThan(0)
  })

  it('leaves an untitled button out of the menu instead of listing a blank row', async () => {
    // The menu entry's text is the button's own title/aria-label. A button with
    // neither has nothing to say in the menu, so it must not render a row the
    // user cannot read. Mixed row on purpose: the titled one must still be
    // listed, which proves the filter is per button and not per bar.
    const { bar, wrapper, measure } = mountBar({ count: 3, sizes: { icon: 300, available: 100 } })
    const buttons = Array.from(bar.children).filter(
      (el): el is HTMLElement => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more'),
    )
    // Everything folds at 100px, so all three land in the menu — two of them
    // with their titles stripped.
    buttons[0].removeAttribute('title')
    buttons[2].removeAttribute('title')
    measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    await nextTick()
    await nextTick()

    const items = Array.from(document.body.querySelectorAll('.ab-menu-item'))
    expect(items.map(el => (el.textContent ?? '').trim())).toEqual(['Action 2'])
  })

  it('keeps every button inline when nothing overflows', async () => {
    const { bar, wrapper, measure } = mountBar({ count: 3, sizes: { icon: 90, available: 500 } })
    measure()
    await nextTick()
    expect(wrapper.find('[data-ab-more]').exists()).toBe(false)
    const hidden = Array.from(bar.children).filter(el => (el as HTMLElement).style.display === 'none')
    expect(hidden.length).toBe(0)
  })

  it('offers the folded buttons (and the host’s own entries) in the menu', async () => {
    const { wrapper, measure } = mountBar({
      count: 5,
      sizes: { icon: 300, available: 200 },
      alwaysMore: true,
    })
    measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    await nextTick()
    await nextTick()

    // PopupMenu teleports to <body>, so the items live outside the wrapper.
    const texts = Array.from(document.body.querySelectorAll('.ab-menu-item, .dropdown-item')).map(
      el => el.textContent ?? '',
    )
    expect(texts.some(t => t.includes('Action 5'))).toBe(true)
    expect(texts.some(t => t.includes('Delete'))).toBe(true)
  })

  it('re-reads a folded entry’s text when the button’s title changes', async () => {
    // The file manager's expand-all button says "expand all" and later
    // "collapse all". Folded into the menu, the open menu must follow the
    // button instead of keeping the wording it had at the last measure.
    const title = ref('Expand all')
    const barRef = ref<{ measure: () => void } | null>(null)
    const Comp = defineComponent({
      render: () => h(ActionBar, { ref: barRef }, {
        default: () => h('button', { class: 'btn', title: title.value }, [h('span', { class: 'icon' })]),
      }),
    })
    const wrapper = mount(Comp, { global: { plugins: [i18n] }, attachTo: document.body })
    const bar = wrapper.element as HTMLElement
    Object.defineProperty(bar, 'clientWidth', { configurable: true, value: 40 })
    const btn = bar.querySelector('button.btn') as HTMLElement
    btn.getBoundingClientRect = () => ({
      width: 300, left: 0, right: 300, top: 0, bottom: 0, height: 0, x: 0, y: 0, toJSON: () => ({}),
    }) as DOMRect

    barRef.value!.measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    const texts = () => Array.from(document.body.querySelectorAll('.ab-menu-item'))
      .map(el => el.textContent ?? '')
    expect(texts().some(t => t.includes('Expand all'))).toBe(true)

    title.value = 'Collapse all'
    await nextTick()
    await flushPromises()
    expect(texts().some(t => t.includes('Collapse all'))).toBe(true)
    expect(texts().some(t => t.includes('Expand all'))).toBe(false)
    wrapper.unmount()
  })

  it('shows the more button even with nothing folded when the host owns menu entries', async () => {
    const { wrapper, measure } = mountBar({ count: 2, sizes: { icon: 60, available: 500 }, alwaysMore: true })
    measure()
    await nextTick()
    expect(wrapper.find('[data-ab-more]').exists()).toBe(true)
  })

  it('lists a button by its short data-menu-label, not its long tooltip', async () => {
    // A folded button can carry a whole sentence in `title` (a blocked "Run"
    // explains why). The menu lists the short name from `data-menu-label`;
    // the long text belongs in the dialog the click raises, not in a menu row.
    const barRef = ref<{ measure: () => void } | null>(null)
    const Comp = defineComponent({
      render: () => h(ActionBar, { ref: barRef }, {
        default: () => h('button', {
          class: 'btn',
          title: '还有 2 个问题待处理，配好才能运行',
          'data-menu-label': '运行',
        }, [h('span', { class: 'icon' })]),
      }),
    })
    const wrapper = mount(Comp, { global: { plugins: [i18n] }, attachTo: document.body })
    const bar = wrapper.element as HTMLElement
    Object.defineProperty(bar, 'clientWidth', { configurable: true, value: 40 })
    const btn = bar.querySelector('button.btn') as HTMLElement
    btn.getBoundingClientRect = () => ({
      width: 300, left: 0, right: 300, top: 0, bottom: 0, height: 0, x: 0, y: 0, toJSON: () => ({}),
    }) as DOMRect

    barRef.value!.measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    const labels = Array.from(document.body.querySelectorAll('.ab-menu-item')).map(el => (el.textContent ?? '').trim())
    expect(labels).toContain('运行')
    expect(labels.some(l => l.includes('配好才能运行'))).toBe(false)
    wrapper.unmount()
  })

  /**
   * The width arithmetic is not allowed to be the last word.
   *
   * With `align="end"` the row is justified to flex-end, so overflow spills out
   * of the START edge, where `overflow: hidden` clips the first button — and the
   * element still reports `scrollWidth === clientWidth`, so the browser claims
   * nothing is wrong. A row measured while the bar was a few pixels wider than
   * it paints therefore loses the first icon (seen in the file viewer: the
   * refresh glyph arrived cut in half).
   *
   * jsdom cannot lay out flex, so the fake below answers with the PHYSICAL
   * truth: buttons are right-aligned, which means their `left` goes negative
   * once the content is wider than the bar. `clientWidth` is deliberately left
   * at the stale, wider value — that is exactly the defect.
   */
  it('keeps folding while the first button still sticks out of the bar', async () => {
    const count = 3
    const perIcon = 200
    const paintedWidth = 500 // what the browser actually shows
    const staleClientWidth = 620 // what measure() believes

    const barRef = ref<{ measure: () => void } | null>(null)
    const Comp = defineComponent({
      render() {
        return h(
          ActionBar,
          { ref: barRef, mode: 'menu', alwaysMore: true },
          {
            default: () => Array.from({ length: count }, (_, i) =>
              h('button', { class: 'btn', title: `Action ${i + 1}` }, [h('span', { class: 'action-label' }, `Action ${i + 1}`)]),
            ),
          },
        )
      },
    })
    const wrapper = mount(Comp, { global: { plugins: [i18n] } })
    const bar = wrapper.element as HTMLElement
    Object.defineProperty(bar, 'clientWidth', { configurable: true, value: staleClientWidth })
    // The bar's own box, as the browser would report it: 500px wide at x=0.
    bar.getBoundingClientRect = () =>
      ({ left: 0, right: paintedWidth, top: 0, bottom: 0, width: paintedWidth, height: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect

    const buttons = Array.from(bar.children).filter(
      (el): el is HTMLElement => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more'),
    )
    buttons.forEach((b, i) => {
      b.getBoundingClientRect = () => {
        // Right-aligned row: the visible ones are pushed to the trailing edge,
        // so a row that does not fit starts at a NEGATIVE x.
        const visible = buttons.filter(el => el.style.display !== 'none').length
        const left = Math.min(0, paintedWidth - visible * perIcon) + i * perIcon
        return { left, width: perIcon, right: left + perIcon, top: 0, bottom: 0, height: 0, x: left, y: 0, toJSON: () => ({}) } as DOMRect
      }
    })

    barRef.value?.measure()
    await nextTick()

    const shown = buttons.filter(el => el.style.display !== 'none').length
    // The arithmetic believed 620px and kept all three; the ground truth is a
    // 500px bar, where 2 × 200 fit and 3 do not — so one button must have been
    // folded away even though clientWidth said there was room.
    expect(shown, 'the first button must not stick out of the bar').toBe(2)
  })
})

describe('ActionBar — the fold boundary does not flicker', () => {
  /**
   * The fold count is a step function of the bar's width. When the width sits
   * exactly on a boundary and wobbles by a pixel or two — live content
   * resizing a sibling, a webfont swap, an IME opening — the same button was
   * promoted and demoted every frame, so the toolbar visibly flickered
   * between "the icons are there" and "the icons are in the more menu".
   *
   * Promoting one more button now needs real spare room; demoting stays
   * unconditional (a too-wide row clips its first button).
   */
  it('keeps the fold count steady while the width wobbles around a boundary', async () => {
    const { bar, measure } = mountBar({ count: 3, sizes: { icon: 300, available: 500 } })
    const visible = () => Array.from(bar.children).filter(
      el => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more') && el.style.display !== 'none',
    ).length
    const setWidth = (w: number) => Object.defineProperty(bar, 'clientWidth', { configurable: true, value: w })

    // Find the width at which the row starts folding the last button, by
    // walking down from "everything fits".
    let boundary = 0
    for (let w = 500; w >= 100; w -= 1) {
      setWidth(w)
      measure()
      await nextTick()
      if (visible() < 3) { boundary = w; break }
    }
    expect(boundary, 'a fold boundary must exist for this test to mean anything').toBeGreaterThan(0)

    // At the boundary the row is folded. Wobbling across it must not promote
    // the button back: the extra room is a coincidence, not real spare room.
    setWidth(boundary)
    measure()
    await nextTick()
    const folded = visible()
    expect(folded).toBeLessThan(3)

    for (const w of [boundary + 1, boundary, boundary + 2, boundary + 1, boundary, boundary + 2, boundary + 1]) {
      setWidth(w)
      measure()
      await nextTick()
      expect(visible(), `the fold count changed at width ${w}`).toBe(folded)
    }

    // Real spare room DOES promote it again.
    setWidth(500)
    measure()
    await nextTick()
    expect(visible(), 'genuine spare room promotes the next button').toBe(3)
  })
})

describe('ActionBar — the bar shrinking by a hair', () => {
  /**
   * A fold decision goes stale when the bar's width creeps down in steps the
   * observer ignores. The width really does creep: a webfont swapping in or
   * fractional layout moves it a pixel at a time, and the old `< 2px` dead-band
   * swallowed every step — the row then overflowed and (with `align="end"`) the
   * first button was clipped instead of folded.
   */
  it('re-measures when the bar shrinks by a single pixel', async () => {
    const frames: Array<FrameRequestCallback> = []
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      frames.push(cb)
      // 0 keeps the component's `if (frame) return` dedupe honest while these
      // frames are drained by hand (a real id would stay latched for ever).
      return 0
    })
    vi.stubGlobal('cancelAnimationFrame', () => {})
    const observed: Array<{ callback: ResizeObserverCallback }> = []
    class FakeResizeObserver {
      constructor(public callback: ResizeObserverCallback) {
        observed.push(this)
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)

    try {
      // 5 × 100 = 500 fills the 500px bar exactly; one pixel narrower and a
      // button has to go. The old 2px dead-band swallowed that pixel.
      const { bar, measure } = mountBar({ count: 5, sizes: { icon: 500, available: 500 } })
      await nextTick()
      // Deterministic starting point: fold decided at width 500, nothing hidden.
      // (mountBar installs the fake clientWidth AFTER mounting, so the mount's
      // own measure ran on an un-laid-out bar.)
      frames.length = 0
      measure()
      await nextTick()
      const hiddenBefore = Array.from(bar.children).filter(
        el => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more') && el.style.display === 'none',
      )
      expect(hiddenBefore.length, 'the full row fits to begin with').toBe(0)

      // Teach the component the current width (mountBar installs the fake
      // clientWidth after mounting, so the first observer report is what
      // records it), then drop the frame that report queued.
      observed[0].callback([] as unknown as ResizeObserverEntry[], observed[0] as unknown as ResizeObserver)
      frames.length = 0

      // The bar shrinks by ONE pixel: below the old 2px dead-band.
      Object.defineProperty(bar, 'clientWidth', { configurable: true, value: 499 })
      observed[0].callback([] as unknown as ResizeObserverEntry[], observed[0] as unknown as ResizeObserver)

      const queued = frames.splice(0)
      expect(queued.length, 'a 1px shrink must schedule a re-measure').toBeGreaterThan(0)
      queued.forEach(cb => cb(0))
      await nextTick()

      const hiddenAfter = Array.from(bar.children).filter(
        el => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more') && el.style.display === 'none',
      )
      expect(hiddenAfter.length, 'a 1px shrink must re-run the fold').toBeGreaterThan(0)
    } finally {
      vi.unstubAllGlobals()
    }
  })
})

describe('ActionBar — scrolling (scroll mode)', () => {
  it('never folds a button away', async () => {
    const { bar, wrapper, measure } = mountBar({ mode: 'scroll', count: 5, sizes: { icon: 400, available: 200 } })
    measure()
    await nextTick()
    expect(wrapper.find('[data-ab-more]').exists()).toBe(false)
    expect(bar.classList.contains('ab--scroll')).toBe(true)
  })

  it('reports overflow only when the row really scrolls', async () => {
    const { bar, measure } = mountBar({ mode: 'scroll', count: 3, sizes: { icon: 90, available: 500 } })
    measure()
    await nextTick()
    expect(bar.classList.contains('ab--overflowing')).toBe(false)

    Object.defineProperty(bar, 'scrollWidth', { configurable: true, value: 900 })
    measure()
    await nextTick()
    expect(bar.classList.contains('ab--overflowing')).toBe(true)
  })

  it('marks the side that still has content behind it', async () => {
    const { bar, measure } = mountBar({ mode: 'scroll', count: 3, sizes: { icon: 90, available: 500 } })
    Object.defineProperty(bar, 'scrollWidth', { configurable: true, value: 900 })
    measure()
    await nextTick()
    // At the start: content to the right only.
    expect(bar.dataset.fadeLeft).toBe('0')
    expect(bar.dataset.fadeRight).toBe('1')

    Object.defineProperty(bar, 'scrollLeft', { configurable: true, value: 400 })
    bar.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(bar.dataset.fadeLeft).toBe('1')
    expect(bar.dataset.fadeRight).toBe('0')
  })
})

describe('ActionBar — wrapped buttons', () => {
  it('still reports overflow when the buttons sit in a wrapper', async () => {
    // The code preview groups its tools in a wrapper (it needs the group to
    // stop pointerdown from starting a card drag). No direct button means the
    // fold maths has nothing to do, but scroll mode must still know the row
    // overflows — otherwise the fades and drag never turn on and the row just
    // clips its last buttons.
    const wrapper = mount(ActionBar, {
      props: { mode: 'scroll' },
      global: { plugins: [i18n] },
      slots: { default: () => h('div', { class: 'wrap' }, [h('button', 'A'), h('button', 'B')]) },
    })
    const bar = wrapper.element as HTMLElement
    Object.defineProperty(bar, 'clientWidth', { configurable: true, value: 100 })
    Object.defineProperty(bar, 'scrollWidth', { configurable: true, value: 300 })
    ;(wrapper.vm as unknown as { measure: () => void }).measure()
    await nextTick()
    expect(bar.classList.contains('ab--overflowing')).toBe(true)
  })
})

describe('ActionBar — row gap', () => {
  const mountWith = (props: Record<string, unknown>) =>
    mount(ActionBar, {
      props,
      global: { plugins: [i18n] },
      slots: { default: () => h('button', 'A') },
    })

  it('separates the buttons by default', () => {
    // Regression: the gap was left to each host's CSS and the chat row ended up
    // at 0 — as soon as one button's background lit up, the two tints touched
    // and the pair read as a single control.
    const wrapper = mountWith({})
    expect((wrapper.element as HTMLElement).style.gap).toBe('calc(8 * var(--dp))')
  })

  it('lets a keyboard-like strip ask for zero', () => {
    const wrapper = mountWith({ gap: 0 })
    expect((wrapper.element as HTMLElement).style.gap).toBe('calc(0 * var(--dp))')
  })
})

describe('ActionBar — second level', () => {
  // A folded row may own a list of its own (the file header's translate →
  // languages). Its button is display:none, so its own popup would anchor to a
  // zero-size box; the menu has to offer the list itself.
  it('opens a nested list instead of clicking the hidden button', async () => {
    const runLang = vi.fn()
    const { wrapper, measure } = mountBar({
      count: 5,
      sizes: { icon: 300, available: 100 },
      submenu: el => (el.getAttribute('title') === 'Action 3'
        ? [
            { label: '简体中文', run: runLang },
            { label: 'English', run: () => {} },
          ]
        : null),
    })
    measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    await nextTick()
    await nextTick()

    const rows = () => Array.from(document.body.querySelectorAll('.ab-menu-item'))
    const parent = rows().find(el => (el.textContent ?? '').includes('Action 3'))
    expect(parent, 'the row is listed').toBeTruthy()
    expect(parent!.querySelector('.ab-menu-chevron'), 'the row shows it has a list').toBeTruthy()

    ;(parent as HTMLElement).click()
    await nextTick()
    await nextTick()
    const labels = rows().map(el => (el.textContent ?? '').trim())
    expect(labels).toContain('简体中文')
    expect(labels, 'the first level is replaced, not stacked').not.toContain('Action 3')

    const zh = rows().find(el => (el.textContent ?? '').includes('简体中文')) as HTMLElement
    zh.click()
    await flushPromises()
    expect(runLang).toHaveBeenCalledTimes(1)
    expect(document.body.querySelector('.popup-menu'), 'picking closes the menu').toBeNull()
  })

  it('returns to the first level without running anything', async () => {
    const runLang = vi.fn()
    const { wrapper, measure } = mountBar({
      count: 5,
      sizes: { icon: 300, available: 100 },
      submenu: el => (el.getAttribute('title') === 'Action 2'
        ? [{ label: '简体中文', run: runLang }]
        : null),
    })
    measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    await nextTick()
    await nextTick()

    const rows = () => Array.from(document.body.querySelectorAll('.ab-menu-item'))
    ;(rows().find(el => (el.textContent ?? '').includes('Action 2')) as HTMLElement).click()
    await nextTick()
    ;(rows().find(el => (el.textContent ?? '').includes('Back')) as HTMLElement).click()
    await nextTick()

    const labels = rows().map(el => (el.textContent ?? '').trim())
    expect(labels.some(l => l.includes('Action 5')), 'first level is back').toBe(true)
    expect(runLang).not.toHaveBeenCalled()
    expect(document.body.querySelector('.popup-menu'), 'going back keeps the menu open').not.toBeNull()
  })

  it('leaves plain rows acting immediately', async () => {
    const runAction = vi.fn()
    const { bar, wrapper, measure } = mountBar({
      count: 3,
      sizes: { icon: 300, available: 100 },
    })
    const buttons = Array.from(bar.children).filter(
      (el): el is HTMLElement => el instanceof HTMLElement && el.tagName === 'BUTTON' && !el.hasAttribute('data-ab-more'),
    )
    buttons[1].addEventListener('click', runAction)
    measure()
    await nextTick()
    await wrapper.find('[data-ab-more]').trigger('click')
    await flushPromises()
    await nextTick()
    await nextTick()

    const row = Array.from(document.body.querySelectorAll('.ab-menu-item'))
      .find(el => (el.textContent ?? '').includes('Action 2')) as HTMLElement
    row.click()
    await flushPromises()
    expect(runAction).toHaveBeenCalledTimes(1)
    expect(document.body.querySelector('.popup-menu')).toBeNull()
  })
})
