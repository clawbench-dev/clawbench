import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import enLocale from '@/i18n/locales/en'
import ScheduleSendPopover from '../ScheduleSendPopover.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })

function mountPopover(initial: Record<string, string> | null = null) {
  const target = document.createElement('button')
  document.body.appendChild(target)
  const wrapper = mount(ScheduleSendPopover, {
    props: { show: true, targetElement: target, initial },
    global: { plugins: [i18n] },
    attachTo: document.body,
  })
  return { wrapper, target }
}

const el = (sel: string) => document.body.querySelector(sel) as HTMLElement
const amountInput = () => el('.schedule-amount') as HTMLInputElement
const unitSelect = () => el('.schedule-unit') as HTMLSelectElement
const absoluteInput = () => el('.schedule-input') as HTMLInputElement
const confirmBtn = () => el('.schedule-btn.primary') as HTMLButtonElement

function typeAmount(value: string) {
  const input = amountInput()
  input.value = value
  input.dispatchEvent(new Event('input'))
}

function setAbsolute(date: Date) {
  const pad = (n: number) => String(n).padStart(2, '0')
  const input = absoluteInput()
  input.value = `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
    + `T${pad(date.getHours())}:${pad(date.getMinutes())}`
  input.dispatchEvent(new Event('input'))
}

describe('ScheduleSendPopover', () => {
  it('opens on the relative mode with a 30-minute default', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    expect(amountInput().value).toBe('30')
    expect(unitSelect().value).toBe('minute')
    // The absolute picker is not on screen at all in this mode.
    expect(document.body.querySelector('.schedule-input')).toBeNull()
    // The resolved clock time is always shown, so "30 分钟" is never ambiguous.
    expect(el('.schedule-preview').textContent).toMatch(/\d{1,2}:\d{2}/)
    wrapper.unmount()
  })

  it('accepts digits only', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    typeAmount('1a2.-e3')
    await wrapper.vm.$nextTick()

    expect(amountInput().value).toBe('123')
    wrapper.unmount()
  })

  it('confirms the delay in the chosen unit', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    typeAmount('2')
    unitSelect().value = 'hour'
    unitSelect().dispatchEvent(new Event('change'))
    await wrapper.vm.$nextTick()

    const before = Date.now()
    confirmBtn().click()
    await wrapper.vm.$nextTick()

    const iso = wrapper.emitted('confirm')?.[0]?.[0] as string
    const picked = new Date(iso).getTime()
    // Two hours from now, give or take the test's own runtime.
    expect(picked - before).toBeGreaterThan(2 * 60 * 60 * 1000 - 5_000)
    expect(picked - before).toBeLessThan(2 * 60 * 60 * 1000 + 60_000)
    wrapper.unmount()
  })

  it('switches to an absolute time and carries the delay over', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    typeAmount('3')
    unitSelect().value = 'day'
    unitSelect().dispatchEvent(new Event('change'))
    await wrapper.vm.$nextTick()

    const tabs = document.body.querySelectorAll('.schedule-tab')
    ;(tabs[1] as HTMLButtonElement).click()
    await wrapper.vm.$nextTick()

    expect(document.body.querySelector('.schedule-amount')).toBeNull()
    const carried = new Date(absoluteInput().value).getTime()
    // Switching modes is not a reset: the 3-day delay is already filled in.
    expect(carried - Date.now()).toBeGreaterThan(3 * 24 * 60 * 60 * 1000 - 60_000)
    wrapper.unmount()
  })

  it('keeps the parent popover open while choosing a local date and time', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-28T09:00:00'))
    const { wrapper } = mountPopover({ mode: 'absolute', absolute: '2026-11-28T12:20' })
    try {
      await nextTick()
      absoluteInput().click()
      await nextTick()
      el('[data-date="2026-11-29"]').click()
      el('.picker-actions button:last-child').click()
      await nextTick()
      const minutes = document.querySelectorAll('.u362-col')[2]
      minutes.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, cancelable: true }))
      await nextTick()
      el('.picker-actions:last-child button:last-child').click()
      await nextTick()
      expect(absoluteInput().value).toBe('2026-11-29T12:21')
      expect(wrapper.emitted('confirm')).toBeUndefined()
      expect(wrapper.emitted('update:show')).toBeUndefined()
      confirmBtn().click()
      expect(wrapper.emitted('confirm')?.[0]?.[0]).toBe(new Date('2026-11-29T12:21').toISOString())
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('refuses a zero or empty amount', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    typeAmount('0')
    await wrapper.vm.$nextTick()
    expect(confirmBtn().disabled).toBe(true)

    typeAmount('')
    await wrapper.vm.$nextTick()
    expect(confirmBtn().disabled).toBe(true)
    wrapper.unmount()
  })

  it('refuses an absolute time in the past', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    const tabs = document.body.querySelectorAll('.schedule-tab')
    ;(tabs[1] as HTMLButtonElement).click()
    await wrapper.vm.$nextTick()

    setAbsolute(new Date(Date.now() - 2 * 60 * 60 * 1000))
    await wrapper.vm.$nextTick()

    confirmBtn().click()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('confirm')).toBeUndefined()
    expect(el('.schedule-error').textContent).toBe(i18n.global.t('chat.schedule.inPast'))
    wrapper.unmount()
  })

  it('starts from the delay it was given, with the number selected', async () => {
    const { wrapper } = mountPopover({ mode: 'relative', amount: '45', unit: 'hour' })
    await nextTick()
    await nextTick()

    const amount = amountInput()
    expect(amount.value).toBe('45')
    expect(unitSelect().value).toBe('hour')
    // Selected, not just filled: retyping is the common case, and one keystroke
    // should replace the whole value.
    expect(document.activeElement).toBe(amount)
    expect(amount.selectionStart).toBe(0)
    expect(amount.selectionEnd).toBe(2)
    wrapper.unmount()
  })

  it('starts on the absolute tab when the original time was not a round delay', async () => {
    const { wrapper } = mountPopover({ mode: 'absolute', absolute: '2026-12-05T09:30' })
    await nextTick()
    await nextTick()

    expect(document.body.querySelector('.schedule-amount')).toBeNull()
    expect(absoluteInput().value).toBe('2026-12-05T09:30')
    wrapper.unmount()
  })


  it('adds a humanised delay beside an absolute time', async () => {
    // Pinned clock: the delay is derived from "now", so a real clock would make
    // the expected string drift across the minute boundary.
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-28T09:00:00'))
    try {
      const { wrapper } = mountPopover({ mode: 'absolute', absolute: '2026-11-28T12:20' })
      await nextTick()
      await nextTick()

      // "11月28日 12:20" alone does not say how far away that is; the parenthetical
      // does, and it is what the user actually reasons about.
      expect(el('.schedule-preview').textContent).toContain('12:20')
      expect(el('.schedule-preview').textContent).toContain('(3h 20m from now)')
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('omits minutes once a day is shown', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-28T09:00:00'))
    try {
      const { wrapper } = mountPopover({ mode: 'absolute', absolute: '2026-11-30T14:30' })
      await nextTick()
      await nextTick()

      // "2 天 5 小时 30 分后" is harder to read than "2 天 5 小时后", and the
      // exact instant is already on the line.
      expect(el('.schedule-preview').textContent).toContain('(2d 5h from now)')
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

})

// The panel is mounted long before it is opened. The "30 minutes" default is
// already in the box, so the resolved instant must be recomputed against the
// clock at open/confirm time — otherwise "30 minutes later" means "30 minutes
// after the app started" and is already in the past by the time the user
// confirms.
describe('ScheduleSendPopover clock freshness', () => {
  it('resolves the delay against the current time, not the mount time', async () => {
    vi.useFakeTimers()
    try {
      const opened = new Date('2026-11-28T09:00:00Z')
      vi.setSystemTime(opened)
      const { wrapper } = mountPopover()
      await wrapper.vm.$nextTick()

      // An hour passes with the panel mounted and closed, then it opens.
      vi.setSystemTime(new Date(opened.getTime() + 60 * 60 * 1000))
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await wrapper.vm.$nextTick()

      confirmBtn().click()
      await nextTick()

      const emitted = wrapper.emitted('confirm')
      expect(emitted, 'confirm must be accepted, not rejected as past').toBeTruthy()
      const iso = emitted![0][0] as string
      const delay = new Date(iso).getTime() - Date.now()
      expect(delay).toBeGreaterThan(29 * 60 * 1000)
      expect(delay).toBeLessThan(31 * 60 * 1000)
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})
