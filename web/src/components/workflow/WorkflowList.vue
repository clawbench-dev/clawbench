<template>
  <div class="workflow-list">
    <!-- 头部：和知识库/任务面板同一条 36dp 的横条（图标 + 标题 + 计数 + 右侧动作）。
         图标和文字必须同处一条 flex 基线，否则 svg 会坐在文字基线上，看起来偏下。 -->
    <div class="wf-list-header">
      <div class="wf-list-title-line">
        <span class="panel-header-icon" aria-hidden="true"><Network :size="16" /></span>
        <span class="workflow-list-title">{{ t('workflow.list.title') }}</span>
        <span v-if="items.length" class="count-badge wf-list-count">{{ t('workflow.list.count', { n: items.length }) }}</span>
      </div>
      <span class="wf-list-spacer" />
      <button
        class="workflow-new-btn"
        data-action="workflow-new"
        :disabled="creating"
        @click="openTemplatePicker"
      >
        <Plus :size="14" />
        <span>{{ t('workflow.list.new') }}</span>
      </button>
    </div>

    <!-- 搜索框固定在这条横条下面，不跟着卡片滚：卡片区滚动时还能改关键词。 -->
    <div class="wf-search-row">
      <SearchInput
        v-model="query"
        class="wf-search"
        :placeholder="t('workflow.list.searchPlaceholder')"
      />
    </div>

    <!-- 只有这一块滚动：头部固定，卡片在它下面滚。 -->
    <div class="workflow-list-body">

      <PanelSkeleton v-if="loading" class="workflow-list-skeleton" variant="list" :rows="6" :meta="true" :label="t('common.loading')" />

      <EmptyState
        v-else-if="items.length === 0"
        :icon="Network"
        :title="t('workflow.list.empty')"
        :desc="t('workflow.list.emptyDesc')"
      >
        <template #action>
          <button class="workflow-new-btn" @click="openTemplatePicker">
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
          :data-workflow-id="wf.id"
          @click="$emit('open', wf.id)"
        >
          <div class="workflow-card-top">
            <span class="workflow-card-icon" aria-hidden="true"><Network :size="15" /></span>
            <span class="workflow-card-name" :title="wf.name">{{ wf.name }}</span>
            <span v-if="wf.sourceApp" class="wf-app-badge" :title="t('workflow.list.fromAppHint')">{{ t('workflow.list.fromApp') }}</span>
            <button
              class="workflow-card-more"
              :title="t('common.moreActions')"
              @click.stop="openMenu($event, wf)"
            >
              <MoreVertical :size="14" />
            </button>
          </div>

          <p class="workflow-card-desc" :class="{ 'is-empty': !wf.description }">
            {{ wf.description || t('workflow.list.noDescription') }}
          </p>

          <div class="workflow-card-facts">
            <span class="wf-fact">
              <Square :size="11" />
              {{ t('workflow.list.nodeCount', { n: wf.nodeCount }) }}
            </span>
            <span v-if="wf.edgeCount" class="wf-fact">
              <GitBranch :size="11" />
              {{ t('workflow.list.edgeCount', { n: wf.edgeCount }) }}
            </span>
            <span
              v-if="agentNames(wf).length"
              class="wf-fact wf-fact-agents"
              :title="agentNames(wf).join(t('common.listSeparator'))"
            >
              <Bot :size="11" />
              <span class="wf-fact-text">{{ agentNames(wf).join(t('common.listSeparator')) }}</span>
            </span>
          </div>

          <div class="workflow-card-foot">
            <span class="workflow-card-run" :data-tone="runTone(wf)">
              <span class="workflow-dot" />
              <span class="workflow-card-run-label">{{ runLabel(wf) }}</span>
            </span>
            <span class="workflow-card-time">
              {{ t('workflow.list.updatedAt', { time: formatRelativeTime(wf.updatedAt) }) }}
            </span>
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

    <Teleport to="body">
      <div
        v-if="menu.visible"
        class="context-menu visible"
        :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
        @click.stop
      >
        <template v-if="!menu.target?.sourceApp">
          <div class="context-menu-item" @click.stop="startRename()">{{ t('common.rename') }}</div>
        </template>
        <div class="context-menu-item" @click.stop="startDuplicate()">{{ t('workflow.list.duplicate') }}</div>
        <template v-if="!menu.target?.sourceApp">
          <div class="context-menu-divider" />
          <div class="context-menu-item danger" @click.stop="startDelete()">{{ t('common.delete') }}</div>
        </template>
      </div>
      <div v-if="menu.visible" class="ctx-overlay" @click="closeMenu" />
    </Teleport>
  </div>
