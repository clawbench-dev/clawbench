import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useAgents, resetAgents, updateACPModelList, applyResolvedModelList, restoreACPModelView, applyRefreshedModelList, applyRefreshedACPState, populateACPStateFromCache, registerIdentityUpdaters, invalidateACPStateCache } from '@/composables/useAgents'

// ── Controllable useGlobalEvents fake ──
// useAgents wires an onEvent handler so the async model discovery broadcast
// (`agents_updated`) forces a reload. useAgents loads useGlobalEvents with a
// dynamic import (see useAgents.ts) to avoid a TDZ from the
// useAgents → useGlobalEvents → useNotification → useSettingsConfig → useAgents
// import cycle, so the fake keeps a registry of handlers and tests wait for the
// registration to land before emitting.
const wsHolder = vi.hoisted(() => ({
  handlers: [] as Array<(event: string, data: unknown) => void>,
}))
vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({
    onEvent: (handler: (event: string, data: unknown) => void) => {
      wsHolder.handlers.push(handler)
      return () => {
        const i = wsHolder.handlers.indexOf(handler)
        if (i >= 0) wsHolder.handlers.splice(i, 1)
      }
    },
  }),
}))

/** Wait for the deferred (dynamic-import) registration, then dispatch to every handler. */
async function emitGlobalEvent(event: string, data: unknown) {
  for (let i = 0; i < 10 && wsHolder.handlers.length === 0; i++) {
    await Promise.resolve()
  }
  for (const h of [...wsHolder.handlers]) h(event, data)
}

// Mock apiGet/apiPatch/apiPost/apiDelete to control agent data
const mockApiGet = vi.fn()
const mockApiPatch = vi.fn()
const mockApiPost = vi.fn()
const mockApiDelete = vi.fn()
const mockApiPut = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: any[]) => mockApiGet(...args),
  apiPatch: (...args: any[]) => mockApiPatch(...args),
  apiPost: (...args: any[]) => mockApiPost(...args),
  apiDelete: (...args: any[]) => mockApiDelete(...args),
  apiPut: (...args: any[]) => mockApiPut(...args),
}))

// Mock useLocale gt function
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

// Mock useSessionIdentity functions used by populateACPStateFromCache and loadAgents
const mockUpdateModeState = vi.fn()
const mockUpdateThinkingEffortState = vi.fn()
const mockUpdateCommandState = vi.fn()
const mockUpdateAvailableModes = vi.fn()
const mockUpdateAvailableThinkingEfforts = vi.fn()
const mockUpdateUsageState = vi.fn()
const _currentAgentId = { value: '' }
vi.mock('@/composables/useSessionIdentity.ts', () => ({
  updateModeState: (...args: any[]) => mockUpdateModeState(...args),
  updateThinkingEffortState: (...args: any[]) => mockUpdateThinkingEffortState(...args),
  updateCommandState: (...args: any[]) => mockUpdateCommandState(...args),
  updateAvailableModes: (...args: any[]) => mockUpdateAvailableModes(...args),
  updateAvailableThinkingEfforts: (...args: any[]) => mockUpdateAvailableThinkingEfforts(...args),
  updateUsageState: (...args: any[]) => mockUpdateUsageState(...args),
  get currentAgentId() { return _currentAgentId },
}))

const mockUpdatePlanEntries = vi.fn()
vi.mock('@/composables/usePlanProgress', () => ({
  updatePlanEntries: (...args: any[]) => mockUpdatePlanEntries(...args),
}))

