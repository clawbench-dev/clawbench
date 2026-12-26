<template>
  <div class="todo-panel">
    <ActionBar class="list-header" mode="menu" size="header" v-tip>
      <div class="todo-breadcrumb">
        <span class="panel-header-icon" aria-hidden="true"><ListTodo :size="16" /></span>
        <span>{{ t('nav.todos') }}</span>
      </div>
      <RefreshButton :size="16" class="header-btn" :loading="loading" :disabled="loading" :title="t('todo.refresh')" @click="refresh" />
      <button class="header-btn" :title="t('todo.new')" :aria-label="t('todo.new')" data-action="new" @click="openCreate">
        <Plus :size="16" />
      </button>
    </ActionBar>

    <div class="todo-filters">
      <MenuSelect
        :model-value="projectValue"
        :options="projectOptions"
        :menu-width="300"
        app-surface
        :menu-title="t('todo.projectFilter')"
        @update:model-value="onProjectChange"
      >
        <template #options>
          <button
            type="button"
            class="app-menu-item"
            :class="{ active: projectValue === ALL_PROJECTS }"
            :title="t('todo.allProjects')"
            @click="onProjectChange(ALL_PROJECTS)"
          >
            <Layers :size="14" class="item-icon" />
            <span class="item-label">{{ t('todo.allProjects') }}</span>
          </button>
          <div class="menu-divider"></div>
          <button
            v-for="item in projectMenuItems"
            :key="item.value"
            type="button"
            class="app-menu-item app-menu-item--stacked"
            :class="{ active: projectValue === item.value }"
            :title="item.path"
            @click="onProjectChange(item.value)"
          >
            <Folder :size="14" class="item-icon" />
            <span class="item-body">
              <span class="item-name">{{ item.name }}</span>
              <span class="item-path">{{ item.path }}</span>
            </span>
          </button>
        </template>
      </MenuSelect>

      <div class="todo-search">
        <Search :size="14" class="todo-search-icon" />
        <input
          v-model="searchInput"
          type="text"
          class="todo-search-input"
          :placeholder="t('todo.searchPlaceholder')"
          @input="onSearchInput"
        >
        <button v-if="searchInput" type="button" class="todo-search-clear" :title="t('todo.searchClear')" @click="clearSearch">
          <X :size="12" />
        </button>
      </div>

      <div class="todo-seg" :class="{ disabled: !!searchInput.trim() }">
        <button type="button" :class="{ on: filterStatus === 'open' }" :disabled="!!searchInput.trim()" @click="onStatusChange('open')">
          {{ t('todo.statusOpen') }}
        </button>
        <button type="button" :class="{ on: filterStatus === 'done' }" :disabled="!!searchInput.trim()" @click="onStatusChange('done')">
          {{ t('todo.statusDone') }}
        </button>
      </div>
      <span v-if="searchInput.trim()" class="todo-search-hint">{{ t('todo.searchHint') }}</span>
    </div>

    <div class="todo-list">
      <div v-if="loading && items.length === 0" class="todo-empty">{{ t('todo.loading') }}</div>
      <div v-else-if="items.length === 0" class="todo-empty">
        {{ searchInput.trim() ? t('todo.noSearchResult', { q: searchInput.trim() }) : (filterStatus === 'open' ? t('todo.emptyOpen') : t('todo.emptyDone')) }}
      </div>
      <div
        v-for="todo in items"
        :key="todo.id"
        class="todo-row"
        :class="{ done: todo.status === 'done', expanded: expanded.has(todo.id) }"
        :draggable="isWideScreen"
        @dragstart="onDragStart(todo, $event)"
        @dragend="cleanupDragGhost()"
      >
        <button
          type="button"
          class="todo-check"
          :title="todo.status === 'open' ? t('todo.markDone') : t('todo.markOpen')"
          @click.stop="toggleStatus(todo)"
        >
          <Check v-if="todo.status === 'done'" :size="11" />
        </button>
        <div class="todo-body">
          <div class="todo-title" @click="toggleExpand(todo.id)">{{ todo.title }}</div>
          <!-- 说明按 Markdown 渲染（跟 forge 正文同一套 renderMarkdownHtml）。 -->
          <div v-if="todo.detail" class="todo-detail markdown-body" v-html="renderedDetail(todo.detail)"></div>
          <div class="todo-meta">
            <span v-if="filterProject === ALL_PROJECTS" class="todo-proj"><Folder :size="12" />{{ todo.projectName || todo.projectPath }}</span>
            <span v-if="todo.dueDate" class="todo-due" :class="dueClass(todo)">{{ t('todo.due', { date: dueLabel(todo.dueDate) }) }}</span>
            <span v-if="todo.sourceSessionId" class="todo-source">
              <button type="button" class="todo-link" @click.stop="openSource(todo)">{{ t('todo.sourceSession') }} ›</button>
            </span>
            <span>{{ todo.createdAt }}</span>
          </div>
        </div>
        <div class="todo-actions">
          <button type="button" class="icon-btn" :title="t('todo.quote')" @click.stop="quoteTodo(todo)"><MessageSquare :size="14" /></button>
          <button type="button" class="icon-btn" :title="t('todo.edit')" @click.stop="openEdit(todo)"><Pencil :size="14" /></button>
          <button type="button" class="icon-btn danger" :title="t('todo.delete')" @click.stop="onDelete(todo)"><Trash2 :size="14" /></button>
        </div>
      </div>
    </div>

    <!-- 新建/编辑：BottomSheet（窄屏底部抽屉、宽屏自动居中模态框） -->
    <BottomSheet :open="editorOpen" auto :title="editingId ? t('todo.editTitle') : t('todo.newTitle')" @close="closeEditor">
      <div class="todo-editor">
        <label class="todo-field-label" for="todo-title-input">{{ t('todo.fieldTitle') }}</label>
        <input id="todo-title-input" v-model="form.title" type="text" class="todo-field-input" :placeholder="t('todo.titlePlaceholder')" maxlength="200">
        <label class="todo-field-label" for="todo-detail-input">{{ t('todo.fieldDetail') }}</label>
        <textarea id="todo-detail-input" v-model="form.detail" class="todo-field-textarea" :placeholder="t('todo.detailPlaceholder')" maxlength="4000"></textarea>
        <label class="todo-field-label" for="todo-due-input">{{ t('todo.fieldDue') }}</label>
        <div class="todo-due-row">
          <input id="todo-due-input" v-model="form.dueDate" type="date" class="todo-field-date">
          <button v-if="form.dueDate" type="button" class="todo-due-clear" @click="form.dueDate = ''">{{ t('todo.dueClear') }}</button>
        </div>
        <div class="todo-editor-row">
          <button type="button" class="todo-btn" @click="closeEditor">{{ t('common.cancel') }}</button>
          <button type="button" class="todo-btn primary" :disabled="saving" @click="submitEditor">{{ editingId ? t('common.save') : t('todo.add') }}</button>
        </div>
      </div>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ListTodo, Plus, Search, X, Check, MessageSquare, Pencil, Trash2, Folder, Layers } from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import MenuSelect, { type MenuSelectValue } from '@/components/common/MenuSelect.vue'
