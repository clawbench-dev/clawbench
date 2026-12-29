<template>
  <div class="task-list-page">
    <!-- Compact header: breadcrumb + refresh + create button.
         The breadcrumb is NOT inside the ActionBar: its crumbs are clickable
         navigation, and a fixed-width, scrollable control inside the bar made
         the fold decision depend on how long the task name happens to be. -->
    <div class="list-header">
      <TaskBreadcrumb />
      <ActionBar class="list-header-actions" mode="menu" align="end" size="header" v-tip>
        <RefreshButton class="header-btn refresh-btn" :loading="loading" :disabled="loading" :title="t('common.refresh')" @click="refresh">
        </RefreshButton>
        <button class="header-btn clear-unread-btn" :class="{ active: hasUnread }" :disabled="!hasUnread" @click="markAllTasksRead" :title="t('task.clearUnread')">
          <CheckCheck :size="14" />
        </button>
        <button class="create-btn is-primary" @click="$emit('create')" :title="t('task.form.createTitle')">
          <Plus :size="16" />
        </button>
      </ActionBar>
    </div>
    <!-- Status filter. Three chips rather than a dropdown: the whole set is
         three items and the choice is a view mode, so hiding two of them behind
         a menu would cost a tap just to see what the options are. Hidden when
         there are no tasks at all — the empty state already carries the only
         useful action there. -->
    <div
      v-if="tasks.length > 0"
      class="task-filter-bar"
      role="group"
      :aria-label="t('task.filter.label')"
    >
      <button
        v-for="f in FILTER_OPTIONS"
        :key="f.value"
        class="task-filter-chip"
        :class="{ active: statusFilter === f.value }"
        :data-filter="f.value"
        :aria-pressed="statusFilter === f.value"
        @click="setFilter(f.value)"
      >
        {{ t(f.labelKey) }}
      </button>
    </div>
    <div class="task-list-body">
      <div v-if="loading && tasks.length === 0" class="task-loading task-loading--skeleton">
        <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('common.loading')" />
      </div>
      <EmptyState
        v-else-if="tasks.length === 0"
        :icon="CalendarX"
        :title="t('task.noTasks')"
        :desc="t('task.noTasksDesc')"
      >
        <template #action>
          <button class="fbtn fbtn-primary" data-action="task-empty-create" @click="onCreate">
            <Plus :size="14" />
            <span>{{ t('task.form.createTitle') }}</span>
          </button>
        </template>
      </EmptyState>
      <div v-else class="task-items-container">
        <!-- Everything is filtered out: say which filter is hiding the rows and
             give the one-tap way back, rather than an empty scroll area. -->
        <div v-if="filteredTasks.length === 0" class="task-filter-empty">
          <span>{{ t('task.filter.empty', { filter: t(currentFilterLabelKey) }) }}</span>
          <button class="task-filter-empty-btn" data-action="task-filter-show-all" @click="setFilter('all')">
            {{ t('task.filter.showAll') }}
          </button>
        </div>
        <div
          v-for="task in filteredTasks"
          :key="task.id"
          class="task-item"
          :class="[task.status, { 'has-unread': task.unreadCount > 0, 'is-running': task.runningCount > 0 }]"
          :draggable="isWideScreen"
          @dragstart="onTaskDragStart(task, $event)"
          @dragend="cleanupDragGhost()"
          @click="$emit('select', task.id)"
        >
          <div class="task-item-main">
            <div class="task-item-header">
              <AgentIcon class="task-item-icon" :backend="getAgentBackend(task.agentId)" :name="getAgentName(task.agentId)" :avatar="getAgentAvatar(task.agentId)" size="md" />
              <!-- Trigger-type badge. This is the only element that names *what*
                   starts the task: the meta line below is cron-only, and the
                   summary line only ever shows a schedule or a repository. -->
              <span
                class="task-trigger-badge"
                :class="triggerBadgeClass(task)"
              >{{ triggerBadgeLabel(task) }}</span>
              <span class="task-item-name">{{ task.name }}</span>
              <span v-if="task.runningCount > 0" class="task-item-running-dot" :title="t('task.exec.running')"></span>
              <span v-if="task.unreadCount > 0" class="task-item-unread count-badge">{{ task.unreadCount }}</span>
            </div>
            <!-- Schedule + repeat. Cron-only, for two reasons:
                 - An event task has no schedule, and its repeat mode is inert —
                   the backend never exhausts it (scheduler.go's event-task
                   branch), so "不限次数" would be fabricated.
                 - Its subscription list can run to dozens of characters, which
                   the .cron span's max-width then truncated mid-word while
                   shoving the neighbouring repeat label far to the right, so
                   event rows never lined up with cron rows.
                 The subscription detail lives in the task overview. -->
            <div v-if="task.triggerMode !== 'event' && task.triggerMode !== 'email' && task.triggerMode !== 'webhook'" class="task-item-meta">
              <div class="meta-item cron" :title="task.cronExpr">
                <Clock class="meta-icon" :size="12" />
                <span>{{ humanizeCron(task.cronExpr) }}</span>
              </div>
              <div class="meta-item repeat">
                <Repeat class="meta-icon" :size="12" />
                <span>{{ repeatLabel(task.repeatMode, task.maxRuns) }}</span>
                <span v-if="task.repeatMode !== 'unlimited'" class="task-progress">({{ task.runCount }}/{{ task.maxRuns || 1 }})</span>
              </div>
            </div>
            <!-- Trigger summary line. The icon sits inside each branch because
                 the two modes mean different things: a cron task is defined by
                 *when* it runs (a clock), an event task by *what* it watches.

                 The event branch lists the subscribed events: that is what
                 actually fires the task, and it is what the user chose. The
                 repository is deliberately not shown — every event task in a
                 project watches the same project binding, so it is a property
                 of the project rather than of the row, and repeating it on each
                 row told the user nothing about *this* task.

                 The icon stays inside each branch because an unconditional
                 Clock told an event task's user it has a schedule, which it
                 never does — the backend leaves nextRunAt null for event tasks
                 (scheduler.go's event-task branch). -->
            <div v-if="task.triggerMode === 'event'" class="task-item-next">
              <Zap class="meta-icon" :size="12" />
              <span class="task-item-events" :title="eventRowLabel(task)">{{ eventRowLabel(task) }}</span>
              <span v-if="task.script" class="task-gate-flag">{{ t('task.gateScriptChip') }}</span>
            </div>
            <div v-else-if="task.triggerMode === 'email'" class="task-item-next">
              <Mail class="meta-icon" :size="12" />
              <span class="task-item-events" :title="mailRowLabel(task)">{{ mailRowLabel(task) }}</span>
              <span v-if="task.script" class="task-gate-flag">{{ t('task.gateScriptChip') }}</span>
            </div>
            <div v-else-if="task.triggerMode === 'webhook'" class="task-item-next">
              <Webhook class="meta-icon" :size="12" />
              <span class="task-item-events">{{ t('task.form.triggerWebhook') }}</span>
              <span v-if="task.script" class="task-gate-flag">{{ t('task.gateScriptChip') }}</span>
            </div>
            <div v-else class="task-item-next">
              <Clock class="meta-icon" :size="12" />
              <span v-if="task.nextRunAt">{{ t('task.nextRun', { time: formatDateTimeWithYear(task.nextRunAt) }) }}</span>
              <span v-else>{{ t('task.nextRunNone') }}</span>
              <span v-if="task.script" class="task-gate-flag">{{ t('task.gateScriptChip') }}</span>
            </div>
          </div>
          <!-- Right rail: lifecycle pill on top, row actions at the bottom.
               Both ends are anchored to the card's own edges, so the rail
               stretches with the left column's height instead of leaving the
               lower-right corner empty. -->
          <div class="task-item-right">
            <span class="task-item-status" :class="task.status">{{ statusLabel(task.status) }}</span>
            <!-- Quote this task into a conversation. Dragging the row already
                 did this, but a drag is invisible — every other quotable
                 object has a button, and the task list was one of the two
                 places it could not be found. -->
            <button
              class="task-quote-btn"
              :title="t('file.header.quoteInChat')"
              :aria-label="t('file.header.quoteInChat')"
              @click.stop="quoteTask(task)"
            >
              <MessageSquare :size="14" />
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { Plus, CalendarX, Clock, Repeat, CheckCheck, Zap, Mail, MessageSquare, Webhook } from 'lucide-vue-next'
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useTaskTab } from '@/composables/useTaskTab'
import { useAgents } from '@/composables/useAgents'
import { humanizeCron, repeatLabel, statusLabel, formatDateTimeWithYear } from '@/utils/format'
import { eventTypesSummary } from '@/utils/forgeEventLabels'
import { store } from '@/stores/app'
import TaskBreadcrumb from '@/components/task/TaskBreadcrumb.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { startQuoteDrag, taskDragPayload } from '@/utils/quoteDrag'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion.ts'
import { cleanupDragGhost } from '@/utils/attachDrag'
import { localConfig } from '@/composables/useSettingsConfig'

