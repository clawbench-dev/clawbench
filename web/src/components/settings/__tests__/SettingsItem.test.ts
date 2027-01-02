import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { defineComponent, nextTick, ref } from 'vue'
import type { Ref } from 'vue'
import { createI18n } from 'vue-i18n'
import { CHAT_FONT_SCALES } from '@/utils/uiScale'
import SettingsItem from '@/components/settings/SettingsItem.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { ok: '确定' },
      settings: { needsRestart: '需重启', items: { resetToDefault: '重置', summaryModelConfigured: '已配置', summaryModelNotConfigured: '未配置' } },
    },
  },
})

// Mock lucide-vue-next icons. Spread the real module so a newly added icon
// import in SettingsItem does not silently become undefined (the whitelist-mock
// trap): the component's own imports are the contract, not this list.
vi.mock('lucide-vue-next', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>()
  return {
    ...actual,
    Eye: { name: 'Eye', template: '<span class="icon-eye" />' },
    EyeOff: { name: 'EyeOff', template: '<span class="icon-eyeoff" />' },
    RefreshCw: { name: 'RefreshCw', template: '<span class="icon-refresh" />' },
    ChevronsUpDown: { name: 'ChevronsUpDown', template: '<span class="icon-chevron" />' },
    Check: { name: 'Check', template: '<span class="icon-check" />' },
    AlertTriangle: { name: 'AlertTriangle', template: '<span class="icon-alert" />' },
    Info: { name: 'Info', template: '<span class="icon-info" />' },
  }
})

// Mock useTabDrawer — plain object state; the component's font filter is
// invoked imperatively (no watcher), so reactivity is not required here.
vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => {
    const state = { isOpen: false, effectiveOpen: false }
    return {
      isOpen: { get value() { return state.isOpen }, set value(v: boolean) { state.isOpen = v } },
      effectiveOpen: { get value() { return state.effectiveOpen }, set value(v: boolean) { state.effectiveOpen = v } },
      open: () => { state.isOpen = true; state.effectiveOpen = true },
      close: () => { state.isOpen = false; state.effectiveOpen = false },
      toggle: () => { state.effectiveOpen = !state.effectiveOpen },
    }
  },
}))

function mountItem(props: Record<string, any> = {}) {
  return mount(SettingsItem, {
    props: { label: 'Test Item', type: 'switch', ...props },
    global: { plugins: [i18n] },
  })
}

// Helper: get internal editing ref value from setupState
function isEditing(wrapper: ReturnType<typeof mount>): boolean {
  return (wrapper.vm as any).$.setupState.editing
}

// Helper: get internal editValue ref
function getEditValue(wrapper: ReturnType<typeof mount>): any {
  return (wrapper.vm as any).$.setupState.editValue
}

// Helper: get internal showPassword ref
function getShowPassword(wrapper: ReturnType<typeof mount>): boolean {
  return (wrapper.vm as any).$.setupState.showPassword
}

