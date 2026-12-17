import { describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { useListNav } from '@/composables/useListNav'

function setup(count = 5) {
  let n = count
  const confirmed: number[] = []
  const changes: number[] = []
  const nav = useListNav({
    getCount: () => n,
    onConfirm: (i) => confirmed.push(i),
    onActiveChange: (i) => changes.push(i),
  })
  return { nav, confirmed, changes, setCount: (v: number) => { n = v } }
}

describe('useListNav', () => {
  it('starts with no active index', () => {
    const { nav } = setup()
    expect(nav.activeIndex.value).toBe(-1)
  })

  it('ArrowDown from unset selects the first item', () => {
    const { nav, changes } = setup()
    nav.down()
    expect(nav.activeIndex.value).toBe(0)
    expect(changes).toEqual([0])
  })

  it('ArrowUp from unset selects the last item', () => {
    const { nav } = setup(3)
    nav.up()
    expect(nav.activeIndex.value).toBe(2)
  })

  it('ArrowDown wraps to first after the last item', () => {
    const { nav } = setup(2)
    nav.down()
    nav.down()
    expect(nav.activeIndex.value).toBe(1)
    nav.down()
    expect(nav.activeIndex.value).toBe(0)
  })

  it('does not wrap when wrap is false', () => {
    let n = 2
    const nav = useListNav({
      getCount: () => n,
      onConfirm: () => {},
      wrap: false,
    })
    nav.down()
    nav.down()
    expect(nav.activeIndex.value).toBe(1)
    nav.down()
    expect(nav.activeIndex.value).toBe(1)
  })

  it('confirm calls onConfirm with the active index', () => {
    const { nav, confirmed } = setup()
    nav.down()
    nav.down()
    nav.confirm()
    expect(confirmed).toEqual([1])
  })

  it('confirm falls back to the first item when nothing is highlighted', () => {
    const { nav, confirmed } = setup()
    nav.confirm()
    expect(confirmed).toEqual([0])
  })

  it('confirmHighlighted does nothing when nothing is highlighted', () => {
    // Document-level Enter (useListKeys) uses confirmHighlighted: a bare Enter
    // with no prior ArrowUp/Down must NOT select item 0. The old fallback made
    // an out-of-focus Enter re-select the already-active chat session and
    // trigger a full switchSession reload (chat list flash).
    const { nav, confirmed } = setup()
    nav.confirmHighlighted()
    expect(confirmed).toEqual([])
    expect(nav.activeIndex.value).toBe(-1)
  })

  it('confirmHighlighted confirms the highlighted item', () => {
    const { nav, confirmed } = setup()
    nav.down()
    nav.down()
    nav.confirmHighlighted()
    expect(confirmed).toEqual([1])
  })

  it('confirm does nothing on an empty list', () => {
    const { nav, confirmed, setCount } = setup()
    setCount(0)
    nav.confirm()
    expect(confirmed).toEqual([])
  })

  it('down/up do nothing on an empty list', () => {
    const { nav, setCount } = setup()
    setCount(0)
    nav.down()
    expect(nav.activeIndex.value).toBe(-1)
    nav.up()
    expect(nav.activeIndex.value).toBe(-1)
  })

  it('reset clears the highlight', async () => {
    const { nav, setCount } = setup()
    nav.down()
    nav.reset()
    setCount(3)
    await nextTick()
    expect(nav.activeIndex.value).toBe(-1)
  })

  it('setActive moves to a specific index and clamps', () => {
    const { nav, changes } = setup(3)
    nav.setActive(99)
    expect(nav.activeIndex.value).toBe(2)
    expect(changes).toEqual([2])
  })

  describe('scrollSelector', () => {
    function makeItems(container: HTMLElement, className: string, count: number) {
      const spies: ReturnType<typeof vi.fn>[] = []
      for (let i = 0; i < count; i++) {
        const el = document.createElement('div')
        el.className = `${className} other`
        const spy = vi.fn()
        el.scrollIntoView = spy
        spies.push(spy)
        container.appendChild(el)
      }
      return spies
    }

    it('scrolls the highlighted item into view via nearest/auto', () => {
      const container = document.createElement('div')
      const spies = makeItems(container, 'it', 3)
      const nav = useListNav({
        getCount: () => 3,
        onConfirm: () => {},
        scrollSelector: '.it',
        scrollContainer: () => container,
      })
      nav.down()
      expect(spies[0]).toHaveBeenCalledWith({ behavior: 'auto', block: 'nearest' })
      nav.down()
      expect(spies[1]).toHaveBeenCalledTimes(1)
      nav.up()
      expect(spies[0]).toHaveBeenCalledTimes(2)
    })

    it('waits a tick when scrollNextTick is set', async () => {
      const container = document.createElement('div')
      const spies = makeItems(container, 'it', 2)
      const nav = useListNav({
        getCount: () => 2,
        onConfirm: () => {},
        scrollSelector: '.it',
        scrollContainer: () => container,
        scrollNextTick: true,
      })
      nav.down()
      expect(spies[0]).not.toHaveBeenCalled()
      await nextTick()
      expect(spies[0]).toHaveBeenCalledWith({ behavior: 'auto', block: 'nearest' })
    })

    it('does nothing when the container is missing', () => {
      const nav = useListNav({
        getCount: () => 2,
        onConfirm: () => {},
        scrollSelector: '.it',
        scrollContainer: () => null,
      })
      expect(() => nav.down()).not.toThrow()
    })
  })
})