import { useTodos, ALL_PROJECTS, type TodoItem } from '@/composables/useTodos'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { startQuoteDrag, todoDragPayload } from '@/utils/quoteDrag'
import { cleanupDragGhost } from '@/utils/attachDrag'

import { appLog } from '@/utils/appLog'

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const { isWideScreen } = useWideScreenLayout()
const {
  items, loading, filterProject, filterStatus, searchQuery, projectOptions: projectList,
  loadProjects, loadTodos, createTodo, patchTodo, deleteTodo, setProject, setStatus, setSearch,
} = useTodos()

const expanded = ref(new Set<number>())
const searchInput = ref(searchQuery.value)

const projectValue = computed(() => filterProject.value || ALL_PROJECTS)
const projectMenuItems = computed(() =>
  projectList.value.map((p) => ({ value: p.path, path: p.path, name: p.path.split(/[\\/]/).filter(Boolean).pop() || p.path })),
)
const projectOptions = computed(() => [
  { value: ALL_PROJECTS, label: t('todo.allProjects') },
  ...projectMenuItems.value.map((p) => ({ value: p.value, label: p.name })),
])

function onProjectChange(v: MenuSelectValue) {
  setProject(String(v))
}
function onStatusChange(s: 'open' | 'done') {
  if (searchInput.value.trim()) return
  setStatus(s)
}
let searchTimer: ReturnType<typeof setTimeout> | null = null
function onSearchInput() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => setSearch(searchInput.value), 200)
}
function clearSearch() {
  searchInput.value = ''
  if (searchTimer) clearTimeout(searchTimer)
  setSearch('')
}

function toggleExpand(id: number) {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}

function renderedDetail(detail: string): string {
  try {
    return renderMarkdownHtml(detail)
  } catch (err) {
    appLog.w('TodoPanel', 'render detail failed', err)
    return detail
  }
}