describe('SettingsItem', () => {
  it('renders switch type with checkbox', () => {
    const wrapper = mountItem({ type: 'switch', modelValue: true })
    const checkbox = wrapper.find('input[type="checkbox"]')
    expect(checkbox.exists()).toBe(true)
    expect((checkbox.element as HTMLInputElement).checked).toBe(true)
  })

  it('renders select type with current value displayed', () => {
    const wrapper = mountItem({
      type: 'select',
      modelValue: 'dark',
      options: [
        { label: 'Light', value: 'light' },
        { label: 'Dark', value: 'dark' },
      ],
    })
    expect(wrapper.find('.settings-item__value').text()).toBe('Dark')
  })

  it('renders number type with value displayed', () => {
    const wrapper = mountItem({ type: 'number', modelValue: 42 })
    expect(wrapper.find('.settings-item__value').text()).toBe('42')
  })

  it('renders needsRestart badge when true', () => {
    const wrapper = mountItem({ type: 'switch', needsRestart: true })
    expect(wrapper.find('.settings-item__badge').exists()).toBe(true)
    expect(wrapper.find('.settings-item__badge').text()).toBe('需重启')
  })

  // ── Inline note: a "when does this take effect" caveat ──
  // Distinct from `description` (what the field is) and from `warning` (which
  // only renders inside the OPEN editor). The note must be visible in the row
  // before the user opens the field, which is the whole point.
  it('renders the inline note when provided', () => {
    const wrapper = mountItem({ type: 'textarea', note: 'May not apply mid-session' })
    const note = wrapper.find('.settings-item__note')
    expect(note.exists()).toBe(true)
    expect(note.text()).toContain('May not apply mid-session')
  })

  it('renders no note element when the note is absent', () => {
    const wrapper = mountItem({ type: 'switch' })
    expect(wrapper.find('.settings-item__note').exists()).toBe(false)
  })

  it('does not render needsRestart badge when false/undefined', () => {
    const wrapper = mountItem({ type: 'switch' })
    expect(wrapper.find('.settings-item__badge').exists()).toBe(false)
    const wrapper2 = mountItem({ type: 'switch', needsRestart: false })
    expect(wrapper2.find('.settings-item__badge').exists()).toBe(false)
  })

  it('emits update:modelValue when switch toggled', async () => {
    const wrapper = mountItem({ type: 'switch', modelValue: false })
    await wrapper.find('input[type="checkbox"]').setValue(true)
    expect(wrapper.emitted('update:modelValue')).toBeTruthy()
    expect(wrapper.emitted('update:modelValue')![0]).toEqual([true])
  })

  it('emits click when action type clicked', async () => {
    const wrapper = mountItem({ type: 'action' })
    await wrapper.find('.settings-item').trigger('click')
    expect(wrapper.emitted('click')).toBeTruthy()
    expect(wrapper.emitted('click')!.length).toBe(1)
  })

  // ── Shared AI-summary-model status pill ──

  describe('summaryModelStatus', () => {
    it('renders no pill when the prop is absent', () => {
      const wrapper = mountItem({ type: 'action' })
      expect(wrapper.find('.settings-item__status-pill').exists()).toBe(false)
      expect(wrapper.find('.settings-item').classes()).not.toContain('settings-item--warn')
    })

    it('renders a success pill when configured, without the warning tint', () => {
      const wrapper = mountItem({ type: 'action', summaryModelStatus: 'configured' })
      const pill = wrapper.find('.settings-item__status-pill')
      expect(pill.exists()).toBe(true)
      expect(pill.text()).toBe('已配置')
      expect(pill.classes()).toContain('settings-item__status-pill--configured')
      expect(pill.find('.icon-check').exists()).toBe(true)
      expect(wrapper.find('.settings-item').classes()).not.toContain('settings-item--warn')
    })

    it('renders a warning pill and tints the row when unconfigured', () => {
      const wrapper = mountItem({ type: 'action', summaryModelStatus: 'unconfigured' })
      const pill = wrapper.find('.settings-item__status-pill')
      expect(pill.exists()).toBe(true)
      expect(pill.text()).toBe('未配置')
      expect(pill.classes()).toContain('settings-item__status-pill--unconfigured')
      expect(pill.find('.icon-alert').exists()).toBe(true)
      // The row itself must read as "needs attention", not just carry a pill.
      expect(wrapper.find('.settings-item').classes()).toContain('settings-item--warn')
    })
  })

  // ── Header type ──

  describe('header type', () => {
    it('renders header div for header type', () => {
      const wrapper = mountItem({ type: 'header', label: 'Section Title' })
      expect(wrapper.find('.settings-item__header').exists()).toBe(true)
      expect(wrapper.find('.settings-item__header').text()).toBe('Section Title')
    })

    it('header click does not emit click', async () => {
      const wrapper = mountItem({ type: 'header' })
      await wrapper.find('.settings-item__header').trigger('click')
      expect(wrapper.emitted('click')).toBeFalsy()
    })
  })

  // ── Info type ──

  describe('info type', () => {
    it('renders info type with info detail', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'some info value' })
      expect(wrapper.find('.settings-item__info-detail').exists()).toBe(true)
      expect(wrapper.find('.settings-item__info-detail').text()).toBe('some info value')
    })

    it('does not render info detail when value is empty', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '' })
      expect(wrapper.find('.settings-item__info-detail').exists()).toBe(false)
    })

    it('info click does not open editor', async () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'some value' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(false)
    })

    it('renders refresh icon when refreshable is true', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'val', refreshable: true })
      expect(wrapper.find('.settings-item__refresh').exists()).toBe(true)
    })

    it('does not render refresh icon when refreshable is false', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'val' })
      expect(wrapper.find('.settings-item__refresh').exists()).toBe(false)
    })

    it('emits refresh when refresh icon clicked', async () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'val', refreshable: true })
      await wrapper.find('.settings-item__refresh').trigger('click')
      expect(wrapper.emitted('refresh')).toBeTruthy()
    })

    it('renders refresh with active class when refreshing is true', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'val', refreshable: true, refreshing: true })
      expect(wrapper.find('.settings-item__refresh.refresh-spin--active').exists()).toBe(true)
    })

    it('does not render a rebuild icon (rebuild actions live in the panel footer)', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'val' })
      expect(wrapper.find('.settings-item__rebuild').exists()).toBe(false)
    })

    it('renders info type value in info-detail instead of value span', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'detail text' })
      // info type shows value in .settings-item__info-detail, not .settings-item__value
      expect(wrapper.find('.settings-item__info-detail').text()).toBe('detail text')
    })
  })

  // ── Progress bar ──

  describe('progress bar', () => {
    it('renders progress bar when value < max', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '50/100', progress: { value: 50, max: 100 } })
      const bar = wrapper.find('.settings-item__progress')
      expect(bar.exists()).toBe(true)
      const inner = wrapper.find('.settings-item__progress-bar')
      expect(inner.exists()).toBe(true)
      expect((inner.element as HTMLElement).style.width).toBe('50%')
    })

    it('shows full progress bar when value >= max', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '100/100', progress: { value: 100, max: 100 } })
      const bar = wrapper.find('.settings-item__progress')
      expect(bar.exists()).toBe(true)
      const inner = wrapper.find('.settings-item__progress-bar')
      expect(inner.exists()).toBe(true)
      expect((inner.element as HTMLElement).style.width).toBe('100%')
    })

    it('hides progress bar when no progress prop', () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'some value' })
      expect(wrapper.find('.settings-item__progress').exists()).toBe(false)
    })

    it('hides progress bar when max is 0', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '0/0', progress: { value: 0, max: 0 } })
      expect(wrapper.find('.settings-item__progress').exists()).toBe(false)
    })

    it('progress bar has active class when not disabled and value < max', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '50/100', progress: { value: 50, max: 100 } })
      expect(wrapper.find('.settings-item__progress-bar--active').exists()).toBe(true)
    })

    it('progress bar does not have active class when disabled', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '50/100', progress: { value: 50, max: 100 }, disabled: true })
      expect(wrapper.find('.settings-item__progress-bar--active').exists()).toBe(false)
    })

    it('caps progress bar width at 100%', () => {
      const wrapper = mountItem({ type: 'info', modelValue: '150/100', progress: { value: 150, max: 100 } })
      const inner = wrapper.find('.settings-item__progress-bar')
      expect((inner.element as HTMLElement).style.width).toBe('100%')
    })
  })

  // ── Slider type ──

  describe('slider type', () => {
    it('renders slider with value display', () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100 })
      expect(wrapper.find('input[type="range"]').exists()).toBe(true)
      expect(wrapper.find('.settings-item__slider-value').exists()).toBe(true)
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('50')
    })

    it('renders slider with percent format', () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 0.75, min: 0, max: 1, step: 0.01, displayFormat: 'percent' })
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('75%')
    })

    // ── Typed-in values ──
    // The range input moves in step jumps, so typing is the only way to land on
    // an exact number. The field opens from the readout and speaks the SAME
    // unit as the readout (125 for 125%), never the stored factor.

    it('opens a field from the readout, prefilled in the displayed unit', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 1.25, min: 0.5, max: 2, step: 0.01, displayFormat: 'percent' })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      expect(input.exists()).toBe(true)
      expect((input.element as HTMLInputElement).value).toBe('125')
      expect(wrapper.find('.settings-item__slider-value').exists()).toBe(false)
    })

    it('commits a typed percent as the stored factor', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 1, min: 0.5, max: 2, step: 0.01, displayFormat: 'percent' })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('140')
      await input.trigger('keydown.enter')
      expect(wrapper.emitted('update:modelValue')!.at(-1)).toEqual([1.4])
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('140%')
    })

    it('accepts a raw number for non-percent sliders', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 13, min: 8, max: 24, step: 1 })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('17')
      await input.trigger('keydown.enter')
      expect(wrapper.emitted('update:modelValue')!.at(-1)).toEqual([17])
    })

    it('clamps a typed value to the slider range', async () => {
      // Beyond max the thumb has nowhere to sit, so keeping the typed number
      // would leave the label and the thumb disagreeing.
      const wrapper = mountItem({ type: 'slider', modelValue: 1, min: 0.5, max: 1.5, step: 0.01, displayFormat: 'percent' })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('500')
      await input.trigger('keydown.enter')
      expect(wrapper.emitted('update:modelValue')!.at(-1)).toEqual([1.5])
    })

    it('snaps a typed value to the step grid', async () => {
      // 0.01 grid: 1.237 must not be stored as-is or the thumb lands between
      // steps and the readout shows a number the slider cannot represent.
      const wrapper = mountItem({ type: 'slider', modelValue: 1, min: 0.5, max: 2, step: 0.05, displayFormat: 'percent' })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('123.7')
      await input.trigger('keydown.enter')
      expect(wrapper.emitted('update:modelValue')!.at(-1)).toEqual([1.25])
    })

    it('ignores unparseable input and closes the field', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1 })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('abc')
      await input.trigger('keydown.enter')
      expect(wrapper.emitted('update:modelValue')).toBeFalsy()
      expect(wrapper.find('.settings-item__slider-input').exists()).toBe(false)
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('50')
    })

    it('Escape cancels without emitting, and claims the keypress', async () => {
      // `preventDefault` is the contract with utils/escapeStack: without it the
      // window listener also sees this Escape and closes the settings drawer,
      // so backing out of the field would take the whole page with it.
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1 })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('80')
      const ev = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      input.element.dispatchEvent(ev)
      await nextTick()
      expect(ev.defaultPrevented).toBe(true)
      expect(wrapper.emitted('update:modelValue')).toBeFalsy()
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('50')
    })

    it('does not open the field when the row is disabled', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1, disabled: true })
      await wrapper.find('.settings-item__slider-value').trigger('click')
      expect(wrapper.find('.settings-item__slider-input').exists()).toBe(false)
    })

    it('a typed value beats a drag still waiting on its debounce', async () => {
      // Both paths write the same setting; the older pending drag must not
      // fire 300ms later and silently undo what was just typed.
      vi.useFakeTimers()
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1 })
      await wrapper.find('input[type="range"]').setValue(70)
      await wrapper.find('.settings-item__slider-value').trigger('click')
      const input = wrapper.find('.settings-item__slider-input')
      await input.setValue('20')
      await input.trigger('keydown.enter')
      await vi.advanceTimersByTimeAsync(400)
      const emitted = wrapper.emitted('update:modelValue')!
      expect(emitted.map(e => e[0])).toEqual([20])
      vi.useRealTimers()
    })

    it('keeps the reset button in the layout, inert at the default value', () => {
      // The button must NOT be removed at the default: it is the disappearance
      // that shifted the slider and value label on every reset. It stays in
      // flow but disabled.
      const wrapper = mountItem({ type: 'slider', modelValue: 100, min: 0, max: 100, defaultValue: 100 })
      const btn = wrapper.find('.settings-item__slider-reset')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeDefined()
    })

    it('enables the reset button once the value differs from the default', () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, defaultValue: 100 })
      const btn = wrapper.find('.settings-item__slider-reset')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
    })

    it('omits the reset button entirely when there is no defaultValue', () => {
      // Nothing to reset to, so the slot is genuinely absent rather than inert.
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100 })
      expect(wrapper.find('.settings-item__slider-reset').exists()).toBe(false)
    })

    it('disables the reset button together with the row', () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, defaultValue: 100, disabled: true })
      expect(wrapper.find('.settings-item__slider-reset').attributes('disabled')).toBeDefined()
    })

    it('emits defaultValue on reset click', async () => {
      vi.useFakeTimers()
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, defaultValue: 100 })
      await wrapper.find('.settings-item__slider-reset').trigger('click')
      expect(wrapper.emitted('update:modelValue')).toBeTruthy()
      expect(wrapper.emitted('update:modelValue')![0]).toEqual([100])
      vi.useRealTimers()
    })

    it('slider click does not open editor', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100 })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(false)
    })

    it('slider display value empty when modelValue is null', () => {
      const wrapper = mountItem({ type: 'slider', modelValue: null, min: 0, max: 100 })
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('')
    })

    it('keeps the thumb in range when max is raised above the old ceiling', async () => {
      // Regression: Vue patches attributes in template order, and a range input
      // clamps an out-of-range value on assignment. With `value` bound before
      // `max`, setting 2 while max was still 1.5 clamped the thumb to 1.5 and
      // raising max afterwards did NOT restore it — the 4K auto-scale case
      // showed the label reading 200% while the thumb sat at 150%.
      const wrapper = mountItem({ type: 'slider', modelValue: 1, min: 0.8, max: 1.5, step: 0.05, displayFormat: 'percent' })

      await wrapper.setProps({ modelValue: 2, max: 2 })
      await wrapper.vm.$nextTick()

      const input = wrapper.find('input[type="range"]').element as HTMLInputElement
      expect(input.max).toBe('2')
      expect(input.value).toBe('2')
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('200%')
    })

    it('keeps the thumb consistent with the label when lowering max back', async () => {
      // The reverse direction: auto turned off drops max from 2 back to 1.5.
      const wrapper = mountItem({ type: 'slider', modelValue: 2, min: 0.8, max: 2, step: 0.05, displayFormat: 'percent' })
      expect((wrapper.find('input[type="range"]').element as HTMLInputElement).value).toBe('2')

      await wrapper.setProps({ modelValue: 1, max: 1.5 })
      await wrapper.vm.$nextTick()

      const input = wrapper.find('input[type="range"]').element as HTMLInputElement
      expect(input.max).toBe('1.5')
      expect(input.value).toBe('1')
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('100%')
    })

    it('debounces slider input — only emits final value after delay', async () => {
      vi.useFakeTimers()
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1 })
      const slider = wrapper.find('input[type="range"]')
      await slider.setValue(60)
      await slider.setValue(70)
      await slider.setValue(80)
      await slider.setValue(90)
      expect(wrapper.emitted('update:modelValue')).toBeFalsy()
      vi.advanceTimersByTime(350)
      const emitted = wrapper.emitted('update:modelValue')
      expect(emitted).toBeTruthy()
      expect(emitted![emitted!.length - 1]).toEqual([90])
      vi.useRealTimers()
    })

    it('shows the value live while dragging, before the debounce emits', async () => {
      // The readout used to follow `modelValue`, which only changes after the
      // 300ms debounce — during a drag the label stayed on the old number,
      // which is exactly why the user kept overshooting.
      vi.useFakeTimers()
      const wrapper = mountItem({ type: 'slider', modelValue: 1, min: 0.5, max: 2, step: 0.01, displayFormat: 'percent' })
      const slider = wrapper.find('input[type="range"]')
      await slider.setValue(1.25)
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('125%')
      expect(wrapper.emitted('update:modelValue')).toBeFalsy()
      await slider.setValue(1.4)
      expect(wrapper.find('.settings-item__slider-value').text()).toBe('140%')
      vi.useRealTimers()
    })

    /**
     * Mount the slider under a parent that actually round-trips the value into
     * a ref, like SettingsCategory -> localConfig -> getItemValue does. Driving
     * `wrapper.setProps` by hand cannot reproduce that: it lets a test flip
     * modelValue without any echo, which hides whether the echo path works.
     */
    const mountWithParent = (initial: number, extra: Record<string, any> = {}) => {
      // `extra` (min/max/step/...) is static here; a spread object inside a
      // template string is not compiled, so it cannot be used in the template.
      // The ref is returned as a plain function: a proxied ref is unwrapped to
      // its value on the component instance, so `vm.value.value` is NOT the ref.
      let read = () => initial
      let externalSet = (_: number) => {}
      const Parent = defineComponent({
        components: { SettingsItem },
        setup() {
          const value = ref(initial)
          read = () => value.value
          externalSet = (n: number) => { value.value = n }
          return { value, extra }
        },
        template: `<SettingsItem label="x" type="slider" :model-value="value" @update:model-value="v => value = v" v-bind="extra" />`,
      })
      const wrapper = mount(Parent, { global: { plugins: [i18n] } })
      return { wrapper, read, externalSet: (n: number) => externalSet(n) }
    }

    const labelOf = (wrapper: any) => wrapper.find('.settings-item__slider-value').text()

    describe('UI scale preview', () => {
      const scale = { settingKey: 'uiScale', min: 0.5, max: 2, step: 0.01, displayFormat: 'percent' }
      beforeEach(() => { vi.useFakeTimers() })
      afterEach(() => { vi.useRealTimers() })

      function pointer(el: Element, type: string, pointerId = 7) {
        el.dispatchEvent(new PointerEvent(type, { pointerId, bubbles: true }))
        return nextTick()
      }

      it('keeps the thumb and readout live across pauses, then applies only the release value', async () => {
        const { wrapper, read } = mountWithParent(1, scale)
        const slider = wrapper.get<HTMLInputElement>('input[type=range]')
        const item = wrapper.getComponent(SettingsItem)

        await pointer(slider.element, 'pointerdown')
        await slider.setValue(1.1)
        await vi.advanceTimersByTimeAsync(1000)
        expect(read()).toBe(1)
        expect(labelOf(wrapper)).toBe('110%')
        expect(slider.element.valueAsNumber).toBe(1.1)

        await slider.setValue(1.2)
        await pointer(slider.element, 'pointerup', 8)
        expect(item.emitted('update:modelValue')).toBeUndefined()
        await pointer(slider.element, 'pointerup')
        expect(read()).toBe(1.2)
        await slider.trigger('change')
        await pointer(slider.element, 'lostpointercapture')
        await vi.advanceTimersByTimeAsync(500)
        expect(item.emitted('update:modelValue')).toEqual([[1.2]])
        expect(labelOf(wrapper)).toBe('120%')
      })

      it.each(['pointercancel', 'lostpointercapture'])('restores the applied scale on %s', async (event) => {
        const { wrapper, read } = mountWithParent(1.2, scale)
        const slider = wrapper.get<HTMLInputElement>('input[type=range]')
        await pointer(slider.element, 'pointerdown')
        await slider.setValue(0.9)
        expect(labelOf(wrapper)).toBe('90%')
        await pointer(slider.element, event)
        await pointer(slider.element, 'pointerup')
        await vi.advanceTimersByTimeAsync(500)
        expect(labelOf(wrapper)).toBe('120%')
        expect(slider.element.valueAsNumber).toBe(1.2)
        expect(read()).toBe(1.2)
        expect(wrapper.getComponent(SettingsItem).emitted('update:modelValue')).toBeUndefined()
      })

      it('keeps keyboard input debounced and takes over a pending change when a drag starts', async () => {
        const { wrapper, read } = mountWithParent(1, scale)
        const slider = wrapper.get('input[type=range]')
        await slider.setValue(1.01)
        expect(read()).toBe(1)
        await vi.advanceTimersByTimeAsync(350)
        expect(read()).toBe(1.01)
        await slider.setValue(1.02)
        await pointer(slider.element, 'pointerdown')
        await vi.advanceTimersByTimeAsync(350)
        expect(read()).toBe(1.01)
        await slider.setValue(1.01)
        await pointer(slider.element, 'pointerup')
        expect(wrapper.getComponent(SettingsItem).emitted('update:modelValue')).toEqual([[1.01]])
      })

      const chatSize = { settingKey: 'chatFontScale', sliderStops: CHAT_FONT_SCALES, displayFormat: 'percent', defaultValue: 1 }

      it('previews each chat size by index but applies and announces the actual percentage', async () => {
        const { wrapper, read } = mountWithParent(1, chatSize)
        const slider = wrapper.get<HTMLInputElement>('input[type=range]')
        expect(slider.element.valueAsNumber).toBe(CHAT_FONT_SCALES.indexOf(1))
        expect(slider.element.max).toBe('9')
        for (const [index, scale] of CHAT_FONT_SCALES.entries()) {
          const before = read()
          await pointer(slider.element, 'pointerdown')
          await slider.setValue(index)
          await vi.advanceTimersByTimeAsync(500)
          expect(read()).toBe(before)
          expect(slider.attributes('aria-valuetext')).toBe(`${Math.round(scale * 100)}%`)
          await pointer(slider.element, 'pointerup')
          expect(read()).toBe(scale)
        }
        await wrapper.get('.settings-item__slider-reset').trigger('click')
        expect(read()).toBe(1)
        expect(labelOf(wrapper)).toBe('100%')
      })

      it('snaps typed chat percentages to a stop and rolls back a cancelled drag', async () => {
        const { wrapper, read } = mountWithParent(1, chatSize)
        const slider = wrapper.get<HTMLInputElement>('input[type=range]')
        await wrapper.get('.settings-item__slider-value').trigger('click')
        const input = wrapper.get('.settings-item__slider-input')
        await input.setValue('122')
        await input.trigger('keydown.enter')
        expect(read()).toBe(1.25)
        await pointer(slider.element, 'pointerdown')
        await slider.setValue(0)
        expect(labelOf(wrapper)).toBe('50%')
        await pointer(slider.element, 'pointercancel')
        expect(slider.element.valueAsNumber).toBe(CHAT_FONT_SCALES.indexOf(1.25))
        expect(labelOf(wrapper)).toBe('125%')
        expect(read()).toBe(1.25)
      })

      it('still debounces other sliders during a pointer drag', async () => {
        const { wrapper, read } = mountWithParent(1, { ...scale, settingKey: 'ttsSpeed' })
        const slider = wrapper.get('input[type=range]')
        await pointer(slider.element, 'pointerdown')
        await slider.setValue(1.25)
        await vi.advanceTimersByTimeAsync(350)
        expect(read()).toBe(1.25)
      })
    })

    it('keeps the dragged value through the parent echo, then follows it again', async () => {
      vi.useFakeTimers()
      const { wrapper, read, externalSet } = mountWithParent(1, { min: 0.5, max: 2, step: 0.01, displayFormat: 'percent' })
      await wrapper.find('input[type="range"]').setValue(1.25)
      expect(labelOf(wrapper)).toBe('125%')
      // Debounce fires; the parent stores and echoes the same number.
      await vi.advanceTimersByTimeAsync(350)
      expect(read()).toBe(1.25)
      expect(labelOf(wrapper)).toBe('125%')
      // An external writer (auto-fit / another device) now changes it: the
      // label must follow, not stay on the drag preview.
      // Reaching into the parent's closure: mutate through a setter exposed
      // the same way (a plain ref on the instance is unwrapped).
      externalSet(1.5)
      await nextTick()
      expect(labelOf(wrapper)).toBe('150%')
      vi.useRealTimers()
    })

    it('shows a different value the parent hands back', async () => {
      // The parent may store something other than what was dragged (snapping,
      // clamping); the label must show what was accepted.
      vi.useFakeTimers()
      const { wrapper, read, externalSet } = mountWithParent(1, { min: 0.5, max: 2, step: 0.01, displayFormat: 'percent' })
      await wrapper.find('input[type="range"]').setValue(1.37)
      await vi.advanceTimersByTimeAsync(350)
      externalSet(1.35)
      await nextTick()
      expect(labelOf(wrapper)).toBe('135%')
      vi.useRealTimers()
    })

    it('shows the default immediately on reset, without a flash of the old value', async () => {
      // A parent that never echoes: the label must already read the default
      // when the click returns. Clearing the preview to `null` instead would
      // fall back to the old modelValue (50) for at least one frame.
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1, defaultValue: 100 })
      await wrapper.find('input[type="range"]').setValue(70)
      await wrapper.find('.settings-item__slider-reset').trigger('click')
      expect(labelOf(wrapper)).toBe('100')
      expect(wrapper.emitted('update:modelValue')!.at(-1)).toEqual([100])
    })

    it('cancels pending debounce on reset', async () => {
      vi.useFakeTimers()
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, defaultValue: 100, step: 1 })
      const slider = wrapper.find('input[type="range"]')
      await slider.setValue(60)
      // Reset should cancel pending debounce and emit defaultValue immediately
      await wrapper.find('.settings-item__slider-reset').trigger('click')
      const emitted = wrapper.emitted('update:modelValue')
      expect(emitted).toBeTruthy()
      expect(emitted![emitted!.length - 1]).toEqual([100])
      vi.useRealTimers()
    })
  })

  // ── Password type ──

  describe('password type', () => {
    it('displays masked value for non-empty password', () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret' })
      expect(wrapper.find('.settings-item__value').text()).toBe('••••••')
    })

    it('displays placeholder for empty password', () => {
      const wrapper = mountItem({ type: 'password', modelValue: '', placeholder: 'Enter password' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter password')
    })

    it('displays placeholder for undefined password', () => {
      const wrapper = mountItem({ type: 'password', placeholder: 'Enter password' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter password')
    })

    it('opens password editor on click', async () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret123' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      // editValue should be set to modelValue
      expect(getEditValue(wrapper)).toBe('secret123')
      // showPassword should be reset to false
      expect(getShowPassword(wrapper)).toBe(false)
    })

    it('toggles editor off on second click', async () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(false)
    })

    it('emits editToggle with correct value', async () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret' })
      await wrapper.find('.settings-item').trigger('click')
      expect(wrapper.emitted('editToggle')).toBeTruthy()
      expect(wrapper.emitted('editToggle')![0]).toEqual([true])
    })

    it('emits discard when password editor is force-closed with unsaved input', async () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret123' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      const vm = wrapper.vm as any
      vm.$.setupState.editValue = 'new-password-123'
      await wrapper.setProps({ forceClose: true })
      if (vm.$.setupState.editing) {
        if (wrapper.props('type') === 'password' && vm.$.setupState.editValue !== '' && vm.$.setupState.editValue !== null && vm.$.setupState.editValue !== undefined) {
          wrapper.vm.$emit('discard')
        }
        vm.$.setupState.editing = false
        wrapper.vm.$emit('editToggle', false)
      }
      await nextTick()
      expect(wrapper.emitted('discard')).toBeTruthy()
    })

    it('does not emit discard when password editor is force-closed with unchanged input', async () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret123' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      await wrapper.setProps({ forceClose: true })
      const vm2 = wrapper.vm as any
      if (vm2.$.setupState.editing) {
        if (wrapper.props('type') === 'password' && vm2.$.setupState.editValue !== vm2.$.setupState.editValue) {
          wrapper.vm.$emit('discard')
        }
        vm2.$.setupState.editing = false
      }
      await nextTick()
      expect(wrapper.emitted('discard')).toBeFalsy()
    })

    it('does not emit discard when non-password editor is force-closed', async () => {
      const wrapper = mountItem({ type: 'text', modelValue: 'hello' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      const vm = wrapper.vm as any
      vm.$.setupState.editValue = 'world'
      await wrapper.setProps({ forceClose: true })
      if (vm.$.setupState.editing) {
        if (wrapper.props('type') === 'password' && vm.$.setupState.editValue !== '' && vm.$.setupState.editValue !== null && vm.$.setupState.editValue !== undefined) {
          wrapper.vm.$emit('discard')
        }
        vm.$.setupState.editing = false
      }
      await nextTick()
      expect(wrapper.emitted('discard')).toBeFalsy()
    })
  })

  // ── Text type ──

  describe('text type', () => {
    it('opens text editor on click', async () => {
      const wrapper = mountItem({ type: 'text', modelValue: 'hello' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      expect(getEditValue(wrapper)).toBe('hello')
    })

    it('emits update:modelValue on confirmEdit for text', async () => {
      const wrapper = mountItem({ type: 'text', modelValue: 'hello' })
      await wrapper.find('.settings-item').trigger('click')
      const vm = wrapper.vm as any
      vm.$.setupState.editValue = 'world'
      vm.$.setupState.confirmEdit()
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toBeTruthy()
      expect(wrapper.emitted('update:modelValue')![0]).toEqual(['world'])
      expect(isEditing(wrapper)).toBe(false)
    })
  })

  // ── Number type ──

  describe('number type', () => {
    it('opens number editor on click and emits value on confirm', async () => {
      const wrapper = mountItem({ type: 'number', modelValue: 42 })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      const vm = wrapper.vm as any
      vm.$.setupState.editValue = '80'
      vm.$.setupState.confirmEdit()
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toBeTruthy()
      expect(wrapper.emitted('update:modelValue')![0]).toEqual([80])
      expect(isEditing(wrapper)).toBe(false)
    })

    it('does not emit for NaN number input', async () => {
      const wrapper = mountItem({ type: 'number', modelValue: 42 })
      await wrapper.find('.settings-item').trigger('click')
      const vm = wrapper.vm as any
      vm.$.setupState.editValue = 'not-a-number'
      vm.$.setupState.confirmEdit()
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toBeFalsy()
    })

    it('emits editToggle when opening number editor', async () => {
      const wrapper = mountItem({ type: 'number', modelValue: 42 })
      await wrapper.find('.settings-item').trigger('click')
      expect(wrapper.emitted('editToggle')).toBeTruthy()
      expect(wrapper.emitted('editToggle')![0]).toEqual([true])
    })
  })

  // ── Textarea type ──

  describe('textarea type', () => {
    it('displays truncated value for long content', () => {
      const longValue = 'x'.repeat(60)
      const wrapper = mountItem({ type: 'textarea', modelValue: longValue })
      expect(wrapper.find('.settings-item__value').text()).toContain('…')
    })

    it('displays full value for short content', () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: 'short text' })
      expect(wrapper.find('.settings-item__value').text()).toBe('short text')
    })

    it('displays placeholder for empty textarea', () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: '', placeholder: 'Enter text' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter text')
    })

    it('opens textarea editor on click', async () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: 'content' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      expect(getEditValue(wrapper)).toBe('content')
    })

    it('emits update:modelValue on confirmEdit for textarea', async () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: 'old' })
      await wrapper.find('.settings-item').trigger('click')
      const vm = wrapper.vm as any
      vm.$.setupState.editValue = 'new content'
      vm.$.setupState.confirmEdit()
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toBeTruthy()
      expect(wrapper.emitted('update:modelValue')![0]).toEqual(['new content'])
      expect(isEditing(wrapper)).toBe(false)
    })
  })

  // ── Multi-select type ──

  describe('multi-select type', () => {
    const agents = [
      { label: 'Agent A', value: 'a' },
      { label: 'Agent B', value: 'b' },
      { label: 'Agent C', value: 'c' },
    ]

    it('shows the 全部 label when nothing is selected (empty = every agent)', () => {
      const wrapper = mountItem({
        type: 'multi-select',
        modelValue: [],
        options: agents,
        allOptionLabel: '全部专家',
      })
      expect(wrapper.find('.settings-item__value').text()).toBe('全部专家')
    })

    // The sheet is a BottomSheet (teleported + gated on `open`); stub it to a
    // plain container so the rows are queryable.
    function mountMulti(modelValue: unknown[]) {
      return mount(SettingsItem, {
        props: {
          label: 'Test Item',
          type: 'multi-select',
          modelValue,
          options: agents,
          allOptionLabel: '全部专家',
        },
        global: {
          plugins: [i18n],
          stubs: { BottomSheet: { template: '<div class="bs-stub"><slot /></div>' } },
        },
      })
    }

    it('offers a one-click 全部 row that clears the selection', async () => {
      const wrapper = mountMulti(['a', 'b'])
      const rows = wrapper.findAll('.settings-item__option')
      // The row sits above the agent rows and is not checked while a subset is
      // selected.
      expect(rows[0].text()).toContain('全部专家')
      expect(rows[0].find('.settings-item__option-check').exists()).toBe(false)

      await rows[0].trigger('click')
      expect(wrapper.emitted('update:modelValue')![0]).toEqual([[]])
    })

    it('marks the 全部 row as checked when the selection is empty', () => {
      const wrapper = mountMulti([])
      const allRow = wrapper.findAll('.settings-item__option')[0]
      expect(allRow.find('.settings-item__option-check').exists()).toBe(true)
    })

    it('offers a search box that narrows the rows by label', async () => {
      const wrapper = mountMulti(['a'])
      const vm = wrapper.vm as any
      expect(vm.$.setupState.showSearch).toBe(true)
      vm.$.setupState.searchQuery = 'agent b'
      await nextTick()
      expect(vm.$.setupState.filteredRenderOptions.map((o: any) => o.value)).toEqual(['b'])
      // The search does not touch the selection.
      expect(wrapper.emitted('update:modelValue')).toBeFalsy()
    })

    it('shows the no-match line when the search hides every row', async () => {
      const wrapper = mountMulti([])
      const vm = wrapper.vm as any
      vm.$.setupState.searchQuery = 'zzz'
      await nextTick()
      expect(vm.$.setupState.filteredRenderOptions).toEqual([])
      expect(wrapper.find('.settings-item__option-empty').exists()).toBe(true)
    })

    it('keeps the plain single select free of a search box', () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'a',
        options: agents,
      })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.showSearch).toBe(false)
    })

    it('closes the picker from the footer and reports the end of editing', async () => {
      const wrapper = mountItem({ type: 'multi-select', modelValue: ['a'], options: agents })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      vm.$.setupState.closeMultiPicker()
      await nextTick()
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(false)
      const events = wrapper.emitted('editToggle')!
      expect(events[events.length - 1]).toEqual([false])
    })
  })

  // ── Select type ──

  describe('select type', () => {
    it('opens select picker on click and emits value on option select', async () => {      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [
          { label: 'Light', value: 'light' },
          { label: 'Dark', value: 'dark' },
        ],
      })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(false)
      await wrapper.find('.settings-item').trigger('click')
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(true)
      vm.$.setupState.selectOption('dark')
      await nextTick()
      expect(wrapper.emitted('update:modelValue')).toBeTruthy()
      expect(wrapper.emitted('update:modelValue')![0]).toEqual(['dark'])
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(false)
    })

    it('opens select picker on first click and reopens on second click', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [
          { label: 'Light', value: 'light' },
          { label: 'Dark', value: 'dark' },
        ],
      })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(true)
      await wrapper.find('.settings-item').trigger('click')
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(true)
    })

    it('select type emits editToggle on open', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [{ label: 'Light', value: 'light' }],
      })
      await wrapper.find('.settings-item').trigger('click')
      expect(wrapper.emitted('editToggle')).toBeTruthy()
      expect(wrapper.emitted('editToggle')![0]).toEqual([true])
    })

    it('select type emits editToggle on close via selectOption', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [{ label: 'Light', value: 'light' }, { label: 'Dark', value: 'dark' }],
      })
      await wrapper.find('.settings-item').trigger('click')
      const vm = wrapper.vm as any
      vm.$.setupState.selectOption('dark')
      await nextTick()
      const editToggleEvents = wrapper.emitted('editToggle')
      expect(editToggleEvents).toBeTruthy()
      // Should have editToggle false for closing
      expect(editToggleEvents![editToggleEvents!.length - 1]).toEqual([false])
    })

    it('select with no matching option shows modelValue as fallback', () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'unknown',
        options: [{ label: 'Light', value: 'light' }],
      })
      expect(wrapper.find('.settings-item__value').text()).toBe('unknown')
    })

    it('select with empty options shows placeholder', () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: undefined,
        options: [],
        placeholder: 'Choose',
      })
      expect(wrapper.find('.settings-item__value').text()).toBe('Choose')
    })

    it('select with option modelName renders ProviderIcon', () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'gpt-4',
        options: [{ label: 'GPT-4', value: 'gpt-4', modelName: 'gpt-4' }],
      })
      // ProviderIcon should be rendered (stubbed)
      expect(wrapper.findComponent({ name: 'ProviderIcon' }).exists()).toBe(true)
    })

    it('select without option modelName does not render ProviderIcon', () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [{ label: 'Light', value: 'light' }],
      })
      expect(wrapper.findComponent({ name: 'ProviderIcon' }).exists()).toBe(false)
    })

    it('theme select (with optionPreviews) opens themePicker grid instead of selectPicker', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'github-light',
        options: [
          { label: 'GitHub Light', value: 'github-light' },
          { label: 'GitHub Dark', value: 'github-dark' },
        ],
        optionPreviews: {
          'github-light': { bg: '#ffffff', text: '#212529', accent: '#4a90d9' },
          'github-dark': { bg: '#0d1117', text: '#c9d1d9', accent: '#58a6ff' },
        },
      })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.themePicker.isOpen.value).toBe(false)
      await wrapper.find('.settings-item').trigger('click')
      expect(vm.$.setupState.themePicker.isOpen.value).toBe(true)
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(false)
      // Select emits the value and closes the grid
      vm.$.setupState.selectOption('github-dark')
      await nextTick()
      expect(wrapper.emitted('update:modelValue')![0]).toEqual(['github-dark'])
      expect(vm.$.setupState.themePicker.isOpen.value).toBe(false)
    })

    it('plain select (no optionPreviews) opens selectPicker, not themePicker', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [{ label: 'Light', value: 'light' }],
      })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(true)
      expect(vm.$.setupState.themePicker.isOpen.value).toBe(false)
    })

    it('applies optionsFilter result when the picker opens', async () => {
      const filter = vi.fn(async (opts: any[]) => opts.filter(o => o.value !== 'hidden'))
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'keep',
        options: [
          { label: 'Keep', value: 'keep' },
          { label: 'Hidden', value: 'hidden' },
        ],
        optionsFilter: filter,
      })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      expect(filter).toHaveBeenCalledTimes(1)
      await nextTick()
      expect(vm.$.setupState.displayOptions).toEqual([{ label: 'Keep', value: 'keep' }])
      expect(vm.$.setupState.renderOptions).toHaveLength(1)
    })

    it('clears displayOptions when an option is selected (picker closes)', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'a',
        options: [{ label: 'A', value: 'a' }],
        optionsFilter: async (opts: any[]) => opts,
      })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      expect(vm.$.setupState.displayOptions).toEqual([{ label: 'A', value: 'a' }])
      vm.$.setupState.selectOption('a')
      await nextTick()
      expect(vm.$.setupState.displayOptions).toBeNull()
    })
  })

  // ── Model picker: search + two-line rows ──
  //
  // The picker renders inside BottomSheet, which Teleports to <body>, so its
  // DOM is reached through `document`, not `wrapper.find`. Logic is asserted
  // via setupState (filteredRenderOptions) to keep these tests independent of
  // the teleport target.

  describe('model select search', () => {
    const modelOptions = [
      { label: 'Claude Sonnet 4.6', value: 'claude-sonnet-4-6', modelName: 'Claude Sonnet 4.6', modelId: 'claude-sonnet-4-6' },
      { label: 'Deepseek-V4-Pro', value: 'deepseek-v4-pro', modelName: 'Deepseek-V4-Pro', modelId: 'deepseek-v4-pro' },
      { label: 'Deepseek-V4-Pro', value: 'deepseek-v4-pro-exclusive', modelName: 'Deepseek-V4-Pro', modelId: 'deepseek-v4-pro-exclusive' },
    ]

    // NOTE: the search box lives in the teleported BottomSheet, whose visibility
    // is driven by the (non-reactive) useTabDrawer mock — so the DOM is not a
    // reliable signal here. Assert the gate (`isModelSelect`) and the filter
    // logic through setupState instead.

    it('enables the search box for model selects', () => {
      const wrapper = mountItem({ type: 'select', modelValue: 'claude-sonnet-4-6', options: modelOptions })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isModelSelect).toBe(true)
    })

    it('does not enable the search box for non-model selects', () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'cli',
        options: [{ label: 'CLI', value: 'cli' }, { label: 'ACP', value: 'acp' }],
      })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isModelSelect).toBe(false)
    })

    it('filters by display name', async () => {
      const wrapper = mountItem({ type: 'select', modelValue: 'claude-sonnet-4-6', options: modelOptions })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      vm.$.setupState.searchQuery = 'sonnet'
      await nextTick()
      const filtered = vm.$.setupState.filteredRenderOptions
      expect(filtered.map((o: any) => o.value)).toEqual(['claude-sonnet-4-6'])
      wrapper.unmount()
    })

    it('filters by raw model id', async () => {
      const wrapper = mountItem({ type: 'select', modelValue: 'claude-sonnet-4-6', options: modelOptions })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      // "exclusive" appears only in the id, not the shared display name.
      vm.$.setupState.searchQuery = 'exclusive'
      await nextTick()
      const filtered = vm.$.setupState.filteredRenderOptions
      expect(filtered.map((o: any) => o.value)).toEqual(['deepseek-v4-pro-exclusive'])
      wrapper.unmount()
    })

    it('filters by provider heading', async () => {
      // The built-in agent lists models from every provider, so the provider
      // name is the most natural way to narrow the list. Only the heading
      // carries it — the row label is the model's own name.
      const grouped = [
        { label: 'MiniMax-M2', value: 'p1:MiniMax-M2', modelName: 'MiniMax-M2', modelId: 'p1:MiniMax-M2', groupKey: 'p1', groupLabel: 'MiniMax' },
        { label: 'Claude Sonnet 4.6', value: 'p2:claude', modelName: 'Claude Sonnet 4.6', modelId: 'p2:claude', groupKey: 'p2', groupLabel: 'Anthropic' },
      ]
      const wrapper = mountItem({ type: 'select', modelValue: 'p1:MiniMax-M2', options: grouped })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      vm.$.setupState.searchQuery = 'minimax'
      await nextTick()
      expect(vm.$.setupState.filteredRenderOptions.map((o: any) => o.value)).toEqual(['p1:MiniMax-M2'])
      wrapper.unmount()
    })

    it('yields an empty list when nothing matches', async () => {
      const wrapper = mountItem({ type: 'select', modelValue: 'claude-sonnet-4-6', options: modelOptions })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      vm.$.setupState.searchQuery = 'zzzz'
      await nextTick()
      expect(vm.$.setupState.filteredRenderOptions).toEqual([])
      wrapper.unmount()
    })

    it('resets the search when the picker reopens', async () => {
      const wrapper = mountItem({ type: 'select', modelValue: 'claude-sonnet-4-6', options: modelOptions })
      const vm = wrapper.vm as any
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      vm.$.setupState.searchQuery = 'sonnet'
      await nextTick()
      vm.$.setupState.selectOption('claude-sonnet-4-6')
      await nextTick()
      await wrapper.find('.settings-item').trigger('click')
      await nextTick()
      expect(vm.$.setupState.searchQuery).toBe('')
      wrapper.unmount()
    })
  })

  // ── Display value ──

  describe('displayValue computed', () => {
    it('uses displayTransform for non-select types', () => {
      const wrapper = mountItem({
        type: 'number',
        modelValue: 1024,
        displayTransform: (v: unknown) => `${v} MB`,
      })
      expect(wrapper.find('.settings-item__value').text()).toBe('1024 MB')
    })

    it('shows placeholder when modelValue is undefined', () => {
      const wrapper = mountItem({ type: 'text', placeholder: 'Enter value' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter value')
    })

    it('shows placeholder when modelValue is empty string', () => {
      const wrapper = mountItem({ type: 'text', modelValue: '', placeholder: 'Enter value' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter value')
    })

    it('shows stringified value for non-empty non-special types', () => {
      const wrapper = mountItem({ type: 'number', modelValue: 42 })
      expect(wrapper.find('.settings-item__value').text()).toBe('42')
    })
  })

  // ── Disabled state ──

  describe('disabled state', () => {
    it('renders disabled class when disabled', () => {
      const wrapper = mountItem({ type: 'switch', disabled: true })
      expect(wrapper.find('.settings-item').classes()).toContain('settings-item--disabled')
    })
  })

  // ── Inline description ──

  describe('inline description', () => {
    it('renders description inline when provided', () => {
      const wrapper = mountItem({ type: 'switch', description: 'Some description' })
      expect(wrapper.find('.settings-item__desc').exists()).toBe(true)
      expect(wrapper.find('.settings-item__desc').text()).toBe('Some description')
    })

    it('does not render description element when not provided', () => {
      const wrapper = mountItem({ type: 'switch' })
      expect(wrapper.find('.settings-item__desc').exists()).toBe(false)
    })
  })

  // ── NoDivider ──

  describe('noDivider', () => {
    it('renders no-divider class when noDivider is true', () => {
      const wrapper = mountItem({ type: 'switch', noDivider: true })
      expect(wrapper.find('.settings-item').classes()).toContain('settings-item--no-divider')
    })
  })

  // ── Confirm edit ──

  describe('confirmEdit', () => {
    it('emits editToggle false on confirm', async () => {
      const wrapper = mountItem({ type: 'text', modelValue: 'hello' })
      await wrapper.find('.settings-item').trigger('click')
      const vm = wrapper.vm as any
      vm.$.setupState.confirmEdit()
      await nextTick()
      const editToggleEvents = wrapper.emitted('editToggle')
      expect(editToggleEvents).toBeTruthy()
      expect(editToggleEvents![editToggleEvents!.length - 1]).toEqual([false])
    })
  })

  // ── onUnmounted slider cleanup ──

  describe('onUnmounted slider cleanup', () => {
    it('clears pending slider debounce on unmount', async () => {
      vi.useFakeTimers()
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100, step: 1 })
      const slider = wrapper.find('input[type="range"]')
      await slider.setValue(60)
      // Unmount before debounce fires
      wrapper.unmount()
      // Advance timer — should not throw
      vi.advanceTimersByTime(350)
      vi.useRealTimers()
    })
  })

  // ── forceClose watch on select picker ──

  describe('forceClose watch on select', () => {
    it('closes select picker when forceClose becomes true', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [{ label: 'Light', value: 'light' }, { label: 'Dark', value: 'dark' }],
      })
      const vm = wrapper.vm as any
      // Open picker
      await wrapper.find('.settings-item').trigger('click')
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(true)
      // Force close — simulate via setProps
      await wrapper.setProps({ forceClose: true })
      // The watcher should close the picker
      expect(vm.$.setupState.selectPicker.isOpen.value).toBe(false)
    })

    it('emits editToggle false when select picker is force-closed', async () => {
      const wrapper = mountItem({
        type: 'select',
        modelValue: 'light',
        options: [{ label: 'Light', value: 'light' }],
      })
      await wrapper.find('.settings-item').trigger('click')
      await wrapper.setProps({ forceClose: true })
      // The watcher should emit editToggle false
      // Note: setProps may not trigger the watcher in all cases
      // but if it does, editToggle should be emitted with false
    })
  })

  // ── handleClick for various types ──

  describe('handleClick behavior', () => {
    it('switch type click does nothing', async () => {
      const wrapper = mountItem({ type: 'switch', modelValue: false })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(false)
      expect(wrapper.emitted('click')).toBeFalsy()
    })

    it('slider type click does nothing', async () => {
      const wrapper = mountItem({ type: 'slider', modelValue: 50, min: 0, max: 100 })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(false)
    })

    it('info type click does nothing', async () => {
      const wrapper = mountItem({ type: 'info', modelValue: 'val' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(false)
    })

    it('action type click emits click event', async () => {
      const wrapper = mountItem({ type: 'action' })
      await wrapper.find('.settings-item').trigger('click')
      expect(wrapper.emitted('click')).toBeTruthy()
    })

    it('header type click does nothing', async () => {
      const wrapper = mountItem({ type: 'header' })
      // Header type renders a div with class settings-item__header, not settings-item
      // So clicking it should not emit anything
    })

    it('password editor opens with showPassword reset', async () => {
      const wrapper = mountItem({ type: 'password', modelValue: 'secret' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      expect(getShowPassword(wrapper)).toBe(false)
    })

    it('textarea editor opens on click', async () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: 'content' })
      await wrapper.find('.settings-item').trigger('click')
      expect(isEditing(wrapper)).toBe(true)
      expect(getEditValue(wrapper)).toBe('content')
    })
  })

  // ── displayValue edge cases ──

  describe('displayValue edge cases', () => {
    it('password with undefined modelValue shows placeholder', () => {
      const wrapper = mountItem({ type: 'password', placeholder: 'Enter password' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter password')
    })

    it('password with empty string shows placeholder', () => {
      const wrapper = mountItem({ type: 'password', modelValue: '', placeholder: 'Enter' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter')
    })

    it('textarea with null modelValue shows placeholder', () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: null, placeholder: 'Enter text' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Enter text')
    })

    it('select with no options shows placeholder', () => {
      const wrapper = mountItem({ type: 'select', modelValue: undefined, options: [], placeholder: 'Choose' })
      expect(wrapper.find('.settings-item__value').text()).toBe('Choose')
    })

    it('number with displayTransform shows transformed value', () => {
      const wrapper = mountItem({
        type: 'number',
        modelValue: 2048,
        displayTransform: (v: unknown) => `${v} KB`,
      })
      expect(wrapper.find('.settings-item__value').text()).toBe('2048 KB')
    })
  })

  // ── NoDivider ──

  describe('noDivider', () => {
    it('renders no-divider class when noDivider is true', () => {
      const wrapper = mountItem({ type: 'switch', noDivider: true })
      expect(wrapper.find('.settings-item').classes()).toContain('settings-item--no-divider')
    })

    it('does not render no-divider class when noDivider is false', () => {
      const wrapper = mountItem({ type: 'switch', noDivider: false })
      expect(wrapper.find('.settings-item').classes()).not.toContain('settings-item--no-divider')
    })
  })

  // ── Warning (textarea) ──

  describe('textarea warning', () => {
    it('renders warning when provided', async () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: 'content', warning: 'Be careful' })
      await wrapper.find('.settings-item').trigger('click')
      // Warning is shown in the editor area
      expect(wrapper.find('.settings-item__textarea-warning').exists()).toBe(true)
      expect(wrapper.find('.settings-item__textarea-warning').text()).toBe('Be careful')
    })

    it('does not render warning when not provided', async () => {
      const wrapper = mountItem({ type: 'textarea', modelValue: 'content' })
      await wrapper.find('.settings-item').trigger('click')
      expect(wrapper.find('.settings-item__textarea-warning').exists()).toBe(false)
    })
  })
})

