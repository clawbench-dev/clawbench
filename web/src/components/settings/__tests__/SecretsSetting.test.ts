import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import SecretsSetting from '../SecretsSetting.vue'

interface SecretMeta { name: string; description: string; updatedAt: string }

let list: SecretMeta[] = []

const apiGet = vi.fn(async () => ({ secrets: list.map(s => ({ ...s })) }))
const apiPost = vi.fn(async (_url: string, body: any) => {
  const meta = { name: body.name, description: body.description, updatedAt: '2026-12-16 14:32:00' }
  list.push(meta)
  return meta
})
const apiPut = vi.fn(async (url: string, body: any) => {
  const oldName = decodeURIComponent(url.split('/').pop()!)
  const item = list.find(s => s.name === oldName)!
  item.name = body.name
  item.description = body.description
  item.updatedAt = '2026-12-16 15:00:00'
  return item
})
const apiDelete = vi.fn(async (url: string) => {
  const name = decodeURIComponent(url.split('/').pop()!)
  list = list.filter(s => s.name !== name)
  return { success: true }
})

vi.mock('@/utils/api', () => ({
  apiGet: (...args: any[]) => (apiGet as any)(...args),
  apiPost: (...args: any[]) => (apiPost as any)(...args),
  apiPut: (...args: any[]) => (apiPut as any)(...args),
  apiDelete: (...args: any[]) => (apiDelete as any)(...args),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

const ModalDialogStub = {
  name: 'ModalDialog',
  props: ['open', 'title'],
  emits: ['close'],
  template: '<div v-if="open" class="modal-stub"><div class="modal-title">{{ title }}</div><slot /><slot name="footer" /></div>',
}

function mountSetting() {
  return mount(SecretsSetting, {
    global: {
      plugins: [i18n],
      stubs: {
        ModalDialog: ModalDialogStub,
        SettingsCard: { template: '<div class="card-stub"><slot /></div>' },
      },
    },
  })
}

describe('SecretsSetting', () => {
  beforeEach(() => {
    list = [
      { name: 'OPENAI_API_KEY', description: 'Call OpenAI', updatedAt: '2026-12-16 14:32:00' },
      { name: 'DB_PASSWORD', description: 'Prod read-only', updatedAt: '2026-12-14 09:08:00' },
    ]
    apiGet.mockClear()
    apiPost.mockClear()
    apiPut.mockClear()
    apiDelete.mockClear()
    toastShow.mockClear()
  })

  it('lists credential metadata without any value field', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    expect(apiGet).toHaveBeenCalledWith('/api/secrets')
    const rows = wrapper.findAll('.secret-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('OPENAI_API_KEY')
    expect(rows[0].text()).toContain('Call OpenAI')
    expect(rows[0].text()).not.toContain('value')
  })

  it('shows the empty state with an add button', async () => {
    list = []
    const wrapper = mountSetting()
    await flushPromises()
    expect(wrapper.find('.secrets-empty').exists()).toBe(true)
    await wrapper.find('[data-secrets-empty-add]').trigger('click')
    expect(wrapper.find('.modal-title').text()).toBe('Add credential')
  })

  it('validates add form before calling the API', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.find('[data-secrets-add]').trigger('click')

    // Invalid characters are rejected (input is uppercased on the way in).
    await wrapper.find('#secret-name-input').setValue('bad-name')
    await wrapper.find('#secret-value-input').setValue('some-value')
    await wrapper.find('[data-secrets-save]').trigger('click')
    expect(apiPost).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Use uppercase letters, digits and underscores only')

    // Reserved environment names are rejected too.
    await wrapper.find('#secret-name-input').setValue('path')
    await wrapper.find('[data-secrets-save]').trigger('click')
    expect(apiPost).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('system environment variable')

    // Empty value is rejected.
    await wrapper.find('#secret-name-input').setValue('new_key')
    await wrapper.find('#secret-value-input').setValue('')
    await wrapper.find('[data-secrets-save]').trigger('click')
    expect(apiPost).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Enter a value')

    // Valid input posts and reloads.
    await wrapper.find('#secret-desc-input').setValue('Test purpose')
    await wrapper.find('#secret-value-input').setValue('secret-value')
    await wrapper.find('[data-secrets-save]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/secrets', {
      name: 'NEW_KEY',
      description: 'Test purpose',
      value: 'secret-value',
    })
    expect(wrapper.findAll('.secret-row')).toHaveLength(3)
  })

  it('edits name/description and leaves the value unchanged when blank', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.findAll('[data-secret-edit]')[0].trigger('click')
    expect(wrapper.find('.modal-title').text()).toBe('Edit credential')
    await wrapper.find('#secret-name-input').setValue('renamed_key')
    await wrapper.find('#secret-desc-input').setValue('Updated purpose')
    await wrapper.find('[data-secrets-save]').trigger('click')
    await flushPromises()
    expect(apiPut).toHaveBeenCalledWith('/api/secrets/OPENAI_API_KEY', {
      name: 'RENAMED_KEY',
      description: 'Updated purpose',
      value: '',
    })
    expect(wrapper.text()).toContain('RENAMED_KEY')
    expect(wrapper.text()).not.toContain('OPENAI_API_KEY')
  })

  it('sends a new value when resetting it', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.findAll('.secret-row')[0].trigger('click')
    await wrapper.find('#secret-value-input').setValue('new-secret')
    await wrapper.find('[data-secrets-save]').trigger('click')
    await flushPromises()
    expect(apiPut).toHaveBeenCalledWith('/api/secrets/OPENAI_API_KEY', {
      name: 'OPENAI_API_KEY',
      description: 'Call OpenAI',
      value: 'new-secret',
    })
  })

  it('asks for confirmation before deleting and reloads afterwards', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.findAll('[data-secret-delete]')[0].trigger('click')
    expect(wrapper.find('.modal-title').text()).toBe('Delete credential')
    expect(wrapper.text()).toContain('OPENAI_API_KEY')
    expect(apiDelete).not.toHaveBeenCalled()
    await wrapper.find('[data-secrets-confirm-delete]').trigger('click')
    await flushPromises()
    expect(apiDelete).toHaveBeenCalledWith('/api/secrets/OPENAI_API_KEY')
    expect(wrapper.findAll('.secret-row')).toHaveLength(1)
  })
})
