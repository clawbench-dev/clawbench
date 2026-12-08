import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import FeishuLoginPanel from '@/components/settings/FeishuLoginPanel.vue'
import zh from '@/i18n/locales/zh'

const apiGet = vi.fn()
const apiPost = vi.fn()
const apiDelete = vi.fn()
const loadConfig = vi.fn()
const serverConfig = ref<Record<string, unknown>>({})

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
  apiDelete: (...args: unknown[]) => apiDelete(...args),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    loadConfig: (...args: unknown[]) => loadConfig(...args),
    serverConfig,
  }),
}))

const toDataURL = vi.fn().mockResolvedValue('data:image/png;base64,QR')
vi.mock('qrcode', () => ({
  default: { toDataURL: (...args: unknown[]) => toDataURL(...args) },
  toDataURL: (...args: unknown[]) => toDataURL(...args),
}))

vi.mock('lucide-vue-next', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>()
  const stub = { template: '<span />' }
  return { ...actual, AlertCircle: stub, Check: stub, QrCode: stub }
})

vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { template: '<span class="loading-stub" />' },
}))

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh } })

function mountPanel() {
  return mount(FeishuLoginPanel, { global: { plugins: [i18n] } })
}

function loginView(over: Record<string, unknown> = {}) {
  return {
    login_id: 'fl-1',
    state: 'waiting',
    qr_url: 'https://open.feishu.cn/page/launcher?user_code=ABCD-1234',
    message: '',
    error: '',
    expires_at: 0,
    ...over,
  }
}

/** Clicks the first button whose text contains `label`. */
async function clickButton(wrapper: ReturnType<typeof mountPanel>, label: string) {
  const btn = wrapper.findAll('button').find(b => b.text().includes(label))
  expect(btn, `button "${label}" not found`).toBeDefined()
  await btn!.trigger('click')
  await flushPromises()
}

beforeEach(() => {
  apiGet.mockReset()
  apiPost.mockReset()
  apiDelete.mockReset()
  apiDelete.mockResolvedValue({})
  loadConfig.mockReset()
  loadConfig.mockResolvedValue(undefined)
  // A loaded config with no Feishu setup: the panel is idle and does not need
  // to re-fetch on mount (SettingsPage already did).
  serverConfig.value = { push_mode: 'native' }
  toDataURL.mockClear()
  toDataURL.mockResolvedValue('data:image/png;base64,QR')
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('FeishuLoginPanel', () => {
  it('offers the scan button when nothing is configured', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.feishuLogin.notStarted)
    expect(wrapper.text()).not.toContain(zh.settings.items.feishuLogin.connected)
  })

  it('shows the saved app when credentials are already in the config', async () => {
    serverConfig.value = {
      push_mode: 'native',
      feishu: { app_id: 'cli_existing', app_secret: '***' },
    }
    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.feishuLogin.connected)
    expect(wrapper.text()).toContain('cli_existing')
    // The secret must never be rendered, even though the config carries it.
    expect(wrapper.text()).not.toContain('***')
  })

  it('does not require push_mode=feishu to show a saved setup', async () => {
    // A scan only fills credentials; it deliberately does not switch the
    // channel. Hiding the setup in that state would look like it was lost.
    serverConfig.value = {
      push_mode: 'native',
      feishu: { app_id: 'cli_saved', app_secret: 's' },
    }
    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.text()).toContain('cli_saved')
  })

  it('starts a scan and renders the QR code', async () => {
    apiPost.mockResolvedValue(loginView())
    const wrapper = mountPanel()
    await flushPromises()

    await clickButton(wrapper, zh.settings.items.feishuLogin.start)

    expect(apiPost).toHaveBeenCalledWith('/api/push/feishu/login', {}, expect.anything())
    expect(wrapper.text()).toContain(zh.settings.items.feishuLogin.scanHint)
    expect(wrapper.find('img').attributes('src')).toBe('data:image/png;base64,QR')
  })

  it('reloads the config once the scan succeeds', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet.mockResolvedValue(loginView({ state: 'success' }))
    const wrapper = mountPanel()
    await flushPromises()
    loadConfig.mockClear()

    await clickButton(wrapper, zh.settings.items.feishuLogin.start)
    await vi.advanceTimersByTimeAsync(2100)
    await flushPromises()

    expect(apiGet).toHaveBeenCalledWith(
      '/api/push/feishu/login?id=fl-1',
      expect.anything(),
    )
    expect(loadConfig).toHaveBeenCalled()
  })

  it('shows the server explanation when the scan fails', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet.mockResolvedValue(loginView({
      state: 'failed',
      message: '手机上取消了创建',
      error: 'CHANNEL_SETUP_DENIED',
    }))
    const wrapper = mountPanel()
    await flushPromises()

    await clickButton(wrapper, zh.settings.items.feishuLogin.start)
    await vi.advanceTimersByTimeAsync(2100)
    await flushPromises()

    expect(wrapper.text()).toContain('手机上取消了创建')
  })

  it('cancels the session and tells the server', async () => {
    apiPost.mockResolvedValue(loginView())
    const wrapper = mountPanel()
    await flushPromises()

    await clickButton(wrapper, zh.settings.items.feishuLogin.start)
    await clickButton(wrapper, zh.settings.items.feishuLogin.cancel)

    expect(apiDelete).toHaveBeenCalledWith(
      '/api/push/feishu/login?id=fl-1',
      expect.anything(),
    )
    expect(wrapper.text()).toContain(zh.settings.items.feishuLogin.notStarted)
  })

  it('falls back to the saved setup when the session is gone (404)', async () => {
    // The phone may have approved just before the server restarted: the
    // credentials are on disk, so this is not an expiry.
    apiPost.mockResolvedValue(loginView())
    const gone = Object.assign(new Error('gone'), { status: 404 })
    apiGet.mockRejectedValue(gone)
    const wrapper = mountPanel()
    await flushPromises()

    await clickButton(wrapper, zh.settings.items.feishuLogin.start)
    serverConfig.value = {
      push_mode: 'native',
      feishu: { app_id: 'cli_after_restart', app_secret: '***' },
    }
    await vi.advanceTimersByTimeAsync(2100)
    await flushPromises()

    expect(wrapper.text()).toContain('cli_after_restart')
    expect(wrapper.text()).not.toContain(zh.settings.items.feishuLogin.sessionExpired)
  })

  it('reports an expired session when nothing was saved', async () => {
    apiPost.mockResolvedValue(loginView())
    const gone = Object.assign(new Error('gone'), { status: 404 })
    apiGet.mockRejectedValue(gone)
    const wrapper = mountPanel()
    await flushPromises()

    await clickButton(wrapper, zh.settings.items.feishuLogin.start)
    await vi.advanceTimersByTimeAsync(2100)
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.feishuLogin.sessionExpired)
  })
})
