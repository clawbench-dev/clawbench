import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import DingTalkLoginPanel from '@/components/settings/DingTalkLoginPanel.vue'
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
  return { ...actual, AlertCircle: stub, Check: stub, ExternalLink: stub, QrCode: stub }
})

vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { template: '<span class="loading-stub" />' },
}))

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh } })

function mountPanel() {
  return mount(DingTalkLoginPanel, { global: { plugins: [i18n] } })
}

function loginView(over: Record<string, unknown> = {}) {
  return {
    login_id: 'dl-1',
    state: 'waiting',
    qr_url: 'https://open.dingtalk.com/qr/abc',
    stage: 'WAITING',
    message: '',
    error: '',
    expires_at: 0,
    poll_interval_ms: 2000,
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
  // A loaded config with no DingTalk connection: the panel is idle and does
  // not need to re-fetch on mount (SettingsPage already did).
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

describe('DingTalkLoginPanel', () => {
  it('always shows the organization guide with the DingTalk create-org link', () => {
    const wrapper = mountPanel()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.orgGuideText)
    expect(wrapper.text()).toContain('6.5.45')
    const link = wrapper.find('a.dingtalk-login__org-link')
    expect(link.exists()).toBe(true)
    expect(link.attributes('href')).toBe('https://applink.dingtalk.com/page/createorg')
    expect(link.attributes('target')).toBe('_blank')
    expect(link.attributes('rel')).toBe('noopener noreferrer')
  })

  it('shows the saved connection after a refresh or a server restart', async () => {
    // The QR session is gone (fresh mount, empty in-memory state), but the
    // scan persisted the credentials. The panel must read them back instead of
    // claiming the user has not connected yet.
    serverConfig.value = {
      push_mode: 'dingtalk',
      dingtalk: { enabled: true, app_key: 'ding-key-1', app_secret: 'ding-secret-1', agent_id: 42 },
    }

    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.connected)
    expect(wrapper.text()).toContain('ding-key-1')
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.connectedHint)
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.rescan)
    expect(wrapper.text()).not.toContain(zh.settings.items.dingtalkLogin.notStarted)
    expect(wrapper.find('.dingtalk-login__qr img').exists()).toBe(false)
    expect(apiPost).not.toHaveBeenCalled()
  })

  it('stays idle when the saved credentials are incomplete or the mode is off', async () => {
    serverConfig.value = {
      push_mode: 'dingtalk',
      dingtalk: { enabled: true, app_key: 'ding-key-1', app_secret: '' },
    }
    const noSecret = mountPanel()
    await flushPromises()
    expect(noSecret.text()).toContain(zh.settings.items.dingtalkLogin.notStarted)

    serverConfig.value = {
      push_mode: 'native',
      dingtalk: { enabled: true, app_key: 'ding-key-1', app_secret: 'ding-secret-1' },
    }
    const otherMode = mountPanel()
    await flushPromises()
    expect(otherMode.text()).toContain(zh.settings.items.dingtalkLogin.notStarted)

    serverConfig.value = {
      push_mode: 'dingtalk',
      dingtalk: { enabled: false, app_key: 'ding-key-1', app_secret: 'ding-secret-1' },
    }
    const disabled = mountPanel()
    await flushPromises()
    expect(disabled.text()).toContain(zh.settings.items.dingtalkLogin.notStarted)
  })

  it('loads the persisted config before deciding the state on a cold mount', async () => {
    serverConfig.value = {}
    let resolveLoad: () => void = () => {}
    loadConfig.mockImplementation(() => new Promise<void>(resolve => { resolveLoad = resolve }))

    const wrapper = mountPanel()
    await flushPromises()

    // Still reading: neither "connected" nor "not started" may be shown yet.
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.loading)
    expect(wrapper.text()).not.toContain(zh.settings.items.dingtalkLogin.notStarted)

    serverConfig.value = {
      push_mode: 'dingtalk',
      dingtalk: { enabled: true, app_key: 'ding-key-2', app_secret: 'ding-secret-2' },
    }
    resolveLoad()
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.connected)
    expect(wrapper.text()).toContain('ding-key-2')
    expect(loadConfig).toHaveBeenCalledTimes(1)
  })

  it('reports a failed status read instead of pretending there is no connection', async () => {
    serverConfig.value = {}

    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.statusFailed)
  })

  it('renders the QR image after starting a login', async () => {
    apiPost.mockResolvedValue(loginView())

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    expect(apiPost).toHaveBeenCalledWith('/api/push/dingtalk/login', {}, expect.anything())
    expect(toDataURL).toHaveBeenCalledWith(
      'https://open.dingtalk.com/qr/abc',
      expect.objectContaining({ width: 512 }),
    )

    const img = wrapper.find('.dingtalk-login__qr img')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('data:image/png;base64,QR')
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.scanHint)
  })

  it('polls at poll_interval_ms, stops on success and refreshes settings', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet
      .mockResolvedValueOnce(loginView({ stage: 'SCANNED' }))
      .mockResolvedValueOnce(loginView({ state: 'success', stage: 'SUCCESS', message: '机器人已创建' }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    // First tick: a live stage, still polling.
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.stage_SCANNED)
    expect(wrapper.find('.dingtalk-login__qr img').exists()).toBe(true)

    // Second tick: success stops the loop and shows 已连接.
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.connected)
    expect(wrapper.text()).toContain('机器人已创建')
    expect(loadConfig).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.dingtalk-login__qr img').exists()).toBe(false)

    const callsAfterSuccess = apiGet.mock.calls.length
    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()
    expect(apiGet.mock.calls.length).toBe(callsAfterSuccess)
  })

  it('shows the backend error and offers a re-scan button on failure', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet.mockResolvedValue(loginView({
      state: 'failed',
      stage: 'FAIL',
      error: '授权被拒绝',
    }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain('授权被拒绝')
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.failed)
    expect(loadConfig).not.toHaveBeenCalled()

    // Re-scan starts a fresh login session.
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.rescan)
    expect(apiPost).toHaveBeenCalledTimes(2)
  })

  it('shows the actionable message and highlights the create-org link on a permission failure', async () => {
    const message = '当前组织限制了创建应用/机器人。请先在手机钉钉创建或切换到新组织，再重新扫码。'
    apiPost.mockResolvedValue(loginView())
    apiGet.mockResolvedValue(loginView({
      state: 'failed',
      stage: 'FAIL',
      error: 'CHANNEL_PERMISSION_REQUIRED',
      message,
    }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain(message)
    expect(wrapper.text()).not.toContain('CHANNEL_PERMISSION_REQUIRED')
    expect(wrapper.find('.dingtalk-login__guide--alert').exists()).toBe(true)
    expect(wrapper.find('a.dingtalk-login__org-link').classes()).toContain('fbtn-primary')
  })

  it('shows the localized label for each workflow stage', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet.mockResolvedValue(loginView({ stage: 'CREATING' }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.stage_CREATING)
    expect(wrapper.text()).not.toContain('stage_CREATING')
  })

  it('treats a 404 from polling as an expired session with a retry action', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.sessionExpired)
    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.rescan)
    const callsAfter404 = apiGet.mock.calls.length
    await vi.advanceTimersByTimeAsync(4000)
    await flushPromises()
    expect(apiGet.mock.calls.length).toBe(callsAfter404)
  })

  it('falls back to the saved connection when the server restarts after a scan', async () => {
    // The phone approved and the credentials were persisted, but the server
    // restarted before the next poll — the session is gone, the login is not.
    serverConfig.value = {
      push_mode: 'dingtalk',
      dingtalk: { enabled: true, app_key: 'ding-key-9', app_secret: 'ding-secret-9' },
    }
    apiPost.mockResolvedValue(loginView())
    apiGet.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.rescan)

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    expect(wrapper.text()).toContain(zh.settings.items.dingtalkLogin.connected)
    expect(wrapper.text()).toContain('ding-key-9')
    expect(wrapper.text()).not.toContain(zh.settings.items.dingtalkLogin.sessionExpired)
  })

  it('cancels the server session on unmount', async () => {
    apiPost.mockResolvedValue(loginView())

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    const callsBefore = apiGet.mock.calls.length
    wrapper.unmount()

    // The pending sleep must be released immediately.
    expect(vi.getTimerCount()).toBe(0)

    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()

    expect(apiGet.mock.calls.length).toBe(callsBefore)
    expect(apiDelete).toHaveBeenCalledWith(
      expect.stringContaining('/api/push/dingtalk/login?id=dl-1'),
    )
  })

  it('does not delete a terminal session on unmount', async () => {
    apiPost.mockResolvedValue(loginView())
    apiGet.mockResolvedValue(loginView({ state: 'success', stage: 'SUCCESS' }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()

    apiDelete.mockClear()
    wrapper.unmount()
    await flushPromises()
    expect(apiDelete).not.toHaveBeenCalled()
  })

  it('cancels the server session when unmounted mid-start', async () => {
    let resolveStart: (v: unknown) => void = () => {}
    apiPost.mockImplementation(() => new Promise(resolve => { resolveStart = resolve }))

    const wrapper = mountPanel()
    await flushPromises()
    await clickButton(wrapper, zh.settings.items.dingtalkLogin.start)

    wrapper.unmount()
    resolveStart(loginView())
    await flushPromises()

    expect(apiDelete).toHaveBeenCalledWith(
      expect.stringContaining('/api/push/dingtalk/login?id=dl-1'),
    )
  })
})
