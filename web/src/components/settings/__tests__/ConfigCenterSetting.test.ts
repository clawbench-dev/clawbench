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

import ConfigCenterSetting from '../ConfigCenterSetting.vue'

let wrappers: VueWrapper[] = []
function render() {
  const wrapper = mount(ConfigCenterSetting)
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

describe('ConfigCenterSetting', () => {
  it('loads status and enables sync when a URL is configured', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '2026-01-01T00:00:00Z', last_version: 7, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain('https://center.example')
    expect(wrapper.text()).toContain('2026-01-01T00:00:00Z')
    expect(wrapper.text()).toContain('7')
    const btn = wrapper.get('[data-action="config-center-sync"]')
    expect((btn.element as HTMLButtonElement).disabled).toBe(false)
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

  it('shows a retry state when loading status fails', async () => {
    apiGet.mockRejectedValueOnce(new Error('network down'))
    apiGet.mockResolvedValueOnce({ url: 'https://center.example', last_sync_at: '', last_version: 3, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain('读取同步状态失败')
    expect((wrapper.get('[data-action="config-center-sync"]').element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('[data-action="config-center-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('https://center.example')
  })
})
