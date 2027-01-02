import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { useSettingsConfig, applyUIScale, getUIScale, getEffectiveUIScale, applyEffectiveUIScale, autoFitUIScale, toFixedCSS, getZoomedViewport, localConfig, applyStoredTheme, syncThemeFromSystem, startSystemThemeWatcher, patchAgentField } from '@/composables/useSettingsConfig'
import { useTerminalStatus } from '@/composables/useTerminalStatus'

// Mock api.ts
vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
  apiPatch: vi.fn(),
  apiPost: vi.fn(),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// Mock useAgents
const mockGetAgent = vi.fn().mockReturnValue(null)
const mockUpdateAgentField = vi.fn()
const mockLoadAgents = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgent: mockGetAgent,
    updateAgentField: mockUpdateAgentField,
    loadAgents: mockLoadAgents,
  }),
}))

import { apiGet, apiPatch, apiPost } from '@/utils/api'
import { store } from '@/stores/app.ts'
import { applyThemeAttributes, getDefaultDarkTheme } from '@/utils/themeMeta'
import { readWebFile } from '@/testUtils/readWebFile'

const mockedApiGet = vi.mocked(apiGet)
const mockedApiPatch = vi.mocked(apiPatch)
const mockedApiPost = vi.mocked(apiPost)

describe('useSettingsConfig', () => {
  beforeEach(() => {
    vi.resetAllMocks()
  })

  it('loads config from API', async () => {
    const mockConfig = {
      server: { port: 20000, log_level: 'info' },
      ssh: { enabled: true, port: 2222 },
    }
    mockedApiGet.mockResolvedValue(mockConfig)

    const { loadConfig, serverConfig } = useSettingsConfig()
    await loadConfig()

    expect(mockedApiGet).toHaveBeenCalledWith('/api/config')
    expect(serverConfig.value).toEqual(mockConfig)
  })

  it('patchConfig calls API and returns restart info', async () => {
    const mockResult = { needs_restart: true, changed_cold_fields: ['ssh.enabled'] }
    mockedApiPatch.mockResolvedValue(mockResult)

    const { patchConfig } = useSettingsConfig()
    const result = await patchConfig({ ssh: { enabled: false } })

    expect(mockedApiPatch).toHaveBeenCalledWith('/api/config', { ssh: { enabled: false } })
    // Log the actual result for CI debugging
    if (result.needsRestart !== true) {
      console.log('DEBUG patchConfig result:', JSON.stringify(result))
      // Try reading the raw API response
      const rawCall = mockedApiPatch.mock.results[0]
      console.log('DEBUG raw mock result:', JSON.stringify(rawCall?.value))
    }
    expect(result.needsRestart).toBe(true)
    expect(result.changedColdFields).toEqual(['ssh.enabled'])
  })

  it('re-probes the terminal runtime after a PATCH', async () => {
    // Turning terminal.enabled off stops the server's PTY manager, and the
    // entries that gate on the RUNTIME (terminal dock tab, the file manager's
    // "open in terminal" menu item) read that probe rather than the switch.
    // Without this refresh they keep the pre-PATCH answer until a reload.
    mockedApiPatch.mockResolvedValue({})
    mockedApiGet.mockImplementation(async (url: string) => {
      if (url === '/api/terminal/status') {
        return { enabled: false, platform_supported: true, cwd_probe_supported: false }
      }
      return {}
    })
    const { terminalRuntimeEnabled } = useTerminalStatus()
    terminalRuntimeEnabled.value = true

    const { patchConfig } = useSettingsConfig()
    await patchConfig({ terminal: { enabled: false } })

    expect(mockedApiGet).toHaveBeenCalledWith('/api/terminal/status')
    await vi.waitFor(() => expect(terminalRuntimeEnabled.value).toBe(false))
  })

  it('restartServer calls API', async () => {
    mockedApiPost.mockResolvedValue({})

    const { restartServer } = useSettingsConfig()
    await restartServer()

    expect(mockedApiPost).toHaveBeenCalledWith('/api/config/restart', {})
  })

  it('setLocalConfig writes to localStorage and updates reactive', () => {
    const { localConfig, setLocalConfig } = useSettingsConfig()

    setLocalConfig('theme', 'dark')

    expect(localConfig.theme).toBe('dark')
    expect(localStorage.getItem('clawbench-settings-theme')).toBe('"dark"')

    // Clean up
    localStorage.removeItem('clawbench-settings-theme')
  })

  it('getServerValue reads by dot-path', async () => {
    mockedApiGet.mockResolvedValue({ server: { port: 20000 } })

    const { loadConfig, getServerValue } = useSettingsConfig()
    await loadConfig()

    expect(getServerValue('server.port')).toBe(20000)
    expect(getServerValue('server.log_level')).toBeUndefined()
    expect(getServerValue('nonexistent')).toBeUndefined()
  })

  it('getServerValueWithDefault returns server value when present', async () => {
    mockedApiGet.mockResolvedValue({ port_forward: { allowed_ports: '3000-4000' } })

    const { loadConfig, getServerValueWithDefault } = useSettingsConfig()
    await loadConfig()

    expect(getServerValueWithDefault('port_forward.allowed_ports')).toBe('3000-4000')
  })

  it('serverDefaults mirrors the server default for push_always (false)', async () => {
    const { getServerValueWithDefault } = useSettingsConfig()
    expect(getServerValueWithDefault('push_always')).toBe(false)
  })

  it('getServerValueWithDefault falls back to serverDefaults when not present', async () => {
    mockedApiGet.mockResolvedValue({ server: { port: 20000 } })

    const { loadConfig, getServerValueWithDefault } = useSettingsConfig()
    await loadConfig()

    expect(getServerValueWithDefault('port_forward.allowed_ports')).toBe('1024-65535')
  })

  it('localConfig has default keys', () => {
    const { localConfig } = useSettingsConfig()

    // Verify keys exist (values may be overridden by localStorage from other tests)
    expect('theme' in localConfig).toBe(true)
    expect('locale' in localConfig).toBe(true)
    expect('autoSpeech' in localConfig).toBe(true)
    expect('wordWrap' in localConfig).toBe(true)
    expect('lineNumbers' in localConfig).toBe(true)
    expect('showHidden' in localConfig).toBe(true)
    expect('fileView' in localConfig).toBe(true)
    expect('terminalFontSize' in localConfig).toBe(true)
    expect('terminalCopyOnSelect' in localConfig).toBe(true)
    expect('logCapture' in localConfig).toBe(true)
    expect('swipeSession' in localConfig).toBe(true)
    // The forge master switch is a SERVER setting (forge.enabled): turning it
    // off stops polling and unlinks every project, so it cannot be per-device.
    // A local copy would let one client show an entry the server has disabled.
    expect('showForgeTab' in localConfig).toBe(false)
  })

  it('localDefaults carries the per-device wallpaper choice', () => {
    // The wallpaper source / on-off / selection are per-device browser state,
    // so they must live in localConfig — not in serverDefaults, which would
    // imply the server owns them and sync them across devices.
    const { localConfig, getServerValueWithDefault } = useSettingsConfig()

    expect(localConfig.wallpaperEnabled).toBe(false)
    expect(localConfig.wallpaperMode).toBe('wave')
    expect(localConfig.wallpaperLocalSelected).toBe('')

    expect(getServerValueWithDefault('appearance.wallpaper_mode')).toBeUndefined()
    expect(getServerValueWithDefault('appearance.wallpaper_enabled')).toBeUndefined()
    expect(getServerValueWithDefault('appearance.bing.enabled')).toBeUndefined()
    expect(getServerValueWithDefault('appearance.bing.mkt')).toBeUndefined()
  })

  it('serverDefaults mirrors the backend default for chat.system_prompt_interval', () => {
    // serverDefaults claims to mirror ApplyDefaults() in internal/model/defaults.go.
    // The backend default is 0 ("never re-inject"), not 10: defaults.go keeps 0
    // expressible on purpose so a user who disables periodic re-injection is not
    // silently switched back to every-10-turns. A stale 10 here would make the
    // settings panel show 10 until /api/config resolves, contradicting the server.
    const { getServerValueWithDefault } = useSettingsConfig()

    expect(getServerValueWithDefault('chat.system_prompt_interval')).toBe(0)
  })

  it('serverDefaults mirrors the backend default for chat.auto_rename_enabled', () => {
    // serverDefaults claims to mirror ApplyDefaults() in internal/model/defaults.go.
    // Auto-rename now defaults ON: an install with no shared helper_model model is
    // unaffected because the AI layer is gated a second time on that model, so
    // the session just keeps its local title. A stale false here would make the
    // settings panel show the toggle off until /api/config resolves, while the
    // server already has it on.
    const { getServerValueWithDefault } = useSettingsConfig()

    expect(getServerValueWithDefault('chat.auto_rename_enabled')).toBe(true)
  })

  it('serverDefaults mirrors the backend default for chat.recommend_context_messages', () => {
    // Same contract as above. The backend default is 10 (defaults.go rewrites any
    // <= 0 to 10), not 3 — a stale 3 makes the settings panel understate how much
    // conversation the recommender reads until /api/config resolves.
    const { getServerValueWithDefault } = useSettingsConfig()

    expect(getServerValueWithDefault('chat.recommend_context_messages')).toBe(10)
  })

  it('localConfig has markdownCodeLinkPreview defaulting to true', () => {
    const { localConfig } = useSettingsConfig()
    localStorage.removeItem('clawbench-settings-markdownCodeLinkPreview')
    expect('markdownCodeLinkPreview' in localConfig).toBe(true)
    expect(localConfig.markdownCodeLinkPreview).toBe(true)
  })

  it('localConfig has filePreviewMode defaulting to true', () => {
    const { localConfig } = useSettingsConfig()
    localStorage.removeItem('clawbench-settings-filePreviewMode')
    expect('filePreviewMode' in localConfig).toBe(true)
    expect(localConfig.filePreviewMode).toBe(true)
  })

  it('localConfig has fileTreeExpandLimit defaulting to 500', () => {
    const { localConfig } = useSettingsConfig()
    localStorage.removeItem('clawbench-settings-fileTreeExpandLimit')
    expect('fileTreeExpandLimit' in localConfig).toBe(true)
    expect(localConfig.fileTreeExpandLimit).toBe(500)
  })

  it('setLocalConfig persists filePreviewMode to localStorage', () => {
    const { localConfig, setLocalConfig } = useSettingsConfig()

    setLocalConfig('filePreviewMode', true)
    expect(localConfig.filePreviewMode).toBe(true)
    expect(localStorage.getItem('clawbench-settings-filePreviewMode')).toBe('true')

    localStorage.removeItem('clawbench-settings-filePreviewMode')
  })

  it('localConfig has notificationSound defaulting to true', () => {
    const { localConfig } = useSettingsConfig()
    localStorage.removeItem('clawbench-settings-notificationSound')
    expect('notificationSound' in localConfig).toBe(true)
    expect(localConfig.notificationSound).toBe(true)
  })

  it('setLocalConfig persists notificationSound to localStorage', () => {
    const { localConfig, setLocalConfig } = useSettingsConfig()

    setLocalConfig('notificationSound', false)
    expect(localConfig.notificationSound).toBe(false)
    expect(localStorage.getItem('clawbench-settings-notificationSound')).toBe('false')

    localStorage.removeItem('clawbench-settings-notificationSound')
  })

  // The in-app completion card defaults ON so upgrading users keep seeing it;
  // only an explicit opt-out hides it.
  it('localConfig has inAppNotification defaulting to true', () => {
    const { localConfig } = useSettingsConfig()
    localStorage.removeItem('clawbench-settings-inAppNotification')
    expect('inAppNotification' in localConfig).toBe(true)
    expect(localConfig.inAppNotification).toBe(true)
  })

  it('setLocalConfig persists inAppNotification to localStorage', () => {
    const { localConfig, setLocalConfig } = useSettingsConfig()

    setLocalConfig('inAppNotification', false)
    expect(localConfig.inAppNotification).toBe(false)
    expect(localStorage.getItem('clawbench-settings-inAppNotification')).toBe('false')

    setLocalConfig('inAppNotification', true)
    expect(localConfig.inAppNotification).toBe(true)
    expect(localStorage.getItem('clawbench-settings-inAppNotification')).toBe('true')

    localStorage.removeItem('clawbench-settings-inAppNotification')
  })

  // Browser/system notifications default ON: they are a separate channel from
  // the server-side push_mode, so an upgrading user who never touched this
  // switch keeps getting desktop alerts.
  it('localConfig has desktopNotification defaulting to true', () => {
    const { localConfig } = useSettingsConfig()
    localStorage.removeItem('clawbench-settings-desktopNotification')
    expect('desktopNotification' in localConfig).toBe(true)
    expect(localConfig.desktopNotification).toBe(true)
  })

  it('setLocalConfig persists desktopNotification to localStorage', () => {
    const { localConfig, setLocalConfig } = useSettingsConfig()

    setLocalConfig('desktopNotification', false)
    expect(localConfig.desktopNotification).toBe(false)
    expect(localStorage.getItem('clawbench-settings-desktopNotification')).toBe('false')

    setLocalConfig('desktopNotification', true)
    expect(localConfig.desktopNotification).toBe(true)
    expect(localStorage.getItem('clawbench-settings-desktopNotification')).toBe('true')

    localStorage.removeItem('clawbench-settings-desktopNotification')
  })

  // The key was renamed from browserNotification. An upgrading user who had
  // turned the switch OFF must stay off — a silent reset to the default would
  // start showing notifications they had deliberately disabled.
  it('migrates a stored browserNotification value to desktopNotification', async () => {
    localStorage.setItem('clawbench-settings-browserNotification', 'false')
    localStorage.removeItem('clawbench-settings-desktopNotification')

    // migrateLegacyKeys() runs at module load, so re-import to trigger it.
    vi.resetModules()
    const { useSettingsConfig: fresh } = await import('@/composables/useSettingsConfig')
    expect(fresh().localConfig.desktopNotification).toBe(false)
    expect(localStorage.getItem('clawbench-settings-desktopNotification')).toBe('false')

    localStorage.removeItem('clawbench-settings-browserNotification')
    localStorage.removeItem('clawbench-settings-desktopNotification')
  })

  it('does not let the legacy key override an explicit new value', async () => {
    localStorage.setItem('clawbench-settings-browserNotification', 'false')
    localStorage.setItem('clawbench-settings-desktopNotification', 'true')

    vi.resetModules()
    const { useSettingsConfig: fresh } = await import('@/composables/useSettingsConfig')
    expect(fresh().localConfig.desktopNotification).toBe(true)

    localStorage.removeItem('clawbench-settings-browserNotification')
    localStorage.removeItem('clawbench-settings-desktopNotification')
  })

  it('reads persisted localStorage value via setLocalConfig', () => {
    const { localConfig, setLocalConfig } = useSettingsConfig()

    setLocalConfig('showHidden', true)
    expect(localConfig.showHidden).toBe(true)
    expect(localStorage.getItem('clawbench-settings-showHidden')).toBe('true')

    // Clean up
    localStorage.removeItem('clawbench-settings-showHidden')
  })

  describe('agent preference helpers', () => {
    it('reads agent model preference from agent data', () => {
      const { getAgentModelPref } = useSettingsConfig()

      // No agent data → null
      mockGetAgent.mockReturnValue(null)
      expect(getAgentModelPref('test-agent')).toBeNull()

      // Agent with preferredModel set
      mockGetAgent.mockReturnValue({ id: 'test-agent', preferredModel: 'model-1' })
      expect(getAgentModelPref('test-agent')).toBe('model-1')

      // Agent without preferredModel
      mockGetAgent.mockReturnValue({ id: 'test-agent', preferredModel: '' })
      expect(getAgentModelPref('test-agent')).toBeNull()
    })

    it('reads agent thinking preference from agent data', () => {
      const { getAgentThinkingPref } = useSettingsConfig()

      // No agent data → null
      mockGetAgent.mockReturnValue(null)
      expect(getAgentThinkingPref('test-agent')).toBeNull()

      // Agent with preferredThinkingEffort set
      mockGetAgent.mockReturnValue({ id: 'test-agent', preferredThinkingEffort: 'high' })
      expect(getAgentThinkingPref('test-agent')).toBe('high')

      // Agent without preferredThinkingEffort
      mockGetAgent.mockReturnValue({ id: 'test-agent', preferredThinkingEffort: '' })
      expect(getAgentThinkingPref('test-agent')).toBeNull()
    })

    it('patchAgentPref calls PATCH /api/agents and updates local agent data', async () => {
      const { patchAgentPref } = useSettingsConfig()
      mockedApiPatch.mockResolvedValue({})

      await patchAgentPref('test-agent', 'preferred_model', 'model-1')

      expect(mockedApiPatch).toHaveBeenCalledWith('/api/agents', { id: 'test-agent', preferred_model: 'model-1' })
      expect(mockUpdateAgentField).toHaveBeenCalledWith('test-agent', 'preferredModel', 'model-1')

      // Test preferred_thinking_effort too
      await patchAgentPref('test-agent', 'preferred_thinking_effort', 'high')

      expect(mockedApiPatch).toHaveBeenCalledWith('/api/agents', { id: 'test-agent', preferred_thinking_effort: 'high' })
      expect(mockUpdateAgentField).toHaveBeenCalledWith('test-agent', 'preferredThinkingEffort', 'high')
    })

    it('patchAgentConfigOptionDefault targets the given model and re-fetches agents', async () => {
      const { patchAgentConfigOptionDefault } = useSettingsConfig()
      mockedApiPatch.mockResolvedValue({})
      mockLoadAgents.mockClear()

      await patchAgentConfigOptionDefault('test-agent', 'm2', { sandbox: 'true' })

      expect(mockedApiPatch).toHaveBeenCalledWith('/api/agents', {
        id: 'test-agent',
        preferred_config_options: { sandbox: 'true' },
        preferred_config_options_model: 'm2',
      })
      expect(mockLoadAgents).toHaveBeenCalledWith(true)
    })
  })

  describe('concurrent setServerValue', () => {
    it('preserves first optimistic update when second call resolves', async () => {
      // Simulate: user changes chat.page_size then chat.initial_messages quickly
      // Both are under the "chat" key in serverConfig
      const { serverConfig, setServerValue, loadConfig } = useSettingsConfig()

      // Initialize serverConfig with chat sub-object
      mockedApiGet.mockResolvedValue({
        chat: { page_size: 20, initial_messages: 20, system_prompt_interval: 0 },
      })
      await loadConfig()

      // First PATCH resolves immediately
      // Second PATCH resolves after a tick
      let resolveFirst: (v: any) => void
      let resolveSecond: (v: any) => void
      const firstPromise = new Promise(r => { resolveFirst = r })
      const secondPromise = new Promise(r => { resolveSecond = r })

      mockedApiPatch.mockImplementationOnce(() => firstPromise)
      mockedApiPatch.mockImplementationOnce(() => secondPromise)

      // Fire both updates concurrently
      const p1 = setServerValue('chat.page_size', 50)
      const p2 = setServerValue('chat.initial_messages', 30)

      // Before API resolves, both should be optimistically applied
      expect(serverConfig.value.chat.page_size).toBe(50)
      expect(serverConfig.value.chat.initial_messages).toBe(30)

      // Resolve second call first (out of order)
      resolveSecond!({ needs_restart: false, changed_cold_fields: [] })
      await p2

      // page_size should still be 50, initial_messages should still be 30
      expect(serverConfig.value.chat.page_size).toBe(50)
      expect(serverConfig.value.chat.initial_messages).toBe(30)

      // Now resolve first call
      resolveFirst!({ needs_restart: false, changed_cold_fields: [] })
      await p1

      // Both values should be preserved
      expect(serverConfig.value.chat.page_size).toBe(50)
      expect(serverConfig.value.chat.initial_messages).toBe(30)
    })
  })

  describe('sortField and sortDir side effects', () => {
    it('setLocalConfig for sortField dispatches clawbench-sort-change event', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-sort-change', listener)

      setLocalConfig('sortField', 'name')

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({
        detail: { field: 'name' },
      }))

      window.removeEventListener('clawbench-sort-change', listener)
      // Clean up
      localStorage.removeItem('clawbench-settings-sortField')
    })

    it('setLocalConfig for sortField=null resets sortDir to asc', () => {
      const { localConfig, setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-sort-change', listener)

      // Set sortDir to something other than asc first
      setLocalConfig('sortDir', 'desc')

      // Now clear sortField → sortDir should reset to 'asc'
      setLocalConfig('sortField', null)

      expect(localConfig.sortDir).toBe('asc')

      window.removeEventListener('clawbench-sort-change', listener)
      localStorage.removeItem('clawbench-settings-sortField')
      localStorage.removeItem('clawbench-settings-sortDir')
    })

    it('setLocalConfig for sortDir dispatches sort-change event with dir', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-sort-change', listener)

      setLocalConfig('sortDir', 'desc')

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({
        detail: { dir: 'desc' },
      }))

      window.removeEventListener('clawbench-sort-change', listener)
      localStorage.removeItem('clawbench-settings-sortDir')
    })
  })

  describe('font config side effects', () => {
    it('setLocalConfig for fontMono dispatches clawbench-font-change', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-font-change', listener)

      setLocalConfig('fontMono', 'Fira Code')

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({
        detail: { fontMono: 'Fira Code' },
      }))

      window.removeEventListener('clawbench-font-change', listener)
      localStorage.removeItem('clawbench-settings-fontMono')
    })

    it('setLocalConfig for fontUi dispatches clawbench-font-change', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-font-change', listener)

      setLocalConfig('fontUi', 'Inter')

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({
        detail: { fontUi: 'Inter' },
      }))

      window.removeEventListener('clawbench-font-change', listener)
      localStorage.removeItem('clawbench-settings-fontUi')
    })

    it('setLocalConfig for fontMonoFallback dispatches clawbench-font-change', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-font-change', listener)

      setLocalConfig('fontMonoFallback', 'Sarasa Mono SC')

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({
        detail: { fontMonoFallback: 'Sarasa Mono SC' },
      }))

      window.removeEventListener('clawbench-font-change', listener)
      localStorage.removeItem('clawbench-settings-fontMonoFallback')
    })

    it('setLocalConfig for fontUiFallback dispatches clawbench-font-change', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-font-change', listener)

      setLocalConfig('fontUiFallback', 'SimSun')

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({
        detail: { fontUiFallback: 'SimSun' },
      }))

      window.removeEventListener('clawbench-font-change', listener)
      localStorage.removeItem('clawbench-settings-fontUiFallback')
    })
  })

  describe('patchAgentField', () => {
    it('patches agent field and updates local agent data', async () => {
      const { patchAgentField } = useSettingsConfig()
      mockedApiPatch.mockResolvedValue({})

      await patchAgentField('test-agent', 'name', 'New Name')

      expect(mockedApiPatch).toHaveBeenCalledWith('/api/agents', { id: 'test-agent', name: 'New Name' })
      expect(mockUpdateAgentField).toHaveBeenCalledWith('test-agent', 'name', 'New Name')
    })

    it('maps custom_system_prompt to customSystemPrompt', async () => {
      const { patchAgentField } = useSettingsConfig()
      mockedApiPatch.mockResolvedValue({})

      await patchAgentField('test-agent', 'custom_system_prompt', 'My custom prompt')

      expect(mockUpdateAgentField).toHaveBeenCalledWith('test-agent', 'customSystemPrompt', 'My custom prompt')
    })

    it('maps sort_order to sortOrder', async () => {
      const { patchAgentField } = useSettingsConfig()
      mockedApiPatch.mockResolvedValue({})

      await patchAgentField('test-agent', 'sort_order', 5)

      expect(mockUpdateAgentField).toHaveBeenCalledWith('test-agent', 'sortOrder', 5)
    })

    it('maps transport field', async () => {
      const { patchAgentField } = useSettingsConfig()
      mockedApiPatch.mockResolvedValue({})

      await patchAgentField('test-agent', 'transport', 'acp-stdio')

      expect(mockUpdateAgentField).toHaveBeenCalledWith('test-agent', 'transport', 'acp-stdio')
    })
  })

  describe('setServerValue — rollback', () => {
    it('rolls back local cache on patch failure', async () => {
      const { serverConfig, setServerValue, loadConfig } = useSettingsConfig()

      mockedApiGet.mockResolvedValue({ server: { port: 20000 } })
      await loadConfig()

      mockedApiPatch.mockRejectedValue(new Error('Network error'))

      await expect(setServerValue('server.port', 30000)).rejects.toThrow('Network error')

      // Value should be rolled back to original
      expect(serverConfig.value.server.port).toBe(20000)
    })
  })

  describe('patchConfig reloads serverConfig', () => {
    it('reloads config from server after patch (password fields get masked)', async () => {
      const { patchConfig, loadConfig, serverConfig } = useSettingsConfig()

      mockedApiGet.mockResolvedValue({
        chat: { page_size: 20, initial_messages: 20 },
      })
      await loadConfig()

      // After patch, loadConfig is called again — simulate server returning updated values
      mockedApiPatch.mockResolvedValue({ needs_restart: false, changed_cold_fields: [] })
      mockedApiGet.mockResolvedValue({
        chat: { page_size: 50, initial_messages: 20 },
      })
      await patchConfig({ chat: { page_size: 50 } })

      // serverConfig should reflect the reloaded values
      expect(serverConfig.value.chat.page_size).toBe(50)
      expect(serverConfig.value.chat.initial_messages).toBe(20)
    })
  })

  describe('loadConfig — error handling', () => {
    it('keeps existing cached values when API fails', async () => {
      const { loadConfig, serverConfig } = useSettingsConfig()

      // First load succeeds
      mockedApiGet.mockResolvedValue({ server: { port: 20000 } })
      await loadConfig()
      expect(serverConfig.value.server.port).toBe(20000)

      // Second load fails
      mockedApiGet.mockRejectedValue(new Error('Server unreachable'))
      await loadConfig()

      // Existing cached values should still be there
      expect(serverConfig.value.server.port).toBe(20000)
    })
  })

  describe('loadConfig — server limits sync', () => {
    it('mirrors session.max_count into the store immediately (no page reload)', async () => {
      const { loadConfig } = useSettingsConfig()
      mockedApiGet.mockResolvedValue({ session: { max_count: 15 }, chat: { page_size: 20 } })
      await loadConfig()
      expect(store.state.sessionMaxCount).toBe(15)
    })

    it('applies sessionMaxCount=0 (unlimited) instead of keeping a stale non-zero value', async () => {
      const { loadConfig } = useSettingsConfig()
      store.state.sessionMaxCount = 10
      mockedApiGet.mockResolvedValue({ session: { max_count: 0 } })
      await loadConfig()
      expect(store.state.sessionMaxCount).toBe(0)
    })

    it('syncs the other flat limits from their nested sections', async () => {
      const { loadConfig } = useSettingsConfig()
      mockedApiGet.mockResolvedValue({
        session: { max_count: 15 },
        recent_projects: { max_count: 12 },
        chat: { initial_messages: 30, page_size: 40 },
        upload: { max_size_mb: 200, max_files: 25 },
      })
      await loadConfig()
      expect(store.state.sessionMaxCount).toBe(15)
      expect(store.state.recentProjectsMaxCount).toBe(12)
      expect(store.state.chatInitialMessages).toBe(30)
      expect(store.state.chatPageSize).toBe(40)
      expect(store.state.uploadMaxSizeMB).toBe(200)
      expect(store.state.uploadMaxFiles).toBe(25)
    })
  })

  describe('theme side effect', () => {
    it('setLocalConfig for theme dispatches clawbench-theme-change', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-theme-change', listener)

      setLocalConfig('theme', 'dark')

      expect(listener).toHaveBeenCalled()
      const detail = listener.mock.calls[0][0].detail
      expect(detail).toBe('dark')

      window.removeEventListener('clawbench-theme-change', listener)
      localStorage.removeItem('clawbench-settings-theme')
    })
  })

  describe('autoSpeech side effect', () => {
    it('setLocalConfig for autoSpeech dispatches clawbench-autospeech-change', () => {
      const { setLocalConfig } = useSettingsConfig()
      const listener = vi.fn()
      window.addEventListener('clawbench-autospeech-change', listener)

      setLocalConfig('autoSpeech', true)

      expect(listener).toHaveBeenCalledWith(expect.objectContaining({ detail: true }))

      window.removeEventListener('clawbench-autospeech-change', listener)
      localStorage.removeItem('clawbench-settings-autoSpeech')
    })
  })

  describe('push_mode sync', () => {
    it('calls ClawBenchNative.setNativePushEnabled on loadConfig', async () => {
      const mockSetNativePushEnabled = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = { setNativePushEnabled: mockSetNativePushEnabled }

      // Mock API to return push_mode
      mockedApiGet.mockResolvedValueOnce({ push_mode: 'native' })

      const { loadConfig } = useSettingsConfig()
      await loadConfig()
      // Default push_mode is "native", so setNativePushEnabled should be called with true
      expect(mockSetNativePushEnabled).toHaveBeenCalledWith(true)

      // Restore
      if (original) {
        ;(window as any).ClawBenchNative = original
      } else {
        delete (window as any).ClawBenchNative
      }
    })

    it('calls ClawBenchNative.setNativePushEnabled(false) when push_mode is dingtalk', async () => {
      const mockSetNativePushEnabled = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = { setNativePushEnabled: mockSetNativePushEnabled }

      mockedApiGet.mockResolvedValueOnce({ push_mode: 'dingtalk' })

      const { loadConfig } = useSettingsConfig()
      await loadConfig()
      expect(mockSetNativePushEnabled).toHaveBeenCalledWith(false)

      if (original) {
        ;(window as any).ClawBenchNative = original
      } else {
        delete (window as any).ClawBenchNative
      }
    })
  })

  describe('floatingStatusWindow sync', () => {
    function installNativeMock() {
      const mockSetFloatingWindowEnabled = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = { setFloatingWindowEnabled: mockSetFloatingWindowEnabled }
      return { mockSetFloatingWindowEnabled, original }
    }
    function restoreNativeMock(original: unknown) {
      if (original) {
        ;(window as any).ClawBenchNative = original
      } else {
        delete (window as any).ClawBenchNative
      }
    }

    it('calls ClawBenchNative.setFloatingWindowEnabled(true) when setLocalConfig enables it', () => {
      const { mockSetFloatingWindowEnabled, original } = installNativeMock()
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('floatingStatusWindow', true)

      expect(mockSetFloatingWindowEnabled).toHaveBeenCalledWith(true)
      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
      restoreNativeMock(original)
    })

    it('calls ClawBenchNative.setFloatingWindowEnabled(false) when setLocalConfig disables it', () => {
      const { mockSetFloatingWindowEnabled, original } = installNativeMock()
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('floatingStatusWindow', false)

      expect(mockSetFloatingWindowEnabled).toHaveBeenCalledWith(false)
      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
      restoreNativeMock(original)
    })

    it('syncs the local value to ClawBenchNative on loadConfig', async () => {
      const { mockSetFloatingWindowEnabled, original } = installNativeMock()
      // Seed localStorage before module load so localConfig picks it up
      localStorage.setItem('clawbench-settings-floatingStatusWindow', 'true')
      vi.resetModules()
      // Re-import a fresh module instance (fresh mocks after resetModules)
      const { apiGet: freshApiGet } = await import('@/utils/api')
      vi.mocked(freshApiGet).mockResolvedValueOnce({})
      const { useSettingsConfig: freshUseSettingsConfig } = await import('@/composables/useSettingsConfig')

      const { loadConfig } = freshUseSettingsConfig()
      await loadConfig()

      expect(mockSetFloatingWindowEnabled).toHaveBeenCalledWith(true)

      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
      restoreNativeMock(original)
    })

    it('adopts the host value when the host turned the feature off behind the page', async () => {
      // The desktop tray can turn the feature off. The page must converge on
      // what the host says, not push its own stale `true` back — that would
      // resurrect a capsule the user just dismissed.
      const mockSetFloatingWindowEnabled = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = {
        setFloatingWindowEnabled: mockSetFloatingWindowEnabled,
        isFloatingWindowEnabled: () => false,
      }
      localStorage.setItem('clawbench-settings-floatingStatusWindow', 'true')
      vi.resetModules()
      const { apiGet: freshApiGet } = await import('@/utils/api')
      vi.mocked(freshApiGet).mockResolvedValueOnce({})
      const { useSettingsConfig: freshUseSettingsConfig, localConfig: freshLocalConfig } =
        await import('@/composables/useSettingsConfig')

      await freshUseSettingsConfig().loadConfig()

      expect(freshLocalConfig.floatingStatusWindow).toBe(false)
      // Adopting the value re-runs the side effect, so the push must be `false`.
      expect(mockSetFloatingWindowEnabled).toHaveBeenCalledWith(false)
      expect(mockSetFloatingWindowEnabled).not.toHaveBeenCalledWith(true)

      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
      restoreNativeMock(original)
    })

    it('does not resurrect a hidden capsule when the host reports the feature on', async () => {
      // Feature ON but the user hid the capsule from the tray: the host reports
      // `true` while localConfig also says `true`. Pushing again would show the
      // capsule, so an equal value must be left alone entirely.
      const mockSetFloatingWindowEnabled = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = {
        setFloatingWindowEnabled: mockSetFloatingWindowEnabled,
        isFloatingWindowEnabled: () => true,
      }
      localStorage.setItem('clawbench-settings-floatingStatusWindow', 'true')
      vi.resetModules()
      const { apiGet: freshApiGet } = await import('@/utils/api')
      vi.mocked(freshApiGet).mockResolvedValueOnce({})
      const { useSettingsConfig: freshUseSettingsConfig, localConfig: freshLocalConfig } =
        await import('@/composables/useSettingsConfig')

      await freshUseSettingsConfig().loadConfig()

      expect(freshLocalConfig.floatingStatusWindow).toBe(true)
      expect(mockSetFloatingWindowEnabled).not.toHaveBeenCalled()

      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
      restoreNativeMock(original)
    })

    it('follows a host-initiated change event', async () => {
      // `applyFloatingEnabled(false)` from the tray pushes this event. Without a
      // listener the settings switch keeps rendering "on".
      const { setLocalConfig, localConfig } = useSettingsConfig()
      setLocalConfig('floatingStatusWindow', true)

      window.dispatchEvent(new CustomEvent('clawbench-floating-enabled-changed', { detail: false }))

      expect(localConfig.floatingStatusWindow).toBe(false)

      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
    })

    it('ignores a malformed change event', async () => {
      const { setLocalConfig, localConfig } = useSettingsConfig()
      setLocalConfig('floatingStatusWindow', true)

      window.dispatchEvent(new CustomEvent('clawbench-floating-enabled-changed', { detail: 'false' }))

      expect(localConfig.floatingStatusWindow).toBe(true)

      localStorage.removeItem('clawbench-settings-floatingStatusWindow')
    })
  })

  describe('liveUpdate sync', () => {
    function installNativeMock() {
      const mockSetLiveUpdateEnabled = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = { setLiveUpdateEnabled: mockSetLiveUpdateEnabled }
      return { mockSetLiveUpdateEnabled, original }
    }
    function restoreNativeMock(original: unknown) {
      if (original) {
        ;(window as any).ClawBenchNative = original
      } else {
        delete (window as any).ClawBenchNative
      }
    }

    it('calls ClawBenchNative.setLiveUpdateEnabled(true) when setLocalConfig enables it', () => {
      const { mockSetLiveUpdateEnabled, original } = installNativeMock()
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('liveUpdate', true)

      expect(mockSetLiveUpdateEnabled).toHaveBeenCalledWith(true)
      localStorage.removeItem('clawbench-settings-liveUpdate')
      restoreNativeMock(original)
    })

    it('calls ClawBenchNative.setLiveUpdateEnabled(false) when setLocalConfig disables it', () => {
      const { mockSetLiveUpdateEnabled, original } = installNativeMock()
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('liveUpdate', false)

      expect(mockSetLiveUpdateEnabled).toHaveBeenCalledWith(false)
      localStorage.removeItem('clawbench-settings-liveUpdate')
      restoreNativeMock(original)
    })

    it('syncs the local value to ClawBenchNative on loadConfig', async () => {
      const { mockSetLiveUpdateEnabled, original } = installNativeMock()
      localStorage.setItem('clawbench-settings-liveUpdate', 'true')
      vi.resetModules()
      const { apiGet: freshApiGet } = await import('@/utils/api')
      vi.mocked(freshApiGet).mockResolvedValueOnce({})
      const { useSettingsConfig: freshUseSettingsConfig } = await import('@/composables/useSettingsConfig')

      const { loadConfig } = freshUseSettingsConfig()
      await loadConfig()

      expect(mockSetLiveUpdateEnabled).toHaveBeenCalledWith(true)

      localStorage.removeItem('clawbench-settings-liveUpdate')
      restoreNativeMock(original)
    })

    it('opens the Live Updates settings when enabling without promotion permission', () => {
      const mockOpenSettings = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = {
        setLiveUpdateEnabled: vi.fn(),
        canPostPromotedNotifications: () => false,
        openLiveUpdateSettings: mockOpenSettings,
      }
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('liveUpdate', true)

      expect(mockOpenSettings).toHaveBeenCalledTimes(1)
      localStorage.removeItem('clawbench-settings-liveUpdate')
      if (original) {
        ;(window as any).ClawBenchNative = original
      } else {
        delete (window as any).ClawBenchNative
      }
    })

    it('does not open settings when promotion permission is already available', () => {
      const mockOpenSettings = vi.fn()
      const original = (window as any).ClawBenchNative
      ;(window as any).ClawBenchNative = {
        setLiveUpdateEnabled: vi.fn(),
        canPostPromotedNotifications: () => true,
        openLiveUpdateSettings: mockOpenSettings,
      }
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('liveUpdate', true)

      expect(mockOpenSettings).not.toHaveBeenCalled()
      localStorage.removeItem('clawbench-settings-liveUpdate')
      if (original) {
        ;(window as any).ClawBenchNative = original
      } else {
        delete (window as any).ClawBenchNative
      }
    })
  })

  // ── applyUIScale / getUIScale ──
  //
  // The scale is applied by writing `--ui-scale`, which `html { font-size }`
  // and every `--dp`-derived token read. CSS `zoom` is explicitly cleared: a
  // pre-rem build (or a stale session) may have left it on <html>, and the two
  // mechanisms together would compound into a tiny UI.

  describe('applyUIScale', () => {
    it('writes --ui-scale for scale > 1', () => {
      applyUIScale(1.5)
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('1.5')
    })

    it('writes --ui-scale for scale < 1', () => {
      applyUIScale(0.75)
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('0.75')
    })

    it('writes 1 rather than removing the property', () => {
      // Kept explicit so a consumer reading the property never sees an empty
      // string and has to guess the default.
      applyUIScale(1)
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('1')
    })

    it('clears any legacy CSS zoom', () => {
      document.documentElement.style.zoom = '1.5'
      applyUIScale(1.5)
      expect(document.documentElement.style.zoom).toBe('')
    })

    it('clamps scale to minimum 0.5', () => {
      applyUIScale(0.1)
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('0.5')
    })

    it('clamps scale to maximum 2', () => {
      applyUIScale(3)
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('2')
    })

    it('writes an integer px --input-line-height', () => {
      // Form controls need a whole-pixel line box: Android WebView rounds the
      // line box and the content box independently, and at a fractional value
      // the two roundings stop cancelling so the caret sits visibly high.
      // 13 design px × 1.4 = 18.2 at scale 1, 27.3 at 1.5.
      applyUIScale(1)
      expect(document.documentElement.style.getPropertyValue('--input-line-height')).toBe('18px')

      applyUIScale(1.5)
      const raw = document.documentElement.style.getPropertyValue('--input-line-height')
      expect(raw).toMatch(/^\d+px$/)
      expect(Number.parseInt(raw, 10)).toBe(27)
    })
  })

  describe('getUIScale', () => {
    afterEach(() => {
      document.documentElement.style.removeProperty('--ui-scale')
    })

    it('returns 1 when the property is absent', () => {
      document.documentElement.style.removeProperty('--ui-scale')
      expect(getUIScale()).toBe(1)
    })

    it('returns the applied value', () => {
      applyUIScale(1.5)
      expect(getUIScale()).toBe(1.5)
    })

    it('returns 1 for a non-numeric value', () => {
      document.documentElement.style.setProperty('--ui-scale', 'invalid')
      expect(getUIScale()).toBe(1)
    })
  })

  // ── coordinate conversion (now an identity) ──
  //
  // These two exist only because `html { zoom }` split the coordinate space:
  // getBoundingClientRect() reported visual pixels while `position: fixed`
  // offsets were in layout pixels, so call sites had to divide. Rem scaling has
  // a single space, so the conversion is a no-op. The guards below pin that —
  // if someone reintroduces a factor here, every popup/menu would jump.

  describe('toFixedCSS', () => {
    it('returns the coordinate unchanged', () => {
      expect(toFixedCSS(200)).toBe(200)
    })

    it('ignores a legacy zoom left on <html>', () => {
      document.documentElement.style.zoom = '2'
      expect(toFixedCSS(200)).toBe(200)
      document.documentElement.style.zoom = ''
    })
  })

  describe('getZoomedViewport', () => {
    it('returns window inner dimensions', () => {
      const vp = getZoomedViewport()
      expect(vp.width).toBe(window.innerWidth)
      expect(vp.height).toBe(window.innerHeight)
    })
  })

  // ── effective UI scale (auto / manual / host routing) ──

  describe('getEffectiveUIScale / applyEffectiveUIScale', () => {
    const originalScreen = window.screen
    const originalNative = (window as any).ClawBenchNative

    function setScreenHeight(h: number) {
      Object.defineProperty(window, 'screen', { value: { height: h }, configurable: true })
    }

    /** Stub the native bridge. `setZoomFactor` present => Electron-like host. */
    function setNative(overrides: Record<string, unknown> | undefined) {
      if (overrides === undefined) {
        delete (window as any).ClawBenchNative
      } else {
        ;(window as any).ClawBenchNative = overrides
      }
    }

    beforeEach(() => {
      localConfig.uiScale = 1
      document.documentElement.style.zoom = ''
    })

    afterEach(() => {
      Object.defineProperty(window, 'screen', { value: originalScreen, configurable: true })
      setNative(originalNative)
      document.documentElement.style.zoom = ''
      localStorage.removeItem('clawbench-settings-uiScale')
    })

    it('returns the stored value regardless of the screen height', () => {
      // The regression this pins: the applied factor used to be derived from
      // the screen on every call, so a 4K screen would override whatever the
      // user had chosen. Now the screen must not influence it at all.
      localConfig.uiScale = 1.25
      setScreenHeight(2160)
      expect(getEffectiveUIScale()).toBe(1.25)
      setScreenHeight(1080)
      expect(getEffectiveUIScale()).toBe(1.25)
      setScreenHeight(4320)
      expect(getEffectiveUIScale()).toBe(1.25)
    })

    it('returns the stored value on every host, including Android', () => {
      // Android was excluded from the old auto derivation; with no derivation
      // left, the stored value simply applies everywhere.
      localConfig.uiScale = 1.35
      setScreenHeight(2160)
      setNative({ isNativeApp: () => true, isDesktopApp: () => false })
      expect(getEffectiveUIScale()).toBe(1.35)
    })

    it('applies the scale through --ui-scale in the browser', () => {
      localConfig.uiScale = 2
      setNative(undefined)
      applyEffectiveUIScale()
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('2')
    })

    it('uses the same mechanism on Electron instead of native zoom', () => {
      // The Electron shell used to get `webContents.setZoomFactor`. That has
      // the identical coordinate-space problem as CSS zoom (and additionally
      // suppressed every ResizeObserver in the page), so it is gone: one knob
      // in every host means the layout cannot behave differently per platform.
      localConfig.uiScale = 2
      const setZoomFactor = vi.fn()
      setNative({ setZoomFactor })

      applyEffectiveUIScale()

      expect(setZoomFactor).not.toHaveBeenCalled()
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('2')
    })

    it('clears any legacy CSS zoom', () => {
      localConfig.uiScale = 1.35
      setNative(undefined)
      document.documentElement.style.zoom = '1.5'

      applyEffectiveUIScale()

      expect(document.documentElement.style.zoom).toBe('')
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('1.35')
    })
  })

  describe('autoFitUIScale', () => {
    const originalScreen = window.screen

    /**
     * Report a landscape screen whose SHORT edge is `h` CSS px (dpr 1 so the
     * Wayland normalization is a no-op). Width is set too: the measurement
     * reads the short edge, so leaving width undefined would fall back to the
     * height and make these cases pass without exercising the real path.
     */
    function setScreenHeight(h: number) {
      Object.defineProperty(window, 'screen', {
        value: { width: Math.round(h * 16 / 9), height: h },
        configurable: true,
      })
      Object.defineProperty(window, 'devicePixelRatio', { value: 1, configurable: true })
      Object.defineProperty(window, 'outerHeight', { value: 800, configurable: true })
      Object.defineProperty(window, 'innerHeight', { value: 700, configurable: true })
    }

    beforeEach(() => {
      localConfig.uiScale = 1
      document.documentElement.style.zoom = ''
    })

    afterEach(() => {
      Object.defineProperty(window, 'screen', { value: originalScreen, configurable: true })
      document.documentElement.style.zoom = ''
      localStorage.removeItem('clawbench-settings-uiScale')
    })

    it('computes the factor from the current screen and stores it', () => {
      setScreenHeight(2160)
      const factor = autoFitUIScale()

      expect(factor).toBe(2)
      // Stored, not just returned: this is what makes the result stable and
      // lets the slider show/tweak it afterwards.
      expect(localConfig.uiScale).toBe(2)
      expect(localStorage.getItem('clawbench-settings-uiScale')).toBe('2')
    })

    it('applies the fitted factor immediately', () => {
      setScreenHeight(1440)
      autoFitUIScale()
      // 1440 / 1080 = 1.333… snapped to the 1% grid (the old 5% grid forced 1.35).
      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('1.33')
    })

    it('is a no-op factor of 1 on a 1080p screen', () => {
      setScreenHeight(1080)
      expect(autoFitUIScale()).toBe(1)
      expect(localConfig.uiScale).toBe(1)
    })

    it('overwrites a previously chosen manual value', () => {
      // The button is an explicit request to re-fit, so it must win over a
      // stale stored value (unlike the old switch, which ignored the slider).
      localConfig.uiScale = 0.8
      setScreenHeight(2160)
      expect(autoFitUIScale()).toBe(2)
      expect(localConfig.uiScale).toBe(2)
    })

    it('does not shrink below 1 on a low-resolution screen', () => {
      setScreenHeight(768)
      expect(autoFitUIScale()).toBe(1)
    })
  })

  // ── uiScale side effect ──

  describe('uiScale side effect', () => {
    afterEach(() => {
      document.documentElement.style.zoom = ''
      localStorage.removeItem('clawbench-settings-uiScale')
      localConfig.uiScale = 1
    })

    it('persists chat font size independently of the root scale', () => {
      const { setLocalConfig } = useSettingsConfig()
      try {
        setLocalConfig('uiScale', 0.8)
        setLocalConfig('chatFontScale', 1.25)
        expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('0.8')
        setLocalConfig('uiScale', 1)
        expect(localConfig.chatFontScale).toBe(1.25)
        expect(localStorage.getItem('clawbench-settings-chatFontScale')).toBe('1.25')
      } finally {
        localConfig.chatFontScale = 1
        localStorage.removeItem('clawbench-settings-chatFontScale')
      }
    })

    it('setLocalConfig for uiScale applies the scale', () => {
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('uiScale', 1.5)

      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('1.5')
    })

    it('setLocalConfig for uiScale resets the scale to 1', () => {
      const { setLocalConfig } = useSettingsConfig()

      setLocalConfig('uiScale', 1.5)
      setLocalConfig('uiScale', 1)

      expect(document.documentElement.style.getPropertyValue('--ui-scale')).toBe('1')
    })
  })

  // ── first-run appearance defaults (inline bootstrap in index.html) ──
  //
  // The factory theme is applied by the synchronous script in index.html, which
  // runs before CSS loads. That script is the durable authority: "this browser
  // has never stored a theme" defines a fresh install. A server-side
  // config.first_run was removed because it is process-scoped (it flipped to
  // false as soon as InitDB created the database file), so a restart silently
  // dropped the factory theme for every new install. These guards pin the
  // script's behaviour against regression.

  describe('index.html factory-theme bootstrap', () => {
    const html = readWebFile('index.html')
    // Isolate the theme bootstrap (the first inline <script> in <head>).
    const script = html.slice(html.indexOf('<script>') + '<script>'.length, html.indexOf('</script>'))

    // Execute the real inline script against the current DOM/localStorage, the
    // way the browser runs it before CSS loads.
    function runBootstrap() {
      // eslint-disable-next-line no-new-func
      new Function(script)()
    }

    afterEach(() => {
      vi.unstubAllGlobals()
      localStorage.clear()
      document.documentElement.removeAttribute('data-theme')
      document.documentElement.removeAttribute('data-theme-base')
      document.documentElement.removeAttribute('data-hljs-theme')
    })

    it('persists gruvbox-dark when no theme has ever been stored', () => {
      localStorage.clear()
      runBootstrap()
      expect(JSON.parse(localStorage.getItem('clawbench-settings-theme')!)).toBe('gruvbox-dark')
      expect(document.documentElement.getAttribute('data-theme')).toBe('gruvbox-dark')
    })

    it('does not depend on a server first_run flag', () => {
      // Regression guard: the previous design reverted the guess when the
      // server was not fresh, which broke after any restart. A stored choice
      // is honoured regardless of any server-side freshness marker.
      localStorage.setItem('clawbench-settings-theme', JSON.stringify('nord'))
      runBootstrap()
      expect(document.documentElement.getAttribute('data-theme')).toBe('nord')
      expect(script).not.toContain('first_run')
    })

    it('resolves auto to the factory default without persisting the resolved id', () => {
      localStorage.setItem('clawbench-settings-theme', JSON.stringify('auto'))
      vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })))
      runBootstrap()
      expect(document.documentElement.getAttribute('data-theme')).toBe('gruvbox-dark')
      expect(JSON.parse(localStorage.getItem('clawbench-settings-theme')!)).toBe('auto')
    })
  })

  // ── system color-scheme following (issue #458) ──

  describe('applyStoredTheme', () => {
    it("applies the resolved auto theme but leaves the stored value as 'auto'", () => {
      vi.stubGlobal('matchMedia', vi.fn(() => ({
        matches: false,
        media: '(prefers-color-scheme: dark)',
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        addListener: vi.fn(),
        removeListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })))
      try {
        localConfig.theme = 'auto'
        localStorage.setItem('clawbench-settings-theme', JSON.stringify('auto'))

        const resolved = applyStoredTheme()

        // Resolved to a concrete theme for the DOM …
        expect(resolved).toBe('github-light')
        expect(document.documentElement.getAttribute('data-theme')).toBe('github-light')
        // … but the *stored* setting must survive, or the settings page shows
        // a concrete theme and the app stops following the system forever.
        expect(localStorage.getItem('clawbench-settings-theme')).toBe(JSON.stringify('auto'))
        expect(localConfig.theme).toBe('auto')
      } finally {
        vi.unstubAllGlobals()
        document.documentElement.removeAttribute('data-theme')
        document.documentElement.removeAttribute('data-theme-base')
        localStorage.removeItem('clawbench-settings-theme')
        localConfig.theme = 'auto'
      }
    })

    it('applies a concrete stored theme as-is', () => {
      try {
        localConfig.theme = 'dracula'
        expect(applyStoredTheme()).toBe('dracula')
        expect(document.documentElement.getAttribute('data-theme')).toBe('dracula')
      } finally {
        document.documentElement.removeAttribute('data-theme')
        document.documentElement.removeAttribute('data-theme-base')
        localConfig.theme = 'auto'
      }
    })
  })

  describe('syncThemeFromSystem', () => {
    /**
     * Stub matchMedia with a fixed scheme and reset the document/localConfig
     * afterwards. The callback is driven by calling syncThemeFromSystem
     * directly — the listener wiring is covered by onSystemColorSchemeChange
     * and startSystemThemeWatcher specs.
     */
    function withScheme(dark: boolean, fn: () => void) {
      vi.stubGlobal('matchMedia', vi.fn(() => ({
        matches: dark,
        media: '(prefers-color-scheme: dark)',
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        addListener: vi.fn(),
        removeListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })))
      try {
        fn()
      } finally {
        vi.unstubAllGlobals()
        document.documentElement.removeAttribute('data-theme')
        document.documentElement.removeAttribute('data-theme-base')
        localStorage.removeItem('clawbench-settings-theme')
        localConfig.theme = 'auto'
      }
    }

    it('re-resolves and applies when the stored value is auto', () => {
      withScheme(true, () => {
        localConfig.theme = 'auto'
        applyThemeAttributes('github-light')

        syncThemeFromSystem()

        expect(document.documentElement.getAttribute('data-theme')).toBe(getDefaultDarkTheme())
        expect(document.documentElement.getAttribute('data-theme-base')).toBe('dark')
      })
    })

    it('notifies listeners via clawbench-theme-change', () => {
      withScheme(true, () => {
        localConfig.theme = 'auto'
        applyThemeAttributes('github-light')
        const listener = vi.fn()
        window.addEventListener('clawbench-theme-change', listener)

        try {
          syncThemeFromSystem()
          expect(listener).toHaveBeenCalledTimes(1)
          expect(listener.mock.calls[0][0].detail).toBe(getDefaultDarkTheme())
        } finally {
          window.removeEventListener('clawbench-theme-change', listener)
        }
      })
    })

    it('does not touch the DOM when the resolved theme is already applied', () => {
      withScheme(true, () => {
        localConfig.theme = 'auto'
        applyThemeAttributes(getDefaultDarkTheme())
        const listener = vi.fn()
        window.addEventListener('clawbench-theme-change', listener)

        try {
          // Resume events (visibilitychange/pageshow) fire even when nothing
          // changed — they must not re-render mermaid or ping native.
          syncThemeFromSystem()
          expect(listener).not.toHaveBeenCalled()
          expect(document.documentElement.getAttribute('data-theme')).toBe(getDefaultDarkTheme())
        } finally {
          window.removeEventListener('clawbench-theme-change', listener)
        }
      })
    })

    it('ignores the system when the user picked a concrete theme', () => {
      withScheme(true, () => {
        localConfig.theme = 'dracula'
        applyThemeAttributes('dracula')
        const listener = vi.fn()
        window.addEventListener('clawbench-theme-change', listener)

        try {
          syncThemeFromSystem()
          expect(listener).not.toHaveBeenCalled()
          expect(document.documentElement.getAttribute('data-theme')).toBe('dracula')
        } finally {
          window.removeEventListener('clawbench-theme-change', listener)
        }
      })
    })
  })

  describe('startSystemThemeWatcher', () => {
    it('subscribes to the scheme change once and re-applies through syncThemeFromSystem', () => {
      const listeners = new Set<() => void>()
      vi.stubGlobal('matchMedia', vi.fn(() => ({
        matches: true,
        media: '(prefers-color-scheme: dark)',
        onchange: null,
        addEventListener: (_: string, cb: () => void) => { listeners.add(cb) },
        removeEventListener: (_: string, cb: () => void) => { listeners.delete(cb) },
        dispatchEvent: vi.fn(),
      })))
      const listener = vi.fn()
      try {
        localConfig.theme = 'auto'
        applyThemeAttributes('github-light')
        window.addEventListener('clawbench-theme-change', listener)

        // App.vue's registration runs on both cold start and post-login; a
        // second subscription would apply every scheme change twice.
        startSystemThemeWatcher()
        startSystemThemeWatcher()
        expect(listeners.size).toBe(1)

        for (const cb of [...listeners]) cb()
        expect(document.documentElement.getAttribute('data-theme')).toBe(getDefaultDarkTheme())
        expect(listener).toHaveBeenCalledTimes(1)
      } finally {
        window.removeEventListener('clawbench-theme-change', listener)
        vi.unstubAllGlobals()
        document.documentElement.removeAttribute('data-theme')
        document.documentElement.removeAttribute('data-theme-base')
        localConfig.theme = 'auto'
      }
    })
  })
})


