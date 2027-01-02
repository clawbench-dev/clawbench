<template>
  <div class="workflow-list">
    <!-- 头部：和知识库/任务面板同一条 36dp 的横条（图标 + 标题 + 计数 + 右侧动作）。
         图标和文字必须同处一条 flex 基线，否则 svg 会坐在文字基线上，看起来偏下。 -->
    <div class="wf-list-header">
      <div class="wf-list-title-line">
        <span class="panel-header-icon" aria-hidden="true"><Network :size="16" /></span>
        <span class="workflow-list-title panel-header-title">{{ t('nav.workflow') }}</span>
        <span v-if="items.length" class="count-badge wf-list-count">{{ t('workflow.list.count', { n: items.length }) }}</span>
      </div>
      <ActionBar class="wf-list-actions" mode="menu" align="end" size="header" v-tip>
        <RefreshButton
          data-action="workflow-list-refresh"
          :size="14"
          :loading="refreshing"
          :disabled="loading"
          :title="t('common.refresh')"
          @click="refresh"
        />
        <button
          class="is-primary"
          type="button"
          data-action="workflow-new"
          :disabled="creating"
          :title="t('workflow.list.new')"
          @click="openTemplatePicker"
        >
          <Plus :size="15" />
        </button>
      </ActionBar>
    </div>

    <!-- 搜索框固定在这条横条下面，不跟着卡片滚：卡片区滚动时还能改关键词。 -->
    <div class="wf-search-row">
      <SearchInput
        v-model="query"
        class="wf-search"
        :placeholder="t('workflow.list.searchPlaceholder')"
      />
      <FilterSelect
        class="wf-scope-filter"
        data-role="workflow-filter-scope"
        :model-value="scopeFilter"
        :options="scopeFilterOptions"
        :caption="t('common.scopeFilterLabel')"
        :all-label="t('workflow.list.filterAll')"
        all-value=""
        @update:model-value="(v) => (scopeFilter = String(v) as '' | 'project' | 'global')"
      />
    </div>

    <!-- 只有这一块滚动：头部固定，卡片在它下面滚。 -->
    <div class="workflow-list-body">

      <PanelSkeleton v-if="loading && items.length === 0" class="workflow-list-skeleton" variant="list" :rows="6" :meta="true" :label="t('common.loading')" />

      <EmptyState
        v-else-if="items.length === 0"
        :icon="Network"
        :title="t('workflow.list.empty')"
        :desc="t('workflow.list.emptyDesc')"
      >
        <template #action>
          <button class="fbtn fbtn--lg fbtn-primary" type="button" @click="openTemplatePicker">
            <Plus :size="14" />
            <span>{{ t('workflow.list.new') }}</span>
          </button>
        </template>
      </EmptyState>

      <EmptyState
        v-else-if="filtered.length === 0 && query.trim()"
        :icon="Search"
        :title="t('workflow.list.searchNoMatch')"
        :desc="t('workflow.list.searchNoMatchDesc', { query: query.trim() })"
      />

      <div v-else class="workflow-cards">
        <article
          v-for="wf in filtered"
          :key="wf.id"
          class="workflow-card"
          :class="{ draggable: isWideScreen }"
          :data-workflow-id="wf.id"
          :draggable="isWideScreen"
          @dragstart="onWorkflowDragStart(wf, $event)"
          @dragend="cleanupDragGhost()"
          @click="$emit('open', wf.id)"
        >
          <div class="workflow-card-top">
            <span class="workflow-card-icon" aria-hidden="true"><Network :size="15" /></span>
            <span class="workflow-card-name" :title="wf.name">{{ wf.name }}</span>
            <!-- 半成品：流程能保存，但还有待处理问题、不能运行。点卡片进画布看清单。 -->
            <span
              v-if="(wf.issues?.length ?? 0) > 0"
              class="wf-pending-badge"
              data-role="workflow-pending-badge"
              :title="pendingHint(wf)"
            >{{ t('workflow.list.pending', { n: wf.issues?.length ?? 0 }) }}</span>
            <span v-if="wf.sourceApp" class="wf-app-badge" :title="t('workflow.list.fromAppHint')">{{ t('workflow.list.fromApp') }}</span>
            <ScopeBadge
              v-else
              data-role="workflow-scope-toggle"
              :scope="wf.scope === 'global' ? 'global' : 'project'"
              :hint="wf.scope === 'global' ? t('workflow.list.scopeGlobalHint') : t('workflow.list.scopeProjectHint')"
              interactive
              :disabled="busy"
              @click.stop="toggleScope(wf)"
            />
          </div>

          <p class="workflow-card-desc" :class="{ 'is-empty': !wf.description }">
            {{ wf.description || t('workflow.list.noDescription') }}
          </p>

          <div class="workflow-card-facts">
            <span class="wf-fact">
              <Square :size="12" />
              {{ t('workflow.list.nodeCount', { n: wf.nodeCount }) }}
            </span>
            <span v-if="wf.edgeCount" class="wf-fact">
              <GitBranch :size="12" />
              {{ t('workflow.list.edgeCount', { n: wf.edgeCount }) }}
            </span>
            <span
              v-if="wf.agents.length"
              class="wf-fact wf-fact-agents"
              :title="agentNames(wf).join(t('common.listSeparator'))"
            >
              <AvatarStack :members="agentStackMembers(wf)" size="sm" :max="4" />
            </span>
          </div>

          <div class="workflow-card-foot">
            <span class="workflow-card-time">
              {{ t('workflow.list.updatedAt', { time: formatRelativeTime(wf.updatedAt) }) }}
            </span>
            <!-- 卡片操作和待办卡片同一套：无边框无底色的共享 .icon-btn，文字只进悬停提示。
                 来自应用的流程只读：不给改名和删除。 -->
            <div class="workflow-card-actions" v-tip>
              <button
                type="button"
                class="icon-btn workflow-card-quote"
                data-action="workflow-quote"
                :title="t('file.header.quoteInChat')"
                :aria-label="t('file.header.quoteInChat')"
                @click.stop="quoteWorkflow(wf)"
              >
                <MessageSquare :size="14" />
              </button>
              <button
                v-if="!wf.sourceApp"
                type="button"
                class="icon-btn"
                data-action="workflow-rename"
                :title="t('common.rename')"
                :aria-label="t('common.rename')"
                @click.stop="startRename(wf)"
              >
                <Pencil :size="14" />
              </button>
              <button
                type="button"
                class="icon-btn"
                data-action="workflow-duplicate"
                :title="t('workflow.list.duplicate')"
                :aria-label="t('workflow.list.duplicate')"
                @click.stop="startDuplicate(wf)"
              >
                <Copy :size="14" />
              </button>
              <button
                v-if="!wf.sourceApp"
                type="button"
                class="icon-btn icon-btn--danger"
                data-action="workflow-delete"
                :title="t('common.delete')"
                :aria-label="t('common.delete')"
                @click.stop="startDelete(wf)"
              >
                <Trash2 :size="14" />
              </button>
            </div>
          </div>
        </article>
      </div>
    </div>

    <!-- Template picker -->
    <ModalDialog :open="pickerOpen" :title="t('workflow.list.new')" @close="pickerOpen = false">
      <div class="workflow-template-picker">
        <p class="workflow-template-intro">{{ t('workflow.list.tplIntro') }}</p>
        <div class="workflow-template-list">
          <button
            v-for="opt in templateCards"
            :key="opt.id"
            type="button"
            class="workflow-template-card"
            :data-template="opt.id"
            :disabled="creating"
            @click="createFromTemplate(opt.id)"
          >
            <span class="workflow-template-icon">
              <component :is="opt.icon" :size="17" />
            </span>
            <span class="workflow-template-main">
              <span class="workflow-template-head">
                <span class="workflow-template-title">{{ t(opt.titleKey) }}</span>
                <span class="workflow-template-badge">
                  {{ t('workflow.list.tplMeta', { n: opt.nodes.length, shape: t(opt.shapeKey) }) }}
                </span>
              </span>
              <span class="workflow-template-desc">{{ t(opt.descKey) }}</span>
              <span class="workflow-template-shape">
                <WorkflowShape :nodes="opt.nodes" :edges="opt.edges" size="md" />
              </span>
            </span>
            <ChevronRight :size="14" class="workflow-template-arrow" />
          </button>
        </div>
      </div>
    </ModalDialog>
  </div>
