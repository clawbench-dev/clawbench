<template>
  <div class="todo-panel">
    <div class="list-header">
      <div class="todo-breadcrumb">
        <span class="panel-header-icon" aria-hidden="true"><ListTodo :size="16" /></span>
        <span class="panel-header-title">{{ t('nav.todos') }}</span>
      </div>
      <ActionBar class="list-header-actions" mode="menu" align="end" size="header" v-tip>
        <RefreshButton :size="16" :loading="loading" :disabled="loading" :title="t('todo.refresh')" @click="refresh" />
        <button class="is-primary" :title="t('todo.new')" :aria-label="t('todo.new')" data-action="new" @click="openCreate">
          <Plus :size="16" />
        </button>
      </ActionBar>
    </div>

    <div class="todo-filters">
      <SearchInput
        v-model="searchInput"
        class="todo-search"
        :placeholder="t('todo.searchPlaceholder')"
        @update:model-value="onSearchInput"
      />

      <div class="todo-seg" :class="{ disabled: !!query.trim() }">
        <button type="button" :class="{ on: filterStatus === 'open' }" :disabled="!!query.trim()" @click="onStatusChange('open')">
          {{ t('todo.statusOpen') }}
        </button>
        <button type="button" :class="{ on: filterStatus === 'done' }" :disabled="!!query.trim()" @click="onStatusChange('done')">
          {{ t('todo.statusDone') }}
        </button>
      </div>
      <FilterSelect
        class="todo-filter-select"
        data-role="todo-filter-created-by"
        :model-value="filterCreatedBy"
        :options="createdByOptions"
        :caption="t('todo.filterCreatedBy')"
        :all-label="t('todo.filterAll')"
        all-value=""
        @update:model-value="(v) => setCreatedBy(v as '' | TodoCreatedBy)"
      />
      <FilterSelect
        class="todo-filter-select"
        data-role="todo-filter-scope"
        :model-value="filterScope"
        :options="scopeOptions"
        :caption="t('todo.scopeLabel')"
        :all-label="t('todo.filterAll')"
        all-value=""
        @update:model-value="(v) => setScope(v as TodoScopeFilter)"
      />
      <FilterSelect
        class="todo-filter-select"
        data-role="todo-sort"
        :model-value="sortBy"
        :options="sortOptions"
        :caption="t('todo.sortLabel')"
        :all-label="t('todo.sortCreatedDesc')"
        all-value="created_desc"
        @update:model-value="(v) => setSort(v as TodoSort)"
      />
      <button
        v-if="filterStatus === 'done' && !query.trim() && filterScope !== 'global'"
        type="button"
        class="fbtn fbtn-danger todo-clear-done"
        data-action="todo-clear-done"
        :disabled="clearing"
        @click="onClearDone"
      >{{ t('todo.clearDone') }}</button>
      <span v-if="query.trim()" class="todo-search-hint">{{ t('todo.searchHint') }}</span>
    </div>

    <div class="todo-list">
      <PanelSkeleton v-if="loading && items.length === 0" variant="list" :rows="6" :meta="true" :label="t('todo.loading')" />
      <div v-else-if="error" class="todo-empty todo-error">
        <span>{{ error }}</span>
        <button type="button" class="todo-link" @click="refresh">{{ t('todo.retry') }}</button>
      </div>
      <EmptyState
        v-else-if="items.length === 0 && query.trim()"
        :icon="Search"
        :title="t('todo.emptySearchTitle')"
        :desc="t('todo.noSearchResult', { q: query.trim() })"
      />
      <EmptyState
        v-else-if="items.length === 0 && filterStatus === 'open'"
        :icon="ListTodo"
        :title="t('todo.emptyOpenTitle')"
        :desc="t('todo.emptyOpen')"
      >
        <template #action>
          <button class="fbtn fbtn--lg fbtn-primary" type="button" data-action="todo-empty-create" @click="openCreate">
            <Plus :size="14" />
            <span>{{ t('todo.new') }}</span>
          </button>
        </template>
      </EmptyState>
      <EmptyState
        v-else-if="items.length === 0"
        :icon="CircleCheck"
        :title="t('todo.emptyDone')"
      />
      <div
        v-for="todo in items"
        :key="todo.id"
        class="todo-row"
        :class="{ done: todo.status === 'done', expanded: expanded.has(todo.id), draggable: isWideScreen }"
        :draggable="isWideScreen"
        @dragstart="onDragStart(todo, $event)"
        @dragend="cleanupDragGhost()"
      >
        <!-- 内容区：勾选圈 + 标题行（截止胶囊在右端）+ 说明；下面是通栏细线与工具区。 -->
        <div class="todo-top">
          <button
            type="button"
            class="todo-check"
            :title="todo.status === 'open' ? t('todo.markDone') : t('todo.markOpen')"
            @click.stop="toggleStatus(todo)"
          >
            <Check v-if="todo.status === 'done'" :size="11" />
          </button>
          <div class="todo-body">
            <div class="todo-title-row">
              <div class="todo-title" @click="toggleExpand(todo.id)" v-html="highlightText(todo.title)"></div>
              <span
                v-if="todo.dueDate"
                class="todo-due"
                :class="dueClass(todo)"
                :title="dueTitle(todo)"
              >
                <Calendar :size="11" />
                {{ dueText(todo) }}
              </span>
            </div>
            <!-- 收起时一行省略号（纯文本预览）；展开后才按 Markdown 渲染（跟 forge 正文同一套 renderMarkdownHtml）。 -->
            <template v-if="todo.detail">
              <div v-if="expanded.has(todo.id)" class="todo-detail markdown-body" v-html="renderedDetail(todo.detail)"></div>
              <div v-else class="todo-detail-preview" @click="toggleExpand(todo.id)" v-html="highlightText(previewDetail(todo.detail))"></div>
            </template>
          </div>
        </div>
        <!-- 工具区：通栏细线隔开；作用域胶囊 + 创建日期靠左，行操作按钮靠右。 -->
        <div class="todo-footer">
          <ScopeBadge
            data-role="todo-scope-toggle"
            :scope="todo.scope === 'global' ? 'global' : 'project'"
            :hint="todo.scope === 'global' ? t('todo.scopeGlobalHint') : t('todo.scopeProjectHint')"
            interactive
            :disabled="scopeBusy === todo.id"
            @click.stop="toggleScope(todo)"
          />
          <span class="todo-created-by" :class="`is-${todo.createdBy}`" :title="createdByHint(todo.createdBy)">
            {{ createdByLabel(todo.createdBy) }}
          </span>
          <span
            class="todo-created"
            :title="t('todo.createdTitle', { time: formatDateTimeWithYear(todo.createdAt) })"
          >{{ t('todo.created', { date: createdLabel(todo.createdAt) }) }}</span>
          <div class="todo-actions">
            <button type="button" class="icon-btn" :title="t('todo.quote')" @click.stop="quoteTodo(todo)"><MessageSquare :size="14" /></button>
            <button type="button" class="icon-btn" :title="t('todo.edit')" @click.stop="openEdit(todo)"><Pencil :size="14" /></button>
            <button type="button" class="icon-btn danger" :title="t('todo.delete')" @click.stop="onDelete(todo)"><Trash2 :size="14" /></button>
          </div>
        </div>
      </div>
    </div>

    <!-- 新建/编辑：BottomSheet（窄屏底部抽屉、宽屏自动居中模态框） -->
    <BottomSheet :open="editorOpen" auto :title="editingId ? t('todo.editTitle') : t('todo.newTitle')" @close="closeEditor">
      <div class="todo-editor">
        <label class="todo-field-label" for="todo-title-input">{{ t('todo.fieldTitle') }}</label>
        <input id="todo-title-input" v-model="form.title" type="text" class="form-input todo-field-input" :placeholder="t('todo.titlePlaceholder')" maxlength="200">
        <div class="todo-field-label">{{ t('todo.fieldDetail') }}</div>
        <!-- 说明按 Markdown 编辑：复用现成的 CodeMirror 编辑器（和定时任务脚本、工作流提示词同一套），
             边写边看语法高亮，代码块里也有高亮。 -->
        <div id="todo-detail-input" class="todo-detail-editor" data-role="todo-detail-editor">
          <TaskScriptEditor
            :model-value="form.detail"
            language="markdown"
            wrap
            :placeholder="t('todo.detailPlaceholder')"
            @update:model-value="(v: string) => (form.detail = v)"
          />
        </div>
        <label class="todo-field-label" for="todo-due-input">{{ t('todo.fieldDue') }}</label>
        <div class="todo-due-row">
          <DateTimeField id="todo-due-input" v-model="form.dueDate" type="date" :label="t('todo.fieldDue')" class="todo-field-date" />
          <button v-if="form.dueDate" type="button" class="fbtn" data-action="todo-due-clear" @click="form.dueDate = ''">{{ t('todo.dueClear') }}</button>
        </div>
        <!-- 作用域：和知识库 / 工作流同一枚 ScopeBadge，点一下在项目级 / 全局级之间切换，
             说明放悬停提示里。新建和编辑都能改（后端 PATCH 本来就收 scope）。 -->
        <div class="todo-field-label">{{ t('todo.scopeLabel') }}</div>
        <div class="todo-scope-row">
          <ScopeBadge
            data-role="todo-form-scope-toggle"
            :scope="form.scope"
            :hint="form.scope === 'global' ? t('todo.scopeGlobalHint') : t('todo.scopeProjectHint')"
            interactive
            size="md"
            @click="form.scope = form.scope === 'global' ? 'project' : 'global'"
          />
        </div>
      </div>
      <template #footer>
        <button type="button" class="fbtn fbtn--lg" data-action="todo-cancel" @click="closeEditor">{{ t('common.cancel') }}</button>
        <button type="button" class="fbtn fbtn--lg fbtn-primary" data-action="todo-save" :disabled="saving || !form.title.trim()" @click="submitEditor">{{ editingId ? t('common.save') : t('todo.add') }}</button>
      </template>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ListTodo, Plus, Search, Check, CircleCheck, MessageSquare, Pencil, Trash2, Calendar } from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import '@/assets/form-controls.css'
