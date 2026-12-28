<template>
  <div v-tip class="delegate-panel" :class="{ expanded: !collapsed }">
    <div class="delegate-bar" :class="{ 'is-waiting': collapsed && waiting.length }">
      <DelegateLight v-if="standby && !collapsed" frame />
      <button type="button" class="delegate-header" :aria-expanded="!collapsed" @click="collapsed = !collapsed">
        <Network :size="14" aria-hidden="true" />
        <span class="delegate-title" :title="state.groupName">{{ state.groupName }}</span>
        <span class="delegate-metrics">
          <DelegateLight v-if="!state.paused && standby && collapsed" />
          <span v-for="{ status, count, label } in waiting" :key="status" class="delegate-waiting"
            :title="label" :aria-label="`${label} ${count}`" role="img">
            <component :is="statusIcons[status]" :size="14" aria-hidden="true" />{{ count }}
          </span>
          <span class="delegate-count">{{ runningCount }}/{{ active.length }}</span>
        </span>
        <ChevronDown v-if="collapsed" :size="12" aria-hidden="true" />
        <ChevronUp v-else :size="12" aria-hidden="true" />
      </button>
      <button type="button" class="icon-btn delegate-control" :title="controlLabel" :aria-label="controlLabel"
        :disabled="controlling || !leadId" @click="toggleGroup">
        <Play v-if="state.paused" :size="14" aria-hidden="true" />
        <Pause v-else :size="14" aria-hidden="true" />
      </button>
      <span v-if="collapsed && !standby && !state.paused && !waiting.length && runningCount"
        class="delegate-track" aria-hidden="true">
        <i v-if="!reducedMotion" v-running-sweep />
      </span>
    </div>
    <div v-if="!collapsed" class="delegate-roster">
      <template v-for="(section, index) in [active, archived]" :key="index">
        <button v-if="index && section.length" type="button" class="delegate-header archive-toggle"
          :aria-expanded="showArchived" @click="showArchived = !showArchived">
          <Archive :size="14" />{{ t('delegate.archivedCount', { count: archived.length }) }}
          <ChevronUp v-if="showArchived" :size="14" /><ChevronDown v-else :size="14" />
        </button>
        <div v-for="{ member, agent, task, status, label, model, summary } in index && !showArchived ? [] : section" :key="member.id"
          class="delegate-row" :class="{ 'is-waiting': isWaiting(status) }" :data-status="status">
          <button type="button" class="delegate-member" :disabled="opening || member.archived" :data-tip="label" @click="openMember(member)">
            <AgentIcon :backend="agent?.backend || member.agentId" :name="agent?.name || member.agentId"
              :avatar="agent?.avatar" :title="agent?.name || member.agentId" size="lg" aria-hidden="true" />
            <span class="delegate-details">
              <span class="delegate-identity">
                <strong :title="member.name">{{ member.name }}</strong>
                <span v-if="agent?.name && agent.name !== member.name" class="delegate-agent" :title="agent.name">
                  {{ agent.name }}
                </span>
                <span v-if="task?.warning" role="img" class="delegate-warning" :title="task.warning" :aria-label="task.warning">
                  <AlertTriangle :size="14" aria-hidden="true" /><span>{{ task.warning }}</span>
                </span>
              </span>
              <span v-if="model" class="delegate-model-tag" :title="model">{{ model }}</span>
              <span class="delegate-summary" :title="summary">{{ summary }}</span>
            </span>
            <span class="delegate-status" role="img" :title="label" :aria-label="label">
              <component :is="statusIcons[status] ?? CircleDashed" :size="16" aria-hidden="true" />
            </span>
          </button>
          <div class="delegate-actions">
            <a v-if="task?.report" class="icon-btn" :href="reportUrl(leadId, task.id)" download
              :title="t('delegate.download')" :aria-label="t('delegate.download')">
              <Download :size="14" aria-hidden="true" />
            </a>
            <button v-if="task && canStop(task)" type="button" class="icon-btn icon-btn--danger"
              :title="t('delegate.stopTask')" :aria-label="t('delegate.stopTask')"
              :disabled="stopping.includes(task.id)" @click="stop(task.id)">
              <Square :size="14" aria-hidden="true" />
            </button>
            <button v-if="!member.dynamic" type="button" class="icon-btn" :disabled="changing || state.paused"
              :title="t('delegate.newSession')" :aria-label="t('delegate.newSession')" @click="change('create', member)">
              <MessageSquarePlus :size="15" />
            </button>
            <template v-if="member.archived">
              <button type="button" class="icon-btn" :disabled="changing || state.paused"
                :title="t('delegate.restoreSession')" :aria-label="t('delegate.restoreSession')" @click="change('restore', member)">
                <ArchiveRestore :size="15" />
              </button>
              <button type="button" class="icon-btn icon-btn--danger" :disabled="changing || state.paused"
                :title="t('delegate.deleteSession')" :aria-label="t('delegate.deleteSession')" @click="change('delete', member)">
                <Trash2 :size="15" />
              </button>
            </template>
            <button v-else-if="member.sessionId && !member.direct && !(task && canStop(task)) && status !== 'running' && !isWaiting(status)"
              type="button" class="icon-btn" :disabled="changing || state.paused"
              :title="t('delegate.archiveSession')" :aria-label="t('delegate.archiveSession')" @click="change('archive', member)">
              <Archive :size="15" />
            </button>
          </div>
          <span v-if="status === 'running'" class="delegate-track" aria-hidden="true">
            <i v-if="!reducedMotion" v-running-sweep />
          </span>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Activity, AlertTriangle, ChevronDown, ChevronUp, CircleCheck, CircleDashed, CirclePause,
  CircleSlash, CircleX, Clock, Download, MessageCircleQuestion, Network, Pause, Play, ShieldAlert,
  Archive, ArchiveRestore, MessageSquarePlus, Square, Trash2, UserRoundCheck,
} from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useAgents } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import DelegateLight from './DelegateLight.vue'
import { controlGroup, isActiveTask, manageWorker, openMemberSession, reportUrl, stopTask, type MemberState, type SessionState, type TaskState } from './api'

