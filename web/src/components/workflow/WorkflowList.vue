<template>
  <div class="workflow-list">
    <div class="panel-head wf-list-header">
      <span class="workflow-list-title">{{ t('workflow.list.title') }}</span>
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

    <PanelSkeleton v-if="loading" class="workflow-list-skeleton" variant="list" :rows="6" :meta="true" :label="t('common.loading')" />

    <EmptyState
      v-else-if="items.length === 0"
      :icon="Workflow"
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

    <div v-else class="workflow-cards">
      <article
        v-for="wf in items"
        :key="wf.id"
        class="workflow-card"
        :data-workflow-id="wf.id"
        @click="$emit('open', wf.id)"
      >
        <div class="workflow-card-head">
          <span class="workflow-card-name">{{ wf.name }}</span>
          <button
            class="workflow-card-more"
            :title="t('common.moreActions')"
            @click.stop="openMenu($event, wf)"
          >
            <MoreVertical :size="14" />
          </button>
        </div>
        <div class="workflow-card-meta">
          <span class="workflow-card-stat">
            <Network :size="12" />
            {{ t('workflow.list.nodeCount', { n: wf.nodeCount }) }}
          </span>
          <span v-if="agentNames(wf).length" class="workflow-card-stat">
            <Bot :size="12" />
            {{ agentNames(wf).join(t('common.listSeparator')) }}
          </span>
        </div>
        <div class="workflow-card-foot">
          <span class="workflow-card-run" data-tone="muted">
            {{ t('workflow.list.updatedAt', { time: formatRelativeTime(wf.updatedAt) }) }}
          </span>
        </div>
      </article>
    </div>

    <!-- Template picker -->
    <ModalDialog :open="pickerOpen" :title="t('workflow.list.new')" @close="pickerOpen = false">
      <div class="workflow-template-list">
        <button
          v-for="opt in TEMPLATE_OPTIONS"
          :key="opt.id"
          type="button"
          class="workflow-template-card"
          :data-template="opt.id"
          :disabled="creating"
          @click="createFromTemplate(opt.id)"
        >
          <span class="workflow-template-title">{{ t(opt.titleKey) }}</span>
          <span class="workflow-template-desc">{{ t(opt.descKey) }}</span>
        </button>
      </div>
    </ModalDialog>

    <ModalDialog
      :open="renameOpen"
      :title="t('common.rename')"
      @close="renameOpen = false"
    >
      <input
        v-model="renameValue"
        class="workflow-rename-input"
        :placeholder="t('workflow.list.namePlaceholder')"
        @keydown.enter="submitRename"
      />
      <template #footer>
        <button class="fbtn" @click="renameOpen = false">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-primary" :disabled="!renameValue.trim()" @click="submitRename">{{ t('common.save') }}</button>
      </template>
    </ModalDialog>

    <ModalDialog
      :open="deleteOpen"
      :title="t('workflow.list.deleteTitle')"
      @close="deleteOpen = false"
    >
      <p class="workflow-delete-text">{{ t('workflow.list.deleteConfirm', { name: deleteTarget?.name || '' }) }}</p>
      <p class="workflow-delete-hint">{{ t('workflow.list.deleteHint') }}</p>
      <template #footer>
        <button class="fbtn" @click="deleteOpen = false">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-danger" :disabled="busy" @click="submitDelete">{{ t('common.delete') }}</button>
      </template>
    </ModalDialog>

    <Teleport to="body">
      <div
        v-if="menu.visible"
        class="context-menu visible"
        :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
        @click.stop
      >
        <div class="context-menu-item" @click.stop="startRename()">{{ t('common.rename') }}</div>
        <div class="context-menu-item" @click.stop="startDuplicate()">{{ t('workflow.list.duplicate') }}</div>
        <div class="context-menu-divider" />
        <div class="context-menu-item danger" @click.stop="startDelete()">{{ t('common.delete') }}</div>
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
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bot, MoreVertical, Network, Plus, Workflow } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { appLog } from '@/utils/appLog'
import { formatRelativeTime } from '@/utils/format'
import {
  createWorkflow,
  deleteWorkflow,
  duplicateWorkflow,
  listWorkflows,
  renameWorkflow,
  type WorkflowSummary,
} from './api'
import { buildTemplateGraph, TEMPLATE_OPTIONS, type TemplateId } from './templates'
import { useAgents } from '@/composables/useAgents'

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