import '@/assets/modal-footer-btn.css'
import RefreshButton from '@/components/common/RefreshButton.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import DateTimeField from '@/components/common/DateTimeField.vue'
import TaskScriptEditor from '@/components/task/TaskScriptEditor.vue'
import { useDataRefresh } from '@/composables/useDataRevision'
import { useTodos, takeTodoFocus, todoPanelMounted, todoPanelUnmounted, type TodoItem, type TodoCreatedBy, type TodoScopeFilter, type TodoSort } from '@/composables/useTodos'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { startQuoteDrag, todoDragPayload } from '@/utils/quoteDrag'
import { cleanupDragGhost } from '@/utils/attachDrag'
import { formatDateTimeWithYear, stripMarkdownPreview } from '@/utils/format'
import { store } from '@/stores/app'
import { appLog } from '@/utils/appLog'

const { t } = useI18n()
const props = defineProps<{ active?: boolean }>()
const toast = useToast()
const dialog = useDialog()
const { isWideScreen } = useWideScreenLayout()
const {
  items, loading, error, filterStatus, searchQuery, filterCreatedBy, filterScope, sortBy,
  loadTodos, loadOpenCount, createTodo, patchTodo, deleteTodo, clearDone, setStatus, setSearch,
  setCreatedBy, setScope, setSort,
} = useTodos()

