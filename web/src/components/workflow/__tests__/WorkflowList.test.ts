import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import WorkflowList from '@/components/workflow/WorkflowList.vue'
import type { WorkflowSummary } from '@/components/workflow/api'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key),
    }),
  }
})

const {
  mockListWorkflows,
  mockCreateWorkflow,
  mockDeleteWorkflow,
  mockDuplicateWorkflow,
  mockRenameWorkflow,
  mockGenerateWorkflowName,
  mockSetWorkflowScope,
  mockPrompt,
  mockConfirm,
  mockToastShow,
} = vi.hoisted(() => ({
  mockListWorkflows: vi.fn(),
  mockCreateWorkflow: vi.fn(),
  mockDeleteWorkflow: vi.fn(),
  mockDuplicateWorkflow: vi.fn(),
  mockRenameWorkflow: vi.fn(),
  mockGenerateWorkflowName: vi.fn(),
  mockSetWorkflowScope: vi.fn(),
  mockPrompt: vi.fn(),
  mockConfirm: vi.fn(),
  mockToastShow: vi.fn(),
}))

vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    listWorkflows: mockListWorkflows,
    createWorkflow: mockCreateWorkflow,
    deleteWorkflow: mockDeleteWorkflow,
    duplicateWorkflow: mockDuplicateWorkflow,
    renameWorkflow: mockRenameWorkflow,
    generateWorkflowName: mockGenerateWorkflowName,
    setWorkflowScope: mockSetWorkflowScope,
  }
})

vi.mock('@/composables/useAgents', () => ({
  // AvatarStack 直接从模块里命名导入 getAgentAvatar，因此 mock 需同时导出它。
  getAgentAvatar: () => '',
  useAgents: () => ({
    getAgent: (id: string) => (id === 'codebuddy' ? { id } : undefined),
    getAgentName: (id: string) => (id === 'codebuddy' ? 'CodeBuddy' : id),
    getAgentBackend: (id: string) => (id === 'codebuddy' ? 'codebuddy' : ''),
    defaultAgentId: ref('codebuddy'),
    selectableAgents: ref([{ id: 'codebuddy', name: 'CodeBuddy' }]),
  }),
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ prompt: mockPrompt, confirm: mockConfirm }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ serverConfig: ref({}) }),
}))

const mockOpenComposer = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useQuoteQuestion', () => ({
  useQuoteQuestion: () => ({ openComposer: mockOpenComposer }),
}))
vi.mock('@/utils/quoteDrag', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/quoteDrag')>()
  return { ...actual, startQuoteDrag: vi.fn(() => true) }
})
vi.mock('@/utils/attachDrag', () => ({ cleanupDragGhost: vi.fn() }))

function summary(overrides: Partial<WorkflowSummary> = {}): WorkflowSummary {
  return {
    id: 'wf-1',
    name: 'Review flow',
    description: 'Checks a diff',
    nodeCount: 3,
    edgeCount: 2,
    agents: ['codebuddy', 'ghost-agent'],
    scope: 'project',
    updatedAt: '2026-12-23T00:00:00Z',
    ...overrides,
  }
}

const wrappers: VueWrapper[] = []
function mountList(attachTo?: HTMLElement): VueWrapper {
  const wrapper = attachTo ? mount(WorkflowList, { attachTo }) : mount(WorkflowList)
  wrappers.push(wrapper)
  return wrapper
}

