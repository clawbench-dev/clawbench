import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import AgentQRLoginDialog from '@/components/AgentQRLoginDialog.vue'

/**
 * The dialog is a thin view over `useAgentQRLogin`: the interesting contract is
 * "each state renders the right message and the right footer buttons", because
 * a missing retry button strands the user on an expired code with no way back.
 */

const state = ref('starting')
const image = ref('')
const message = ref('')
const error = ref('')
const starting = ref(false)
const start = vi.fn(async () => {})

vi.mock('@/composables/useAgentQRLogin', () => ({
  useAgentQRLogin: () => ({ state, image, message, error, starting, start }),
}))

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open', 'title', 'zIndex', 'size'],
    emits: ['close'],
    template: '<div class="modal-stub"><slot /><slot name="footer" /></div>',
  },
}))

vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { name: 'LoadingIndicator', template: '<span class="loading-stub" />' },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      agentQRLogin: {
        title: 'Sign in to {name}',
        hint: 'Scan this code with the phone app.',
        imageAlt: 'QR code',
        preparing: 'Preparing the code…',
        waiting: 'Waiting for the scan',
        success: 'Signed in',
        expired: 'The code expired',
        failed: 'Sign-in failed',
        retry: 'Try again',
      },
      common: { cancel: 'Cancel', close: 'Close' },
    },
  },
})

function mountDialog() {
  return mount(AgentQRLoginDialog, {
    props: { backendId: 'doubao', backendName: 'Doubao' },
    global: { plugins: [i18n] },
  })
}

describe('AgentQRLoginDialog', () => {
  beforeEach(() => {
    state.value = 'starting'
    image.value = ''
    message.value = ''
    error.value = ''
    starting.value = false
    start.mockClear()
  })

  it('starts the sign-in on mount and shows a placeholder until the image arrives', () => {
    const w = mountDialog()
    expect(start).toHaveBeenCalledTimes(1)
    expect(w.find('.qr-login__image').exists()).toBe(false)
    expect(w.text()).toContain('Preparing the code')
  })

  it('renders the QR image once it is available', () => {
    state.value = 'waiting'
    image.value = 'data:image/png;base64,AAA'
    const w = mountDialog()
    expect(w.find('.qr-login__image').attributes('src')).toBe('data:image/png;base64,AAA')
    expect(w.text()).toContain('Waiting for the scan')
  })

  it('shows success and turns the footer button into Close', () => {
    state.value = 'success'
    const w = mountDialog()
    expect(w.text()).toContain('Signed in')
    expect(w.findAll('button')[0].text()).toBe('Close')
    expect(w.findAll('button')).toHaveLength(1)
  })

  it('offers a retry after a failure and passes the reason through', () => {
    state.value = 'failed'
    message.value = 'no network'
    const w = mountDialog()
    expect(w.text()).toContain('no network')
    const retry = w.findAll('button').at(1)
    expect(retry?.text()).toBe('Try again')
    retry?.trigger('click')
    expect(start).toHaveBeenCalledTimes(2) // once on mount, once on retry
  })

  it('disables retry while a new attempt is starting', () => {
    state.value = 'expired'
    starting.value = true
    const w = mountDialog()
    const retry = w.findAll('button').at(1)
    expect(retry?.attributes('disabled')).toBeDefined()
  })

  it('emits close from the cancel button', async () => {
    const w = mountDialog()
    await w.findAll('button')[0].trigger('click')
    expect(w.emitted('close')).toHaveLength(1)
  })

  it('emits success when the scan lands after the dialog opened', async () => {
    const w = mountDialog()
    state.value = 'success'
    await w.vm.$nextTick()
    expect(w.emitted('success')).toHaveLength(1)
  })
})
