import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick } from 'vue'
import SecretRequestDialog from '@/components/SecretRequestDialog.vue'
import {
  useSecretRequest,
  _resetSecretRequestForTesting,
  parseSecretRequest,
  type SecretRequest,
} from '@/composables/useSecretRequest'

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: defineComponent({
    name: 'ModalDialog',
    props: ['open', 'title', 'size', 'zIndex'],
    emits: ['close'],
    setup(props, { slots, emit }) {
      return () => h('div', { class: 'modal-stub', 'data-open': String(!!props.open) }, [
        typeof slots.default === 'function' ? slots.default() : null,
        typeof slots.footer === 'function' ? slots.footer() : null,
        h('button', { class: 'stub-close', onClick: () => emit('close') }),
      ])
    },
  }),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

const apiPostMock = vi.fn(async () => ({}))
vi.mock('@/utils/api', () => ({
  apiPost: (...args: unknown[]) => (apiPostMock as (...a: unknown[]) => Promise<unknown>)(...args),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      secretRequest: {
        title: 'Credential needed',
        intro: 'The AI needs this credential to continue.',
        nameLabel: 'Name',
        purposeLabel: 'Purpose',
        reasonLabel: 'Why now',
        valueLabel: 'Value',
        placeholder: 'Paste it',
        toggle: 'Show or hide the value',
        save: 'Save',
        cancel: 'Decline',
        valueRequired: 'Enter a value',
        countdown: 'Closing in {seconds}s',
        expired: 'Timed out — closed',
        saveFailed: 'Could not save: {error}',
        cancelFailed: 'The decline did not reach the server',
      },
    },
  },
})

function req(over: Partial<SecretRequest> = {}): SecretRequest {
  return {
    id: 's1',
    name: 'OPENAI_API_KEY',
    description: 'Call OpenAI',
    reason: 'Need it for the request',
    expires_at: Date.now() + 60000,
    ...over,
  }
}

function mountDialog() {
  return mount(SecretRequestDialog, { global: { plugins: [i18n] } })
}

describe('useSecretRequest.parseSecretRequest', () => {
  it('requires id and name', () => {
    expect(parseSecretRequest(null)).toBeNull()
    expect(parseSecretRequest({ id: 'a' })).toBeNull()
    expect(parseSecretRequest({ id: 'a', name: 'KEY', description: 'd', reason: 'r', expires_at: 1 })).toMatchObject({
      id: 'a', name: 'KEY', description: 'd', reason: 'r', expires_at: 1,
    })
  })
})

describe('SecretRequestDialog', () => {
  beforeEach(() => {
    _resetSecretRequestForTesting()
    toastShow.mockReset()
    apiPostMock.mockReset()
    apiPostMock.mockResolvedValue({ ok: true })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows the requested credential metadata and saves the typed value', async () => {
    const { enqueue, queue } = useSecretRequest()
    enqueue(req())
    const wrapper = mountDialog()
    await nextTick()
    expect(wrapper.find('.modal-stub').attributes('data-open')).toBe('true')
    expect(wrapper.text()).toContain('OPENAI_API_KEY')
    expect(wrapper.text()).toContain('Call OpenAI')
    expect(wrapper.text()).toContain('Need it for the request')

    await wrapper.find('#secret-request-value').setValue('sk-secret-123456')
    await wrapper.find('.fbtn-primary').trigger('click')
    await nextTick()
    await nextTick()

    expect(apiPostMock).toHaveBeenCalledWith('/api/secrets/request/respond', {
      id: 's1',
      save: true,
      value: 'sk-secret-123456',
    })
    expect(queue.value).toHaveLength(0)
  })

  it('requires a value before saving', async () => {
    const { enqueue, queue } = useSecretRequest()
    enqueue(req())
    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.fbtn-primary').trigger('click')
    await nextTick()
    expect(apiPostMock).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Enter a value')
    expect(queue.value).toHaveLength(1)
  })

  it('keeps the card open and shows the error when saving fails', async () => {
    apiPostMock.mockRejectedValueOnce(new Error('这个凭证名已经存在'))
    const { enqueue, queue } = useSecretRequest()
    enqueue(req())
    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('#secret-request-value').setValue('secret')
    await wrapper.find('.fbtn-primary').trigger('click')
    await nextTick()
    await nextTick()
    expect(wrapper.text()).toContain('这个凭证名已经存在')
    expect(queue.value).toHaveLength(1)
  })

  it('treats a 404 on save as expired and closes the card', async () => {
    const err = Object.assign(new Error('Not found'), { status: 404 })
    apiPostMock.mockRejectedValueOnce(err)
    const { enqueue, queue } = useSecretRequest()
    enqueue(req())
    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('#secret-request-value').setValue('secret')
    await wrapper.find('.fbtn-primary').trigger('click')
    await nextTick()
    await nextTick()
    expect(queue.value).toHaveLength(0)
    expect(wrapper.text()).not.toContain('Not found')
  })

  it('decline and close send save:false and remove the card', async () => {
    const { enqueue, queue } = useSecretRequest()
    enqueue(req())
    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.fbtn:not(.fbtn-primary)').trigger('click')
    await nextTick()
    expect(apiPostMock).toHaveBeenCalledWith('/api/secrets/request/respond', { id: 's1', save: false })
    expect(queue.value).toHaveLength(0)
  })

  it('closing an expired request removes it without a request', async () => {
    const { enqueue, queue, close } = useSecretRequest()
    enqueue(req({ id: 's2' }))
    const wrapper = mountDialog()
    await nextTick()
    close('s2')
    await nextTick()
    expect(queue.value).toHaveLength(0)
    expect(wrapper.find('.modal-stub').attributes('data-open')).toBe('false')
    expect(apiPostMock).not.toHaveBeenCalled()
  })

  it('countdown reaching zero closes the card locally', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-16T10:00:00Z'))
    const { enqueue, queue } = useSecretRequest()
    enqueue(req({ expires_at: Date.now() + 1500 }))
    mountDialog()
    await nextTick()
    await vi.advanceTimersByTimeAsync(2000)
    expect(queue.value).toHaveLength(0)
    expect(apiPostMock).not.toHaveBeenCalled()
  })
})
