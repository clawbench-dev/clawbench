import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { h, ref } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, render: () => h('span', { class: `icon-${name}` }) })
  const names = ['ListTodo', 'Plus', 'Search', 'X', 'Check', 'MessageSquare', 'Pencil', 'Trash2', 'Folder', 'Globe']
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
function mountPanel() {
  const w = mount(TodoPanel, { global: { plugins: [i18n] } })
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

  it('shows the empty state when there are no todos', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.todo-empty').text()).toContain('未完成')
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
})
