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
          createAgentTitle: '创建智能体',
          createAgentStepHarness: '选 Harness',
          createAgentStepName: '起名',
          createAgentStepAdvanced: '高级项',
          createAgentName: '名称',
          createAgentNamePlaceholder: '给智能体起个名字',
          createAgentSpecialty: '专长',
          createAgentSpecialtyPlaceholder: '例如：代码编写与推理',
          createAgentBack: '上一步',
          createAgentNext: '下一步',
          createAgentSkip: '跳过',
          createAgentCreate: '创建',
          createAgentAdvancedHint: '创建后可以在这个智能体的详情页里继续配置：',
          createAgentAdvancedSkills: '技能',
          createAgentAdvancedMcp: '连接器',
          createAgentAdvancedKb: '知识库',
          createAgentAdvancedTools: '工具授权',
          createAgentFailed: '创建智能体失败',
          harnessDetected: '已扫描到',
          harnessNotDetected: '未找到 CLI',
          harnessNoHarnesses: '还没有 Harness。',
          agentCopyNameTaken: '已存在同名智能体',
          agentNameReserved: '该名称与群聊用户称谓冲突',
          agentCreateAcpInvalidName: '智能体名称无效',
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
    reorderHarnesses: vi.fn(),
    refreshHarnessModels: vi.fn(),
  }),
}))

const mockLoadAgents = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ loadAgents: (...a: unknown[]) => mockLoadAgents(...a) }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: (...a: unknown[]) => mockToastShow(...a) }),
}))

const mockApiPost = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...a: unknown[]) => mockApiPost(...a),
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
    mockLoadAgents.mockClear()
    mockToastShow.mockClear()
  })

  it('starts on the harness step and requires a pick before advancing', async () => {
    const wrapper = mountWizard()
    await flushPromises()

    expect(wrapper.text()).toContain('1. 选 Harness')
    const next = wrapper.find('[data-action="wizard-next"]')
    expect(next.attributes('disabled')).toBeDefined()

    await wrapper.find('[data-harness="claude"]').trigger('click')
    expect(wrapper.find('[data-action="wizard-next"]').attributes('disabled')).toBeUndefined()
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
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await wrapper.find('[data-field="name"]').setValue('My Agent')
    await wrapper.find('[data-field="specialty"]').setValue('writes tests')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await wrapper.find('[data-action="wizard-submit"]').trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledWith('/api/agents', {
      harness_id: 'claude',
      name: 'My Agent',
      specialty: 'writes tests',
    })
    expect(wrapper.emitted('created')).toEqual([['new-agent']])
  })

  it('lets the advanced step be skipped entirely', async () => {
    const wrapper = mountWizard({ harnessId: 'claude' })
    await flushPromises()

    await wrapper.find('[data-field="name"]').setValue('Quick')
    await wrapper.find('[data-action="wizard-next"]').trigger('click')
    await wrapper.find('[data-action="wizard-skip"]').trigger('click')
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
    await wrapper.find('[data-action="wizard-submit"]').trigger('click')
    await flushPromises()

    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.text()).toContain('已存在同名智能体')
  })

  it('marks an undetected harness as unselectable', async () => {
    const wrapper = mountWizard()
    await flushPromises()

    await wrapper.find('[data-harness="kimi"]').trigger('click')
    // The click is ignored, so "next" stays disabled.
    expect(wrapper.find('[data-action="wizard-next"]').attributes('disabled')).toBeDefined()
  })
})
