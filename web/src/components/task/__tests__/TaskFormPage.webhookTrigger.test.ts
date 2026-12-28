import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import TaskFormPage from '../TaskFormPage.vue'

const formRef = ref({
  id: 0,
  name: 'Webhook 任务',
  prompt: '处理这次请求',
  agentId: 'coder',
  cronExpr: '',
  triggerMode: 'webhook',
  webhookToken: '',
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
const apiPut = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPut: (...args: unknown[]) => apiPut(...args),
  apiPost: vi.fn(),
}))

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

function mountForm() {
  return mount(TaskFormPage, {
    props: { mode: 'create' },
    global: { plugins: [i18n], stubs: { RefreshButton: true } },
  })
}

describe('TaskFormPage webhook trigger', () => {
  beforeEach(() => {
    formRef.value.triggerMode = 'webhook'
    formRef.value.webhookToken = ''
    formRef.value.id = 0
    apiGet.mockReset()
    apiGet.mockResolvedValue({})
    apiPut.mockReset()
  })

  it('offers a Webhook trigger button and marks it active', async () => {
    const wrapper = mountForm()
    await flushPromises()
    const buttons = wrapper.findAll('.preset-btn')
    const webhookBtn = buttons.find((b) => b.text() === 'Webhook')
    expect(webhookBtn).toBeTruthy()
    expect(webhookBtn!.classes()).toContain('active')
  })

  it('shows a hint instead of a URL until the task has a token', async () => {
    const wrapper = mountForm()
    await flushPromises()
    expect(wrapper.find('.webhook-url-input').exists()).toBe(false)
    expect(wrapper.text()).toContain('The webhook URL appears here after you save the task.')
  })

  it('renders the full URL built from the token once present', async () => {
    formRef.value.webhookToken = 'abc123'
    const wrapper = mountForm()
    await flushPromises()
    const input = wrapper.find('.webhook-url-input')
    expect(input.exists()).toBe(true)
    expect((input.element as HTMLInputElement).value).toContain('/api/webhook/tasks/abc123')
  })

  it('regenerates the token through the task action endpoint', async () => {
    formRef.value.id = 7
    formRef.value.webhookToken = 'old-token'
    apiPut.mockResolvedValue({ ok: true, webhookToken: 'new-token' })
    const wrapper = mountForm()
    await flushPromises()

    const regenBtn = wrapper.findAll('.preset-btn').find((b) => b.text() === 'Regenerate')
    expect(regenBtn).toBeTruthy()
    await regenBtn!.trigger('click')
    await flushPromises()

    expect(apiPut).toHaveBeenCalledWith('/api/tasks/7', { action: 'regenerateWebhookToken' })
    expect(formRef.value.webhookToken).toBe('new-token')
  })
})
