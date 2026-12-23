import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import SecretsSetting from '../SecretsSetting.vue'

interface SecretMeta { name: string; description: string; updatedAt: string }

let list: SecretMeta[] = []

const apiGet = vi.fn(async () => ({ secrets: list.map(s => ({ ...s })) }))
const apiPost = vi.fn(async (url: string, body: any) => {
  if (url === '/api/secrets/rotate-key') {
    return { rotated: list.length }
  }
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

// Deleting a credential asks through the shared confirm dialog.
const dialogConfirm = vi.fn()
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: (...args: unknown[]) => dialogConfirm(...args) }),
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
    dialogConfirm.mockReset()
    dialogConfirm.mockResolvedValue(true)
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

  it('asks for confirmation through the shared dialog before deleting', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.findAll('[data-secret-delete]')[0].trigger('click')
    await flushPromises()

    expect(dialogConfirm).toHaveBeenCalledTimes(1)
    const [message, opts] = dialogConfirm.mock.calls[0]
    expect(message).toContain('OPENAI_API_KEY')
    expect(opts).toEqual(expect.objectContaining({
      title: 'Delete credential',
      confirmText: 'Delete',
      dangerous: true,
    }))
    expect(apiDelete).toHaveBeenCalledWith('/api/secrets/OPENAI_API_KEY')
    expect(wrapper.findAll('.secret-row')).toHaveLength(1)
  })

  it('keeps the credential when the confirmation is declined', async () => {
    dialogConfirm.mockResolvedValue(false)
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.findAll('[data-secret-delete]')[0].trigger('click')
    await flushPromises()

    expect(dialogConfirm).toHaveBeenCalledTimes(1)
    expect(apiDelete).not.toHaveBeenCalled()
    expect(wrapper.findAll('.secret-row')).toHaveLength(2)
  })

  it('rotates the master key only after the confirmation', async () => {
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.find('[data-secrets-rotate-key]').trigger('click')
    await flushPromises()

    const [message, opts] = dialogConfirm.mock.calls[0]
    expect(message).toContain('new master key')
    expect(opts).toEqual(expect.objectContaining({
      title: 'Rotate master key',
      confirmText: 'Rotate master key',
      dangerous: true,
    }))
    expect(apiPost).toHaveBeenCalledWith('/api/secrets/rotate-key', {})
    expect(toastShow).toHaveBeenCalledWith('Master key rotated; 2 credentials re-encrypted')
  })

  it('does not rotate when the confirmation is declined', async () => {
    dialogConfirm.mockResolvedValue(false)
    const wrapper = mountSetting()
    await flushPromises()
    await wrapper.find('[data-secrets-rotate-key]').trigger('click')
    await flushPromises()

    expect(dialogConfirm).toHaveBeenCalledTimes(1)
    expect(apiPost).not.toHaveBeenCalled()
  })
})