const { t } = useI18n()

const { isWideScreen } = useWideScreenLayout()
const { loadTasks, markAllTasksRead } = useTaskTab()
const { loadAgents, getAgentBackend, getAgentName, getAgentAvatar } = useAgents()

interface TaskItem {
  id: number
  name: string
  agentId: string
  status: string
  cronExpr: string
  repeatMode: string
  maxRuns: number
  runCount: number
  runningCount: number
  unreadCount: number
  nextRunAt?: string
  // Trigger mode: 'cron' (default/absent) or 'event'.
  triggerMode?: string
  // Gating script body; non-empty means the run is gated by a script.
  script?: string
  mailFrom?: string
  mailSubject?: string
  mailBody?: string
  mailHasAttachment?: boolean
  // Comma-separated event subscription; only meaningful for an event task.
  eventTypes?: string
}

// What fires an event task, in the user's own terms. The subscription can be
// long ("Issues · Opened · Pull requests · Merged · …"), so the cell truncates
// and the full text stays reachable via the title attribute.
function eventRowLabel(task: TaskItem): string {
  return eventTypesSummary(task.eventTypes) || t('task.form.eventTypesNone')
}

/** Badge text/colour for the three trigger kinds. */
function triggerBadgeLabel(task: TaskItem): string {
  if (task.triggerMode === 'event') return t('task.form.triggerEvent')
  if (task.triggerMode === 'email') return t('task.form.triggerEmail')
  if (task.triggerMode === 'webhook') return t('task.form.triggerWebhook')
  return t('task.form.triggerCron')
}