const createdByOptions = computed(() => [
  { value: 'manual', label: t('todo.createdByManual') },
  { value: 'ai_auto', label: t('todo.createdByAIAuto') },
  { value: 'ai_assisted', label: t('todo.createdByAIAssisted') },
])
const scopeOptions = computed(() => [
  { value: 'project', label: t('common.scopeProject') },
  { value: 'global', label: t('common.scopeGlobal') },
])
// 「全部」那一行就是默认排序（created_desc），不再单列一条同名选项。
const sortOptions = computed(() => [
  { value: 'due_asc', label: t('todo.sortDueAsc') },
])
function createdByLabel(v: TodoCreatedBy): string {
  if (v === 'ai_auto') return t('todo.createdByAIAuto')
  if (v === 'ai_assisted') return t('todo.createdByAIAssisted')
  return t('todo.createdByManual')
}
function createdByHint(v: TodoCreatedBy): string {
  if (v === 'ai_auto') return t('todo.createdByAIAutoHint')
  if (v === 'ai_assisted') return t('todo.createdByAIAssistedHint')
  return t('todo.createdByManualHint')
}

const expanded = ref(new Set<number>())
const searchInput = ref(searchQuery.value)
/** 已生效的搜索词（防抖后），用于命中高亮。 */
const query = computed(() => searchQuery.value.trim())

