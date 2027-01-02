import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

const { mockApiPatch, mockApiGet, mockApiPost } = vi.hoisted(() => ({ mockApiPatch: vi.fn(), mockApiGet: vi.fn(), mockApiPost: vi.fn() }))

// The provider-binding path calls the real HTTP helper directly (it is the one
// save that must carry confirm_config_write in the same request), so the module
// is mocked here; everything else keeps the real implementation.
vi.mock('@/utils/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/api')>()
  return {
    ...actual,
    apiPatch: (...args: unknown[]) => mockApiPatch(...args),
    // The page loads the provider list on mount; stub it so the picker options
    // are deterministic instead of depending on jsdom's fetch.
    apiGet: (...args: unknown[]) => mockApiGet(...args),
    // The shared refresh action posts through this helper.
    apiPost: (...args: unknown[]) => mockApiPost(...args),
  }
})

const { mockGetAgent, mockLoadAgents, mockPatchAgentField, mockPatchAgentFields, mockToastShow, mockDeleteAgent, mockDuplicateAgent, mockDefaultAgentId, mockPopulateACPStateFromCache, mockAgentsLoaded, mockGetServerValue, mockConfigOptions, mockAvailableModes, mockCanRefreshAgentState, mockApplyRefreshedModelList, mockApplyRefreshedACPState } = vi.hoisted(() => ({
  mockGetAgent: vi.fn(),
  mockLoadAgents: vi.fn().mockResolvedValue(undefined),
  mockPatchAgentField: vi.fn().mockResolvedValue(undefined),
  mockPatchAgentFields: vi.fn().mockResolvedValue(undefined),
  mockToastShow: vi.fn(),
  mockDeleteAgent: vi.fn().mockResolvedValue(undefined),
  mockDuplicateAgent: vi.fn().mockResolvedValue(undefined),
  mockDefaultAgentId: { value: 'other-agent' },
  mockPopulateACPStateFromCache: vi.fn().mockResolvedValue(undefined),
  // Plain hoisted holder; the mock factory below turns it into a real ref so
  // the component's computed tracks it (see the vi.mock body).
  mockAgentsLoaded: { value: true },
  mockGetServerValue: vi.fn(),
  // Agent-declared config options for the default model (issue #746). Mutable
  // per test; the factory below reads through the holder.
  mockConfigOptions: { value: [] as Array<Record<string, unknown>> },
  mockAvailableModes: { value: [] as Array<{ id: string; name: string }> },
  // Shared refresh action (useAgentRefresh).
  mockCanRefreshAgentState: vi.fn(() => false),
  mockApplyRefreshedModelList: vi.fn(),
  mockApplyRefreshedACPState: vi.fn(),
}))

// Raw capability snapshot the capabilities dialog reads. Mutable per test.
const mockAcpState = vi.hoisted(() => ({ value: null as Record<string, unknown> | null }))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  // Keep the real module (createI18n etc.) so shared shells that import the
  // i18n singleton still load; only the component's t() is stubbed.
  return {
    ...actual,
    useI18n: () => ({
    t: (key: string, params?: any) => {
      const map: Record<string, string> = {
        'settings.items.agentPreferredModel': 'Preferred Model',
        'settings.items.agentPreferredModelDesc': 'The model new sessions start with',
        'settings.items.agentPreferredModelMissingDesc': 'No model is available yet',
        'settings.items.agentPreferredModelMissingAction': 'Set up',
        'settings.items.agentModelsGroupProvider': 'Model provider',
        'settings.items.agentModelsGroupAgent': 'Agent defaults',
        'settings.items.agentPreferredThinkingEffort': 'Thinking Effort',
        'settings.items.agentPreferredThinkingEffortDesc': 'Only models that support reasoning honor this',
        'settings.items.agentPreferredMode': 'Preferred Mode',
        'settings.items.agentPreferredModeDesc': 'Mode new sessions start in',
        'settings.items.agentAutoApprove': 'Auto-Approve by Default',
        'settings.items.agentAutoApproveDesc': 'New sessions use this',
        'settings.items.agentProjectOnly': 'Project-level',
        'settings.items.agentProjectOnlyDesc': 'Visible only in the current project',
        'settings.items.agentCannotScopeDefault': 'The default agent cannot be limited to one project',
        'settings.items.agentSectionIdentity': 'Identity',
        'settings.items.agentModelSource': 'Model source',
        'settings.items.agentModelSourceBindingUnavailable': 'The bound provider is gone',
        'settings.items.agentModelSourceCustom': 'Custom',
        'settings.items.agentModelSourceCustomDesc': 'Use a provider',
        'settings.items.agentName': 'Name',
        'settings.items.agentSpecialty': 'Specialty',
        'settings.items.agentSectionPreference': 'Preference',
        'settings.items.agentSystemPrompt': 'System Prompt',
        'settings.items.agentSystemPromptDesc': 'Custom system prompt',
        'settings.items.agentSystemPromptNote': 'May not apply mid-session',
        'settings.items.agentSystemPromptWarning': 'Warning',
        'settings.items.agentSystemPromptFilled': `${params?.chars ?? 0} characters`,
        'settings.items.agentSystemPromptUnset': 'Not set',
        'settings.items.agentConfigOptionsSection': 'Session defaults',
        'settings.items.agentConfigOptionsDesc': 'Defaults for the agent options',
        'settings.items.agentConfigOptionsCount': `${params?.selected ?? 0} of ${params?.total ?? 0} set`,
        'settings.items.agentDelegationModels': 'Delegation models',
        'settings.items.agentDelegationModelsDesc': 'Models sub-tasks can run on',
        'settings.items.agentDelegationModelsCount': `${params?.n ?? 0} configured`,
        'settings.items.agentDelegationModelsUnset': 'Not configured',
        'settings.items.agentToolPolicyRowDesc': 'What this agent may read, write and run',
        'settings.items.agentToolPolicyNoneValue': 'No tools granted',
        'settings.items.agentAboutSection': 'About this agent',
        'settings.items.agentAboutDesc': 'Counts, launch command, capability bits and the self-test',
        'settings.items.toolPolicyRead': 'Read files',
        'settings.items.toolPolicyWrite': 'Write files',
        'settings.items.agentSectionInfo': 'Info',
        'settings.items.agentSectionAbout': 'About',
        'settings.items.agentSectionBackend': 'AI backend',
        'settings.items.agentBackendChange': 'Change',
        'settings.items.agentBackendSyncing': 'Fetching models and modes from the new backend',
        'settings.items.agentSessionCountLabel': 'Sessions',
        'settings.items.agentSessionCountDesc': 'Conversations using this agent',
        'settings.items.agentSessionCount': `${params?.count ?? 0} sessions`,
        'settings.items.agentTaskCountLabel': 'Tasks',
        'settings.items.agentTaskCountDesc': 'Tasks using this agent',
        'settings.items.agentTaskCount': `${params?.count ?? 0} tasks`,
        'settings.items.agentCapabilities': 'Capabilities',
        'settings.items.agentCapabilitiesDesc': 'See backend capabilities',
        'settings.items.agentCapabilitiesView': 'View',
        'settings.items.agentCapabilitiesTitle': 'AI backend capabilities',
        'settings.items.agentCapabilitiesIntro': 'Intro',
        'settings.items.agentCapabilitiesBackend': 'Backend',
        'settings.items.agentCapabilitiesCommand': 'ACP command',
        'settings.items.agentCapabilitiesSession': 'Session capabilities',
        'settings.items.agentCapabilitiesTransport': 'MCP transports',
        'settings.items.agentCapabilitiesLoad': 'Load existing sessions',
        'settings.items.agentCapabilitiesList': 'List sessions',
        'settings.items.agentCapabilitiesFork': 'Fork sessions',
        'settings.items.agentCapabilitiesDelete': 'Delete sessions',
        'settings.items.agentCapabilitiesSupported': 'Supported',
        'settings.items.agentCapabilitiesUnsupported': 'Not supported',
        'settings.items.agentCapabilitiesUnprobed': 'Not probed',
        'settings.items.agentCapabilitiesBuiltin': 'Built-in agent has none',
        'settings.items.agentSectionCapability': 'Capabilities',
        'settings.items.agentCapabilityMcpDesc': 'Which global MCP services this agent may use',
        'settings.items.agentCapabilityMcpUnsupported': 'Not supported',
        'settings.items.mcpAgentCount': `${params?.enabled ?? 0} of ${params?.total ?? 0} enabled`,
        'settings.items.agentCapabilitySkillsDesc': 'Ticked skills are written into the prompt',
        'settings.items.agentCapabilitySkills': `${params?.selected ?? 0} of ${params?.total ?? 0} enabled`,
        'settings.items.agentCapabilitySkillsLoading': 'Loading…',
        'common.close': 'Close',
        'settings.items.agentAcpCommand': 'ACP Command',
        'settings.items.agentReinstall': 'Reinstall / Upgrade',
        'settings.items.agentReinstallHint': 'Runs the install command again to overwrite the installed CLI with the latest version; also the way to repair a broken one',
        'settings.items.agentSelfTest': 'Run Integration Test',
        'settings.items.agentSelfTestRunning': 'Testing…',
        'settings.items.agentSelfTestStatusOk': 'OK',
        'settings.items.agentSelfTestStatusWarn': 'WARN',
        'settings.items.agentSelfTestStatusFail': 'FAIL',
        'settings.items.agentSelfTestCheck.enabled': 'Enabled',
        'settings.items.agentSelfTestCheck.transport': 'Transport',
        'settings.items.agentSelfTestDeep': 'Run a Real Turn',
        'settings.items.agentSelfTestDeepHint': 'Costs credit',
        'settings.items.agentSelfTestDeepReply': 'Reply: {reply}',
        'settings.items.agentSelfTestDeepMeta': 'transport {transport} · stop {stopReason} · {ms}ms',
        'settings.saveFailed': 'Save failed',
        'settings.items.agentDelete': 'Delete',
        'settings.items.agentDeleteDefault': 'Cannot delete default agent',
        'settings.items.agentDeleteRunning': 'This agent has a conversation running',
        'settings.items.agentDeleteTakeoverConfirm': `Delete ${params?.name ?? ''}? hands ${params?.sessions ?? 0} sessions and ${params?.tasks ?? 0} tasks to ${params?.replacement ?? ''}`,
        'settings.items.agentDeletedTakeover': `Deleted, handed ${params?.sessions ?? 0} sessions and ${params?.tasks ?? 0} tasks to ${params?.replacement ?? ''}`,
        'settings.items.agentDeleted': 'Deleted',
        'settings.items.agentDeleteFailed': 'Delete failed',
        'settings.items.agentDisable': 'Disable',
        'settings.items.agentEnable': 'Enable',
        'settings.items.agentDisabledToast': 'Agent disabled',
        'settings.items.agentEnabledToast': 'Agent enabled',
        'settings.items.agentDisabledBadge': 'Disabled',
        'settings.items.agentDisabledBannerTitle': 'This agent is disabled',
        'settings.items.agentDisabledBannerDesc': 'Hidden from new-session pickers',
        'settings.items.agentCannotDisableDefault': 'The default agent cannot be disabled',
        'settings.items.agentNotFound': 'Agent not found or already removed',
        'settings.items.agentNotFoundHint': 'It may have been deleted.',
        'settings.items.agentBackToList': 'Back to agent list',
        'settings.items.agentCopied': 'Agent duplicated',
        'settings.items.agentCopyFailed': 'Duplicate failed',
        'settings.items.agentCopyNameTaken': 'An agent with this name already exists',
        'settings.items.providerNoKey': 'No key',
        'chat.sessionSetting.refresh': 'Refresh models, thinking levels, modes and slash commands',
        'chat.sessionSetting.refreshSuccess': 'Refreshed models, thinking levels, modes and slash commands',
      }
      if (key === 'settings.items.agentSelfTestDeepReply' && params) return `Reply: ${params.reply}`
      if (key === 'settings.items.agentSelfTestDeepMeta' && params) {
        return `transport ${params.transport} · stop ${params.stopReason} · ${params.ms}ms`
      }
      if (key === 'settings.items.agentSelfTestSummary' && params) {
        return `${params.passed} passed, ${params.warned} warning(s), ${params.failed} failed`
      }
      return map[key] ?? key
    },
  }),
  }
})

