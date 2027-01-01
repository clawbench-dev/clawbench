import { describe, expect, it, vi, beforeEach } from 'vitest'

// The apiPost seam is the only way out of this composable, so it is mocked and
// inspected; the toast and the agent cache are asserted through their mocks so a
// regression in either direction (wrong message, list never applied) fails here.
const mockApiPost = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...args: any[]) => mockApiPost(...args),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

const mockApplyModels = vi.fn()
const mockApplyACPState = vi.fn()
const mockCanRefreshAgentState = vi.fn()
const mockGetAgent = vi.fn()
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    canRefreshAgentState: (...args: any[]) => mockCanRefreshAgentState(...args),
    getAgent: (...args: any[]) => mockGetAgent(...args),
  }),
  applyRefreshedModelList: (...args: any[]) => mockApplyModels(...args),
  applyRefreshedACPState: (...args: any[]) => mockApplyACPState(...args),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

import { AGENT_REFRESH_TIMEOUT_MS, useAgentRefresh } from '@/composables/useAgentRefresh'

describe('useAgentRefresh', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockApiPost.mockResolvedValue({ models: [], acpState: null })
    mockCanRefreshAgentState.mockReturnValue(true)
    // The refresh moved to the HARNESS the agent runs on, so the composable
    // resolves the harness id off the agent cache first.
    mockGetAgent.mockImplementation((id: string) => (id ? { id, harnessId: 'h-' + id } : null))
  })

  it('asks the backend with a budget that outlives the default 10s probe', async () => {
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockApiPost).toHaveBeenCalledWith(
      '/api/harnesses/h-codebuddy/refresh-models',
      {},
      { timeoutMs: AGENT_REFRESH_TIMEOUT_MS },
    )
    // The constant exists because the default aborts a healthy ACP handshake.
    expect(AGENT_REFRESH_TIMEOUT_MS).toBeGreaterThan(60_000)
  })

  it('stays quiet on success when asked to (the post-switch probe)', async () => {
    mockApiPost.mockResolvedValue({ models: [{ id: 'm', name: 'M' }] })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh({ silent: true })

    // The lists still land — silence is about the toast, not the work.
    expect(mockApplyModels).toHaveBeenCalledWith('codebuddy', [{ id: 'm', name: 'M' }])
    expect(mockToastShow).not.toHaveBeenCalled()
  })

  it('still reports a failure when silent, so empty pickers are explained', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'ModelDiscoveryFailed' })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh({ silent: true })

    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.discoveryFailed', expect.any(Object))
  })

  it('treats "this backend reports nothing" as an answer when silent', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'ModelDiscoveryNotSupported' })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh({ silent: true })

    expect(mockToastShow).not.toHaveBeenCalled()
  })

  it('applies an EMPTY model list, because "the agent offers nothing" is a real answer', async () => {
    mockApiPost.mockResolvedValue({ models: [] })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockApplyModels).toHaveBeenCalledWith('codebuddy', [])
    expect(mockApplyACPState).not.toHaveBeenCalled()
    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.refreshSuccess', expect.objectContaining({ type: 'success' }))
  })

  it('leaves the model list alone when the backend does not report one', async () => {
    mockApiPost.mockResolvedValue({ acpState: { commands: ['/a'] } })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockApplyModels).not.toHaveBeenCalled()
    expect(mockApplyACPState).toHaveBeenCalledWith('codebuddy', { commands: ['/a'] })
  })

  it('reports a missing CLI as a warning rather than a generic failure', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'CLINotFound' })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.cliNotFound', expect.objectContaining({ type: 'warning' }))
  })

  it('names the reason for an unsupported agent', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'ModelDiscoveryNotSupported' })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.discoveryNotSupported', expect.objectContaining({ type: 'warning' }))
  })

  it('shows the backend detail when discovery failed, so an install layout can be told apart from a transient error', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'ModelDiscoveryFailed', detail: { detail: 'probed /opt/x, /usr/y' } })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockToastShow).toHaveBeenCalledWith(
      'chat.sessionSetting.discoveryFailedWithDetail:{"detail":"probed /opt/x, /usr/y"}',
      expect.objectContaining({ type: 'warning' }),
    )
  })

  it('falls back to the plain discovery-failed message when there is no detail', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'ModelDiscoveryFailed' })
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.discoveryFailed', expect.objectContaining({ type: 'warning' }))
  })

  it('reports an unrecognized failure generically', async () => {
    mockApiPost.mockRejectedValue(new Error('network down'))
    const { refresh } = useAgentRefresh(() => 'codebuddy')
    await refresh()

    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.refreshFailed', expect.objectContaining({ type: 'warning' }))
  })

  it('never sends a probe without an agent, and never runs two at once', async () => {
    const noAgent = useAgentRefresh(() => '')
    await noAgent.refresh()
    expect(mockApiPost).not.toHaveBeenCalled()

    let finish: (v: unknown) => void = () => {}
    mockApiPost.mockReturnValue(new Promise(resolve => { finish = resolve }))
    const { refresh, refreshing } = useAgentRefresh(() => 'codebuddy')
    const first = refresh()
    expect(refreshing.value).toBe(true)
    await refresh() // dropped: a second click must not start a second probe
    expect(mockApiPost).toHaveBeenCalledTimes(1)

    finish({ models: [] })
    await first
    expect(refreshing.value).toBe(false)
  })

  it('follows the agent cache for whether the action is offered', () => {
    mockCanRefreshAgentState.mockReturnValue(false)
    const { canRefresh } = useAgentRefresh(() => 'builtin')
    expect(canRefresh.value).toBe(false)
    expect(mockCanRefreshAgentState).toHaveBeenCalledWith('builtin')
  })
})
