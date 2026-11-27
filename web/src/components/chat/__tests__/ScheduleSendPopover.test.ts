import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import enLocale from '@/i18n/locales/en'
import ScheduleSendPopover from '../ScheduleSendPopover.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })

function mountPopover() {
  const target = document.createElement('button')
  document.body.appendChild(target)
  const wrapper = mount(ScheduleSendPopover, {
    props: { show: true, targetElement: target },
    global: { plugins: [i18n] },
    attachTo: document.body,
  })
  return { wrapper, target }
}

/** The native picker is the one input inside the teleported menu. */
function pickerInput() {
  return document.body.querySelector('.schedule-input') as HTMLInputElement
}

describe('ScheduleSendPopover', () => {
  it('offers the three quick presets', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    const labels = Array.from(document.body.querySelectorAll('.schedule-quick-btn'))
      .map(el => el.textContent?.trim())
    expect(labels).toEqual([
      i18n.global.t('chat.schedule.presetHour'),
      i18n.global.t('chat.schedule.presetNoon'),
      i18n.global.t('chat.schedule.presetMorning'),
    ])
    wrapper.unmount()
  })

  it('fills the picker from a preset without sending on its own', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    const before = pickerInput().value
    const noon = document.body.querySelectorAll('.schedule-quick-btn')[1] as HTMLButtonElement
    noon.click()
    await wrapper.vm.$nextTick()

    expect(pickerInput().value).not.toBe(before)
    // Picking a shortcut is not a confirmation: the user still sees the exact
    // time in the picker and presses 定时发送.
    expect(wrapper.emitted('confirm')).toBeUndefined()
    wrapper.unmount()
  })

  it('confirms the picked instant as an ISO string and closes', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    const picked = new Date(Date.now() + 2 * 60 * 60 * 1000)
    picked.setSeconds(0, 0)
    const pad = (n: number) => String(n).padStart(2, '0')
    pickerInput().value = `${picked.getFullYear()}-${pad(picked.getMonth() + 1)}-${pad(picked.getDate())}`
      + `T${pad(picked.getHours())}:${pad(picked.getMinutes())}`
    pickerInput().dispatchEvent(new Event('input'))
    await wrapper.vm.$nextTick()

    const confirmBtn = document.body.querySelector('.schedule-btn.primary') as HTMLButtonElement
    confirmBtn.click()
    await wrapper.vm.$nextTick()

    const emitted = wrapper.emitted('confirm')
    expect(emitted).toHaveLength(1)
    const iso = emitted![0][0] as string
    // Must be the exact instant, not a zone-shifted wall clock.
    expect(Math.abs(new Date(iso).getTime() - picked.getTime())).toBeLessThan(60 * 1000)
    expect(wrapper.emitted('update:show')?.at(-1)).toEqual([false])
    wrapper.unmount()
  })

  it('refuses a time in the past and keeps the panel open', async () => {
    const { wrapper } = mountPopover()
    await wrapper.vm.$nextTick()

    const past = new Date(Date.now() - 2 * 60 * 60 * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    pickerInput().value = `${past.getFullYear()}-${pad(past.getMonth() + 1)}-${pad(past.getDate())}`
      + `T${pad(past.getHours())}:${pad(past.getMinutes())}`
    pickerInput().dispatchEvent(new Event('input'))
    await wrapper.vm.$nextTick()

    const confirmBtn = document.body.querySelector('.schedule-btn.primary') as HTMLButtonElement
    confirmBtn.click()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('confirm')).toBeUndefined()
    expect(document.body.querySelector('.schedule-error')?.textContent).toContain(
      i18n.global.t('chat.schedule.inPast'),
    )
    wrapper.unmount()
  })
})