</template>

<script setup lang="ts">
/**
 * Flow library: the card list. Clicking a card opens the canvas (owned by
 * WorkflowTab). "New" asks for a template first — a flow with one empty node
 * is never useful, but the template only PREFILLS; the graph it produces is an
 * ordinary graph with no template marker.
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bot, ChevronRight, GitBranch, MoreVertical, Network, Plus, Search, Square } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { filterWorkflows } from './filterWorkflows'
import WorkflowShape from '@/components/workflow/WorkflowShape.vue'
import { appLog } from '@/utils/appLog'
import { formatRelativeTime } from '@/utils/format'
import {
  createWorkflow,
  deleteWorkflow,
  duplicateWorkflow,
  generateWorkflowName,
  listWorkflows,
  renameWorkflow,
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

const { t } = useI18n()
const TAG = 'WorkflowList'

const emit = defineEmits<{
  open: [id: string]
  created: [id: string]
}>()

const items = ref<WorkflowSummary[]>([])
const loading = ref(true)
const creating = ref(false)
const busy = ref(false)

/** 标题 / 描述关键词过滤（不区分大小写，输入即生效）。 */
const query = ref('')
const filtered = computed(() => filterWorkflows(items.value, query.value))

const pickerOpen = ref(false)

const menu = ref({ visible: false, x: 0, y: 0, target: null as WorkflowSummary | null })

const { getAgent, getAgentName } = useAgents()
const dialog = useDialog()
const toast = useToast()
const { serverConfig } = useSettingsConfig()

/** Agent ids → display names. Unknown ids (deleted agent) show the raw id. */
const agentNames = (wf: WorkflowSummary): string[] => wf.agents.slice(0, 3).map((id) => (getAgent(id) ? getAgentName(id) : id))

/** 模板卡片：节点数、形状标签与缩略图都从同一份模板图里算，不会和真实预填对不上。 */
const templateCards = computed(() =>
  TEMPLATE_OPTIONS.map((opt) => {
    const graph = buildTemplateGraph(opt.id)
    return { ...opt, nodes: graph.nodes, edges: graph.edges }
  }),
)

/** 运行状态 → 卡片上的颜色（成功绿、失败红、跑着/等人橙、其余灰）。 */
function runTone(wf: WorkflowSummary): 'ok' | 'bad' | 'running' | 'waiting' | 'muted' {
  const status = wf.lastRun?.status
  if (!status) return 'muted'
  if (status === 'succeeded') return 'ok'
  if (status === 'failed') return 'bad'
  if (status === 'running') return 'running'
  if (status.startsWith('waiting') || status === 'paused') return 'waiting'
  return 'muted'
}

/** `waiting_approval` → `waitingApproval`，对齐 workflow.status.* 的键。 */
function statusKey(status: string): string {
  return status.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())
}

function runLabel(wf: WorkflowSummary): string {
  const last = wf.lastRun
  if (!last) return t('workflow.list.neverRun')
  const name = t(`workflow.status.${statusKey(last.status)}`)
  const inFlight = last.status === 'running' || last.status.startsWith('waiting')
  if (inFlight && last.totalNodes > 0) return `${name} ${last.doneNodes}/${last.totalNodes}`
  return name
}

async function load() {
  loading.value = true
  try {
    items.value = await listWorkflows()
  } catch (err) {
    appLog.w(TAG, 'load workflows failed', err)
    items.value = []
  } finally {
    loading.value = false
  }
}

// 运行状态不是推送的（卡片徽标读的是列表接口的 lastRun 快照），有流程在跑时
// 轻量轮询让它走到终态后自己变绿/变红。没有活动流程时完全静默——列表本来
// 就不变化，不打 API。
let runPollTimer = 0
function syncRunStates() {
  const active = items.value.some((w) => {
    const st = w.lastRun?.status ?? ''
    return st === 'running' || st.startsWith('waiting') || st === 'paused' || st === 'pending'
  })
  if (!active) return
  void listWorkflows().then((next) => {
    // 只换运行态相关的字段，避免覆盖用户正在交互的其它状态。
    items.value = next
  }).catch(() => {})
}