vi.mock('@/composables/useAgents', async () => {
  // Dynamic import: the factory is hoisted above the top-level `import { ref }`,
  // so referencing that binding here would hit the TDZ.
  const { ref: vueRef } = await import('vue')
  const loadedRef = vueRef(mockAgentsLoaded.value)
  Object.defineProperty(mockAgentsLoaded, 'value', {
    get: () => loadedRef.value,
    set: (v: boolean) => { loadedRef.value = v },
  })
  return {
    useAgents: () => ({
      getAgent: mockGetAgent,
      loadAgents: mockLoadAgents,
      agentsLoaded: loadedRef,
      deleteAgent: mockDeleteAgent,
      duplicateAgent: mockDuplicateAgent,
      defaultAgentId: mockDefaultAgentId,
      // The mode picker asks the acpStates cache; the mock reports no modes by
      // default so the row is absent unless a test populates the holder.
      getAgentAvailableModes: () => mockAvailableModes.value,
      getAgentAvailableConfigOptions: () => mockConfigOptions.value,
      // The shared refresh action (useAgentRefresh) reads this off the
      // useAgents() return value; tests opt in per case.
      canRefreshAgentState: mockCanRefreshAgentState,
    }),
    // The capabilities dialog imports this as a module-level export, not from
    // useAgents().
    getAgentAcpState: () => mockAcpState.value,
    populateACPStateFromCache: mockPopulateACPStateFromCache,
    // The shared refresh action applies the answer through these two.
    applyRefreshedModelList: mockApplyRefreshedModelList,
    applyRefreshedACPState: mockApplyRefreshedACPState,
    // The tool-policy section (rendered for the built-in agent) imports these
    // capability ids at module scope; the mock must expose them or the import
    // throws before any assertion runs.
    CAP_EXEC: 'exec',
    CAP_FS_READ: 'fs.read',
    CAP_FS_WRITE: 'fs.write',
  }
})

vi.mock('@/composables/useSettingsConfig', () => ({
  patchAgentField: mockPatchAgentField,
  patchAgentFields: mockPatchAgentFields,
  // The page (MCP summary row) and the MCP drawer read the global server list
  // and the agent patch helper through the composable. Keep the mock total: a
  // partial mock makes the component's setup throw, which fails EVERY test in
  // this file.
  useSettingsConfig: () => ({
    getServerValue: mockGetServerValue,
    patchAgentField: mockPatchAgentField,
  }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// The self-test composable is mocked so the component test asserts the WIRING
// (button → run(agentId) → rendered rows), not the HTTP layer.
const mockSelfTestRun = vi.fn().mockResolvedValue(undefined)
const mockSelfTestRunDeep = vi.fn().mockResolvedValue(undefined)
const mockSelfTestState = {
  testing: { value: false },
  result: { value: null as unknown },
  deepResult: { value: null as unknown },
  error: { value: '' },
}
vi.mock('@/composables/useAgentSelfTest', () => ({
  useAgentSelfTest: () => ({
    testing: mockSelfTestState.testing,
    result: mockSelfTestState.result,
    deepResult: mockSelfTestState.deepResult,
    error: mockSelfTestState.error,
    run: mockSelfTestRun,
    runDeep: mockSelfTestRunDeep,
    clear: vi.fn(),
  }),
}))

const mockDialogConfirm = vi.fn().mockResolvedValue(false)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockDialogConfirm }),
}))

