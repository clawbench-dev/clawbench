import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { h, ref } from 'vue'
import { bumpDataRevision, resetDataRevisionForTest } from '@/composables/useDataRevision'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, render: () => h('span', { class: `icon-${name}` }) })
  const names = ['ListTodo', 'Plus', 'Search', 'X', 'Check', 'CircleCheck', 'MessageSquare', 'Pencil', 'Trash2', 'Folder', 'Globe']
  return Object.fromEntries(names.map((n) => [n, stub(n)]))
})

const items = ref<unknown[]>([])
const loading = ref(false)
const error = ref('')
const filterStatus = ref<'open' | 'done'>('open')
const searchQuery = ref('')
const mockLoadTodos = vi.fn()
const mockLoadOpenCount = vi.fn()
const mockCreate = vi.fn().mockResolvedValue(undefined)
const mockPatch = vi.fn().mockResolvedValue(undefined)
const mockDelete = vi.fn().mockResolvedValue(undefined)
const mockSetStatus = vi.fn()
const mockSetSearch = vi.fn()
const mockToastShow = vi.fn()
const mockConfirm = vi.fn().mockResolvedValue(true)
const mockOpenComposer = vi.fn()

vi.mock('@/composables/useTodos', () => ({
  useTodos: () => ({
    items, loading, error, filterStatus, searchQuery,
    loadTodos: mockLoadTodos,
    loadOpenCount: mockLoadOpenCount, createTodo: mockCreate, patchTodo: mockPatch,
    deleteTodo: mockDelete, setStatus: mockSetStatus, setSearch: mockSetSearch,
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
  default: { name: 'BottomSheet', template: '<div class="sheet-stub"><slot /></div>', props: ['open', 'title', 'auto'] },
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

  it('submitting the editor creates a todo', async () => {
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="new"]').trigger('click')
    await w.find('#todo-title-input').setValue('新待办')
    await w.find('.todo-editor .todo-btn.primary').trigger('click')
    await flushPromises()
    expect(mockCreate).toHaveBeenCalledWith({ title: '新待办', detail: '', dueDate: '' })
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
})
