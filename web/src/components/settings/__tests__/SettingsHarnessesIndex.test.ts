import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import SettingsHarnessesIndex from '@/components/settings/SettingsHarnessesIndex.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          harnessListTitle: '智能体运行框架',
          harnessSearchPlaceholder: '搜索智能体运行框架…',
          harnessSearchNoMatch: '没有匹配「{query}」的智能体运行框架',
          harnessDetected: '已扫描到',
          harnessNotDetected: '未找到 CLI',
          harnessAgentCount: '{count} 个专家在用',
          harnessCreateAgent: '创建专家',
          harnessNoHarnesses: '还没有智能体运行框架。先扫描，或点「添加智能体运行框架」手动建一个。',
          harnessRescan: '扫描',
          harnessAdd: '添加智能体运行框架',
          harnessAddTitle: '添加智能体运行框架',
          harnessAddCustomAcp: '自定义 ACP',
          harnessAddName: '名称',
          harnessAddNamePlaceholder: '给这个智能体运行框架起个名字',
          harnessAddConfirm: '添加',
          harnessAddNameRequired: '请填写名称',
          harnessAddHint: '厂商自带的 AI 由扫描自动识别，不用在这里添加；这里填的是你自己的 ACP 启动命令。',
          harnessAddSuccess: '智能体运行框架已添加',
          harnessAddSuccessWithAgent: '智能体运行框架已添加，并创建了默认专家「{name}」',
          harnessRescanCreatedAgents: '已为新的智能体运行框架创建默认专家：{names}',
          harnessAddFailed: '添加失败',
          agentInstall: '安装',
          agentReinstall: '重装/升级',
          agentReinstallHint: '重装或升级已安装的 CLI',
          agentInstallable: '可安装',
          agentInstallHint: '安装命令在运行 ClawBench 的服务器上运行',
          agentRescanning: '扫描中...',
          agentRescanSuccess: '重新扫描完成',
          agentRescanFailed: '重新扫描失败',
          agentReorderFailed: '排序失败',
          agentCreateAcpCommand: 'ACP 启动命令',
          agentCreateAcpCommandPlaceholder: '例如：trae acp',
          agentCreateAcpInvalidCommand: 'Invalid ACP command',
        },
      },
      common: { cancel: '取消' },
    },
  },
})

// ── Mocks ────────────────────────────────────────────────────────

const mockHarnesses = ref<any[]>([])
const mockLoadHarnesses = vi.fn()
const mockRescanHarnesses = vi.fn()
const mockCreateHarness = vi.fn()

vi.mock('@/composables/useHarnesses', () => ({
  useHarnesses: () => ({
    harnesses: mockHarnesses,
    loadHarnesses: (...a: unknown[]) => mockLoadHarnesses(...a),
    rescanHarnesses: (...a: unknown[]) => mockRescanHarnesses(...a),
    createHarness: (...a: unknown[]) => mockCreateHarness(...a),
    patchHarness: vi.fn(),
    deleteHarness: vi.fn(),
    refreshHarnessModels: vi.fn(),
  }),
}))

const mockCatalog = ref<any[]>([])
vi.mock('@/composables/useBackendCatalog', () => ({
  useBackendCatalog: () => ({
    backends: mockCatalog,
    loading: ref(false),
    load: vi.fn().mockResolvedValue(mockCatalog.value),
  }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: (...a: unknown[]) => mockToastShow(...a) }),
}))

// 环境变量那一行读/写服务端配置（shell_env.inherit）。
const mockSetServerValue = vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [], warnings: [] })
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: (key: string) => (key === 'shell_env.inherit' ? true : undefined),
    setServerValue: (...a: unknown[]) => mockSetServerValue(...a),
  }),
}))

// The page now also renders SettingsItem for the environment switch, which
// pulls its own icon set: spread the real module so only the rows this suite
// asserts on are replaced.
vi.mock('lucide-vue-next', async (importOriginal) => ({
  ...await importOriginal<Record<string, unknown>>(),
  Plus: { name: 'Plus', template: '<span class="icon-plus" />' },
  RefreshCw: { name: 'RefreshCw', template: '<span class="icon-refresh" />' },
  Search: { name: 'Search', template: '<span class="icon-search" />' },
  X: { name: 'X', template: '<span class="icon-x" />' },
}))