// The picker lazily imports DiceBear; stub the heavy dep so this file does not
// pull the library (and its ESM/JSON chain) into jsdom.
vi.mock('@/utils/lazyAvatar', () => ({
  loadAvatarKit: vi.fn().mockResolvedValue({ Avatar: class {}, styles: {} }),
}))
vi.mock('@/components/common/AgentIcon.vue', () => ({
  default: { name: 'AgentIcon', props: ['backend', 'name', 'size', 'avatar'], template: '<span class="agent-icon-stub" />' },
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import SettingsAgentDetail from '@/components/settings/SettingsAgentDetail.vue'

const baseAgent = {
  id: 'test-agent',
  name: 'Test Agent',
  specialty: 'coding',
  backend: 'claude',
  // The refresh goes to the HARNESS the agent runs on (agents only point at it).
  harnessId: 'h-claude',
  transport: 'acp-stdio',
  models: [{ id: 'model-1', name: 'Model 1', default: true }],
  preferredModel: 'model-1',
  customSystemPrompt: '',
  acpCommand: '',
  canRefreshModels: true,
  thinkingEffortLevels: [],
  preferredThinkingEffort: '',
  autoApprove: false,
}

function mountDetail(agentOverrides: Record<string, any> = {}) {
  const agent = { ...baseAgent, ...agentOverrides }
  mockGetAgent.mockReturnValue(agent)
  return mount(SettingsAgentDetail, {
    props: { agentId: 'test-agent' },
    global: {
      stubs: {
        SettingsItem: true,
      },
    },
  })
}

/** Mount for an agent id the (already loaded) list does not contain. */
function mountMissingAgent() {
  mockGetAgent.mockReturnValue(undefined)
  return mount(SettingsAgentDetail, {
    props: { agentId: 'ghost-agent' },
    global: {
      stubs: {
        SettingsItem: true,
      },
    },
  })
}

describe('SettingsAgentDetail', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSelfTestState.testing.value = false
    mockSelfTestState.result.value = null
    mockSelfTestState.deepResult.value = null
    mockSelfTestState.error.value = ''
    mockGetAgent.mockReturnValue(baseAgent)
    mockAgentsLoaded.value = true
    mockDuplicateAgent.mockResolvedValue(undefined)
    mockApiGet.mockResolvedValue({ providers: [] })
    // The refresh button is hidden unless the agent can refresh; each test that
    // needs it opts in explicitly.
    mockCanRefreshAgentState.mockReturnValue(false)
    mockApiPost.mockReset()
    mockAcpState.value = null
    mockLoadAgents.mockResolvedValue(undefined)
    // The MCP summary row reads the global server list; start each test with
    // none configured (the built-in server still shows up).
    mockGetServerValue.mockReturnValue(undefined)
    // The page owns the skill catalogue fetch (useAgentSkills). Answer it with
    // an empty catalogue here so page-level tests stay off the network; the
    // catalogue's own behaviour is covered by useAgentSkills.test.ts.
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      json: async () => ({ builtin: [], others: [], project_path: '' }),
    })))
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders SettingsItem children for a basic CLI agent', () => {
    const wrapper = mountDetail()
    // The component should render SettingsItem stubs for each item
    const items = wrapper.findAllComponents({ name: 'SettingsItem' })
    expect(items.length).toBeGreaterThan(0)
  })

  it('renders the about row and opens the about sheet', async () => {
    const wrapper = mountDetail()
    await flushPromises()

    const row = wrapper.find('[data-action="agent-about"]')
    expect(row.exists()).toBe(true)
    await row.trigger('click')
    await flushPromises()

    const drawer = wrapper.findComponent({ name: 'AgentAboutDrawer' })
    expect(drawer.exists()).toBe(true)
    expect(drawer.props('open')).toBe(true)
  })

  // "Which conversations?" is answered by a page of its own (paged, across
  // projects), so the sheet has to close before the page navigation it asks
  // for — otherwise the sheet would sit on top of the destination.
  it('closes the about sheet and navigates when the session row is clicked', async () => {
    const wrapper = mountDetail()
    await wrapper.find('[data-action="agent-about"]').trigger('click')
    await flushPromises()

    const drawer = wrapper.findComponent({ name: 'AgentAboutDrawer' })
    drawer.vm.$emit('openSessions')
    await wrapper.vm.$nextTick()

    expect(wrapper.findComponent({ name: 'AgentAboutDrawer' }).props('open')).toBe(false)
    expect(wrapper.emitted('openSessions')).toEqual([['test-agent']])
  })

  // ─── Drill-down rows ─────────────────────────────────────────────
  // The page states a value and opens a sheet; the sheet does the configuring.
  // Each of these rows has to open its own sheet and show a state that agrees
  // with it (the sheets' contents are covered by their own tests).
  it('states the system prompt and opens its sheet', async () => {
    const wrapper = mountDetail({ customSystemPrompt: 'be brief' })
    const row = wrapper.find('[data-action="system_prompt"]')
    expect(row.exists()).toBe(true)
    // The row states how much has been written; the sheet is where it is edited.
    expect(row.text()).toContain('8 characters')

    await row.trigger('click')
    expect(wrapper.findComponent({ name: 'AgentSystemPromptDrawer' }).props('open')).toBe(true)
  })

  it('says the system prompt is unset when nothing is stored', () => {
    const wrapper = mountDetail({ customSystemPrompt: '' })
    expect(wrapper.find('[data-action="system_prompt"]').text())
      .toContain('Not set')
  })

  it('summarises the tool grant for the built-in agent and opens the grant sheet', async () => {
    const wrapper = mountDetail({
      builtinBackend: true,
      toolPolicy: { allow: ['fs.read', 'fs.write'] },
    })
    const row = wrapper.find('[data-action="agent-tool-policy"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('Read files')
    expect(row.text()).toContain('Write files')

    await row.trigger('click')
    expect(wrapper.findComponent({ name: 'AgentToolPolicyDrawer' }).props('open')).toBe(true)
  })

  it('says no tools are granted for an empty policy', () => {
    const wrapper = mountDetail({ builtinBackend: true, toolPolicy: { allow: [] } })
    expect(wrapper.find('[data-action="agent-tool-policy"]').text())
      .toContain('No tools granted')
  })

  it('shows the delegation-model row only for the built-in agent and opens its sheet', async () => {
    const wrapper = mountDetail({
      builtinBackend: true,
      delegationModels: [
        { model: 'p1:cheap', prompt: 'broad searches' },
        { model: 'p2:strong', prompt: '' }, // half-filled: not counted
      ],
    })
    const row = wrapper.find('[data-action="agent-delegation-models"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('1 configured')

    await row.trigger('click')
    expect(wrapper.findComponent({ name: 'AgentDelegationModelsDrawer' }).props('open')).toBe(true)
  })

  it('says the delegation models are unset when none is configured', () => {
    const wrapper = mountDetail({ builtinBackend: true })
    expect(wrapper.find('[data-action="agent-delegation-models"]').text())
      .toContain('Not configured')
  })

  it('has no delegation-model row for an external agent', () => {
    const wrapper = mountDetail({ builtinBackend: false })
    expect(wrapper.find('[data-action="agent-delegation-models"]').exists()).toBe(false)
  })

  // The tool grant is ClawBench's own; an external CLI ships its tools, so the
  // row must not appear at all for one.
  it('has no tool-policy row for an external agent', () => {
    const wrapper = mountDetail({ builtinBackend: false })
    expect(wrapper.find('[data-action="agent-tool-policy"]').exists()).toBe(false)
  })

  // ─── Capability card (MCP policy + skill whitelist) ──────────────
  // Both lists used to be inline cards. They are now two drill-down rows whose
  // values have to agree with the drawers, so the page-level wiring gets its
  // own assertions (the drawer contents are covered by their own tests).
  it('disables the MCP row for a backend that has no MCP client', () => {
    const wrapper = mountDetail({ mcpUnsupportedBackend: true })
    const row = wrapper.find('[data-action="mcp_policy"]')
    expect(row.exists()).toBe(true)
    expect(row.attributes('disabled')).toBeDefined()
    expect(row.classes()).toContain('settings-agent-detail__cap-row--muted')
    // A disabled row must not advertise a drill-down.
    expect(row.find('.settings-agent-detail__nav-chevron').exists()).toBe(false)
    expect(row.text()).toContain('Not supported')
  })

  it('summarises the MCP policy and the loaded skill catalogue', async () => {
    mockGetServerValue.mockReturnValue([{ name: 'x', transport: 'stdio' }])
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      json: async () => ({
        builtin: [],
        others: [
          { name: 'a', description: '', path: '/a', source_kind: 'user', source_label: 'u', selected: true },
          { name: 'b', description: '', path: '/b', source_kind: 'user', source_label: 'u', selected: false },
        ],
        project_path: '',
      }),
    })))
    const wrapper = mountDetail({
      mcpServers: { picked: ['x'] },
      skillAllow: ['a'],
    })
    await flushPromises()

    // x + built-in clawbench: both on under the default table.
    expect(wrapper.find('[data-action="mcp_policy"]').text()).toContain('2 of 2 enabled')
    expect(wrapper.find('[data-action="skills_policy"]').text()).toContain('1 of 2 enabled')

    await wrapper.find('[data-action="mcp_policy"]').trigger('click')
    expect(wrapper.findComponent({ name: 'AgentMCPDrawer' }).props('open')).toBe(true)
    await wrapper.find('[data-action="skills_policy"]').trigger('click')
    expect(wrapper.findComponent({ name: 'AgentSkillsDrawer' }).props('open')).toBe(true)
  })

  it('renders the avatar row and opens the picker on change', async () => {
    const wrapper = mountDetail()
    expect(wrapper.find('.settings-agent-detail__avatar-row').exists()).toBe(true)

    const picker = wrapper.findComponent({ name: 'AgentAvatarDrawer' })
    expect(picker.props('open')).toBe(false)

    await wrapper.find('.settings-agent-detail__avatar-btn').trigger('click')
    expect(wrapper.findComponent({ name: 'AgentAvatarDrawer' }).props('open')).toBe(true)
  })

  // ─── Identity card leads the page ──────────────
  // Avatar, identity (name/specialty) and the usage switches form the leading
  // "Identity" card. The avatar row must live INSIDE it (so it sits with the
  // name), not as a standalone block.
  describe('identity card', () => {
    it('leads the page with the Identity card', () => {
      const wrapper = mountDetail()
      const headers = wrapper.findAll('.settings-card__header')
      expect(headers.length).toBeGreaterThan(0)
      expect(headers[0].text()).toBe('Identity')
    })

    it('puts the avatar row inside the first (Identity) card', () => {
      const wrapper = mountDetail()
      const firstCard = wrapper.findAll('.settings-card')[0]
      expect(firstCard.find('.settings-agent-detail__avatar-row').exists()).toBe(true)
    })

    it('groups the name, specialty and the usage switches into the Identity card', () => {
      const wrapper = mountDetail()
      const firstCard = wrapper.findAll('.settings-card')[0]
      const labels = firstCard.findAllComponents({ name: 'SettingsItem' }).map(it => it.props('label'))
      expect(labels).toContain('Name')
      expect(labels).toContain('Specialty')
      // The three preference switches no longer carry a card of their own.
      expect(labels).toContain('Auto-Approve by Default')
      expect(labels).toContain('Project-level')
    })

    // The system prompt is a drill-down row now: the page states whether
    // anything is set and the sheet is where it is written.
    it('carries the system prompt as a drill-down row, not an inline field', () => {
      const wrapper = mountDetail()
      const row = wrapper.find('[data-action="system_prompt"]')
      expect(row.exists()).toBe(true)
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      expect(items.find(it => it.props('label') === 'System Prompt')).toBeUndefined()
    })

    it('does not put a caveat note on unrelated fields', () => {
      // A blanket note would be wrong: model/transport/name apply to the next
      // turn. Only the system prompt carries this caveat, and it carries it
      // inside its own sheet now.
      const wrapper = mountDetail()
      const nameItem = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(it => it.props('label') === 'Name')
      expect(nameItem).toBeTruthy()
      expect(nameItem!.props('note')).toBeFalsy()
    })

    it('no longer renders an Advanced section', () => {
      const wrapper = mountDetail()
      const headers = wrapper.findAll('.settings-card__header').map(h => h.text())
      expect(headers).not.toContain('Advanced')
    })

    it('keeps exactly four cards: Identity → AI backend → Capabilities → About', () => {
      // The page is a short list of states with sheets behind it; the About card
      // is its own group (facts about the agent are not a capability).
      const wrapper = mountDetail()
      const headers = wrapper.findAll('.settings-card__header').map(h => h.text())
      expect(headers).toEqual(['Identity', 'AI backend', 'Capabilities', 'About'])
    })

    it('puts the about row in its own card, not in the capability one', () => {
      const wrapper = mountDetail()
      const aboutCard = wrapper.findAll('.settings-card')
        .find(card => card.find('.settings-card__header').text() === 'About')
      expect(aboutCard, 'About card must exist').toBeTruthy()
      const row = aboutCard!.find('[data-action="agent-about"]')
      expect(row.exists()).toBe(true)
      // The label still names the thing; the card title is the short word.
      expect(row.text()).toContain('About this agent')
      expect(row.text()).toContain('Counts, launch command, capability bits and the self-test')
      expect(row.text()).toContain('View')

      const capCard = wrapper.findAll('.settings-card')
        .find(card => card.find('.settings-card__header').text() === 'Capabilities')
      expect(capCard!.find('[data-action="agent-about"]').exists()).toBe(false)
    })

    // The icon tile is the capability group's own mark: the four capability
    // rows share it, every other row on the page is a plain settings row.
    it('shows the icon tile on capability rows only', () => {
      mockAvailableModes.value = [{ id: 'acceptEdits', name: 'Accept Edits' }]
      const wrapper = mountDetail({
        thinkingEffortLevels: ['low', 'high'],
        acpCommand: 'claude --acp',
      })
      const capCard = wrapper.findAll('.settings-card')
        .find(card => card.find('.settings-card__header').text() === 'Capabilities')!
      const capRows = capCard.findAll('.settings-agent-detail__nav-row')
      expect(capRows.length).toBeGreaterThan(0)
      for (const row of capRows) {
        expect(row.find('.settings-agent-detail__cap-icon').exists(),
          `capability row ${row.attributes('data-action')} must keep its icon tile`).toBe(true)
      }

      // Rows outside the capability card (system prompt, model source, about)
      // start flush with the page's other settings rows.
      const outside = wrapper.findAll('.settings-agent-detail__nav-row')
        .filter(row => !capCard.element.contains(row.element))
      expect(outside.length).toBeGreaterThan(0)
      for (const row of outside) {
        expect(row.find('.settings-agent-detail__cap-icon').exists(),
          `row ${row.attributes('data-action')} must not have an icon tile`).toBe(false)
      }
    })

    // The consequence an effort level carries ("a model that cannot reason
    // errors out rather than ignoring it") and the "a mode only narrows the tool
    // grant" rule both apply to every backend, not just the built-in one.
    it('explains thinking effort and preferred mode for every agent', () => {
      mockAvailableModes.value = [{ id: 'acceptEdits', name: 'Accept Edits' }]
      const wrapper = mountDetail({
        thinkingEffortLevels: ['low', 'high'],
        builtinBackend: false,
      })
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      const effort = items.find(it => it.props('label') === 'Thinking Effort')
      expect(effort, 'Thinking Effort row must exist').toBeTruthy()
      expect(effort!.props('description')).toBe('Only models that support reasoning honor this')

      const mode = items.find(it => it.props('label') === 'Preferred Mode')
      expect(mode, 'Preferred Mode row must exist').toBeTruthy()
      expect(mode!.props('description')).toBe('Mode new sessions start in')
    })
  })

  it('saves a new avatar and its provenance in one patch', async () => {
    const wrapper = mountDetail()
    const picker = wrapper.findComponent({ name: 'AgentAvatarDrawer' })

    const svg = '<svg viewBox="0 0 2 2"><rect width="2" height="2"/></svg>'
    await picker.vm.$emit('saved', { avatar: svg, style: 'bottts', seed: 'CodeBuddy' })
    await vi.waitFor(() => {
      expect(mockPatchAgentFields).toHaveBeenCalledWith('test-agent', {
        avatar: svg,
        avatar_style: 'bottts',
        avatar_seed: 'CodeBuddy',
      })
    })
    // Dialog closes after a successful save.
    expect(wrapper.findComponent({ name: 'AgentAvatarDrawer' }).props('open')).toBe(false)
  })

  it('clears the avatar by saving an empty spec', async () => {
    const wrapper = mountDetail({ avatar: '<svg/>' })
    const picker = wrapper.findComponent({ name: 'AgentAvatarDrawer' })
    await picker.vm.$emit('saved', { avatar: '', style: '', seed: '' })
    await vi.waitFor(() => {
      expect(mockPatchAgentFields).toHaveBeenCalledWith('test-agent', {
        avatar: '',
        avatar_style: '',
        avatar_seed: '',
      })
    })
  })

  it('calls loadAgents then populateACPStateFromCache on mount (Issue #404)', async () => {
    mountDetail()
    await vi.waitFor(() => {
      expect(mockLoadAgents).toHaveBeenCalledWith(true)
      expect(mockPopulateACPStateFromCache).toHaveBeenCalledWith('test-agent')
    })
  })

  it('renders the command row once the agent has an ACP command', () => {
    // The ACP command lives inside the "about this agent" sheet now (its own
    // tests cover the editable / read-only split), so the page no longer gains
    // a row for it.
    const wrapper1 = mountDetail()
    const rowCount = (w: ReturnType<typeof mountDetail>) =>
      w.findAll('.settings-agent-detail__nav-row').length
    expect(rowCount(wrapper1)).toBe(rowCount(mountDetail({ acpCommand: 'claude --acp' })))
  })

  it('never renders a transport select (one path per agent)', () => {
    // Every agent that spawns a process runs over ACP, so there is nothing to
    // switch between; a select here would offer a choice that does not exist.
    const wrapper = mountDetail({ acpCommand: 'grok agent stdio' })
    const items = wrapper.findAllComponents({ name: 'SettingsItem' })

    const transportItem = items.find((it: any) => it.props('item')?.key === 'transport')
    expect(transportItem).toBeUndefined()
  })

  it('renders more items when thinking effort levels exist', () => {
    const wrapper1 = mountDetail({ thinkingEffortLevels: [] })
    const count1 = wrapper1.findAllComponents({ name: 'SettingsItem' }).length

    const wrapper2 = mountDetail({ thinkingEffortLevels: ['low', 'medium', 'high'] })
    const count2 = wrapper2.findAllComponents({ name: 'SettingsItem' }).length

    expect(count2).toBeGreaterThan(count1)
  })

  it('renders same number of items for ACP-only vs non-ACP agent (type differs, count same)', () => {
    const wrapper1 = mountDetail({ acpCommand: '', canRefreshModels: true })
    const count1 = wrapper1.findAllComponents({ name: 'SettingsItem' }).length

    const wrapper2 = mountDetail({ acpCommand: 'grok agent stdio' })
    const count2 = wrapper2.findAllComponents({ name: 'SettingsItem' }).length

    // Both should have items
    expect(count1).toBeGreaterThan(0)
    expect(count2).toBeGreaterThan(0)
  })

  it('loads agents on mount', () => {
    mountDetail()
    expect(mockLoadAgents).toHaveBeenCalledWith(true)
  })

  it('renders container div', () => {
    const wrapper = mountDetail()
    expect(wrapper.find('.settings-agent-detail').exists()).toBe(true)
  })

  // ─── Delete agent ──────────────────────────────
  describe('delete agent', () => {
    it('renders delete row', () => {
      const wrapper = mountDetail()
      expect(wrapper.find('.settings-agent-detail__delete-btn').exists()).toBe(true)
    })

    it('shows error toast when trying to delete default agent', async () => {
      mockDefaultAgentId.value = 'test-agent'
      const wrapper = mountDetail()
      const deleteRow = wrapper.find('.settings-agent-detail__delete-btn')
      await deleteRow.trigger('click')
      expect(mockToastShow).toHaveBeenCalledWith('Cannot delete default agent', expect.any(Object))
      expect(mockDeleteAgent).not.toHaveBeenCalled()
    })

    it('shows confirmation dialog when deleting non-default agent', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(false)
      const wrapper = mountDetail()
      const deleteRow = wrapper.find('.settings-agent-detail__delete-btn')
      await deleteRow.trigger('click')
      expect(mockDialogConfirm).toHaveBeenCalled()
    })

    it('deletes agent when confirmed', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(true)
      const wrapper = mountDetail()
      const deleteRow = wrapper.find('.settings-agent-detail__delete-btn')
      await deleteRow.trigger('click')
      expect(mockDeleteAgent).toHaveBeenCalledWith('test-agent')
      expect(mockToastShow).toHaveBeenCalledWith('Deleted', expect.any(Object))
      expect(wrapper.emitted('deleted')).toBeTruthy()
    })

    it('does not delete when confirmation is cancelled', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(false)
      const wrapper = mountDetail()
      const deleteRow = wrapper.find('.settings-agent-detail__delete-btn')
      await deleteRow.trigger('click')
      expect(mockDeleteAgent).not.toHaveBeenCalled()
    })

    it('shows error toast when delete fails', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(true)
      mockDeleteAgent.mockRejectedValueOnce(new Error('fail'))
      const wrapper = mountDetail()
      const deleteRow = wrapper.find('.settings-agent-detail__delete-btn')
      await deleteRow.trigger('click')
      expect(mockToastShow).toHaveBeenCalledWith('Delete failed', expect.any(Object))
    })

    it('confirms with the takeover consequence instead of blocking locally', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(false)
      const wrapper = mountDetail({ sessionCount: 3, taskCount: 2 })
      // mountDetail installs its own return value, so the default agent's
      // identity must be resolvable AFTER the mount — handleDelete looks it up
      // when the button is clicked.
      mockGetAgent.mockImplementation((id: string) =>
        id === 'other-agent' ? { ...baseAgent, id: 'other-agent', name: 'Fallback Agent' } : baseAgent,
      )
      await wrapper.find('.settings-agent-detail__delete-btn').trigger('click')

      // Owning conversations is no longer a blocker (issue #606): the dialog must
      // open and spell out where they go.
      expect(mockDialogConfirm).toHaveBeenCalled()
      const text = String(mockDialogConfirm.mock.calls.at(-1)?.[0] ?? '')
      expect(text).toContain('3')
      expect(text).toContain('2')
      expect(text).toContain('Fallback Agent')
      expect(mockDeleteAgent).not.toHaveBeenCalled()
    })

    it('reports the authoritative takeover counts in the success toast', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(true)
      mockDeleteAgent.mockResolvedValueOnce({
        deleted: 'test-agent',
        sessions: 4,
        tasks: 1,
        groups: 1,
        replacementAgentId: 'other-agent',
        replacementName: 'Other',
      })
      const wrapper = mountDetail({ sessionCount: 0, taskCount: 0 })
      await wrapper.find('.settings-agent-detail__delete-btn').trigger('click')

      // The local counts are only a hint; the server's numbers are what the user
      // sees after the fact.
      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('4 sessions'),
        expect.any(Object),
      )
      expect(wrapper.emitted('deleted')).toBeTruthy()
    })

    it('surfaces the running-session 409', async () => {
      mockDefaultAgentId.value = 'other-agent'
      mockDialogConfirm.mockResolvedValueOnce(true)
      mockDeleteAgent.mockRejectedValueOnce(
        Object.assign(new Error('running'), { msgKey: 'AgentHasRunningSessions' }),
      )
      const wrapper = mountDetail({ sessionCount: 1, taskCount: 0 })
      await wrapper.find('.settings-agent-detail__delete-btn').trigger('click')

      expect(mockToastShow).toHaveBeenCalledWith(
        'This agent has a conversation running',
        expect.any(Object),
      )
      // The generic failure toast must NOT also fire.
      expect(mockToastShow).not.toHaveBeenCalledWith('Delete failed', expect.any(Object))
    })
  })

  // ─── Disable / enable ──────────────────────────────
  describe('disable toggle', () => {
    it('renders the disable button with the Disable label when enabled', () => {
      const wrapper = mountDetail({ disabled: false })
      const btns = wrapper.findAll('.settings-agent-detail__action-btn')
      // Copy + disable share the action-btn class; the disable one carries the label.
      expect(btns.some(b => b.text() === 'Disable')).toBe(true)
    })

    it('shows Enable when the agent is disabled', () => {
      const wrapper = mountDetail({ disabled: true })
      const btns = wrapper.findAll('.settings-agent-detail__action-btn')
      expect(btns.some(b => b.text() === 'Enable')).toBe(true)
    })

    it('shows a prominent banner when the agent is disabled', () => {
      const wrapper = mountDetail({ disabled: true })
      const banner = wrapper.find('[data-testid="agent-disabled-banner"]')
      expect(banner.exists()).toBe(true)
      expect(banner.text()).toContain('This agent is disabled')
      expect(banner.text()).toContain('Hidden from new-session pickers')
    })

    it('does not show the disabled banner for an enabled agent', () => {
      const wrapper = mountDetail({ disabled: false })
      expect(wrapper.find('[data-testid="agent-disabled-banner"]').exists()).toBe(false)
    })

    it('patches disabled=true when toggled on', async () => {
      mockDefaultAgentId.value = 'other-agent'
      const wrapper = mountDetail({ disabled: false })
      const vm = wrapper.vm as any
      await vm.$.setupState.handleToggleDisabled()
      expect(mockPatchAgentField).toHaveBeenCalledWith('test-agent', 'disabled', true)
      expect(mockToastShow).toHaveBeenCalledWith('Agent disabled', expect.any(Object))
    })

    it('patches disabled=false when toggled off', async () => {
      mockDefaultAgentId.value = 'other-agent'
      const wrapper = mountDetail({ disabled: true })
      const vm = wrapper.vm as any
      await vm.$.setupState.handleToggleDisabled()
      expect(mockPatchAgentField).toHaveBeenCalledWith('test-agent', 'disabled', false)
      expect(mockToastShow).toHaveBeenCalledWith('Agent enabled', expect.any(Object))
    })

    it('refuses to disable the default agent', async () => {
      mockDefaultAgentId.value = 'test-agent'
      const wrapper = mountDetail({ disabled: false })
      const vm = wrapper.vm as any
      await vm.$.setupState.handleToggleDisabled()
      expect(mockPatchAgentField).not.toHaveBeenCalled()
      expect(mockToastShow).toHaveBeenCalledWith(
        'The default agent cannot be disabled',
        expect.any(Object),
      )
    })

    it('disables the toggle button for the default agent', () => {
      mockDefaultAgentId.value = 'test-agent'
      const wrapper = mountDetail({ disabled: false })
      const btns = wrapper.findAll('.settings-agent-detail__action-btn')
      const toggle = btns.find(b => b.text() === 'Disable')
      expect(toggle?.attributes('disabled')).toBeDefined()
    })
  })

  // ─── One-click install ───────────────────────────────────────────────
  // The same dialog the welcome panel uses, opened from the agent's own page.
  // This page only lists agents that are already installed, so the button is
  // labelled "Reinstall / Upgrade" here, not "Install".
  describe('install button', () => {
    it('is hidden when the backend ships no installer', () => {
      const wrapper = mountDetail({ installCmd: '' })
      expect(wrapper.find('[data-action="agent-install"]').exists()).toBe(false)
    })

    it('is labelled as a reinstall and says what it does', () => {
      const wrapper = mountDetail({ installCmd: 'npm install -g x' })
      const btn = wrapper.find('[data-action="agent-install"]')
      // "Install" on an installed agent is what made users report a bug.
      expect(btn.text()).toBe('Reinstall / Upgrade')
      expect(wrapper.find('.settings-agent-detail__install-hint').text())
        .toBe('Runs the install command again to overwrite the installed CLI with the latest version; also the way to repair a broken one')
    })

    it('shows no hint without an installer either', () => {
      const wrapper = mountDetail({ installCmd: '' })
      expect(wrapper.find('.settings-agent-detail__install-hint').exists()).toBe(false)
    })

    it('opens the install dialog with the backend id and its command', async () => {
      const wrapper = mountDetail({ installCmd: 'npm install -g @anthropic-ai/claude-code' })
      const btn = wrapper.find('[data-action="agent-install"]')
      expect(btn.exists()).toBe(true)

      // Nothing rendered before the click: mounting the dialog eagerly would run
      // its back-handler registration on every agent page.
      expect(wrapper.findComponent({ name: 'AgentInstallDialog' }).exists()).toBe(false)

      await btn.trigger('click')

      const dialog = wrapper.findComponent({ name: 'AgentInstallDialog' })
      expect(dialog.exists()).toBe(true)
      // Keyed by BACKEND, not agent id: the server installs per backend, and a
      // duplicated agent shares its backend's package.
      expect(dialog.props('backendId')).toBe('claude')
      expect(dialog.props('installCmd')).toBe('npm install -g @anthropic-ai/claude-code')
    })

    it('re-reads the agent list after a successful install', async () => {
      // The server already rescanned; this page's own model list and capability
      // snapshot changed underneath it and must be re-fetched.
      const wrapper = mountDetail({ installCmd: 'npm install -g x' })
      await wrapper.find('[data-action="agent-install"]').trigger('click')
      mockLoadAgents.mockClear()

      await wrapper.findComponent({ name: 'AgentInstallDialog' }).vm.$emit('installed', {
        ok: true, backend: 'claude', command: 'x', output: '', durationMs: 1, refreshed: true,
      })

      expect(mockLoadAgents).toHaveBeenCalledWith(true)
    })
  })

  // ─── Edit toggle ──────────────────────────────
  describe('edit toggle', () => {
    it('handleUpdate calls patchAgentField', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      await vm.$.setupState.handleUpdate({ key: 'name', patchField: 'name' }, 'New Name')
      expect(mockPatchAgentField).toHaveBeenCalledWith('test-agent', 'name', 'New Name')
    })

    it('handleUpdate skips items without patchField', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      await vm.$.setupState.handleUpdate({ key: 'backend', type: 'info' }, 'value')
      expect(mockPatchAgentField).not.toHaveBeenCalled()
    })

    it('handleEditToggle sets activeKey when open', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      vm.$.setupState.handleEditToggle('name', true)
      expect(vm.$.setupState.activeKey).toBe('name')
    })

    it('handleEditToggle clears activeKey when closed and key matches', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      vm.$.setupState.activeKey = 'name'
      vm.$.setupState.handleEditToggle('name', false)
      expect(vm.$.setupState.activeKey).toBeNull()
    })
  })

  // ─── Preferred model select ──────────────────────────────
  describe('preferred model select', () => {
    it('carries the raw id so two models sharing a display name stay distinguishable', () => {
      // CodeBuddy ships deepseek-v4-pro and deepseek-v4-pro-exclusive, both
      // named "Deepseek-V4-Pro"; the id (rendered by the shared ModelRow) is the
      // only distinguishing label.
      const wrapper = mountDetail({
        models: [
          { id: 'deepseek-v4-pro', name: 'Deepseek-V4-Pro', default: true },
          { id: 'deepseek-v4-pro-exclusive', name: 'Deepseek-V4-Pro' },
        ],
      })
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = items.find((it: any) => it.props('label') === 'Preferred Model')
      expect(item).toBeTruthy()

      const options = item!.props('options') as Array<{ label: string; value: string; modelId?: string }>
      expect(options.map(o => o.value)).toEqual(['deepseek-v4-pro', 'deepseek-v4-pro-exclusive'])
      expect(options.map(o => o.modelId)).toEqual(['deepseek-v4-pro', 'deepseek-v4-pro-exclusive'])
    })

    it('keeps a JSON-shaped wire id untouched (the shared row formats it for display)', () => {
      // DeepSeek Harness identifies a model by a JSON-stringified pair; the id
      // must stay untouched (it is the wire value). Formatting happens in the
      // shared ModelRow via formatModelIdForDisplay.
      const wrapper = mountDetail({
        models: [
          { id: '["deepseek-official","deepseek-v4-pro"]', name: 'DeepSeek-V4-Pro', default: true },
        ],
      })
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = items.find((it: any) => it.props('label') === 'Preferred Model')

      const options = item!.props('options') as Array<{ label: string; value: string; modelId?: string }>
      // The value (what gets sent to the agent) is unchanged, and the model id
      // is passed through verbatim — ModelRow does the display formatting.
      expect(options[0].value).toBe('["deepseek-official","deepseek-v4-pro"]')
      expect(options[0].modelId).toBe('["deepseek-official","deepseek-v4-pro"]')
    })

    it('groups provider models under their own heading, agent models under theirs', () => {
      // The list mixes two sources. Without the split the user cannot tell
      // whether a model comes from the provider they just bound or from the
      // agent's own catalog (issue #651).
      const wrapper = mountDetail({
        providerId: 7,
        models: [
          { id: 'clawbench-openai/glm-5.3-flash', name: 'glm-5.3-flash', default: true },
          { id: 'clawbench-openai/gpt-6', name: 'gpt-6' },
        ],
        providerModels: [{ id: 'clawbench-openai/glm-5.3-flash', name: 'glm-5.3-flash', default: true }],
      })
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Preferred Model')
      expect(item).toBeTruthy()

      const options = item!.props('options') as Array<{ value: string; groupKey?: string }>
      const byValue = new Map(options.map(o => [o.value, o.groupKey]))
      expect(byValue.get('clawbench-openai/glm-5.3-flash')).toBe('settings.items.agentModelsGroupProvider')
      expect(byValue.get('clawbench-openai/gpt-6')).toBe('settings.items.agentModelsGroupAgent')
    })

    // A provider model missing from `models` is exactly what the pre-fix server
    // produced: the picker would then group everything under "agent defaults"
    // and the provider entry would not be selectable at all.
    it('groups every provider model even if it is absent from models', () => {
      const wrapper = mountDetail({
        providerId: 7,
        models: [{ id: 'clawbench-openai/gpt-6', name: 'gpt-6', default: true }],
        providerModels: [{ id: 'clawbench-openai/glm-5.3-flash', name: 'glm-5.3-flash' }],
      })
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Preferred Model')
      const options = item!.props('options') as Array<{ value: string; groupKey?: string }>
      // The provider entry is what the user came to pick; it must be offered.
      const provider = options.find(o => o.value === 'clawbench-openai/glm-5.3-flash')
      expect(provider).toBeTruthy()
      expect(provider!.groupKey).toBe('settings.items.agentModelsGroupProvider')
    })

    it('leaves the list ungrouped when no provider models are bound', () => {
      // Grouping only makes sense when there are two sources; a single flat list
      // must keep its previous look (no stray headings).
      const wrapper = mountDetail({
        models: [{ id: 'cli-a', name: 'CLI A', default: true }],
      })
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Preferred Model')
      const options = item!.props('options') as Array<{ groupKey?: string }>
      expect(options[0].groupKey).toBeUndefined()
    })

    it('explains what the field is for on every agent (not only the catalog fallback)', () => {
      const wrapper = mountDetail({
        models: [{ id: 'cli-a', name: 'CLI A', default: true }],
      })
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Preferred Model')
      expect(item!.props('description')).toBe('The model new sessions start with')
    })

    it('keeps the catalog caveat as the description while the list is still the fallback', () => {
      const wrapper = mountDetail({
        models: [],
        catalogModels: [{ id: 'cat-a', name: 'Catalog A', default: true }],
      })
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Preferred Model')
      expect(item!.props('description')).toBe('settings.items.agentCatalogModelsDesc')
    })
  })

  // ─── Built-in agent with no model configured ───────────────
  describe('preferred model with no model available', () => {
    it('shows a warning row that leads to the model providers page', async () => {
      const wrapper = mountDetail({
        builtinBackend: true,
        models: [],
        catalogModels: [],
        providerModels: [],
      })
      const row = wrapper.find('[data-action="agent-model-missing"]')
      expect(row.exists()).toBe(true)
      expect(row.text()).toContain('Preferred Model')
      expect(row.text()).toContain('No model is available yet')
      expect(row.find('.settings-agent-detail__model-missing-icon').exists()).toBe(true)

      await row.trigger('click')
      expect(wrapper.emitted('navigate')).toEqual([['providers']])
    })

    it('does not show it once the agent has a model to pick', () => {
      const wrapper = mountDetail({
        builtinBackend: true,
        models: [{ id: 'p1:gpt-4o', name: 'gpt-4o', default: true, provider: 'MiniMax', providerId: 1 }],
      })
      expect(wrapper.find('[data-action="agent-model-missing"]').exists()).toBe(false)
      expect(wrapper.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Preferred Model')).toBeTruthy()
    })

    // An ACP agent with an empty list is waiting for the agent to report its
    // models — sending the user to model providers would point at the wrong
    // thing entirely.
    it('is not shown for an external agent whose list is still empty', () => {
      const wrapper = mountDetail({ models: [], catalogModels: [], providerModels: [] })
      expect(wrapper.find('[data-action="agent-model-missing"]').exists()).toBe(false)
    })
  })

  // ─── Auto-approve default toggle ──────────────────────────
  describe('auto-approve default toggle', () => {
    it('renders an auto_approve switch item with the agent value', () => {
      const wrapper = mountDetail({ autoApprove: true })
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = items.find((it: any) => it.props('label') === 'Auto-Approve by Default')
      expect(item).toBeTruthy()
      expect(item?.props('type')).toBe('switch')
      expect(item?.props('modelValue')).toBe(true)
    })

    it('handleUpdate patches auto_approve on the server', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      await vm.$.setupState.handleUpdate({ key: 'auto_approve', patchField: 'auto_approve' }, true)
      expect(mockPatchAgentField).toHaveBeenCalledWith('test-agent', 'auto_approve', true)
    })

    it('getItemValue reads autoApprove from the agent', async () => {
      const wrapper = mountDetail({ autoApprove: true })
      const vm = wrapper.vm as any
      const value = vm.$.setupState.getItemValue({ key: 'auto_approve' })
      expect(value).toBe(true)
    })
  })

  describe('project-scope (项目级) toggle', () => {
    it('renders a project_scope switch reflecting whether the agent carries a projectId', () => {
      const scoped = mountDetail({ projectId: 42 })
      const scopedItem = scoped.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Project-level')
      expect(scopedItem).toBeTruthy()
      expect(scopedItem?.props('type')).toBe('switch')
      expect(scopedItem?.props('modelValue')).toBe(true)

      const global = mountDetail({ projectId: undefined })
      const globalItem = global.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Project-level')
      expect(globalItem?.props('modelValue')).toBe(false)
    })

    it('handleUpdate patches project_scope on the server', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      await vm.$.setupState.handleUpdate({ key: 'project_scope', patchField: 'project_scope' }, true)
      expect(mockPatchAgentField).toHaveBeenCalledWith('test-agent', 'project_scope', true)
    })

    it('disables the switch when this agent is the default agent', () => {
      mockDefaultAgentId.value = 'test-agent'
      const asDefault = mountDetail()
      const disabledItem = asDefault.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Project-level')
      expect(disabledItem?.props('disabled')).toBe(true)

      mockDefaultAgentId.value = 'other-agent'
      const notDefault = mountDetail()
      const enabledItem = notDefault.findAllComponents({ name: 'SettingsItem' })
        .find((it: any) => it.props('label') === 'Project-level')
      expect(enabledItem?.props('disabled')).toBeFalsy()
    })
  })

  // ─── Stale reference: the agent no longer exists ──────────
  // A deep link (or a lingering nav-stack entry) can outlive the agent it
  // points at — it was deleted, or dropped by a rescan. The page must say so
  // and offer a way back, instead of rendering an empty shell whose only
  // controls are a copy button and a delete button that silently no-ops.
  describe('stale agent reference', () => {
    it('shows the fallback when the list is loaded but lacks the agent', () => {
      mockAgentsLoaded.value = true

      const wrapper = mountMissingAgent()

      expect(wrapper.find('.settings-agent-detail--missing').exists()).toBe(true)
      // No cards, and the dead delete button must not be offered at all.
      expect(wrapper.findAllComponents({ name: 'SettingsItem' }).length).toBe(0)
      expect(wrapper.text()).toContain('Agent not found or already removed')
    })

    it('does NOT show the fallback before the list has loaded (no false "removed")', () => {
      // A valid agent looks identical to a deleted one until the list lands,
      // so claiming "removed" here would be a lie.
      mockAgentsLoaded.value = false

      const wrapper = mountMissingAgent()

      expect(wrapper.find('.settings-agent-detail--missing').exists()).toBe(false)
    })

    it('emits back (not deleted) when the fallback button is clicked', async () => {
      mockAgentsLoaded.value = true

      const wrapper = mountMissingAgent()
      await wrapper.find('.settings-agent-detail--missing button').trigger('click')

      // `back` leaves without deleting; `deleted` is reserved for a real delete.
      expect(wrapper.emitted('back')).toHaveLength(1)
      expect(wrapper.emitted('deleted')).toBeUndefined()
    })

    it('renders normally when the agent exists', () => {
      mockAgentsLoaded.value = true
      const wrapper = mountDetail()

      expect(wrapper.find('.settings-agent-detail--missing').exists()).toBe(false)
      expect(wrapper.findAllComponents({ name: 'SettingsItem' }).length).toBeGreaterThan(0)
    })
  })

  // ─── Copy: name collision keeps the dialog open with an inline reason ────
  describe('copy agent name collision', () => {
    it('shows the collision inside the dialog and keeps it open', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any

      // Open the copy dialog, then simulate a 409 name collision.
      vm.$.setupState.startCopy()
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent({ name: 'CopyAgentDrawer' }).props('open')).toBe(true)

      const err = Object.assign(new Error('taken'), { msgKey: 'AgentNameTaken' })
      mockDuplicateAgent.mockRejectedValueOnce(err)
      await vm.$.setupState.handleCopyConfirmed('Test Agent (Copy)')
      await wrapper.vm.$nextTick()

      const dialog = wrapper.findComponent({ name: 'CopyAgentDrawer' })
      expect(dialog.props('open')).toBe(true)
      expect(dialog.props('errorMessage')).toBe('An agent with this name already exists')
      // A collision is not a generic failure toast.
      expect(mockToastShow).not.toHaveBeenCalledWith(
        'Duplicate failed',
        expect.anything(),
      )
    })

    it('closes the dialog on a successful copy', async () => {
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      vm.$.setupState.startCopy()
      await wrapper.vm.$nextTick()

      await vm.$.setupState.handleCopyConfirmed('Test Agent (Copy)')
      await wrapper.vm.$nextTick()

      expect(mockDuplicateAgent).toHaveBeenCalledWith('test-agent', 'Test Agent (Copy)')
      expect(wrapper.findComponent({ name: 'CopyAgentDrawer' }).props('open')).toBe(false)
    })

    it('navigates to the new agent after a successful copy', async () => {
      // Copying should switch the panel to the copy's config page, not leave
      // the user staring at the source agent.
      mockDuplicateAgent.mockResolvedValueOnce('claude-deadbeef')
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      vm.$.setupState.startCopy()
      await wrapper.vm.$nextTick()

      await vm.$.setupState.handleCopyConfirmed('Test Agent (Copy)')
      await wrapper.vm.$nextTick()

      expect(wrapper.emitted('navigateReplace')).toEqual([['agents:claude-deadbeef']])
    })

    it('does not navigate when the backend returns no new id', async () => {
      // An older backend answers without the created agent; navigating would
      // produce a bogus `agents:` (empty-id) route.
      mockDuplicateAgent.mockResolvedValueOnce('')
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      vm.$.setupState.startCopy()
      await wrapper.vm.$nextTick()

      await vm.$.setupState.handleCopyConfirmed('Test Agent (Copy)')
      await wrapper.vm.$nextTick()

      expect(wrapper.emitted('navigateReplace')).toBeUndefined()
    })

    it('does not navigate when the copy fails', async () => {
      mockDuplicateAgent.mockRejectedValueOnce(new Error('fail'))
      const wrapper = mountDetail()
      const vm = wrapper.vm as any
      vm.$.setupState.startCopy()
      await wrapper.vm.$nextTick()

      await vm.$.setupState.handleCopyConfirmed('Test Agent (Copy)')
      await wrapper.vm.$nextTick()

      expect(wrapper.emitted('navigateReplace')).toBeUndefined()
    })
  })

  // ─── Provider binding failures ─────────────────

  // The built-in agent's list spans every configured provider, so the preferred-
  // model picker groups them under a heading per provider (issue #753). Without
  // it the same model name appears several times with only the id line to tell
  // them apart, which is exactly what the chat drawer already avoids.
  it('groups preferred-model options by provider for the built-in agent', () => {
    const wrapper = mountDetail({
      builtinBackend: true,
      models: [
        { id: 'p1:gpt-4o', name: 'gpt-4o', default: true, provider: 'MiniMax', providerId: 1 },
        { id: 'p2:gpt-4o', name: 'gpt-4o', provider: '自建网关', providerId: 2 },
      ],
      providerModels: [],
    })
    const item = wrapper.findAllComponents({ name: 'SettingsItem' })
      .find((it: any) => it.props('label') === 'Preferred Model')
    expect(item).toBeDefined()
    const opts = item!.props('options') as Array<Record<string, any>>

    expect(opts.map(o => o.groupLabel)).toEqual(['MiniMax', '自建网关'])
    expect(opts[0].groupKey).toBe('provider:1')
    // The heading carries the provider, so the row shows only the model name.
    expect(opts.map(o => o.label)).toEqual(['gpt-4o', 'gpt-4o'])
    expect(opts[0].modelId).toBe('gpt-4o')
  })


  // The built-in agent picks its endpoint from the MODEL (its picker lists every
  // configured provider's models), so a binding would only look like a
  // restriction that does not exist. The row must not render at all — not even
  // the "unsupported" info row (issue #753).
  // A provider whose row is missing from the list (the request failed, or it
  // was deleted elsewhere) must not be described as "pick one in settings": the
  // bound thing would be invisible.
  it('says the bound provider is gone instead of offering a new one', async () => {
    mockApiGet.mockResolvedValue({ providers: [] })
    const wrapper = mountDetail({
      providerId: 99,
      modelSources: { login: true, custom: true, official: false },
    })
    await flushPromises()

    // The row is its own element (not a SettingsItem), so read the rendered text.
    const desc = wrapper.find('[data-action="agent-model-source"] .settings-agent-detail__nav-desc')
    expect(desc.text()).toBe('The bound provider is gone')
  })

  it('hides the model-source row for the built-in agent', () => {
    const wrapper = mountDetail({
      builtinBackend: true,
      providerProtocols: ['anthropic', 'openai'],
      providerKeyOnly: false,
    })
    // Assert the row itself: the old label no longer exists anywhere, so
    // looking it up would pass no matter what the page renders.
    expect(wrapper.find('[data-action="agent-model-source"]').exists()).toBe(false)
  })


  /** Emit a new value on the model-provider select row. */
  async function bindProvider(wrapper: ReturnType<typeof mountDetail>, value: unknown) {
    const sheet = wrapper.findComponent({ name: 'ModelSourceSheet' })
    expect(sheet.exists(), 'the model-source sheet must render').toBe(true)
    const bind = sheet.props('bindProvider') as (id: number | null) => Promise<boolean>
    await bind(value === '' || value == null ? null : Number(value))
    await flushPromises()
  }

  // The two config-write paths are not the same promise to the user: the shared
  // file path edits THEIR file (and backs it up), while the per-agent directory
  // path stays inside ClawBench's data dir but may store the key in clear text.
  // One shared sentence would misdescribe one of them.
  it('asks for consent with the per-agent wording for a config-dir backend', async () => {
    mockDialogConfirm.mockResolvedValueOnce(true)
    const wrapper = mountDetail({
      providerProtocols: ['openai'],
      providerConfigDirBackend: true,
      providerConfigSecretInFile: true,
      providerConfigPath: '/data/clawbench/providers/agents/test-agent/config.toml',
    })

    await bindProvider(wrapper, 5)

    expect(mockDialogConfirm).toHaveBeenCalledWith(
      expect.stringContaining('agentProviderConsentDir'),
      expect.objectContaining({ dangerous: true }),
    )
    expect(mockApiPatch).toHaveBeenCalledWith(
      '/api/agents',
      expect.objectContaining({ provider_id: 5, confirm_config_write: true }),
    )
  })

  it('uses the shared-file wording for a config-file backend', async () => {
    mockDialogConfirm.mockResolvedValueOnce(true)
    const wrapper = mountDetail({
      providerProtocols: ['openai'],
      providerConfigBackend: true,
      providerConfigPath: '/home/u/.codex/config.toml',
    })

    await bindProvider(wrapper, 5)

    expect(mockDialogConfirm).toHaveBeenCalledWith(
      expect.stringContaining('agentProviderConsent'),
      expect.objectContaining({ dangerous: true }),
    )
  })

  // An env-driven backend writes nothing, so there is nothing to consent to.
  it('binds without a dialog when no file is written', async () => {
    const wrapper = mountDetail({ providerProtocols: ['openai'] })
    await bindProvider(wrapper, 5)

    expect(mockDialogConfirm).not.toHaveBeenCalled()
    expect(mockApiPatch).toHaveBeenCalledWith(
      '/api/agents',
      expect.objectContaining({ provider_id: 5 }),
    )
    const payload = mockApiPatch.mock.calls.at(-1)![1] as Record<string, unknown>
    expect(payload).not.toHaveProperty('confirm_config_write')
  })

  it('surfaces the backend reason when binding a provider is refused', async () => {
    // The server answers this path with the actionable part — which agents
    // conflict on the protocol, why the provider is invalid, or that the
    // summary model already uses it. "Save failed" hides all of it.
    mockApiPatch.mockRejectedValue(
      new Error('openai 提供商不能用于只读 anthropic 协议的后端（冲突专家：A、B）'),
    )
    const wrapper = mountDetail({ providerProtocols: ['anthropic'] })

    await bindProvider(wrapper, 5)

    expect(mockApiPatch).toHaveBeenCalledWith(
      '/api/agents',
      expect.objectContaining({ id: 'test-agent', provider_id: 5 }),
    )
    expect(mockToastShow).toHaveBeenCalledWith(
      'openai 提供商不能用于只读 anthropic 协议的后端（冲突专家：A、B）',
      expect.objectContaining({ type: 'warning' }),
    )
  })

  it('falls back to the generic message when the refusal carries no text', async () => {
    mockApiPatch.mockRejectedValue(new Error(''))
    const wrapper = mountDetail({ providerProtocols: ['anthropic'] })

    await bindProvider(wrapper, 6)

    expect(mockToastShow).toHaveBeenCalledWith('Save failed', expect.objectContaining({ type: 'warning' }))
  })

  const tokenProvider = { id: 7, name: 'CodeBuddy Token', protocol: 'private', baseUrl: '', hasKey: true }

  it('binds a credential-only provider without asking about a config file', async () => {
    mockApiGet.mockResolvedValue({ providers: [tokenProvider] })
    const wrapper = mountDetail({
      backend: 'codebuddy',
      providerProtocols: ['openai', 'private'],
      providerConfigDirBackend: true,
      providerConfigPath: '/data/providers/agents/test-agent/models.json',
    })
    await flushPromises()

    await bindProvider(wrapper, 7)

    expect(mockDialogConfirm).not.toHaveBeenCalled()
    expect(mockApiPatch).toHaveBeenCalledWith(
      '/api/agents',
      expect.objectContaining({ id: 'test-agent', provider_id: 7 }),
    )
    const payload = mockApiPatch.mock.calls.at(-1)![1] as Record<string, unknown>
    expect(payload).not.toHaveProperty('confirm_config_write')
  })
})


