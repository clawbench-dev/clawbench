import { ref } from 'vue'
import { apiGet, apiPost, apiPatch, apiDelete } from '@/utils/api'
import { store } from '@/stores/app'
import { appLog } from '@/utils/appLog'

const TAG = 'UseTodos'

export interface TodoItem {
  id: number
  projectId: number
  projectPath: string
  projectName: string
  title: string
  detail: string
  status: 'open' | 'done'
  dueDate: string
  sourceSessionId: string
  sourceMessageId: number
  sourceAgentId: string
  createdAt: string
  updatedAt: string
  doneAt: string
}

/** 「全部项目」的哨兵值（跟通知中心一致）。 */
export const ALL_PROJECTS = ''

const items = ref<TodoItem[]>([])
const openCount = ref(0)
const loading = ref(false)
const error = ref('')

/** 当前筛选：项目路径（空 = 全部项目）、状态（open/done）、搜索词。 */
const filterProject = ref<string>(store.state.projectRoot || ALL_PROJECTS)
/** 用户手动选过项目筛选（含「全部项目」）后，就不再跟随当前项目自动切。 */
let projectPickedByUser = false
const filterStatus = ref<'open' | 'done'>('open')
const searchQuery = ref('')

const projectOptions = ref<{ id: number; path: string }[]>([])
let projectsLoaded = false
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
  filterProject.value = ALL_PROJECTS
  filterStatus.value = 'open'
  searchQuery.value = ''
  projectOptions.value = []
  projectsLoaded = false
  loadSeq = 0
  pendingFocusId = null
  mountedPanels = 0
  projectPickedByUser = false
}

export function useTodos() {
  async function load() {
    const seq = ++loadSeq
    loading.value = true
    error.value = ''
    try {
      const params = new URLSearchParams()
      if (filterProject.value) params.set('project', filterProject.value)
      const q = searchQuery.value.trim()
      if (q) {
        params.set('q', q)
      } else {
        params.set('status', filterStatus.value)
      }
      const qs = params.toString()
      const data = await apiGet<TodosResponse>(`/api/todos${qs ? '?' + qs : ''}`)
      if (seq !== loadSeq) return
      items.value = data.items ?? []
      // 角标口径是「当前项目的未完成数」：只有当前列表正是「当前项目 + 未完成」
      // 时响应里的 openCount 才是那个数；其它筛选下另外去拉一次（见 loadOpenCount）。
      if (store.state.projectRoot && filterProject.value === store.state.projectRoot && !q && filterStatus.value === 'open') {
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

  /** 只刷页签角标：当前项目的未完成条数。 */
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

  async function createTodo(payload: { title: string; detail?: string; dueDate?: string }) {
    await apiPost('/api/todos', payload)
    await Promise.all([load(), loadOpenCount()])
  }

  async function patchTodo(id: number, patch: Partial<Pick<TodoItem, 'title' | 'detail' | 'status' | 'dueDate'>>) {
    await apiPatch(`/api/todos/${id}`, patch)
    await Promise.all([load(), loadOpenCount()])
  }

  async function deleteTodo(id: number) {
    await apiDelete(`/api/todos/${id}`)
    await Promise.all([load(), loadOpenCount()])
  }

  async function loadProjects() {
    if (projectsLoaded) return
    projectsLoaded = true
    try {
      const data = await apiGet<{ projects?: { id: number; path?: string }[] }>('/api/projects/list')
      projectOptions.value = (data.projects ?? [])
        .filter((p) => !!p.path)
        .map((p) => ({ id: p.id, path: p.path as string }))
    } catch (err) {
      appLog.w(TAG, 'loadProjects failed', err)
      projectsLoaded = false
    }
  }

  function setProject(path: string) {
    projectPickedByUser = true
    filterProject.value = path
    void load()
  }

  /** 当前项目变了：用户没手动挑过筛选时，列表跟着切到新项目。 */
  function followProjectRoot(root: string): boolean {
    if (projectPickedByUser) return false
    if (filterProject.value === root) return false
    filterProject.value = root
    return true
  }

  function setStatus(status: 'open' | 'done') {
    filterStatus.value = status
    void load()
  }

  function setSearch(q: string) {
    searchQuery.value = q
    void load()
  }

  return {
    items,
    openCount,
    loading,
    error,
    filterProject,
    filterStatus,
    searchQuery,
    projectOptions,
    loadProjects,
    loadTodos: load,
    loadOpenCount,
    createTodo,
    patchTodo,
    deleteTodo,
    setProject,
    followProjectRoot,
    setStatus,
    setSearch,
  }
}
