import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import PanelTabBar from '@/components/common/PanelTabBar.vue'

const TABS = [
  { key: 'a', label: '甲', attrs: { 'data-role': 'tab-a' } },
  { key: 'b', label: '乙', count: 2 },
  { key: 'c', label: '丙', count: 0 },
]

function mountBar(props: Record<string, unknown> = {}) {
  return mount(PanelTabBar, {
    props: { modelValue: 'a', tabs: TABS, ...props },
  })
}

describe('PanelTabBar', () => {
  it('renders one tab per item, marks the selected one active and exposes tabs for a11y', () => {
    const w = mountBar()
    const tabs = w.findAll('.panel-tab')
    expect(tabs.map(t => t.text())).toEqual(['甲', '乙2', '丙0'])
    expect(tabs[0].classes()).toContain('active')
    expect(tabs[0].attributes('aria-selected')).toBe('true')
    expect(tabs[1].attributes('aria-selected')).toBe('false')
    expect(tabs[0].attributes('role')).toBe('tab')
    expect(w.find('[role="tablist"]').exists()).toBe(true)
  })

  it('uses the shared count-badge and shows 0 as a real count', () => {
    const w = mountBar()
    const badges = w.findAll('.panel-tab-count')
    expect(badges).toHaveLength(2)
    expect(badges[0].classes()).toContain('count-badge')
    expect(badges[1].text()).toBe('0')
  })

  it('forwards static attributes onto the tab button (data-action, data-role)', () => {
    const w = mountBar()
    expect(w.find('.panel-tab').attributes('data-role')).toBe('tab-a')
    expect(w.find('.panel-tab').attributes('data-tab')).toBe('a')
  })

  it('emits update:modelValue and select on a click of a different tab', async () => {
    const w = mountBar()
    await w.findAll('.panel-tab')[1].trigger('click')
    expect(w.emitted('update:modelValue')?.[0]).toEqual(['b'])
    expect(w.emitted('select')?.[0]).toEqual(['b'])
  })

  it('does not emit when the already-active tab is clicked', async () => {
    const w = mountBar()
    await w.findAll('.panel-tab')[0].trigger('click')
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('renders the optional icon and tab-extra slots', () => {
    const w = mount(PanelTabBar, {
      props: { modelValue: 'a', tabs: [{ key: 'a', label: '甲', icon: { template: '<i class="glyph" />' } }] },
      slots: { 'tab-extra': '<span class="extra" />' },
    })
    expect(w.find('.glyph').exists()).toBe(true)
    expect(w.find('.extra').exists()).toBe(true)
  })

  it('adds the overflow class only when the strip really overflows', async () => {
    const callbacks: (() => void)[] = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(cb: () => void) { callbacks.push(cb) }
        observe() {}
        disconnect() {}
      },
    )
    const w = mountBar()
    await nextTick()
    const strip = w.find('.panel-tab-list')
    expect(strip.classes()).not.toContain('is-overflowing')

    Object.defineProperty(strip.element, 'scrollWidth', { value: 400, configurable: true })
    Object.defineProperty(strip.element, 'clientWidth', { value: 200, configurable: true })
    callbacks.forEach(cb => cb())
    await nextTick()
    expect(w.find('.panel-tab-list').classes()).toContain('is-overflowing')
    vi.unstubAllGlobals()
  })
})