function onStatusChange(s: 'open' | 'done') {
  if (query.value) return
  setStatus(s)
}
let searchTimer: ReturnType<typeof setTimeout> | null = null
function onSearchInput(value: string) {
  searchInput.value = value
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

// ---- 搜索命中高亮 ----
// 先转义再包 <mark>，不会把用户输入当 HTML 拼进去。说明是 Markdown 渲染后的
// HTML，只在标签之外的文本节点里替换，避免破坏标签属性。
function escapeHtml(s: string): string {
  return s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c] as string))
}
function highlightRe(q: string): RegExp | null {
  const escaped = escapeHtml(q)
  if (!escaped) return null
  return new RegExp(escaped.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'gi')
}
function highlightText(text: string): string {
  const safe = escapeHtml(text)
  const re = highlightRe(query.value)
  if (!re) return safe
  return safe.replace(re, (m) => `<mark>${m}</mark>`)
}
function highlightHtml(html: string): string {
  const re = highlightRe(query.value)
  if (!re) return html
  // 只替换标签之外的文本节点（标签属性里的文字不能动）。
  return html.split(/(<[^>]+>)/g).map((part) => (part.startsWith('<') ? part : part.replace(re, (m) => `<mark>${m}</mark>`))).join('')
}
/** 收起时的一行预览：去掉 Markdown 标记的纯文本（CSS 再截成省略号）。 */
function previewDetail(detail: string): string {
  return stripMarkdownPreview(detail, 200)
}
function renderedDetail(detail: string): string {
  try {
    return highlightHtml(renderMarkdownHtml(detail))
  } catch (err) {
    appLog.w('TodoPanel', 'render detail failed', err)
    return escapeHtml(detail)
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
/** 截止胶囊的文字：今天到期直接写「今天」，其余「截止 MM-DD」（跨年带年份）。 */
function dueText(todo: TodoItem): string {
  return dueClass(todo) === 'today' ? t('todo.dueToday') : t('todo.due', { date: dueLabel(todo.dueDate) })
}
function dueTitle(todo: TodoItem): string {
  const cls = dueClass(todo)
  // 整句走 i18n：括号样式（全角 / 半角）随语言走，不在代码里写死。
  if (cls === 'overdue') return t('todo.dueTitleOverdue', { date: todo.dueDate })
  if (cls === 'today') return t('todo.dueTitleToday', { date: todo.dueDate })
  return t('todo.dueTitle', { date: todo.dueDate })
}
/** 创建日期：同一年只写 MM-DD，跨年带年份；完整时间放悬停提示。 */
function createdLabel(date: string): string {
  if (!date) return ''
  const d = new Date(date)
  if (Number.isNaN(d.getTime())) return ''
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  return d.getFullYear() === new Date().getFullYear() ? `${mm}-${dd}` : `${d.getFullYear()}-${mm}-${dd}`
}

/** 卡片上的作用域胶囊：点一下在「项目 / 全局」之间切换并立即保存（照工作流卡片）。 */
const scopeBusy = ref<number | null>(null)
async function toggleScope(todo: TodoItem) {
  if (scopeBusy.value !== null) return
  const next = todo.scope === 'global' ? 'project' : 'global'
  scopeBusy.value = todo.id
  try {
    await patchTodo(todo.id, { scope: next })
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { type: 'warning' })
  } finally {
    scopeBusy.value = null
  }
}

async function toggleStatus(todo: TodoItem) {
  try {
    await patchTodo(todo.id, { status: todo.status === 'open' ? 'done' : 'open' })
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { type: 'warning' })
  }
}