// 截止日期：过期红、今天黄、已完成不标色。
function dueLabel(date: string): string {
  if (!date) return ''
  const today = new Date()
  const y = today.getFullYear()
  return date.slice(0, 4) === String(y) ? date.slice(5) : date
}
function dueClass(todo: TodoItem): string {
  if (todo.status !== 'open' || !todo.dueDate) return ''
  const now = new Date()
  const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
  if (todo.dueDate < today) return 'overdue'
  if (todo.dueDate === today) return 'today'
  return ''
}

async function toggleStatus(todo: TodoItem) {
  try {
    await patchTodo(todo.id, { status: todo.status === 'open' ? 'done' : 'open' })
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { icon: 'warning', type: 'error' })
  }
}

async function refresh() {
  await loadTodos()
}

// ---- 新建 / 编辑（BottomSheet） ----
const editorOpen = ref(false)
const editingId = ref<number | null>(null)
const saving = ref(false)
const form = reactive({ title: '', detail: '', dueDate: '' })

function openCreate() {
  editingId.value = null
  form.title = ''
  form.detail = ''
  form.dueDate = ''
  editorOpen.value = true
}
function openEdit(todo: TodoItem) {
  editingId.value = todo.id
  form.title = todo.title
  form.detail = todo.detail
  form.dueDate = todo.dueDate
  editorOpen.value = true
}
function closeEditor() {
  editorOpen.value = false
}
async function submitEditor() {
  const title = form.title.trim()
  if (!title) return
  saving.value = true
  try {
    if (editingId.value) {
      await patchTodo(editingId.value, { title, detail: form.detail, dueDate: form.dueDate })
    } else {
      await createTodo({ title, detail: form.detail, dueDate: form.dueDate })
    }
    editorOpen.value = false
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { icon: 'warning', type: 'error' })
  } finally {
    saving.value = false
  }
}

function confirmDelete(todo: TodoItem): Promise<boolean> {
  return dialog.confirm(t('todo.deleteConfirm', { title: todo.title }), {
    title: t('todo.deleteTitle'),
    confirmText: t('common.delete'),
    cancelText: t('common.cancel'),
    dangerous: true,
  })
}
async function onDelete(todo: TodoItem) {
  const ok = await confirmDelete(todo)
  if (!ok) return
  try {
    await deleteTodo(todo.id)
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { icon: 'warning', type: 'error' })
  }
}

function openSource(todo: TodoItem) {
  if (!todo.sourceSessionId) return
  window.dispatchEvent(new CustomEvent('clawbench-open-session', {
    detail: { sessionId: todo.sourceSessionId, messageId: todo.sourceMessageId || undefined, projectPath: todo.projectPath },
  }))
}

// ---- 拖进对话 / 引用到对话（照 TaskListPage） ----
function onDragStart(todo: TodoItem, e: DragEvent) {
  if (!startQuoteDrag(e, todoDragPayload(todo))) {
    e.preventDefault()
  }
}
const quoteQuestion = useQuoteQuestion()
function quoteTodo(todo: TodoItem) {
  const payload = todoDragPayload(todo)
  if (!payload) return
  quoteQuestion.openComposer({ quote: payload, label: payload.filePath })
}

// ---- 深链：展开指定条目 ----
function onFocusEvent(e: Event) {
  const id = Number((e as CustomEvent<{ todoId?: unknown }>).detail?.todoId)
  if (id > 0) {
    expanded.value = new Set([...expanded.value, id])
  }
}
onMounted(() => {
  window.addEventListener('clawbench-todo-focus', onFocusEvent)
  void loadProjects()
  void loadTodos()
})
onUnmounted(() => {
  window.removeEventListener('clawbench-todo-focus', onFocusEvent)
})
</script>

