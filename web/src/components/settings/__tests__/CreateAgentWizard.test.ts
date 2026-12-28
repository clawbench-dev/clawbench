import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import CreateAgentWizard from '@/components/settings/CreateAgentWizard.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          createAgentTitle: '创建专家',
          createAgentStepHarness: '选智能体运行框架',
          createAgentStepName: '起名',
          createAgentStepAdvanced: '高级项',
          createAgentName: '名称',
          createAgentNamePlaceholder: '给专家起个名字',
          createAgentSpecialty: '专长',
          createAgentSpecialtyPlaceholder: '例如：代码编写与推理',
          createAgentBack: '上一步',
          createAgentNext: '下一步',
          createAgentCreate: '创建',
          createAgentDone: '完成',
          createAgentAdvancedHint: '创建后可以在这个专家的详情页里继续配置：',
          createAgentAdvancedPrompt: '系统提示词',
          createAgentAdvancedSkills: '技能',
          createAgentAdvancedMcp: '连接器',
          createAgentAdvancedKb: '知识库',
          createAgentAdvancedTools: '工具授权',
          createAgentAdvancedOpen: '设置',
          agentCapabilitySkills: '已启用 {selected} / {total}',
          mcpAgentCount: '已启用 {enabled} / {total}',
          kbAgentCount: '已启用 {selected} / {total}',
          agentToolPolicyCount: '已授权 {count} 项工具',
          agentSystemPromptFilled: '已写 {chars} 字',
          agentSystemPromptUnset: '未设置',
          agentCapabilityMcpUnsupported: '该后端不支持',
          createAgentFailed: '创建专家失败',
          harnessDetected: '已扫描到',
          harnessNotDetected: '未找到 CLI',
          harnessNoHarnesses: '还没有智能体运行框架。',
          agentCopyNameTaken: '已存在同名专家',
          agentNameReserved: '该名称与群聊用户称谓冲突',
          agentCreateAcpInvalidName: '专家名称无效',
        },
      },
    },
  },
})

const mockHarnesses = ref<any[]>([])
const mockLoadHarnesses = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useHarnesses', () => ({
  useHarnesses: () => ({
    harnesses: mockHarnesses,
    loadHarnesses: (...a: unknown[]) => mockLoadHarnesses(...a),
    rescanHarnesses: vi.fn(),
    createHarness: vi.fn(),
    patchHarness: vi.fn(),
    deleteHarness: vi.fn(),
    refreshHarnessModels: vi.fn(),
  }),
}))

const mockLoadAgents = vi.fn().mockResolvedValue(undefined)
const mockDeleteAgent = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    loadAgents: (...a: unknown[]) => mockLoadAgents(...a),
    deleteAgent: (...a: unknown[]) => mockDeleteAgent(...a),
    getAgent: () => ({
      id: 'new-agent',
      name: 'New',
      backend: 'claude',
      harnessId: 'claude',
      mcpServers: { picked: [], unpicked: [] },
      toolPolicy: { allow: [] },
      skillAllow: [],
      skillUnpicked: [],
      kbCollections: { picked: [], unpicked: [] },
      customSystemPrompt: '',
    }),
  }),
}))

// Step 3 opens the per-agent drawers; their composables hit the network, so the
// test stubs them with empty, already-loaded catalogues.
vi.mock('@/composables/useAgentSkills', () => ({
  useAgentSkills: () => ({
    builtin: ref([]),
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
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ getServerValue: () => [] }),
}))
vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({ apps: ref([]) }),
}))
vi.mock('@/components/settings/AgentSystemPromptDrawer.vue', () => ({
  default: { name: 'AgentSystemPromptDrawer', props: ['open'], template: '<div class="prompt-drawer-stub" :data-open="open" />' },
}))
vi.mock('@/components/settings/AgentSkillsDrawer.vue', () => ({
  default: { name: 'AgentSkillsDrawer', props: ['open'], template: '<div class="skills-drawer-stub" :data-open="open" />' },
}))
vi.mock('@/components/settings/AgentMCPDrawer.vue', () => ({
  default: { name: 'AgentMCPDrawer', props: ['open'], template: '<div class="mcp-drawer-stub" :data-open="open" />' },
}))
vi.mock('@/components/settings/AgentKBDrawer.vue', () => ({
  default: { name: 'AgentKBDrawer', props: ['open'], template: '<div class="kb-drawer-stub" :data-open="open" />' },
}))
vi.mock('@/components/settings/AgentToolPolicyDrawer.vue', () => ({
  default: { name: 'AgentToolPolicyDrawer', props: ['open'], template: '<div class="tools-drawer-stub" :data-open="open" />' },
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: (...a: unknown[]) => mockToastShow(...a) }),
}))

const mockApiPost = vi.fn()
const mockApiPatch = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...a: unknown[]) => mockApiPost(...a),
  apiPatch: (...a: unknown[]) => mockApiPatch(...a),
}))

vi.mock('@/components/common/AgentIcon.vue', () => ({
  default: { name: 'AgentIcon', template: '<span class="agent-icon-stub" />' },
}))

function mountWizard(props: Record<string, unknown> = {}) {
  return mount(CreateAgentWizard, {
    props,
    global: { plugins: [i18n] },
  })
}