const pickerOpen = ref(false)
const renameOpen = ref(false)
const renameValue = ref('')
const renameTarget = ref<WorkflowSummary | null>(null)
const deleteOpen = ref(false)
const deleteTarget = ref<WorkflowSummary | null>(null)

const menu = ref({ visible: false, x: 0, y: 0, target: null as WorkflowSummary | null })

const { getAgent, getAgentName } = useAgents()

/** Agent ids → display names. Unknown ids (deleted agent) show the raw id. */
const agentNames = (wf: WorkflowSummary): string[] => wf.agents.slice(0, 3).map((id) => (getAgent(id) ? getAgentName(id) : id))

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

onMounted(() => {
  void load()
})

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
    const detail = await createWorkflow({
      name: defaultTemplateName(id),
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

function startRename() {
  renameTarget.value = menuTarget.value
  renameValue.value = menuTarget.value?.name || ''
  closeMenu()
  renameOpen.value = true
}

async function submitRename() {
  const target = renameTarget.value
  if (!target || !renameValue.value.trim()) return
  busy.value = true
  try {
    await renameWorkflow(target.id, renameValue.value.trim())
    target.name = renameValue.value.trim()
    renameOpen.value = false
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

function startDelete() {
  deleteTarget.value = menuTarget.value
  closeMenu()
  deleteOpen.value = true
}

async function submitDelete() {
  const target = deleteTarget.value
  if (!target) return
  busy.value = true
  try {
    await deleteWorkflow(target.id)
    items.value = items.value.filter((w) => w.id !== target.id)
    deleteOpen.value = false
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
  overflow-y: auto;
  padding: var(--space-3);
}

.workflow-list-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin-bottom: var(--space-3);
}

.workflow-list-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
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

.workflow-cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(200 * var(--dp)), 1fr));
  gap: var(--space-2);
}

.workflow-card {
  display: flex;
  flex-direction: column;
  gap: calc(6 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-3);
  cursor: pointer;
  transition: border-color var(--duration-base), background var(--duration-base);
}

.workflow-card:hover {
  border-color: var(--accent-color);
  background: var(--bg-hover);
}

.workflow-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-2);
}

.workflow-card-name {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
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

.workflow-card-meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.workflow-card-stat {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
}

.workflow-card-foot {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.workflow-card-run {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.workflow-dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: currentColor;
}

.workflow-card-run[data-tone='running'],
.workflow-card-run[data-tone='waiting'] {
  color: var(--color-warning, #e08a00);
}

.workflow-card-run[data-tone='ok'] {
  color: var(--color-success, #2f9e44);
}

.workflow-card-run[data-tone='bad'] {
  color: var(--color-danger, #d33);
}

.workflow-card-run[data-tone='muted'] {
  color: var(--text-muted);
}

.workflow-template-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
}

.workflow-template-card {
  display: flex;
  flex-direction: column;
  gap: 2px;
  text-align: left;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-3);
  cursor: pointer;
}

.workflow-template-card:hover:not(:disabled) {
  border-color: var(--accent-color);
  background: var(--bg-hover);
}

.workflow-template-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.workflow-template-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.workflow-rename-input {
  width: calc(100% - 2 * var(--space-4));
  margin: var(--space-3) var(--space-4);
}

.workflow-delete-text,
.workflow-delete-hint {
  margin: 0;
  padding: 0 var(--space-4);
  font-size: var(--font-size-sm);
}

.workflow-delete-text {
  padding-top: var(--space-3);
  color: var(--text-primary);
}

.workflow-delete-hint {
  margin-top: var(--space-2);
  padding-bottom: var(--space-3);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
</style>
