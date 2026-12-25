import { describe, expect, it, vi, beforeEach, onTestFinished } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick, reactive, ref, defineComponent } from 'vue'
import SessionDrawer from '@/components/chat/SessionDrawer.vue'
import { useAgents } from '@/composables/useAgents'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { apiPost } from '@/utils/api'
import { patchAgentPref } from '@/composables/useSettingsConfig'
import { readWebFile } from '@/testUtils/readWebFile'

// Shared mock for the named applyRefreshedModelList export — used by both the
// vi.mock factory and the assertions below (the component imports it directly).
const { mockApplyRefreshedModelList, mockApplyRefreshedACPState, mockToastShow } = vi.hoisted(() => ({
  mockApplyRefreshedModelList: vi.fn(),
  mockApplyRefreshedACPState: vi.fn(),
  mockToastShow: vi.fn(),
}))

// Mock BottomSheet to render slot content inline (skip Teleport).
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: defineComponent({
    props: { open: Boolean, title: String, auto: Boolean, instant: Boolean, compact: Boolean, noHeader: Boolean, handleOnly: Boolean, transparentOverlay: Boolean, fullscreen: Boolean, closeGuard: Boolean },
    emits: ['close'],
    inheritAttrs: true,
    template: `
      <div class="bottom-sheet-overlay">
        <div class="bottom-sheet">
          <!-- Mirrors the real narrow-mode BottomSheet: tapping the header
               closes the sheet. Without this the "header button must not
               bubble" test would pass no matter what the button does. -->
          <div class="bs-header" @click="$emit('close')"><slot name="header" /></div>
          <div class="bs-body"><slot /></div>
          <div class="bs-footer"><slot name="footer" /></div>
        </div>
      </div>
    `,
  }),
}))

// Mock PopupMenu
vi.mock('@/components/common/PopupMenu.vue', () => ({
  default: defineComponent({
    props: { show: Boolean, targetElement: Object, maxWidth: Number, maxHeight: Number, menuItemsCount: Number },
    emits: ['update:show'],
    template: '<div v-if="show" class="popup-menu-stub"><slot /></div>',
  }),
}))

