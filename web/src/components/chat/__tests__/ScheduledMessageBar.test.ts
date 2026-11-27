import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import enLocale from '@/i18n/locales/en'
import ScheduledMessageBar from '../ScheduledMessageBar.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })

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

    const texts = wrapper.findAll('.scheduled-item-text').map(el => el.text())
    expect(texts).toEqual(['sooner one', 'later one'])
    // The count badge is only informative with more than one entry.
    expect(wrapper.find('.scheduled-bar-count').text()).toBe('2')
  })

  it('emits cancel for the clicked row', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const cancelBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.cancelSend')))!
    await cancelBtn.trigger('click')

    expect(wrapper.emitted('cancel')).toEqual([[1]])
  })

  it('emits reschedule with the picked instant', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')

    const input = wrapper.find('.scheduled-edit-input')
    expect(input.exists()).toBe(true)

    const picked = new Date(Date.now() + 3 * 60 * 60 * 1000)
    picked.setSeconds(0, 0)
    const pad = (n: number) => String(n).padStart(2, '0')
    await input.setValue(`${picked.getFullYear()}-${pad(picked.getMonth() + 1)}-${pad(picked.getDate())}`
      + `T${pad(picked.getHours())}:${pad(picked.getMinutes())}`)

    const saveBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.save')))!
    await saveBtn.trigger('click')

    const emitted = wrapper.emitted('reschedule')!
    expect(emitted).toHaveLength(1)
    expect(emitted[0][0]).toBe(1)
    expect(Math.abs(new Date(emitted[0][1] as string).getTime() - picked.getTime())).toBeLessThan(60 * 1000)
  })

  it('does not reschedule to a time in the past', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')

    const past = new Date(Date.now() - 3 * 60 * 60 * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    await wrapper.find('.scheduled-edit-input').setValue(
      `${past.getFullYear()}-${pad(past.getMonth() + 1)}-${pad(past.getDate())}`
      + `T${pad(past.getHours())}:${pad(past.getMinutes())}`,
    )
    const saveBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.save')))!
    await saveBtn.trigger('click')

    expect(wrapper.emitted('reschedule')).toBeUndefined()
  })

  it('shows how many attachments will be sent with it', async () => {
    const wrapper = mountBar([row({ files: [{ path: '/p/a.png' }, { path: '/p/b.png' }] })])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    // The files are stored server-side, so this count is the user's only
    // confirmation that they survived until the send time.
    expect(wrapper.find('.scheduled-item-files').text()).toContain('2')
  })

  it('explains why a past time was refused instead of silently ignoring it', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    const changeBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.changeTime')))!
    await changeBtn.trigger('click')

    const past = new Date(Date.now() - 3 * 60 * 60 * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    await wrapper.find('.scheduled-edit-input').setValue(
      `${past.getFullYear()}-${pad(past.getMonth() + 1)}-${pad(past.getDate())}`
      + `T${pad(past.getHours())}:${pad(past.getMinutes())}`,
    )
    const saveBtn = wrapper.findAll('.scheduled-action').find(b => b.text().includes(i18n.global.t('chat.schedule.save')))!
    await saveBtn.trigger('click')

    expect(wrapper.find('.scheduled-edit-error').text()).toBe(i18n.global.t('chat.schedule.inPast'))
  })

  it('offers the cross-session list while expanded', async () => {
    const wrapper = mountBar([row()])
    await wrapper.find('.scheduled-bar-header').trigger('click')

    await wrapper.find('.scheduled-bar-all').trigger('click')
    expect(wrapper.emitted('open-all')).toHaveLength(1)
  })
})