describe('patchAgentField', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    mockedApiPatch.mockResolvedValue({})
    mockLoadAgents.mockResolvedValue(undefined)
  })

  // These fields are server-derived: the client only sends a flat payload while
  // the stored/mirrored shape differs (per model, closed over implications, or
  // resolved from the cookie). Mirroring locally would show a value the server
  // never stored, so the list must be re-fetched instead.
  it.each([
    'project_scope',
    'acp_command',
    'mcp_servers',
    'preferred_config_options',
    'tool_policy',
  ])('re-fetches instead of mirroring for %s', async (field) => {
    await patchAgentField('a1', field, 'value')

    expect(mockedApiPatch).toHaveBeenCalledWith('/api/agents', { id: 'a1', [field]: 'value' })
    expect(mockLoadAgents).toHaveBeenCalledWith(true)
    expect(mockUpdateAgentField).not.toHaveBeenCalled()
  })

  // A plain scalar CAN be mirrored, so it must not pay for a full reload.
  it('mirrors a locally representable field without re-fetching', async () => {
    await patchAgentField('a1', 'preferred_model', 'gpt-5')

    expect(mockedApiPatch).toHaveBeenCalledWith('/api/agents', { id: 'a1', preferred_model: 'gpt-5' })
    expect(mockUpdateAgentField).toHaveBeenCalledWith('a1', 'preferredModel', 'gpt-5')
    expect(mockLoadAgents).not.toHaveBeenCalledWith(true)
  })
})