</template>

<script setup lang="ts">
/**
 * Flow library: the card list. Clicking a card opens the canvas (owned by
 * WorkflowTab). "New" asks for a template first — a flow with one empty node
 * is never useful, but the template only PREFILLS; the graph it produces is an
 * ordinary graph with no template marker.
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, Copy, GitBranch, MessageSquare, Network, Pencil, Plus, Search, Square, Trash2 } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import { filterWorkflows } from './filterWorkflows'
import WorkflowShape from '@/components/workflow/WorkflowShape.vue'
import AvatarStack, { type StackMember } from '@/components/common/AvatarStack.vue'
import { appLog } from '@/utils/appLog'
import { formatRelativeTime } from '@/utils/format'
import {
  createWorkflow,
  deleteWorkflow,
  duplicateWorkflow,
  generateWorkflowName,
  listWorkflows,
  renameWorkflow,
  setWorkflowScope,
  type WorkflowSummary,
} from './api'
import { buildTemplateGraph, TEMPLATE_OPTIONS, type TemplateId } from './templates'
import { newWorkflowRequest } from './newRequest'
import { buildWorkflowRenamePromptOptions } from './renamePrompt'
import { useAgents } from '@/composables/useAgents'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { isSummaryModelConfigured } from '@/utils/aiSummaryModel'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { startQuoteDrag, workflowDragPayload } from '@/utils/quoteDrag'
import { cleanupDragGhost } from '@/utils/attachDrag'

const { t } = useI18n()
const TAG = 'WorkflowList'

const emit = defineEmits<{
  open: [id: string]
  created: [id: string]
}>()

const items = ref<WorkflowSummary[]>([])
const loading = ref(true)
const refreshing = ref(false)
const creating = ref(false)
const busy = ref(false)

/** 标题 / 描述关键词过滤（不区分大小写，输入即生效）。 */
const query = ref('')
/** 作用域筛选：'' = 不限，project / global。 */
const scopeFilter = ref<'' | 'project' | 'global'>('')
const scopeFilterOptions = computed(() => [
  { value: 'project', label: t('common.scopeProject') },
  { value: 'global', label: t('common.scopeGlobal') },
])
const filtered = computed(() => {
  const matched = filterWorkflows(items.value, query.value)
  if (!scopeFilter.value) return matched
  return matched.filter((wf) => (wf.scope === 'global' ? 'global' : 'project') === scopeFilter.value)
})

