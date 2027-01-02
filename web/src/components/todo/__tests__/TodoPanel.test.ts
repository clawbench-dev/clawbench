import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { h, ref } from 'vue'
import { bumpDataRevision, resetDataRevisionForTest } from '@/composables/useDataRevision'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, render: () => h('span', { class: `icon-${name}` }) })
  const names = ['ListTodo', 'Plus', 'Search', 'X', 'Check', 'CircleCheck', 'MessageSquare', 'Pencil', 'Trash2', 'Folder', 'Globe', 'Calendar', 'ChevronDown']
  return Object.fromEntries(names.map((n) => [n, stub(n)]))
})

const items = ref<unknown[]>([])
const loading = ref(false)
const error = ref('')
const filterStatus = ref<'open' | 'done'>('open')
const searchQuery = ref('')
const filterCreatedBy = ref<'' | 'manual' | 'ai_auto' | 'ai_assisted'>('')
const filterScope = ref<'' | 'project' | 'global'>('')
const sortBy = ref<'created_desc' | 'due_asc'>('created_desc')
const mockLoadTodos = vi.fn()
const mockLoadOpenCount = vi.fn()
const mockCreate = vi.fn().mockResolvedValue(undefined)
const mockPatch = vi.fn().mockResolvedValue(undefined)
const mockDelete = vi.fn().mockResolvedValue(undefined)
const mockClearDone = vi.fn().mockResolvedValue(2)
const mockSetStatus = vi.fn()
const mockSetSearch = vi.fn()
const mockSetCreatedBy = vi.fn()
const mockSetScope = vi.fn()
const mockSetSort = vi.fn()
const mockToastShow = vi.fn()
const mockConfirm = vi.fn().mockResolvedValue(true)
const mockOpenComposer = vi.fn()

vi.mock('@/composables/useTodos', () => ({
  useTodos: () => ({
    items, loading, error, filterStatus, searchQuery, filterCreatedBy, filterScope, sortBy,
    loadTodos: mockLoadTodos,
    loadOpenCount: mockLoadOpenCount, createTodo: mockCreate, patchTodo: mockPatch,
    deleteTodo: mockDelete, clearDone: mockClearDone, setStatus: mockSetStatus, setSearch: mockSetSearch,
    setCreatedBy: mockSetCreatedBy, setScope: mockSetScope, setSort: mockSetSort,
  }),
  takeTodoFocus: () => null,
  todoPanelMounted: () => {},
  todoPanelUnmounted: () => {},
}))

vi.mock('@/composables/useWideScreenLayout', () => ({
  useWideScreenLayout: () => ({ isWideScreen: ref(true) }),
}))
vi.mock('@/composables/useQuoteQuestion', () => ({
  useQuoteQuestion: () => ({ openComposer: mockOpenComposer }),
}))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: mockConfirm }) }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))
vi.mock('@/composables/useMarkdownRenderer', () => ({
  // 用可辨认的标记模拟 Markdown 渲染，测试只关心「渲染结果被放到 v-html 里」。
  renderMarkdownHtml: (s: string) => `<h2>md</h2><p>${s}</p>`,
}))
vi.mock('@/components/common/RefreshButton.vue', () => ({
  default: { name: 'RefreshButton', template: '<button class="refresh-stub" />', props: ['loading', 'disabled'] },
}))
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: { name: 'BottomSheet', template: '<div class="sheet-stub"><slot /><slot name="footer" /></div>', props: ['open', 'title', 'auto'] },
}))
vi.mock('@/components/common/PanelSkeleton.vue', () => ({
  default: { name: 'PanelSkeleton', template: '<div class="skeleton-stub" />', props: ['variant', 'rows', 'meta', 'label'] },
}))
vi.mock('@/components/common/ActionBar.vue', () => ({
  default: { name: 'ActionBar', template: '<div class="action-bar"><slot /></div>' },
}))
vi.mock('@/utils/quoteDrag', () => ({
  startQuoteDrag: vi.fn(() => true),
  todoDragPayload: (t: { id: number; title?: string }) => ({ text: '', filePath: t.title || `#${t.id}`, language: 'todo', startLine: 0, endLine: 0, sourceKind: 'selection', locators: { todo: String(t.id) } }),
}))
vi.mock('@/utils/attachDrag', () => ({ cleanupDragGhost: vi.fn() }))
vi.mock('@/components/common/ScopeBadge.vue', () => ({
  default: {
    name: 'ScopeBadge',
    template: `<button class="scope-badge-stub" :data-scope="scope" :disabled="disabled" @click="$emit('click', $event)">{{ scope }}</button>`,
    props: ['scope', 'hint', 'interactive', 'disabled'],
    emits: ['click'],
  },
}))
vi.mock('@/stores/app', () => ({ store: { state: { projectRoot: '/proj' } } }))
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({
  default: {
    name: 'TaskScriptEditor',
    template: '<div class="tse-stub" :data-language="language" :data-has-wrap="wrap === \'\' ? \'yes\' : \'no\'" :data-placeholder="placeholder" :data-value="modelValue" />',
    props: ['modelValue', 'language', 'wrap', 'placeholder'],
  },
}))

