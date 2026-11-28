import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import enLocale from '@/i18n/locales/en'
import ScheduledMessageBar from '../ScheduledMessageBar.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })

/** The picker is teleported to <body>, so it is not inside the wrapper. */
const bodyEl = (sel: string) => document.body.querySelector(sel) as HTMLElement | null

// Teleported panels survive an unmounted wrapper, so a leftover picker from the
// previous case would answer the next case's querySelector.
afterEach(() => { document.body.innerHTML = '' })

const row = (overrides = {}) => ({
  id: 1,
  sessionId: 's1',
  text: 'run a review at off-peak',
  sendAt: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
  status: 'pending',
  ...overrides,
})

function mountBar(messages) {
  return mount(ScheduledMessageBar, {
    props: { messages },
    global: { plugins: [i18n] },
  })
}

describe('ScheduledMessageBar', () => {
  it('renders nothing when no message is waiting', () => {
    const wrapper = mountBar([])
    expect(wrapper.find('.scheduled-bar').exists()).toBe(false)
  })

  it('shows the next send time in the collapsed header', () => {
    const wrapper = mountBar([row()])
    const preview = wrapper.find('.scheduled-bar-preview')
    expect(preview.exists()).toBe(true)
    expect(preview.text()).toContain('run a review at off-peak')
  })

  it('expands into one row per message, ordered by send time', async () => {
    const later = row({ id: 2, text: 'later one', sendAt: new Date(Date.now() + 5 * 60 * 60 * 1000).toISOString() })
    const sooner = row({ id: 1, text: 'sooner one', sendAt: new Date(Date.now() + 60 * 60 * 1000).toISOString() })
    const wrapper = mountBar([later, sooner])

    await wrapper.find('.scheduled-bar-header').trigger('click')

    const texts = wrapper.findAll('.scheduled-bar-text').map(el => el.text())
    expect(texts).toEqual(['sooner one', 'later one'])
    // The count badge is only informative with more than one entry.
    expect(wrapper.find('.scheduled-bar-count').text()).toBe('2')
  })

  it('emits cancel for the clicked row', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const cancelBtn = wrapper.find('.scheduled-bar-remove')
    await cancelBtn.trigger('click')

    expect(wrapper.emitted('cancel')).toEqual([[1]])
  })

  it('opens the picker with the delay the message was created with', async () => {
    const created = new Date(Date.now() - 5 * 60 * 1000)
    const sendAt = new Date(created.getTime() + 30 * 60 * 1000)
    const wrapper = mountBar([row({ createdAt: created.toISOString(), sendAt: sendAt.toISOString() })])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-bar-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')
    await nextTick()
    await nextTick()

    // "30 分钟" is what the user typed the first time, so a small adjustment is
    // one edit rather than retyping the whole thing.
    const amount = bodyEl('.schedule-amount') as HTMLInputElement
    expect(amount).not.toBeNull()
    expect(amount.value).toBe('30')
    expect((bodyEl('.schedule-unit') as HTMLSelectElement).value).toBe('minute')
  })

  it('reschedules from the picker', async () => {
    const created = new Date(Date.now() - 5 * 60 * 1000)
    const sendAt = new Date(created.getTime() + 30 * 60 * 1000)
    const wrapper = mountBar([row({ createdAt: created.toISOString(), sendAt: sendAt.toISOString() })])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-bar-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')
    await nextTick()
    await nextTick()

    const amount = bodyEl('.schedule-amount') as HTMLInputElement
    amount.value = '45'
    amount.dispatchEvent(new Event('input'))
    await nextTick()

    const before = Date.now()
    ;(bodyEl('.schedule-btn.primary') as HTMLButtonElement).click()
    await nextTick()

    const emitted = wrapper.emitted('reschedule')!
    expect(emitted).toHaveLength(1)
    expect(emitted[0][0]).toBe(1)
    const picked = new Date(emitted[0][1] as string).getTime()
    expect(picked - before).toBeGreaterThan(44 * 60 * 1000)
    expect(picked - before).toBeLessThan(46 * 60 * 1000)
  })

  it('falls back to the absolute time when the delay does not divide evenly', async () => {
    // 3 天 5 小时 20 分: no day/hour/minute divides it, so "4640 分钟" would be
    // nonsense — the picker must open on the exact instant instead.
    const sendAt = new Date(Date.now() + (3 * 24 * 60 + 5 * 60 + 20) * 60 * 1000)
    const created = new Date(sendAt.getTime() - (3 * 24 * 60 + 5 * 60 + 20) * 60 * 1000 + 7 * 1000)
    const wrapper = mountBar([row({ createdAt: created.toISOString(), sendAt: sendAt.toISOString() })])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-bar-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')
    await nextTick()
    await nextTick()

    expect(bodyEl('.schedule-amount')).toBeNull()
    expect(bodyEl('.schedule-input')).not.toBeNull()
  })

  it('refuses a past absolute time in the picker', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-bar-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')
    await nextTick()
    await nextTick()

    const tabs = document.body.querySelectorAll('.schedule-tab')
    ;(tabs[1] as HTMLButtonElement).click()
    await nextTick()

    const past = new Date(Date.now() - 2 * 60 * 60 * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    const input = bodyEl('.schedule-input') as HTMLInputElement
    input.value = `${past.getFullYear()}-${pad(past.getMonth() + 1)}-${pad(past.getDate())}`
      + `T${pad(past.getHours())}:${pad(past.getMinutes())}`
    input.dispatchEvent(new Event('input'))
    await nextTick()

    ;(bodyEl('.schedule-btn.primary') as HTMLButtonElement).click()
    await nextTick()

    expect(wrapper.emitted('reschedule')).toBeUndefined()
    expect(bodyEl('.schedule-error')?.textContent).toBe(i18n.global.t('chat.schedule.inPast'))
  })

  it('renders the stored attachments on the row', async () => {
    const wrapper = mountBar([row({ files: [{ path: '/p/a.png' }, { path: '/p/b.png' }] })])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    // The files are stored server-side, so seeing them is the user's only
    // confirmation that they survived until the send time.
    const tags = wrapper.find('.scheduled-bar-files .chat-attachment-tags')
    expect(tags.exists()).toBe(true)
    expect(tags.element.children.length).toBe(2)
  })

  it('opens the editor when the row text is clicked', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    await wrapper.find('.scheduled-bar-text').trigger('click')
    expect(wrapper.emitted('edit')).toEqual([[1]])
  })
})