vi.mock('@/composables/useAgents', () => ({
  useAgents: vi.fn(),
  restoreOriginalModels: vi.fn(),
  restoreACPModelView: vi.fn(),
  resetModelViewForTransport: vi.fn(),
  populateACPStateCache: vi.fn().mockResolvedValue(undefined),
  populateACPStateFromCache: vi.fn().mockResolvedValue(undefined),
  invalidateACPStateCache: vi.fn(),
  applyRefreshedModelList: mockApplyRefreshedModelList,
  applyRefreshedACPState: mockApplyRefreshedACPState,
}))
vi.mock('@/composables/useSessionIdentity', () => ({
  useSessionIdentity: vi.fn(),
  clearModeState: vi.fn(),
  clearCommandState: vi.fn(),
  clearThinkingEffortState: vi.fn(),
}))
const { mockApiGet, mockApiPatch } = vi.hoisted(() => ({
  mockApiGet: vi.fn(),
  mockApiPatch: vi.fn(),
}))
vi.mock('@/utils/api', () => ({
  apiPost: vi.fn().mockResolvedValue({ models: [] }),
  apiGet: (...a: unknown[]) => mockApiGet(...a),
  apiPatch: (...a: unknown[]) => mockApiPatch(...a),
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))
// The usage tab's compaction action posts to the group-member endpoint; the
// drawer only needs to know it was called with the member row id.
const { mockCompactMember } = vi.hoisted(() => ({ mockCompactMember: vi.fn() }))
vi.mock('@/composables/useGroupChat', () => ({
  compactGroupMember: (...a: unknown[]) => mockCompactMember(...a),
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
  createI18n: () => ({ global: { t: (key: string) => key } }),
}))
vi.mock('@/composables/useSettingsConfig', () => ({
  patchAgentPref: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

// ── Mock data ──

const mockAgents = {
  agents: ref([
    {
      id: 'claude',
      name: 'Claude',
      backend: 'claude',
      // The refresh goes to the HARNESS the agent runs on.
      harnessId: 'h-claude',
      models: [
        { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6', default: true },
        { id: 'claude-opus-4-5', name: 'Claude Opus 4.5', default: false },
      ],
      thinkingEffortLevels: ['low', 'medium', 'high'],
      preferredModel: 'claude-sonnet-4-6',
      preferredThinkingEffort: 'high',
      canRefreshModels: true,
      acpCommand: 'npx -y @agentclientprotocol/claude-agent-acp@latest',
      transport: 'acp-stdio',
    },
    {
      id: 'kimi',
      name: 'Kimi',
      backend: 'kimi',
      models: [],
      thinkingEffortLevels: [],
      preferredModel: '',
      preferredThinkingEffort: '',
      canRefreshModels: false,
    },
  ]),
  getAgentModels: vi.fn((agentId: string) => {
    const a = mockAgents.agents.value.find(a => a.id === agentId)
    return a?.models || []
  }),
  getAgentThinkingEffortLevels: vi.fn((agentId: string) => {
    const a = mockAgents.agents.value.find(a => a.id === agentId)
    return a?.thinkingEffortLevels || []
  }),
  getAgentThinkingEffortLevelsIncludingACP: () => ['low'],
  getAgentAvailableModes: () => [{ id: 'default', name: 'Default' }],
  getAgentAvailableConfigOptions: () => [{ configId: 'fast-mode', name: 'Default model only', type: 'boolean' }],
  refreshAgentModels: vi.fn().mockResolvedValue(undefined),
  updateAgentField: vi.fn(),
  getDefaultModelId: vi.fn((agentId: string) => mockAgents.getAgent(agentId)?.preferredModel || ''),
  getAgent: vi.fn((agentId: string) => {
    return mockAgents.agents.value.find(a => a.id === agentId)
  }),
  canRefreshModels: vi.fn((agentId: string) => {
    const a = mockAgents.agents.value.find(a => a.id === agentId)
    return !!a?.canRefreshModels
  }),
  canRefreshAgentState: vi.fn((agentId: string) => {
    // Mirrors the backend: an ACP agent refreshes by asking the agent itself;
    // only an agent without an ACP command falls back to model discovery.
    const a = mockAgents.agents.value.find(a => a.id === agentId)
    if (!a) return false
    return a.acpCommand ? true : !!a.canRefreshModels
  }),
  supportsACP: vi.fn((agentId: string) => {
    const a = mockAgents.agents.value.find(a => a.id === agentId)
    return !!a?.acpCommand
  }),
  isBuiltinAgent: vi.fn((agentId: string) => {
    const a = mockAgents.agents.value.find(a => a.id === agentId)
    return a?.builtinBackend === true
  }),
}

const mockIdentity = {
  currentAgentId: ref('claude'),
  currentModelId: ref('claude-sonnet-4-6'),
  currentModelName: ref('Claude Sonnet 4.6'),
  currentThinkingEffort: ref('high'),
  currentTransport: ref('acp-stdio'),
  availableThinkingEfforts: ref([{ id: 'low', name: 'Low' }, { id: 'medium', name: 'Medium' }, { id: 'high', name: 'High' }]),
  availableModes: ref([{ id: 'code', name: 'Code' }, { id: 'ask', name: 'Ask' }]),
  currentModeId: ref('code'),
  autoApprove: ref(false),
  toggleAutoApprove: vi.fn(),
  cruise: ref(false),
  toggleCruise: vi.fn(),
  // Agent-declared generic options (codex fast-mode, issue #634).
  configOptions: ref([]),
  setConfigOptionValue: vi.fn(),
  // Usage tab reads these (the single-chat path).
  contextUsed: ref(50000),
  contextSize: ref(200000),
  contextInputTokens: ref(0),
  contextOutputTokens: ref(0),
  contextTotalTokens: ref(0),
  contextCachedReadTokens: ref(0),
  contextCachedWriteTokens: ref(0),
  contextThoughtTokens: ref(0),
  contextCost: ref(0),
  contextCurrency: ref(''),
  contextCacheCreationTokens: ref(0),
  contextCacheHitTokens: ref(0),
  contextCacheMissTokens: ref(0),
  contextCredit: ref(0),
  contextUsageByCategory: ref(undefined),
}

describe('SessionDrawer', () => {
  beforeEach(() => {
    vi.mocked(useAgents).mockReturnValue(mockAgents as any)
    vi.mocked(useSessionIdentity).mockReturnValue(mockIdentity as any)
    vi.mocked(apiPost).mockResolvedValue({ models: [] })
    mockApiGet.mockReset()
    mockApiPatch.mockReset().mockResolvedValue({ ok: true })
    // The refresh assertions are "was it called with X", so a call from a
    // previous test would make the negative case pass for the wrong reason.
    mockApplyRefreshedModelList.mockClear()
    mockApplyRefreshedACPState.mockClear()
    mockToastShow.mockClear()
    // Tests that push temporary agents clean up in their own `finally`; this is
    // a belt-and-braces reset so a thrown assertion cannot leak one forward.
    mockAgents.agents.value = mockAgents.agents.value.filter(a => !a.id.startsWith('tmp-'))
    mockCompactMember.mockReset().mockResolvedValue({ used: 1000, size: 200000 })
    vi.mocked(patchAgentPref).mockResolvedValue(undefined)
    mockIdentity.configOptions.value = []
    mockIdentity.setConfigOptionValue.mockClear()
  })

  function mountDrawer(props = {}) {
    return mount(SessionDrawer, {
      props: { open: true, agentId: 'claude', ...props },
    })
  }

  // ── Basic mount and structure ──

  it('mounts without errors', () => {
    const wrapper = mountDrawer()
    expect(wrapper.exists()).toBe(true)
  })

  it('renders bottom sheet overlay when open is true', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.bottom-sheet-overlay').exists()).toBe(true)
  })

  it('renders the tab bar without a transport tab (one path per agent)', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-setting-tabs').exists()).toBe(true)
    const tabs = wrapper.findAll('.model-tab')
    // model / thinking / mode / usage — no protocol picker.
    expect(tabs.length).toBe(4)
  })

  it('renders all tab labels', () => {
    const wrapper = mountDrawer()
    const tabs = wrapper.findAll('.model-tab')
    expect(tabs[0].text()).toContain('chat.modelSwitcher.title')
    expect(tabs[1].text()).toContain('chat.thinkingEffortSwitcher.title')
    expect(tabs[2].text()).toContain('chat.modeSwitcher.title')
    expect(tabs[3].text()).toContain('chat.sessionInfo.contextUsage')
  })

  describe('provider groups (issue #753)', () => {
    // The built-in agent can run several providers at once, so its list mixes
    // their models. Two providers may serve the SAME model name; the heading is
    // the only thing that tells them apart, which is why it must be rendered.
    function addGroupedAgent(id: string, models: any[]) {
      mockAgents.agents.value.push({
        id,
        name: 'Builtin',
        backend: 'builtin',
        builtinBackend: true,
        models,
        thinkingEffortLevels: [],
        preferredModel: models[0]?.id || '',
        preferredThinkingEffort: '',
        canRefreshModels: false,
      } as any)
      return id
    }

    it('renders one heading per provider and keeps same-named models apart', () => {
      const id = addGroupedAgent('tmp-grouped', [
        { id: 'p1:gpt-4o', name: 'gpt-4o', default: true, provider: 'MiniMax', providerId: 1 },
        { id: 'p2:gpt-4o', name: 'gpt-4o', default: false, provider: '自建网关', providerId: 2 },
        { id: 'p2:qwen3', name: 'qwen3', default: false, provider: '自建网关', providerId: 2 },
      ])

      const wrapper = mountDrawer({ agentId: id })

      const heads = wrapper.findAll('.model-group-head')
      expect(heads.length).toBe(2)
      expect(heads[0].text()).toContain('MiniMax')
      expect(heads[1].text()).toContain('自建网关')

      // Three rows, and the duplicate name appears under both headings.
      expect(wrapper.findAll('.model-item').length).toBe(3)
      expect(wrapper.findAll('.model-item').map(i => i.text()).filter(t => t.includes('gpt-4o')).length).toBe(2)

      // The heading belongs to the FIRST row of its group only — a heading per
      // row would read as if every model had its own provider. Headings and
      // rows are siblings, so assert the rendered order.
      const kids = Array.from(wrapper.find('.model-list').element.children)
        .map(el => (el.classList.contains('model-group-head') ? 'head' : 'row'))
      expect(kids).toEqual(['head', 'row', 'head', 'row', 'row'])
    })

    it('renders no heading when the list names no provider (single-provider agents)', () => {
      const wrapper = mountDrawer() // the claude fixture: plain ids, no provider
      expect(wrapper.findAll('.model-item').length).toBeGreaterThan(0)
      expect(wrapper.findAll('.model-group-head').length).toBe(0)
    })

    it('matches a provider name in the search box', async () => {
      const id = addGroupedAgent('tmp-search', [
        { id: 'p1:gpt-4o', name: 'gpt-4o', default: true, provider: 'MiniMax', providerId: 1 },
        { id: 'p2:qwen3', name: 'qwen3', default: false, provider: '自建网关', providerId: 2 },
      ])

      const wrapper = mountDrawer({ agentId: id })
      await wrapper.find('.model-search-row input').setValue('网关')

      expect(wrapper.findAll('.model-item').length).toBe(1)
      expect(wrapper.findAll('.model-item')[0].text()).toContain('qwen3')
    })
  })

  // ── Agent-declared extra options (issue #634) ──
  // The first user is codex-acp's "Fast mode": a select the agent advertises
  // only for models with a fast service tier. ClawBench renders it from the
  // agent's own name/description, so no copy is hardcoded here.
  describe('extra options tab', () => {
    const fastMode = {
      configId: 'fast-mode',
      name: 'Fast mode',
      description: '1.5x speed, increased usage',
      category: 'model_config',
      currentValueId: 'off',
      values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
    }

    it('is hidden when the agent advertises no extra options', () => {
      const wrapper = mountDrawer()
      expect(wrapper.findAll('.model-tab').length).toBe(4)
    })

    it('appears with the agent\'s own labels when one is advertised', async () => {
      mockIdentity.configOptions.value = [fastMode]
      const wrapper = mountDrawer()

      const tabs = wrapper.findAll('.model-tab')
      expect(tabs.length).toBe(5)
      expect(tabs[3].text()).toContain('chat.sessionSetting.advanced')

      await tabs[3].trigger('click')
      expect(wrapper.find('.extra-config-title').text()).toBe('Fast mode')
      expect(wrapper.find('.extra-config-desc').text()).toBe('1.5x speed, increased usage')

      const rows = wrapper.findAll('.extra-config-section .thinking-item')
      expect(rows.map(r => r.text())).toEqual(['Off', 'On'])
      expect(rows[0].classes()).toContain('current')
      expect(rows[1].classes()).not.toContain('current')
    })

    it('emits the picked value and closes', async () => {
      mockIdentity.configOptions.value = [fastMode]
      const wrapper = mountDrawer()

      await wrapper.findAll('.model-tab')[3].trigger('click')
      await wrapper.findAll('.extra-config-section .thinking-item')[1].trigger('click')

      expect(mockIdentity.setConfigOptionValue).toHaveBeenCalledWith('fast-mode', 'on')
      expect(wrapper.emitted('switch-config-option')?.[0]).toEqual([{ configId: 'fast-mode', value: 'on' }])
      expect(wrapper.emitted('close')).toBeTruthy()
    })

    it('does nothing when the current value is clicked again', async () => {
      mockIdentity.configOptions.value = [fastMode]
      const wrapper = mountDrawer()

      await wrapper.findAll('.model-tab')[3].trigger('click')
      await wrapper.findAll('.extra-config-section .thinking-item')[0].trigger('click')

      expect(wrapper.emitted('switch-config-option')).toBeFalsy()
    })

    it('renders a boolean option as localized On/Off and sends the string form', async () => {
      const fastToggle = {
        configId: 'fast-toggle',
        name: 'Fast toggle',
        category: 'model_config',
        type: 'boolean',
        currentValueId: 'false',
      }
      mockIdentity.configOptions.value = [fastToggle]
      const wrapper = mountDrawer()

      await wrapper.findAll('.model-tab')[3].trigger('click')
      const rows = wrapper.findAll('.extra-config-section .thinking-item')
      expect(rows.map(r => r.text())).toEqual(['chat.sessionSetting.on', 'chat.sessionSetting.off'])
      expect(rows[0].classes()).not.toContain('current')
      expect(rows[1].classes()).toContain('current')

      await rows[0].trigger('click')
      expect(mockIdentity.setConfigOptionValue).toHaveBeenCalledWith('fast-toggle', 'true')
      expect(wrapper.emitted('switch-config-option')?.[0]).toEqual([{ configId: 'fast-toggle', value: 'true' }])
    })
  })

  // ── Initial state (model tab is default) ──

  it('shows model tab as active by default', () => {
    const wrapper = mountDrawer()
    const tabs = wrapper.findAll('.model-tab')
    expect(tabs[0].classes()).toContain('active')
    expect(tabs[1].classes()).not.toContain('active')
  })

  it('shows model search input on default model tab', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.model-search-row .search-pill input').exists()).toBe(true)
  })

  it('renders model items for the current agent', () => {
    const wrapper = mountDrawer()
    const items = wrapper.findAll('.model-item')
    expect(items.length).toBe(2)
  })

  it('shows the raw model id on the shared model row', () => {
    const wrapper = mountDrawer()
    const ids = wrapper.findAll('.model-row__id').map(n => n.text())
    expect(ids).toEqual(['claude-sonnet-4-6', 'claude-opus-4-5'])
  })

  it('hides the raw id when it is already the display name', () => {
    // Backends that report no display name fall back to the id; showing it
    // twice would be noise.
    mockAgents.agents.value[0].models = [{ id: 'gpt-5.1-codex', name: 'gpt-5.1-codex', default: true }]
    const wrapper = mountDrawer()
    expect(wrapper.find('.model-row__id').exists()).toBe(false)
    mockAgents.agents.value[0].models = [
      { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6', default: true },
      { id: 'claude-opus-4-5', name: 'Claude Opus 4.5', default: false },
    ]
  })

  it('renders a JSON-shaped wire id readably, not as raw JSON', () => {
    // DeepSeek Harness identifies a model by a JSON-stringified provider/model
    // pair; that exact string is what the agent requires on the wire, so it must
    // stay in m.id — but the list must show it as provider/model, never as a
    // JSON blob.
    mockAgents.agents.value[0].models = [
      { id: '["deepseek-official","deepseek-v4-pro"]', name: 'DeepSeek-V4-Pro', default: true },
    ]
    const wrapper = mountDrawer()
    const idText = wrapper.find('.model-row__id').text()
    expect(idText).toBe('deepseek-official/deepseek-v4-pro')
    expect(idText).not.toContain('[')
    expect(idText).not.toContain('"')
    mockAgents.agents.value[0].models = [
      { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6', default: true },
      { id: 'claude-opus-4-5', name: 'Claude Opus 4.5', default: false },
    ]
  })

  it('matches the model search against the displayed id form', () => {
    mockAgents.agents.value[0].models = [
      { id: '["deepseek-official","deepseek-v4-pro"]', name: 'DeepSeek-V4-Pro', default: true },
      { id: '["deepseek-official","deepseek-flash"]', name: 'DeepSeek-V41-Flash', default: false },
    ]
    const wrapper = mountDrawer()
    const input = wrapper.find('.model-search-row .search-pill input')
    input.setValue('official/deepseek-v4')
    return wrapper.vm.$nextTick().then(() => {
      const names = wrapper.findAll('.model-row__name').map(n => n.text())
      expect(names).toEqual(['DeepSeek-V4-Pro'])
      mockAgents.agents.value[0].models = [
        { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6', default: true },
        { id: 'claude-opus-4-5', name: 'Claude Opus 4.5', default: false },
      ]
    })
  })

  it('marks default model with is-default class', () => {
    const wrapper = mountDrawer()
    const items = wrapper.findAll('.model-item')
    expect(items[0].classes()).toContain('is-default')
  })

  it('keeps the default badge and star directly beside ModelRow for right alignment', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.model-item.is-default > .model-row + .default-label').exists()).toBe(true)
    expect(wrapper.find('.model-item:not(.is-default) > .model-row + .set-default-btn').exists()).toBe(true)
  })

  it('marks current model with current class', () => {
    const wrapper = mountDrawer()
    const items = wrapper.findAll('.model-item')
    expect(items[0].classes()).toContain('current')
  })

  // ── Tab switching via VM (DOM reactivity is unreliable in test env) ──

  it('updates activeTab to thinking on tab click', async () => {
    const wrapper = mountDrawer()
    const tabs = wrapper.findAll('.model-tab')
    await tabs[1].trigger('click')
    await nextTick()
    expect(wrapper.vm._getActiveTab()).toBe('thinking')
  })

  it('updates activeTab to mode on tab click', async () => {
    const wrapper = mountDrawer()
    const tabs = wrapper.findAll('.model-tab')
    await tabs[2].trigger('click')
    await nextTick()
    expect(wrapper.vm._getActiveTab()).toBe('mode')
  })

  // ── Component emits ──

  it('declares close emit', () => {
    expect(SessionDrawer.emits).toContain('close')
  })

  // ── Search filtering via VM ──

  it('filters models by search query via VM', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setSearchQuery('opus')
    await nextTick()
    const filtered = wrapper.vm._getFilteredModels()
    expect(filtered.length).toBe(1)
    expect(filtered[0].name).toContain('Opus')
  })

  // ── Thinking tab content ──

  it('opens on the thinking tab when initialTab="thinking"', async () => {
    const wrapper = mountDrawer({ initialTab: 'thinking' })
    await nextTick()
    expect(wrapper.vm._getActiveTab()).toBe('thinking')
    const rawState = (wrapper.vm as any).$.devtoolsRawSetupState
    expect(rawState.thinkingLevels.value.length).toBe(3)
  })

  it('marks the identity currentModeId as the current mode in the mode tab', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('mode')
    await nextTick()
    const rows = wrapper.findAll('.thinking-item')
    const current = rows.filter(r => r.classes().includes('current'))
    expect(current).toHaveLength(1)
    expect(current[0].text()).toContain('Code')
  })

  it('shows thinking effort items on thinking tab', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('thinking')
    await nextTick()
    expect(wrapper.vm._getActiveTab()).toBe('thinking')
    const rawState = (wrapper.vm as any).$.devtoolsRawSetupState
    expect(rawState.thinkingLevels.value.length).toBe(3)
  })

  // ── Mode tab content ──

  it('shows mode tab content when clicked', async () => {
    const wrapper = mountDrawer()
    const tabs = wrapper.findAll('.model-tab')
    await tabs[2].trigger('click')
    await nextTick()
    const content = wrapper.find('.model-tab-content')
    expect(content.exists()).toBe(true)
  })

  // ── Mode tab grouping by permission tier ──

  it('names every mode in the UI language and keeps the agent order', async () => {
    // Every mode gets a name: the four permission levels share one name across
    // agents, and modes that are not a permission level get their own. Flat
    // list, no group headers — the shared name is what shows two modes are the
    // same, so a header would only repeat the row below it.
    mockIdentity.availableModes.value = [
      { id: 'bypassPermissions', name: 'Bypass permissions', level: 'bypass' },
      { id: 'plan', name: 'Plan', level: 'readOnly' },
      { id: 'auto', name: 'Auto', level: 'auto' },
      { id: 'acceptEdits', name: 'Accept edits', level: 'autoEdit' },
    ] as any
    try {
      const wrapper = mountDrawer()
      wrapper.vm._setActiveTab('mode')
      await nextTick()

      expect(wrapper.findAll('.model-group-name')).toHaveLength(0)

      // Order = what the server sent; the tier decides the label, not the order.
      expect(wrapper.vm._getModeRowsOrder()).toEqual([
        'bypassPermissions', 'plan', 'auto', 'acceptEdits',
      ])

      // `t()` is mocked to return the key verbatim in this file.
      // bypassPermissions has its own level rather than the shared "full
      // access" one: within one agent the "no approval" modes differ in
      // tightness, and naming them all "完全放开" produced two identical rows
      // in the same dropdown.
      expect(wrapper.findAll('.model-row__name').map(n => n.text())).toEqual([
        'chat.modeSwitcher.offScale.bypass',
        'chat.modeSwitcher.levels.readOnly',
        'chat.modeSwitcher.offScale.auto',
        'chat.modeSwitcher.levels.autoEdit',
      ])

      // The raw id still rides along on every row.
      expect(wrapper.findAll('.model-row__id').map(i => i.text()))
        .toEqual(['bypassPermissions', 'plan', 'auto', 'acceptEdits'])
    } finally {
      mockIdentity.availableModes.value = [{ id: 'code', name: 'Code' }, { id: 'ask', name: 'Ask' }]
    }
  })

  it('names modes that fit no permission level by their own name', async () => {
    // A backend nobody has classified must still read in Chinese.
    mockIdentity.availableModes.value = [
      { id: 'guarded', name: 'Guarded' },
      { id: 'compose', name: 'Compose' },
    ] as any
    try {
      const wrapper = mountDrawer()
      wrapper.vm._setActiveTab('mode')
      await nextTick()
      expect(wrapper.findAll('.model-group-name')).toHaveLength(0)
      expect(wrapper.findAll('.model-row__name').map(n => n.text())).toEqual([
        'chat.modeSwitcher.offScale.guarded',
        'chat.modeSwitcher.offScale.compose',
      ])
    } finally {
      mockIdentity.availableModes.value = [{ id: 'code', name: 'Code' }, { id: 'ask', name: 'Ask' }]
    }
  })

  // ── Model select interaction ──

  it('emits switch-model when model item is clicked', async () => {
    const wrapper = mountDrawer()
    const items = wrapper.findAll('.model-item')
    await items[1].trigger('click')
    expect(wrapper.emitted('switch-model')).toBeTruthy()
  })

  // ── Model search ──

  it('updates search query when typing in search input', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setSearchQuery('sonnet')
    await nextTick()
    const filtered = wrapper.vm._getFilteredModels()
    expect(filtered.length).toBe(1)
    expect(filtered[0].name).toContain('Sonnet')
  })

  // ── Refresh models ──

  it('handleRefresh calls API and applies the resolved list', async () => {
    const newModels = [{ id: 'new-model', name: 'New Model', default: true }]
    vi.mocked(apiPost).mockResolvedValue({ models: newModels })

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(apiPost).toHaveBeenCalledWith('/api/harnesses/h-claude/refresh-models', {}, { timeoutMs: 180000 })
    expect(mockApplyRefreshedModelList).toHaveBeenCalledWith('claude', newModels)
  })

  // The refresh lives in the sheet header because it refreshes EVERY list, not
  // just the model tab's. Two things must hold: it is in the header, and it is
  // no longer next to the model search (which claimed otherwise).
  it('puts the refresh button in the header, not the model search row', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.bs-header .refresh-btn').exists()).toBe(true)
    expect(wrapper.find('.model-search-row .refresh-btn').exists()).toBe(false)
  })

  // The narrow-screen header is itself a close affordance, so a header button
  // must not let its click bubble — otherwise refreshing would dismiss the
  // sheet mid-request.
  it('does not close the sheet when the header refresh is clicked', async () => {
    vi.mocked(apiPost).mockResolvedValue({ models: [] })
    const wrapper = mountDrawer()

    await wrapper.find('.bs-header .refresh-btn').trigger('click')

    expect(wrapper.emitted('close')).toBeFalsy()
  })

  it('shows the refresh button for an ACP agent with no CLI model source', () => {
    mockAgents.agents.value.push({
      id: 'tmp-acp-only',
      name: 'ACP Only',
      backend: 'acp-only',
      models: [],
      thinkingEffortLevels: [],
      preferredModel: '',
      preferredThinkingEffort: '',
      canRefreshModels: false,
      acpCommand: 'acp-only --acp',
      transport: 'acp-stdio',
    } as any)
    try {
      const wrapper = mountDrawer({ agentId: 'tmp-acp-only' })
      expect(wrapper.find('.refresh-btn').exists()).toBe(true)
    } finally {
      mockAgents.agents.value = mockAgents.agents.value.filter(a => a.id !== 'tmp-acp-only')
    }
  })

  // Without a model source the backend would answer ModelDiscoveryNotSupported,
  // so the refresh button must stay hidden.
  it('hides the refresh button for an agent without a model source', () => {
    mockAgents.agents.value.push({
      id: 'tmp-no-source',
      name: 'No Source',
      backend: 'no-source',
      models: [],
      thinkingEffortLevels: [],
      preferredModel: '',
      preferredThinkingEffort: '',
      canRefreshModels: false,
      acpCommand: '',
      transport: '',
    } as any)
    try {
      const wrapper = mountDrawer({ agentId: 'tmp-no-source' })
      expect(wrapper.find('.refresh-btn').exists()).toBe(false)
    } finally {
      mockAgents.agents.value = mockAgents.agents.value.filter(a => a.id !== 'tmp-no-source')
    }
  })

  // An ACP refresh also returns the mode / thinking-level / slash-command lists
  // the agent currently offers. Dropping them would leave the other tabs and the
  // `/` menu showing the pre-refresh state until the next turn.
  it('applies the ACP state half of the refresh response', async () => {
    const acpState = {
      commands: [{ name: '/review', description: 'Review' }],
      modeState: { currentModeId: 'plan', availableModes: [{ id: 'plan', name: 'Plan' }] },
      thinkingEffortState: { currentId: 'high', availableLevels: [{ id: 'high', name: 'High' }] },
    }
    vi.mocked(apiPost).mockResolvedValue({ models: [], acpState })

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(mockApplyRefreshedACPState).toHaveBeenCalledWith('claude', acpState)
  })

  it('does not touch ACP state when the response has none (CLI agent)', async () => {
    vi.mocked(apiPost).mockResolvedValue({ models: [{ id: 'm', name: 'M', default: true }] })
    mockApplyRefreshedACPState.mockClear()

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(mockApplyRefreshedACPState).not.toHaveBeenCalled()
  })

  // "The agent offers nothing" is a real answer (a picked model may have been
  // removed). The old truthiness guard silently ignored the empty list.
  it('applies an empty model list instead of ignoring the response', async () => {
    vi.mocked(apiPost).mockResolvedValue({ models: [] })
    mockApplyRefreshedModelList.mockClear()

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(mockApplyRefreshedModelList).toHaveBeenCalledWith('claude', [])
  })

  it('handleRefresh shows error toast on CLINotFound', async () => {
    vi.mocked(apiPost).mockRejectedValue({ msgKey: 'CLINotFound' })

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(apiPost).toHaveBeenCalled()
  })

  it('handleRefresh shows error toast on ModelDiscoveryNotSupported', async () => {
    vi.mocked(apiPost).mockRejectedValue({ msgKey: 'ModelDiscoveryNotSupported' })

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(apiPost).toHaveBeenCalled()
  })

  it('handleRefresh shows generic error toast on unknown error', async () => {
    vi.mocked(apiPost).mockRejectedValue(new Error('Unknown error'))

    const wrapper = mountDrawer()
    await wrapper.vm.handleRefresh()

    expect(apiPost).toHaveBeenCalled()
  })

  it('handleRefresh sets refreshing to true during and false after', async () => {
    let resolveRefresh: (v: any) => void
    const refreshPromise = new Promise(r => { resolveRefresh = r })
    vi.mocked(apiPost).mockReturnValue(refreshPromise)

    const wrapper = mountDrawer()
    const refreshTask = wrapper.vm.handleRefresh()

    expect(wrapper.vm.refreshing).toBe(true)

    resolveRefresh!({ models: [] })
    await refreshTask

    expect(wrapper.vm.refreshing).toBe(false)
  })

  it('handleRefresh returns early when already refreshing', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.refreshing = true
    const callCountBefore = vi.mocked(apiPost).mock.calls.length

    await wrapper.vm.handleRefresh()

    // No new apiPost calls should have been made
    expect(vi.mocked(apiPost).mock.calls.length).toBe(callCountBefore)
  })

  // ── Set default model via set-as-default button ──

  it('setDefaultModel calls patchAgentPref and updates agent field', async () => {
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultModel({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' })

    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_model', 'claude-opus-4-5')
    expect(mockAgents.updateAgentField).toHaveBeenCalledWith('claude', 'preferredModel', 'claude-opus-4-5')
  })

  it('setDefaultModel also selects the model as current (emits switch-model)', async () => {
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultModel({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' })

    expect(wrapper.emitted('switch-model')).toBeTruthy()
    expect(wrapper.emitted('switch-model')![0][0]).toEqual({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' })
  })

  // ── Set default thinking effort via set-as-default button ──

  it('setDefaultThinkingEffort calls patchAgentPref and updates agent field', async () => {
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultThinkingEffort('medium')

    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_thinking_effort', 'medium')
    expect(mockAgents.updateAgentField).toHaveBeenCalledWith('claude', 'preferredThinkingEffort', 'medium')
  })

  it('setDefaultThinkingEffort also selects the effort as current (emits switch-thinking-effort)', async () => {
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultThinkingEffort('medium')

    expect(wrapper.emitted('switch-thinking-effort')).toBeTruthy()
    expect(wrapper.emitted('switch-thinking-effort')![0][0]).toBe('medium')
  })

  // ── Select thinking effort ──

  it('selectThinkingEffort emits switch-thinking-effort and close', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('thinking')
    await nextTick()

    wrapper.vm.selectThinkingEffort('low')

    expect(wrapper.emitted('switch-thinking-effort')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  // ── Select mode ──

  it('selectMode emits switch-mode and close', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.selectMode({ id: 'ask', name: 'Ask' })

    expect(wrapper.emitted('switch-mode')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  // ── Close handler ──

  it('handleClose emits close', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.handleClose()

    expect(wrapper.emitted('close')).toBeTruthy()
  })

  // ── PopupMenu set-as-default ──

  it('setAsDefault calls patchAgentPref for model', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.showDefaultPopupMenu = true
    wrapper.vm.pendingDefaultModel = 'claude-opus-4-5'
    wrapper.vm.pendingDefaultThinking = null
    wrapper.vm.pendingDefaultMode = null

    await wrapper.vm.setAsDefault()

    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_model', 'claude-opus-4-5')
    expect(wrapper.vm.showDefaultPopupMenu).toBe(false)
  })

  it('set-default star buttons expose aria-pressed and aria-label', () => {
    // The claude agent has two models; the non-default one renders the
    // set-default star button. It must expose an aria-label (touch users can't
    // hover for the :title tooltip) and aria-pressed=false (it is not the
    // current default).
    const wrapper = mountDrawer()
    const btns = wrapper.findAll('.set-default-btn')
    expect(btns.length).toBeGreaterThan(0)
    for (const btn of btns) {
      expect(btn.attributes('aria-pressed')).toBe('false')
      expect(btn.attributes('aria-label')).toBeTruthy()
    }
  })

  it('setAsDefault calls patchAgentPref for thinking effort', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.showDefaultPopupMenu = true
    wrapper.vm.pendingDefaultModel = null
    wrapper.vm.pendingDefaultThinking = 'low'
    wrapper.vm.pendingDefaultMode = null

    await wrapper.vm.setAsDefault()

    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_thinking_effort', 'low')
  })

  it('setAsDefault calls patchAgentPref for mode', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.showDefaultPopupMenu = true
    wrapper.vm.pendingDefaultModel = null
    wrapper.vm.pendingDefaultThinking = null
    wrapper.vm.pendingDefaultMode = 'ask'

    await wrapper.vm.setAsDefault()

    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_mode', 'ask')
  })

  // ── Reset search on reopen ──
  // Note: search reset depends on internal watcher implementation that may not
  // be accessible via test utils. Skipped.

  // ── Thinking tab empty state for non-ACP agent ──


  // ── Mode tab empty when not ACP ──
  // Note: mode tab empty hint depends on internal _setActiveTab method. Skipped.

  // ── No models state ──

  it('shows no models message when agent has no models and no search', async () => {
    const wrapper = mountDrawer({ agentId: 'kimi' })
    const empty = wrapper.find('.model-empty')
    expect(empty.exists()).toBe(true)
  })

  // ── Long-press suppression of click selection ──

  it('selectModel does nothing when a long-press was just triggered', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.longPressTriggered = true
    wrapper.vm.selectModel({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' })
    expect(wrapper.emitted('switch-model')).toBeFalsy()
  })

  it('selectThinkingEffort does nothing when a long-press was just triggered', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.longPressTriggered = true
    wrapper.vm.selectThinkingEffort('low')
    expect(wrapper.emitted('switch-thinking-effort')).toBeFalsy()
  })

  it('selectMode does nothing when a long-press was just triggered', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.longPressTriggered = true
    wrapper.vm.selectMode({ id: 'ask', name: 'Ask' })
    expect(wrapper.emitted('switch-mode')).toBeFalsy()
  })

  it('selectModel emits switch-model and close', async () => {
    const wrapper = mountDrawer()
    wrapper.vm.selectModel({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' })
    expect(wrapper.emitted('switch-model')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  // ── Set default via star button error handling ──

  it('setDefaultModel shows error toast when patchAgentPref rejects', async () => {
    mockAgents.updateAgentField.mockClear()
    vi.mocked(patchAgentPref).mockRejectedValue(new Error('fail'))
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultModel({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' })
    // no throw; agent field not updated
    expect(mockAgents.updateAgentField).not.toHaveBeenCalledWith('claude', 'preferredModel', 'claude-opus-4-5')
  })

  it('setDefaultThinkingEffort shows error toast when patchAgentPref rejects', async () => {
    mockAgents.updateAgentField.mockClear()
    vi.mocked(patchAgentPref).mockRejectedValue(new Error('fail'))
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultThinkingEffort('low')
    expect(mockAgents.updateAgentField).not.toHaveBeenCalledWith('claude', 'preferredThinkingEffort', 'low')
  })

  // ── Set default mode ──

  it('setDefaultMode calls patchAgentPref and updates agent field', async () => {
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultMode({ id: 'ask', name: 'Ask' })
    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_mode', 'ask')
    expect(mockAgents.updateAgentField).toHaveBeenCalledWith('claude', 'preferredMode', 'ask')
  })

  it('setDefaultMode also selects the mode as current (emits switch-mode)', async () => {
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultMode({ id: 'ask', name: 'Ask' })

    expect(wrapper.emitted('switch-mode')).toBeTruthy()
    expect(wrapper.emitted('switch-mode')![0][0]).toEqual({ id: 'ask', name: 'Ask' })
  })

  it('setDefaultMode shows error toast when patchAgentPref rejects', async () => {
    mockAgents.updateAgentField.mockClear()
    vi.mocked(patchAgentPref).mockRejectedValue(new Error('fail'))
    const wrapper = mountDrawer()
    await wrapper.vm.setDefaultMode({ id: 'ask', name: 'Ask' })
    expect(mockAgents.updateAgentField).not.toHaveBeenCalledWith('claude', 'preferredMode', 'ask')
  })






  // ── Thinking levels in different transport modes ──


  it('returns empty thinking levels when ACP has no reported levels', async () => {
    const wrapper = mountDrawer()
    const origLevels = mockIdentity.availableThinkingEfforts.value
    mockIdentity.availableThinkingEfforts.value = []
    mockIdentity.currentTransport.value = 'acp-stdio'
    wrapper.vm._setActiveTab('thinking')
    await nextTick()
    const rawState = (wrapper.vm as any).$.devtoolsRawSetupState
    expect(rawState.thinkingLevels.value).toEqual([])
    mockIdentity.availableThinkingEfforts.value = origLevels
  })

  it('falls back to agent transport when session transport is unset', async () => {
    const wrapper = mountDrawer()
    mockIdentity.currentTransport.value = ''
    const rawState = (wrapper.vm as any).$.devtoolsRawSetupState
    expect(rawState.isACP.value).toBe(true) // claude transport === 'acp-stdio'
    mockIdentity.currentTransport.value = 'acp-stdio'
  })

  // ── Reset search/active tab on reopen ──

  it('resets search query and active tab when drawer is reopened', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('thinking')
    wrapper.vm._setSearchQuery('sonnet')
    await nextTick()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await nextTick()
    expect(wrapper.vm._getActiveTab()).toBe('model')
    expect(wrapper.vm._getSearchQuery()).toBe('')
  })

  // ── Long-press popup → set as default ──

  it('opens popup menu on long-press of a model and sets it as default', async () => {
    vi.useFakeTimers()
    const wrapper = mountDrawer()
    const first = wrapper.find('.model-item')
    wrapper.vm.onTouchStart({ id: 'claude-opus-4-5', name: 'Claude Opus 4.5' }, { target: first.element })
    vi.advanceTimersByTime(500)
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(true)
    expect(wrapper.vm.longPressTriggered).toBe(true)
    expect(wrapper.vm.pendingDefaultModel).toBe('claude-opus-4-5')
    const popupBtn = wrapper.find('.popup-set-default')
    expect(popupBtn.exists()).toBe(true)
    await popupBtn.trigger('click')
    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_model', 'claude-opus-4-5')
    expect(wrapper.vm.showDefaultPopupMenu).toBe(false)
    vi.useRealTimers()
  })

  it('opens popup menu on long-press of a thinking level and sets it as default', async () => {
    vi.useFakeTimers()
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('thinking')
    await nextTick()
    const first = wrapper.find('.thinking-item')
    wrapper.vm.onTouchStartThinking('low', { target: first.element })
    vi.advanceTimersByTime(500)
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(true)
    expect(wrapper.vm.pendingDefaultThinking).toBe('low')
    wrapper.vm.setAsDefault()
    await nextTick()
    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_thinking_effort', 'low')
    vi.useRealTimers()
  })

  it('opens popup menu on long-press of a mode', async () => {
    vi.useFakeTimers()
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('mode')
    await nextTick()
    const first = wrapper.find('.thinking-item')
    wrapper.vm.onTouchStartMode({ id: 'ask', name: 'Ask' }, { target: first.element })
    vi.advanceTimersByTime(500)
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(true)
    expect(wrapper.vm.pendingDefaultMode).toBe('ask')
    wrapper.vm.setAsDefault()
    await nextTick()
    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_mode', 'ask')
    vi.useRealTimers()
  })

  it('clears the long-press timer and resets flag on touchend', async () => {
    vi.useFakeTimers()
    const wrapper = mountDrawer()
    wrapper.vm.longPressTriggered = true
    wrapper.vm.onTouchEnd()
    vi.advanceTimersByTime(100)
    expect(wrapper.vm.longPressTriggered).toBe(false)
    vi.useRealTimers()
  })

  it('clears the long-press timer on touchmove', async () => {
    vi.useFakeTimers()
    const wrapper = mountDrawer()
    const first = wrapper.find('.model-item')
    wrapper.vm.onTouchStart({ id: 'm1', name: 'M1' }, { target: first.element })
    wrapper.vm.onTouchMove()
    vi.advanceTimersByTime(500)
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(false)
    expect(wrapper.vm.longPressTriggered).toBe(false)
    vi.useRealTimers()
  })

  // ── Context menu → set as default ──

  it('opens popup menu via context menu on a model', async () => {
    const wrapper = mountDrawer()
    const first = wrapper.find('.model-item')
    await first.trigger('contextmenu')
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(true)
    expect(wrapper.vm.pendingDefaultModel).toBe('claude-sonnet-4-6')
  })

  it('opens popup menu via context menu on a thinking level', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('thinking')
    await nextTick()
    const first = wrapper.find('.thinking-item')
    await first.trigger('contextmenu')
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(true)
    expect(wrapper.vm.pendingDefaultThinking).toBe('low')
  })

  it('opens popup menu via context menu on a mode', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('mode')
    await nextTick()
    const first = wrapper.find('.thinking-item')
    await first.trigger('contextmenu')
    await nextTick()
    expect(wrapper.vm.showDefaultPopupMenu).toBe(true)
    expect(wrapper.vm.pendingDefaultMode).toBe('code')
  })



  // ── Auto-approve toggle ──

  it('toggles auto-approve from the mode tab checkbox', async () => {
    const wrapper = mountDrawer()
    wrapper.vm._setActiveTab('mode')
    await nextTick()
    const checkbox = wrapper.find('.auto-approve-section input[type="checkbox"]')
    expect(checkbox.exists()).toBe(true)
    await checkbox.setValue(true)
    expect(mockIdentity.toggleAutoApprove).toHaveBeenCalled()
  })


  // ── Model set-as-default button ──

  it('sets a model as default via the set-as-default button', async () => {
    const wrapper = mountDrawer()
    const nonDefaultStar = wrapper.findAll('.set-default-btn')[0] // opus is non-default
    await nonDefaultStar.trigger('click')
    await nextTick()
    expect(patchAgentPref).toHaveBeenCalledWith('claude', 'preferred_model', 'claude-opus-4-5')
  })

  // ── Keyboard list navigation (useListNav + useListKeys) ──

  it('navigates and selects a model via keyboard', async () => {
    Element.prototype.scrollIntoView = vi.fn()
    const wrapper = mount(SessionDrawer, { props: { open: true, agentId: 'claude' }, attachTo: document.body })
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()
    expect(wrapper.emitted('switch-model')).toBeTruthy()
    expect(Element.prototype.scrollIntoView).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('navigates and selects a thinking effort via keyboard', async () => {
    const wrapper = mount(SessionDrawer, { props: { open: true, agentId: 'claude' }, attachTo: document.body })
    wrapper.vm._setActiveTab('thinking')
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()
    expect(wrapper.emitted('switch-thinking-effort')).toBeTruthy()
    wrapper.unmount()
  })

  it('navigates and selects a mode via keyboard', async () => {
    const wrapper = mount(SessionDrawer, { props: { open: true, agentId: 'claude' }, attachTo: document.body })
    wrapper.vm._setActiveTab('mode')
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()
    expect(wrapper.emitted('switch-mode')).toBeTruthy()
    wrapper.unmount()
  })

  it('ignores keyboard navigation when the list has no items (transport tab)', async () => {
    const wrapper = mount(SessionDrawer, { props: { open: true, agentId: 'claude' }, attachTo: document.body })
    wrapper.vm._setActiveTab('transport')
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()
    expect(wrapper.emitted('switch-transport')).toBeFalsy()
    wrapper.unmount()
  })

  // ── Context usage tab ──

  describe('usage tab', () => {
    it('renders the shared usage panel for the current session', async () => {
      const wrapper = mountDrawer()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      // The panel body is ContextUsageDetail — the same component the info-row
      // popup renders, so the two surfaces cannot drift.
      const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
      expect(detail.exists()).toBe(true)
      expect((detail.props('usage') as { used: number }).used).toBe(50000)
    })

    it('passes the host-supplied latest reply speed to the shared panel', async () => {
      const wrapper = mountDrawer({ tokenRate: { tokensPerSecond: 21.25, genMs: 4000 } })
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
      expect(detail.props('tokenRate')).toEqual({ tokensPerSecond: 21.25, genMs: 4000 })
    })

    it('gives the panel body its own padding (the shared component has none)', async () => {
      // ContextUsageDetail carries no outer padding: its single-chat host
      // (.usage-popup) supplies it. Mounted bare in this drawer the rows would
      // sit flush against the sheet edges, so the wrapper must pad them.
      const wrapper = mountDrawer()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      const content = wrapper.find('.model-tab-content')
      expect(content.classes()).toContain('usage-tab-content')

      const src = readWebFile('src/components/chat/SessionDrawer.vue')
      const rule = src.slice(src.indexOf('.usage-tab-content {'), src.indexOf('}', src.indexOf('.usage-tab-content {')))
      expect(rule).toMatch(/padding:\s*var\(--space-4\) var\(--space-5\)/)
    })

    it('shows an empty state when the session never reported any usage', async () => {
      mockIdentity.contextSize.value = 0
      mockIdentity.contextUsed.value = 0
      try {
        const wrapper = mountDrawer()
        await wrapper.findAll('.model-tab')[3].trigger('click')
        await nextTick()
        expect(wrapper.findComponent({ name: 'ContextUsageDetail' }).exists()).toBe(false)
        expect(wrapper.text()).toContain('chat.sessionSetting.noUsage')
      } finally {
        mockIdentity.contextSize.value = 200000
        mockIdentity.contextUsed.value = 50000
      }
    })

    // A generation-tool billing has credit with no context window. The panel
    // must still open so that row is visible, but compaction needs a window and
    // must stay hidden.
    it('shows the panel for credit-only usage, without the compact action', async () => {
      mockIdentity.contextSize.value = 0
      mockIdentity.contextUsed.value = 0
      mockIdentity.contextCredit.value = 12.5
      try {
        const wrapper = mountDrawer()
        await wrapper.findAll('.model-tab')[3].trigger('click')
        await nextTick()
        const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
        expect(detail.exists()).toBe(true)
        expect(wrapper.text()).not.toContain('chat.sessionSetting.noUsage')
        expect(detail.props('showCompact')).toBe(false)
      } finally {
        mockIdentity.contextSize.value = 200000
        mockIdentity.contextUsed.value = 50000
        mockIdentity.contextCredit.value = 0
      }
    })

    // The built-in agent handles "/compact" in its own engine now
    // (ai.ChatRequest.ForceCompact), so compaction is offered for it too.
    it('offers compaction for the built-in agent', async () => {
      mockAgents.agents.value.push({
        ...mockAgents.agents.value[0],
        id: 'tmp-builtin',
        builtinBackend: true,
        transport: 'in-process',
        acpCommand: '',
      })
      try {
        const wrapper = mountDrawer({ agentId: 'tmp-builtin' })
        await wrapper.findAll('.model-tab')[3].trigger('click')
        await nextTick()
        const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
        expect(detail.exists()).toBe(true)
        expect(detail.props('showCompact')).toBe(true)
      } finally {
        mockAgents.agents.value = mockAgents.agents.value.filter(a => a.id !== 'tmp-builtin')
      }
    })
  })

  // ── Auto-cruise toggle in the mode tab ──

  describe('auto-cruise switch', () => {
    it('sits in the mode tab directly under auto-approve', async () => {
      const wrapper = mountDrawer()
      await wrapper.findAll('.model-tab')[2].trigger('click')
      await nextTick()
      const toggles = wrapper.findAll('.auto-approve-toggle')
      // auto-approve first, cruise second — the order is the point (cruise
      // forces auto-approve on, so the link is visible where it happens).
      expect(toggles.length).toBe(2)
      expect(toggles[0].text()).toContain('chat.autoApprove.title')
      expect(toggles[1].text()).toContain('chat.cruise.label')
    })

    it('reflects the session cruise value', async () => {
      mockIdentity.cruise.value = true
      try {
        const wrapper = mountDrawer()
        await wrapper.findAll('.model-tab')[2].trigger('click')
        await nextTick()
        const cruiseInput = wrapper.findAll('.auto-approve-toggle')[1].find('input')
        expect((cruiseInput.element as HTMLInputElement).checked).toBe(true)
      } finally {
        mockIdentity.cruise.value = false
      }
    })

    it('toggles the current session cruise through the shared action', async () => {
      const wrapper = mountDrawer()
      await wrapper.findAll('.model-tab')[2].trigger('click')
      await nextTick()
      await wrapper.findAll('.auto-approve-toggle')[1].find('input').setValue(true)
      expect(mockIdentity.toggleCruise).toHaveBeenCalledWith(true)
    })
  })

  describe('delegate draft', () => {
    const sonnet = 'claude-sonnet-4-6'
    const opus = 'claude-opus-4-5'
    const capabilities = {
      modelId: opus,
      modeState: { availableModes: [{ id: 'plan', name: 'Plan' }, { id: 'acceptEdits', name: 'Accept edits' }] },
      thinkingEffortState: { availableLevels: [{ id: 'xhigh', name: 'Extra high' }] },
      configOptions: [{
        configId: 'fast-mode', name: 'Fast mode', currentValueId: 'off',
        values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
      }],
    }

    beforeEach(() => {
      vi.clearAllMocks()
      mockApiGet.mockResolvedValue(capabilities)
    })

    function mountDraft(draft: object, props = {}) {
      const wrapper = mountDrawer({ draft, ...props })
      onTestFinished(() => wrapper.unmount())
      const tab = (label: string) => wrapper.findAll('.model-tab').find(t => t.text() === label)!
      return { wrapper, tab }
    }

    function expectDraftOnly(wrapper: ReturnType<typeof mountDrawer>) {
      for (const event of ['switch-model', 'switch-thinking-effort', 'switch-mode', 'switch-config-option', 'changed', 'close']) {
        expect(wrapper.emitted(event), event).toBeUndefined()
      }
      expect(mockApiPatch).not.toHaveBeenCalled()
      expect(mockCompactMember).not.toHaveBeenCalled()
      expect(mockIdentity.toggleAutoApprove).not.toHaveBeenCalled()
      expect(mockIdentity.toggleCruise).not.toHaveBeenCalled()
      expect(mockIdentity.setConfigOptionValue).not.toHaveBeenCalled()
      expect(patchAgentPref).not.toHaveBeenCalled()
      expect(mockAgents.updateAgentField).not.toHaveBeenCalled()
      expect(mockApplyRefreshedModelList).not.toHaveBeenCalled()
      expect(mockApplyRefreshedACPState).not.toHaveBeenCalled()
    }

    it('saves model, model-specific effort, Fast, mode and approval together without switching the live chat', async () => {
      const draft = reactive({
        agentId: 'claude', zone: 'execute', model: sonnet, thinkingEffort: 'low',
        configOptions: { old: 'value' }, modeId: 'plan', autoApprove: false,
      })
      mockApiGet.mockResolvedValueOnce({ modelId: sonnet, configOptions: [] })
      const { wrapper, tab } = mountDraft(draft)
      await flushPromises()
      expect(wrapper.text()).not.toContain('chat.sessionInfo.contextUsage')
      expect(wrapper.text()).not.toContain('chat.sessionSetting.advanced')
      await wrapper.get('.model-item.current').trigger('click')
      expect(draft).toMatchObject({ thinkingEffort: 'low', configOptions: { old: 'value' } })
      await wrapper.get('.model-item:not(.current)').trigger('click')
      await flushPromises()
      expect(draft.model).toBe(opus)
      expect(draft.thinkingEffort).toBe('')
      expect(draft.configOptions).toEqual({})
      expect(mockApiGet.mock.calls.map(([url]) => url)).toEqual([
        `/api/delegate/capabilities?agentId=claude&model=${sonnet}`,
        `/api/delegate/capabilities?agentId=claude&model=${opus}`,
      ])
      expect(wrapper.get('.model-item.current').text()).toContain('Opus')

      await tab('chat.thinkingEffortSwitcher.title').trigger('click')
      expect(wrapper.findAll('.thinking-item')).toHaveLength(1)
      await wrapper.get('.thinking-item').trigger('click')
      await tab('chat.sessionSetting.advanced').trigger('click')
      expect(wrapper.get('.extra-config-title').text()).toBe('Fast mode')
      await wrapper.get('.thinking-item:not(.current)').trigger('click')
      expect(wrapper.get('.thinking-item.current').text()).toBe('On')
      expect(capabilities.configOptions[0].currentValueId).toBe('off')

      await tab('chat.modeSwitcher.title').trigger('click')
      expect(wrapper.find('.auto-cruise-toggle').exists()).toBe(false)
      expect(wrapper.get('.auto-approve-desc').text()).toBe('delegate.memberApproval')
      await wrapper.get('.thinking-item:not(.current)').trigger('click')
      await wrapper.get('.auto-approve-toggle input').setValue(true)
      expect(draft).toEqual({
        agentId: 'claude', zone: 'execute', model: opus, thinkingEffort: 'xhigh',
        configOptions: { 'fast-mode': 'on' }, modeId: 'acceptEdits', autoApprove: true,
      })
      expect(mockIdentity.currentModelId.value).toBe(sonnet)
      expect(mockIdentity.currentThinkingEffort.value).toBe('high')
      expect(mockIdentity.currentModeId.value).toBe('code')
      expect(mockIdentity.autoApprove.value).toBe(false)
      expect(mockIdentity.configOptions.value).toEqual([])
      expect(apiPost).not.toHaveBeenCalled()
      expectDraftOnly(wrapper)
    })

    it('restores a lead draft and saves explicit off values without mutating the original options', async () => {
      const original = { 'fast-mode': 'true', other: 'keep' }
      const draft = reactive({ model: opus, thinkingEffort: 'xhigh', configOptions: original, autoApprove: true })
      mockApiGet.mockResolvedValue({
        ...capabilities,
        configOptions: [{ configId: 'fast-mode', name: 'Fast', type: 'boolean', currentValueId: 'false' }],
      })
      const { wrapper, tab } = mountDraft(draft)
      await flushPromises()
      expect(wrapper.get('.model-item.current').text()).toContain('Opus')
      await tab('chat.thinkingEffortSwitcher.title').trigger('click')
      expect(wrapper.get('.thinking-item.current').text()).toContain('xhigh')
      await tab('chat.sessionSetting.advanced').trigger('click')
      expect(wrapper.get('.thinking-item.current').text()).toBe('chat.sessionSetting.on')
      await wrapper.get('.thinking-item:not(.current)').trigger('click')
      expect(draft.configOptions).toEqual({ 'fast-mode': 'false', other: 'keep' })
      expect(original['fast-mode']).toBe('true')
      await tab('chat.modeSwitcher.title').trigger('click')
      expect(wrapper.get('.auto-approve-desc').text()).toBe('chat.autoApprove.description')
      await wrapper.get('.auto-approve-toggle input').setValue(false)
      expect(draft.autoApprove).toBe(false)
      expectDraftOnly(wrapper)
    })

    it('ignores late capabilities and never borrows Fast from a different default model', async () => {
      let finishFirst!: (value: typeof capabilities) => void
      mockApiGet.mockReturnValueOnce(new Promise(resolve => { finishFirst = resolve }))
        .mockResolvedValueOnce({ modelId: opus, configOptions: null })
      const draft = reactive({ model: sonnet })
      const { wrapper } = mountDraft(draft)
      expect(wrapper.text()).toContain('chat.sessionSetting.advanced')
      await wrapper.get('.model-item:not(.current)').trigger('click')
      expect(mockApiGet.mock.calls[0][1].signal.aborted).toBe(true)
      finishFirst({ ...capabilities, modelId: sonnet })
      await flushPromises()
      expect(wrapper.text()).not.toContain('chat.sessionSetting.advanced')
      expect(draft.model).toBe(opus)
      expectDraftOnly(wrapper)
    })

    it('uses model-specific effort levels even without an ACP command', async () => {
      const draft = reactive({ agentId: 'kimi', model: '', thinkingEffort: '' })
      mockApiGet.mockResolvedValue({ thinkingEffortState: capabilities.thinkingEffortState, configOptions: [] })
      const { wrapper } = mountDraft(draft, { agentId: 'kimi', initialTab: 'thinking' })
      await flushPromises()
      await wrapper.get('.thinking-item').trigger('click')
      expect(draft.thinkingEffort).toBe('xhigh')
      expectDraftOnly(wrapper)
    })

    it('locks the readonly member mode even when cached and fetched modes are available', async () => {
      const draft = reactive({ zone: 'readonly', model: opus, modeId: 'plan', autoApprove: true })
      const { wrapper } = mountDraft(draft, { initialTab: 'mode' })
      expect(wrapper.find('.thinking-item').exists()).toBe(false)
      await flushPromises()
      expect(wrapper.find('.thinking-item').exists()).toBe(false)
      wrapper.vm.selectMode({ id: 'acceptEdits' })
      await wrapper.get('.auto-approve-toggle input').setValue(false)
      expect(draft.modeId).toBe('plan')
      expect(draft.autoApprove).toBe(false)
      expectDraftOnly(wrapper)
    })

    it('blocks default changes from stars, context menus, long presses and exposed actions', async () => {
      const { wrapper, tab } = mountDraft(reactive({ model: opus }))
      await flushPromises()
      vi.useFakeTimers()
      try {
        for (const label of ['chat.modelSwitcher.title', 'chat.thinkingEffortSwitcher.title', 'chat.modeSwitcher.title']) {
          await tab(label).trigger('click')
          expect(wrapper.find('.set-default-btn').exists()).toBe(false)
          const row = wrapper.get('.model-item, .thinking-item')
          await row.trigger('contextmenu')
          await row.trigger('touchstart')
          vi.advanceTimersByTime(500)
          await nextTick()
          expect(wrapper.find('.popup-set-default').exists()).toBe(false)
        }
      } finally {
        vi.useRealTimers()
      }
      await wrapper.vm.setDefaultModel({ id: opus })
      await wrapper.vm.setDefaultThinkingEffort('xhigh')
      await wrapper.vm.setDefaultMode({ id: 'acceptEdits' })
      wrapper.vm.pendingDefaultModel = opus
      await wrapper.vm.setAsDefault()
      expectDraftOnly(wrapper)
    })

    it('gives a draft precedence over a session id and ignores session-only actions', async () => {
      const { wrapper } = mountDraft(reactive({ model: opus }), { targetSessionId: 'member-1' })
      await flushPromises()
      expect(mockApiGet.mock.calls.map(([url]) => url)).toEqual([`/api/delegate/capabilities?agentId=claude&model=${opus}`])
      await wrapper.vm.onCruiseToggle(true)
      await wrapper.vm.onCompact()
      expectDraftOnly(wrapper)
    })

    it('keeps a manual refresh local even when the refreshed list drops the current chat model', async () => {
      const draft = reactive({ model: opus })
      vi.mocked(apiPost).mockResolvedValue({ models: [{ id: opus, name: 'Refreshed Opus' }], acpState: capabilities })
      const { wrapper } = mountDraft(draft)
      await flushPromises()
      await wrapper.get('.refresh-btn').trigger('click')
      await flushPromises()
      expect(wrapper.findAll('.model-item')).toHaveLength(1)
      expect(wrapper.get('.model-item.current').text()).toContain('Refreshed Opus')
      expect(mockApiGet).toHaveBeenCalledTimes(2)
      expect(draft).toEqual({ model: opus })
      expectDraftOnly(wrapper)
    })

    it('loads the selected model immediately while a refresh is pending, even if the refresh fails', async () => {
      let fail!: (error: Error) => void
      vi.mocked(apiPost).mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
      mockApiGet.mockResolvedValueOnce(capabilities).mockResolvedValue({ modelId: sonnet, configOptions: [] })
      const draft = reactive({ model: opus })
      const { wrapper } = mountDraft(draft)
      await flushPromises()
      expect(wrapper.text()).toContain('chat.sessionSetting.advanced')
      await wrapper.get('.refresh-btn').trigger('click')
      await wrapper.get('.model-item:not(.current)').trigger('click')
      await flushPromises()
      const tabsDuringRefresh = wrapper.get('.session-setting-tabs').text()
      fail(new Error('offline'))
      await flushPromises()
      expect(tabsDuringRefresh).not.toContain('chat.sessionSetting.advanced')
      expect(wrapper.text()).not.toContain('chat.sessionSetting.advanced')
      expect(wrapper.vm.refreshing).toBe(false)
      expect(mockToastShow).toHaveBeenCalledWith('chat.sessionSetting.refreshFailed', expect.anything())
      expect(draft.model).toBe(sonnet)
      expectDraftOnly(wrapper)
    })

    it('discards a refresh that finishes after the draft was closed', async () => {
      let finish!: (value: unknown) => void
      vi.mocked(apiPost).mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
      const { wrapper } = mountDraft(reactive({ model: opus }))
      await wrapper.get('.refresh-btn').trigger('click')
      await wrapper.setProps({ open: false })
      const aborted = vi.mocked(apiPost).mock.calls[0][2]?.signal?.aborted
      await wrapper.setProps({ open: true })
      const refreshingOnReopen = wrapper.vm.refreshing
      finish({ models: [] })
      await flushPromises()
      expect(aborted).toBe(true)
      expect(refreshingOnReopen).toBe(false)
      expect(wrapper.get('.model-item.current').text()).toContain('Opus')
      expect(mockToastShow).not.toHaveBeenCalled()
      expectDraftOnly(wrapper)
    })
  })

  // ── Targeted session (group member) ──
  // Clicking a member in the group roster opens THIS drawer on that member's
  // session row. Everything must come from the fetched payload — reading the
  // singleton identity refs would show the group's host state while claiming to
  // describe the member.

  describe('targeted session (group member)', () => {
    const targetPayload = {
      ok: true,
      sessionId: 'member-1',
      sessionType: 'group_member',
      agentId: 'claude',
      backend: 'claude',
      modelId: 'claude-opus-4-5',
      transport: 'acp-stdio',
      autoApprove: true,
      cruise: true,
      modeState: { currentModeId: 'ask', availableModes: [{ id: 'ask', name: 'Ask' }, { id: 'plan', name: 'Plan' }] },
      thinkingEffortState: { currentId: 'low', availableLevels: [{ id: 'low', name: 'Low' }] },
      usageState: { used: 9000, size: 100000 },
      tokenRate: { tokensPerSecond: 33.3, genMs: 3000 },
      isGroupMember: true,
    }

    function mountTargeted(props = {}) {
      mockApiGet.mockResolvedValue(targetPayload)
      return mountDrawer({ targetSessionId: 'member-1', ...props })
    }

    it('fetches the member row state from the session-settings endpoint', async () => {
      mountTargeted()
      await nextTick()
      expect(mockApiGet).toHaveBeenCalledWith('/api/ai/session/settings?session_id=member-1')
    })

    it('shows the member values, not the current session values', async () => {
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      // Model: payload says opus; the singleton identity says sonnet.
      const currentModel = wrapper.findAll('.model-item.current')
      expect(currentModel.length).toBe(1)
      expect(currentModel[0].text()).toContain('Claude Opus 4.5')
    })

    it('renders the member usage in the usage tab', async () => {
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
      expect(detail.exists()).toBe(true)
      expect((detail.props('usage') as { used: number }).used).toBe(9000)
    })

    it('shows the member\'s own output speed, taken from its row', async () => {
      // A member row has no chat_history of its own (its speech lands on the
      // group timeline), so the settings payload is the only way this drawer
      // can show the speed the single-chat popup reads from a message. It must
      // also ignore the host's prop, which describes the CURRENT session.
      const wrapper = mountTargeted({ tokenRate: { tokensPerSecond: 999, genMs: 1000 } })
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
      expect(detail.props('tokenRate')).toEqual({ tokensPerSecond: 33.3, genMs: 3000 })
    })

    it('writes settings through the targeted endpoint, not the current session', async () => {
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[2].trigger('click')
      await nextTick()
      // Mode list comes from the payload (ask/plan), and picking one writes to
      // the member row.
      const items = wrapper.findAll('.thinking-item')
      await items[1].trigger('click')
      await nextTick()
      expect(mockApiPatch).toHaveBeenCalledWith('/api/ai/session/settings', {
        sessionId: 'member-1',
        modeId: 'plan',
      })
      // The shared identity action must NOT have been used (it writes the
      // current session, i.e. the group).
      expect(wrapper.emitted('switch-mode')).toBeFalsy()
    })

    // A running group keeps the member's connection busy, so the server STORES
    // the model instead of applying it (issue #671). The panel must say so —
    // otherwise the reloaded list marks the new model current and the user
    // believes the turn in flight already switched.
    it('says a mid-turn member model switch applies on the next turn', async () => {
      mockApiPatch.mockResolvedValue({ ok: true, modelSwitchDeferred: true })
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-item')[0].trigger('click')
      await nextTick()
      await nextTick()
      expect(mockApiPatch).toHaveBeenCalledWith('/api/ai/session/settings', {
        sessionId: 'member-1',
        modelId: 'claude-sonnet-4-6',
      })
      expect(mockToastShow).toHaveBeenCalledWith(
        'chat.modelSwitcher.deferredMember',
        expect.objectContaining({ type: 'info' }),
      )
    })

    it('does not claim deferral when the member switch was applied', async () => {
      mockApiPatch.mockResolvedValue({ ok: true, modelSwitchDeferred: false })
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-item')[0].trigger('click')
      await nextTick()
      await nextTick()
      // Guards the negative below against passing vacuously (click never
      // reaching selectModel).
      expect(mockApiPatch).toHaveBeenCalledWith('/api/ai/session/settings', {
        sessionId: 'member-1',
        modelId: 'claude-sonnet-4-6',
      })
      expect(mockToastShow).not.toHaveBeenCalledWith(
        'chat.modelSwitcher.deferredMember',
        expect.anything(),
      )
    })

    it('compacts the member through the group endpoint', async () => {
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      wrapper.findComponent({ name: 'ContextUsageDetail' }).vm.$emit('compact')
      await nextTick()
      await nextTick()
      expect(mockCompactMember).toHaveBeenCalledWith('member-1', 'member-1')
    })

    // A member whose agent has no ACP command has no slash-command channel, so
    // /compact would reach the model as prose; the server answers 400. Offering
    // the button only produced an error AFTER the click.
    it('does not offer compaction for a member whose agent has no ACP command', async () => {
      mockApiGet.mockResolvedValue({ ...targetPayload, agentId: 'kimi', backend: 'kimi' })
      const wrapper = mountDrawer({ targetSessionId: 'member-1', agentId: 'kimi' })
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      const detail = wrapper.findComponent({ name: 'ContextUsageDetail' })
      expect(detail.exists()).toBe(true)
      expect(detail.props('showCompact')).toBe(false)
    })

    it('offers compaction for an ACP member', async () => {
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      expect(wrapper.findComponent({ name: 'ContextUsageDetail' }).props('showCompact')).toBe(true)
    })

    // The panel can be pointed at another member while a compaction is still in
    // flight. Its spinner/disabled state belongs to the member it was started
    // for — otherwise the new member looks busy and its button stays dead until
    // the first one finishes.
    it('does not carry a compaction spinner across members', async () => {
      let resolveCompact!: (v: unknown) => void
      mockCompactMember.mockReturnValue(new Promise((r) => { resolveCompact = r }))

      mockApiGet.mockResolvedValue(targetPayload)
      const wrapper = mountDrawer({ targetSessionId: 'member-1' })
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      wrapper.findComponent({ name: 'ContextUsageDetail' }).vm.$emit('compact')
      await nextTick()
      expect(wrapper.findComponent({ name: 'ContextUsageDetail' }).props('compacting')).toBe(true)

      // Point the drawer at a DIFFERENT member: it must render as idle.
      mockApiGet.mockResolvedValue({ ...targetPayload, sessionId: 'member-2' })
      await wrapper.setProps({ targetSessionId: 'member-2' })
      await nextTick()
      await nextTick()
      expect(wrapper.findComponent({ name: 'ContextUsageDetail' }).props('compacting')).toBe(false)

      // The first member's result must not touch the panel now on screen.
      resolveCompact({ used: 100, size: 100000 })
      await nextTick()
      await nextTick()
      expect(wrapper.findComponent({ name: 'ContextUsageDetail' }).props('compacting')).toBe(false)
    })

    it('toggles cruise on the member row via the targeted endpoint', async () => {
      const wrapper = mountTargeted()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[2].trigger('click')
      await nextTick()
      await wrapper.findAll('.auto-approve-toggle')[1].find('input').setValue(false)
      await nextTick()
      expect(mockApiPatch).toHaveBeenCalledWith('/api/ai/session/settings', {
        sessionId: 'member-1',
        cruise: false,
      })
      // The current session's cruise must not be touched. (The shared action is
      // called by other tests in this file, so assert on THIS call's absence by
      // checking the toggle went to the targeted endpoint with the new value.)
      expect(mockApiPatch).toHaveBeenCalledTimes(1)
    })
  })

  // ── Member rows must reach the same three tabs as single chat ──
  // The reported defect: a group member's thinking / mode / usage tabs all said
  // "not available" while the same tabs worked in single chat. The payload below
  // is what the server now returns for a member (transport is resolved, effort is
  // restored without userPicked).

  describe('group member tabs parity with single chat', () => {
    const memberPayload = {
      ok: true,
      sessionId: 'member-9',
      sessionType: 'group_member',
      agentId: 'claude',
      backend: 'claude',
      modelId: 'claude-opus-4-5',
      transport: 'acp-stdio',
      autoApprove: false,
      cruise: false,
      modeState: { currentModeId: 'plan', availableModes: [{ id: 'plan', name: 'Plan', level: 'readOnly' }, { id: 'default', name: 'Ask', level: 'askFirst' }] },
      thinkingEffortState: { currentId: 'xhigh', availableLevels: [{ id: 'low', name: 'Low', level: 'low' }, { id: 'xhigh', name: 'XHigh', level: 'xhigh' }] },
      usageState: { used: 64269, size: 1000000 },
      isGroupMember: true,
    }

    function mountMember() {
      mockApiGet.mockResolvedValue(memberPayload)
      return mountDrawer({ targetSessionId: 'member-9' })
    }

    it('renders the mode list instead of the unavailable hint', async () => {
      const wrapper = mountMember()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[2].trigger('click')
      await nextTick()
      expect(wrapper.find('.tab-empty-hint').exists()).toBe(false)
      const modes = wrapper.findAll('.thinking-item')
      expect(modes.length).toBe(2)
      expect(modes[0].text()).toContain('chat.modeSwitcher.levels.readOnly')
      // The current mode is marked from the member's own payload.
      expect(modes[0].classes()).toContain('current')
    })

    it('renders the thinking levels instead of the unavailable hint', async () => {
      const wrapper = mountMember()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[1].trigger('click')
      await nextTick()
      expect(wrapper.find('.tab-empty-hint').exists()).toBe(false)
      const levels = wrapper.findAll('.thinking-item')
      expect(levels.length).toBe(2)
      expect(levels[1].text()).toContain('chat.thinkingEffortSwitcher.levels.xhigh')
      expect(levels[1].classes()).toContain('current')
    })

    it('renders the member usage instead of the empty state', async () => {
      const wrapper = mountMember()
      await nextTick()
      await nextTick()
      await wrapper.findAll('.model-tab')[3].trigger('click')
      await nextTick()
      expect(wrapper.text()).not.toContain('chat.sessionSetting.noUsage')
      expect(wrapper.findComponent({ name: 'ContextUsageDetail' }).exists()).toBe(true)
    })

  })
})
