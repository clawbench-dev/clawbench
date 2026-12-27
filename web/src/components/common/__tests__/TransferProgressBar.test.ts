import { describe, expect, it, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { readFileSync } from 'fs'
import { resolve } from 'path'
import TransferProgressBar from '../TransferProgressBar.vue'

/**
 * The shared visual for uploads and downloads. Both adapters feed it, so these
 * tests pin the contract they rely on: a label, an optional detail, a value, a
 * bar width and a cancel button.
 */
function mountBar(props: Record<string, unknown> = {}) {
  return mount(TransferProgressBar, {
    props: {
      visible: true,
      label: 'report.pdf',
      value: '25%',
      percent: 25,
      cancelTitle: 'Cancel',
      ...props,
    },
  })
}

describe('TransferProgressBar', () => {
  it('renders nothing when not visible', () => {
    expect(mountBar({ visible: false }).find('.transfer-progress').exists()).toBe(false)
  })

  it('renders label, value and bar width', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.transfer-progress-label').text()).toBe('report.pdf')
    expect(wrapper.find('.transfer-progress-value').text()).toBe('25%')
    expect(wrapper.find('.transfer-progress-fill').attributes('style')).toContain('width: 25%')
  })

  it('omits the detail slot when not provided', () => {
    expect(mountBar().find('.transfer-progress-detail').exists()).toBe(false)
  })

  it('stays in flow by default (upload bars push their panel content down)', () => {
    expect(mountBar().find('.transfer-progress').classes())
      .not.toContain('transfer-progress--floating')
  })

  it('floats when the floating prop is set', () => {
    // A download bar must not disturb the layout it appears over.
    const wrapper = mountBar({ floating: true })
    expect(wrapper.find('.transfer-progress').classes()).toContain('transfer-progress--floating')
  })

  it('renders the detail slot when provided', () => {
    const wrapper = mountBar({ detail: '2/4' })
    expect(wrapper.find('.transfer-progress-detail').text()).toBe('2/4')
  })

  it('animates indeterminately with no fixed width', () => {
    const wrapper = mountBar({ percent: 0, indeterminate: true })
    const fill = wrapper.find('.transfer-progress-fill')
    expect(fill.classes()).toContain('transfer-progress-fill--indeterminate')
    expect(fill.attributes('style') ?? '').not.toContain('width')
  })

  it('exposes the value tooltip', () => {
    const wrapper = mountBar({ valueTitle: '512 B / 2.0 KB' })
    expect(wrapper.find('.transfer-progress-value').attributes('title')).toBe('512 B / 2.0 KB')
  })

  it('uses the provided cancel title and emits cancel on click', async () => {
    const wrapper = mountBar({ cancelTitle: '取消' })
    const btn = wrapper.find('.transfer-progress-cancel')
    expect(btn.attributes('title')).toBe('取消')

    await btn.trigger('click')
    expect(wrapper.emitted('cancel')).toHaveLength(1)
  })
})

/**
 * Dragging a floating bar. jsdom has no layout, so offsetWidth/offsetHeight
 * are 0 and getBoundingClientRect returns zeros — the assertions therefore
 * pin the visible parts (style left/top, dragging class, persistence) rather
 * than pixel-perfect clamping geometry, which the pure clampPos covers via the
 * viewport-sized numbers set below.
 */