const pickerOpen = ref(false)

const { getAgent, getAgentBackend, getAgentName } = useAgents()
const { isWideScreen } = useWideScreenLayout()
const quoteQuestion = useQuoteQuestion()

/** 拖一张流程卡片到右侧对话区：落点直接生成引用卡（无批注），和定时任务 / 待办同一套。 */
function onWorkflowDragStart(wf: WorkflowSummary, e: DragEvent) {
  if (!startQuoteDrag(e, workflowDragPayload(wf))) {
    e.preventDefault()
  }
}

/** 卡片上的引用按钮：同一个 payload，走共享引用浮条（可写批注、可发到别的会话）。 */
function quoteWorkflow(wf: WorkflowSummary) {
  const payload = workflowDragPayload(wf)
  if (!payload) return
  quoteQuestion.openComposer({ quote: payload, label: payload.filePath })
}
const dialog = useDialog()
const toast = useToast()
const { serverConfig } = useSettingsConfig()

/** Agent ids → display names (all, for the stack tooltip). Unknown ids show the raw id. */
const agentNames = (wf: WorkflowSummary): string[] => wf.agents.map((id) => (getAgent(id) ? getAgentName(id) : id))

/** 卡片上「待处理 N」徽标的悬停说明：列出前三条原因。 */
function pendingHint(wf: WorkflowSummary): string {
  const list = (wf.issues ?? []).slice(0, 3).map((i) => `· ${i.message}`)
  return [t('workflow.list.pendingHint'), ...list].join('\n')
}

