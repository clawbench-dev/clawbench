import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import zh from '@/i18n/locales/zh'

const apiGet = vi.hoisted(() => vi.fn())
const apiPost = vi.hoisted(() => vi.fn())
const toastShow = vi.hoisted(() => vi.fn())

vi.mock('@/utils/api', () => ({ apiGet, apiPost }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        let value = key.split('.').reduce<unknown>((cur, part) =>
          cur && typeof cur === 'object' ? (cur as Record<string, unknown>)[part] : undefined, zh) ?? key
        if (typeof value === 'string' && params) {
          for (const [k, v] of Object.entries(params)) value = value.replace(`{${k}}`, String(v))
        }
        return String(value)
      },
    }),
  }
})

// BottomSheet teleports to body; a plain wrapper keeps the drawer's own
// content (including the footer slot) in the component tree for assertions.
const BottomSheetStub = {
  name: 'BottomSheet',
  props: ['open', 'title'],
  template: '<div class="sheet-stub"><slot /><slot name="footer" /></div>',
}

import ConfigCenterDrawer from '../ConfigCenterDrawer.vue'

let wrappers: VueWrapper[] = []
function render(open = true) {
  const wrapper = mount(ConfigCenterDrawer, {
    props: { open },
    global: { stubs: { BottomSheet: BottomSheetStub } },
  })
  wrappers.push(wrapper)
  return wrapper
}

beforeEach(() => {
  apiGet.mockReset()
  apiPost.mockReset()
  toastShow.mockReset()
})

afterEach(() => {
  wrappers.forEach(w => w.unmount())
  wrappers = []
})

describe('ConfigCenterDrawer', () => {
  it('puts the sync button in the footer and enables it once a URL is configured', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '', last_version: 7, last_error: '' })
    const wrapper = render()
    await flushPromises()
    const btn = wrapper.get('[data-action="config-center-sync"]')
    expect((btn.element as HTMLButtonElement).disabled).toBe(false)
    expect(wrapper.get('[data-action="config-center-done"]').text()).toBe('完成')
  })

  it('disables sync while no URL is configured', async () => {
    apiGet.mockResolvedValue({ url: '', last_sync_at: '', last_version: 0, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect((wrapper.get('[data-action="config-center-sync"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('shows the server message when sync fails and reloads status', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '', last_version: 1, last_error: 'boom' })
    const err = Object.assign(new Error('invalid_config'), { serverMessage: '配置内容不合法：unknown key' })
    apiPost.mockRejectedValue(err)
    const wrapper = render()
    await flushPromises()
    await wrapper.get('[data-action="config-center-sync"]').trigger('click')
    await flushPromises()
    expect(toastShow).toHaveBeenCalledWith('配置内容不合法：unknown key', expect.objectContaining({ type: 'error' }))
    expect(apiGet).toHaveBeenCalledTimes(2)
  })

  it('shows a restart hint after a successful sync that requires restart', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '', last_version: 1, last_error: '' })
    apiPost.mockResolvedValue({ changed: true, version: 2, restart_required: true })
    const wrapper = render()
    await flushPromises()
    await wrapper.get('[data-action="config-center-sync"]').trigger('click')
    await flushPromises()
    expect(toastShow).toHaveBeenCalledWith(
      expect.stringContaining('部分设置需重启后生效'),
      expect.objectContaining({ type: 'success' }),
    )
  })

  it('replaces sync with a retry button when loading status fails', async () => {
    apiGet.mockRejectedValueOnce(new Error('network down'))
    apiGet.mockResolvedValueOnce({ url: 'https://center.example', last_sync_at: '', last_version: 3, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain('读取同步状态失败')
    expect(wrapper.find('[data-action="config-center-sync"]').exists()).toBe(false)
    await wrapper.get('[data-action="config-center-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('https://center.example')
    expect(wrapper.find('[data-action="config-center-sync"]').exists()).toBe(true)
  })

  it('closes from the footer', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '', last_version: 1, last_error: '' })
    const wrapper = render()
    await flushPromises()
    await wrapper.get('[data-action="config-center-done"]').trigger('click')
    expect(wrapper.emitted('close')).toBeTruthy()
  })
})