import TodoPanel from '@/components/todo/TodoPanel.vue'


const i18n = createI18n({ legacy: false, locale: 'zh', messages: { en, zh } })

const todo = (over: Record<string, unknown> = {}) => ({
  id: 1,
  projectId: 1,
  projectPath: '/proj',
  projectName: 'proj',
  title: '清掉旧产物',
  detail: '## 步骤\n\n- 先确认引用',
  status: 'open',
  dueDate: '',
  createdBy: 'manual',
  scope: 'project',
  createdAt: '2026-12-25T10:00:00Z',
  updatedAt: '2026-12-25T10:00:00Z',
  doneAt: '',
  ...over,
})

const mounted: Array<{ unmount: () => void }> = []
function mountPanel(props: Record<string, unknown> = {}) {
  const w = mount(TodoPanel, { props, global: { plugins: [i18n] } })
  mounted.push(w)
  return w
}
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
})

describe('TodoPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockConfirm.mockResolvedValue(true)
    items.value = []
    loading.value = false
    error.value = ''
    filterStatus.value = 'open'
    searchQuery.value = ''
    filterCreatedBy.value = ''
    filterScope.value = ''
    sortBy.value = 'created_desc'
  })

  it('collapses the detail to a one-line ellipsis preview until the row is expanded', async () => {
    items.value = [todo()]
    const w = mountPanel()
    await flushPromises()
    // 收起时只有纯文本预览（没有 Markdown 的 HTML），CSS 负责截成省略号。
    expect(w.find('.todo-detail').exists()).toBe(false)
    const preview = w.find('.todo-detail-preview')
    expect(preview.exists()).toBe(true)
    expect(preview.text()).not.toContain('##')
    expect(preview.text()).toContain('先确认引用')

    await w.find('.todo-title').trigger('click')
    const detail = w.find('.todo-detail')
    expect(detail.exists()).toBe(true)
    expect(detail.html()).toContain('<h2>md</h2>')
    expect(detail.html()).toContain('先确认引用')
    expect(w.find('.todo-detail-preview').exists()).toBe(false)
  })

  it('keeps each card at its natural height so the list can scroll (flex-shrink: 0)', () => {
    // .todo-list 是纵向 flex + overflow-y: auto；卡片若可收缩（默认 flex-shrink: 1）
    // 又带 overflow: hidden，会被压成零高、整列塞进一屏、滚不动。
    const src = readFileSync(join(__dirname, '..', 'TodoPanel.vue'), 'utf8')
    const rowBlock = src.slice(src.indexOf('.todo-row {'))
    expect(rowBlock.slice(0, rowBlock.indexOf('}'))).toContain('flex-shrink: 0')
  })

  it('puts the due pill in the title row and the created date in the footer', async () => {
    items.value = [todo({ dueDate: '2026-12-20' })]
    const w = mountPanel()
    await flushPromises()
    // 截止胶囊在标题行里（跟着标题走），不在正文下面那串灰字里。
    const due = w.find('.todo-title-row .todo-due')
    expect(due.exists()).toBe(true)
    expect(due.text()).toContain('12-20')
    expect(due.classes()).toContain('overdue')
    // 创建日期在工具区（细线下面的 footer）里，带「创建」字样。
    expect(w.find('.todo-footer .todo-created').exists()).toBe(true)
    expect(w.find('.todo-footer .todo-created').text()).toContain('创建')
    expect(w.find('.todo-meta').exists()).toBe(false)
    // 工具区跟内容区是同一张卡里的上下两块（细线通栏的前提）。
    expect(w.find('.todo-row > .todo-top').exists()).toBe(true)
    expect(w.find('.todo-row > .todo-footer').exists()).toBe(true)
  })

  it('shows 今天 for a todo due today and omits the pill when there is no due date', async () => {
    const now = new Date()
    const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
    items.value = [todo({ id: 1, dueDate: today }), todo({ id: 2, title: '没截止日', dueDate: '' })]
    const w = mountPanel()
    await flushPromises()
    const pills = w.findAll('.todo-due')
    expect(pills).toHaveLength(1)
    expect(pills[0].text()).toContain('今天')
    expect(pills[0].classes()).toContain('today')
  })

  it('toggles the scope badge and patches scope', async () => {
    items.value = [todo()]
    const w = mountPanel()
    await flushPromises()
    const badge = w.find('.scope-badge-stub')
    expect(badge.attributes('data-scope')).toBe('project')
    await badge.trigger('click')
    await flushPromises()
    expect(mockPatch).toHaveBeenCalledWith(1, { scope: 'global' })

    items.value = [todo({ scope: 'global' })]
    const w2 = mountPanel()
    await flushPromises()
    expect(w2.find('.scope-badge-stub').attributes('data-scope')).toBe('global')
    await w2.find('.scope-badge-stub').trigger('click')
    await flushPromises()
    expect(mockPatch).toHaveBeenLastCalledWith(1, { scope: 'project' })
  })

  it('offers no project filter in the header', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.menu-select-stub').exists()).toBe(false)
    expect(w.find('.todo-filters').text()).not.toContain('全部项目')
  })

  it('shows the shared empty state with a create button when there are no todos', async () => {
    const w = mountPanel()
    await flushPromises()
    const empty = w.find('.empty-state')
    expect(empty.exists()).toBe(true)
    expect(empty.text()).toContain('还没有待办')
    await w.find('[data-action="todo-empty-create"]').trigger('click')
    expect(w.find('#todo-title-input').exists()).toBe(true)
  })

  it('uses the shared empty state for the done tab and for an empty search', async () => {
    filterStatus.value = 'done'
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.empty-state').text()).toContain('还没有已完成的待办')
    expect(w.find('[data-action="todo-empty-create"]').exists()).toBe(false)
    w.unmount()

    searchQuery.value = '不存在'
    const w2 = mountPanel()
    await flushPromises()
    expect(w2.find('.empty-state').text()).toContain('没有匹配的待办')
  })

  it('refetches when a turn ends while the tab is open, and stays quiet when closed', async () => {
    resetDataRevisionForTest()
    const w = mountPanel({ active: true })
    await flushPromises()
    mockLoadTodos.mockClear()

    bumpDataRevision('project')
    await flushPromises()
    expect(mockLoadTodos).toHaveBeenCalledTimes(1)
    w.unmount()

    const w2 = mountPanel({ active: false })
    await flushPromises()
    mockLoadTodos.mockClear()
    bumpDataRevision('project')
    await flushPromises()
    expect(mockLoadTodos).not.toHaveBeenCalled()
    void w2
  })

  it('shows the error message instead of pretending the list is empty', async () => {
    error.value = '待办功能已关闭'
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.todo-error').text()).toContain('待办功能已关闭')
  })

  it('highlights the search term in the title and disables the status segments', async () => {
    items.value = [todo({ title: '把构建脚本清掉' })]
    searchQuery.value = '构建'
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.todo-title').html()).toContain('<mark>构建</mark>')
    const segButtons = w.findAll('.todo-seg button')
    expect(segButtons.every((b) => b.attributes('disabled') !== undefined)).toBe(true)
    expect(w.find('.todo-search-hint').exists()).toBe(true)
  })

  it('highlights an escaped entity without breaking it', async () => {
    items.value = [todo({ title: 'a & b' })]
    searchQuery.value = '&'
    const w = mountPanel()
    await flushPromises()
    const html = w.find('.todo-title').html()
    expect(html).toContain('&amp;')
    expect(html).toContain('<mark>&amp;</mark>')
  })

  it('a deep link found only under the other status retries and expands', async () => {
    // 当前分段是「已完成」，目标待办是未完成：换成另一个状态再查一次。
    items.value = []
    filterStatus.value = 'done'
    const w = mountPanel()
    await flushPromises()
    mockLoadTodos.mockClear()
    window.dispatchEvent(new CustomEvent('clawbench-todo-focus', { detail: { todoId: 7 } }))
    await flushPromises()
    expect(filterStatus.value).toBe('open')
    expect(mockLoadTodos).toHaveBeenCalled()
    void w
  })

  it('toggling the checkbox patches status', async () => {
    items.value = [todo()]
    const w = mountPanel()
    await flushPromises()
    await w.find('.todo-check').trigger('click')
    expect(mockPatch).toHaveBeenCalledWith(1, { status: 'done' })
  })

  it('delete asks for confirmation first', async () => {
    items.value = [todo()]
    mockConfirm.mockResolvedValueOnce(false)
    const w = mountPanel()
    await flushPromises()
    await w.find('.todo-actions .icon-btn.danger').trigger('click')
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalled()
    expect(mockDelete).not.toHaveBeenCalled()

    mockConfirm.mockResolvedValueOnce(true)
    await w.find('.todo-actions .icon-btn.danger').trigger('click')
    await flushPromises()
    expect(mockDelete).toHaveBeenCalledWith(1)
  })

  it('the quote button opens the quote composer with the todo payload', async () => {
    items.value = [todo()]
    const w = mountPanel()
    await flushPromises()
    await w.find('.todo-actions .icon-btn').trigger('click')
    expect(mockOpenComposer).toHaveBeenCalledWith(expect.objectContaining({
      quote: expect.objectContaining({ language: 'todo', locators: { todo: '1' } }),
      label: '清掉旧产物',
    }))
  })

  it('submitting the editor creates a todo from the sheet footer', async () => {
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="new"]').trigger('click')
    await w.find('#todo-title-input').setValue('新待办')
    // 取消/保存都在 BottomSheet 的 footer 里（跟其它弹窗同一套 .fbtn），不在正文里。
    expect(w.find('.todo-editor [data-action="todo-save"]').exists()).toBe(false)
    await w.find('[data-action="todo-save"]').trigger('click')
    await flushPromises()
    expect(mockCreate).toHaveBeenCalledWith({ title: '新待办', detail: '', dueDate: '', scope: 'project' })
  })

  it('shows the scope badge in the editor and saves the chosen scope', async () => {
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="new"]').trigger('click')
    const badge = w.find('[data-role="todo-form-scope-toggle"]')
    expect(badge.exists()).toBe(true)
    expect(badge.attributes('data-scope')).toBe('project')
    await badge.trigger('click')
    expect(w.find('[data-role="todo-form-scope-toggle"]').attributes('data-scope')).toBe('global')
    await w.find('#todo-title-input').setValue('全局待办')
    await w.find('[data-action="todo-save"]').trigger('click')
    await flushPromises()
    expect(mockCreate).toHaveBeenCalledWith({ title: '全局待办', detail: '', dueDate: '', scope: 'global' })

    // 编辑时预填当前作用域，改了随保存一起 PATCH。
    items.value = [todo({ scope: 'global' })]
    const w2 = mountPanel()
    await flushPromises()
    await w2.find('.todo-actions .icon-btn:nth-child(2)').trigger('click')
    expect(w2.find('[data-role="todo-form-scope-toggle"]').attributes('data-scope')).toBe('global')
    await w2.find('[data-role="todo-form-scope-toggle"]').trigger('click')
    await w2.find('[data-action="todo-save"]').trigger('click')
    await flushPromises()
    expect(mockPatch).toHaveBeenLastCalledWith(1, expect.objectContaining({ scope: 'project' }))
  })

  it('picking a due date and saving keeps it in the PATCH', async () => {
    items.value = [todo()]
    const w = mountPanel()
    await flushPromises()
    await w.find('.todo-actions .icon-btn:nth-child(2)').trigger('click')
    await flushPromises()
    const field = w.find('#todo-due-input')
    await field.trigger('click')
    await flushPromises()
    const day = document.body.querySelector<HTMLButtonElement>('.u431-d:not(:disabled)')!
    day.click()
    await flushPromises()
    // 直接点「保存」（不点弹层里的确定）也要把刚选的日子带上。
    const save = w.find('[data-action="todo-save"]')
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await save.trigger('click')
    await flushPromises()
    expect(mockPatch).toHaveBeenCalledWith(1, expect.objectContaining({ dueDate: day.dataset.date }))
  })

  it('shows the created-by tag on each card and wires the three filter selects', async () => {
    items.value = [todo({ id: 1, createdBy: 'manual' }), todo({ id: 2, createdBy: 'ai_auto' }), todo({ id: 3, createdBy: 'ai_assisted' })]
    const w = mountPanel()
    await flushPromises()
    const tags = w.findAll('.todo-footer .todo-created-by')
    expect(tags.map((t) => t.classes().find((c) => c.startsWith('is-')))).toEqual(['is-manual', 'is-ai_auto', 'is-ai_assisted'])
    expect(tags[1].text()).toBe('AI 主动')

    // 三枚下拉：来源 / 归属 / 排序；选中后走对应的 setter。
    const createdBy = w.find('[data-role="todo-filter-created-by"]')
    const scope = w.find('[data-role="todo-filter-scope"]')
    const sort = w.find('[data-role="todo-sort"]')
    expect(createdBy.exists() && scope.exists() && sort.exists()).toBe(true)
    await w.find('[data-role="todo-filter-created-by"] .menu-select').trigger('click')
    await flushPromises()
    const pick = Array.from(document.body.querySelectorAll('button')).find((b) => b.textContent?.includes('AI 协助')) as HTMLButtonElement
    expect(pick).toBeTruthy()
    pick.click()
    await flushPromises()
    expect(mockSetCreatedBy).toHaveBeenCalledWith('ai_assisted')
  })

  it('edits the detail in a Markdown-highlighted editor instead of a plain textarea', async () => {
    items.value = [todo()]
    const w = mountPanel()
    await flushPromises()
    await w.find('.todo-actions .icon-btn').trigger('click') // quote
    await w.find('.todo-actions .icon-btn:nth-child(2)').trigger('click') // edit
    await flushPromises()
    expect(w.find('.todo-editor textarea').exists()).toBe(false)
    const editor = w.find('.todo-detail-editor .tse-stub')
    expect(editor.exists()).toBe(true)
    expect(editor.attributes('data-language')).toBe('markdown')
    expect(editor.attributes('data-has-wrap')).toBe('yes')
    expect(editor.attributes('data-value')).toBe('## 步骤\n\n- 先确认引用')
  })

  it('shows the clear-completed button only on the done tab and confirms before clearing', async () => {
    items.value = [todo({ id: 1, status: 'done' })]
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-action="todo-clear-done"]').exists()).toBe(false)

    filterStatus.value = 'done'
    await flushPromises()
    const btn = w.find('[data-action="todo-clear-done"]')
    expect(btn.exists()).toBe(true)

    mockConfirm.mockResolvedValueOnce(false)
    await btn.trigger('click')
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalled()
    expect(mockClearDone).not.toHaveBeenCalled()

    mockConfirm.mockResolvedValueOnce(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockClearDone).toHaveBeenCalled()
  })

  it('hides the clear-completed button under the global scope filter and while searching', async () => {
    filterStatus.value = 'done'
    items.value = [todo({ id: 1, status: 'done' })]
    filterScope.value = 'global'
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-action="todo-clear-done"]').exists()).toBe(false)

    filterScope.value = ''
    searchQuery.value = '构建'
    await flushPromises()
    expect(w.find('[data-action="todo-clear-done"]').exists()).toBe(false)
  })

  it('shows how many todos were cleared in the success toast', async () => {
    filterStatus.value = 'done'
    items.value = [todo({ id: 1, status: 'done' })]
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="todo-clear-done"]').trigger('click')
    await flushPromises()
    expect(mockToastShow).toHaveBeenCalledWith('已清空 2 条已完成待办', expect.objectContaining({ type: 'success' }))
  })

  it('opens only one confirm dialog on a double click', async () => {
    filterStatus.value = 'done'
    items.value = [todo({ id: 1, status: 'done' })]
    let release: (v: boolean) => void = () => {}
    mockConfirm.mockReturnValueOnce(new Promise((r) => { release = r }))
    const w = mountPanel()
    await flushPromises()
    const btn = w.find('[data-action="todo-clear-done"]')
    await btn.trigger('click')
    await btn.trigger('click')
    expect(mockConfirm).toHaveBeenCalledTimes(1)
    release(false)
    await flushPromises()
  })
})
