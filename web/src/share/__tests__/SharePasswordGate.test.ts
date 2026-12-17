import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/share/ShareFitButton.vue', () => ({
  default: { name: 'ShareFitButton', template: '<div />' },
}))
vi.mock('@/share/ShareThemeButton.vue', () => ({
  default: { name: 'ShareThemeButton', template: '<div />' },
}))

import SharePasswordGate from '@/share/SharePasswordGate.vue'
import { setShareToken } from '@/share/shareMode'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      share: {
        password: {
          title: 'Access password required',
          desc: 'Protected',
          label: 'Access password',
          placeholder: 'Enter password',
          submit: 'Continue',
          submitting: 'Checking…',
          wrong: 'Incorrect access password',
          tooMany: 'Too many attempts',
          failed: 'Verification failed',
        },
      },
    },
  },
})

const originalFetch = globalThis.fetch

beforeEach(() => {
  setShareToken('tokpw')
})

afterEach(() => {
  globalThis.fetch = originalFetch
  setShareToken(null)
  vi.restoreAllMocks()
})

async function mountGate() {
  const wrapper = mount(SharePasswordGate, { global: { plugins: [i18n] } })
  await wrapper.find('[data-role="share-password"]').setValue('secret123')
  return wrapper
}

describe('SharePasswordGate', () => {
  it('posts the password to the unlock endpoint and emits unlocked on success', async () => {
    const fetchMock = vi.fn(async () => ({ ok: true, json: async () => ({ ok: true }) }) as Response)
    globalThis.fetch = fetchMock as unknown as typeof fetch

    const wrapper = await mountGate()
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/share/tokpw/unlock',
      expect.objectContaining({ method: 'POST', body: JSON.stringify({ password: 'secret123' }) }),
    )
    expect(wrapper.emitted('unlocked')).toHaveLength(1)
  })

  it('shows the server error message and does not emit unlocked on 401', async () => {
    globalThis.fetch = vi.fn(async () => ({
      ok: false,
      status: 401,
      json: async () => ({ error: 'Incorrect access password' }),
    })) as unknown as typeof fetch

    const wrapper = await mountGate()
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(wrapper.emitted('unlocked')).toBeUndefined()
    expect(wrapper.find('[data-role="share-password-error"]').text()).toContain(
      'Incorrect access password',
    )
  })
})