async function refresh() {
  await Promise.all([loadTodos(), loadOpenCount()])
}

// ---- 新建 / 编辑（BottomSheet） ----
const editorOpen = ref(false)
const editingId = ref<number | null>(null)
const saving = ref(false)
const form = reactive({ title: '', detail: '', dueDate: '', scope: 'project' as 'project' | 'global' })

function openCreate() {
  editingId.value = null
  form.title = ''
  form.detail = ''
  form.dueDate = ''
  form.scope = 'project'
  editorOpen.value = true
}
function openEdit(todo: TodoItem) {
  editingId.value = todo.id
  form.title = todo.title
  form.detail = todo.detail
  form.dueDate = todo.dueDate
  form.scope = todo.scope === 'global' ? 'global' : 'project'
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
      await patchTodo(editingId.value, { title, detail: form.detail, dueDate: form.dueDate, scope: form.scope })
    } else {
      await createTodo({ title, detail: form.detail, dueDate: form.dueDate, scope: form.scope })
    }
    editorOpen.value = false
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { type: 'warning' })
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
    const next = new Set(expanded.value)
    next.delete(todo.id)
    expanded.value = next
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { type: 'warning' })
  }
}

// ---- 清空当前项目的已完成待办 ----
const clearing = ref(false)
async function onClearDone() {
  // 先占住再弹确认框：否则连点两下会叠两个确认框、发两次请求。
  if (clearing.value) return
  clearing.value = true
  try {
    const ok = await dialog.confirm(t('todo.clearDoneConfirm'), {
      title: t('todo.clearDoneTitle'),
      confirmText: t('todo.clearDone'),
      cancelText: t('common.cancel'),
      dangerous: true,
    })
    if (!ok) return
    const removed = await clearDone()
    toast.show(removed > 0 ? t('todo.clearDoneDone', { count: removed }) : t('todo.clearDoneNone'), { type: 'success' })
    expanded.value = new Set()
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { type: 'warning' })
  } finally {
    clearing.value = false
  }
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
// 拿到的 id 不在当前列表里（是已完成的、或在别的项目、或被搜索词滤掉）时，
// 放宽筛选再找一次，别让「跳转到来源」点了没反应。
async function focusTodo(id: number) {
  if (id <= 0) return
  expanded.value = new Set([...expanded.value, id])
  if (items.value.some((x) => x.id === id)) return
  if (searchInput.value) clearSearch()
  // 依次尝试：当前状态 → 另一个状态。
  filterStatus.value = filterStatus.value === 'open' ? 'done' : 'open'
  await loadTodos()
}
function onFocusEvent(e: Event) {
  const id = Number((e as CustomEvent<{ todoId?: unknown }>).detail?.todoId)
  void focusTodo(id)
}
// 切项目：列表只看当前项目的待办（外加全局待办），跟着重拉一次。
watch(() => store.state.projectRoot, (root) => {
  if (root) void loadTodos()
})

// 页签开着时，一轮 AI 结束可能改过待办（AI 用工具记一条、改状态），服务端的
// data_changed 说「这个项目可能变了」——重拉一次；页签没开着就不拉。
useDataRefresh(['project'], () => {
  if (!props.active) return
  void loadTodos()
})

