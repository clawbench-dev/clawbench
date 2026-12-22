import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref, defineComponent } from 'vue'
import SettingsAgentsIndex from '@/components/settings/SettingsAgentsIndex.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          agentNoAgents: 'No agents available',
          agentSearchPlaceholder: 'Search agents',
          agentSearchNoMatch: 'No agent matches "{query}"',
          agentReorderFailed: 'Reorder failed',
          agentDragHandle: 'Drag to reorder',
          agentCreateAcp: 'Add Agent',
          agentInstalled: 'Installed',
          agentFromApp: 'From app {app}',
          agentDisabledBadge: 'Disabled',
        },
      },
      chat: { sessionSetting: { defaultBadge: 'Default' } },
      common: { ok: 'OK', cancel: 'Cancel' },
    },
  },
})

// Mock useAgents
const mockAgents = ref<any[]>([])
const mockDefaultAgentId = ref('agent-1')
const mockLoadAgents = vi.fn()
const mockReorderAgents = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    agents: mockAgents,
    defaultAgentId: mockDefaultAgentId,
    loadAgents: (...args: unknown[]) => mockLoadAgents(...args),
    reorderAgents: (...args: unknown[]) => mockReorderAgents(...args),
  }),
}))

// The page reads app names for the "from app" badge.
vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({
    apps: ref([]),
    loaded: ref(true),
    reload: vi.fn(),
  }),
}))

// Mock vue-draggable-plus (same stub shape as QuickSendDrawer.test.ts). The
// real component reorders the bound array; tests set localAgents and call
// onDragEnd directly instead of simulating a drag.
vi.mock('vue-draggable-plus', () => ({
  VueDraggable: defineComponent({
    name: 'VueDraggable',
    props: ['modelValue', 'handle', 'disabled'],
    emits: ['update:modelValue', 'end'],
    template: `<div class="vdp-stub"><slot /></div>`,
  }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: (...args: any[]) => mockToastShow(...args) }),
}))

// Partial lucide mock: the page's own icons plus the ones the chat renderer
// pulls in transitively (this suite imports the real AgentIcon chain).
vi.mock('lucide-vue-next', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>()
  const stub = (name: string) => ({ name, template: `<span class="icon-${name}" />` })
  return {
    ...actual,
    GripVertical: stub('GripVertical'),
    Plus: stub('Plus'),
    RefreshCw: stub('RefreshCw'),
  }
})

vi.mock('@/components/settings/SettingsItem.vue', () => ({
  default: { name: 'SettingsItem', template: '<div class="mock-settings-item" />' },
}))

function mountIndex() {
  return mount(SettingsAgentsIndex, {
    global: { plugins: [i18n] },
  })
}