describe('WorkflowList', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockListWorkflows.mockResolvedValue([])
    mockPrompt.mockResolvedValue(null)
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  })

  it('renders the header icon, title, count and workflow cards', async () => {
    mockListWorkflows.mockResolvedValue([
      summary(),
      summary({
        id: 'wf-2',
        name: 'App flow',
        description: '',
        sourceApp: 'app-x',
        lastRun: { status: 'running', doneNodes: 1, totalNodes: 4, startedAt: '2026-12-23T00:00:00Z' },
      }),
      summary({
        id: 'wf-3',
        name: 'Failed flow',
        lastRun: { status: 'failed', doneNodes: 2, totalNodes: 2, startedAt: '2026-12-23T00:00:00Z' },
      }),
    ])
    const wrapper = mountList()
    await flushPromises()

    // 头部图标必须是 span 包着 svg（面板头部几何对齐的契约）。
    const icon = wrapper.find('.wf-list-header .panel-header-icon')
    expect(icon.exists()).toBe(true)
    expect(icon.find('svg').exists()).toBe(true)
    expect(wrapper.find('.workflow-list-title').text()).toBe('nav.workflow')
    expect(wrapper.find('.wf-list-count').text()).toContain('workflow.list.count')

    const cards = wrapper.findAll('.workflow-card')
    expect(cards).toHaveLength(3)
    expect(cards[0].find('.workflow-card-name').text()).toBe('Review flow')
    // 卡片上的智能体改成了头像堆叠（AvatarStack），名字在 title 里。
    expect(cards[0].find('.wf-fact-agents').attributes('title')).toContain('CodeBuddy')
    expect(cards[0].find('.wf-fact-agents').attributes('title')).toContain('ghost-agent')
    expect(cards[1].find('.wf-app-badge').exists()).toBe(true)
    // 运行状态不在列表卡片上显示（归档/删除会话以取消运行为准）。
    expect(cards[1].find('.workflow-card-run').exists()).toBe(false)

    await cards[0].trigger('click')
    expect(wrapper.emitted('open')).toEqual([['wf-1']])
  })

  it('shows a pending badge on incomplete flows with the first issues in its title', async () => {
    mockListWorkflows.mockResolvedValue([
      summary(),
      summary({
        id: 'wf-half',
        name: 'Half flow',
        issues: [
          { nodeId: 'n1', message: '节点「执行」还没有选择专家', kind: 'config' },
          { message: '至少需要一个入口节点', kind: 'structure' },
        ],
      }),
    ])
    const wrapper = mountList()
    await flushPromises()

    const cards = wrapper.findAll('.workflow-card')
    // 完整的流程没有徽标。
    expect(cards[0].find('[data-role="workflow-pending-badge"]').exists()).toBe(false)
    const badge = cards[1].find('[data-role="workflow-pending-badge"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toContain('workflow.list.pending')
    const title = badge.attributes('title') || ''
    expect(title).toContain('workflow.list.pendingHint')
    expect(title).toContain('还没有选择专家')
    expect(title).toContain('至少需要一个入口节点')
  })

  it('shows the empty state and creates a workflow from a template', async () => {
    mockListWorkflows.mockResolvedValue([])
    mockCreateWorkflow.mockResolvedValue(summary({ id: 'wf-new', name: 'New flow' }))
    const wrapper = mountList(document.body)
    await flushPromises()

    expect(wrapper.find('.workflow-cards').exists()).toBe(false)
    await wrapper.find('[data-action="workflow-new"]').trigger('click')
    await nextTick()
    const templateBtn = document.body.querySelector('[data-template="blank"]') as HTMLElement
    expect(templateBtn).not.toBeNull()
    templateBtn.click()
    await flushPromises()
    expect(mockCreateWorkflow).toHaveBeenCalled()
    expect(wrapper.emitted('created')).toEqual([['wf-new']])
  })

  it('refreshes the list from the header button without swapping in the skeleton', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    const wrapper = mountList()
    await flushPromises()
    expect(wrapper.findAll('.workflow-card')).toHaveLength(1)

    mockListWorkflows.mockResolvedValue([summary({ id: 'wf-2', name: 'Fresh' })])
    const btn = wrapper.find('[data-action="workflow-list-refresh"]')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('title')).toBe('common.refresh')
    await btn.trigger('click')
    await flushPromises()
    expect(mockListWorkflows).toHaveBeenCalledTimes(2)
    expect(wrapper.find('.workflow-card-name').text()).toBe('Fresh')
    expect(wrapper.find('.workflow-list-skeleton').exists()).toBe(false)
  })

  it('shows the skeleton on the first load (nothing to keep on screen)', async () => {
    let release: ((v: unknown) => void) | null = null
    mockListWorkflows.mockImplementation(() => new Promise(r => { release = r as (v: unknown) => void }))
    const wrapper = mountList()
    await nextTick()
    expect(wrapper.find('.workflow-list-skeleton').exists()).toBe(true)
    release!([summary()])
    await flushPromises()
    expect(wrapper.find('.workflow-list-skeleton').exists()).toBe(false)
    expect(wrapper.findAll('.workflow-card')).toHaveLength(1)
  })

  it('keeps the existing cards while a silent reload runs (no skeleton)', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    const wrapper = mountList()
    await flushPromises()
    expect(wrapper.findAll('.workflow-card')).toHaveLength(1)

    // The data-refresh path calls reload() → load() (not silent): with cards
    // already on screen the placeholder must not replace them.
    let release: ((v: unknown) => void) | null = null
    mockListWorkflows.mockImplementation(() => new Promise(r => { release = r as (v: unknown) => void }))
    const vm = wrapper.vm as unknown as { reload: () => Promise<void> }
    void vm.reload()
    await nextTick()
    expect(wrapper.find('.workflow-list-skeleton').exists()).toBe(false)
    expect(wrapper.findAll('.workflow-card')).toHaveLength(1)

    release!([summary({ id: 'wf-2', name: 'Fresh' })])
    await flushPromises()
    expect(wrapper.find('.workflow-list-skeleton').exists()).toBe(false)
    expect(wrapper.find('.workflow-card-name').text()).toBe('Fresh')
  })

  it('falls back to the empty state when loading fails', async () => {
    mockListWorkflows.mockRejectedValue(new Error('boom'))
    const wrapper = mountList()
    await flushPromises()
    expect(wrapper.find('.workflow-cards').exists()).toBe(false)
    // 新建按钮在共享 ActionBar 里（fceae11b6 之后 class 从 workflow-new-btn 改成 header-btn）。
    expect(wrapper.find('[data-action="workflow-new"]').exists()).toBe(true)
  })

  it('duplicates and deletes from the card footer icon buttons', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    mockDuplicateWorkflow.mockResolvedValue(summary({ id: 'wf-copy', name: 'Copy' }))
    mockDeleteWorkflow.mockResolvedValue(undefined)
    const wrapper = mountList(document.body)
    await flushPromises()

    // 卡片右上角不再有 ⋮ 菜单：操作都在卡片底部那排图标按钮上。
    expect(wrapper.find('.workflow-card-more').exists()).toBe(false)
    expect(wrapper.find('.context-menu').exists()).toBe(false)

    await wrapper.find('[data-action="workflow-duplicate"]').trigger('click')
    await flushPromises()
    expect(mockDuplicateWorkflow).toHaveBeenCalledWith('wf-1', expect.any(String))
    expect(wrapper.findAll('.workflow-card')).toHaveLength(2)

    await wrapper.findAll('[data-action="workflow-delete"]')[1].trigger('click')
    await flushPromises()
    // 删除确认走全站统一的确认对话框（useDialog.confirm），不再自建模态框。
    expect(mockConfirm).toHaveBeenCalled()
    expect(mockDeleteWorkflow).toHaveBeenCalledWith('wf-1')
    expect(wrapper.findAll('.workflow-card')).toHaveLength(1)
  })

  it('keeps the card actions in the footer as plain icon buttons with tooltips', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    const wrapper = mountList()
    await flushPromises()

    const foot = wrapper.find('.workflow-card-foot')
    expect(foot.exists()).toBe(true)
    const actions = foot.findAll('.workflow-card-actions button')
    // 引用 / 重命名 / 复制 / 删除，全是共享 .icon-btn 图标按钮，文字只进 title。
    expect(actions).toHaveLength(4)
    for (const btn of actions) {
      expect(btn.classes()).toContain('icon-btn')
      expect(btn.text()).toBe('')
      expect(btn.attributes('title')).toBeTruthy()
      expect(btn.find('svg').exists()).toBe(true)
    }
    // 删除是危险色款。
    expect(foot.find('[data-action="workflow-delete"]').classes()).toContain('icon-btn--danger')
  })

  it('hides rename and delete for app-provided (read-only) flows', async () => {
    mockListWorkflows.mockResolvedValue([summary({ sourceApp: 'app-x' })])
    const wrapper = mountList()
    await flushPromises()
    expect(wrapper.find('[data-action="workflow-rename"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-delete"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-duplicate"]').exists()).toBe(true)
  })

  it('renames through the dialog prompt and reloads via exposed method', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    mockPrompt.mockResolvedValue('Renamed flow')
    mockRenameWorkflow.mockResolvedValue(undefined)
    const wrapper = mountList(document.body)
    await flushPromises()

    await wrapper.find('[data-action="workflow-rename"]').trigger('click')
    await flushPromises()
    expect(mockRenameWorkflow).toHaveBeenCalledWith('wf-1', 'Renamed flow')
    expect(wrapper.find('.workflow-card-name').text()).toBe('Renamed flow')

    mockListWorkflows.mockResolvedValue([summary({ id: 'wf-9', name: 'Fresh' })])
    await (wrapper.vm as unknown as { reload: () => Promise<void> }).reload()
    await flushPromises()
    expect(wrapper.find('.workflow-card-name').text()).toBe('Fresh')
  })

  it('toggles the scope badge on a card and saves immediately', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    mockSetWorkflowScope.mockResolvedValue(undefined)
    const wrapper = mountList()
    await flushPromises()

    const badge = wrapper.find('[data-role="workflow-scope-toggle"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toContain('common.scopeProject')
    expect(badge.classes()).not.toContain('is-global')

    await badge.trigger('click')
    await flushPromises()
    expect(mockSetWorkflowScope).toHaveBeenCalledWith('wf-1', 'global')
    expect(wrapper.find('[data-role="workflow-scope-toggle"]').text()).toContain('common.scopeGlobal')
    expect(wrapper.find('[data-role="workflow-scope-toggle"]').classes()).toContain('is-global')
    // 点胶囊不能打开画布。
    expect(wrapper.emitted('open')).toBeUndefined()

    // 再点一次改回局部。
    await wrapper.find('[data-role="workflow-scope-toggle"]').trigger('click')
    await flushPromises()
    expect(mockSetWorkflowScope).toHaveBeenLastCalledWith('wf-1', 'project')
    expect(wrapper.find('[data-role="workflow-scope-toggle"]').text()).toContain('common.scopeProject')
  })

  it('keeps the app badge instead of a scope toggle for app-provided flows', async () => {
    mockListWorkflows.mockResolvedValue([summary({ sourceApp: 'app-x' })])
    const wrapper = mountList()
    await flushPromises()
    expect(wrapper.find('.wf-app-badge').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-scope-toggle"]').exists()).toBe(false)
  })

  it('quotes a workflow card through the shared composer with its id as locator', async () => {
    mockListWorkflows.mockResolvedValue([summary({ id: 'wf-9', name: '发布流程' })])
    const wrapper = mountList()
    await flushPromises()

    await wrapper.find('.workflow-card-quote').trigger('click')
    expect(mockOpenComposer).toHaveBeenCalledWith(expect.objectContaining({
      quote: expect.objectContaining({
        filePath: '发布流程',
        language: 'workflow',
        locators: { workflow: 'wf-9' },
      }),
      label: '发布流程',
    }))
    // 引用按钮不能顺带打开画布。
    expect(wrapper.emitted('open')).toBeUndefined()
  })

  it('starts a quote drag when a card is dragged', async () => {
    mockListWorkflows.mockResolvedValue([summary({ id: 'wf-3', name: '巡检' })])
    const wrapper = mountList()
    await flushPromises()
    const card = wrapper.find('.workflow-card')
    expect(card.classes()).toContain('draggable')
    await card.trigger('dragstart')
    const { startQuoteDrag } = await import('@/utils/quoteDrag')
    expect(startQuoteDrag).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({
      language: 'workflow',
      locators: { workflow: 'wf-3' },
    }))
  })

})
