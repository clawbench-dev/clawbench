<template>
  <div ref="listRef" class="global-session-list">
    <PanelSkeleton
      v-if="loading && sessions.length === 0"
      class="global-session-skeleton"
      variant="list"
      :rows="8"
      :meta="false"
      :label="t('common.loading')"
    />
    <div v-else-if="sessions.length === 0" class="session-empty">{{ t('session.globalEmpty') }}</div>
    <template v-else>
      <button
        v-for="(session, index) in sessions"
        :key="session.projectPath + '\u0000' + session.id"
        type="button"
        class="global-session-item"
        :class="{
          active: session.id === currentSessionId,
          'is-running': isRunning(session),
          'is-current-project': session.projectPath === currentProjectPath,
          'nav-active': listNav.activeIndex.value === index,
        }"
        :data-session-id="session.id"
        :data-project-path="session.projectPath"
        @click="select(session)"
      >
        <span class="global-session-status">
          <span v-if="isRunning(session)" class="global-session-spin" aria-hidden="true"></span>
          <span
            v-else-if="session.pendingCard"
            class="global-session-dot is-pending"
            :title="t('session.statusPending')"
            role="img"
          ></span>
          <span
            v-else-if="session.unreadCount > 0"
            class="global-session-dot is-unread"
            :title="t('session.statusUnread')"
            role="img"
          ></span>
          <span v-else class="global-session-dot is-idle" aria-hidden="true"></span>
        </span>
        <span class="global-session-main">
          <span class="global-session-title-line">
            <span class="global-session-title">{{ session.title }}</span>
            <span v-if="session.unreadCount > 0" class="global-session-badge">{{ session.unreadCount }}</span>
            <span v-if="session.pendingCard" class="global-session-badge is-pending">{{ t('session.statusPending') }}</span>
          </span>
          <span class="global-session-meta">
            <span v-if="session.sessionType === 'group'" class="global-session-agent">
              <Users :size="12" />
              <GroupMemberStack :members="session.groupMembers || []" />
            </span>
            <span v-else class="global-session-agent">
              <AgentIcon
                :backend="agentBackend(session)"
                :name="agentName(session)"
                :avatar="agentAvatar(session)"
                size="sm"
              />
              {{ agentName(session) }}
            </span>
            <span v-if="modelLabel(session)" class="global-session-sep">·</span>
            <span v-if="modelLabel(session)" class="global-session-model">{{ modelLabel(session) }}</span>
            <span class="global-session-time">{{ formatRelativeTime(session.updatedAt) }}</span>
          </span>
          <span
            class="global-session-project"
            :class="{ 'is-current': session.projectPath === currentProjectPath }"
            :title="session.projectPath"
          >
            <Folder :size="11" />
            {{ session.projectName }}
          </span>
        </span>
      </button>
    </template>
  </div>
</template>

<script setup>
import { ref, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Folder, Users } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import { useAgents } from '@/composables/useAgents'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { formatRelativeTime } from '@/utils/format.ts'

const props = defineProps({
  sessions: { type: Array, default: () => [] },
  loading: { type: Boolean, default: false },
  currentSessionId: String,
  currentProjectPath: String,
  runningSessionIds: { type: Set, default: () => new Set() },
  isActive: { type: Boolean, default: true },
})

const emit = defineEmits(['select'])
const { t } = useI18n()
const { getAgentBackend, getAgentName, getAgentAvatar, getAgentModel } = useAgents()
const listRef = ref(null)

function isRunning(session) {
  return session.running || props.runningSessionIds.has(session.id)
}

function agentName(session) {
  return session?.agentName || getAgentName(session?.agentId) || ''
}

function agentBackend(session) {
  return getAgentBackend(session?.agentId) || session?.backend || ''
}

function agentAvatar(session) {
  return getAgentAvatar(session?.agentId) || session?.agentAvatar || ''
}

function modelLabel(session) {
  const id = session?.model
  if (!id) return ''
  const model = session.agentId ? getAgentModel(session.agentId, id) : undefined
  return model?.name || id
}

function select(session) {
  if (!session) return
  emit('select', session.id, session.backend, session.projectPath)
}

const listNav = useListNav({
  getCount: () => props.sessions.length,
  onConfirm: (idx) => {
    const session = props.sessions[idx]
    if (session) select(session)
  },
  scrollSelector: '.global-session-item',
  scrollContainer: () => listRef.value,
})

useListKeys({
  isOpen: () => props.isActive,
  nav: listNav,
})

watch(() => props.sessions.length, () => listNav.reset())