describe('screenshot hotkey reconciliation', () => {
  type NativeStub = Record<string, unknown>

  function installNative(stub: NativeStub) {
    ;(window as unknown as { ClawBenchNative?: NativeStub }).ClawBenchNative = stub
  }

  afterEach(() => {
    delete (window as unknown as { ClawBenchNative?: NativeStub }).ClawBenchNative
  })

  it('adopts the shell’s binding without echoing it back', async () => {
    const setScreenshotHotkey = vi.fn()
    installNative({
      getScreenshotHotkey: vi
        .fn()
        .mockResolvedValue({ hotkey: 'Ctrl+Shift+A', registered: true, enabled: true }),
      setScreenshotHotkey,
      setScreenshotHotkeyEnabled: vi.fn(),
    })
    localConfig.screenshotHotkey = 'F1'
    localConfig.screenshotHotkeyEnabled = true
    mockedApiGet.mockResolvedValue({})

    const { loadConfig } = useSettingsConfig()
    await loadConfig()

    await vi.waitFor(() => expect(localConfig.screenshotHotkey).toBe('Ctrl+Shift+A'))
    // The shell already applied it; re-registering would be a needless IPC
    // round trip (and could surface a second failure toast).
    expect(setScreenshotHotkey).not.toHaveBeenCalled()
  })

  it('adopts a shell that reports the hotkey switched off', async () => {
    installNative({
      getScreenshotHotkey: vi
        .fn()
        .mockResolvedValue({ hotkey: 'F1', registered: false, enabled: false }),
      setScreenshotHotkey: vi.fn(),
      setScreenshotHotkeyEnabled: vi.fn(),
    })
    localConfig.screenshotHotkey = 'F1'
    localConfig.screenshotHotkeyEnabled = true
    mockedApiGet.mockResolvedValue({})

    const { loadConfig } = useSettingsConfig()
    await loadConfig()

    await vi.waitFor(() => expect(localConfig.screenshotHotkeyEnabled).toBe(false))
  })

  it('says when enabling fell back to the default key, and keeps the saved binding', async () => {
    const setScreenshotHotkeyEnabled = vi.fn().mockResolvedValue({
      ok: true,
      fellBack: true,
      hotkey: 'F1',
    })
    installNative({
      getScreenshotHotkey: vi.fn().mockResolvedValue({
        hotkey: 'Ctrl+Shift+A',
        registered: false,
        enabled: true,
        fallbackHotkey: 'F1',
      }),
      setScreenshotHotkey: vi.fn(),
      setScreenshotHotkeyEnabled,
    })
    localConfig.screenshotHotkey = 'Ctrl+Shift+A'
    localConfig.screenshotHotkeyEnabled = true

    const { setLocalConfig } = useSettingsConfig()
    setLocalConfig('screenshotHotkeyEnabled', true)

    await vi.waitFor(() => expect(mockToastShow).toHaveBeenCalled())
    expect(setScreenshotHotkeyEnabled).toHaveBeenCalledWith(true)
    const [message, opts] = mockToastShow.mock.calls[0]
    expect(message).toContain('F1')
    expect(opts).toMatchObject({ type: 'info', icon: 'warning' })
    await vi.waitFor(() => expect(localConfig.screenshotHotkey).toBe('Ctrl+Shift+A'))
  })

  it('pushes the local binding when the shell has none yet', async () => {
    const setScreenshotHotkey = vi.fn()
    const setScreenshotHotkeyEnabled = vi.fn()
    installNative({
      getScreenshotHotkey: vi.fn().mockResolvedValue({ hotkey: '', registered: false }),
      setScreenshotHotkey,
      setScreenshotHotkeyEnabled,
    })
    localConfig.screenshotHotkey = 'Alt+F9'
    localConfig.screenshotHotkeyEnabled = true
    mockedApiGet.mockResolvedValue({})

    const { loadConfig } = useSettingsConfig()
    await loadConfig()

    await vi.waitFor(() => expect(setScreenshotHotkey).toHaveBeenCalledWith('Alt+F9'))
    expect(setScreenshotHotkeyEnabled).toHaveBeenCalledWith(true)
  })
})

