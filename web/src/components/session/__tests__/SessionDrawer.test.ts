import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick } from 'vue'
import SessionDrawer from '@/components/session/SessionDrawer.vue'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

// ── Mocks ────────────────────────────────────────────────────
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key, locale: { value: 'en' } }),
  createI18n: () => ({ global: { t: (key: string) => key, locale: { value: 'en' } } }),
}))

vi.mock('@/composables/useLocale', () => ({
  useLocale: () => ({
    currentLocale: { value: 'en' },
    setLocale: vi.fn(),
    toggleLocale: vi.fn(),
    localeLabel: { value: 'EN' },
  }),
  gt: (key: string) => key,
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

vi.mock('@/stores/app', () => ({
  store: {
    state: { sessionCount: 0, sessionMaxCount: 10, currentFile: null },
  },
}))

const {
  mockLoadAgents,
  mockAgentsHolder,
  wideScreen,
  BottomSheetStub,
  AgentSelectorDrawerStub,
  SessionListStub,
  SessionListHeaderStub,
} = vi.hoisted(() => ({
  mockLoadAgents: vi.fn().mockResolvedValue(undefined),
  mockAgentsHolder: { list: [] as any[] },
  wideScreen: { isWideScreen: null as any, leftTab: null as any },
  BottomSheetStub: {
    name: 'BottomSheet',
    template: '<div class="bottom-sheet-stub"><slot name="header" /><slot /></div>',
    methods: { close: vi.fn() },
  },
  AgentSelectorDrawerStub: {
    name: 'AgentSelectorDrawer',
    props: ['title', 'multiple', 'groupMode', 'workflowMode', 'delegateMode', 'hostId', 'confirmLabel', 'showModeSwitch'],
    emits: ['switch-mode', 'select', 'update:hostId', 'update:open', 'pick-workflow', 'create-workflow', 'pick-delegate'],
    template: '<div class="agent-selector-drawer-stub" :data-title="title" :data-multiple="String(multiple)" :data-group-mode="String(groupMode)" :data-workflow-mode="String(workflowMode)" :data-host-id="hostId" :data-show-mode-switch="String(showModeSwitch)" />',
    methods: { preload: vi.fn(), open: vi.fn(), close: vi.fn() },
  },
  SessionListStub: {
    name: 'SessionList',
    template: '<div class="session-list-stub" />',
    methods: { loadSessions: vi.fn(), addSessionLocally: vi.fn() },
  },
  SessionListHeaderStub: {
    name: 'SessionListHeader',
    template: '<div class="header-stub"><slot name="actions" /><slot name="actions-end" /></div>',
  },
}))

vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    agents: { value: mockAgentsHolder.list },
    loadAgents: mockLoadAgents,
  }),
}))

vi.mock('@/composables/useWideScreenLayout', async () => {
  const { ref } = await import('vue')
  wideScreen.isWideScreen = ref(true)
  wideScreen.leftTab = ref('browse')
  return {
    useWideScreenLayout: () => ({ isWideScreen: wideScreen.isWideScreen }),
    getWideScreenState: () => ({ isWideScreen: wideScreen.isWideScreen, leftTab: wideScreen.leftTab }),
  }
})

vi.mock('@/utils/format', () => ({
  formatRelativeTime: (d: string) => d || 'now',
}))