onMounted(() => {
  todoPanelMounted()
  window.addEventListener('clawbench-todo-focus', onFocusEvent)
  void loadTodos()
  const pending = takeTodoFocus()
  if (pending) void focusTodo(pending)
})
onUnmounted(() => {
  todoPanelUnmounted()
  window.removeEventListener('clawbench-todo-focus', onFocusEvent)
  if (searchTimer) clearTimeout(searchTimer)
})
</script>

<style scoped>
.todo-panel { display: flex; flex-direction: column; height: 100%; }
.list-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-shrink: 0;
}
.todo-breadcrumb { display: flex; align-items: center; gap: 8px; font-weight: 600; min-width: 0; white-space: nowrap; }
/* Takes the room the breadcrumb leaves and hugs the trailing edge — the same
   header row the task / workflow / knowledge panels use (ActionBar's button
   size, colour and hover come from the shared row rules). */
.list-header-actions { flex: 1 1 auto; }
.todo-filters { display: flex; align-items: center; gap: 10px; padding: 10px 14px 6px; flex-wrap: wrap; flex-shrink: 0; }
.todo-search { flex: 0 1 260px; min-width: 150px; }
.todo-search-hint { font-size: var(--font-size-sm); color: var(--text-muted); }
.todo-seg { display: inline-flex; border: 1px solid var(--border-color); border-radius: var(--radius-full); overflow: hidden; }
.todo-seg button { border: 0; background: transparent; color: var(--text-secondary); padding: 5px 12px; font-size: var(--font-size-sm); cursor: pointer; }
.todo-seg button + button { border-left: 1px solid var(--border-color); }
.todo-seg button.on { background: color-mix(in srgb, var(--accent-color) 14%, transparent); color: var(--accent-color); font-weight: 600; }
.todo-seg.disabled { opacity: .45; }
.todo-seg button:disabled { cursor: default; }