const props = defineProps<{ state: SessionState; leadId: string }>()
const emit = defineEmits<{ open: [sessionId: string]; refresh: [] }>()
const { t } = useI18n()
const { getAgent } = useAgents()
const toast = useToast()
const dialog = useDialog()
const changing = ref(false)
const showArchived = ref(false)
const collapsed = ref(true)
const controlling = ref(false)
const opening = ref(false)
let disposed = false
onBeforeUnmount(() => { disposed = true })
const controlLabel = computed(() => t(props.state.paused ? 'delegate.resumeGroup' : 'delegate.pauseGroup'))
const stopping = ref<string[]>([])

// The sweep uses Web Animations, so a CSS animation override cannot stop it.
const motionQuery = typeof window !== 'undefined' ? window.matchMedia?.('(prefers-reduced-motion: reduce)') : undefined
const reducedMotion = ref(motionQuery?.matches ?? false)
function syncMotion() {
  reducedMotion.value = motionQuery?.matches ?? false
}
motionQuery?.addEventListener?.('change', syncMotion)
onBeforeUnmount(() => motionQuery?.removeEventListener?.('change', syncMotion))

const statusIcons: Record<string, typeof CircleCheck> = {
  idle: CircleDashed,
  archived: Archive,
  queued: Clock,
  running: Activity,
  waiting_approval: ShieldAlert,
  waiting_user: UserRoundCheck,
  paused: CirclePause,
  done: CircleCheck,
  failed: CircleX,
  cancelled: CircleSlash,
  needs_input: MessageCircleQuestion,
}

function isWaiting(status: string) {
  return status === 'waiting_approval' || status === 'waiting_user'
}

function canStop(task: TaskState) {
  return isActiveTask(task) || task.status === 'paused'
}

function displayModel(member: MemberState, agent: ReturnType<typeof getAgent>) {
  const modelID = member.model
    || agent?.preferredModel
    || agent?.models?.find(model => model.default)?.id
    || agent?.models?.[0]?.id
    || ''
  return agent?.models?.find(model => model.id === modelID)?.name || modelID
}