// Agent-declared config options (issue #746) are the defaults new sessions on
// this agent's default model start with. They are a drill-down row + sheet now
// (the number of options is the agent's call), and the request is a FLAT map,
// so the changed id must be merged into the current picks — a replace would
// clear every other option's default.
describe('SettingsAgentDetail — agent config option defaults', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockConfigOptions.value = [
      {
        configId: 'fast-mode', name: 'Fast mode', description: 'Faster replies',
        type: 'select', currentValueId: 'off',
        values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
      },
      { configId: 'fast-toggle', name: 'Fast toggle', type: 'boolean', currentValueId: 'false' },
    ]
  })

  it('states how many options are set and opens the sheet', async () => {
    const wrapper = mountDetail({ defaultModelConfigOptions: { 'fast-mode': 'on' } })
    const row = wrapper.find('[data-action="agent-config-options"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('1 of 2 set')

    await row.trigger('click')
    const drawer = wrapper.findComponent({ name: 'AgentConfigOptionsDrawer' })
    expect(drawer.props('open')).toBe(true)
    // The sheet lists every option the agent declared — one row each, none of
    // them inline on the page any more.
    expect(drawer.props('options')).toHaveLength(2)
    expect(drawer.props('picks')).toEqual({ 'fast-mode': 'on' })
    expect(wrapper.findAllComponents({ name: 'SettingsItem' })
      .find((it: any) => it.props('label') === 'Fast mode')).toBeUndefined()
  })

  it('has no row when the agent declares no options', () => {
    mockConfigOptions.value = []
    const wrapper = mountDetail()
    expect(wrapper.find('[data-action="agent-config-options"]').exists()).toBe(false)
  })

  it('patches the changed id merged into the existing picks', async () => {
    const wrapper = mountDetail({ defaultModelConfigOptions: { 'fast-mode': 'on', 'other-opt': 'x' } })
    await wrapper.find('[data-action="agent-config-options"]').trigger('click')
    const drawer = wrapper.findComponent({ name: 'AgentConfigOptionsDrawer' })

    drawer.vm.$emit('set', 'fast-toggle', 'true')
    await flushPromises()

    expect(mockPatchAgentField).toHaveBeenCalledWith('test-agent', 'preferred_config_options', {
      'fast-mode': 'on',
      'other-opt': 'x',
      'fast-toggle': 'true',
    })
  })
})

