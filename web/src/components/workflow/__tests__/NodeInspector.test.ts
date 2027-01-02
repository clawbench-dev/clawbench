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
    getDefaultModelId: () => 'mock-pro',
    getEffectiveThinkingEffortForModel: () => 'high',
    getEffectiveModeId: () => 'plan',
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
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
    confirm: { enabled: false },
  }
  return mount(NodeInspector, {
    props: {
      node,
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
  it('leaves the variable list to the prompt editor drawer (not repeated in the panel)', () => {
    const wrapper = mountInspector()
    expect(wrapper.findAll('.wf-var-row').length).toBe(0)
    // 变量清单只出现在提示词编辑抽屉的工具栏里
    expect(wrapper.find('[data-role="workflow-prompt-preview"]').exists()).toBe(true)
  })

  it('renders the agent icon in the trigger and in dropdown options', async () => {
    const wrapper = mountInspector()
    expect(wrapper.find('.menu-select .agent-icon-stub').exists()).toBe(true)
    await wrapper.find('.menu-select').trigger('click')
    await wrapper.vm.$nextTick()
    expect(document.body.querySelectorAll('.menu-select-item .agent-icon-stub').length).toBeGreaterThan(0)
    wrapper.unmount()
  })

  it('splits the panel into a basic and an advanced tab', async () => {
    const wrapper = mountInspector()
    const tabs = wrapper.findAll('.segmented-tab')
    expect(tabs.map((x) => x.text())).toEqual(['workflow.node.basicTab', 'workflow.node.advancedTab'])
    // 基础页：名称 / 专家 / 提示词 / 允许提问 / 交接前问我。
    // 两个开关都是节点级配置（「允许提问」缺省开、「交接前问我」缺省关）。
    const basic = wrapper.html()
    expect(basic).toContain('workflow.node.allowQuestion')
    expect(basic).toContain('workflow.node.allowQuestionHint')
    expect(basic).toContain('workflow.node.confirmBeforeHandoff')
    expect(basic).toContain('workflow.node.confirmBeforeHandoffHint')
    // 能力、模型 / 思考深度 / 模式与执行设置不在基础页
    expect(basic).not.toContain('workflow.node.capabilities')
    expect(basic).not.toContain('workflow.node.execSection')
    expect(basic).not.toContain('workflow.node.model')
    expect(basic).not.toContain('workflow.node.thinkingEffort')
    expect(basic).not.toContain('workflow.node.mode')

    await tabs[1].trigger('click')
    const advanced = wrapper.html()
    expect(advanced).toContain('workflow.node.capabilities')
    expect(advanced).toContain('workflow.node.execSection')
    expect(advanced).toContain('workflow.node.model')
    expect(advanced).toContain('workflow.node.thinkingEffort')
    expect(advanced).toContain('workflow.node.mode')
    expect(advanced).not.toContain('workflow.node.allowQuestion')
    expect(advanced).not.toContain('workflow.node.confirmBeforeHandoff')
  })

  // 「允许提问」开关：缺省是开（node.allowQuestion 没写时勾选），能关掉。
  it('renders the allow-question switch on by default and can be turned off', async () => {
    const wrapper = mountInspector()
    const rows = wrapper.findAll('.wf-switch-row')
    expect(rows.length).toBe(2)
    const input = wrapper.find('[data-role="workflow-allow-question"]')
    expect((input.element as HTMLInputElement).checked).toBe(true)
    await input.setValue(false)
    expect(wrapper.props('node').allowQuestion).toBe(false)
    await input.setValue(true)
    expect(wrapper.props('node').allowQuestion).toBe(true)
    // 说明文字收进问号气泡里（不塞进 label，也不再占一整行横幅）。
    expect(wrapper.find('.wf-info-banner').exists()).toBe(false)
    expect(rows[0].find('.field-help').attributes('data-tip')).toBe('workflow.node.allowQuestionHint')
    expect(wrapper.findAll('.wf-switch-label')[0].text()).toBe('workflow.node.allowQuestion')
  })

  // 「交接前问我」是节点级开关，缺省关（node.confirmBeforeHandoff 没写时不勾）。
  it('renders the confirm-before-handoff switch off by default and can be turned on', async () => {
    const wrapper = mountInspector()
    const input = wrapper.find('[data-role="workflow-confirm-before-handoff"]')
    expect((input.element as HTMLInputElement).checked).toBe(false)
    await input.setValue(true)
    expect(wrapper.props('node').confirmBeforeHandoff).toBe(true)
    await input.setValue(false)
    expect(wrapper.props('node').confirmBeforeHandoff).toBe(false)
    expect(wrapper.find('.wf-info-banner').exists()).toBe(false)
    expect(wrapper.findAll('.wf-switch-row')[1].find('.field-help').attributes('data-tip')).toBe('workflow.node.confirmBeforeHandoffHint')
    expect(wrapper.findAll('.wf-switch-label')[1].text()).toBe('workflow.node.confirmBeforeHandoff')
  })

  it('shows the knowledge-base capability row next to MCP and skills', async () => {
    const wrapper = mountInspector()
    await wrapper.findAll('.segmented-tab')[1].trigger('click')
    const rows = wrapper.findAll('.wf-cap-row')
    // MCP / 技能 / 知识库 三行，知识库那行复用设置页的抽屉。
    expect(rows.length).toBe(3)
    expect(rows[2].text()).toContain('settings.items.kbAgentSection')
    expect(rows[2].text()).toContain('settings.items.kbAgentCount')
  })

  it('puts the capability rows in their own card', async () => {
    const wrapper = mountInspector()
    await wrapper.findAll('.segmented-tab')[1].trigger('click')
    const card = wrapper.find('.wf-cap-card')
    expect(card.exists()).toBe(true)
    expect(card.text()).toContain('workflow.node.capabilities')
    expect(card.findAll('.wf-cap-row').length).toBe(3)
  })

  // 只读（快照页）：三行能力的按钮仍可点开查看，文案换成「查看」。
  it('keeps the capability buttons clickable in readonly mode and labels them view', async () => {
    const node = {
      id: 'n1',
      type: 'agent',
      name: '步骤一',
      x: 0,
      y: 0,
      agentId: 'a1',
      model: 'mock-pro',
      prompt: '执行',
      maxRetries: 0,
      retryDelaySec: 2,
      timeoutSec: 1800,
    }
    const wrapper = mount(NodeInspector, {
      props: { node, prevNodes: [], readonly: true },
      global: {
        stubs: {
          AgentMCPDrawer: true,
          AgentSkillsDrawer: true,
          AgentKBDrawer: true,
          AgentIcon: { template: '<span class="agent-icon-stub" />' },
        },
      },
    })
    await wrapper.findAll('.segmented-tab')[1].trigger('click')
    const buttons = wrapper.findAll('.wf-cap-btn')
    expect(buttons.length).toBe(3)
    expect(buttons.every((b) => !(b.element as HTMLButtonElement).disabled)).toBe(true)
    expect(buttons[0].text()).toBe('workflow.node.view')
    // 抽屉本身也带着只读标记打开
    expect(wrapper.findComponent({ name: 'AgentMCPDrawer' }).props('readonly')).toBe(true)
    expect(wrapper.findComponent({ name: 'AgentSkillsDrawer' }).props('readonly')).toBe(true)
    expect(wrapper.findComponent({ name: 'AgentKBDrawer' }).props('readonly')).toBe(true)
  })

  // 快照页的「执行记录」页签：一次执行一张卡片，默认收起正文，点「进入会话」发 open-exec。
  it('adds an executions tab in snapshot mode, opened by default, with one card per execution', async () => {
    const node = { id: 'n1', type: 'agent', name: '步骤一', x: 0, y: 0, agentId: 'a1', prompt: '执行' }
    const executions = [
      { execId: 'e1', nodeId: 'n1', sessionId: 's1', status: 'succeeded', iteration: 0, execSeq: 0, output: '短产出', error: '', startedAt: '2026-01-01T10:00:00Z', finishedAt: '' },
      { execId: 'e2', nodeId: 'n1', sessionId: 's2', status: 'running', iteration: 1, execSeq: 0, output: '', error: '', startedAt: '2026-01-01T11:00:00Z', finishedAt: '' },
    ]
    const wrapper = mount(NodeInspector, {
      props: { node, prevNodes: [], readonly: true, executions },
      global: {
        stubs: {
          AgentMCPDrawer: true,
          AgentSkillsDrawer: true,
          AgentKBDrawer: true,
          AgentIcon: { template: '<span class="agent-icon-stub" />' },
        },
      },
    })
    // 页签变成三项，默认停在执行记录
    const tabs = wrapper.findAll('.segmented-tab')
    expect(tabs.map((x) => x.text())).toEqual([
      'workflow.node.basicTab',
      'workflow.node.advancedTab',
      'workflow.node.executions(2)',
    ])
    expect(tabs[2].classes()).toContain('active')
    // 一次执行一张卡片
    const cards = wrapper.findAll('.wf-exec-card')
    expect(cards).toHaveLength(2)
    expect(cards[0].text()).toContain('workflow.run.round(1)')
    expect(cards[1].text()).toContain('workflow.run.round(2)')
    // 卡片正文是这次执行的产出（渲染后的 markdown）
    expect(cards[0].find('.wf-exec-md').text()).toContain('短产出')
    // 短产出不折叠、不给「展开」
    expect(cards[0].find('[data-action="workflow-toggle-exec"]').exists()).toBe(false)
    // 点「进入会话」发出 open-exec（带 execId）
    await cards[1].find('[data-action="workflow-open-execution"]').trigger('click')
    expect(wrapper.emitted('open-exec')?.[0]?.[0]).toMatchObject({ execId: 'e2', sessionId: 's2' })
    // 切回基础页仍能看配置
    await tabs[0].trigger('click')
    expect(wrapper.find('.wf-exec-list').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-prompt-preview"]').exists()).toBe(true)
  })

  it('collapses a long output by default and expands it on the fold bar', async () => {
    const node = { id: 'n1', type: 'agent', name: '步骤一', x: 0, y: 0, agentId: 'a1', prompt: '执行' }
    const long = '这是一段很长的产出。'.repeat(40)
    const wrapper = mount(NodeInspector, {
      props: {
        node,
        prevNodes: [],
        readonly: true,
        executions: [
          { execId: 'e1', nodeId: 'n1', sessionId: 's1', status: 'succeeded', iteration: 0, execSeq: 0, output: long, error: '', startedAt: '', finishedAt: '' },
        ],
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
    const md = wrapper.find('.wf-exec-md')
    expect(md.classes()).toContain('is-collapsed')
    const fold = wrapper.find('[data-action="workflow-toggle-exec"]')
    expect(fold.exists()).toBe(true)
    await fold.trigger('click')
    expect(wrapper.find('.wf-exec-md').classes()).not.toContain('is-collapsed')
    await fold.trigger('click')
    expect(wrapper.find('.wf-exec-md').classes()).toContain('is-collapsed')
  })

  it('has no executions tab on the editor page and disables cards with no session yet', () => {
    // 编辑页不传 executions → 页签只有两个，也没有执行记录块
    const editor = mountInspector()
    expect(editor.findAll('.segmented-tab').map((x) => x.text())).toEqual([
      'workflow.node.basicTab',
      'workflow.node.advancedTab',
    ])
    expect(editor.find('[data-role="workflow-node-executions"]').exists()).toBe(false)

    const node = { id: 'n1', type: 'agent', name: '步骤一', x: 0, y: 0, agentId: 'a1', prompt: '执行' }
    const wrapper = mount(NodeInspector, {
      props: {
        node,
        prevNodes: [],
        readonly: true,
        executions: [
          { execId: 'e1', nodeId: 'n1', sessionId: '', status: 'running', iteration: 0, execSeq: 0, output: '', error: '', startedAt: '', finishedAt: '' },
        ],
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
    const btn = wrapper.find('[data-action="workflow-open-execution"]')
    expect((btn.element as HTMLButtonElement).disabled).toBe(true)
    // 这次运行没跑到这一步：给一句说明，不渲染空列表
    const empty = mount(NodeInspector, {
      props: { node, prevNodes: [], readonly: true, executions: [] },
      global: {
        stubs: {
          AgentMCPDrawer: true,
          AgentSkillsDrawer: true,
          AgentKBDrawer: true,
          AgentIcon: { template: '<span class="agent-icon-stub" />' },
        },
      },
    })
    expect(empty.find('[data-role="workflow-node-executions"]').text()).toContain('workflow.node.noExecutions')
    expect(empty.findAll('.wf-exec-card')).toHaveLength(0)
  })
  // 已取消运行里残留的 paused 行按「已取消」显示，并清掉重复的「已取消」原因行
  //（与概览时间轴同一口径：nodeChat.nodeExecutionView）。
  it('shows a paused row of a cancelled run as cancelled and drops the duplicate reason', () => {
    const node = { id: 'n1', type: 'agent', name: '步骤一', x: 0, y: 0, agentId: 'a1', prompt: '执行' }
    const wrapper = mount(NodeInspector, {
      props: {
        node,
        prevNodes: [],
        readonly: true,
        execRun: { id: 'r1', status: 'cancelled' },
        executions: [
          { execId: 'e1', nodeId: 'n1', sessionId: 's1', status: 'paused', iteration: 0, execSeq: 0, output: '', error: 'cancelled', startedAt: '', finishedAt: '' },
        ],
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
    const card = wrapper.find('.wf-exec-card')
    expect(card.find('.wf-exec-status').text()).toBe('workflow.status.cancelled')
    expect(card.find('.wf-exec-dot').attributes('data-tone')).toBe('muted')
    // error='cancelled' 不显示（状态字已经是「已取消」，再显示一遍是重复）
    expect(card.find('.wf-exec-error').exists()).toBe(false)
  })

  // 同一个 iteration 跑了多次（续跑时原会话已不在，引擎以同一 iteration 再插一行）：
  // 轮次后面补「第 N 次」，否则两张卡写一样的「第 N 轮」分不清先后。
  it('adds an attempt suffix when the same round ran more than once', () => {
    const node = { id: 'n1', type: 'agent', name: '步骤一', x: 0, y: 0, agentId: 'a1', prompt: '执行' }
    const wrapper = mount(NodeInspector, {
      props: {
        node,
        prevNodes: [],
        readonly: true,
        execRun: { id: 'r1', status: 'running' },
        executions: [
          { execId: 'e1', nodeId: 'n1', sessionId: 's1', status: 'succeeded', iteration: 0, execSeq: 0, output: '第一次', error: '', startedAt: '', finishedAt: '' },
          { execId: 'e2', nodeId: 'n1', sessionId: 's2', status: 'succeeded', iteration: 0, execSeq: 1, output: '第二次', error: '', startedAt: '', finishedAt: '' },
          { execId: 'e3', nodeId: 'n1', sessionId: 's3', status: 'succeeded', iteration: 1, execSeq: 0, output: '第二轮', error: '', startedAt: '', finishedAt: '' },
        ],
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
    const cards = wrapper.findAll('.wf-exec-card')
    expect(cards[0].find('.wf-exec-round').text()).toContain('workflow.run.round(1)')
    expect(cards[0].find('.wf-exec-round').text()).toContain('workflow.run.roundAttempt(1)')
    expect(cards[1].find('.wf-exec-round').text()).toContain('workflow.run.roundAttempt(2)')
    // 只跑过一次的轮次不补「第 N 次」
    expect(cards[2].find('.wf-exec-round').text()).toContain('workflow.run.round(2)')
    expect(cards[2].find('.wf-exec-round').text()).not.toContain('roundAttempt')
  })

  // 长错误同样折叠（同概览时间轴 isFoldable：产出或错误过长都给折叠条）。
  it('collapses a long error too and opens it with the same fold bar', async () => {
    const node = { id: 'n1', type: 'agent', name: '步骤一', x: 0, y: 0, agentId: 'a1', prompt: '执行' }
    const longErr = 'backend_failed: ' + '很长的错误说明。'.repeat(40)
    const wrapper = mount(NodeInspector, {
      props: {
        node,
        prevNodes: [],
        readonly: true,
        execRun: { id: 'r1', status: 'paused' },
        executions: [
          { execId: 'e1', nodeId: 'n1', sessionId: 's1', status: 'paused', iteration: 0, execSeq: 0, output: '', error: longErr, startedAt: '', finishedAt: '' },
        ],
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
    const err = wrapper.find('.wf-exec-error')
    expect(err.exists()).toBe(true)
    expect(err.classes()).toContain('is-collapsed')
    const fold = wrapper.find('[data-action="workflow-toggle-exec"]')
    expect(fold.exists()).toBe(true)
    await fold.trigger('click')
    expect(wrapper.find('.wf-exec-error').classes()).not.toContain('is-collapsed')
  })

})