// ── server language reconcile ──
//
// The server's `language` is GLOBAL: it drives IM push titles and the AI
// session auto-rename for every client. A browser that never picked a language
// must not overwrite it with its navigator.language guess — a fresh headless
// Chromium (en-US, empty storage) did exactly that and flipped a Chinese
// server to English.
describe('server language reconcile', () => {
  beforeEach(() => {
    vi.resetAllMocks()
  })

  afterEach(() => {
    localStorage.removeItem('clawbench-locale')
    localStorage.removeItem('clawbench-settings-locale')
  })

  it('does not push a guessed locale when this browser has never stored one', async () => {
    localStorage.removeItem('clawbench-locale')
    localStorage.removeItem('clawbench-settings-locale')
    vi.resetModules()
    const { apiGet: freshApiGet, apiPatch: freshApiPatch } = await import('@/utils/api')
    vi.mocked(freshApiGet).mockResolvedValue({ language: 'zh' })
    vi.mocked(freshApiPatch).mockResolvedValue({})

    const { useSettingsConfig: fresh } = await import('@/composables/useSettingsConfig')
    await fresh().loadConfig()

    expect(freshApiPatch).not.toHaveBeenCalled()
  })

  it('pushes the stored locale when the server disagrees', async () => {
    localStorage.setItem('clawbench-locale', 'zh')
    vi.resetModules()
    const { apiGet: freshApiGet, apiPatch: freshApiPatch } = await import('@/utils/api')
    vi.mocked(freshApiGet).mockResolvedValue({ language: 'en' })
    vi.mocked(freshApiPatch).mockResolvedValue({})

    const { useSettingsConfig: fresh } = await import('@/composables/useSettingsConfig')
    await fresh().loadConfig()

    expect(freshApiPatch).toHaveBeenCalledWith('/api/config', { language: 'zh' })
  })
})
