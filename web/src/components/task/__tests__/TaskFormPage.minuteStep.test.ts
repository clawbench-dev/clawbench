import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { ref, nextTick } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import TaskFormPage from '../TaskFormPage.vue'

const formRef = ref({
  id: 0,
  name: 't',
  prompt: 'p',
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

async function mountPreset(label: string) {
  const wrapper = mount(TaskFormPage, {
    props: { mode: 'create' },
    global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en } })], stubs: { RefreshButton: true } },
    attachTo: document.body,
  })
  await flushPromises()
  const preset = wrapper.findAll('[data-role="preset"]').find((b) => b.text() === label)!
  await preset.trigger('click')
  await flushPromises()
  return wrapper
}

// The picker floats in a Teleported popup menu, so it is queried on document.
const panel = () => document.body.querySelector<HTMLElement>('.picker-panel')!
const drums = () => Array.from(panel().querySelectorAll<HTMLElement>('.u362-col'))
const preview = () => Array.from(panel().querySelectorAll<HTMLInputElement>('.u362-part')).map(i => i.value).join(':')
const ok = () => panel().querySelectorAll<HTMLButtonElement>('.picker-actions:last-child button')[1].click()
const wheel = (i: number, deltaY: number) =>
  drums()[i].dispatchEvent(new WheelEvent('wheel', { deltaY, cancelable: true }))

function state(wrapper: ReturnType<typeof mount>) {
  const s = (wrapper.vm as any).$.setupState
  return { hour: s.hour as number, minute: s.minute as number, cron: s.generatedCron as string, time: s.runTime as string, only: s.runMinute as string }
}

describe('TaskFormPage minute stepping', () => {
  beforeEach(() => {
    formRef.value.cronExpr = ''
    formRef.value.triggerMode = 'cron'
    apiGet.mockReset()
    apiGet.mockImplementation(() => Promise.resolve({ accounts: [] }))
  })
  afterEach(() => {
    document.body.replaceChildren()
    vi.restoreAllMocks()
  })

  it('steps the daily time one minute at a time and keeps HH:mm', async () => {
    const wrapper = await mountPreset('Daily')
    await nextTick()
    const initial = state(wrapper)
    expect(initial.time).toBe(`${String(initial.hour).padStart(2, '0')}:00`)
    expect(initial.cron).toBe(`00 ${String(initial.hour).padStart(2, '0')} * * *`)
    const h0 = initial.hour

    // Open the time popup (minute is the 3rd drum: period, hour, minute).
    await wrapper.find('.picker-field').trigger('click')
    await nextTick()
    expect(drums()).toHaveLength(3)

    // Minute 3 is selectable: the old 5-minute step list could never produce :03.
    drums()[2].querySelectorAll('li')[3].click()
    await nextTick()
    expect(preview()).toBe(`${String(h0).padStart(2, '0')}:03`)
    ok()
    await nextTick(); await nextTick()
    expect(state(wrapper)).toMatchObject({ time: `${String(h0).padStart(2, '0')}:03`, cron: `03 ${String(h0).padStart(2, '0')} * * *` })
  })

  it('maps the 12-hour period drum onto 00..23 and zero-pads the cron', async () => {
    const wrapper = await mountPreset('Daily')
    await nextTick()
    await wrapper.find('.picker-field').trigger('click')
    await nextTick()
    // 12 (index 11) in the AM period is hour 0; minute 0 gives "00 00 * * *".
    drums()[1].querySelectorAll('li')[11].click()
    drums()[0].querySelectorAll('li')[0].click()
    drums()[2].querySelectorAll('li')[0].click()
    await nextTick()
    ok()
    await nextTick(); await nextTick()
    expect(state(wrapper)).toMatchObject({ time: '00:00', hour: 0, minute: 0, cron: '00 00 * * *' })

    await wrapper.find('.picker-field').trigger('click')
    await nextTick()
    drums()[1].querySelectorAll('li')[11].click()
    drums()[0].querySelectorAll('li')[1].click()
    await nextTick()
    ok()
    await nextTick(); await nextTick()
    expect(state(wrapper)).toMatchObject({ time: '12:00', hour: 12, cron: '00 12 * * *' })
  })

  it('forwards runTime/runMinute setters for HH:mm, wrap-around and cron assembly', async () => {
    const wrapper = await mountPreset('Daily')
    await nextTick()
    const s = (wrapper.vm as any).$.setupState
    s.runTime = '00:00'
    await nextTick()
    expect(state(wrapper)).toMatchObject({ time: '00:00', cron: '00 00 * * *' })
    s.runTime = '23:59'
    await nextTick()
    expect(state(wrapper)).toMatchObject({ time: '23:59', cron: '59 23 * * *' })
    s.runMinute = '07'
    await nextTick()
    expect(state(wrapper)).toMatchObject({ time: '23:07', minute: 7, cron: '07 23 * * *' })
    expect(s.runTime).toBe('23:07')
  })

  it('lets the hourly preset pick any minute (00..59) and builds the cron', async () => {
    const wrapper = await mountPreset('Hourly')
    await nextTick()
    expect(state(wrapper)).toMatchObject({ only: '00', cron: '00 * * * *' })

    await wrapper.find('.picker-field').trigger('click')
    await nextTick()
    expect(drums()).toHaveLength(1)
    wheel(0, 120)
    wheel(0, 120)
    await nextTick()
    expect(preview()).toBe('02')
    ok()
    await nextTick(); await nextTick()
    expect(state(wrapper)).toMatchObject({ only: '02', minute: 2, cron: '02 * * * *' })
  })

  it('keeps weekly and monthly cron assembly on the exact minute', async () => {
    const weekly = await mountPreset('Weekly')
    await nextTick()
    const ws = (weekly.vm as any).$.setupState
    ws.runTime = '09:45'
    await nextTick()
    expect(state(weekly).cron).toBe('45 09 * * 1')

    const monthly = await mountPreset('Monthly')
    await nextTick()
    const s = (monthly.vm as any).$.setupState
    s.runTime = '06:30'
    await nextTick()
    expect(state(monthly).cron).toBe('30 06 1 * *')
    s.runMinute = '01'
    await nextTick()
    expect(state(monthly)).toMatchObject({ time: '06:01', cron: '01 06 1 * *' })
  })
})
