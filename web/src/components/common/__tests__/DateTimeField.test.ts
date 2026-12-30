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
const confirm = () => el('[data-action="picker-ok"]').click()
const clear = () => el('[data-action="picker-clear"]')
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

  it('commits the picked day when focus moves elsewhere and never clears a date editor', async () => {
    const w = await open('date', '')
    el('.u431-nav:last-child').click()
    await nextTick()
    const picked = el('.u431-d:not(:disabled)').dataset.date
    el('.u431-d').click()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await nextTick()
    expect(w.get('input').attributes('aria-expanded')).toBe('false')
    // 点别处（例如表单的「保存」按钮）视为确定，不能把刚选的日子丢掉。
    expect(w.emitted('update:modelValue')).toEqual([[picked]])
    // date anchors are non-empty values: no Clear button, and an unset date is not confirmable.
    await w.get('input').trigger('keydown', { key: 'Enter' })
    expect(el('.picker-actions button').textContent).not.toBe('Clear')
    expect(el('[data-action="picker-clear"]')).toBeNull()
    expect(el('[data-action="picker-ok"]').hasAttribute('disabled')).toBe(true)
    // 弹层里那个「取消」仍然是放弃。
    const w2 = await open('date', '2024-01-31')
    el('.u431-d[data-date="2024-01-10"]').click()
    await nextTick()
    el('[data-action="picker-cancel"]').click()
    expect(w2.emitted('update:modelValue')).toBeUndefined()
  })

  it('clears a time editor and hides the empty selection marker', async () => {
    const w = await open('time', '08:30')
    clear().click()
    expect(w.emitted('update:modelValue')).toEqual([['']])

    const w2 = await open('date', '', { clearable: true })
    expect(clear()).toBeNull()
    confirm()
    expect(w2.emitted('update:modelValue')).toBeUndefined()

    const w3 = await open('date', '', { clearable: false })
    const marker = el('.u431-sel') as HTMLElement
    expect(marker.style.getPropertyValue('--ss')).toBe('0')
    expect(marker.style.getPropertyValue('--col')).toBe('0')
    expect(marker.style.getPropertyValue('--row')).toBe('0')
    expect(el('[aria-selected=true]')).toBeNull()
    expect(el('.u431-d[tabindex="0"]')).toBeTruthy()
  })

  it('keeps keyboard focus on the date picked across a month boundary and at bounds', async () => {
    const w = await open('datetime-local', '2026-01-31T10:00', { min: '2025-12-01T00:00', max: '2026-03-05T23:59' })
    const first = el('[aria-selected=true]')
    first.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    await nextTick(); await nextTick()
    expect(el('.u431-g').getAttribute('aria-label')).toContain('February')
    expect((el('.u431-part[data-part="month"]') as HTMLInputElement).value).toBe('02')
    expect(document.activeElement?.getAttribute('data-date')).toBe('2026-02-01')
    expect(document.activeElement?.classList.contains('u431-d')).toBe(true)

    // At the upper bound the key is not swallowed: focus stays on the bound.
    for (let i = 0; i < 40; i++) {
      ;(document.activeElement as HTMLElement).dispatchEvent(new KeyboardEvent('keydown', { key: 'PageDown', bubbles: true }))
      await nextTick(); await nextTick()
    }
    expect(document.activeElement?.getAttribute('data-date')).toBe('2026-03-05')
    expect(el('[aria-selected=true]').dataset.date).toBe('2026-03-05')
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('edits year, month and day as separate segments and rejects impossible or out-of-range values', async () => {
    const w = await open('date', '2024-01-31', { min: '2024-01-01', max: '2025-12-31' })
    const part = (k: string) => el(`.u431-part[data-part="${k}"]`) as HTMLInputElement
    const type = async (k: string, v: string) => {
      const input = part(k)
      input.value = v
      input.dispatchEvent(new Event('input', { bubbles: true }))
      await nextTick(); await nextTick()
    }
    expect([part('year').value, part('month').value, part('day').value]).toEqual(['2024', '01', '31'])

    // Year change moves the grid and keeps the day.
    await type('year', '2025')
    expect(part('year').value).toBe('2025')
    expect(el('[aria-selected=true]').dataset.date).toBe('2025-01-31')

    // Month change clamps the day to the month's length.
    await type('month', '02')
    expect(el('[aria-selected=true]').dataset.date).toBe('2025-02-28')
    expect(part('day').value).toBe('28')

    // An impossible day is flagged without changing the selection.
    const before = w.emitted('update:modelValue')?.length
    await type('day', '31')
    expect(part('day').getAttribute('aria-invalid')).toBe('true')
    expect(el('[aria-selected=true]').dataset.date).toBe('2025-02-28')
    expect(w.emitted('update:modelValue')?.length).toBe(before)

    // Outside max: the year is rejected, the grid stays put.
    await type('year', '2026')
    expect(part('year').getAttribute('aria-invalid')).toBe('true')
    expect(el('.u431-g').getAttribute('aria-label')).toContain('2025')
  })

  it('edits hour, minute and second as separate segments', async () => {
    const w = await open('time', '08:30')
    const part = (k: string) => el(`.u362-part[data-part="${k}"]`) as HTMLInputElement
    const type = async (k: string, v: string) => {
      const input = part(k)
      input.value = v
      input.dispatchEvent(new Event('input', { bubbles: true }))
      await nextTick(); await nextTick()
    }
    expect([part('hour').value, part('minute').value]).toEqual(['08', '30'])

    // Out-of-range hour is flagged and the drums stay where they were.
    await type('hour', '25')
    expect(part('hour').getAttribute('aria-invalid')).toBe('true')
    expect(col(1).querySelector('[aria-selected=true]')?.textContent).toBe('8')

    await type('hour', '21')
    expect(col(0).querySelector('[aria-selected=true]')?.textContent).toBe('PM')
    expect(col(1).querySelector('[aria-selected=true]')?.textContent).toBe('9')
    await type('minute', '05')
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['21:05']])

    // With seconds shown there is a third segment and it maps onto the drums.
    await open('time', '08:30:15', { seconds: true })
    const secondsInput = el('.u362-part[data-part="second"]') as HTMLInputElement
    secondsInput.value = '58'
    secondsInput.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick(); await nextTick()
    expect(col(3).querySelector('[aria-selected=true]')?.textContent).toBe('58')
    const hourInput = el('.u362-part[data-part="hour"]') as HTMLInputElement
    hourInput.value = '23'
    hourInput.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick(); await nextTick()
    expect(col(0).querySelector('[aria-selected=true]')?.textContent).toBe('PM')
  })

  it('accepts a typed minute in the minute-only editor', async () => {
    const w = await open('time', '58', { minutesOnly: true, clearable: false })
    const input = el('.u362-part[data-part="minute"]') as HTMLInputElement
    input.value = '7'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick(); await nextTick()
    // 一位数先按输入原样显示，失焦后回到补零的形式
    input.dispatchEvent(new Event('blur'))
    await nextTick()
    expect(input.value).toBe('07')
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['07']])
  })

  it('offers a Today shortcut in the date picker, disabled when out of range', async () => {
    const w = await open('date', '2020-01-15')
    const btn = el('[data-action="picker-today"]')
    expect(btn.hasAttribute('disabled')).toBe(false)
    btn.click()
    await nextTick()
    const now = new Date()
    const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
    expect(el('[aria-selected=true]').dataset.date).toBe(today)
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([[today]])

    // A range that starts tomorrow: today is not selectable.
    const tomorrow = new Date(now.getTime() + 24 * 60 * 60 * 1000).toISOString().slice(0, 10)
    await open('datetime-local', '2026-01-01T10:00', { min: `${tomorrow}T00:00` })
    expect(el('[data-action="picker-today"]').hasAttribute('disabled')).toBe(true)
  })

  it('labels calendar days with localized full dates', async () => {
    await open('date', '2024-02-29')
    expect(el('[data-date="2024-02-29"]').getAttribute('aria-label')).toBe('Thursday, February 29, 2024')
  })

  it('traps Tab inside the dialog', async () => {
    await open('time', '08:30')
    const listboxes = Array.from(document.querySelectorAll<HTMLElement>('.u362-col'))
    const last = listboxes[listboxes.length - 1]
    last.focus()
    const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    last.dispatchEvent(tab)
    await nextTick()
    expect(tab.defaultPrevented).toBe(true)
    const focused = document.activeElement as HTMLElement
    const panel = last.closest('.picker-panel')!
    expect(panel.contains(focused)).toBe(true)
    expect(focused).not.toBe(last)
    const back = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true })
    listboxes[0].dispatchEvent(back)
    await nextTick()
    expect(back.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(last)
  })

  it('moves a single slot irrespective of wheel magnitude and accepts visible options', async () => {
    const w = await open('time', '08:07:33', { seconds: true })
    expect(wheel(1, 120)).toBe(false)
    wheel(2, -250)
    await nextTick()
    expect(['hour', 'minute', 'second'].map(k => (el(`.u362-part[data-part="${k}"]`) as HTMLInputElement).value).join(':')).toBe('09:06:33')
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
    expect(el('[data-action="picker-ok"]').hasAttribute('disabled')).toBe(true)
    wheel(0, 120)
    await nextTick()
    confirm()
    expect(w.emitted('update:modelValue')).toEqual([['2026-12-20T23:58']])
  })

  it('only commits the wheel value once scrolling settles, and drops pending work on dismissal', async () => {
    // TimeDrums commits a scroll once it has been still for 120ms; fake timers
    // make that window exact instead of racing a real 120ms sleep.
    vi.useFakeTimers()
    try {
      const w = await open('time', '00:01')
      await nextTick()
      col(2).scrollTop = 36 * 5
      col(2).dispatchEvent(new Event('scroll'))
      await nextTick()
      await vi.advanceTimersByTimeAsync(60)
      // Mid-scroll frames only bend the wheel: no intermediate value is emitted.
      expect((el('.u362-part[data-part="hour"]') as HTMLInputElement).value + ':' + (el('.u362-part[data-part="minute"]') as HTMLInputElement).value).toBe('00:01')
      expect(w.emitted('update:modelValue')).toBeUndefined()

      col(2).scrollTop = 36 * 12
      col(2).dispatchEvent(new Event('scroll'))
      await nextTick()
      await vi.advanceTimersByTimeAsync(30)
      expect((el('.u362-part[data-part="hour"]') as HTMLInputElement).value + ':' + (el('.u362-part[data-part="minute"]') as HTMLInputElement).value).toBe('00:01')
      // 120ms of stillness commits the settled row (once); the input re-reads the same
      // modelValue prop, so the preview text is the observable here.
      await vi.advanceTimersByTimeAsync(130)
      expect((el('.u362-part[data-part="hour"]') as HTMLInputElement).value + ':' + (el('.u362-part[data-part="minute"]') as HTMLInputElement).value).toBe('00:12')
      expect(w.emitted('update:modelValue')).toBeUndefined()

      // scrollend commits immediately.
      col(2).scrollTop = 36 * 15
      col(2).dispatchEvent(new Event('scroll'))
      col(2).dispatchEvent(new Event('scrollend'))
      await nextTick()
      expect((el('.u362-part[data-part="hour"]') as HTMLInputElement).value + ':' + (el('.u362-part[data-part="minute"]') as HTMLInputElement).value).toBe('00:15')

      col(2).scrollTop = 36 * 20
      col(2).dispatchEvent(new Event('scroll'))
      col(2).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await nextTick()
      expect(w.get('input').attributes('aria-expanded')).toBe('false')
      await vi.advanceTimersByTimeAsync(200)
      expect(w.get('input').attributes('aria-expanded')).toBe('false')
      expect(w.emitted('update:modelValue')).toBeUndefined()
    } finally {
      vi.useRealTimers()
    }
  })
})