const rows = computed(() => props.state.members.map(member => {
  const tasks = props.state.tasks.filter(task => task.memberId === member.id)
  const task = member.direct ? undefined : tasks.find(task => task.status === 'running') || tasks.find(canStop) || tasks[0]
  const current = member.status === 'idle' && task ? task.status : member.status
  const status = props.state.paused && (current === 'running' || current === 'queued' || isWaiting(current))
    ? 'paused' : current
  const agent = getAgent(member.agentId)
  return {
    member, task, status, agent,
    model: displayModel(member, agent),
    label: t(`delegate.status.${status}`),
    summary: member.direct ? t('delegate.directChat') : (member.title !== member.name && member.title) || task?.task || member.brief || t('delegate.noTaskYet'),
  }
}).sort((a, b) => Number(b.status === 'running') - Number(a.status === 'running')))
const active = computed(() => rows.value.filter(row => !row.member.archived))
const archived = computed(() => rows.value.filter(row => row.member.archived))
const childRows = computed(() => active.value.filter(row => !row.member.direct))
const childRunningCount = computed(() => childRows.value.filter(row => row.status === 'running').length)
const waiting = computed(() => ['waiting_user', 'waiting_approval'].map(status => ({
  status, count: childRows.value.filter(row => row.status === status).length, label: t(`delegate.status.${status}`),
})).filter(item => item.count))
const runningCount = computed(() => childRows.value.filter(row => row.status === 'running' || isWaiting(row.status)).length)
const standby = computed(() => !props.state.paused && !childRunningCount.value && !waiting.value.length && childRows.value.length > 0)

async function change(action: Parameters<typeof manageWorker>[1], member: MemberState) {
  const lead = props.leadId
  if (!lead || changing.value) return
  changing.value = true
  try {
    if (action === 'delete' && !await dialog.confirm(t('delegate.deleteSessionConfirm', { name: member.title || member.name }),
      { title: t('delegate.deleteSession') })) return
    if (disposed || lead !== props.leadId) return
    await manageWorker(lead, action, member)
    if (!disposed && lead === props.leadId) emit('refresh')
  } catch (err) {
    if (!disposed) toast.show(err instanceof Error ? err.message : String(err), { type: 'error' })
  } finally {
    changing.value = false
  }
}

async function openMember(member: MemberState) {
  const lead = props.leadId
  if (!lead || opening.value) return
  if (member.sessionId) return emit('open', member.sessionId)
  opening.value = true
  try {
    const { sessionId } = await openMemberSession(lead, member.id)
    if (!disposed && lead === props.leadId) emit('open', sessionId)
  } catch (err) {
    if (!disposed && lead === props.leadId) toast.show(err instanceof Error ? err.message : String(err), { type: 'error' })
  } finally {
    opening.value = false
  }
}

async function toggleGroup() {
  if (controlling.value || !props.leadId) return
  controlling.value = true
  try {
    await controlGroup(props.leadId, !props.state.paused)
    emit('refresh')
  } catch (err) {
    toast.show(String(err instanceof Error ? err.message : err), { type: 'error' })
  } finally {
    controlling.value = false
  }
}

async function stop(id: string) {
  if (stopping.value.includes(id)) return
  stopping.value.push(id)
  try {
    await stopTask(id)
    emit('refresh')
  } catch (err) {
    toast.show(String(err instanceof Error ? err.message : err), { type: 'error' })
  } finally {
    stopping.value = stopping.value.filter(taskId => taskId !== id)
  }
}
</script>