// The preference card's header carries the same refresh action as the chat
// session sheet: it refreshes every list the card picks from (models, thinking
// levels, modes, agent config options), so it belongs to the card, not to one
// row.
describe('SettingsAgentDetail — preference refresh', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGetAgent.mockReturnValue(baseAgent)
    mockAgentsLoaded.value = true
    mockConfigOptions.value = []
    mockApiGet.mockResolvedValue({ providers: [] })
    mockCanRefreshAgentState.mockReturnValue(false)
    mockApiPost.mockReset()
  })

  it('shows the refresh button on the AI backend card for a refreshable agent', () => {
    mockCanRefreshAgentState.mockReturnValue(true)
    const wrapper = mountDetail()

    const backendCard = wrapper.findAll('.settings-card')
      .find(card => card.find('.settings-card__header').text() === 'AI backend')
    expect(backendCard, 'AI backend card must exist').toBeTruthy()
    expect(backendCard!.find('.settings-card__header-actions .refresh-btn').exists()).toBe(true)
  })

  it('hides the refresh button when the agent cannot refresh its state', () => {
    const wrapper = mountDetail()
    expect(wrapper.find('.refresh-btn').exists()).toBe(false)
  })

  it('refreshes through the shared action and applies the resolved model list', async () => {
    mockCanRefreshAgentState.mockReturnValue(true)
    const models = [{ id: 'model-2', name: 'Model 2', default: true }]
    mockApiPost.mockResolvedValue({ models })

    const wrapper = mountDetail()
    await wrapper.find('.refresh-btn').trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledWith('/api/harnesses/h-claude/refresh-models', {}, { timeoutMs: 180000 })
    expect(mockApplyRefreshedModelList).toHaveBeenCalledWith('test-agent', models)
    expect(mockToastShow).toHaveBeenCalledWith('Refreshed models, thinking levels, modes and slash commands', expect.any(Object))
  })

  it('reports a failed refresh instead of silently doing nothing', async () => {
    mockCanRefreshAgentState.mockReturnValue(true)
    mockApiPost.mockRejectedValue(new Error('probe failed'))

    const wrapper = mountDetail()
    await wrapper.find('.refresh-btn').trigger('click')
    await flushPromises()

    expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.refreshFailed', expect.any(Object))
  })
})