function scrollActiveIntoView() {
  const el = listRef.value?.querySelector('.global-session-item.active')
  if (el && typeof el.scrollIntoView === 'function') {
    el.scrollIntoView({ behavior: 'auto', block: 'nearest' })
    return true
  }
  return false
}

watch(() => props.currentSessionId, async (id) => {
  if (!id) return
  await nextTick()
  scrollActiveIntoView()
})

defineExpose({ scrollActiveIntoView })
</script>

<style scoped>
.global-session-list {
  display: flex;
  flex-direction: column;
  padding: var(--space-2) 0 var(--space-6);
}
.global-session-item {
  position: relative;
  width: 100%;
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  display: flex;
  align-items: flex-start;
  gap: calc(8 * var(--dp));
  padding: calc(8 * var(--dp)) calc(12 * var(--dp)) calc(9 * var(--dp)) calc(14 * var(--dp));
}
.global-session-item:hover {
  background: color-mix(in srgb, var(--text-primary) 4%, transparent);
}
.global-session-item.active {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
}
.global-session-item.active .global-session-title {
  color: var(--accent-color, #0066cc);
}
.global-session-item.nav-active {
  outline: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 45%, transparent);
  outline-offset: -1px;
}
.global-session-item:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: -2px;
}
.global-session-item.is-running::after {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(2 * var(--dp));
  background: linear-gradient(90deg, transparent, var(--status-dot-running, #10b981), #60a5fa, transparent);
  background-size: 200% 100%;
  animation: global-session-sweep 1.6s linear infinite;
  opacity: .85;
  pointer-events: none;
}
@keyframes global-session-sweep {
  from { background-position: 200% 0; }
  to { background-position: -200% 0; }
}
.global-session-status {
  width: calc(14 * var(--dp));
  flex-shrink: 0;
  padding-top: calc(3 * var(--dp));
  display: flex;
  justify-content: center;
}
.global-session-spin {
  width: calc(11 * var(--dp));
  height: calc(11 * var(--dp));
  border-radius: 50%;
  border: 2px solid color-mix(in srgb, var(--status-dot-running, #10b981) 28%, transparent);
  border-top-color: var(--status-dot-running, #10b981);
  animation: global-session-spin .9s linear infinite;
}
@keyframes global-session-spin {
  to { transform: rotate(360deg); }
}
.global-session-dot {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  margin-top: calc(4 * var(--dp));
}
.global-session-dot.is-unread { background: var(--status-dot, #ef4444); }
.global-session-dot.is-pending { background: var(--status-dot-pending, #f59e0b); }
.global-session-dot.is-idle { background: transparent; }
.global-session-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
}
.global-session-title-line {
  display: flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  min-width: 0;
}
.global-session-title {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  line-height: calc(18 * var(--dp));
  font-weight: var(--font-weight-medium);
  color: var(--text-primary, #1a1a1a);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.global-session-badge {
  flex-shrink: 0;
  min-width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  padding: 0 calc(4 * var(--dp));
  border-radius: calc(8 * var(--dp));
  background: var(--status-dot, #ef4444);
  color: #fff;
  font-size: var(--font-size-2xs);
  line-height: calc(16 * var(--dp));
  text-align: center;
  font-weight: var(--font-weight-semibold);
  font-variant-numeric: tabular-nums;
}
.global-session-badge.is-pending {
  background: color-mix(in srgb, var(--status-dot-pending, #f59e0b) 16%, transparent);
  color: var(--status-dot-pending, #b45309);
  border: 1px solid color-mix(in srgb, var(--status-dot-pending, #f59e0b) 42%, transparent);
}
.global-session-meta {
  display: flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  min-width: 0;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-muted, #8a93a3);
}
.global-session-agent {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  flex-shrink: 0;
  color: var(--text-secondary, #5b6472);
}
.global-session-sep {
  color: var(--text-muted, #b6bdc9);
  flex-shrink: 0;
}
.global-session-model {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.global-session-time {
  margin-left: auto;
  flex-shrink: 0;
  font-variant-numeric: tabular-nums;
}
.global-session-project {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  max-width: 100%;
  padding: calc(1 * var(--dp)) calc(6 * var(--dp)) calc(1 * var(--dp)) calc(5 * var(--dp));
  border-radius: var(--radius-xs, 5px);
  background: color-mix(in srgb, var(--text-primary) 7%, transparent);
  color: var(--text-secondary, #5b6472);
  font-size: var(--font-size-xs);
  line-height: calc(16 * var(--dp));
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.global-session-project.is-current {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  color: var(--accent-color, #0066cc);
}
.global-session-skeleton {
  padding: var(--space-2) calc(12 * var(--dp));
}
</style>