function triggerBadgeClass(task: TaskItem): string {
  if (task.triggerMode === 'event') return 'is-event'
  if (task.triggerMode === 'email') return 'is-mail'
  if (task.triggerMode === 'webhook') return 'is-webhook'
  return 'is-cron'
}

/**
 * One-line summary of the mail gates. Empty gates are omitted rather than
 * rendered as "from: any", so a task with no gates reads as "every new message"
 * instead of a list of blanks.
 */
function mailRowLabel(task: TaskItem): string {
  const parts: string[] = []
  if (task.mailFrom) parts.push(t('task.mail.gateFrom', { v: task.mailFrom }))
  if (task.mailSubject) parts.push(t('task.mail.gateSubject', { v: task.mailSubject }))
  if (task.mailBody) parts.push(t('task.mail.gateBody', { v: task.mailBody }))
  if (task.mailHasAttachment) parts.push(t('task.mail.gateAttachment'))
  if (parts.length === 0) return t('task.mail.noGates')
  return parts.join(' · ')
}

const tasks = computed(() => store.state.tasks as unknown as TaskItem[])

// ── Status filter (设置 → 任务 → 任务列表默认筛选) ──

type TaskStatusFilter = 'all' | 'enabled' | 'paused'

const FILTER_OPTIONS: { value: TaskStatusFilter; labelKey: string }[] = [
  { value: 'all', labelKey: 'task.filter.all' },
  { value: 'enabled', labelKey: 'task.filter.enabled' },
  { value: 'paused', labelKey: 'task.filter.paused' },
]

function normalizeFilter(value: unknown): TaskStatusFilter {
  return value === 'enabled' || value === 'paused' ? value : 'all'
}

const statusFilter = ref<TaskStatusFilter>(normalizeFilter(localConfig.tasksDefaultFilter))

/**
 * Whether the user has picked a filter in this view.
 *
 * The configured default only applies while they have not: changing it in
 * settings must reach an already-open list, but it must never override a choice
 * the user just made in the toolbar.
 */
let userPickedFilter = false

