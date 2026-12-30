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

function menuItems(): HTMLElement[] {
  return Array.from(document.body.querySelectorAll('.context-menu-item')) as HTMLElement[]
}

function menuItem(key: string): HTMLElement {
  return menuItems().find((el) => el.textContent?.includes(key)) as HTMLElement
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

  it('duplicates and deletes from the card context menu', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    mockDuplicateWorkflow.mockResolvedValue(summary({ id: 'wf-copy', name: 'Copy' }))
    mockDeleteWorkflow.mockResolvedValue(undefined)
    const wrapper = mountList(document.body)
    await flushPromises()

    await wrapper.find('.workflow-card-more').trigger('click')
    await nextTick()
    expect(menuItems().some((el) => el.textContent?.includes('workflow.list.duplicate'))).toBe(true)
    menuItem('workflow.list.duplicate').click()
    await flushPromises()
    expect(mockDuplicateWorkflow).toHaveBeenCalledWith('wf-1', expect.any(String))
    expect(wrapper.findAll('.workflow-card')).toHaveLength(2)

    await wrapper.findAll('.workflow-card-more')[1].trigger('click')
    await nextTick()
    menuItem('common.delete').click()
    await flushPromises()
    // 删除确认走全站统一的确认对话框（useDialog.confirm），不再自建模态框。
    expect(mockConfirm).toHaveBeenCalled()
    expect(mockDeleteWorkflow).toHaveBeenCalledWith('wf-1')
    expect(wrapper.findAll('.workflow-card')).toHaveLength(1)
  })

  it('clamps the card menu inside the viewport when the ⋮ sits at the right edge', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    const wrapper = mountList(document.body)
    await flushPromises()

    const origW = window.innerWidth
    const origH = window.innerHeight
    const origOW = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth')
    const origOH = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
    Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 844, configurable: true })
    Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { value: 140, configurable: true })
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { value: 120, configurable: true })
    try {
      const btn = wrapper.find('.workflow-card-more').element as HTMLElement
      // The ⋮ button of a card on a 390px phone sits at the panel's right edge.
      btn.getBoundingClientRect = () => ({
        right: 380, bottom: 800, left: 360, top: 780, width: 20, height: 20, x: 360, y: 780, toJSON: () => ({}),
      }) as DOMRect
      await wrapper.find('.workflow-card-more').trigger('click')
      await nextTick()
      await nextTick()

      const menu = document.body.querySelector('.context-menu.visible') as HTMLElement
      expect(menu).toBeTruthy()
      const left = parseFloat(menu.style.left)
      const top = parseFloat(menu.style.top)
      expect(left).toBeLessThanOrEqual(390 - 140 - 8)
      expect(top).toBeLessThanOrEqual(844 - 120 - 8)
      expect(left).toBeGreaterThanOrEqual(8)
      expect(top).toBeGreaterThanOrEqual(8)
    } finally {
      Object.defineProperty(window, 'innerWidth', { value: origW, configurable: true })
      Object.defineProperty(window, 'innerHeight', { value: origH, configurable: true })
      if (origOW) Object.defineProperty(HTMLElement.prototype, 'offsetWidth', origOW)
      if (origOH) Object.defineProperty(HTMLElement.prototype, 'offsetHeight', origOH)
    }
  })

  it('renames through the dialog prompt and reloads via exposed method', async () => {
    mockListWorkflows.mockResolvedValue([summary()])
    mockPrompt.mockResolvedValue('Renamed flow')
    mockRenameWorkflow.mockResolvedValue(undefined)
    const wrapper = mountList(document.body)
    await flushPromises()

    await wrapper.find('.workflow-card-more').trigger('click')
    await nextTick()
    menuItem('common.rename').click()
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