/** 卡片上的智能体图标堆叠：和群聊成员一样重用 AvatarStack（最多 4 个，多余的并进 +N）。 */
const agentStackMembers = (wf: WorkflowSummary): StackMember[] =>
  wf.agents.map((id) => ({
    id,
    agentId: id,
    name: getAgent(id) ? getAgentName(id) : id,
    backend: getAgentBackend(id),
  }))

/** 模板卡片：节点数、形状标签与缩略图都从同一份模板图里算，不会和真实预填对不上。 */
const templateCards = computed(() =>
  TEMPLATE_OPTIONS.map((opt) => {
    const graph = buildTemplateGraph(opt.id)
    return { ...opt, nodes: graph.nodes, edges: graph.edges }
  }),
)

async function load(silent = false) {
  if (!silent) loading.value = true
  try {
    items.value = await listWorkflows()
  } catch (err) {
    appLog.w(TAG, 'load workflows failed', err)
    items.value = []
  } finally {
    loading.value = false
    refreshing.value = false
  }
}

/** 头部刷新按钮：重新拉列表，但不把卡片换成骨架屏（避免整页闪一下）。 */
async function refresh() {
  if (refreshing.value || loading.value) return
  refreshing.value = true
  await load(true)
}

onMounted(() => {
  void load()
})

// 从「新建会话 → 工作流 → 新建流程」过来：页签可能是刚挂载的，请求早就在
// 计数里了，immediate 保证不会错过。
watch(newWorkflowRequest, (n) => {
  if (!n) return
  newWorkflowRequest.value = 0
  pickerOpen.value = true
}, { immediate: true })

function openTemplatePicker() {
  pickerOpen.value = true
}

function defaultTemplateName(id: TemplateId): string {
  switch (id) {
    case 'makerReviewer':
      return t('workflow.list.tplMakerReviewer')
    case 'parallelReview':
      return t('workflow.list.tplParallelReview')
    default:
      return `${t('workflow.list.title')} ${items.value.length + 1}`
  }
}

async function createFromTemplate(id: TemplateId) {
  if (creating.value) return
  creating.value = true
  try {
    const opt = TEMPLATE_OPTIONS.find((o) => o.id === id)
    const detail = await createWorkflow({
      name: defaultTemplateName(id),
      // 模板的说明先当描述用：新建完的流程在列表里就能看出它是干什么的，
      // 用户在画布里随时可以改写。
      description: opt ? t(opt.descKey) : '',
      graph: buildTemplateGraph(id),
    })
    pickerOpen.value = false
    items.value = [detail, ...items.value.filter((w) => w.id !== detail.id)]
    emit('created', detail.id)
  } catch (err) {
    appLog.w(TAG, 'create workflow failed', err)
  } finally {
    creating.value = false
  }
}

/**
 * 重命名 / 复制 / 删除都在卡片底部那排图标按钮上直接触发，不再有右键式弹出菜单
 * （原来的 ⋮ 菜单已删），所以三个函数直接收卡片对应的流程对象。
 */
async function startRename(target: WorkflowSummary) {
  if (!target) return
  const opts = buildWorkflowRenamePromptOptions({
    currentName: target.name,
    summaryConfigured: isSummaryModelConfigured(serverConfig.value, 'auto_rename'),
    labels: {
      title: t('common.rename'),
      placeholder: t('workflow.list.namePlaceholder'),
      confirmText: t('common.save'),
      cancelText: t('common.cancel'),
      generateText: t('workflow.list.generateName'),
    },
    generate: () => generateWorkflowName(target.id),
    onError: (err) => {
      if (err) appLog.w(TAG, 'generate workflow name failed', err)
      toast.show(t('workflow.list.generateFailed'), { type: 'error', icon: 'error', duration: 3000 })
    },
  })
  const newName = await dialog.prompt(t('workflow.list.renamePrompt'), opts)
  if (!newName || !newName.trim() || newName.trim() === target.name) return
  busy.value = true
  try {
    await renameWorkflow(target.id, newName.trim())
    target.name = newName.trim()
  } catch (err) {
    appLog.w(TAG, 'rename failed', err)
  } finally {
    busy.value = false
  }
}

