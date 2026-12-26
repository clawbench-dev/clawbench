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
const filterProject = ref<string>(ALL_PROJECTS)
const filterStatus = ref<'open' | 'done'>('open')
const searchQuery = ref('')

const projectOptions = ref<{ id: number; path: string }[]>([])
let projectsLoaded = false
let loadSeq = 0

interface TodosResponse {
  items?: TodoItem[]
  openCount?: number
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
      openCount.value = data.openCount ?? 0
      store.state.todoOpenCount = openCount.value
    } catch (err) {
      if (seq !== loadSeq) return
      appLog.w(TAG, 'load failed', err)
      error.value = err instanceof Error ? err.message : String(err)
      items.value = []
    } finally {
      if (seq === loadSeq) loading.value = false
    }
  }

  async function createTodo(payload: { title: string; detail?: string; dueDate?: string }) {
    await apiPost('/api/todos', payload)
    await load()
  }

  async function patchTodo(id: number, patch: Partial<Pick<TodoItem, 'title' | 'detail' | 'status' | 'dueDate'>>) {
    await apiPatch(`/api/todos/${id}`, patch)
    await load()
  }

  async function deleteTodo(id: number) {
    await apiDelete(`/api/todos/${id}`)
    await load()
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
    filterProject.value = path
    void load()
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
    createTodo,
    patchTodo,
    deleteTodo,
    setProject,
    setStatus,
    setSearch,
  }
}
