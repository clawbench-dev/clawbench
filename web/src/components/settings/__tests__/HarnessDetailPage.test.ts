import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import HarnessDetailPage from '@/components/settings/HarnessDetailPage.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          harnessDetailTitle: '智能体运行框架',
          harnessSectionIdentity: '标识',
          harnessSectionCommand: '启动命令',
          harnessSectionModels: '模型',
          harnessSectionAgents: '在用它的专家',
          harnessToolBudgetsSection: '工具预算',
          harnessCompactionSection: '上下文压缩',
          harnessBasePromptSection: '基础提示词',
          harnessBasePromptDesc: 'desc',
          harnessBasePromptHint: 'hint',
          harnessBasePromptReset: '恢复默认',
          harnessSaveSuccess: '已保存',
          toolPolicyMaxRounds: '每轮最多往返次数',
          toolPolicyMaxRoundsDesc: 'desc',
          toolPolicyMaxToolCalls: '每轮最多工具调用',
          toolPolicyMaxToolCallsDesc: 'desc',
          toolPolicyMaxSubagents: '每轮最多子任务',
          toolPolicyMaxSubagentsDesc: 'desc',
          toolPolicyMaxParallelSubagents: '同时最多子任务',
          toolPolicyMaxParallelSubagentsDesc: '默认 {n}',
          toolPolicyBashTimeout: '单条命令超时（秒）',
          toolPolicyBashTimeoutDesc: 'desc',
          toolPolicyUnlimited: '不限',
          chatCompactionEnabled: '自动压缩上下文',
          chatCompactionEnabledDesc: 'desc',
          chatCompactionReserveTokens: '压缩预留空间',
          chatCompactionReserveTokensDesc: 'desc',
          chatCompactionKeepRecentTokens: '压缩后保留原文',
          chatCompactionKeepRecentTokensDesc: 'desc',
          harnessFieldName: '名称',
          harnessFieldVendor: '厂商',
          harnessAddCustomAcp: '自定义 ACP',
          harnessFieldDetected: '扫描状态',
          harnessEdit: '修改',
          harnessSave: '保存',
          harnessSaveFailed: '保存失败',
          harnessNameTaken: '已存在同名智能体运行框架',
          harnessCommandEditable: '自定义智能体运行框架：命令由你填写',
          harnessCommandManaged: '该厂商有内置适配器，命令由扫描维护',
          harnessModelCount: '模型列表',
          harnessModelCountValue: '{count} 个',
          harnessRefreshModels: '刷新模型',
          harnessNoAgents: '还没有专家用它',
          harnessAgentSearchPlaceholder: '搜索专家名称…',
          harnessAgentSearchNoMatch: '没有匹配「{query}」的专家',
          harnessNotFound: '这个智能体运行框架已经不在了',
          harnessDelete: '删除',
          harnessDeleteInUse: '还有专家在用它',
          harnessDeleteFailed: '删除失败',
          harnessDetected: '已扫描到',
          harnessNotDetected: '未找到 CLI',
          agentAcpCommand: 'ACP命令',
        },
      },
      chat: { sessionSetting: { refreshSuccess: 'refreshed', refreshFailed: 'refresh failed' } },
      common: { cancel: '取消' },
    },
  },
})

const mockHarnesses = ref<any[]>([])
const mockPatchHarness = vi.fn()
const mockDeleteHarness = vi.fn()
const mockRefreshModels = vi.fn()
vi.mock('@/composables/useHarnesses', () => ({
  useHarnesses: () => ({
    harnesses: mockHarnesses,
    loadHarnesses: vi.fn(),
    rescanHarnesses: vi.fn(),
    createHarness: vi.fn(),
    patchHarness: (...a: unknown[]) => mockPatchHarness(...a),
    deleteHarness: (...a: unknown[]) => mockDeleteHarness(...a),
    refreshHarnessModels: (...a: unknown[]) => mockRefreshModels(...a),
  }),
}))

const mockAgents = ref<any[]>([])
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ agents: mockAgents }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: (...a: unknown[]) => mockToastShow(...a) }),
}))

// 上下文压缩那三行读/写服务端配置（chat.compaction.*）。
const mockSetServerValue = vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [], warnings: [] })
const mockServerValues: Record<string, unknown> = {
  'chat.compaction.enabled': true,
  'chat.compaction.reserve_tokens': 0,
  'chat.compaction.keep_recent_tokens': 0,
}
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: (key: string) => mockServerValues[key],
    setServerValue: (...a: unknown[]) => mockSetServerValue(...a),
  }),
}))

vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: {
    name: 'BottomSheet',
    props: ['open', 'title', 'auto'],
    template: '<div v-if="open" class="sheet-stub"><slot /><slot name="footer" /></div>',
  },
}))

function mountPage(harnessId = 'claude') {
  return mount(HarnessDetailPage, {
    props: { harnessId },
    global: { plugins: [i18n] },
  })
}

describe('HarnessDetailPage', () => {
  beforeEach(() => {
    mockHarnesses.value = [
      {
        id: 'claude', vendor: 'claude', name: 'Claude',
        detected: true, acpCommand: 'claude --acp', backendHasSpec: true,
        canRefreshModels: true, models: [{ id: 'sonnet', name: 'Sonnet', default: true }],
      },
      {
        id: 'custom-1', vendor: 'custom-acp', name: 'My Tool',
        detected: true, acpCommand: '/opt/tool acp', backendHasSpec: false,
        canRefreshModels: false, models: [],
      },
      {
        id: 'builtin', vendor: 'builtin', name: 'ClawBench Agent',
        detected: true, backendHasSpec: true, builtinBackend: true,
        canRefreshModels: false, models: [],
        toolBudgets: { maxRounds: 30, bashTimeoutSec: 60 },
      },
    ]
    mockAgents.value = [
      { id: 'a1', name: 'Agent One', harnessId: 'claude' },
      { id: 'a2', name: 'Agent Two', harnessId: 'other' },
    ]
    mockPatchHarness.mockReset().mockResolvedValue({})
    mockDeleteHarness.mockReset().mockResolvedValue(undefined)
    mockRefreshModels.mockReset().mockResolvedValue(undefined)
    mockToastShow.mockReset()
  })

  it('shows the harness identity and how many agents use it', () => {
    const wrapper = mountPage()
    expect(wrapper.text()).toContain('Claude')
    expect(wrapper.text()).toContain('claude')
    expect(wrapper.text()).toContain('已扫描到')
    expect(wrapper.findAll('.harness-detail__agent-row')).toHaveLength(1)
    expect(wrapper.find('[data-agent="a1"]').exists()).toBe(true)
  })

  it('shows the vendor icon in the identity card', () => {
    const wrapper = mountPage()
    const row = wrapper.find('.harness-detail__identity-row')
    expect(row.exists()).toBe(true)
    expect(row.find('.agent-icon-initial, .agent-icon-svg, .agent-icon-img').exists()).toBe(true)
  })

  describe('agent list search', () => {
    it('narrows the agent rows by name', async () => {
      mockAgents.value.push({ id: 'a3', name: 'Agent Three', harnessId: 'claude' })
      try {
        const wrapper = mountPage()
        const vm = wrapper.vm as any
        vm.$.setupState.agentQuery = 'three'
        await wrapper.vm.$nextTick()
        expect(wrapper.findAll('.harness-detail__agent-row').map(r => r.attributes('data-agent'))).toEqual(['a3'])
      } finally {
        mockAgents.value.pop()
      }
    })

    it('shows a no-match message when nothing matches', async () => {
      const wrapper = mountPage()
      const vm = wrapper.vm as any
      vm.$.setupState.agentQuery = 'zzz'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.harness-detail__agent-row')).toHaveLength(0)
      expect(wrapper.find('.harness-detail__empty').text()).toContain('没有匹配「zzz」的专家')
    })

    it('hides the search box when no agent uses the harness', () => {
      mockAgents.value = []
      const wrapper = mountPage()
      expect(wrapper.find('.harness-detail__search').exists()).toBe(false)
      expect(wrapper.find('.harness-detail__empty').text()).toContain('还没有专家用它')
    })
  })

  it('opens an agent from the list', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-agent="a1"]').trigger('click')
    expect(wrapper.emitted('openAgent')).toEqual([['a1']])
  })

  // A vendor with a registry spec owns its command: the edit button must not
  // even be offered (the server refuses it too).
  it('hides the command edit button for a spec-backed vendor', () => {
    const wrapper = mountPage('claude')
    expect(wrapper.find('[data-action="harness-edit-command"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('该厂商有内置适配器')
  })

  it('offers the command edit button for a custom harness', () => {
    const wrapper = mountPage('custom-1')
    expect(wrapper.find('[data-action="harness-edit-command"]').exists()).toBe(true)
  })

  it('renames the harness through the edit sheet', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-action="harness-edit-name"]').trigger('click')
    await wrapper.find('[data-field="edit-value"]').setValue('Claude Renamed')
    await wrapper.find('[data-action="harness-edit-save"]').trigger('click')
    await flushPromises()

    expect(mockPatchHarness).toHaveBeenCalledWith('claude', { name: 'Claude Renamed' })
  })

  it('refreshes the model list', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-action="harness-refresh-models"]').trigger('click')
    await flushPromises()
    expect(mockRefreshModels).toHaveBeenCalledWith('claude')
  })

  // A harness with agents still pointing at it cannot be deleted.
  it('disables delete while agents use it', async () => {
    const wrapper = mountPage()
    const btn = wrapper.find('[data-action="harness-delete"]')
    expect(btn.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('还有专家在用它')

    await btn.trigger('click')
    expect(mockDeleteHarness).not.toHaveBeenCalled()
  })

  // The roster this page reads is scoped to the CURRENT project, so an agent
  // from another project would not appear in it — the server still refuses the
  // delete. The server's own (unscoped) agentCount is what gates the button.
  it('disables delete for an agent that only the server reports', async () => {
    mockHarnesses.value = [
      {
        id: 'shared', vendor: 'kimi', name: 'Kimi', detected: true, backendHasSpec: true,
        models: [], agentCount: 1,
      },
    ]
    mockAgents.value = []
    const wrapper = mountPage('shared')

    const btn = wrapper.find('[data-action="harness-delete"]')
    expect(btn.attributes('disabled')).toBeDefined()
    await btn.trigger('click')
    expect(mockDeleteHarness).not.toHaveBeenCalled()
  })

  it('deletes an unused harness and reports it', async () => {
    mockHarnesses.value = [
      { id: 'spare', vendor: 'kimi', name: 'Kimi', detected: true, backendHasSpec: true, models: [] },
    ]
    const wrapper = mountPage('spare')
    await wrapper.find('[data-action="harness-delete"]').trigger('click')
    await flushPromises()

    expect(mockDeleteHarness).toHaveBeenCalledWith('spare')
    expect(wrapper.emitted('deleted')).toBeTruthy()
  })

  it('says so when the harness is gone', () => {
    const wrapper = mountPage('nope')
    expect(wrapper.text()).toContain('这个智能体运行框架已经不在了')
  })

  // Two harnesses with the same name would be indistinguishable in the settings
  // list and in every agent's "runs on" picker; the server refuses the rename
  // and the drawer must say why instead of a generic "save failed".
  it('reports a taken name from the server', async () => {
    mockPatchHarness.mockRejectedValue({ msgKey: 'HarnessNameTaken' })
    const wrapper = mountPage()
    await wrapper.find('[data-action="harness-edit-name"]').trigger('click')
    await wrapper.find('[data-field="edit-value"]').setValue('Codebuddy')
    await wrapper.find('[data-action="harness-edit-save"]').trigger('click')
    await flushPromises()

    expect(mockToastShow).toHaveBeenCalledWith('已存在同名智能体运行框架', expect.anything())
  })

  // 上下文压缩是内置引擎自己的行为：只有 builtin 框架的详情页有这三行，
  // 外部 CLI 自己管压缩，这几项对它没有意义。
  it('shows the compaction settings only on the built-in harness', () => {
    const builtin = mountPage('builtin')
    expect(builtin.find('[data-settings-key="chat.compaction.enabled"]').exists()).toBe(true)
    expect(builtin.find('[data-settings-key="chat.compaction.reserve_tokens"]').exists()).toBe(true)
    expect(builtin.find('[data-settings-key="chat.compaction.keep_recent_tokens"]').exists()).toBe(true)

    const claude = mountPage('claude')
    expect(claude.find('[data-settings-key="chat.compaction.enabled"]').exists()).toBe(false)
  })

  it('writes a compaction setting back through the server config', async () => {
    mockSetServerValue.mockClear()
    const wrapper = mountPage('builtin')
    const row = wrapper.find('[data-settings-key="chat.compaction.enabled"]')
    await row.find('input[type="checkbox"]').setValue(false)
    await flushPromises()
    expect(mockSetServerValue).toHaveBeenCalledWith('chat.compaction.enabled', false)
  })

  // 工具预算（每轮轮数/工具调用/子任务/并发/命令超时）属于框架，只有内置框架有。
  it('shows the tool budgets only on the built-in harness', () => {
    const builtin = mountPage('builtin')
    expect(builtin.find('[data-settings-key="maxRounds"]').exists()).toBe(true)
    expect(builtin.find('[data-settings-key="maxParallelSubagents"]').exists()).toBe(true)
    expect(builtin.find('[data-settings-key="bashTimeoutSec"]').exists()).toBe(true)

    const claude = mountPage('claude')
    expect(claude.find('[data-settings-key="maxRounds"]').exists()).toBe(false)
  })

  it('writes a budget change back to the harness', async () => {
    mockPatchHarness.mockClear()
    const wrapper = mountPage('builtin')
    await wrapper.find('[data-settings-key="maxRounds"]').trigger('click')
    await wrapper.vm.$nextTick()
    const input = wrapper.find('.settings-item__editor input[type="number"]')
    await input.setValue('12')
    await wrapper.find('.settings-item__editor-confirm').trigger('click')
    await flushPromises()
    expect(mockPatchHarness).toHaveBeenCalledWith('builtin', {
      toolBudgets: { maxRounds: 12, bashTimeoutSec: 60 },
    })
  })

  // 0 的含义分两种：轮数 / 工具调用 / 子任务 = 不限；并发 0 = 默认 4 个、
  // 命令超时 0 = 默认 120 秒。后两项空着时不能显示「不限」（搬走之前的专家
  // 面板就是显示默认值的）。
  it('shows the default (not 不限) for the two fields whose 0 is a default', () => {
    const wrapper = mountPage('builtin')
    const text = (key: string) => wrapper.find(`[data-settings-key="${key}"]`).text()
    // maxRounds = 30 in the fixture; bashTimeoutSec = 60.
    expect(text('maxRounds')).toContain('30')
    expect(text('bashTimeoutSec')).toContain('60')
    // 并发没设（0）→ 显示默认 4，不是「不限」。
    expect(text('maxParallelSubagents')).toContain('4')
    expect(text('maxParallelSubagents')).not.toContain('不限')
  })

  it('clamps the command timeout to the backend cap before saving', async () => {
    mockPatchHarness.mockClear()
    const wrapper = mountPage('builtin')
    await wrapper.find('[data-settings-key="bashTimeoutSec"]').trigger('click')
    await wrapper.vm.$nextTick()
    const input = wrapper.find('.settings-item__editor input[type="number"]')
    await input.setValue('99999')
    await wrapper.find('.settings-item__editor-confirm').trigger('click')
    await flushPromises()
    expect(mockPatchHarness).toHaveBeenCalledWith('builtin', {
      toolBudgets: { maxRounds: 30, bashTimeoutSec: 3600 },
    })
  })

  // 基础提示词：只有内置框架有这段写死的基础提示词，留空 = 用内置默认。
  it('shows the base prompt only on the built-in harness', () => {
    expect(mountPage('builtin').find('[data-role="harness-base-prompt-input"]').exists()).toBe(true)
    expect(mountPage('claude').find('[data-role="harness-base-prompt-input"]').exists()).toBe(false)
  })

  it('saves the edited base prompt back to the harness', async () => {
    mockPatchHarness.mockClear()
    mockPatchHarness.mockResolvedValue({})
    const wrapper = mountPage('builtin')
    const input = wrapper.find('[data-role="harness-base-prompt-input"]')
    await input.setValue('自定义基础提示词')
    await wrapper.find('[data-action="harness-base-prompt-save"]').trigger('click')
    await flushPromises()
    expect(mockPatchHarness).toHaveBeenCalledWith('builtin', { basePrompt: '自定义基础提示词' })
  })

  it('clears the base prompt override to restore the built-in default', async () => {
    mockPatchHarness.mockClear()
    mockPatchHarness.mockResolvedValue({})
    mockHarnesses.value[2].basePrompt = '我的覆盖'
    try {
      const wrapper = mountPage('builtin')
      await wrapper.find('[data-action="harness-base-prompt-reset"]').trigger('click')
      await flushPromises()
      expect(mockPatchHarness).toHaveBeenCalledWith('builtin', { basePrompt: '' })
    } finally {
      delete mockHarnesses.value[2].basePrompt
    }
  })

  // 开关关着时两个数值行置灰（disableUnless）。
  it('disables the compaction knobs while the switch is off', async () => {
    mockServerValues['chat.compaction.enabled'] = false
    try {
      const wrapper = mountPage('builtin')
      const reserve = wrapper.find('[data-settings-key="chat.compaction.reserve_tokens"]')
      expect(reserve.classes()).toContain('settings-item--disabled')
    } finally {
      mockServerValues['chat.compaction.enabled'] = true
    }
  })
})
