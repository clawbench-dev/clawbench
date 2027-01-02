import { describe, expect, it, vi, beforeEach } from 'vitest'

const mockGet = vi.fn()
const mockPost = vi.fn()
const mockPatch = vi.fn()
const mockDelete = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...a: unknown[]) => mockGet(...a),
  apiPost: (...a: unknown[]) => mockPost(...a),
  apiPatch: (...a: unknown[]) => mockPatch(...a),
  apiDelete: (...a: unknown[]) => mockDelete(...a),
}))

vi.mock('@/stores/app', () => ({
  store: { state: { projectRoot: '/proj', todoOpenCount: 0 } },
}))

import { useTodos, _resetTodosForTest, parkTodoFocus, takeTodoFocus, todoPanelMounted, todoPanelUnmounted } from '@/composables/useTodos'
import { store } from '@/stores/app'

const todo = (id: number, over: Record<string, unknown> = {}) => ({
  id,
  projectId: 1,
  projectPath: '/proj',
  projectName: 'proj',
  title: `待办 ${id}`,
  detail: '',
  status: 'open',
  dueDate: '',
  createdBy: 'manual',
  scope: 'project',
  createdAt: '2026-12-25T10:00:00Z',
  updatedAt: '2026-12-25T10:00:00Z',
  doneAt: '',
  ...over,
})

describe('useTodos', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    _resetTodosForTest()
    store.state.projectRoot = '/proj'
    store.state.todoOpenCount = 0
  })

  it('loads the current project and writes the badge', async () => {
    mockGet.mockResolvedValue({ items: [todo(1)], openCount: 3 })
    const c = useTodos()
    await c.loadTodos()

    expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&status=open')
    expect(c.items.value.map((i) => i.id)).toEqual([1])
    expect(store.state.todoOpenCount).toBe(3)
  })

  it('does not overwrite the badge when the list is filtered by status or search', async () => {
    mockGet.mockResolvedValue({ items: [todo(1)], openCount: 99 })
    const c = useTodos()
    c.filterStatus.value = 'done'
    await c.loadTodos()
    expect(store.state.todoOpenCount).toBe(0)

    c.filterStatus.value = 'open'
    c.searchQuery.value = '构建'
    await c.loadTodos()
    expect(store.state.todoOpenCount).toBe(0)
  })

  it('does not write the badge while no project is selected', async () => {
    store.state.projectRoot = ''
    mockGet.mockResolvedValue({ items: [], openCount: 5 })
    const c = useTodos()
    await c.loadTodos()
    expect(mockGet).toHaveBeenCalledWith('/api/todos?status=open')
    expect(store.state.todoOpenCount).toBe(0)
  })

  it('search sends q and drops status', async () => {
    mockGet.mockResolvedValue({ items: [], openCount: 0 })
    const c = useTodos()
    c.setSearch('构建')
    await vi.waitFor(() => expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&q=%E6%9E%84%E5%BB%BA'))
  })

  it('a slow earlier response cannot clobber a newer one', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    mockGet
      .mockReturnValueOnce(new Promise((r) => { resolveFirst = r }))
      .mockResolvedValueOnce({ items: [todo(2)], openCount: 1 })
    const c = useTodos()
    const first = c.loadTodos()
    const second = c.loadTodos()
    await second
    resolveFirst({ items: [todo(1)], openCount: 5 })
    await first
    expect(c.items.value.map((i) => i.id)).toEqual([2])
  })

  it('keeps the previous list on error and exposes the message', async () => {
    mockGet.mockResolvedValueOnce({ items: [todo(1)], openCount: 1 })
    const c = useTodos()
    await c.loadTodos()
    mockGet.mockRejectedValueOnce(new Error('the todo list is disabled'))
    await c.loadTodos()
    expect(c.error.value).toBe('the todo list is disabled')
    expect(c.items.value.map((i) => i.id)).toEqual([1])
  })

  it('sends createdBy / scope / sort filters and reloads on change', async () => {
    mockGet.mockResolvedValue({ items: [], openCount: 0 })
    const c = useTodos()
    c.setCreatedBy('ai_auto')
    await vi.waitFor(() => expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&status=open&createdBy=ai_auto'))
    c.setScope('global')
    await vi.waitFor(() => expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&status=open&createdBy=ai_auto&scope=global'))
    c.setSort('due_asc')
    await vi.waitFor(() => expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&status=open&createdBy=ai_auto&scope=global&sort=due_asc'))
    // 默认排序不往 query 里塞 sort。
    c.setSort('created_desc')
    await vi.waitFor(() => expect(mockGet).toHaveBeenLastCalledWith('/api/todos?project=%2Fproj&status=open&createdBy=ai_auto&scope=global'))
  })

  it('loadOpenCount only asks for the current project', async () => {
    mockGet.mockResolvedValue({ items: [], openCount: 4 })
    const c = useTodos()
    await c.loadOpenCount()
    expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&status=open')
    expect(store.state.todoOpenCount).toBe(4)
  })

  it('create/patch/delete refresh both the list and the badge', async () => {
    mockPost.mockResolvedValue({ ok: true })
    mockPatch.mockResolvedValue({ ok: true })
    mockDelete.mockResolvedValue({ ok: true })
    mockGet.mockResolvedValue({ items: [], openCount: 0 })
    const c = useTodos()

    await c.createTodo({ title: 'x' })
    expect(mockPost).toHaveBeenCalledWith('/api/todos', { title: 'x' })
    await c.patchTodo(5, { status: 'done' })
    expect(mockPatch).toHaveBeenCalledWith('/api/todos/5', { status: 'done' })
    await c.patchTodo(5, { scope: 'global' })
    expect(mockPatch).toHaveBeenCalledWith('/api/todos/5', { scope: 'global' })
    await c.deleteTodo(5)
    expect(mockDelete).toHaveBeenCalledWith('/api/todos/5')
    expect(mockGet.mock.calls.length).toBeGreaterThanOrEqual(8)
  })
})

describe('parkTodoFocus', () => {
  beforeEach(() => _resetTodosForTest())

  it('consumes the parked id exactly once', () => {
    parkTodoFocus(9)
    expect(takeTodoFocus()).toBe(9)
    expect(takeTodoFocus()).toBeNull()
  })

  it('does not park while a panel is mounted (the event path handles it)', () => {
    todoPanelMounted()
    parkTodoFocus(9)
    expect(takeTodoFocus()).toBeNull()
    todoPanelUnmounted()
    parkTodoFocus(9)
    expect(takeTodoFocus()).toBe(9)
  })
})

describe('useTodos clearDone', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    _resetTodosForTest()
    store.state.projectRoot = '/proj'
  })

  it('posts to clear-done and reloads the list, returning the removed count', async () => {
    mockPost.mockResolvedValue({ ok: true, removed: 3 })
    mockGet.mockResolvedValue({ items: [], openCount: 0 })
    const c = useTodos()
    const removed = await c.clearDone()
    expect(mockPost).toHaveBeenCalledWith('/api/todos/clear-done', {})
    expect(removed).toBe(3)
    expect(mockGet).toHaveBeenCalled()
  })
})