function setFilter(next: TaskStatusFilter) {
  userPickedFilter = true
  statusFilter.value = next
}

watch(() => localConfig.tasksDefaultFilter, (value) => {
  if (userPickedFilter) return
  statusFilter.value = normalizeFilter(value)
})

const currentFilterLabelKey = computed(
  () => FILTER_OPTIONS.find(f => f.value === statusFilter.value)!.labelKey,
)

/**
 * Rows the list shows. 启用 is the status that actually fires (the scheduler only
 * runs `active` tasks) and 暂停 is `paused`; a completed task is neither, so it
 * appears only under 全部. The filter names states — it does not quietly fold
 * finished work into one of them.
 */
const filteredTasks = computed(() => {
  if (statusFilter.value === 'all') return tasks.value
  const wanted = statusFilter.value === 'enabled' ? 'active' : 'paused'
  return tasks.value.filter(task => task.status === wanted)
})
const hasUnread = computed(() => store.state.taskUnreadCount > 0)
const loading = ref(false)

const emit = defineEmits<{
  create: []
  select: [taskId: number]
}>()

/** Empty-state action: same event the header's create button sends. */
function onCreate() {
  emit('create')
}

/**
 * Start dragging a scheduled task into the chat: dropping it stages a quote card
 * for that task (no annotation). The task id is the locator, which is what lets
 * the card jump back to the task's detail view.
 */
function onTaskDragStart(task: { id: number; name?: string }, e: DragEvent) {
  if (!startQuoteDrag(e, taskDragPayload(task))) {
    // Nothing usable to drag — cancel rather than start an empty drag.
    e.preventDefault()
  }
}

/**
 * Quote a task from the row's button: same payload as the drag, but through the
 * shared quote bar so the user can annotate it or send it to another
 * conversation. The bar is a global singleton, so nothing has to be plumbed up
 * through TaskTab.
 */
const quoteQuestion = useQuoteQuestion()

function quoteTask(task: { id: number; name?: string }) {
  const payload = taskDragPayload(task)
  if (!payload) return
  quoteQuestion.openComposer({ quote: payload, label: payload.filePath })
}

async function refresh() {
  if (loading.value) return
  loading.value = true
  try {
    // Minimum spin duration so the refresh animation is always visible,
    // even when the API responds almost instantly.
    await Promise.all([
      Promise.all([loadTasks(), loadAgents()]),
      new Promise(resolve => setTimeout(resolve, 600)),
    ])
  } finally {
    loading.value = false
  }
}

defineExpose({ refresh })

onMounted(refresh)
</script>

<style scoped>
.task-list-page {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--panel-page-bg);
}

/* Compact header — unified with detail/form/history/settings/proxy headers */
.list-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  gap: var(--space-3);
}

/* Takes the room the breadcrumb leaves. It must be WIDER than its own buttons,
   otherwise the bar can never conclude "the labels fit" (its measured width is
   exactly its content) and the text labels would never appear. Shrinking below
   that is what triggers folding. */
.list-header-actions {
  flex: 1 1 auto;
}

/* ── Status filter ──
   Same pill language as the stats range chips (`.stats-chip`): a short,
   mutually-exclusive view choice sitting inline above a list. Scoped here
   because that rule lives inside its own component. */
.task-filter-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
}
.task-filter-chip {
  flex-shrink: 0;
  border: 1px solid var(--border-color);
  background: var(--bg-elevated, var(--bg-primary));
  color: var(--text-secondary);
  border-radius: var(--radius-full);
  padding: calc(3 * var(--dp)) calc(11 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: calc(18 * var(--dp));
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base), border-color var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}
@media (hover: hover) {
  .task-filter-chip:hover {
    border-color: var(--accent-color);
    color: var(--text-primary);
  }
}
.task-filter-chip.active {
  background: var(--accent-color, #4f8cff);
  border-color: var(--accent-color, #4f8cff);
  color: #fff;
}
.task-filter-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-9) var(--space-6);
  color: var(--text-muted);
  font-size: var(--font-size-md);
  text-align: center;
}
.task-filter-empty-btn {
  border: 1px solid var(--border-color);
  background: transparent;
  color: var(--accent-color);
  border-radius: var(--radius-full);
  padding: calc(4 * var(--dp)) calc(14 * var(--dp));
  font-size: var(--font-size-sm);
  cursor: pointer;
}

