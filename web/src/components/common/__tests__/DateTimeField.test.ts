import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, enableAutoUnmount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import DateTimeField from '../DateTimeField.vue'

enableAutoUnmount(afterEach)
afterEach(() => {
  document.body.replaceChildren()
  vi.restoreAllMocks()
})

async function open(type: 'date' | 'time' | 'datetime-local', modelValue: string, other = {}) {
  const wrapper = mount(DateTimeField, {
    props: { type, modelValue, label: 'Choose', ...other },
    global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en } })] },
    attachTo: document.body,
  })
  await wrapper.get('input').trigger('click')
  return wrapper
}
const el = (selector: string) => document.body.querySelector<HTMLElement>(selector)!
const confirm = () => el('.picker-actions:last-child button:last-child').click()
const col = (i: number) => document.querySelectorAll<HTMLElement>('.u362-col')[i]
const wheel = (i: number, deltaY: number) => col(i).dispatchEvent(new WheelEvent('wheel', { deltaY, cancelable: true }))

describe('DateTimeField', () => {
  it('keeps leap dates local, clamps page navigation and confirms once', async () => {
    const change = vi.fn()
    const w = await open('date', '2024-01-31', { onChange: change })
    el('[aria-selected=true]').dispatchEvent(new KeyboardEvent('keydown', { key: 'PageDown', bubbles: true }))
    await nextTick()
    expect(el('[aria-selected=true]').dataset.date).toBe('2024-02-29')
    expect(w.emitted('update:modelValue')).toBeUndefined()
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['2024-02-29']])
    expect(change).toHaveBeenCalledOnce()
  })

  it('discards a draft on outside press and supports clearing', async () => {
    const w = await open('date', '')
    el('.u431-nav:last-child').click()
    await nextTick()
    el('.u431-d').click()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await nextTick()
    expect(w.get('input').attributes('aria-expanded')).toBe('false')
    expect(w.emitted('update:modelValue')).toBeUndefined()
    await w.setProps({ modelValue: '2026-04-02' })
    await w.get('input').trigger('keydown', { key: 'Enter' })
    el('.picker-actions button').click()
    expect(w.emitted('update:modelValue')).toEqual([['']])
  })

  it('moves a single slot irrespective of wheel magnitude and accepts visible options', async () => {
    const w = await open('time', '08:07:33', { seconds: true })
    expect(wheel(1, 120)).toBe(false)
    wheel(2, -250)
    await nextTick()
    expect(el('.u362-al').textContent).toBe('09:06:33')
    col(1).querySelectorAll('li')[6].click()
    col(0).querySelectorAll('li')[1].click()
    col(3).dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    await nextTick()
    expect(col(1).querySelector('[aria-selected=true]')?.textContent).toBe('7')
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['19:06:34']])
  })

  it('keeps the hourly cron editor minute-only and clamps wheel steps', async () => {
    const w = await open('time', '58', { minutesOnly: true, clearable: false })
    expect(document.querySelectorAll('.u362-col')).toHaveLength(1)
    wheel(0, 120)
    wheel(0, 120)
    await nextTick()
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['59']])
  })

  it('preserves schedule bounds across the date and time views', async () => {
    const w = await open('datetime-local', '2026-12-20T11:59', { min: '2026-12-20T11:59', max: '2026-12-21T12:01' })
    expect(el('[data-date="2026-12-19"]').hasAttribute('disabled')).toBe(true)
    expect(el('[data-date="2026-12-22"]').hasAttribute('disabled')).toBe(true)
    el('.picker-actions button:last-child').click()
    await nextTick()
    wheel(2, -120)
    await nextTick()
    expect(el('.picker-actions:last-child button:last-child').hasAttribute('disabled')).toBe(true)
    wheel(0, 120)
    await nextTick()
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['2026-12-20T23:58']])
  })

  it('settles a touch scroll and cancels pending frames on dismissal', async () => {
    const w = await open('time', '00:01')
    col(2).scrollTop = 36 * 15
    col(2).dispatchEvent(new Event('scroll'))
    await vi.waitFor(() => expect(el('.u362-al').textContent).toBe('00:15'))
    col(2).dispatchEvent(new Event('scroll'))
    col(2).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(w.get('input').attributes('aria-expanded')).toBe('false')
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })
})