describe('useAgents', () => {
  const { agents, defaultAgentId, agentsLoaded, loadAgents, getAgentBackend, getAgentName,
    isDefaultAgent, getDefaultModelId, getAgentModels, isMultiModel,
    getAgent, getAgentModel, getAgentDefaultModelName, agentHeaderTitle,
    syncModelFromAgent, getAgentThinkingEffortLevels, hasThinkingEffortLevels,
    updateAgentField, canRefreshModels, supportsQRLogin, agentLoginHint, getEffectiveThinkingEffort,
    agentCanResume, supportsACP, isAgentModelInitPending, agentModelSyncError, agentModelSyncAttempt,
    setDefaultAgent, duplicateAgent, createAcpAgent, deleteAgent, rescanAgents, reorderAgents, hasPreferredMode, applyRefreshedModelList, selectableAgents, resolveModelSelection, getAgentAvailableConfigOptions } = useAgents()

  const mockReconcileModelSelection = vi.fn()

  // Register mock identity updaters — normally done by useSessionIdentity at
  // module evaluation time, but that module is mocked so we wire manually.
  // resetAgents() clears the updaters, so we need a helper to re-register.
  function registerMocks() {
    registerIdentityUpdaters({
      updateAvailableModes: (...args: any[]) => mockUpdateAvailableModes(...args),
      updateAvailableThinkingEfforts: (...args: any[]) => mockUpdateAvailableThinkingEfforts(...args),
      updateCommandState: (...args: any[]) => mockUpdateCommandState(...args),
      currentAgentId: _currentAgentId,
      reconcileModelSelection: mockReconcileModelSelection,
    })
  }
  registerMocks()

  const testAgents = [
    {
      id: 'claude',
      name: 'Claude',
      backend: 'claude',
      canRefreshModels: true,
      supportsQRLogin: true,
      loginHint: '运行 claude 登录',
      models: [
        { id: 'claude-3.5', name: 'Claude 3.5 Sonnet', default: true },
        { id: 'claude-3-haiku', name: 'Claude 3 Haiku', default: false },
      ],
      thinkingEffortLevels: ['low', 'medium', 'high', 'xhigh', 'max'],
    },
    {
      id: 'gpt',
      name: 'GPT-4',
      backend: 'gpt',
      canRefreshModels: true,
      models: [{ id: 'gpt-4o', name: 'GPT-4o', default: true }],
      thinkingEffortLevels: ['low', 'medium', 'high'],
    },
    {
      id: 'simple',
      name: 'Simple Agent',
      backend: 'simple',
      models: [],
      canRefreshModels: false,
      // no thinkingEffortLevels — unsupported backend
    },
  ]

  beforeEach(async () => {
    // Reset agents state
    agents.value = []
    defaultAgentId.value = ''
    mockApiGet.mockReset()
    mockReconcileModelSelection.mockReset()
    _currentAgentId.value = ''
    // resetAgents() (called by some tests) drops the registered updaters.
    registerMocks()

    // testAgents objects are module-level and shared across tests; clear any
    // `disabled` flag a previous test set so state cannot leak forward.
    for (const a of testAgents) delete (a as { disabled?: boolean }).disabled

    // Load test agents
    mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude' })
    await loadAgents()
  })

  // --- selectableAgents (new-entry pickers hide disabled agents) ---

  describe('selectableAgents', () => {
    it('returns every agent when none is disabled', () => {
      expect(selectableAgents.value).toHaveLength(3)
    })

    it('filters out disabled agents', () => {
      agents.value[1].disabled = true
      const ids = selectableAgents.value.map(a => a.id)
      expect(ids).toEqual(['claude', 'simple'])
    })

    it('exposes disabled agents through the raw list (existing views still see them)', () => {
      agents.value[0].disabled = true
      // The raw list keeps every agent so existing sessions/tasks and the
      // settings roster still resolve the disabled one by id.
      expect(agents.value).toHaveLength(3)
      expect(selectableAgents.value).toHaveLength(2)
    })

    // A built-in agent runs on the model providers the user configured, so with
    // none configured it cannot answer a turn: offering it in the picker only
    // creates a session that fails on the first message.
    it('hides a built-in agent that has no usable model', () => {
      agents.value = [{
        id: 'builtin-empty',
        name: 'ClawBench Agent',
        backend: 'builtin',
        builtinBackend: true,
        models: [],
      }] as typeof agents.value
      expect(selectableAgents.value).toHaveLength(0)
    })

    it('keeps a built-in agent that has models, and keeps a non-built-in agent whose list is still empty', () => {
      agents.value = [
        {
          id: 'builtin-ready',
          name: 'ClawBench Agent',
          backend: 'builtin',
          builtinBackend: true,
          models: [{ id: 'p1:gpt-4o', name: 'gpt-4o', default: true }],
        },
        {
          // An ACP agent whose list has not been reported yet is "unknown",
          // not "unusable" — it must stay selectable.
          id: 'acp-unreported',
          name: 'Claude',
          backend: 'claude',
          models: [],
        },
      ] as typeof agents.value
      expect(selectableAgents.value.map(a => a.id)).toEqual(['builtin-ready', 'acp-unreported'])
    })
  })

  // --- loadAgents ---

  describe('loadAgents', () => {
    it('loads agents from the API', async () => {
      expect(agents.value).toHaveLength(3)
      expect(agents.value[0].id).toBe('claude')
    })

    it('sets defaultAgentId from API response', async () => {
      expect(defaultAgentId.value).toBe('claude')
    })

    // agentsLoaded is the authority signal the agent detail view uses to tell a
    // removed agent from a not-yet-fetched one. It must only flip on success.
    it('marks the list as loaded after a successful fetch', async () => {
      expect(agentsLoaded.value).toBe(true)
    })

    it('does NOT mark the list as loaded when the fetch fails', async () => {
      resetAgents()
      expect(agentsLoaded.value).toBe(false)

      mockApiGet.mockRejectedValue(new Error('Network error'))
      await loadAgents()
      expect(agentsLoaded.value).toBe(false)
    })

    it('re-resolves the current session model after an agents_updated reload', async () => {
      _currentAgentId.value = 'claude'

      await loadAgents(true)

      expect(mockReconcileModelSelection).toHaveBeenCalledWith('claude')
    })

    it('clears the loaded flag on reset', () => {
      expect(agentsLoaded.value).toBe(true)
      resetAgents()
      expect(agentsLoaded.value).toBe(false)
    })

    it('caches result and does not re-fetch', async () => {
      await loadAgents()
      expect(mockApiGet).toHaveBeenCalledTimes(1) // only the beforeEach call
    })

    it('handles API error gracefully', async () => {
      agents.value = []
      mockApiGet.mockRejectedValue(new Error('Network error'))
      await loadAgents()
      expect(agents.value).toHaveLength(0)
    })

    it('handles null agents array', async () => {
      agents.value = []
      mockApiGet.mockResolvedValue({ agents: null })
      await loadAgents()
      expect(agents.value).toEqual([])
    })

    it('handles missing defaultAgent', async () => {
      defaultAgentId.value = ''
      agents.value = []
      mockApiGet.mockResolvedValue({ agents: testAgents })
      await loadAgents()
      expect(defaultAgentId.value).toBe('')
    })
  })

  // --- getAgentBackend ---

  describe('getAgentBackend', () => {
    it('returns the backend for a known agent', () => {
      expect(getAgentBackend('claude')).toBe('claude')
    })

    it('returns empty string for unknown agent', () => {
      expect(getAgentBackend('nonexistent')).toBe('')
    })

    it('returns empty string for empty string', () => {
      expect(getAgentBackend('')).toBe('')
    })
  })

  // --- getAgentName ---

  describe('getAgentName', () => {
    it('returns the name for a known agent', () => {
      expect(getAgentName('claude')).toBe('Claude')
    })

    it('returns agentId for unknown agent', () => {
      expect(getAgentName('unknown-id')).toBe('unknown-id')
    })

    it('returns i18n default key for empty string', () => {
      expect(getAgentName('')).toBe('agents.defaultAssistant')
    })
  })

  // --- isDefaultAgent ---

  describe('isDefaultAgent', () => {
    it('returns true for the default agent', () => {
      expect(isDefaultAgent('claude')).toBe(true)
    })

    it('returns false for non-default agent', () => {
      expect(isDefaultAgent('gpt')).toBe(false)
    })

    it('returns false when defaultAgentId is empty', () => {
      defaultAgentId.value = ''
      expect(isDefaultAgent('claude')).toBe(false)
    })
  })

  // --- getDefaultModelId ---

  describe('getDefaultModelId', () => {
    it('returns the model marked as default', () => {
      expect(getDefaultModelId('claude')).toBe('claude-3.5')
    })

    it('returns the first model if none is marked default', () => {
      // gpt has only one model which is default
      expect(getDefaultModelId('gpt')).toBe('gpt-4o')
    })

    it('returns empty string for agent with no models', () => {
      expect(getDefaultModelId('simple')).toBe('')
    })

    it('returns empty string for unknown agent', () => {
      expect(getDefaultModelId('nonexistent')).toBe('')
    })

    it('keeps an explicit preferredModel the list no longer offers', () => {
      // Replace the entry instead of mutating it: `testAgents` is a module-level
      // fixture shared with every other test in this file.
      agents.value = agents.value.map(a =>
        a.id === 'claude' ? { ...a, preferredModel: 'claude-retired' } : a,
      )

      // An explicit default is a pin (enterprise catalogue / BYOK): the
      // backend refuses to push it over ACP, so the chip must not silently
      // move to the list default either.
      expect(getDefaultModelId('claude')).toBe('claude-retired')
      expect(getAgentDefaultModelName('claude')).toBe('claude-retired')
    })

    it('drops a scoped preferredModel whose provider is gone', () => {
      agents.value = agents.value.map(a =>
        a.id === 'claude' ? { ...a, preferredModel: 'p9:claude-retired' } : a,
      )

      expect(getDefaultModelId('claude')).toBe('claude-3.5')
      expect(getAgentDefaultModelName('claude')).toBe('Claude 3.5 Sonnet')
    })

    it('keeps preferredModel while the list is empty (discovery has not reported yet)', () => {
      agents.value = agents.value.map(a =>
        a.id === 'simple' ? { ...a, preferredModel: 'unreported-model' } : a,
      )

      expect(getDefaultModelId('simple')).toBe('unreported-model')
    })
  })

  // --- resolveModelSelection ---

  describe('resolveModelSelection', () => {
    it('keeps a candidate the list still offers and refreshes its name', () => {
      agents.value = agents.value.map(a =>
        a.id === 'claude'
          ? { ...a, models: [{ id: 'claude-3.5', name: 'Claude 3.5 (renamed)', default: true }] }
          : a,
      )

      expect(resolveModelSelection('claude', 'claude-3.5')).toEqual({
        modelId: 'claude-3.5',
        modelName: 'Claude 3.5 (renamed)',
        retired: false,
      })
    })

    it('falls back to the new default when the candidate was retired', () => {
      agents.value = agents.value.map(a =>
        a.id === 'claude'
          ? {
              ...a,
              models: [
                { id: 'claude-4', name: 'Claude 4', default: true },
                { id: 'claude-3-haiku', name: 'Claude 3 Haiku', default: false },
              ],
            }
          : a,
      )

      expect(resolveModelSelection('claude', 'claude-3.5')).toEqual({
        modelId: 'claude-4',
        modelName: 'Claude 4',
        retired: true,
      })
    })

    it('keeps an unknown candidate while the list is empty', () => {
      expect(resolveModelSelection('simple', 'not-yet-discovered')).toEqual({
        modelId: 'not-yet-discovered',
        modelName: 'not-yet-discovered',
        retired: false,
      })
    })

    it('returns the agent default for an empty candidate', () => {
      expect(resolveModelSelection('claude', '')).toEqual({
        modelId: 'claude-3.5',
        modelName: 'Claude 3.5 Sonnet',
        retired: false,
      })
    })

    // Regression: the chip showed「默认」for an in-process (built-in) agent with a
    // bound provider whose session row had model='' — the backend had already
    // sent the provider model (models=[deepseek-…, default:true]) yet the chip
    // came out empty, because this path never consulted the list's own default
    // when there was no candidate to resolve. The list is authoritative: with no
    // candidate the chip must show the agent's default, never nothing.
    it('shows the list default when the candidate is empty (built-in agent, empty chat_sessions.model)', () => {
      agents.value = agents.value.map(a =>
        a.id === 'simple'
          ? {
              ...a,
              providerModels: [{ id: 'deepseek-v4.1-flash', name: 'deepseek-v4.1-flash', default: false }],
              models: [{ id: 'deepseek-v4.1-flash', name: 'deepseek-v4.1-flash', default: true }],
            }
          : a,
      )

      expect(resolveModelSelection('simple', '')).toEqual({
        modelId: 'deepseek-v4.1-flash',
        modelName: 'deepseek-v4.1-flash',
        retired: false,
      })
    })

    // Only a genuinely list-less agent may leave the chip empty (the ACP
    // "not reported yet" state, which renders the placeholder on purpose).
    it('leaves the chip empty only when the list is empty too', () => {
      expect(resolveModelSelection('simple', '')).toEqual({
        modelId: '',
        modelName: '',
        retired: false,
      })
    })
  })

  // --- getAgentModels ---

  describe('getAgentModels', () => {
    it('returns models for a known agent', () => {
      const models = getAgentModels('claude')
      expect(models).toHaveLength(2)
      expect(models[0].id).toBe('claude-3.5')
    })

    it('returns empty array for agent with no models', () => {
      expect(getAgentModels('simple')).toEqual([])
    })

    it('returns empty array for unknown agent', () => {
      expect(getAgentModels('nonexistent')).toEqual([])
    })
  })

  // --- isMultiModel ---

  describe('isMultiModel', () => {
    it('returns true for agent with multiple models', () => {
      expect(isMultiModel('claude')).toBe(true)
    })

    it('returns false for agent with single model', () => {
      expect(isMultiModel('gpt')).toBe(false)
    })

    it('returns false for agent with no models', () => {
      expect(isMultiModel('simple')).toBe(false)
    })

    it('returns false for unknown agent', () => {
      expect(isMultiModel('nonexistent')).toBe(false)
    })
  })

  // --- getAgent ---

  describe('getAgent', () => {
    it('returns the agent object for a known id', () => {
      const agent = getAgent('claude')
      expect(agent).toBeDefined()
      expect(agent!.id).toBe('claude')
      expect(agent!.name).toBe('Claude')
    })

    it('returns undefined for unknown id', () => {
      expect(getAgent('nonexistent')).toBeUndefined()
    })
  })

  // --- getAgentModel ---

  describe('getAgentModel', () => {
    it('returns a specific model by id', () => {
      const model = getAgentModel('claude', 'claude-3-haiku')
      expect(model).toBeDefined()
      expect(model!.id).toBe('claude-3-haiku')
      expect(model!.name).toBe('Claude 3 Haiku')
    })

    it('returns undefined for unknown model id', () => {
      expect(getAgentModel('claude', 'nonexistent')).toBeUndefined()
    })

    it('returns undefined for unknown agent', () => {
      expect(getAgentModel('nonexistent', 'any')).toBeUndefined()
    })
  })

  // --- getAgentDefaultModelName ---

  describe('getAgentDefaultModelName', () => {
    it('returns the default model name', () => {
      expect(getAgentDefaultModelName('claude')).toBe('Claude 3.5 Sonnet')
    })

    it('returns the model id if model not found', () => {
      // Agent with no models → getDefaultModelId returns ''
      expect(getAgentDefaultModelName('simple')).toBe('')
    })

    it('returns model id for unknown agent', () => {
      expect(getAgentDefaultModelName('nonexistent')).toBe('')
    })
  })

  // --- agentHeaderTitle ---

  describe('agentHeaderTitle', () => {
    it('returns name for a known agent', () => {
      expect(agentHeaderTitle('claude')).toBe('Claude')
    })

    // No placeholder fallback: the header shows a skeleton during a switch and
    // otherwise renders nothing, so an unknown agent must yield '' (a placeholder
    // string would only flash mid-switch).
    it('returns empty string for empty agentId', () => {
      expect(agentHeaderTitle('')).toBe('')
    })
  })

  // --- syncModelFromAgent ---

  describe('syncModelFromAgent', () => {
    it('returns default model id and name for known agent', () => {
      const result = syncModelFromAgent('claude')
      expect(result.modelId).toBe('claude-3.5')
      expect(result.modelName).toBe('Claude 3.5 Sonnet')
    })

    it('returns empty strings for agent with no models', () => {
      const result = syncModelFromAgent('simple')
      expect(result.modelId).toBe('')
      expect(result.modelName).toBe('')
    })

    it('returns empty strings for unknown agent', () => {
      const result = syncModelFromAgent('nonexistent')
      expect(result.modelId).toBe('')
      expect(result.modelName).toBe('')
    })

    it('returns model id as name when model lookup fails', () => {
      // Create a scenario where getDefaultModelId returns a valid id
      // but getAgentModels returns empty (shouldn't happen in practice but test edge case)
      const result = syncModelFromAgent('simple')
      expect(result.modelId).toBe('')
      expect(result.modelName).toBe('')
    })
  })

  // --- getAgentThinkingEffortLevels ---

  describe('getAgentAvailableConfigOptions', () => {
    // The settings page builds its pickers from this list, so it must be driven
    // by what the agent actually reported for the default model (issue #746) —
    // a hardcoded list would offer options the agent rejects.
    it('returns the cached generic options for the agent', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: testAgents, defaultAgent: 'claude',
        acpStates: {
          claude: {
            configOptions: [
              {
                configId: 'fast-mode', name: 'Fast mode', category: 'model_config',
                type: 'select', currentValueId: 'off',
                values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
              },
            ],
          },
        },
      })
      await loadAgents()

      const opts = getAgentAvailableConfigOptions('claude')
      expect(opts).toHaveLength(1)
      expect(opts[0].configId).toBe('fast-mode')
      expect(opts[0].values?.map(v => v.id)).toEqual(['off', 'on'])
    })

    it('returns an empty list for an agent that reported none', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: testAgents, defaultAgent: 'claude',
        acpStates: { claude: { configOptions: [] } },
      })
      await loadAgents()

      expect(getAgentAvailableConfigOptions('claude')).toEqual([])
    })

    it('returns an empty list for an unknown agent instead of throwing', () => {
      expect(getAgentAvailableConfigOptions('no-such-agent')).toEqual([])
    })
  })

  describe('getAgentThinkingEffortLevels', () => {
    it('returns thinking effort levels for an agent with levels', () => {
      const levels = getAgentThinkingEffortLevels('claude')
      expect(levels).toEqual(['low', 'medium', 'high', 'xhigh', 'max'])
    })

    it('returns levels for another agent with different levels', () => {
      const levels = getAgentThinkingEffortLevels('gpt')
      expect(levels).toEqual(['low', 'medium', 'high'])
    })

    it('returns empty array for agent without thinking effort levels', () => {
      const levels = getAgentThinkingEffortLevels('simple')
      expect(levels).toEqual([])
    })

    it('returns empty array for unknown agent', () => {
      const levels = getAgentThinkingEffortLevels('nonexistent')
      expect(levels).toEqual([])
    })
  })

  // --- hasThinkingEffortLevels ---

  describe('hasThinkingEffortLevels', () => {
    it('returns true for agent with thinking effort levels', () => {
      expect(hasThinkingEffortLevels('claude')).toBe(true)
    })

    it('returns true for another agent with levels', () => {
      expect(hasThinkingEffortLevels('gpt')).toBe(true)
    })

    it('returns false for agent without thinking effort levels', () => {
      expect(hasThinkingEffortLevels('simple')).toBe(false)
    })

    it('returns false for unknown agent', () => {
      expect(hasThinkingEffortLevels('nonexistent')).toBe(false)
    })
  })

  // --- hasPreferredMode ---

  describe('hasPreferredMode', () => {
    it('returns false when agent has no preferredMode', () => {
      expect(hasPreferredMode('claude')).toBe(false)
    })

    it('returns true when agent has preferredMode set', () => {
      updateAgentField('claude', 'preferredMode', 'code')
      expect(hasPreferredMode('claude')).toBe(true)
    })

    it('returns false for unknown agent', () => {
      expect(hasPreferredMode('nonexistent')).toBe(false)
    })
  })

  // --- resetAgents ---

  describe('resetAgents', () => {
    it('clears agents and defaultAgentId', async () => {
      // After beforeEach, agents are loaded
      expect(agents.value).toHaveLength(3)
      expect(defaultAgentId.value).toBe('claude')

      resetAgents()
      registerMocks()

      expect(agents.value).toEqual([])
      expect(defaultAgentId.value).toBe('')
    })

    it('clears loadPromise so next loadAgents re-fetches', async () => {
      // After beforeEach, loadAgents is cached (loadPromise was set and cleared)
      // Reset should clear the cache so a new loadAgents() triggers an API call
      const callCountBefore = mockApiGet.mock.calls.length
      await loadAgents()
      expect(mockApiGet.mock.calls.length).toBe(callCountBefore) // cached, no new call

      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'gpt' })
      await loadAgents()
      expect(mockApiGet.mock.calls.length).toBe(callCountBefore + 1) // new API call made

      // New default loaded
      expect(defaultAgentId.value).toBe('gpt')
    })
  })

  // --- concurrent loadAgents deduplication ---

  describe('loadAgents deduplication', () => {
    it('uses cached result when agents already loaded', async () => {
      // Agents were loaded in beforeEach — second call should be a no-op
      const callCountBefore = mockApiGet.mock.calls.length
      await loadAgents()
      // Should not have made another API call
      expect(mockApiGet.mock.calls.length).toBe(callCountBefore)
    })

    it('shares the same load promise for concurrent callers', async () => {
      agents.value = []
      mockApiGet.mockReset()

      // Create a slow-resolving mock so both calls overlap
      let resolveApi: (v: any) => void
      const slowPromise = new Promise(r => { resolveApi = r })
      mockApiGet.mockReturnValue(slowPromise)

      // Start both calls before the API resolves
      const p1 = loadAgents()
      const p2 = loadAgents()

      // Resolve the API call
      resolveApi!({ agents: testAgents })

      await Promise.all([p1, p2])

      // Only one API call should have been made (deduplication via loadPromise)
      expect(mockApiGet).toHaveBeenCalledTimes(1)
      expect(agents.value).toHaveLength(3)
    })
  })

  // --- agents_updated global event ---
  //
  // Model discovery runs in a background goroutine after startup and the
  // server broadcasts `agents_updated` on completion. The picker may already
  // have rendered with an empty model list, so the event must force a reload.

  describe('agents_updated event', () => {
    it('agents_updated 事件触发强制重载', async () => {
      // Load once so loadPromise is settled (beforeEach already did, but be explicit).
      await loadAgents()
      const callsBefore = mockApiGet.mock.calls.length

      await emitGlobalEvent('agents_updated', {})

      await flushPromises()
      expect(mockApiGet.mock.calls.length).toBeGreaterThan(callsBefore)
    })

    it('其他事件不触发重载', async () => {
      await loadAgents()
      const callsBefore = mockApiGet.mock.calls.length

      await emitGlobalEvent('some_other_event', {})

      await flushPromises()
      expect(mockApiGet.mock.calls.length).toBe(callsBefore)
    })

    it('reloads on clawbench-reconnect as a fallback for a lost subscription', async () => {
      // If the dynamic import that registers the agents_updated handler fails
      // (chunk load error, partial mock), the reload must not be lost forever.
      // The reconnect signal re-syncs other stale state, so it also re-pulls
      // the agents — one reconnect at worst instead of a manual rescan.
      await loadAgents()
      const callsBefore = mockApiGet.mock.calls.length

      window.dispatchEvent(new CustomEvent('clawbench-reconnect'))

      await flushPromises()
      expect(mockApiGet.mock.calls.length).toBeGreaterThan(callsBefore)
    })
  })

  // --- canRefreshModels ---

  describe('canRefreshModels', () => {
    it('returns true for agent with canRefreshModels=true', () => {
      expect(canRefreshModels('claude')).toBe(true)
    })

    it('returns true for another agent with canRefreshModels=true', () => {
      expect(canRefreshModels('gpt')).toBe(true)
    })

    it('returns false for agent with canRefreshModels=false', () => {
      expect(canRefreshModels('simple')).toBe(false)
    })

    it('returns false for unknown agent', () => {
      expect(canRefreshModels('nonexistent')).toBe(false)
    })

    it('returns false for empty string', () => {
      expect(canRefreshModels('')).toBe(false)
    })
  })

  // --- supportsQRLogin ---

  describe('supportsQRLogin', () => {
    it('returns the server capability for an agent that has it', () => {
      expect(supportsQRLogin('claude')).toBe(true)
    })

    it('returns false for an agent whose backend has no in-app sign-in', () => {
      expect(supportsQRLogin('gpt')).toBe(false)
    })

    it('returns false for unknown or empty ids', () => {
      expect(supportsQRLogin('')).toBe(false)
      expect(supportsQRLogin('nope')).toBe(false)
    })
  })

  // --- agentLoginHint ---

  describe('agentLoginHint', () => {
    it('returns the backend-declared hint', () => {
      expect(agentLoginHint('claude')).toBe('运行 claude 登录')
    })

    it('is empty for an agent without a hint or an unknown id', () => {
      expect(agentLoginHint('gpt')).toBe('')
      expect(agentLoginHint('')).toBe('')
      expect(agentLoginHint('nope')).toBe('')
    })
  })

  // --- updateAgentField ---

  describe('updateAgentField', () => {
    it('updates a field on an existing agent', () => {
      expect(getAgent('claude')!.preferredModel).toBeUndefined()
      updateAgentField('claude', 'preferredModel', 'claude-3-haiku')
      expect(getAgent('claude')!.preferredModel).toBe('claude-3-haiku')
    })

    it('does nothing for unknown agent', () => {
      // Should not throw
      updateAgentField('nonexistent', 'preferredModel', 'test')
    })
  })

  // --- updateACPModelList (WebSocket path) ---

  describe('updateACPModelList', () => {
    beforeEach(async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: JSON.parse(JSON.stringify(testAgents)),
        defaultAgent: 'claude',
      })
      await loadAgents()
    })

    it('applies the ACP list and marks the current model as default', () => {
      updateACPModelList('claude', [
        { id: 'acp-model-1', name: 'ACP Model 1' },
        { id: 'acp-model-2', name: 'ACP Model 2' },
      ], 'acp-model-2')

      const models = getAgentModels('claude')
      expect(models).toHaveLength(2)
      expect(models[0].id).toBe('acp-model-1')
      expect(models[0].default).toBe(false)
      expect(models[1].id).toBe('acp-model-2')
      expect(models[1].default).toBe(true)
    })

    it('marks the first model default when no current model is supplied', () => {
      updateACPModelList('gpt', [
        { id: 'acp-a', name: 'ACP A' },
        { id: 'acp-b', name: 'ACP B' },
      ])

      const models = getAgentModels('gpt')
      expect(models[0].default).toBe(true)
      expect(models[1].default).toBe(false)
    })

    it('ignores an empty list rather than blanking the picker', () => {
      const before = getAgentModels('gpt')
      updateACPModelList('gpt', [])
      expect(getAgentModels('gpt')).toEqual(before)
    })

    it('does nothing for an unknown agent', () => {
      updateACPModelList('nonexistent', [{ id: 'x', name: 'X' }])
    })

    it('keeps the price through a list rebuild (issue #643)', () => {
      // The ACP path rebuilds every entry from scratch; a naive map that only
      // copies id/name/default silently drops the backend-supplied price and
      // the tag disappears until the next /api/agents fetch.
      updateACPModelList('claude', [
        { id: 'glm-5.2', name: 'GLM-5.2', price: { input: 1.4, output: 4.4 } },
        { id: 'unpriced', name: 'Unpriced' },
      ], 'glm-5.2')

      const models = getAgentModels('claude')
      expect(models[0].price).toEqual({ input: 1.4, output: 4.4 })
      expect(models[0].default).toBe(true)
      expect(models[1].price).toBeUndefined()
    })
  })

  // --- applyResolvedModelList (preferred path) ---

  describe('applyResolvedModelList', () => {
    beforeEach(async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: JSON.parse(JSON.stringify(testAgents)),
        defaultAgent: 'claude',
      })
      await loadAgents()
    })

    it('assigns the resolved list verbatim, preserving its default flag', () => {
      applyResolvedModelList('claude', [
        { id: 'claude-opus-4-5', name: 'Opus (via env)', default: false },
        { id: 'kimi-k3', name: 'Kimi K3', default: true },
      ])

      const models = getAgentModels('claude')
      expect(models).toHaveLength(2)
      expect(models[0].id).toBe('claude-opus-4-5')
      expect(models[0].name).toBe('Opus (via env)')
      expect(models[1].default).toBe(true)
    })

    it('does nothing for an unknown agent', () => {
      applyResolvedModelList('nonexistent', [{ id: 'x', name: 'X', default: true }])
    })
  })

  // --- restoreACPModelView ---

  // ACP has no client-side default model: until the agent reports its own list,
  // the CLI list is a guess and must not survive a switch back into ACP view.
  describe('restoreACPModelView', () => {
    beforeEach(async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: JSON.parse(JSON.stringify(testAgents)),
        defaultAgent: 'claude',
        acpStates: {},
      })
      await loadAgents()
    })

    it('clears the list when the agent has reported no ACP models', () => {
      // The discovered list is present after load, and must not survive.
      expect(getAgentModels('claude').length).toBeGreaterThan(0)

      const applied = restoreACPModelView('claude')

      expect(applied).toBe(false)
      expect(getAgentModels('claude')).toEqual([])
    })

    // Regression: switching away from and back to the built-in agent cleared
    // its list. This agent has no handshake — /api/agents already returned the
    // list resolved from its provider — so "no ACP state" must not be read as
    // "not reported yet". With the list gone the drawer was empty and the chip
    // fell back to "Default".
    it('keeps a built-in agent list instead of clearing it', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: [
          ...JSON.parse(JSON.stringify(testAgents)),
          {
            id: 'builtin',
            name: 'ClawBench Agent',
            backend: 'builtin',
            builtinBackend: true,
            models: [{ id: 'deepseek-v4.1-flash', name: 'deepseek-v4.1-flash', default: true }],
          },
        ],
        defaultAgent: 'claude',
        acpStates: {},
      })
      await loadAgents()

      const applied = restoreACPModelView('builtin')

      expect(applied).toBe(true)
      expect(getAgentModels('builtin').map(m => m.id)).toEqual(['deepseek-v4.1-flash'])
    })

    it('applies the ACP list when the cache has one', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: JSON.parse(JSON.stringify(testAgents)),
        defaultAgent: 'claude',
        acpStates: {
          claude: {
            modelListState: {
              resolvedModels: [{ id: 'acp-live', name: 'ACP Live', default: true }],
              currentModelId: 'acp-live',
            },
          },
        },
      })
      await loadAgents()

      const applied = restoreACPModelView('claude')

      expect(applied).toBe(true)
      expect(getAgentModels('claude').map(m => m.id)).toEqual(['acp-live'])
    })
  })

  // --- applyRefreshedModelList ---

  describe('applyRefreshedModelList', () => {
    beforeEach(async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: JSON.parse(JSON.stringify(testAgents)),
        defaultAgent: 'claude',
      })
      await loadAgents()
    })

    it('shows the refreshed list verbatim, keeping the backend default flag', () => {
      applyRefreshedModelList('claude', [
        { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6', default: true },
        { id: 'claude-opus-4-5', name: 'Claude Opus 4.5' },
      ])

      const models = getAgentModels('claude')
      expect(models).toHaveLength(2)
      expect(models[0].id).toBe('claude-sonnet-4-6')
      expect(models[0].default).toBe(true)
      expect(models[1].default).toBe(false)
    })

    it('does nothing for an unknown agent', () => {
      applyRefreshedModelList('nonexistent', [{ id: 'x', name: 'X' }])
    })

    it('re-resolves the current session model after replacing the list', () => {
      applyRefreshedModelList('claude', [{ id: 'claude-new', name: 'Claude New', default: true }])

      expect(mockReconcileModelSelection).toHaveBeenCalledWith('claude')
    })
  })

  // --- populateACPStateFromCache ---

  describe('populateACPStateFromCache', () => {
    const acpState = {
      claude: {
        modeState: {
          currentModeId: 'code',
          availableModes: [
            { id: 'ask', name: 'Ask' },
            { id: 'code', name: 'Code' },
          ],
        },
        thinkingEffortState: {
          currentId: 'high',
          availableLevels: [
            { id: 'low', name: 'Low' },
            { id: 'high', name: 'High' },
          ],
        },
        commands: [
          { name: '/help', description: 'Show help' },
          { name: '/clear', description: 'Clear context' },
        ],
        modelListState: {
          models: [
            { id: 'acp-claude-1', name: 'ACP Claude 1' },
          ],
          currentModelId: 'acp-claude-1',
        },
      },
    }

    beforeEach(() => {
      mockUpdateAvailableModes.mockReset()
      mockUpdateAvailableThinkingEfforts.mockReset()
      mockUpdateCommandState.mockReset()
      mockUpdateUsageState.mockReset()
    })

    it('populates mode, thinking, commands, and model list from cached acpStates', async () => {
      // Load agents with acpStates to populate the cache
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await loadAgents()

      await populateACPStateFromCache('claude')

      expect(mockUpdateAvailableModes).toHaveBeenCalledWith(acpState.claude.modeState.availableModes)
      expect(mockUpdateAvailableThinkingEfforts).toHaveBeenCalledWith(acpState.claude.thinkingEffortState.availableLevels)
      expect(mockUpdateCommandState).toHaveBeenCalledWith(acpState.claude.commands)
      // The backend-resolved list is applied as-is, with its default flag.
      const models = getAgentModels('claude')
      expect(models.map(m => m.id)).toEqual(['acp-claude-1'])
      expect(models[0].name).toBe('ACP Claude 1')
      expect(models[0].default).toBe(true)
    })

    it('skips mode update when availableModes is empty', async () => {
      resetAgents()
      registerMocks()
      const stateWithoutModes = {
        claude: {
          modeState: { currentModeId: '', availableModes: [] },
          thinkingEffortState: { currentId: 'high', availableLevels: [{ id: 'high', name: 'High' }] },
        },
      }
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: stateWithoutModes })
      await loadAgents()

      await populateACPStateFromCache('claude')

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
      expect(mockUpdateAvailableThinkingEfforts).toHaveBeenCalled()
    })

    it('does nothing for agent with no cached ACP state and no server state', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: {} })
      await loadAgents()

      await populateACPStateFromCache('nonexistent')

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
      expect(mockUpdateAvailableThinkingEfforts).not.toHaveBeenCalled()
      expect(mockUpdateCommandState).not.toHaveBeenCalled()
    })

    it('force-refreshes from server when cache is empty for agent', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockClear()
      // First load: no acpStates for 'claude'
      mockApiGet.mockResolvedValueOnce({ agents: testAgents, defaultAgent: 'claude', acpStates: {} })
      await loadAgents()

      // Second load (force): now returns acpStates with claude
      mockApiGet.mockResolvedValueOnce({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })

      await populateACPStateFromCache('claude')

      // Should have force-reloaded
      expect(mockApiGet).toHaveBeenCalledTimes(2)
      expect(mockUpdateAvailableModes).toHaveBeenCalledWith(acpState.claude.modeState.availableModes)
    })

    it('does NOT populate usage state from cached acpStates (usage is per-session)', async () => {
      resetAgents()
      registerMocks()
      const stateWithUsage = {
        claude: {
          modeState: {
            currentModeId: 'code',
            availableModes: [{ id: 'ask', name: 'Ask' }, { id: 'code', name: 'Code' }],
          },
          usageState: { used: 50000, size: 200000, cost: 0.35, currency: 'USD' },
        },
      }
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: stateWithUsage })
      await loadAgents()

      await populateACPStateFromCache('claude')

      // Usage state should NOT be written — it's per-session data and the
      // agent-level cache may belong to a different session.
      expect(mockUpdateUsageState).not.toHaveBeenCalled()
    })

    it('does NOT populate usage state even when usageState.size is 0', async () => {
      resetAgents()
      registerMocks()
      const stateWithEmptyUsage = {
        claude: {
          modeState: {
            currentModeId: 'code',
            availableModes: [{ id: 'code', name: 'Code' }],
          },
          usageState: { used: 0, size: 0 },
        },
      }
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: stateWithEmptyUsage })
      await loadAgents()

      await populateACPStateFromCache('claude')

      expect(mockUpdateUsageState).not.toHaveBeenCalled()
    })

    it('does NOT flash stale usage data when agent-level cache has previous session usage', async () => {
      // Regression test: previously, populateACPStateFromCache would write
      // agent-level usageState (from a previous session) to the current
      // session, causing the context progress bar to briefly show stale data.
      resetAgents()
      registerMocks()
      // Simulate an agent-level cache where a previous session consumed 80% context
      const stateWithHeavyUsage = {
        claude: {
          modeState: {
            currentModeId: 'code',
            availableModes: [{ id: 'code', name: 'Code' }],
          },
          usageState: { used: 160000, size: 200000, cost: 2.5, currency: 'USD' },
        },
      }
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: stateWithHeavyUsage })
      await loadAgents()

      // Even though the cache has heavy usage data, populateACPStateFromCache
      // should NOT write it to the current session display.
      await populateACPStateFromCache('claude')

      expect(mockUpdateUsageState).not.toHaveBeenCalled()
    })
  })

  // --- applyRefreshedACPState ---

  describe('applyRefreshedACPState', () => {
    beforeEach(() => {
      mockUpdateAvailableModes.mockReset()
      mockUpdateAvailableThinkingEfforts.mockReset()
      mockUpdateCommandState.mockReset()
      _currentAgentId.value = ''
    })

    const refreshed = {
      commands: [{ name: '/review', description: 'Review' }],
      modeState: { currentModeId: 'plan', availableModes: [{ id: 'plan', name: 'Plan' }] },
      thinkingEffortState: { currentId: 'high', availableLevels: [{ id: 'high', name: 'High' }] },
    }

    it('pushes modes, thinking levels and commands for the current agent', () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'claude'

      applyRefreshedACPState('claude', refreshed)

      expect(mockUpdateAvailableModes).toHaveBeenCalledWith(refreshed.modeState.availableModes)
      expect(mockUpdateAvailableThinkingEfforts).toHaveBeenCalledWith(refreshed.thinkingEffortState.availableLevels)
      expect(mockUpdateCommandState).toHaveBeenCalledWith(refreshed.commands)
    })

    // The identity refs are global singletons: applying another agent's lists
    // would relabel the open session's chips.
    it('does not touch the global chips when the agent is not the current one', () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'claude'

      applyRefreshedACPState('gpt', refreshed)

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
      expect(mockUpdateAvailableThinkingEfforts).not.toHaveBeenCalled()
      expect(mockUpdateCommandState).not.toHaveBeenCalled()
    })

    // The cache must follow, or a later transport switch / new session would
    // restore the pre-refresh lists.
    it('updates the ACP state cache so a later populate sees the refresh', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: {} })
      await loadAgents()
      _currentAgentId.value = 'claude'
      mockUpdateAvailableModes.mockReset()

      applyRefreshedACPState('claude', refreshed)
      await populateACPStateFromCache('claude')

      expect(mockUpdateAvailableModes).toHaveBeenCalledWith(refreshed.modeState.availableModes)
    })

    it('ignores an absent state (a CLI refresh carries none)', () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'claude'

      applyRefreshedACPState('claude', undefined)

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
      expect(mockUpdateCommandState).not.toHaveBeenCalled()
    })

    // An empty list means "the agent did not report one" — keep what the UI has
    // rather than blanking a working picker.
    it('skips empty lists instead of blanking the pickers', () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'claude'

      applyRefreshedACPState('claude', {
        commands: [],
        modeState: { currentModeId: '', availableModes: [] },
        thinkingEffortState: { currentId: '', availableLevels: [] },
      })

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
      expect(mockUpdateAvailableThinkingEfforts).not.toHaveBeenCalled()
      expect(mockUpdateCommandState).not.toHaveBeenCalled()
    })
  })

  // --- loadAgents with acpStates ---

  describe('loadAgents with acpStates', () => {
    const acpState = {
      claude: {
        modeState: {
          currentModeId: 'architect',
          availableModes: [{ id: 'architect', name: 'Architect' }],
        },
        thinkingEffortState: {
          currentId: 'max',
          availableLevels: [{ id: 'max', name: 'Max' }],
        },
        commands: [{ name: '/compact', description: 'Compact context' }],
      },
    }

    beforeEach(() => {
      mockUpdateAvailableModes.mockReset()
      mockUpdateAvailableThinkingEfforts.mockReset()
      mockUpdateCommandState.mockReset()
      _currentAgentId.value = ''
    })

    it('caches acpStates from API response', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockClear()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await loadAgents()

      // populateACPStateFromCache should work without re-fetching
      await populateACPStateFromCache('claude')
      // Only 1 API call — the initial loadAgents (populateACPStateFromCache uses cache)
      expect(mockApiGet).toHaveBeenCalledTimes(1)
      expect(mockUpdateAvailableModes).toHaveBeenCalledWith(acpState.claude.modeState.availableModes)
    })

    it('populates ACP state for the current agent during load', async () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'claude'
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await loadAgents()

      expect(mockUpdateAvailableModes).toHaveBeenCalledWith(acpState.claude.modeState.availableModes)
      expect(mockUpdateAvailableThinkingEfforts).toHaveBeenCalledWith(acpState.claude.thinkingEffortState.availableLevels)
      expect(mockUpdateCommandState).toHaveBeenCalledWith(acpState.claude.commands)
    })

    it('does not populate ACP state when currentAgentId does not match', async () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'gpt' // gpt has no acpState
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await loadAgents()

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
    })

    it('does not populate ACP state when currentAgentId is empty', async () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = ''
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await loadAgents()

      expect(mockUpdateAvailableModes).not.toHaveBeenCalled()
    })

    it('merges models from modelListState during load for current agent', async () => {
      resetAgents()
      registerMocks()
      _currentAgentId.value = 'claude'
      const stateWithModels = {
        claude: {
          modelListState: {
            models: [{ id: 'acp-new', name: 'ACP New' }],
            currentModelId: 'acp-new',
          },
        },
      }
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude', acpStates: stateWithModels })
      await loadAgents()

      // The backend-resolved list replaces the placeholder list.
      const models = getAgentModels('claude')
      expect(models.map(m => m.id)).toEqual(['acp-new'])
      const acpNew = models.find(m => m.id === 'acp-new')
      expect(acpNew?.name).toBe('ACP New')
      expect(acpNew?.default).toBe(true)
    })
  })

  // --- resetAgents clears acpStatesCache ---

  describe('resetAgents clears acpStatesCache', () => {
    it('clears cached ACP state so populateACPStateFromCache force-refreshes', async () => {
      const acpState = {
        claude: {
          modeState: { currentModeId: 'code', availableModes: [{ id: 'code', name: 'Code' }] },
        },
      }
      resetAgents()
      registerMocks()
      mockApiGet.mockClear()
      mockApiGet.mockResolvedValueOnce({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await loadAgents()

      // Cache is populated — populateACPStateFromCache should not re-fetch
      await populateACPStateFromCache('claude')
      expect(mockApiGet).toHaveBeenCalledTimes(1)

      // After reset, cache is gone — populateACPStateFromCache must re-fetch
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValueOnce({ agents: testAgents, defaultAgent: 'claude', acpStates: acpState })
      await populateACPStateFromCache('claude')
      expect(mockApiGet).toHaveBeenCalledTimes(2)
    })
  })

  // --- getEffectiveThinkingEffort ---

  describe('getEffectiveThinkingEffort', () => {
    it('returns preferredThinkingEffort when set', async () => {
      updateAgentField('claude', 'preferredThinkingEffort', 'max')
      expect(getEffectiveThinkingEffort('claude')).toBe('max')
      // cleanup
      updateAgentField('claude', 'preferredThinkingEffort', '')
    })

    it('returns agent thinkingEffort when no preferred', () => {
      // claude may or may not have thinkingEffort set from API
      const result = getEffectiveThinkingEffort('claude')
      expect(typeof result).toBe('string')
    })

    it('returns empty string for unknown agent', () => {
      expect(getEffectiveThinkingEffort('nonexistent')).toBe('')
    })
  })

  // --- agentCanResume ---

  describe('agentCanResume', () => {
    it('returns true when acpStatesCache has loadSession:true', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: testAgents,
        defaultAgent: 'claude',
        acpStates: { claude: { loadSession: true } },
      })
      await loadAgents()
      expect(agentCanResume('claude')).toBe(true)
    })

    it('returns false when acpStatesCache has loadSession:false', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: testAgents,
        defaultAgent: 'claude',
        acpStates: { claude: { loadSession: false } },
      })
      await loadAgents()
      expect(agentCanResume('claude')).toBe(false)
    })

    it('returns false when agent has no acpStates entry', () => {
      expect(agentCanResume('simple')).toBe(false)
    })

    it('returns false when agent has acpCommand but no acpStates entry', async () => {
      resetAgents()
      registerMocks()
      const agentsWithAcp = testAgents.map(a => a.id === 'claude' ? { ...a, acpCommand: 'claude-acp' } : a)
      mockApiGet.mockResolvedValue({ agents: agentsWithAcp, defaultAgent: 'claude' })
      await loadAgents()
      expect(agentCanResume('claude')).toBe(false)
    })

    it('returns false for unknown agent', () => {
      expect(agentCanResume('nonexistent')).toBe(false)
    })
  })

  // --- out-of-order /api/agents responses ---

  describe('loadAgents response ordering', () => {
    it('ignores a stale response that lands after a newer one', async () => {
      resetAgents()
      registerMocks()

      // Two forced reads in flight at once (a probe broadcasts start and finish,
      // and force bypasses the in-flight dedupe). Both promises are resolved BY
      // HAND so the older one can be made to land last — a mockResolvedValue
      // pair would answer in call order and never exercise the race.
      const stale = testAgents.map(a => a.id === 'claude' ? { ...a, modelsSyncing: true } : a)
      const fresh = testAgents.map(a => a.id === 'claude' ? { ...a, modelsSyncing: false } : a)
      let resolveFirst: (v: unknown) => void = () => {}
      let resolveSecond: (v: unknown) => void = () => {}
      mockApiGet
        .mockImplementationOnce(() => new Promise(r => { resolveFirst = r }))
        .mockImplementationOnce(() => new Promise(r => { resolveSecond = r }))

      const first = loadAgents(true)
      const second = loadAgents(true)
      await flushPromises()

      // The NEWER request answers first...
      resolveSecond({ agents: fresh, defaultAgent: 'claude' })
      await flushPromises()
      // ...then the older one arrives late with the pre-probe snapshot.
      resolveFirst({ agents: stale, defaultAgent: 'claude' })
      await Promise.all([first, second])

      // The newer read must win regardless of arrival order, or the waiting mask
      // would sit there until its fallback timer expires.
      expect(isAgentModelInitPending('claude')).toBe(false)
    })
  })

  // --- supportsACP ---

  describe('supportsACP', () => {
    it('returns true when agent has acpCommand', async () => {
      resetAgents()
      registerMocks()
      const agentsWithAcp = testAgents.map(a => a.id === 'claude' ? { ...a, acpCommand: 'claude-acp' } : a)
      mockApiGet.mockResolvedValue({ agents: agentsWithAcp, defaultAgent: 'claude' })
      await loadAgents()
      expect(supportsACP('claude')).toBe(true)
    })

    it('returns false when agent has no acpCommand', () => {
      expect(supportsACP('simple')).toBe(false)
    })

    it('returns false for unknown agent', () => {
      expect(supportsACP('nonexistent')).toBe(false)
    })
  })

  // --- isAgentModelInitPending ---
  //
  // The chat surface locks its input on this. It must track the SERVER's
  // modelsSyncing flag and nothing else — NOT "never asked".
  //
  // Those are two different facts, and conflating them was the bug: opening an
  // EXISTING session starts no probe, so "never asked" would put a "syncing…"
  // mask in front of a session where nothing is syncing.
  // Paired with the mask: the mask says "a sync is running", this says "the last
  // one failed and here is why". A surface that watched only the first let the
  // wait vanish without a word, leaving an empty picker and no explanation.
  describe('agentModelSyncError', () => {
    it('returns the verbatim reason the server recorded', async () => {
      resetAgents()
      registerMocks()
      const failed = testAgents.map(a => a.id === 'claude'
        ? { ...a, modelsSyncError: 'Authentication required: Run `mcode login` and try again.' }
        : a)
      mockApiGet.mockResolvedValue({ agents: failed, defaultAgent: 'claude' })
      await loadAgents()
      expect(agentModelSyncError('claude')).toContain('mcode login')
    })

    it('is empty when nothing failed', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude' })
      await loadAgents()
      expect(agentModelSyncError('claude')).toBe('')
    })

    it('is empty for an unknown agent instead of throwing', () => {
      expect(agentModelSyncError('')).toBe('')
      expect(agentModelSyncError('nope')).toBe('')
    })

    it('clears once a later sync succeeds (agents_updated path)', async () => {
      resetAgents()
      registerMocks()
      const failed = testAgents.map(a => a.id === 'claude' ? { ...a, modelsSyncError: 'boom' } : a)
      mockApiGet.mockResolvedValueOnce({ agents: failed, defaultAgent: 'claude' })
      await loadAgents()
      expect(agentModelSyncError('claude')).toBe('boom')

      // The retry landed; the server no longer reports an error.
      mockApiGet.mockResolvedValueOnce({ agents: testAgents, defaultAgent: 'claude' })
      await loadAgents(true)
      expect(agentModelSyncError('claude')).toBe('')
    })
  })

  describe('agentModelSyncAttempt', () => {
    it('returns the attempt the recorded reason belongs to', async () => {
      resetAgents()
      registerMocks()
      const failed = testAgents.map(a => a.id === 'claude'
        ? { ...a, modelsSyncError: 'boom', modelsSyncAttempt: 2 }
        : a)
      mockApiGet.mockResolvedValue({ agents: failed, defaultAgent: 'claude' })
      await loadAgents()
      expect(agentModelSyncAttempt('claude')).toBe(2)
    })

    it('is 0 for an unknown or empty agent id', () => {
      expect(agentModelSyncAttempt('')).toBe(0)
      expect(agentModelSyncAttempt('nope')).toBe(0)
    })
  })

  describe('isAgentModelInitPending', () => {
    it('is true while the server reports modelsSyncing', async () => {
      resetAgents()
      registerMocks()
      const withFlag = testAgents.map(a => a.id === 'claude' ? { ...a, modelsSyncing: true } : a)
      mockApiGet.mockResolvedValue({ agents: withFlag, defaultAgent: 'claude' })
      await loadAgents()
      expect(isAgentModelInitPending('claude')).toBe(true)
    })

    it('is false once the flag is gone', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({ agents: testAgents, defaultAgent: 'claude' })
      await loadAgents()
      expect(isAgentModelInitPending('claude')).toBe(false)
    })

    // The reported bug: a session opened for an agent that has never been
    // probed showed the waiting mask while nothing was syncing — the user sat
    // out the whole fallback budget for an operation nobody had started.
    it('is false for a never-probed agent that is NOT being synced right now', async () => {
      resetAgents()
      registerMocks()
      const neverAsked = testAgents.map(a =>
        a.id === 'claude' ? { ...a, modelsSyncing: false, models: [] } : a)
      mockApiGet.mockResolvedValue({ agents: neverAsked, defaultAgent: 'claude' })
      await loadAgents()
      expect(isAgentModelInitPending('claude')).toBe(false)
    })

    it('does NOT infer pending from an empty model list', async () => {
      resetAgents()
      registerMocks()
      // No modelsSyncing flag, but no models either — a genuinely model-less
      // agent must stay usable instead of locking the input.
      const noModels = testAgents.map(a => a.id === 'claude' ? { ...a, models: [] } : a)
      mockApiGet.mockResolvedValue({ agents: noModels, defaultAgent: 'claude' })
      await loadAgents()
      expect(isAgentModelInitPending('claude')).toBe(false)
    })

    it('lifts after a reload that clears the flag (agents_updated path)', async () => {
      resetAgents()
      registerMocks()
      const pending = testAgents.map(a => a.id === 'claude' ? { ...a, modelsSyncing: true } : a)
      mockApiGet.mockResolvedValueOnce({ agents: pending, defaultAgent: 'claude' })
      await loadAgents()
      expect(isAgentModelInitPending('claude')).toBe(true)

      // The handshake landed; the server now serves a confirmed record.
      mockApiGet.mockResolvedValueOnce({
        agents: testAgents.map(a => a.id === 'claude' ? { ...a, models: [{ id: 'm1', name: 'M1', default: true }] } : a),
        defaultAgent: 'claude',
      })
      await loadAgents(true)
      expect(isAgentModelInitPending('claude')).toBe(false)
    })

    it('is false for an unknown or empty agent id', () => {
      expect(isAgentModelInitPending('')).toBe(false)
      expect(isAgentModelInitPending('nope')).toBe(false)
    })
  })

  // --- setDefaultAgent ---

  describe('setDefaultAgent', () => {
    beforeEach(() => {
      mockApiPatch.mockReset().mockResolvedValue({})
    })

    it('calls apiPatch and updates defaultAgentId', async () => {
      await setDefaultAgent('gpt')
      expect(mockApiPatch).toHaveBeenCalledWith('/api/config', { default_agent: 'gpt' })
      expect(defaultAgentId.value).toBe('gpt')
    })
  })

  // --- duplicateAgent ---

  describe('duplicateAgent', () => {
    beforeEach(() => {
      mockApiPost.mockReset().mockResolvedValue({})
    })

    it('calls apiPost with source_id and name, then reloads agents', async () => {
      await duplicateAgent('claude', 'Claude Copy')
      expect(mockApiPost).toHaveBeenCalledWith('/api/agents', { source_id: 'claude', name: 'Claude Copy' })
      // loadAgents(true) is called after, which triggers a fresh apiGet
    })

    it('returns the created agent id from the response', async () => {
      mockApiPost.mockResolvedValue({ id: 'claude-deadbeef' })
      const id = await duplicateAgent('claude', 'Claude Copy')
      expect(id).toBe('claude-deadbeef')
    })

    it('returns an empty string when the response carries no id', async () => {
      // An older backend answers without the created agent; the caller must not
      // navigate to a bogus `agents:` route.
      mockApiPost.mockResolvedValue({})
      const id = await duplicateAgent('claude', 'Claude Copy')
      expect(id).toBe('')
    })
  })

  // --- createAcpAgent (issue #557) ---

  describe('createAcpAgent', () => {
    beforeEach(() => {
      mockApiPost.mockReset().mockResolvedValue({})
    })

    it('posts name and acp_command and reloads agents', async () => {
      await createAcpAgent('Trae', 'trae acp')
      expect(mockApiPost).toHaveBeenCalledWith('/api/agents', {
        name: 'Trae',
        acp_command: 'trae acp',
      })
    })

    it('never sends a backend — the server owns that id', async () => {
      // A client-supplied backend could name a registered backend, whose
      // acp_command the discovery sync would then overwrite.
      await createAcpAgent('Trae', 'trae acp')
      const payload = mockApiPost.mock.calls[0][1] as Record<string, unknown>
      expect(payload).not.toHaveProperty('backend')
    })

    it('returns the created agent id', async () => {
      mockApiPost.mockResolvedValue({ id: 'custom-acp-abc123' })
      expect(await createAcpAgent('Trae', 'trae acp')).toBe('custom-acp-abc123')
    })

    it('returns an empty string when the response carries no id', async () => {
      mockApiPost.mockResolvedValue({})
      expect(await createAcpAgent('Trae', 'trae acp')).toBe('')
    })
  })

  // --- deleteAgent ---

  describe('deleteAgent', () => {
    beforeEach(() => {
      mockApiDelete.mockReset().mockResolvedValue({})
    })

    it('calls apiDelete with agent id, then reloads agents', async () => {
      await deleteAgent('gpt')
      expect(mockApiDelete).toHaveBeenCalledWith('/api/agents', { body: { id: 'gpt' } })
    })
  })

  // --- rescanAgents ---

  describe('rescanAgents', () => {
    beforeEach(() => {
      mockApiPost.mockReset().mockResolvedValue({})
    })

    it('calls apiPost to rescan, then reloads agents', async () => {
      await rescanAgents()
      // Rescanning is a HARNESS action now: it records which AIs are on this
      // machine and no longer creates agents.
      expect(mockApiPost).toHaveBeenCalledWith('/api/harnesses/rescan', {}, { timeoutMs: 60_000 })
    })
  })

  // --- reorderAgents ---

  describe('reorderAgents', () => {
    beforeEach(() => {
      mockApiPut.mockReset().mockResolvedValue({ success: true })
    })

    it('PUTs the ids to /api/agents/reorder, then reloads agents', async () => {
      await reorderAgents(['simple', 'claude'])
      expect(mockApiPut).toHaveBeenCalledWith('/api/agents/reorder', { ids: ['simple', 'claude'] })
      // The shared list is re-fetched so every picker follows the new order.
      expect(mockApiGet).toHaveBeenCalledWith('/api/agents')
    })
  })

  // --- invalidateACPStateCache ---

  describe('invalidateACPStateCache', () => {
    it('removes cached ACP state for an agent', async () => {
      resetAgents()
      registerMocks()
      mockApiGet.mockResolvedValue({
        agents: testAgents,
        defaultAgent: 'claude',
        acpStates: { claude: { loadSession: true } },
      })
      await loadAgents()
      expect(agentCanResume('claude')).toBe(true)

      invalidateACPStateCache('claude')
      // After invalidation, cache no longer has loadSession
      // but agent may still have acpCommand — depends on agent object
      expect(agentCanResume('claude')).toBe(false) // no acpCommand on testAgents
    })
  })
})
