<template>
  <div class="delegate-panel" :class="{ expanded: !collapsed }">
    <button type="button" class="delegate-header" :aria-expanded="!collapsed" @click="collapsed = !collapsed">
      <Network :size="14" />
      <span class="delegate-title">{{ state.groupName }}</span>
      <span v-if="waitingCount" class="delegate-waiting">{{ t('delegate.status.waiting_approval') }} {{ waitingCount }}</span>
      <span class="delegate-count">{{ runningCount }}/{{ state.members.length }}</span>
      <ChevronDown v-if="collapsed" :size="12" />
      <ChevronUp v-else :size="12" />
    </button>
    <div v-if="!collapsed" class="delegate-roster">
      <div v-for="{ member, task } in rows" :key="member.id" class="delegate-row">
        <button type="button" class="delegate-member" @click="openMember(member)">
          <span class="delegate-identity">
            <strong>{{ member.name }}</strong>
            <span>{{ getAgentName(member.agentId) }}</span>
          </span>
          <span class="delegate-status" :class="{ 'delegate-waiting': member.status === 'waiting_approval' }">
            {{ t(`delegate.status.${member.status === 'idle' && task ? task.status : member.status}`) }}
          </span>
          <span v-if="task" class="delegate-summary" :title="task.task">{{ task.task }}</span>
          <span v-if="task?.warning" class="delegate-warning">
            <AlertTriangle :size="14" />{{ task.warning }}
          </span>
        </button>
        <button v-if="task && isActiveTask(task)" type="button" class="icon-btn icon-btn--danger"
          :title="t('delegate.stopTask')" :disabled="stopping.includes(task.id)" @click="stop(task.id)">
          <Square :size="14" />
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, ChevronDown, ChevronUp, Network, Square } from 'lucide-vue-next'
import { useAgents } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import { isActiveTask, stopTask, type MemberState, type SessionState } from './api'

const props = defineProps<{ state: SessionState }>()
const emit = defineEmits<{ open: [sessionId: string]; refresh: [] }>()
const { t } = useI18n()
const { getAgentName } = useAgents()
const toast = useToast()
const collapsed = ref(true)
const stopping = ref<string[]>([])
const runningCount = computed(() => props.state.members.filter(m => m.status === 'running' || m.status === 'waiting_approval').length)
const waitingCount = computed(() => props.state.members.filter(m => m.status === 'waiting_approval').length)
const rows = computed(() => props.state.members.map(member => {
  const tasks = props.state.tasks.filter(task => task.memberId === member.id)
  return { member, task: tasks.find(task => task.status === 'running') || tasks.find(isActiveTask) || tasks[0] }
}))

function openMember(member: MemberState) {
  if (member.sessionId) emit('open', member.sessionId)
  else toast.show(t('delegate.noTaskYet'), { type: 'info' })
}

async function stop(id: string) {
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
  flex-shrink: 0;
  margin: var(--space-3) var(--chat-content-card-gutter);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
}
.delegate-panel.expanded {
  background: var(--bg-secondary);
  border-radius: var(--radius-sm);
}
.delegate-header, .delegate-member {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  min-width: 0;
  padding: var(--space-3) var(--space-5);
  border: 0;
  background: transparent;
  color: var(--text-secondary);
  font: inherit;
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
}
.delegate-title {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.delegate-header > svg {
  flex-shrink: 0;
}
.delegate-count, .delegate-status {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
}
.delegate-roster {
  max-height: calc(240 * var(--dp));
  overflow-y: auto;
}
.delegate-row {
  display: flex;
  align-items: center;
  border-top: 1px solid var(--border-color);
  padding-right: var(--space-3);
}
.delegate-member {
  flex: 1;
  flex-wrap: wrap;
}
.delegate-member:hover {
  background: var(--bg-tertiary);
}
.delegate-identity {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow-wrap: anywhere;
}
.delegate-identity strong {
  color: var(--text-primary);
}
.delegate-identity span, .delegate-summary, .delegate-warning {
  font-size: var(--font-size-xs);
}
.delegate-summary, .delegate-warning {
  flex-basis: 100%;
  min-width: 0;
  overflow-wrap: anywhere;
}
.delegate-summary {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.delegate-warning, .delegate-waiting {
  color: var(--color-orange);
}
.delegate-warning {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
</style>