.todo-list { flex: 1; display: flex; flex-direction: column; overflow-y: auto; padding: 6px 14px 20px; }
.todo-error { display: flex; flex-direction: column; align-items: center; gap: 8px; }
.todo-row {
  display: flex; flex-direction: column;
  /* 列表是纵向 flex，卡片不设 flex-shrink: 0 会被压到 min-content（配合 overflow: hidden
     就是 0 高），整列塞进一屏滚不动。 */
  flex-shrink: 0;
  border: 1px solid var(--border-color); border-radius: var(--radius-md);
  background: var(--bg-secondary); margin-bottom: 8px;
  overflow: hidden;
}
.todo-row.draggable { cursor: grab; }
.todo-row.draggable:active { cursor: grabbing; }
.todo-row:hover { background: var(--bg-hover); }
/* 内容区：勾选圈 + 标题行 + 说明。 */
.todo-top { display: flex; gap: 10px; align-items: flex-start; padding: 9px 12px; }
.todo-check {
  flex: 0 0 18px; width: 18px; height: 18px; margin-top: 2px;
  border: 1.5px solid var(--text-muted); border-radius: 50%;
  display: grid; place-items: center; cursor: pointer; color: transparent;
  background: transparent; padding: 0;
}
.todo-check:hover { border-color: var(--accent-color); }
.todo-row.done .todo-check { background: var(--color-success); border-color: var(--color-success); color: var(--bg-primary); }
.todo-body { flex: 1; min-width: 0; }
.todo-title-row { display: flex; align-items: flex-start; gap: 8px; }
.todo-title { flex: 1; min-width: 0; font-size: calc(13.5 * var(--dp)); overflow-wrap: anywhere; cursor: pointer; }
.todo-row.done .todo-title { color: var(--text-muted); text-decoration: line-through; }
/* 截止日期：标题行右端的小胶囊（带日历图标），过期红、今天黄、已完成回到灰色。 */
.todo-due {
  flex: none; display: inline-flex; align-items: center; gap: 3px;
  margin-top: 1px; padding: 1px 8px;
  border: 1px solid var(--border-color); border-radius: 999px;
  background: var(--bg-primary);
  font-size: var(--font-size-xs); line-height: calc(18 * var(--dp));
  color: var(--text-secondary); white-space: nowrap;
}
.todo-due.overdue { border-color: color-mix(in srgb, var(--color-danger) 55%, var(--border-color)); color: var(--color-danger); font-weight: 600; }
.todo-due.today { border-color: color-mix(in srgb, var(--color-warning) 55%, var(--border-color)); color: var(--color-warning); font-weight: 600; }
.todo-row.done .todo-due { color: var(--text-muted); border-color: var(--border-color); font-weight: 400; }
.todo-detail { color: var(--text-secondary); font-size: var(--font-size-sm); margin-top: 3px; }
.todo-detail-preview {
  color: var(--text-secondary); font-size: var(--font-size-sm); margin-top: 3px;
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; cursor: pointer;
}
.todo-title :deep(mark), .todo-detail :deep(mark) {
  background: color-mix(in srgb, var(--accent-color) 20%, transparent);
  color: var(--accent-color); border-radius: 3px; padding: 0 2px;
}
.todo-link { border: 0; background: transparent; color: var(--accent-color); cursor: pointer; padding: 0; font-size: var(--font-size-sm); }
.todo-link:hover { text-decoration: underline; }
/* 工具区：通栏细线从卡片左边缘到右边缘（整卡纵向一列，细线不会被勾选圈那一列断掉）。 */
.todo-footer {
  display: flex; align-items: center; gap: 8px;
  padding: 6px 12px;
  border-top: 1px solid var(--border-color);
}
.todo-created {
  min-width: 0; font-size: var(--font-size-xs); color: var(--text-muted);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
}
/* 创建类型小标签：手动低调灰，AI 主动 / AI 协助用主题色淡底区分。 */
.todo-created-by {
  flex: none; display: inline-flex; align-items: center;
  padding: 1px 7px; border-radius: 999px;
  border: 1px solid var(--border-color); background: var(--bg-primary);
  font-size: var(--font-size-xs); line-height: calc(18 * var(--dp));
  color: var(--text-secondary); white-space: nowrap;
}
.todo-created-by.is-ai_auto,
.todo-created-by.is-ai_assisted {
  border-color: color-mix(in srgb, var(--accent-color) 40%, var(--border-color));
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
.todo-filter-select { flex: none; }
.todo-actions { display: flex; gap: 2px; margin-left: auto; }
.todo-actions .icon-btn { width: 26px; height: 26px; }
.todo-actions .icon-btn.danger:hover { color: var(--color-danger); }

.todo-editor { padding: 0 16px 16px; }
.todo-field-label { display: block; font-size: var(--font-size-sm); color: var(--text-secondary); margin: 10px 0 5px; }
/* 说明框比原来那个 textarea 高得多（约 12 行），内容多了在框内滚动。 */
.todo-detail-editor :deep(.cm-editor) {
  height: 240px;
  font-size: var(--font-size-md);
}
.todo-detail-editor :deep(.cm-scroller) {
  overflow: auto;
}
.todo-detail-editor :deep(.cm-content) {
  min-height: 0;
}
.todo-due-row { display: flex; align-items: center; gap: var(--space-4); }
.todo-scope-row { display: flex; align-items: center; }
/* 日期框外观归 DateTimeField 自己（.picker-field），这里只把它拉齐到本表单的
   字段规格：和上面 .form-input 同高、同字号（它自己不声明字号，会继承成 15dp
   的基础字号，比旁边的输入框大一圈）。DateTimeField 是多根节点组件，
   父组件的 scoped 作用域标不到它内部的 <input> 上，所以要 :deep。 */
.todo-editor :deep(.todo-field-date) {
  width: auto;
  height: var(--form-control-height);
  padding: 0 var(--space-5);
  font-size: var(--font-size-md);
  line-height: var(--input-line-height);
}
</style>