vi.mock('@/components/common/AgentIcon.vue', () => ({
  default: { name: 'AgentIcon', template: '<span class="agent-icon-stub" />' },
}))

vi.mock('@/components/AgentInstallDialog.vue', () => ({
  default: {
    name: 'AgentInstallDialog',
    props: ['backendId', 'backendName', 'installCmd'],
    emits: ['close', 'installed'],
    template: '<div class="mock-install-dialog" :data-backend="backendId" />',
  },
}))

function mountIndex() {
  // The "add harness" dialog teleports to <body>; stubbing teleport keeps it
  // inside the wrapper so its fields can be driven in place.
  return mount(SettingsHarnessesIndex, {
    global: { plugins: [i18n], stubs: { teleport: true } },
  })
}

describe('SettingsHarnessesIndex', () => {
  beforeEach(() => {
    mockHarnesses.value = []
    mockCatalog.value = []
    mockLoadHarnesses.mockReset().mockResolvedValue(undefined)
    mockRescanHarnesses.mockReset().mockResolvedValue([])
    mockToastShow.mockReset()
    mockCreateHarness.mockReset()
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  describe('search', () => {
    it('narrows the harness rows by name and vendor label', async () => {
      mockHarnesses.value = [
        { id: 'h1', vendor: 'claude', name: 'Claude Code', detected: true, agentCount: 1 },
        { id: 'h2', vendor: 'codex', name: 'Codex CLI', detected: true, agentCount: 2 },
      ]
      mockCatalog.value = []
      const wrapper = mountIndex()
      await flushPromises()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'codex'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-harnesses-index__row').map(r => r.attributes('data-harness'))).toEqual(['h2'])
    })

    it('shows a no-match message when nothing matches', async () => {
      mockHarnesses.value = [
        { id: 'h1', vendor: 'claude', name: 'Claude Code', detected: true, agentCount: 1 },
      ]
      mockCatalog.value = []
      const wrapper = mountIndex()
      await flushPromises()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'zzz'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-harnesses-index__row')).toHaveLength(0)
      expect(wrapper.find('.settings-harnesses-index__empty').text()).toContain('没有匹配「zzz」的智能体运行框架')
    })

    it('narrows the installable card too', async () => {
      mockHarnesses.value = []
      mockCatalog.value = [
        { id: 'claude', name: 'Claude', specialty: 'Claude CLI', install_cmd: 'npm i -g claude' },
        { id: 'codex', name: 'Codex', specialty: 'Codex CLI', install_cmd: 'npm i -g codex' },
      ]
      const wrapper = mountIndex()
      await flushPromises()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'codex'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-harnesses-index__install-row').map(r => r.attributes('data-backend'))).toEqual(['codex'])
    })

    it('hides the installable card entirely when nothing matches', async () => {
      mockHarnesses.value = []
      mockCatalog.value = [
        { id: 'claude', name: 'Claude', specialty: 'Claude CLI', install_cmd: 'npm i -g claude' },
      ]
      const wrapper = mountIndex()
      await flushPromises()
      const vm = wrapper.vm as any
      vm.$.setupState.query = 'zzz'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('.settings-harnesses-index__install-row')).toHaveLength(0)
    })
  })

  it('loads the harness list on mount', () => {
    mountIndex()
    expect(mockLoadHarnesses).toHaveBeenCalledWith(true)
  })

  it('renders an empty state when there are no harnesses', () => {
    const wrapper = mountIndex()
    expect(wrapper.text()).toContain('还没有智能体运行框架')
  })

  it('renders one row per harness instance, with the agent count', () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 2 },
      { id: 'codebuddy', vendor: 'codebuddy', name: 'CodeBuddy', detected: true, agentCount: 1 },
    ]
    const wrapper = mountIndex()

    const rows = wrapper.findAll('.settings-harnesses-index__row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Claude')
    expect(rows[0].text()).toContain('2 个专家在用')
    expect(rows[1].text()).toContain('CodeBuddy')
  })

  // A hand-added harness belongs to NO vendor: custom-acp is an internal marker
  // and must not leak. The vendor label is no longer shown on the row, so the
  // mapping is asserted directly.
  it('labels a hand-added harness as 自定义 ACP rather than custom-acp', () => {
    mockHarnesses.value = [
      { id: 'custom-acp-1', vendor: 'custom-acp', name: 'My Agent', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    expect((wrapper.vm as any).vendorName('custom-acp')).toBe('自定义 ACP')
    expect(wrapper.find('.settings-harnesses-index__row').text()).not.toContain('custom-acp')
  })

  it('titles the list 已扫描到 and shows no per-row detected label', () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    expect(wrapper.find('.settings-card__header-title').text()).toContain('已扫描到')
    expect(wrapper.find('.settings-harnesses-index__row').text()).not.toContain('已扫描到')
  })

  it('marks an undetected harness and disables its create-agent button', () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: false, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    const row = wrapper.find('.settings-harnesses-index__row')
    expect(row.text()).toContain('未找到 CLI')
    const btn = wrapper.find('[data-create-agent="claude"]')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('disabled')).toBeDefined()
  })

  it('emits createAgent with the harness id from the row button', async () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    await wrapper.find('[data-create-agent="claude"]').trigger('click')
    expect(wrapper.emitted('createAgent')).toEqual([['claude']])
  })

  it('emits open with the harness id when the row body is clicked', async () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    await wrapper.find('.settings-harnesses-index__left').trigger('click')
    expect(wrapper.emitted('open')).toEqual([['claude']])
  })

  it('rescans through the composable', async () => {
    const wrapper = mountIndex()
    await wrapper.find('[data-action="harness-rescan"]').trigger('click')
    await flushPromises()
    expect(mockRescanHarnesses).toHaveBeenCalled()
  })

  // A scan that inserted a new harness also created its default agent: the
  // toast names the agent so the user knows where the new expert came from.
  it('names the default agent created by a rescan', async () => {
    mockRescanHarnesses.mockResolvedValue([{ id: 'agent-1', name: 'Claude Code' }])
    const wrapper = mountIndex()
    await wrapper.find('[data-action="harness-rescan"]').trigger('click')
    await flushPromises()
    expect(mockToastShow).toHaveBeenCalledWith(
      '已为新的智能体运行框架创建默认专家：Claude Code',
      expect.anything(),
    )
  })

  // A hand-added harness is a command of your own: no vendor picker (the scan
  // already owns one row per vendor whose CLI is installed).
  it('adds a harness through the dialog form', async () => {
    mockCreateHarness.mockResolvedValue({ id: 'custom-acp-1', vendor: 'custom-acp', name: 'My Agent' })
    const wrapper = mountIndex()

    await wrapper.find('[data-action="harness-add"]').trigger('click')
    expect(wrapper.find('[data-field="vendor"]').exists()).toBe(false)

    await wrapper.find('[data-field="name"]').setValue('My Agent')
    await wrapper.find('[data-field="command"]').setValue('my-agent acp')
    await wrapper.find('[data-action="harness-add-confirm"]').trigger('click')
    await flushPromises()

    expect(mockCreateHarness).toHaveBeenCalledWith({
      name: 'My Agent',
      acp_command: 'my-agent acp',
    })
  })

  it('names the default agent created with a hand-added harness', async () => {
    mockCreateHarness.mockResolvedValue({
      harness: { id: 'custom-acp-1', vendor: 'custom-acp', name: 'My Agent' },
      agent: { id: 'agent-1', name: 'My Agent' },
    })
    const wrapper = mountIndex()

    await wrapper.find('[data-action="harness-add"]').trigger('click')
    await wrapper.find('[data-field="name"]').setValue('My Agent')
    await wrapper.find('[data-field="command"]').setValue('my-agent acp')
    await wrapper.find('[data-action="harness-add-confirm"]').trigger('click')
    await flushPromises()

    expect(mockToastShow).toHaveBeenCalledWith(
      '智能体运行框架已添加，并创建了默认专家「My Agent」',
      expect.anything(),
    )
  })

  it('refuses to add without a name', async () => {
    const wrapper = mountIndex()

    await wrapper.find('[data-action="harness-add"]').trigger('click')
    await wrapper.find('[data-field="command"]').setValue('my-agent acp')
    await wrapper.find('[data-action="harness-add-confirm"]').trigger('click')
    await flushPromises()

    expect(mockCreateHarness).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('请填写名称')
  })

  // Without a command the harness has nothing to run: it would have no vendor
  // spec to fall back on either.
  it('refuses to add without a command', async () => {
    const wrapper = mountIndex()

    await wrapper.find('[data-action="harness-add"]').trigger('click')
    await wrapper.find('[data-field="name"]').setValue('My Agent')
    await wrapper.find('[data-action="harness-add-confirm"]').trigger('click')
    await flushPromises()

    expect(mockCreateHarness).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Invalid ACP command')
  })

  it('lists only vendors without a harness row in the install card', () => {
    mockCatalog.value = [
      { id: 'claude', name: 'Claude', specialty: 'Coding', default_cmd: 'claude', install_cmd: 'npm i -g claude' },
      { id: 'kimi', name: 'Kimi', specialty: 'Chat', default_cmd: 'kimi', install_cmd: 'npm i -g kimi' },
      { id: 'builtin', name: 'ClawBench Agent', specialty: '', default_cmd: '' },
    ]
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    const installRows = wrapper.findAll('.settings-harnesses-index__install-row')
    expect(installRows.map(r => r.attributes('data-backend'))).toEqual(['kimi'])
    expect(installRows[0].find('.settings-harnesses-index__install-btn').text()).toBe('安装')
  })

  it('hides the install card once every installable vendor has a harness row', () => {
    mockCatalog.value = [
      { id: 'claude', name: 'Claude', specialty: 'Coding', default_cmd: 'claude', install_cmd: 'npm i -g claude' },
    ]
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    expect(wrapper.findAll('.settings-harnesses-index__install-row')).toHaveLength(0)
  })

  it('labels a detected row reinstall and an undetected row install', () => {
    mockCatalog.value = [
      { id: 'claude', name: 'Claude', specialty: 'Coding', default_cmd: 'claude', install_cmd: 'npm i -g claude' },
      { id: 'kimi', name: 'Kimi', specialty: 'Chat', default_cmd: 'kimi', install_cmd: 'npm i -g kimi' },
    ]
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0 },
      { id: 'kimi', vendor: 'kimi', name: 'Kimi', detected: false, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    expect(wrapper.find('[data-install-harness="claude"]').text()).toBe('重装/升级')
    expect(wrapper.find('[data-install-harness="kimi"]').text()).toBe('安装')
  })

  it('offers no install button on a hand-added custom-acp row', () => {
    mockCatalog.value = [
      { id: 'claude', name: 'Claude', specialty: 'Coding', default_cmd: 'claude', install_cmd: 'npm i -g claude' },
    ]
    mockHarnesses.value = [
      { id: 'custom-acp-1', vendor: 'custom-acp', name: 'My Agent', detected: true, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    expect(wrapper.find('[data-install-harness="custom-acp-1"]').exists()).toBe(false)
  })

  it('opens the install dialog from a row install button', async () => {
    mockCatalog.value = [
      { id: 'claude', name: 'Claude', specialty: 'Coding', default_cmd: 'claude', install_cmd: 'npm i -g claude' },
    ]
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: false, agentCount: 0 },
    ]
    const wrapper = mountIndex()

    await wrapper.find('[data-install-harness="claude"]').trigger('click')
    expect(wrapper.find('.mock-install-dialog').attributes('data-backend')).toBe('claude')
  })

  describe('智能体运行框架的环境变量', () => {
    it('shows the global shell_env.inherit switch in a card at the bottom', async () => {
      const wrapper = mountIndex()
      await flushPromises()
      expect(wrapper.find('[data-settings-key="shell_env.inherit"]').exists()).toBe(true)
      // 卡片排在最后：列表、可安装、操作按钮之后。
      const cards = wrapper.findAll('.settings-card')
      expect(cards[cards.length - 1].find('[data-settings-key="shell_env.inherit"]').exists()).toBe(true)
    })

    it('writes the value back through the server config', async () => {
      const wrapper = mountIndex()
      await flushPromises()
      const row = wrapper.find('[data-settings-key="shell_env.inherit"]')
      await row.find('input[type="checkbox"]').setValue(false)
      await flushPromises()
      expect(mockSetServerValue).toHaveBeenCalledWith('shell_env.inherit', false)
    })

    it('hides the card when a search filter matches no env row', async () => {
      const wrapper = mount(SettingsHarnessesIndex, {
        props: { searchKeys: ['other.key'], searchQuery: 'zzz' },
        global: { plugins: [i18n], stubs: { teleport: true } },
      })
      await flushPromises()
      expect(wrapper.find('[data-settings-key="shell_env.inherit"]').exists()).toBe(false)
    })
  })
})
