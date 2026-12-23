import { describe, expect, it, vi } from 'vitest'
import { computed, ref } from 'vue'
import { mount } from '@vue/test-utils'
import NodeInspector from '@/components/workflow/NodeInspector.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  // The key IS the rendered text here; params are appended so a test can still
  // see what was interpolated into a parameterised message.
  const t = (key: string, params?: Record<string, unknown>) =>
    params ? `${key}(${Object.values(params).join(',')})` : key
  return { ...actual, useI18n: () => ({ t }) }
})

vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    selectableAgents: ref([{ value: 'a1', label: '助手' }]),
    getAgentModels: () => [{ id: 'mock-pro', name: 'mock-pro' }],
    getAgentBackend: () => 'claude',
    getAgent: () => ({ id: 'a1', backend: 'claude', mcpServers: { mode: 'all' } }),
    getAgentThinkingEffortLevelsIncludingACP: () => ['low', 'high'],
    getAgentAvailableModes: () => [{ id: 'plan', name: 'Plan' }],
  }),
}))
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ getServerValue: () => [] }),
}))
vi.mock('@/composables/useAgentSkills', () => ({
  useAgentSkills: () => ({
    builtin: computed(() => []),
    rows: ref([]),
    projectPath: ref(''),
    loaded: ref(true),
    loading: ref(false),
    saving: ref(false),
    error: ref(''),
    selectedCount: ref(0),
    toggle: vi.fn(),
  }),
}))
vi.mock('@/composables/useAgentKb', () => ({
  useAgentKb: () => ({
    rows: ref([]),
    projectPath: ref(''),
    loaded: ref(true),
    loading: ref(false),
    saving: ref(false),
    error: ref(''),
    selectedCount: ref(0),
    toggle: vi.fn(),
    bulk: vi.fn(),
  }),
}))

function mountInspector() {
  const node = {
    id: 'n1',
    type: 'agent',
    name: '步骤一',
    x: 0,
    y: 0,
    agentId: 'a1',
    model: 'mock-pro',
    prompt: '执行 {{input}}，参考 {{prev}} 和 {{step:n0}}',
    allowQuestion: false,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
    confirm: { enabled: false, rejectTo: '', maxReworks: 2 },
  }
  return mount(NodeInspector, {
    props: {
      node,
      upstreamAgents: [{ id: 'n0', name: '准备' }],
      prevNodes: [{ id: 'n0', name: '准备' }],
      readonly: false,
    },
    global: {
      stubs: {
        AgentMCPDrawer: true,
        AgentSkillsDrawer: true,
        AgentKBDrawer: true,
        AgentIcon: { template: '<span class="agent-icon-stub" />' },
      },
    },
  })
}

describe('NodeInspector', () => {
  it('shows inserted prompt variables as hoverable chips with explanations', () => {
    const wrapper = mountInspector()
    const chips = wrapper.findAll('.wf-var-chip')
    expect(chips.map((c) => c.text())).toEqual(['{{input}}', '{{prev}}', '{{step:n0}}'])
    expect(chips[0].attributes('title')).toBe('workflow.node.varInputHint')
    expect(chips[1].attributes('title')).toBe('workflow.node.varPrevHint')
    expect(chips[2].attributes('title')).toContain('workflow.node.varStepTitle')
    expect(chips[2].attributes('title')).toContain('准备')
  })

  it('renders the agent icon in the trigger and in dropdown options', async () => {
    const wrapper = mountInspector()
    expect(wrapper.find('.menu-select .agent-icon-stub').exists()).toBe(true)
    await wrapper.find('.menu-select').trigger('click')
    await wrapper.vm.$nextTick()
    expect(document.body.querySelectorAll('.menu-select-item .agent-icon-stub').length).toBeGreaterThan(0)
    wrapper.unmount()
  })

  it('offers thinking effort, mode and MCP/skills capabilities', () => {
    const wrapper = mountInspector()
    const html = wrapper.html()
    expect(html).toContain('workflow.node.thinkingEffort')
    expect(html).toContain('workflow.node.mode')
    expect(html).toContain('workflow.node.capabilities')
  })

  it('shows the knowledge-base capability row next to MCP and skills', () => {
    const wrapper = mountInspector()
    const rows = wrapper.findAll('.wf-cap-row')
    // MCP / 技能 / 知识库 三行，知识库那行复用设置页的抽屉。
    expect(rows.length).toBe(3)
    expect(rows[2].text()).toContain('settings.items.kbAgentSection')
    expect(rows[2].text()).toContain('settings.items.kbAgentCount')
  })
})