<style scoped>
.delegate-panel {
  container-type: inline-size;
  /* Reserve the header's natural height, even when metrics wrap. Only the roster floats. */
  position: relative;
  flex: none;
  margin: var(--space-3) var(--chat-content-card-gutter) 0;
  min-width: 0;
  z-index: 20;
  overflow: visible;
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
}
.delegate-panel.expanded {
  background: var(--bg-secondary);
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
}
.delegate-bar, .delegate-row {
  position: relative;
  display: flex;
  align-items: center;
  padding-right: var(--space-3);
}
.delegate-header, .delegate-member {
  display: flex;
  flex: 1;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-3) var(--space-3) var(--space-3) var(--space-5);
  border: 0;
  background: transparent;
  color: var(--text-secondary);
  font: inherit;
  font-size: var(--font-size-sm);
  line-height: 1.4;
  text-align: left;
  cursor: pointer;
}
.delegate-header:focus-visible, .delegate-member:focus-visible {
  outline: 1px solid var(--accent-color);
  outline-offset: -1px;
}
@media (hover: hover) {
  .delegate-header:hover, .delegate-member:hover {
    background: color-mix(in srgb, var(--text-primary) 6%, transparent);
  }
}
.delegate-title, .delegate-details {
  flex: 1;
  min-width: 0;
}
.delegate-header > svg, .delegate-warning > svg {
  flex: none;
}
.delegate-metrics {
  display: flex;
  flex: none;
  align-items: center;
  gap: var(--space-3);
}
.delegate-count, .delegate-waiting {
  flex: none;
  font-size: var(--font-size-xs);
  font-variant-numeric: tabular-nums;
}
.delegate-roster {
  position: absolute;
  top: 100%;
  left: -1px;
  right: -1px;
  max-height: min(calc(240 * var(--dp)), 35vh);
  overflow-y: auto;
  overscroll-behavior: contain;
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-top: 0;
  border-radius: 0 0 var(--radius-sm) var(--radius-sm);
  box-shadow: var(--shadow-md);
}
.delegate-row {
  border-top: 1px solid var(--border-color);
}
.archive-toggle {
  width: 100%;
  border-top: 1px solid var(--border-color);
}
.delegate-member {
  gap: var(--space-4);
}
.delegate-details {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-1);
}
.delegate-identity {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
}
.delegate-identity strong {
  color: var(--text-primary);
  font-weight: var(--font-weight-semibold);
}
.delegate-agent {
  flex-shrink: 2;
}
.delegate-agent, .delegate-summary, .delegate-warning {
  font-size: var(--font-size-xs);
}
.delegate-model-tag {
  display: inline-flex;
  align-items: center;
  width: fit-content;
  max-width: min(100%, calc(120 * var(--dp)));
  padding: 1px var(--space-2);
  border: 1px solid color-mix(in srgb, var(--text-muted) 20%, transparent);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-muted) 10%, transparent);
  color: var(--text-muted);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-medium);
}
.delegate-title, .delegate-identity strong, .delegate-agent, .delegate-summary, .delegate-warning span {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.delegate-warning {
  align-self: center;
  min-width: var(--icon-size-sm);
  max-width: 45%;
}
.delegate-warning, .delegate-waiting, .delegate-status, .delegate-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
}
.delegate-actions {
  flex: none;
  min-width: var(--toolbar-btn-size);
}
.delegate-status {
  flex: none;
}
@container (max-width: 20rem) {
  .delegate-row {
    flex-wrap: wrap;
  }
  .delegate-member {
    flex-basis: 100%;
  }
  .delegate-actions:not(:empty) {
    margin-left: auto;
    padding-bottom: var(--space-1);
  }
  .delegate-agent {
    display: none;
  }
}
@container (max-width: 14rem) {
  .delegate-header {
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    gap: var(--space-2);
  }
  .delegate-metrics {
    grid-area: 2 / 1 / 3 / -1;
    flex-wrap: wrap;
    gap: var(--space-2);
  }
  .delegate-member {
    gap: var(--space-2);
    padding-inline: var(--space-2);
  }
  .delegate-warning span {
    display: none;
  }
}
.delegate-warning, .delegate-waiting, .is-waiting .delegate-status,
[data-status="needs_input"] .delegate-status {
  color: var(--status-dot-pending);
}
[data-status="running"] .delegate-status {
  color: var(--running-head);
}
[data-status="done"] .delegate-status {
  color: var(--color-green);
}
[data-status="failed"] .delegate-status {
  color: var(--color-red);
}
.delegate-track, .is-waiting::after {
  position: absolute;
  inset: auto 0 0;
  height: calc(3 * var(--dp));
  overflow: hidden;
  background: var(--running-track);
  pointer-events: none;
}
/* The shared sweep's travel is expressed as a percentage of this 38% band. */
.delegate-track i {
  display: block;
  width: 38%;
  height: 100%;
  transform: translateX(-105.26%);
  background: linear-gradient(90deg, transparent, var(--running-comet) 72%, var(--running-head));
  filter: drop-shadow(0 0 calc(4 * var(--dp)) var(--running-comet));
}
.is-waiting::after {
  content: '';
  background: var(--pending-comet);
}
.is-waiting::after, .is-waiting .delegate-status, .delegate-waiting svg, [data-status="running"] .delegate-status {
  animation: delegate-pulse 1.7s ease-in-out infinite;
}
@keyframes delegate-pulse {
  0%, 100% { opacity: var(--opacity-muted); }
  50% { opacity: 1; }
}
@media (prefers-reduced-motion: reduce) {
  .is-waiting::after, .is-waiting .delegate-status, .delegate-waiting svg, [data-status="running"] .delegate-status {
    animation: none;
  }
  .delegate-track {
    background: var(--running-comet);
  }
}
</style>