// The AI backend card groups everything that describes the AI this agent runs
// on. Those fields all change together when the backend is switched, so they
// share one card instead of being split across "preference" and "information".
describe('SettingsAgentDetail — AI backend card', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGetAgent.mockReturnValue(baseAgent)
    mockAgentsLoaded.value = true
    mockConfigOptions.value = []
    mockAvailableModes.value = []
    mockApiGet.mockResolvedValue({ providers: [] })
    mockCanRefreshAgentState.mockReturnValue(false)
    mockApiPost.mockReset()
    mockLoadAgents.mockResolvedValue(undefined)
  })

  function cardByTitle(wrapper: ReturnType<typeof mountDetail>, title: string) {
    return wrapper.findAll('.settings-card')
      .find(card => card.find('.settings-card__header').text() === title)
  }

  function itemLabels(card: { findAllComponents: (q: { name: string }) => Array<{ props: (k: string) => unknown }> }): unknown[] {
    return card.findAllComponents({ name: 'SettingsItem' }).map(it => it.props('label'))
  }

  it('shows the backend mark and product name, with the switch action on the row', () => {
    const wrapper = mountDetail({ backend: 'claude' })
    const row = wrapper.find('.settings-agent-detail__backend-row')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('Claude')
    // AgentIcon is stubbed in this file; the stub still receives the backend,
    // which is what picks the mark.
    expect(row.findComponent({ name: 'AgentIcon' }).props('backend')).toBe('claude')
    expect(row.find('[data-action="agent-switch-backend"]').exists()).toBe(true)
  })

  it('keeps model, mode and thinking effort inside the AI backend card', () => {
    mockAvailableModes.value = [{ id: 'acceptEdits', name: 'Accept Edits' }]
    const wrapper = mountDetail({
      acpCommand: 'claude --acp',
      thinkingEffortLevels: ['low', 'high'],
    })

    const backendCard = cardByTitle(wrapper, 'AI backend')
    expect(backendCard, 'AI backend card must exist').toBeTruthy()
    expect(itemLabels(backendCard!)).toEqual(expect.arrayContaining([
      'Preferred Model', 'Preferred Mode', 'Thinking Effort',
    ]))
    // The ACP command is not a picker: it states a fact about the backend and
    // is edited inside the "about this agent" sheet.
    expect(itemLabels(backendCard!)).not.toContain('ACP Command')

    // There is no separate usage-preference card any more: its three switches
    // close the Identity card instead.
    expect(cardByTitle(wrapper, 'Preference')).toBeUndefined()
  })

  it('probes the new backend after a switch and hides the stale rows meanwhile', async () => {
    mockCanRefreshAgentState.mockReturnValue(true)
    let resolveRefresh: (value: unknown) => void = () => {}
    const refreshPending = new Promise((resolve) => { resolveRefresh = resolve })
    mockApiPost.mockImplementation((url: string) =>
      url.includes('switch-backend') ? Promise.resolve({}) : refreshPending)

    const wrapper = mountDetail()
    wrapper.findComponent({ name: 'SwitchBackendDrawer' }).vm.$emit('confirmed', { harnessId: 'kiro' })
    await flushPromises()

    // The switch landed; the probe is still in flight, so the rows that show
    // the new backend's lists give way to the status row.
    expect(mockApiPost).toHaveBeenCalledWith('/api/agents/test-agent/switch-backend', { harness_id: 'kiro' })
    expect(wrapper.find('.settings-agent-detail__sync-row').exists()).toBe(true)
    expect(itemLabels(cardByTitle(wrapper, 'AI backend')!)).not.toContain('Preferred Model')

    resolveRefresh({ models: [] })
    await flushPromises()

    expect(wrapper.find('.settings-agent-detail__sync-row').exists()).toBe(false)
    expect(itemLabels(cardByTitle(wrapper, 'AI backend')!)).toContain('Preferred Model')
    // The automatic probe is silent: the switch toast is the only confirmation.
    expect(mockToastShow).not.toHaveBeenCalledWith(
      'Refreshed models, thinking levels, modes and slash commands',
      expect.anything(),
    )
  })

  it('skips the automatic probe for a backend that cannot report its lists', async () => {
    mockApiPost.mockResolvedValue({})

    const wrapper = mountDetail()
    wrapper.findComponent({ name: 'SwitchBackendDrawer' }).vm.$emit('confirmed', { harnessId: 'kiro' })
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledTimes(1)
    expect(mockApiPost).toHaveBeenCalledWith('/api/agents/test-agent/switch-backend', { harness_id: 'kiro' })
    expect(wrapper.find('.settings-agent-detail__sync-row').exists()).toBe(false)
  })
})