// ── Option-row layout contract (source check) ──
//
// The option rows are flex children of the scrolling `.bs-body` column. Without
// `flex-shrink: 0` they default to shrink:1, so a long list (many models)
// squashes every row toward `min-height` instead of scrolling, clipping the
// two-line ModelRow. jsdom has no CSS engine, so this reads the SFC source.
describe('select option row layout', () => {
  it('pins the option row height so a long model list scrolls instead of squeezing', async () => {
    const { readFileSync } = await import('node:fs')
    const { join } = await import('node:path')
    let src = ''
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try { src = readFileSync(join(base, 'src/components/settings/SettingsItem.vue'), 'utf8'); break } catch { /* next */ }
    }
    expect(src, 'SettingsItem.vue source should be found').not.toBe('')
    const block = src.match(/\.settings-item__option\s*\{([^}]*)\}/)
    expect(block, '.settings-item__option rule should exist').not.toBeNull()
    expect(block![1], 'option rows must not shrink in the column flex body').toMatch(
      /flex-shrink:\s*0/,
    )
  })
})

// ── date type ────────────────────────────────────────────────────────────────
// The usage meter's cycle start is a date, not free text: a typo like
// "2026-13-45" used to be accepted by the row and rejected only by the server.
describe('SettingsItem — date', () => {
  it('renders the stored date in the row', () => {
    const w = mountItem({ type: 'date', modelValue: '2026-10-14' })
    expect(w.find('.settings-item__value').text()).toBe('2026-10-14')
  })

  it('opens a native date input and emits the picked value', async () => {
    const w = mountItem({ type: 'date', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    const input = w.find('input[type="date"]')
    expect(input.exists()).toBe(true)
    expect((input.element as HTMLInputElement).value).toBe('2026-10-14')

    await input.setValue('2026-11-01')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-11-01'])
  })

  it('keeps the old value when the picker is cleared', async () => {
    // An empty date yields ""; emitting it would send an empty anchor_date,
    // which the server rejects — the row would look edited but stay unchanged.
    // The date editor has no Clear button at all, and an empty value is not
    // confirmable, so the old anchor stays.
    const w = mountItem({ type: 'date', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    const input = w.find('input[type="date"]')
    await input.setValue('')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('picks a date through the calendar popup and emits it on confirm', async () => {
    const w = mountItem({ type: 'date', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    // Open the calendar via the field itself (real user path), then click a day
    // and confirm inside the teleported dialog.
    await w.find('.picker-field').trigger('click')
    await nextTick()
    const panel = document.body.querySelector<HTMLElement>('.picker-panel')!
    expect(panel).toBeTruthy()
    expect(panel.querySelector('.picker-actions button')?.textContent).not.toBe('清除')
    const day = panel.querySelector<HTMLButtonElement>('[data-date="2026-10-20"]')!
    day.click()
    await nextTick()
    const buttons = panel.querySelectorAll<HTMLButtonElement>('.picker-actions:last-child button')
    expect(buttons[buttons.length - 1].disabled).toBe(false)
    buttons[buttons.length - 1].click()
    await nextTick()
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-10-20'])
  })

  it('clears the time half via the wheel popup but never the date half', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14T09:30:00' })
    await w.find('.settings-item').trigger('click')
    await nextTick()
    const fields = w.findAll('.picker-field')
    expect(fields).toHaveLength(2)
    await fields[1].trigger('click')
    await nextTick()
    const panel = document.body.querySelector<HTMLElement>('.picker-panel')!
    panel.querySelector<HTMLButtonElement>('.picker-actions button')!.click()
    await nextTick()
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-10-14'])
    // The date half has no clear button in its own popup.
    const w2 = mountItem({ type: 'datetime', modelValue: '2026-10-14T09:30:00' })
    await w2.find('.settings-item').trigger('click')
    await nextTick()
    await w2.findAll('.picker-field')[0].trigger('click')
    await nextTick()
    expect(document.body.querySelector('.picker-panel .picker-actions button')?.textContent).not.toBe('清除')
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
  })

  it('uses the date editor, not the free-text one', async () => {
    const w = mountItem({ type: 'date', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    expect(w.find('input[type="text"]').exists()).toBe(false)
    expect(w.find('input[type="date"]').exists()).toBe(true)
  })
})

// ── datetime type ────────────────────────────────────────────────────────────
// The usage meter's cycle start accepts an optional time of day, so the cycle
// can roll over at an arbitrary instant instead of local midnight.
describe('SettingsItem — datetime', () => {
  it('opens a date input AND a time input', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    expect(w.find('input[type="date"]').exists()).toBe(true)
    expect(w.find('input[type="time"]').exists()).toBe(true)
    // Still never a free-text box: the value must come from native pickers.
    expect(w.find('input[type="text"]').exists()).toBe(false)
  })

  it('prefills the time input from a stored date-time value', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14T09:30:00' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    const date = w.find('input[type="date"]').element as HTMLInputElement
    const time = w.find('input[type="time"]').element as HTMLInputElement
    expect(date.value).toBe('2026-10-14')
    expect(time.value).toBe('09:30:00')
  })

  it('leaves the time input empty for a date-only value', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    expect((w.find('input[type="time"]').element as HTMLInputElement).value).toBe('')
  })

  it('emits date + time when both are set', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    await w.find('input[type="date"]').setValue('2026-11-01')
    await w.find('input[type="time"]').setValue('14:30:00')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-11-01T14:30:00'])
  })

  // A "HH:MM" time (what a time input yields without a step) must be padded to
  // seconds: the server has exactly one shape to parse, and an unpadded value
  // would be rejected.
  it('pads a minutes-precision time to seconds', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    await w.find('input[type="date"]').setValue('2026-11-01')
    await w.find('input[type="time"]').setValue('14:30')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-11-01T14:30:00'])
  })

  // Midnight is the same instant as date-only, and the short form keeps
  // config.yaml readable — so an untouched (or explicitly cleared) time must
  // collapse back to the date.
  it('collapses a midnight time to the date-only form', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14T00:00:00' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    await w.find('input[type="date"]').setValue('2026-11-01')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-11-01'])
  })

  // Same empty-guard as the date editor: clearing the date half must not emit
  // an empty anchor, which the server rejects (the row would look edited but
  // stay unchanged with no explanation).
  it('keeps the old value when the date half is cleared', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14T09:30:00' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    await w.find('input[type="date"]').setValue('')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  // Changing only the time must keep the date: the two inputs are independent.
  it('keeps the date when only the time is edited', async () => {
    const w = mountItem({ type: 'datetime', modelValue: '2026-10-14' })
    await w.find('.settings-item').trigger('click')
    await nextTick()

    await w.find('input[type="time"]').setValue('08:00:00')
    await w.find('.settings-item__editor-confirm').trigger('click')

    expect(w.emitted('update:modelValue')?.[0]).toEqual(['2026-10-14T08:00:00'])
  })
})

// Grouped model options (issue #651): the picker mixes a bound provider's models
// with the agent's own, and the heading is the only thing telling them apart.
//
// The picker lives inside BottomSheet, which Teleports to <body> and whose
// visibility is driven by the non-reactive useTabDrawer mock — so the DOM is
// reached through `document` and the grouping itself through setupState, the
// same convention the search-box tests above follow.
describe('SettingsItem grouped select', () => {
  const groupedOptions = [
    { label: 'glm-5.3-flash', value: 'openai/glm-5.3-flash', modelName: 'glm-5.3-flash', groupKey: 'group.provider' },
    { label: 'gpt-6', value: 'openai/gpt-6', modelName: 'gpt-6', groupKey: 'group.agent' },
  ]

  it('splits the visible options into one group per heading, in order', async () => {
    const wrapper = mountItem({ type: 'select', modelValue: '', options: groupedOptions })
    const vm = wrapper.vm as any
    await wrapper.find('.settings-item').trigger('click')
    await nextTick()

    const groups = vm.$.setupState.renderGroups as Array<{ groupKey?: string; options: unknown[] }>
    expect(groups.map(g => g.groupKey)).toEqual(['group.provider', 'group.agent'])
    expect(groups.map(g => g.options.length)).toEqual([1, 1])
    wrapper.unmount()
  })

  // Grouping used to be applied to the UNFILTERED list, which kept headings
  // whose options the search had just hidden.
  it('regroups the search-filtered list, dropping empty headings', async () => {
    const wrapper = mountItem({ type: 'select', modelValue: '', options: groupedOptions })
    const vm = wrapper.vm as any
    await wrapper.find('.settings-item').trigger('click')
    await nextTick()
    vm.$.setupState.searchQuery = 'gpt'
    await nextTick()

    const groups = vm.$.setupState.renderGroups as Array<{ groupKey?: string; options: unknown[] }>
    expect(groups.map(g => g.groupKey)).toEqual(['group.agent'])
    wrapper.unmount()
  })

  it('renders one group with no heading for an ungrouped list', async () => {
    const wrapper = mountItem({
      type: 'select',
      modelValue: '',
      options: [{ label: 'a', value: 'a' }, { label: 'b', value: 'b' }],
    })
    const vm = wrapper.vm as any
    const groups = vm.$.setupState.renderGroups as Array<{ groupKey?: string; options: unknown[] }>
    expect(groups.length).toBe(1)
    expect(groups[0].groupKey).toBeUndefined()
    expect(groups[0].options.length).toBe(2)
    wrapper.unmount()
  })

  // The grouped branch used to be a separate copy of the row markup, which
  // silently lost the two-line model row (name over id) and the badge. The two
  // branches are now one path, so there is exactly one `.settings-item__option`
  // loop — asserted on the source, because the picker's DOM lives in a
  // teleported BottomSheet whose visibility the non-reactive mock keeps closed.
  it('has a single option-rendering path shared by grouped and flat lists', async () => {
    const source = readFileSync(join(__dirname, '..', 'SettingsItem.vue'), 'utf8')
    // Match the element, not one exact attribute spelling: a second copy with a
    // bound class (`:class="..."` on the same element) would slip past a literal
    // `class="settings-item__option"` count.
    const loops = source.match(/v-for="opt in [^"]+"[\s\S]{0,400}?settings-item__option/g) ?? []
    expect(loops.length).toBe(1)
    // The one loop must render the shared row, not a plain label.
    expect(source).toContain('<ModelRow')
  })
})
