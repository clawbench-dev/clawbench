import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import TaskFormPage from '../TaskFormPage.vue'

const formRef = ref({
  id: 0,
  name: '周任务',
  prompt: '每周整理一下',
  agentId: 'coder',
  cronExpr: '',
  triggerMode: 'cron',
  eventTypes: '',
  mailAccountId: 0,
  mailFolder: '',
  mailFrom: '',
  mailSubject: '',
  mailBody: '',
  mailHasAttachment: false,
  repeatMode: 'unlimited',
  maxRuns: 0,
  script: '',
  scriptTimeout: '',
})

vi.mock('@/composables/useTaskForm', () => ({
  useTaskForm: () => ({
    form: formRef,
    errors: ref({}),
    formError: ref(''),
    saving: ref(false),
    submit: vi.fn(),
    init: vi.fn(),
  }),
}))

vi.mock('@/utils/forgeApi', async () => {
  const actual = await vi.importActual<Record<string, unknown>>('@/utils/forgeApi')
  return { ...actual, fetchForgeBinding: vi.fn().mockResolvedValue({ binding: null }) }
})

const apiGet = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
}))

function makeI18n(locale: 'en' | 'zh') {
  return createI18n({ legacy: false, locale, messages: { en } })
}

async function mountAndPickWeekly(locale: 'en' | 'zh' = 'en') {
  const wrapper = mount(TaskFormPage, {
    props: { mode: 'create' },
    global: { plugins: [makeI18n(locale)], stubs: { RefreshButton: true } },
  })
  await flushPromises()
  const weekly = wrapper.findAll('[data-role="preset"]').find((b) => b.text() === 'Weekly')!
  await weekly.trigger('click')
  await flushPromises()
  return wrapper
}

describe('TaskFormPage weekly preset', () => {
  beforeEach(() => {
    formRef.value.triggerMode = 'cron'
    apiGet.mockReset()
    apiGet.mockImplementation(() => Promise.resolve({ accounts: [] }))
  })

  // A computed that feeds an array translation through t() gets the key back as
  // a string, and the v-for then renders one button per character
  // ("t a s k _ f o r m . w e e k d a y s"). The weekday row must be exactly
  // the seven localized day labels.
  it('renders seven weekday buttons with localized labels', async () => {
    const wrapper = await mountAndPickWeekly()
    const labels = wrapper.findAll('.weekday-btn').map((b) => b.text())
    expect(labels).toEqual(['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'])
    expect(wrapper.text()).not.toContain('task.form.weekdays')
  })

  it('defaults the active weekday to Monday', async () => {
    const wrapper = await mountAndPickWeekly()
    const active = wrapper.findAll('.weekday-btn').filter((b) => b.classes().includes('active'))
    expect(active).toHaveLength(1)
    expect(active[0].text()).toBe('Mon')
  })

  it('moves the active marker to the clicked weekday', async () => {
    const wrapper = await mountAndPickWeekly()
    const friday = wrapper.findAll('.weekday-btn').find((b) => b.text() === 'Fri')!
    await friday.trigger('click')
    const active = wrapper.findAll('.weekday-btn').filter((b) => b.classes().includes('active'))
    expect(active).toHaveLength(1)
    expect(active[0].text()).toBe('Fri')
  })

  // In the shipped bundle `@intlify/unplugin-vue-i18n` pre-compiles the locale
  // table, so array messages come back as node objects. A version that reads
  // them (through t() or tm()) renders `[object Object]` here while passing in
  // a plain test i18n — that is exactly how this bug reached production. The
  // labels must be independent of whatever the table holds.
  it('renders plain labels even when the message table is pre-compiled', async () => {
    // Same table as production, except the weekday entry is replaced by what
    // `@intlify/unplugin-vue-i18n` emits after compiling it at build time.
    const messages = {
      en: { ...en, task: { ...en.task, form: { ...en.task.form, weekdays: [{ t: 0 }, { t: 0 }] } } },
    }
    const wrapper = mount(TaskFormPage, {
      props: { mode: 'create' },
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages })], stubs: { RefreshButton: true } },
    })
    await flushPromises()
    const weekly = wrapper.findAll('[data-role="preset"]').find((b) => b.text() === 'Weekly')!
    await weekly.trigger('click')
    await flushPromises()
    const labels = wrapper.findAll('.weekday-btn').map((b) => b.text())
    expect(labels).toEqual(['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'])
    expect(wrapper.html()).not.toContain('[object Object]')
    expect(wrapper.html()).not.toContain('{"t":')
  })

  it('uses the Chinese weekday labels under the zh locale', async () => {
    const wrapper = mount(TaskFormPage, {
      props: { mode: 'create' },
      global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: en } })], stubs: { RefreshButton: true } },
    })
    await flushPromises()
    const weekly = wrapper.findAll('[data-role="preset"]').find((b) => b.text() === 'Weekly')!
    await weekly.trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.weekday-btn').map((b) => b.text())).toEqual(['日', '一', '二', '三', '四', '五', '六'])
  })
})