onMounted(() => {
  void load()
  runPollTimer = window.setInterval(syncRunStates, 5000)
})
onUnmounted(() => {
  clearInterval(runPollTimer)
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

function openMenu(e: MouseEvent, wf: WorkflowSummary) {
  menu.value = { visible: true, x: e.clientX, y: e.clientY, target: wf }
}

function closeMenu() {
  menu.value.visible = false
}

const menuTarget = computed(() => menu.value.target)

async function startRename() {
  const target = menuTarget.value
  closeMenu()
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

async function startDuplicate() {
  const target = menuTarget.value
  closeMenu()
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

async function startDelete() {
  const target = menuTarget.value
  closeMenu()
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

.workflow-new-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-primary);
  border-radius: var(--radius-sm);
  padding: calc(4 * var(--dp)) var(--space-3);
  font-size: var(--font-size-xs);
  cursor: pointer;
}

.workflow-new-btn:hover:not(:disabled) {
  background: var(--bg-hover);
}

.workflow-list-skeleton {
  flex: 1;
}

.wf-list-spacer {
  flex: 1;
}

/* 搜索行固定不滚，左右内缩和卡片区对齐（见 .workflow-list-body padding）。 */
.wf-search-row {
  flex: none;
  padding: var(--space-3) var(--space-4) 0;
}

.wf-search-row :deep(.search-pill input) {
  font-size: var(--font-size-sm);
}

.wf-list-count {
  flex: none;
}

.workflow-cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(260 * var(--dp)), 1fr));
  gap: var(--space-2);
}

.workflow-card {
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
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.workflow-card-more {
  flex: none;
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
  padding: 0;
  line-height: 1;
}

.workflow-card-more:hover {
  color: var(--text-primary);
}

/* 描述最多两行：卡片高度靠它拉开层次，但不能被长描述撑开。 */
.workflow-card-desc {
  margin: 0;
  font-size: var(--font-size-xs);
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
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-fact {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
}

.wf-fact-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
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
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}

/* 状态胶囊：行内排版，圆点用 vertical-align 跟文字的中线对齐。
   不用 flex 居中——flex 居中的是「行盒」，中文字形在行盒里偏上，胶囊上下
   留白会一边大一边小，看起来像文字没居中。行高收窄到 1.4，胶囊贴着文字，
   多出来的空白也不会把这点偏差放大。 */
.workflow-card-run {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  /* 行高 1 + 等量上下内边距：行盒和字形一样高，胶囊上下留白才会一样多。
     行高放大（1.4/1.6）时多出来的空白按字体度量分，中文字形实际偏上，
     看起来就是「字没居中、下面空一截」。 */
  line-height: 1;
  padding: 4px 7px 4px 6px;
  border-radius: 999px;
  background: var(--bg-primary);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}

.workflow-dot {
  flex: none;
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: currentColor;
}

/* 光学微调：中文字形的墨迹比行盒的中线高约 1px（字体的上伸比下伸多），
   行高再准也会看着偏上。往下挪 1px 让墨迹、圆点、胶囊三者的中线对齐。
   只挪文字，圆点仍由 flex 居中——两者本来就不该差这一下。 */
.workflow-card-run-label {
  position: relative;
  top: 1.5px;
}

.workflow-card-run[data-tone='running'],
.workflow-card-run[data-tone='waiting'] {
  color: var(--color-yellow, #a16207);
  background: color-mix(in srgb, var(--color-yellow, #a16207) 12%, transparent);
}

.workflow-card-run[data-tone='ok'] {
  color: var(--color-success, #2f9e44);
  background: color-mix(in srgb, var(--color-success, #2f9e44) 12%, transparent);
}

.workflow-card-run[data-tone='bad'] {
  color: var(--color-red, #d33);
  background: color-mix(in srgb, var(--color-red, #d33) 12%, transparent);
}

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

.workflow-rename-input {
  width: calc(100% - 2 * var(--space-4));
  margin: var(--space-3) var(--space-4);
}
</style>