// 工作流模式在抽屉里直接起运行并切会话，这两个依赖都换成桩，避免测试真发请求。
const { mockStartWorkflowRun, mockSwitchSession, mockOpenChatPanel, mockToastShow } = vi.hoisted(() => ({
  mockStartWorkflowRun: vi.fn(),
  mockSwitchSession: vi.fn(),
  mockOpenChatPanel: vi.fn(),
  mockToastShow: vi.fn(),
}))
vi.mock('@/components/workflow/api', () => ({ startRun: mockStartWorkflowRun }))
const { mockCreateDelegateSession } = vi.hoisted(() => ({ mockCreateDelegateSession: vi.fn() }))
vi.mock('@/components/delegate/api', () => ({ createDelegateSession: mockCreateDelegateSession }))
vi.mock('@/composables/useSessionIdentity', () => ({
  useSessionIdentity: () => ({ switchSession: mockSwitchSession, openChatPanel: mockOpenChatPanel }),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))

// Stub child components
vi.mock('@/components/common/BottomSheet.vue', () => ({ default: BottomSheetStub }))

vi.mock('@/components/common/AgentSelectorDrawer.vue', () => ({ default: AgentSelectorDrawerStub }))

vi.mock('@/components/session/SessionList.vue', () => ({ default: SessionListStub }))

vi.mock('@/components/session/SessionListHeader.vue', () => ({ default: SessionListHeaderStub }))

function mountDrawer(props = {}) {
  return mount(SessionDrawer, {
    props: {
      open: true,
      currentSessionId: 's1',
      runningSessionIds: new Set(),
      ...props,
    },
  })
}

describe('SessionDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockAgentsHolder.list = [
      { id: 'agent-1', name: 'Agent One', backend: 'cli' },
      { id: 'agent-2', name: 'Agent Two', backend: 'acp' },
    ]
    wideScreen.isWideScreen.value = true
  })

  describe('rendering shell', () => {
    it('renders SessionList and SessionListHeader stubs', () => {
      const wrapper = mountDrawer()
      expect(wrapper.find('.session-list-stub').exists()).toBe(true)
      expect(wrapper.find('.header-stub').exists()).toBe(true)
    })

    // Regression guard: this component renders three teleporting overlays
    // (BottomSheet, AgentSelectorDrawer). Left as several
    // top-level nodes it is a FRAGMENT, and a fragment root cannot inherit
    // fallthrough attributes — a host binding v-show (a `style` fallthrough)
    // gets "Extraneous non-props attributes (style)" and silently keeps the
    // overlay visible. SessionSidebar shipped exactly that bug when a sibling
    // drawer was added next to its root div.
    it('has a single root element so hosts can apply v-show/class fallthrough', () => {
      const src = readFileSync(
        join(__dirname, '..', 'SessionDrawer.vue'),
        'utf8',
      )
      // The template body, between the outermost <template> tags.
      const body = src.slice(src.indexOf('<template>') + 10, src.indexOf('</template>'))
      // Count top-level element starts: lines with exactly two leading spaces
      // followed by a tag. Comments and blanks are ignored.
      const roots = body
        .split('\n')
        .filter((l) => /^ {2}<[A-Za-z]/.test(l))
      expect(roots).toHaveLength(1)
      expect(roots[0]).toContain('div')
    })
  })

  describe('pin button', () => {
    it('renders a pin button and emits pin on click', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      const pin = wrapper.find('.header-action-btn[data-action="pin"]')
      expect(pin.exists()).toBe(true)
      await pin.trigger('click')
      expect(wrapper.emitted('pin')).toBeTruthy()
    })

    it('does not render the pin button on narrow screen (pinning disabled on non-wide)', async () => {
      wideScreen.isWideScreen.value = false
      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.find('.header-action-btn[data-action="pin"]').exists()).toBe(false)
    })
  })

  describe('header action forwarding', () => {
    it('forwards open-search to open-session-search', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListHeaderStub).vm.$emit('open-search')
      expect(wrapper.emitted('open-session-search')).toBeTruthy()
    })

    it('opens the agent selector for create when multiple agents exist', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListHeaderStub).vm.$emit('create')
      await nextTick()
      expect(wrapper.vm.agentSelectorDrawer.isOpen.value).toBe(true)
    })

    it('opens the agent selector even for a single agent', async () => {
      mockAgentsHolder.list = [{ id: 'agent-1', name: 'Agent One', backend: 'cli' }]
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListHeaderStub).vm.$emit('create')
      await nextTick()
      // Direct create would be a one-tap mis-tap risk on mobile; the selector
      // must open even with one agent. 即使只有一个专家也必须弹选择器，
      // 避免一键误触直接建空会话。
      expect(wrapper.emitted('create')).toBeUndefined()
      expect(wrapper.vm.agentSelectorDrawer.isOpen.value).toBe(true)
    })

    it('opens the selector in multi-select group mode after the switch flips to group', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      const selector = wrapper.find('.agent-selector-drawer-stub')
      // The i18n mock returns the key verbatim.
      // Ordinary new-session flow: single-select, no host button.
      expect(selector.attributes('data-title')).toBe('session.selectAgent')
      expect(selector.attributes('data-multiple')).toBe('false')
      expect(selector.attributes('data-group-mode')).toBe('false')
      // The create page opts into the single/group segmented switch.
      expect(selector.attributes('data-show-mode-switch')).toBe('true')
      // Flipping the switch inside the picker reuses the same drawer but must
      // ask for members AND the host (multi-select + inline host button).
      wrapper.findComponent(AgentSelectorDrawerStub).vm.$emit('switch-mode', 'group')
      await nextTick()
      expect(selector.attributes('data-title')).toBe('group.selectMembers')
      expect(selector.attributes('data-multiple')).toBe('true')
      expect(selector.attributes('data-group-mode')).toBe('true')
    })

    it('switches to workflow mode and starts a run for a picked flow', async () => {
      mockStartWorkflowRun.mockResolvedValue({ runId: 'run_1', sessionId: 's_run' })
      const wrapper = mountDrawer()
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)

      selector.vm.$emit('switch-mode', 'workflow')
      await nextTick()
      const el = wrapper.find('.agent-selector-drawer-stub')
      expect(el.attributes('data-title')).toBe('workflow.list.pickTitle')
      expect(el.attributes('data-workflow-mode')).toBe('true')
      // 工作流模式不是多选：没有成员缓冲，也没有 host。
      expect(el.attributes('data-multiple')).toBe('false')
      expect(el.attributes('data-host-id')).toBe('')

      selector.vm.$emit('pick-workflow', 'wf_1')
      await flushPromises()
      expect(mockStartWorkflowRun).toHaveBeenCalledWith('wf_1', '')
      expect(mockSwitchSession).toHaveBeenCalledWith('s_run')
      expect(mockOpenChatPanel).toHaveBeenCalled()
      // 选完要回到单聊，否则下次打开又被当成工作流模式。
      expect(wrapper.find('.agent-selector-drawer-stub').attributes('data-workflow-mode')).toBe('false')
    })

    it('keeps the picker open and reports why when the run cannot start', async () => {
      mockStartWorkflowRun.mockRejectedValue(new Error('节点「执行」还没有选择智能体'))
      const wrapper = mountDrawer()
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'workflow')
      await nextTick()

      selector.vm.$emit('pick-workflow', 'wf_1')
      await flushPromises()
      expect(mockToastShow).toHaveBeenCalledWith(
        '节点「执行」还没有选择智能体',
        expect.objectContaining({ type: 'error' }),
      )
      expect(mockSwitchSession).not.toHaveBeenCalled()
      // 抽屉留在原地，用户能换一条流程。
      expect(wrapper.find('.agent-selector-drawer-stub').attributes('data-workflow-mode')).toBe('true')
    })

    it('forwards "new flow" to the host and leaves workflow mode', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'workflow')
      await nextTick()

      selector.vm.$emit('create-workflow')
      await nextTick()
      expect(wrapper.emitted('create-workflow')).toHaveLength(1)
      expect(wrapper.find('.agent-selector-drawer-stub').attributes('data-workflow-mode')).toBe('false')
    })

    it('clears the host when the switch flips back to single', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'group')
      await nextTick()
      selector.vm.$emit('update:hostId', 'agent-1')
      await nextTick()
      expect(wrapper.find('.agent-selector-drawer-stub').attributes('data-host-id')).toBe('agent-1')

      selector.vm.$emit('switch-mode', 'single')
      await nextTick()
      const el = wrapper.find('.agent-selector-drawer-stub')
      expect(el.attributes('data-host-id')).toBe('')
      expect(el.attributes('data-group-mode')).toBe('false')
    })

    it('emits create-group with {hostId, memberIds} (host mode)', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(AgentSelectorDrawerStub).vm.$emit('switch-mode', 'group')
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)

      // Choose the host inline, then confirm.
      selector.vm.$emit('update:hostId', 'agent-1')
      await nextTick()
      selector.vm.$emit('select', ['agent-1', 'agent-2'])
      await nextTick()
      expect(wrapper.emitted('create-group')![0]).toEqual([{ hostId: 'agent-1', memberIds: ['agent-1', 'agent-2'] }])
    })

    it('emits create-group with no host for a free group (>= 2 members)', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(AgentSelectorDrawerStub).vm.$emit('switch-mode', 'group')
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)

      // No host chosen: a free group. Two members make it valid.
      selector.vm.$emit('select', ['agent-1', 'agent-2'])
      await nextTick()
      expect(wrapper.emitted('create-group')![0]).toEqual([{ hostId: '', memberIds: ['agent-1', 'agent-2'] }])
    })

    it('does not create a free group with a single member', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(AgentSelectorDrawerStub).vm.$emit('switch-mode', 'group')
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)

      selector.vm.$emit('select', ['agent-1'])
      await nextTick()
      expect(wrapper.emitted('create-group')).toBeUndefined()
    })

    it('creates a group from two instances of the SAME agent (single-agent install)', async () => {
      // A single installed agent must still be able to start a group: the
      // picker's "+" stepper repeats the id, and the member count — not the
      // number of distinct agents — is what makes a free group valid.
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(AgentSelectorDrawerStub).vm.$emit('switch-mode', 'group')
      await nextTick()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)

      selector.vm.$emit('select', ['agent-1', 'agent-1'])
      await nextTick()
      expect(wrapper.emitted('create-group')![0]).toEqual([{ hostId: '', memberIds: ['agent-1', 'agent-1'] }])
    })
  })

  describe('session list event forwarding', () => {
    it('forwards select and closes the bottom sheet', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListStub).vm.$emit('select', 's1', 'cli')
      await nextTick()
      expect(wrapper.emitted('select')).toBeTruthy()
      expect(wrapper.emitted('select')![0]).toEqual(['s1', 'cli', undefined])
      expect(BottomSheetStub.methods.close).toHaveBeenCalled()
    })

    it('forwards the owning project path for cross-project selections', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListStub).vm.$emit('select', 's1', 'cli', '/proj/other')
      await nextTick()
      expect(wrapper.emitted('select')![0]).toEqual(['s1', 'cli', '/proj/other'])
    })

    it('forwards archive with backend', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListStub).vm.$emit('archive', 's1', 'cli')
      expect(wrapper.emitted('archive')).toBeTruthy()
      expect(wrapper.emitted('archive')![0]).toEqual(['s1', 'cli'])
    })

    it('forwards destroy', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      wrapper.findComponent(SessionListStub).vm.$emit('destroy', 's1')
      expect(wrapper.emitted('destroy')).toBeTruthy()
      expect(wrapper.emitted('destroy')![0]).toEqual(['s1'])
    })
  })

  describe('agent selector / create', () => {
    it('creates a delegate session from the chosen group and forwards its identity', async () => {
      const created = { sessionId: 'lead-1', agentId: 'agent-1', backend: 'cli', title: 'Team', model: '' }
      mockCreateDelegateSession.mockResolvedValue(created)
      const wrapper = mountDrawer()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'delegate')
      await nextTick()
      expect(selector.props('delegateMode')).toBe(true)
      selector.vm.$emit('pick-delegate', 'group-1')
      await flushPromises()
      expect(mockCreateDelegateSession).toHaveBeenCalledWith('group-1')
      expect(wrapper.emitted('create-delegate')).toEqual([[created]])
      wrapper.unmount()
    })
    it('does not pull the user into a delegate session once the picker was closed', async () => {
      let finish: (v: unknown) => void = () => {}
      mockCreateDelegateSession.mockReturnValue(new Promise(resolve => { finish = resolve }))
      const wrapper = mountDrawer()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'delegate')
      await nextTick()
      selector.vm.$emit('pick-delegate', 'group-1')
      selector.vm.$emit('update:open', false)
      finish({ sessionId: 'lead-1' })
      await flushPromises()
      expect(wrapper.emitted('create-delegate')).toBeUndefined()
      wrapper.unmount()
    })
    it('says why a delegate session could not be created and keeps the picker open', async () => {
      mockCreateDelegateSession.mockRejectedValue(new Error('limit reached'))
      const wrapper = mountDrawer()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'delegate')
      await nextTick()
      selector.vm.$emit('pick-delegate', 'group-1')
      await flushPromises()
      expect(mockToastShow).toHaveBeenCalledWith('limit reached', expect.objectContaining({ type: 'error' }))
      expect(wrapper.emitted('create-delegate')).toBeUndefined()
      expect(selector.props('delegateMode')).toBe(true)
      wrapper.unmount()
    })
    it('does not follow a late delegate session after leaving and coming back', async () => {
      let finish: (v: unknown) => void = () => {}
      mockCreateDelegateSession.mockReturnValue(new Promise(resolve => { finish = resolve }))
      const wrapper = mountDrawer()
      const selector = wrapper.findComponent(AgentSelectorDrawerStub)
      selector.vm.$emit('switch-mode', 'delegate')
      await nextTick()
      selector.vm.$emit('pick-delegate', 'group-1')
      selector.vm.$emit('switch-mode', 'single')
      await nextTick()
      selector.vm.$emit('switch-mode', 'delegate')
      finish({ sessionId: 'lead-1' })
      await flushPromises()
      expect(wrapper.emitted('create-delegate')).toBeUndefined()
      expect(selector.props('delegateMode')).toBe(true)
      wrapper.unmount()
    })
    it('opens the selector when multiple agents exist', async () => {
      const wrapper = mountDrawer()
      await flushPromises()
      await wrapper.vm.openAgentSelector()
      await nextTick()
      expect(wrapper.vm.agentSelectorDrawer.isOpen.value).toBe(true)
    })

    it('opens the selector even for a single agent', async () => {
      mockAgentsHolder.list = [{ id: 'agent-1', name: 'Agent One', backend: 'cli' }]
      const wrapper = mountDrawer()
      await flushPromises()
      await wrapper.vm.openAgentSelector()
      await nextTick()
      // Direct create would be a one-tap mis-tap risk on mobile; the selector
      // must open even with one agent. 即使只有一个专家也必须弹选择器。
      expect(wrapper.emitted('create')).toBeUndefined()
      expect(wrapper.vm.agentSelectorDrawer.isOpen.value).toBe(true)
    })
  })

  describe('open watcher', () => {
    it('reloads sessions and agents when the drawer opens', async () => {
      const wrapper = mountDrawer({ open: false })
      await flushPromises()
      await wrapper.setProps({ open: true })
      await flushPromises()
      expect(mockLoadAgents).toHaveBeenCalled()
      expect(SessionListStub.methods.loadSessions).toHaveBeenCalled()
    })
  })

  describe('addSessionLocally', () => {
    it('forwards to the SessionList stub', async () => {
      const wrapper = mountDrawer()
      await nextTick()
      const session = { id: 's2', title: 'S2', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
      wrapper.vm.addSessionLocally(session)
      expect(SessionListStub.methods.addSessionLocally).toHaveBeenCalledWith(session)
    })
  })

  describe('lifecycle', () => {
    it('unmounts cleanly without throwing', async () => {
      const wrapper = mountDrawer()
      await flushPromises()
      expect(() => wrapper.unmount()).not.toThrow()
    })
  })
})