<style scoped>
.todo-panel { display: flex; flex-direction: column; height: 100%; }
.list-header { flex-shrink: 0; }
.todo-breadcrumb { display: flex; align-items: center; gap: 8px; font-weight: 600; }
.header-btn {
  border: none; background: transparent; color: var(--text-secondary); cursor: pointer;
  width: 28px; height: 28px; border-radius: 8px;
  display: flex; align-items: center; justify-content: center;
  transition: background .15s ease, color .15s ease;
}
.header-btn:hover { background: var(--bg-hover); color: var(--text-primary); }
.header-btn:disabled { opacity: .5; cursor: not-allowed; }
.todo-filters { display: flex; align-items: center; gap: 10px; padding: 10px 14px 6px; flex-wrap: wrap; flex-shrink: 0; }
.todo-search { position: relative; display: flex; align-items: center; flex: 0 1 260px; min-width: 150px; }
.todo-search-icon { position: absolute; left: 9px; color: var(--text-muted); pointer-events: none; }
.todo-search-input {
  width: 100%; background: var(--bg-secondary); color: var(--text-primary);
  border: 1px solid var(--border-color); border-radius: 999px;
  padding: 5px 28px 5px 28px; font-size: 12.5px; outline: none;
}
.todo-search-input:focus { border-color: var(--accent-color); }
.todo-search-clear {
  position: absolute; right: 6px; width: 18px; height: 18px; padding: 0; border: 0;
  border-radius: 50%; background: transparent; color: var(--text-muted);
  display: grid; place-items: center; cursor: pointer;
}
.todo-search-clear:hover { background: var(--bg-hover); color: var(--text-primary); }
.todo-search-hint { font-size: 12px; color: var(--text-muted); }
.todo-seg { display: inline-flex; border: 1px solid var(--border-color); border-radius: 999px; overflow: hidden; }
.todo-seg button { border: 0; background: transparent; color: var(--text-secondary); padding: 5px 12px; font-size: 12.5px; cursor: pointer; }
.todo-seg button + button { border-left: 1px solid var(--border-color); }
.todo-seg button.on { background: var(--accent-soft); color: var(--accent-color); font-weight: 600; }
.todo-seg.disabled { opacity: .45; }
.todo-seg button:disabled { cursor: default; }

.todo-list { flex: 1; overflow-y: auto; padding: 6px 14px 20px; }
.todo-empty { text-align: center; color: var(--text-muted); padding: 60px 20px; font-size: 13px; }
.todo-row {
  display: flex; gap: 10px; align-items: flex-start;
  padding: 10px 12px; border: 1px solid var(--border-color); border-radius: var(--radius);
  background: var(--bg-secondary); margin-bottom: 8px; cursor: grab;
}
.todo-row:hover { background: var(--bg-hover); }
.todo-check {
  flex: 0 0 18px; width: 18px; height: 18px; margin-top: 2px;
  border: 1.5px solid var(--text-muted); border-radius: 50%;
  display: grid; place-items: center; cursor: pointer; color: transparent;
  background: transparent; padding: 0;
}
.todo-check:hover { border-color: var(--accent-color); }
.todo-row.done .todo-check { background: var(--success); border-color: var(--success); color: #fff; }
.todo-body { flex: 1; min-width: 0; }
.todo-title { font-size: 13.5px; overflow-wrap: anywhere; cursor: pointer; }
.todo-row.done .todo-title { color: var(--text-muted); text-decoration: line-through; }
.todo-detail {
  color: var(--text-secondary); font-size: 12.5px; margin-top: 3px;
  display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden;
}
.todo-row.expanded .todo-detail { display: block; -webkit-line-clamp: unset; }
.todo-meta { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-top: 6px; font-size: 12px; color: var(--text-muted); }
.todo-proj { display: inline-flex; align-items: center; gap: 4px; }
.todo-due.overdue { color: var(--danger); font-weight: 600; }
.todo-due.today { color: #d29922; font-weight: 600; }
.todo-link { border: 0; background: transparent; color: var(--accent-color); cursor: pointer; padding: 0; font-size: 12px; }
.todo-link:hover { text-decoration: underline; }
.todo-actions { display: flex; gap: 2px; opacity: 0; transition: opacity .15s; }
.todo-row:hover .todo-actions, .todo-row:focus-within .todo-actions { opacity: 1; }
.todo-actions .icon-btn { width: 26px; height: 26px; }
.todo-actions .icon-btn.danger:hover { color: var(--danger); }

.todo-editor { padding: 0 16px 16px; }
.todo-field-label { display: block; font-size: 12.5px; color: var(--text-secondary); margin: 10px 0 5px; }
.todo-field-input, .todo-field-textarea, .todo-field-date {
  width: 100%; background: var(--bg-primary); color: var(--text-primary);
  border: 1px solid var(--border-color); border-radius: 8px; padding: 7px 10px; font-size: 13px; outline: none;
}
.todo-field-textarea { resize: vertical; min-height: 80px; }
.todo-due-row { display: flex; align-items: center; gap: 8px; }
.todo-field-date { width: auto; }
.todo-due-clear { border: 1px solid var(--border-color); background: transparent; color: var(--text-secondary); border-radius: 7px; padding: 3px 9px; font-size: 12px; cursor: pointer; }
.todo-editor-row { display: flex; gap: 8px; justify-content: flex-end; margin-top: 14px; }
.todo-btn { border: 1px solid var(--border-color); background: transparent; color: var(--text-primary); border-radius: 8px; padding: 6px 14px; font-size: 13px; cursor: pointer; }
.todo-btn.primary { border: 0; background: var(--accent-color); color: #fff; }
</style>