describe('CreateAgentWizard', () => {
  beforeEach(() => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true },
      { id: 'kimi', vendor: 'kimi', name: 'Kimi', detected: false },
    ]
    mockApiPost.mockReset().mockResolvedValue({ id: 'new-agent' })
    mockApiPatch.mockReset().mockResolvedValue({})
    mockLoadAgents.mockClear()
    mockDeleteAgent.mockClear()
    mockToastShow.mockClear()
  })

  it('picks a harness with one click and moves straight to naming', async () => {
    const wrapper = mountWizard()
    await flushPromises()

    expect(wrapper.text()).toContain('1. 选智能体运行框架')
    expect(wrapper.find('[data-action="wizard-next"]').exists()).toBe(false)

    await wrapper.find('[data-harness="claude"]').trigger('click')
    expect(wrapper.find('[data-field="name"]').exists()).toBe(true)
  })

  it('skips the harness step when one is preselected', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    expect(wrapper.find('[data-field="name"]').exists()).toBe(true)
  })

  it('creates the agent on the chosen harness and emits its id', async () => {
    const wrapper = mountWizard()
    await flushPromises()

    await wrapper.find('[data-harness="claude"]').trigger('click')
    await wrapper.find('[data-field="name"]').setValue('My Agent')
    await wrapper.find('[data-field="specialty"]').setValue('writes tests')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-action="wizard-submit"]').trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledTimes(1)
    expect(mockApiPost).toHaveBeenCalledWith('/api/agents', {
      harness_id: 'claude',
      name: 'My Agent',
      specialty: 'writes tests',
    })
    expect(wrapper.emitted('created')).toEqual([['new-agent']])
  })

  // The row is created on entering step 3, so the step needs exactly one
  // confirm button: a second one that also just closes the wizard only makes
  // the user wonder what the difference is.
  it('confirms the agent from the advanced step with a single button', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('Quick')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-action="wizard-skip"]').exists()).toBe(false)
    const confirm = wrapper.find('[data-action="wizard-submit"]')
    expect(confirm.text()).toBe('完成')
    await confirm.trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledWith('/api/agents', {
      harness_id: 'claude',
      name: 'Quick',
      specialty: '',
    })
    expect(wrapper.emitted('created')).toEqual([['new-agent']])
  })

  it('surfaces a taken name without leaving the wizard', async () => {
    mockApiPost.mockRejectedValue({ msgKey: 'AgentNameTaken' })
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('Taken')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()

    // The agent is created on entering step 3, so the refusal must keep the
    // user on step 2 with the reason rather than moving on.
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.text()).toContain('已存在同名专家')
    expect(wrapper.find('[data-field="name"]').exists()).toBe(true)
  })

  it('opens a real drawer for each advanced row after the agent exists', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('With drawers')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()

    for (const key of ['prompt', 'skills', 'mcp', 'kb', 'tools']) {
      await wrapper.find(`[data-advanced-open="${key}"]`).trigger('click')
      const stub = wrapper.find(`.${key}-drawer-stub`)
      expect(stub.exists()).toBe(true)
      expect(stub.attributes('data-open')).toBe('true')
    }
  })

  it('marks an undetected harness as unselectable', async () => {
    const wrapper = mountWizard()
    await flushPromises()

    await wrapper.find('[data-harness="kimi"]').trigger('click')
    // The click is ignored, so the wizard stays on the harness step.
    expect(wrapper.find('[data-field="name"]').exists()).toBe(false)
  })

  // The row is created on entering step 3 (the drawers edit it by id). Going
  // back to fix the name must not silently discard the edit: the second pass
  // pushes it onto that row instead of creating a second agent.
  it('applies a name corrected after going back from step 3', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('First Name')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()

    await wrapper.find('[data-action="wizard-back"]').trigger('click')
    await wrapper.find('[data-field="name"]').setValue('Fixed Name')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledTimes(1)
    expect(mockApiPatch).toHaveBeenCalledWith('/api/agents', {
      id: 'new-agent',
      name: 'Fixed Name',
      specialty: '',
    })

    await wrapper.find('[data-action="wizard-submit"]').trigger('click')
    expect(wrapper.emitted('created')).toEqual([['new-agent']])
  })

  // Closing the wizard (Esc / X) without pressing 创建 must not leave an agent
  // behind: the row exists only so step 3's drawers have something to edit.
  it('deletes the unconfirmed row when the wizard is closed', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('Draft')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('created')).toBeUndefined()

    wrapper.unmount()
    await flushPromises()

    expect(mockDeleteAgent).toHaveBeenCalledWith('new-agent')
  })

  it('keeps the row when the wizard was confirmed', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('Kept')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-action="wizard-submit"]').trigger('click')
    await flushPromises()

    wrapper.unmount()
    await flushPromises()

    expect(mockDeleteAgent).not.toHaveBeenCalled()
  })

  // The drawer shell hands a back press to the wizard as `back` (see
  // SettingsCategory.onDetailBack). Without that the press closed the whole
  // drawer, and onBeforeUnmount then deleted the agent row created on entering
  // the last step — the user only meant to go back one step.
  it('steps back one step on a back press instead of closing', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('Draft')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await flushPromises()
    // Now on the last step, with the agent row already created.
    expect((wrapper.vm as any).currentStep()).toBe(2)

    await (wrapper.vm as any).backStep()
    await flushPromises()

    expect((wrapper.vm as any).currentStep()).toBe(1)
    // The row survives: the user did not close the wizard.
    wrapper.unmount()
    await flushPromises()
    expect(mockDeleteAgent).toHaveBeenCalledTimes(1)
  })

  it('reports the step it is on, so the shell can decide whether to step back or close', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    // A preselected harness skips the harness step, so the wizard opens on
    // index 1 — `currentStep() > 0` is what makes SettingsCategory.onDetailBack
    // step back (matching the visible 「上一步」 button) instead of closing.
    expect((wrapper.vm as any).currentStep()).toBe(1)
  })
})