/** 卡片上的作用域胶囊：点一下在「项目 / 全局」之间切换并立即保存。 */
async function toggleScope(wf: WorkflowSummary) {
  if (busy.value || wf.sourceApp) return
  const next = wf.scope === 'global' ? 'project' : 'global'
  busy.value = true
  try {
    await setWorkflowScope(wf.id, next)
    wf.scope = next
  } catch (err) {
    appLog.w(TAG, 'toggle workflow scope failed', err)
    toast.show(t('workflow.list.scopeFailed'), { type: 'error', icon: 'error', duration: 3000 })
  } finally {
    busy.value = false
  }
}

async function startDuplicate(target: WorkflowSummary) {
  if (!target) return
  busy.value = true
  try {
    const detail = await duplicateWorkflow(target.id, t('workflow.list.copyName', { name: target.name }))
    items.value = [detail, ...items.value]
  } catch (err) {
    appLog.w(TAG, 'duplicate failed', err)
  } finally {
    busy.value = false
  }
}

async function startDelete(target: WorkflowSummary) {
  if (!target) return
  const ok = await dialog.confirm(t('workflow.list.deleteConfirm', { name: target.name }), {
    title: t('workflow.list.deleteTitle'),
    hint: t('workflow.list.deleteHint'),
    confirmText: t('common.delete'),
    cancelText: t('common.cancel'),
    dangerous: true,
  })
  if (!ok) return
  busy.value = true
  try {
    await deleteWorkflow(target.id)
    items.value = items.value.filter((w) => w.id !== target.id)
  } catch (err) {
    appLog.w(TAG, 'delete failed', err)
  } finally {
    busy.value = false
  }
}

defineExpose({ reload: load })
</script>

<style scoped>
.workflow-list {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  overflow: hidden;
}

/* 头部横条：几何和知识库 / 任务面板同一条（高度、左右内缩、底色、分隔线）。
   图标必须和文字同处一条 flex 行，否则 svg 会落在文字基线上、看起来偏下。 */
.wf-list-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  flex: none;
}

.wf-list-title-line {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

/* 只有卡片区滚动：头部固定在顶上，和别的面板一样。 */
.workflow-list-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-4);
}

.workflow-list-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  white-space: nowrap;
}

/* Right-aligned header icon row: takes the leftover width beside the title,
   same as the task / forge / mail headers (ActionBar's button size, colour,
   hover and press come from the shared row rules). */
.wf-list-actions {
  flex: 1 1 auto;
}

/* 搜索行固定不滚，左右内缩和卡片区对齐（见 .workflow-list-body padding）。 */
.wf-search-row {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4) 0;
}
.wf-scope-filter { flex: none; }

.wf-search-row :deep(.search-pill input) {
  font-size: var(--font-size-sm);
}

.workflow-list-skeleton {
  flex: 1;
}

.wf-list-count {
  flex: none;
}

.workflow-cards {
  display: grid;
  /* 单列：一行一张卡片，卡片占满整行宽度（原来按 300dp 最小列宽分列，看着还是挤）。
     列必须写 minmax(0, 1fr) 而不是 1fr：1fr 的下限是 auto，等于卡片的最小内容宽度
     （标题 + 不换行的作用域胶囊），手机上会把卡片撑到 400dp+ 横向溢出。 */
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-2);
}

.workflow-card {
  /* 头像堆叠的透明分隔环取卡片自己的底色（AvatarStack 的 --avatar-ring）。 */
  --avatar-ring: var(--bg-secondary);
  display: flex;
  flex-direction: column;
  gap: calc(7 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-3);
  cursor: pointer;
  transition:
    border-color var(--duration-base),
    background var(--duration-base),
    box-shadow var(--duration-base);
}