/* Create button — the one primary action in this bar, hence `.is-primary`. */
.create-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}



/* Header icon button. Size, radius, colour, hover and press all come from the
   shared ActionBar row rules (size="header"); this block used to restate every
   one of them (28 / radius-lg / secondary colour / its own hover / a press
   scale) and every one of those declarations lost to the shared rules — the
   file said one thing and the screen showed another. Only what the shared
   rules do not set lives here. */
.header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}

.header-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.task-list-body {
  flex: 1;
  overflow-y: auto;
  padding: var(--panel-body-pad, var(--space-5, 10px));
  /* Column flex so the shared empty state can take the body height; the card
     list is a single auto-height child, so it still starts at the top. */
  display: flex;
  flex-direction: column;
}

.task-items-container {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.task-loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-6);
  height: 100%;
  color: var(--text-muted, #999);
  font-size: var(--font-size-lg);
}

/* The skeleton fills the list and aligns with the real cards; centring it would
   shrink the placeholder to its content. */
.task-loading--skeleton {
  align-items: stretch;
  justify-content: flex-start;
  gap: 0;
  /* The wrapper already sits inside `.task-list-body` (8dp); 10dp more lands
     the placeholder on `.task-item`'s text edge. */
  --panel-skeleton-inset: calc(10 * var(--dp));
}

.task-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: var(--space-5);
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition: all var(--duration-slow) ease;
  position: relative;
  overflow: hidden;
}

@media (hover: hover) {
  .task-item:hover {
    border-color: var(--accent-color, #0066cc);
    box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.04);
  }
}

