import { ref } from 'vue'
import { apiGet, apiPost, apiPatch, apiDelete } from '@/utils/api'
import { store } from '@/stores/app'
import { appLog } from '@/utils/appLog'

const TAG = 'UseTodos'

export type TodoCreatedBy = 'manual' | 'ai_auto' | 'ai_assisted'
export type TodoSort = 'created_desc' | 'due_asc'
/** 作用域筛选：'' = 不限，project / global。 */
export type TodoScopeFilter = '' | 'project' | 'global'

export interface TodoItem {
  id: number
  projectId: number
  projectPath: string
  projectName: string
  title: string
  detail: string
  status: 'open' | 'done'
  dueDate: string
  /** 创建类型：manual（用户手动）/ ai_auto（AI 主动）/ ai_assisted（AI 协助）。 */
  createdBy: TodoCreatedBy
  /** 作用域：project（只属于当前项目）/ global（所有项目都能看到）。 */
  scope: 'project' | 'global'
  createdAt: string
  updatedAt: string
  doneAt: string
}

const items = ref<TodoItem[]>([])
const openCount = ref(0)
const loading = ref(false)
const error = ref('')

/** 状态筛选与搜索词（项目范围跟着当前项目走，没有项目筛选）。 */
const filterStatus = ref<'open' | 'done'>('open')
const searchQuery = ref('')
/** 创建类型筛选：'' = 不限。 */
const filterCreatedBy = ref<'' | TodoCreatedBy>('')
/** 作用域筛选：'' = 不限。 */
const filterScope = ref<TodoScopeFilter>('')
/** 排序：默认创建时间新→旧；可选截止日期近→远。 */
const sortBy = ref<TodoSort>('created_desc')

let loadSeq = 0

interface TodosResponse {
  items?: TodoItem[]
  openCount?: number
}

// 深链（引用卡「跳转到来源」/ 通知）要展开的待办 id。页签是懒挂载的，冷跳时
// 面板还没挂上监听，所以先停在这里等 onMounted 取走（照 useMailOpen 的做法）。
// 面板已经在挂着时走事件路径，不再 park——否则那个 id 会留到下次重建时
// 被当成新的跳转请求消费掉。
let pendingFocusId: number | null = null
let mountedPanels = 0

export function todoPanelMounted(): void {
  mountedPanels++
}

export function todoPanelUnmounted(): void {
  if (mountedPanels > 0) mountedPanels--
}

export function parkTodoFocus(todoId: number): void {
  if (todoId > 0 && mountedPanels === 0) pendingFocusId = todoId
}

export function takeTodoFocus(): number | null {
  const id = pendingFocusId
  pendingFocusId = null
  return id
}

/** 测试用：清空模块状态。 */
export function _resetTodosForTest(): void {
  items.value = []
  openCount.value = 0
  loading.value = false
  error.value = ''
  filterStatus.value = 'open'
  searchQuery.value = ''
  filterCreatedBy.value = ''
  filterScope.value = ''
  sortBy.value = 'created_desc'
  loadSeq = 0
  pendingFocusId = null
  mountedPanels = 0
}

export function useTodos() {
  async function load() {
    const seq = ++loadSeq
    loading.value = true
    error.value = ''
    try {
      const params = new URLSearchParams()
      const project = store.state.projectRoot
      if (project) params.set('project', project)
      const q = searchQuery.value.trim()
      if (q) {
        params.set('q', q)
      } else {
        params.set('status', filterStatus.value)
      }
      if (filterCreatedBy.value) params.set('createdBy', filterCreatedBy.value)
      if (filterScope.value) params.set('scope', filterScope.value)
      if (sortBy.value !== 'created_desc') params.set('sort', sortBy.value)
      const qs = params.toString()
      const data = await apiGet<TodosResponse>(`/api/todos${qs ? '?' + qs : ''}`)
      if (seq !== loadSeq) return
      items.value = data.items ?? []
      // 角标口径是「当前项目的未完成数」：只有当前列表正是「当前项目 + 未完成」
      // 时响应里的 openCount 才是那个数；其它筛选下另外去拉一次（见 loadOpenCount）。
      if (project && !q && filterStatus.value === 'open') {
        openCount.value = data.openCount ?? 0
        store.state.todoOpenCount = openCount.value
      }
    } catch (err) {
      if (seq !== loadSeq) return
      appLog.w(TAG, 'load failed', err)
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      if (seq === loadSeq) loading.value = false
    }
  }

  /** 只刷页签角标：当前项目的未完成条数（含全局待办）。 */
  async function loadOpenCount() {
    try {
      const project = store.state.projectRoot
      if (!project) {
        store.state.todoOpenCount = 0
        return
      }
      const data = await apiGet<TodosResponse>(`/api/todos?project=${encodeURIComponent(project)}&status=open`)
      store.state.todoOpenCount = data.openCount ?? 0
    } catch (err) {
      appLog.w(TAG, 'loadOpenCount failed', err)
    }
  }

  async function createTodo(payload: { title: string; detail?: string; dueDate?: string; scope?: 'project' | 'global' }) {
    await apiPost('/api/todos', payload)
    await Promise.all([load(), loadOpenCount()])
  }

  async function patchTodo(id: number, patch: Partial<Pick<TodoItem, 'title' | 'detail' | 'status' | 'dueDate' | 'scope'>>) {
    await apiPatch(`/api/todos/${id}`, patch)
    await Promise.all([load(), loadOpenCount()])
  }

  async function deleteTodo(id: number) {
    await apiDelete(`/api/todos/${id}`)
    await Promise.all([load(), loadOpenCount()])
  }

  /** 清空当前项目下的已完成待办（全局待办不动），返回删除条数。 */
  async function clearDone(): Promise<number> {
    const data = await apiPost<{ removed?: number }>('/api/todos/clear-done', {})
    await Promise.all([load(), loadOpenCount()])
    return data.removed ?? 0
  }

  function setStatus(status: 'open' | 'done') {
    filterStatus.value = status
    void load()
  }

  function setSearch(q: string) {
    searchQuery.value = q
    void load()
  }

  function setCreatedBy(v: '' | TodoCreatedBy) {
    filterCreatedBy.value = v
    void load()
  }

  function setScope(v: TodoScopeFilter) {
    filterScope.value = v
    void load()
  }

  function setSort(v: TodoSort) {
    sortBy.value = v
    void load()
  }

  return {
    items,
    openCount,
    loading,
    error,
    filterStatus,
    searchQuery,
    filterCreatedBy,
    filterScope,
    sortBy,
    loadTodos: load,
    loadOpenCount,
    createTodo,
    patchTodo,
    deleteTodo,
    clearDone,
    setStatus,
    setSearch,
    setCreatedBy,
    setScope,
    setSort,
  }
}