.workflow-card:hover {
  border-color: color-mix(in srgb, var(--accent-color) 55%, var(--border-color));
  background: var(--bg-hover);
  box-shadow: var(--shadow-sm);
}

.workflow-card-top {
  display: flex;
  align-items: center;
  gap: calc(7 * var(--dp));
  min-width: 0;
}

.workflow-card-icon {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  border-radius: calc(7 * var(--dp));
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.workflow-card-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 「待处理 N」：流程能保存、但不能运行（结构 / 配置 / 变量引用还有问题）。 */
.wf-pending-badge {
  flex: none;
  font-size: var(--font-size-xs);
  font-weight: 500;
  color: var(--color-warning, #e08a00);
  background: color-mix(in srgb, var(--color-warning, #e08a00) 14%, transparent);
  border-radius: var(--radius-full, 999px);
  padding: 1px calc(7 * var(--dp));
  white-space: nowrap;
  cursor: help;
}

/* 描述最多两行：卡片高度靠它拉开层次，但不能被长描述撑开。 */
.workflow-card-desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: 1.5;
  color: var(--text-secondary);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.workflow-card-desc.is-empty {
  color: var(--text-muted);
  opacity: 0.75;
}

.workflow-card-facts {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 10px;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.wf-fact {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
}

.workflow-card-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin-top: auto;
  padding-top: calc(6 * var(--dp));
  border-top: 1px solid var(--border-color);
}

.workflow-card-time {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  white-space: nowrap;
}

/* 卡片操作：引用 / 重命名 / 复制 / 删除，和待办卡片底部同一套共享 .icon-btn
   （无边框无底色、悬停才出浅底），靠右排一行。 */
.workflow-card-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
}

.workflow-card.draggable { cursor: grab; }
.workflow-card.draggable:active { cursor: grabbing; }

/* ── 新建流程：模板选择 ── */
.workflow-template-picker {
  padding: var(--space-3) var(--space-4) var(--space-4);
}

.workflow-template-intro {
  margin: 0 0 var(--space-3);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-muted);
}

.workflow-template-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.workflow-template-card {
  --tpl-color: var(--accent-color);

  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: start;
  gap: var(--space-3);
  width: 100%;
  text-align: left;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-3);
  cursor: pointer;
  transition:
    border-color var(--duration-base),
    background var(--duration-base);
}

.workflow-template-card[data-template='parallelReview'] {
  --tpl-color: var(--color-purple, #7c3aed);
}

.workflow-template-card[data-template='blank'] {
  --tpl-color: var(--text-secondary);
}

.workflow-template-card:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--tpl-color) 60%, var(--border-color));
  background: var(--bg-hover);
}

.workflow-template-card:hover:not(:disabled) .workflow-template-arrow {
  transform: translateX(2px);
  opacity: 1;
}

.workflow-template-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  border-radius: calc(9 * var(--dp));
  color: var(--tpl-color);
  background: color-mix(in srgb, var(--tpl-color) 14%, transparent);
}

.workflow-template-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.workflow-template-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.workflow-template-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 行高 1 之后字形仍比行盒中线高约 1px（字体上伸比下伸多），上边多给 1px、
   下边少给 1px 做光学补偿，文字才真的落在徽标中间。 */
.workflow-template-badge {
  flex: none;
  padding: 3px 6px 1px;
  border: 1px solid var(--border-color);
  border-radius: 999px;
  background: var(--bg-primary);
  font-size: calc(10 * var(--dp));
  line-height: 1;
  color: var(--text-muted);
  white-space: nowrap;
}

.workflow-template-desc {
  font-size: var(--font-size-xs);
  line-height: 1.45;
  color: var(--text-muted);
}

.workflow-template-shape {
  display: inline-flex;
  align-self: flex-start;
  box-sizing: border-box;
  min-height: calc(26 * var(--dp));
  margin-top: calc(4 * var(--dp));
  padding: calc(4 * var(--dp)) calc(8 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
}

.workflow-template-arrow {
  align-self: center;
  color: var(--text-muted);
  opacity: 0.5;
  transition:
    transform var(--duration-base),
    opacity var(--duration-base);
}

</style>