.task-item:active {
  background: var(--bg-tertiary, #eef1f4);
  transform: translateY(0);
}

.task-item.completed {
  opacity: var(--opacity-soft);
  background: var(--bg-tertiary, #f1f3f5);
}

.task-item-main {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

.task-item-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.task-item-icon {
  flex-shrink: 0;
  vertical-align: middle;
}

/* Trigger-type badge. Kept visually distinct from the status pill on the right
   (which reports lifecycle) and from the meta icons (which are grey) — this is
   the one element that answers "what starts this task?" at a glance.

   The label carries the meaning; colour is a secondary cue. Text uses
   --text-primary rather than the hue token because several themes define
   --color-info/--color-purple as soft pastels (everforest-light's #7fbbb3 on
   #f2e9d0 measures 1.7:1), which would make this badge unreadable exactly
   where it matters. Tinting the background and border instead keeps the two
   modes distinguishable without depending on low-contrast text. */
.task-trigger-badge {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: 1px var(--space-3);
  border-radius: var(--radius-full);
  border: 1px solid transparent;
  flex-shrink: 0;
  line-height: var(--line-height-normal);
  white-space: nowrap;
}

.task-trigger-badge.is-cron {
  color: var(--text-primary, #1a1a1a);
  background: color-mix(in srgb, var(--color-info, #1f6feb) 18%, transparent);
  border-color: color-mix(in srgb, var(--color-info, #1f6feb) 45%, transparent);
}

.task-trigger-badge.is-event {
  color: var(--text-primary, #1a1a1a);
  background: color-mix(in srgb, var(--color-purple, #7c3aed) 18%, transparent);
  border-color: color-mix(in srgb, var(--color-purple, #7c3aed) 45%, transparent);
}

.task-trigger-badge.is-mail {
  color: var(--text-primary, #1a1a1a);
  background: color-mix(in srgb, var(--color-success, #16a34a) 18%, transparent);
  border-color: color-mix(in srgb, var(--color-success, #16a34a) 45%, transparent);
}

.task-trigger-badge.is-webhook {
  color: var(--text-primary, #1a1a1a);
  background: color-mix(in srgb, var(--color-warning, #d97706) 18%, transparent);
  border-color: color-mix(in srgb, var(--color-warning, #d97706) 45%, transparent);
}

.task-item-name {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}

.task-item-unread {
  font-weight: var(--font-weight-semibold);
  background: var(--accent-color, #0066cc);
  color: #fff;
}

.task-item.has-unread {
  border-left: 3px solid var(--accent-color, #0066cc);
}

.task-item.has-unread .task-item-icon {
  /* static accent highlight, no animation */
  filter: drop-shadow(0 0 calc(3 * var(--dp)) color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent));
}

/* When both unread and running, keep the unread left border + icon highlight
 * but also apply running border pulse via box-shadow to avoid animation conflict */
.task-item.has-unread.is-running {
  border-left: 3px solid var(--accent-color, #0066cc);
  animation: task-card-running 2s ease-in-out infinite;
}

.task-item.has-unread.is-running .task-item-icon {
  filter: drop-shadow(0 0 calc(3 * var(--dp)) color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent));
}

.task-item-status {
  font-size: var(--font-size-2xs);
  padding: calc(3 * var(--dp)) var(--space-3);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-semibold);
  flex-shrink: 0;
  text-transform: uppercase;
  letter-spacing: 0.02em;
}

.task-item-status.active {
  background: rgba(34, 197, 94, 0.12);
  color: #16a34a;
}

.task-item-status.paused {
  background: rgba(234, 179, 8, 0.12);
  color: #ca8a04;
}

.task-item-status.completed {
  background: rgba(156, 163, 175, 0.15);
  color: #6b7280;
}

.task-item-running-dot {
  width: calc(10 * var(--dp));
  height: calc(10 * var(--dp));
  border-radius: 50%;
  background: var(--color-green, #22c55e);
  flex-shrink: 0;
  animation: task-running-pulse 0.8s ease-in-out infinite;
}

@keyframes task-running-pulse {
  0%, 100% { opacity: 1; box-shadow: 0 0 0 0 rgba(34, 197, 94, 0.5); }
  50% { opacity: var(--opacity-soft); box-shadow: 0 0 10px 4px rgba(34, 197, 94, 0.3); }
}

.task-item.is-running {
  background: rgba(34, 197, 94, 0.05);
  animation: task-card-running 2s ease-in-out infinite;
}

@keyframes task-card-running {
  0%, 100% { border-color: var(--border-color, #e5e5e5); }
  50% { border-color: rgba(34, 197, 94, 0.35); }
}

.task-item-meta {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #666);
  min-width: 0;
  flex-wrap: wrap;
}

.meta-item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.meta-icon {
  color: var(--text-muted, #999);
}

/* The cron label is either "Daily HH:MM" or a raw 5-field expression — at most
   ~12 characters, so it never needs truncating. The max-width cap that used to
   live here only ever clipped the event subscription line, which the row no
   longer renders. */

.task-progress {
  color: var(--accent-color, #0066cc);
  font-weight: var(--font-weight-medium);
  margin-left: calc(2 * var(--dp));
}

.task-item-next {
  display: flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  background: var(--bg-primary, #fff);
  padding: calc(4 * var(--dp)) calc(8 * var(--dp));
  border-radius: calc(4 * var(--dp));
  border: 1px solid var(--border-color, #e5e5e5);
  width: fit-content;
  max-width: 100%;
}

/* A subscription can list several kinds and transitions and get long;
   truncate rather than widen the row. The full value stays available via the
   title attribute. */
.task-item-events {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

/* Marks a row whose run is gated by a script. Sits on the summary line so all
   three trigger kinds can show it without a fourth line of its own. */
.task-gate-flag {
  flex-shrink: 0;
  padding: 0 calc(4 * var(--dp));
  border-radius: calc(3 * var(--dp));
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}

/* Stretches the card's full content height so the pill anchors to the top
   edge and the quote action anchors to the bottom edge — the row's lower-right
   corner reads as part of the card instead of dead space. */
.task-item-right {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  justify-content: space-between;
  gap: calc(6 * var(--dp));
  flex-shrink: 0;
  align-self: stretch;
  margin-left: calc(10 * var(--dp));
}

/* Row-level "quote into a conversation" action. Hidden until the row is hovered
   so the list keeps its density; always visible on touch, where there is no
   hover at all. */
.task-quote-btn {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  opacity: 0;
  transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
}

.task-item:hover .task-quote-btn,
.task-quote-btn:focus-visible {
  opacity: 1;
}

@media (hover: none) {
  .task-quote-btn { opacity: 1; }
}

@media (hover: hover) {
  .task-quote-btn:hover {
    color: var(--accent-color, #0066cc);
    background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  }
}
</style>