describe('SettingsAgentsIndex', () => {
  beforeEach(() => {
    mockLoadAgents.mockReset()
    mockReorderAgents.mockReset().mockResolvedValue(undefined)
    mockToastShow.mockReset()
    mockAgents.value = []
    mockDefaultAgentId.value = 'agent-1'
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('calls loadAgents on mount', () => {
    mountIndex()
    expect(mockLoadAgents).toHaveBeenCalledWith(true)
  })

  it('renders empty message when no agents', () => {
    mockAgents.value = []
    const wrapper = mountIndex()
    expect(wrapper.text()).toContain('No agents available')
  })

  it('renders agent rows', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: 'coding', sortOrder: 0 },
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: 'analysis', sortOrder: 1 },
    ]
    const wrapper = mountIndex()
    expect(wrapper.text()).toContain('CodeBuddy')
    expect(wrapper.text()).toContain('Claude')
  })

  it('renders default badge for default agent', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    mockDefaultAgentId.value = 'agent-1'
    const wrapper = mountIndex()
    expect(wrapper.find('.settings-agents-index__default-badge').exists()).toBe(true)
  })

  it('does not render default badge for non-default agent', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    mockDefaultAgentId.value = 'agent-2'
    const wrapper = mountIndex()
    expect(wrapper.find('.settings-agents-index__default-badge').exists()).toBe(false)
  })

  it('emits navigate with agent ID on row click', async () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    await wrapper.find('.settings-agents-index__row').trigger('click')
    expect(wrapper.emitted('navigate')![0]).toEqual(['agents:agent-1'])
  })

  // Creating an agent is a WIZARD now: the page's only action pill opens it
  // (agents:create), and scanning moved to the Harness page.
  it('has one action pill that opens the creation wizard', async () => {
    const wrapper = mountIndex()
    const actions = wrapper.find('.settings-agents-index__actions')
    expect(actions.exists()).toBe(true)
    expect(actions.findAll('button.fbtn')).toHaveLength(1)
    expect(actions.find('[data-action="agent-rescan"]').exists()).toBe(false)

    await actions.find('[data-action="agent-create"]').trigger('click')
    expect(wrapper.emitted('navigate')![0]).toEqual(['agents:create'])
  })

  it('agents are sorted by sortOrder', () => {
    mockAgents.value = [
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: '', sortOrder: 1 },
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    const names = wrapper.findAll('.settings-agents-index__name')
    expect(names[0].text()).toBe('CodeBuddy')
    expect(names[1].text()).toBe('Claude')
  })

  it('renders a disabled badge and muted row for a disabled agent', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: 'coding', sortOrder: 0, disabled: true },
    ]
    const wrapper = mountIndex()
    expect(wrapper.find('.settings-agents-index__disabled-badge').text()).toBe('Disabled')
    expect(wrapper.find('.settings-agents-index__row').classes()).toContain('settings-agents-index__row--disabled')
  })

  it('does not render the disabled badge for an enabled agent', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0, disabled: false },
    ]
    const wrapper = mountIndex()
    expect(wrapper.find('.settings-agents-index__disabled-badge').exists()).toBe(false)
    expect(wrapper.find('.settings-agents-index__row').classes()).not.toContain('settings-agents-index__row--disabled')
  })

  it('renders specialty text when agent has specialty', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: 'coding', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    expect(wrapper.find('.settings-agents-index__specialty').text()).toBe('coding')
  })

  it('does not render specialty element when agent has no specialty', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    expect(wrapper.find('.settings-agents-index__specialty').exists()).toBe(false)
  })

  it('renders a drag handle for each agent row', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    expect(wrapper.findAll('.settings-agents-index__drag-handle')).toHaveLength(1)
  })

  it('renders agent rows inside a shared settings card, with the actions outside it', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    const cards = wrapper.findAll('.settings-card__body')
    expect(cards.length).toBeGreaterThan(0)
    expect(wrapper.find('.settings-card__body .settings-agents-index__row').exists()).toBe(true)
    expect(cards[0].find('[data-action="agent-create"]').exists()).toBe(false)
  })

  it('puts the action row after the last card', () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
    ]
    const wrapper = mountIndex()
    const html = wrapper.html()
    expect(html.indexOf('settings-agents-index__actions'))
      .toBeGreaterThan(html.lastIndexOf('settings-card'))
  })

  it('onDragEnd persists the local order via reorderAgents', async () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: '', sortOrder: 1 },
    ]
    const wrapper = mountIndex()
    const vm = wrapper.vm as any
    vm.$.setupState.localAgents = [
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: '', sortOrder: 0 },
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 1 },
    ]
    await vm.$.setupState.onDragEnd()
    expect(mockReorderAgents).toHaveBeenCalledWith(['agent-2', 'agent-1'])
  })

  describe('search', () => {
    const rows = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: 'coding', sortOrder: 0 },
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: 'analysis', sortOrder: 1 },
    ]

    it('renders a search box', () => {
      mockAgents.value = rows
      const wrapper = mountIndex()
      expect(wrapper.find('.settings-agents-index__search input').exists()).toBe(true)
    })

    it('narrows the rows by name', async () => {
      mockAgents.value = rows
      const wrapper = mountIndex()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'claude'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-agents-index__name').map(n => n.text())).toEqual(['Claude'])
      // The card title count follows the filtered rows.
      expect(wrapper.text()).toContain('1')
    })

    it('matches specialty and backend', async () => {
      mockAgents.value = rows
      const wrapper = mountIndex()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'coding'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-agents-index__name').map(n => n.text())).toEqual(['CodeBuddy'])
      vm.$.setupState.query = 'claude'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-agents-index__name').map(n => n.text())).toEqual(['Claude'])
    })

    it('shows a no-match message instead of the empty state', async () => {
      mockAgents.value = rows
      const wrapper = mountIndex()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'zzz'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-agents-index__row')).toHaveLength(0)
      expect(wrapper.find('.settings-agents-index__empty').text()).toContain('No agent matches "zzz"')
    })

    it('keeps the no-agents empty state when the list is empty', () => {
      mockAgents.value = []
      const wrapper = mountIndex()
      expect(wrapper.find('.settings-agents-index__empty').text()).toContain('No agents available')
    })

    it('disables dragging while a search narrows the list', async () => {
      mockAgents.value = rows
      const wrapper = mountIndex()
      const vm = wrapper.vm as any
      expect(wrapper.findComponent({ name: 'VueDraggable' }).props('disabled')).toBe(false)
      vm.$.setupState.query = 'claude'
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent({ name: 'VueDraggable' }).props('disabled')).toBe(true)
    })
  })

  it('onDragEnd rolls back and toasts on failure', async () => {
    mockAgents.value = [
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 0 },
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: '', sortOrder: 1 },
    ]
    const wrapper = mountIndex()
    const vm = wrapper.vm as any
    mockReorderAgents.mockRejectedValueOnce(new Error('fail'))
    vm.$.setupState.localAgents = [
      { id: 'agent-2', name: 'Claude', backend: 'claude', specialty: '', sortOrder: 0 },
      { id: 'agent-1', name: 'CodeBuddy', backend: 'codebuddy', specialty: '', sortOrder: 1 },
    ]
    await vm.$.setupState.onDragEnd()
    await wrapper.vm.$nextTick()

    expect(mockToastShow).toHaveBeenCalledWith('Reorder failed', expect.any(Object))
    const ids = (vm.$.setupState.localAgents as any[]).map(a => a.id)
    expect(ids).toEqual(['agent-1', 'agent-2'])
  })
})
