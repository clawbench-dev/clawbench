import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import zh from '@/i18n/locales/zh'

const apiGet = vi.hoisted(() => vi.fn())
const apiPost = vi.hoisted(() => vi.fn())

vi.mock('@/utils/api', () => ({ apiGet, apiPost }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: vi.fn() }) }))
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
})

afterEach(() => {
  wrappers.forEach(w => w.unmount())
  wrappers = []
})

describe('ConfigCenterSetting', () => {
  it('shows the center address, last sync time and version', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '2026-01-01T00:00:00Z', last_version: 7, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain('https://center.example')
    expect(wrapper.text()).toContain('2026-01-01T00:00:00Z')
    expect(wrapper.text()).toContain('7')
  })

  it('exposes sync readiness to the drawer footer', async () => {
    apiGet.mockResolvedValue({ url: 'https://center.example', last_sync_at: '', last_version: 7, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.vm.canSync).toBe(true)
  })

  it('does not allow syncing when no URL is configured', async () => {
    apiGet.mockResolvedValue({ url: '', last_sync_at: '', last_version: 0, last_error: '' })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.vm.canSync).toBe(false)
  })

  it('shows the error and blocks sync when loading status fails', async () => {
    apiGet.mockRejectedValueOnce(new Error('network down'))
    const wrapper = render()
    await flushPromises()
    expect(wrapper.text()).toContain('读取同步状态失败')
    expect(wrapper.vm.loadError).toContain('network down')
    expect(wrapper.vm.canSync).toBe(false)
  })
})
