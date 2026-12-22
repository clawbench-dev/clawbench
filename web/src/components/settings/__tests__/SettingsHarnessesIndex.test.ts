import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, ref } from 'vue'
import SettingsHarnessesIndex from '@/components/settings/SettingsHarnessesIndex.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          harnessListTitle: 'Harness',
          harnessDetected: '已扫描到',
          harnessNotDetected: '未找到 CLI',
          harnessAgentCount: '{count} 个智能体在用',
          harnessCreateAgent: '创建智能体',
          harnessNoHarnesses: '还没有 Harness。先扫描，或点「添加 Harness」手动建一个。',
          harnessRescan: '扫描',
          harnessAdd: '添加 Harness',
          harnessAddTitle: '添加 Harness',
          harnessAddCustomAcp: '自定义 ACP',
          harnessAddName: '名称',
          harnessAddNamePlaceholder: '给这个 Harness 起个名字',
          harnessAddConfirm: '添加',
          harnessAddNameRequired: '请填写名称',
          harnessAddHint: '厂商自带的 AI 由扫描自动识别，不用在这里添加；这里填的是你自己的 ACP 启动命令。',
          harnessAddSuccess: 'Harness 已添加',
          harnessAddFailed: '添加失败',
          harnessDragHandle: '拖动排序',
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
const mockReorderHarnesses = vi.fn().mockResolvedValue(undefined)

vi.mock('@/composables/useHarnesses', () => ({
  useHarnesses: () => ({
    harnesses: mockHarnesses,
    loadHarnesses: (...a: unknown[]) => mockLoadHarnesses(...a),
    rescanHarnesses: (...a: unknown[]) => mockRescanHarnesses(...a),
    createHarness: (...a: unknown[]) => mockCreateHarness(...a),
    patchHarness: vi.fn(),
    deleteHarness: vi.fn(),
    reorderHarnesses: (...a: unknown[]) => mockReorderHarnesses(...a),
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

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: vi.fn() }),
}))

vi.mock('vue-draggable-plus', () => ({
  VueDraggable: defineComponent({
    name: 'VueDraggable',
    props: ['modelValue', 'handle'],
    emits: ['update:modelValue', 'end'],
    template: `<div class="vdp-stub"><slot /></div>`,
  }),
}))

vi.mock('lucide-vue-next', () => ({
  GripVertical: { name: 'GripVertical', template: '<span class="icon-grip" />' },
  Plus: { name: 'Plus', template: '<span class="icon-plus" />' },
  RefreshCw: { name: 'RefreshCw', template: '<span class="icon-refresh" />' },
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
    mockRescanHarnesses.mockReset().mockResolvedValue(undefined)
    mockCreateHarness.mockReset()
    mockReorderHarnesses.mockReset().mockResolvedValue(undefined)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('loads the harness list on mount', () => {
    mountIndex()
    expect(mockLoadHarnesses).toHaveBeenCalledWith(true)
  })

  it('renders an empty state when there are no harnesses', () => {
    const wrapper = mountIndex()
    expect(wrapper.text()).toContain('还没有 Harness')
  })

  it('renders one row per harness instance, with the agent count', () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 2, sortOrder: 0 },
      { id: 'codebuddy', vendor: 'codebuddy', name: 'CodeBuddy', detected: true, agentCount: 1, sortOrder: 1 },
    ]
    const wrapper = mountIndex()

    const rows = wrapper.findAll('.settings-harnesses-index__row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Claude')
    expect(rows[0].text()).toContain('2 个智能体在用')
    expect(rows[1].text()).toContain('CodeBuddy')
  })

  // A hand-added harness belongs to NO vendor: custom-acp is an internal marker
  // and must not leak as the vendor name in the list.
  it('labels a hand-added harness as 自定义 ACP rather than custom-acp', () => {
    mockHarnesses.value = [
      { id: 'custom-acp-1', vendor: 'custom-acp', name: 'My Agent', detected: true, agentCount: 0, sortOrder: 0 },
    ]
    const wrapper = mountIndex()

    const row = wrapper.find('.settings-harnesses-index__row')
    expect(row.text()).toContain('自定义 ACP')
    expect(row.text()).not.toContain('custom-acp')
  })

  it('marks an undetected harness and disables its create-agent button', () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: false, agentCount: 0, sortOrder: 0 },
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
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0, sortOrder: 0 },
    ]
    const wrapper = mountIndex()

    await wrapper.find('[data-create-agent="claude"]').trigger('click')
    expect(wrapper.emitted('createAgent')).toEqual([['claude']])
  })

  it('emits open with the harness id when the row body is clicked', async () => {
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0, sortOrder: 0 },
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
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0, sortOrder: 0 },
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
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0, sortOrder: 0 },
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
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: true, agentCount: 0, sortOrder: 0 },
      { id: 'kimi', vendor: 'kimi', name: 'Kimi', detected: false, agentCount: 0, sortOrder: 1 },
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
      { id: 'custom-acp-1', vendor: 'custom-acp', name: 'My Agent', detected: true, agentCount: 0, sortOrder: 0 },
    ]
    const wrapper = mountIndex()

    expect(wrapper.find('[data-install-harness="custom-acp-1"]').exists()).toBe(false)
  })

  it('opens the install dialog from a row install button', async () => {
    mockCatalog.value = [
      { id: 'claude', name: 'Claude', specialty: 'Coding', default_cmd: 'claude', install_cmd: 'npm i -g claude' },
    ]
    mockHarnesses.value = [
      { id: 'claude', vendor: 'claude', name: 'Claude', detected: false, agentCount: 0, sortOrder: 0 },
    ]
    const wrapper = mountIndex()

    await wrapper.find('[data-install-harness="claude"]').trigger('click')
    expect(wrapper.find('.mock-install-dialog').attributes('data-backend')).toBe('claude')
  })
})