describe('TransferProgressBar dragging (floating only)', () => {
  beforeEach(() => localStorage.clear())

  // jsdom has no PointerEvent and its MouseEvent getters are read-only, so the
  // tests dispatch real events on the element instead of `trigger(props)`.
  function fire(wrapper: ReturnType<typeof mountBar>, type: string, x: number, y: number) {
    wrapper.find('.transfer-progress').element.dispatchEvent(
      new MouseEvent(type, { bubbles: true, clientX: x, clientY: y }),
    )
    return nextTick()
  }

  it('marks the bar as dragging from pointerdown to pointerup', async () => {
    const wrapper = mountBar({ floating: true })
    await fire(wrapper, 'pointerdown', 100, 100)
    expect(wrapper.find('.transfer-progress').classes()).toContain('transfer-progress--dragging')
    await fire(wrapper, 'pointerup', 120, 130)
    expect(wrapper.find('.transfer-progress').classes()).not.toContain('transfer-progress--dragging')
  })

  it('moves the bar with the pointer and remembers the position', async () => {
    const wrapper = mountBar({ floating: true })
    await fire(wrapper, 'pointerdown', 100, 100)
    await fire(wrapper, 'pointermove', 140, 160)
    const style = wrapper.find('.transfer-progress').attributes('style') ?? ''
    expect(style).toContain('left: 40px')
    expect(style).toContain('top: 60px')
    expect(style).toContain('transform: none')
    await fire(wrapper, 'pointerup', 140, 160)
    expect(JSON.parse(localStorage.getItem('clawbench-panel.download-bar-pos') ?? 'null')).toEqual({ x: 40, y: 60 })
  })

  it('restores a remembered position when it appears again', async () => {
    localStorage.setItem('clawbench-panel.download-bar-pos', JSON.stringify({ x: 30, y: 40 }))
    const wrapper = mountBar({ floating: true })
    await nextTick()
    const style = wrapper.find('.transfer-progress').attributes('style') ?? ''
    expect(style).toContain('left: 30px')
    expect(style).toContain('top: 40px')
  })

  it('clamps a position that no longer fits the viewport', async () => {
    localStorage.setItem('clawbench-panel.download-bar-pos', JSON.stringify({ x: 4000, y: 3000 }))
    const wrapper = mountBar({ floating: true })
    await nextTick()
    const style = wrapper.find('.transfer-progress').attributes('style') ?? ''
    expect(style).toMatch(/left: \d+px/)
    expect(Number(style.match(/left: (\d+)px/)![1])).toBeLessThanOrEqual(window.innerWidth)
    expect(Number(style.match(/top: (\d+)px/)![1])).toBeLessThanOrEqual(window.innerHeight)
  })

  it('does not start a drag when the press lands on the cancel button', async () => {
    const wrapper = mountBar({ floating: true })
    wrapper.find('.transfer-progress-cancel').element.dispatchEvent(
      new MouseEvent('pointerdown', { bubbles: true, clientX: 100, clientY: 100 }),
    )
    await nextTick()
    expect(wrapper.find('.transfer-progress').classes()).not.toContain('transfer-progress--dragging')
  })

  it('never drifts an inline (non-floating) bar', async () => {
    const wrapper = mountBar()
    await fire(wrapper, 'pointerdown', 100, 100)
    expect(wrapper.find('.transfer-progress').classes()).not.toContain('transfer-progress--dragging')
    expect(wrapper.find('.transfer-progress').attributes('style')).toBeUndefined()
  })
})
/**
 * Source-contract checks for the floating placement. jsdom does not compute
 * `position: fixed`, so these assert the CSS itself rather than a rendered
 * geometry that would silently pass either way.
 */
describe('TransferProgressBar floating placement (source contract)', () => {
  const source = readFileSync(
    resolve(__dirname, '../TransferProgressBar.vue'),
    'utf8',
  )
  const rule = source.match(/\.transfer-progress--floating\s*\{[\s\S]*?\}/)

  it('defines the floating rule', () => {
    expect(rule).toBeTruthy()
  })

  it('takes the bar out of flow so it cannot disturb the layout', () => {
    expect(rule![0]).toContain('position: fixed')
  })

  it('centers it horizontally without needing the container width', () => {
    expect(rule![0]).toContain('left: 50%')
    expect(rule![0]).toContain('transform: translateX(-50%)')
  })

  it('caps the width so it does not stretch edge to edge on desktop', () => {
    expect(rule![0]).toContain('max-width: calc(520 * var(--dp))')
  })

  it('keeps a gutter on narrow viewports where the cap does not apply', () => {
    expect(rule![0]).toContain('width: calc(100% - 2 * var(--space-4, 12px))')
  })

  it('sits at the very top of the screen, clearing only the notch, not the header', () => {
    // The user asked for the bar to float ON the app header (the real top of
    // the screen). The share SPA's 44px topbar is not --header-height, so it
    // still overrides via --transfer-progress-top.
    expect(rule![0]).toContain('--transfer-progress-top')
    expect(rule![0]).toContain('var(--header-safe-area-top')
    expect(rule![0]).not.toContain('var(--header-height')
  })

  it('stacks above the header rather than behind it', () => {
    // The bar floats ON the header (top ≈ safe-area inset) and the header is
    // later in the DOM, so an equal z-index lets the header paint over the bar
    // and swallow every drag. It must be one step above --z-header.
    expect(rule![0]).toContain('z-index: calc(var(--z-header')
    expect(rule![0]).toContain('+ 1)')
  })
})
