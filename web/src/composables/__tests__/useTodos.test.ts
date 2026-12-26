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

import { useTodos, _resetTodosForTest, parkTodoFocus, takeTodoFocus, todoPanelMounted, todoPanelUnmounted, ALL_PROJECTS } from '@/composables/useTodos'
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
  sourceSessionId: '',
  sourceMessageId: 0,
  sourceAgentId: '',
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

  it('loads the current project by default and writes the badge', async () => {
    mockGet.mockResolvedValue({ items: [todo(1)], openCount: 3 })
    const c = useTodos()
    c.filterProject.value = '/proj'
    await c.loadTodos()

    expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&status=open')
    expect(c.items.value.map((i) => i.id)).toEqual([1])
    expect(store.state.todoOpenCount).toBe(3)
  })

  it('does not let a non-current-project view overwrite the badge', async () => {
    mockGet.mockResolvedValue({ items: [todo(1)], openCount: 99 })
    const c = useTodos()
    c.filterProject.value = ALL_PROJECTS
    await c.loadTodos()
    expect(store.state.todoOpenCount).toBe(0)

    c.filterProject.value = '/proj'
    c.filterStatus.value = 'done'
    await c.loadTodos()
    expect(store.state.todoOpenCount).toBe(0)
  })

  it('search sends q and drops status', async () => {
    mockGet.mockResolvedValue({ items: [], openCount: 0 })
    const c = useTodos()
    c.filterProject.value = '/proj'
    c.setSearch('构建')
    await vi.waitFor(() => expect(mockGet).toHaveBeenCalledWith('/api/todos?project=%2Fproj&q=%E6%9E%84%E5%BB%BA'))
  })

  it('a slow earlier response cannot clobber a newer one', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    mockGet
      .mockReturnValueOnce(new Promise((r) => { resolveFirst = r }))
      .mockResolvedValueOnce({ items: [todo(2)], openCount: 1 })
    const c = useTodos()
    c.filterProject.value = '/proj'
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
    c.filterProject.value = '/proj'
    await c.loadTodos()
    mockGet.mockRejectedValueOnce(new Error('the todo list is disabled'))
    await c.loadTodos()
    expect(c.error.value).toBe('the todo list is disabled')
    expect(c.items.value.map((i) => i.id)).toEqual([1])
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
    c.filterProject.value = '/proj'

    await c.createTodo({ title: 'x' })
    expect(mockPost).toHaveBeenCalledWith('/api/todos', { title: 'x' })
    await c.patchTodo(5, { status: 'done' })
    expect(mockPatch).toHaveBeenCalledWith('/api/todos/5', { status: 'done' })
    await c.deleteTodo(5)
    expect(mockDelete).toHaveBeenCalledWith('/api/todos/5')
    expect(mockGet.mock.calls.length).toBeGreaterThanOrEqual(6)
  })
})

describe('followProjectRoot', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    _resetTodosForTest()
    store.state.projectRoot = '/proj'
  })

  it('follows the current project until the user picks a filter', () => {
    const c = useTodos()
    c.filterProject.value = '/proj'
    expect(c.followProjectRoot('/other')).toBe(true)
    expect(c.filterProject.value).toBe('/other')

    // 用户手动选过之后就不再自动切。
    c.setProject(ALL_PROJECTS)
    expect(c.followProjectRoot('/third')).toBe(false)
    expect(c.filterProject.value).toBe(ALL_PROJECTS)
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
