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
      <div
        v-for="(session, index) in sessions"
        :key="session.projectPath + '\u0000' + session.id"
        class="global-session-row"
      >
        <button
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
        <button
          type="button"
          class="global-session-more-btn"
          :title="t('common.moreActions')"
          :aria-label="t('common.moreActions')"
          @click.stop="showMenuFromButton($event, session)"
        >
          <MoreVertical :size="15" />
        </button>
      </div>
    </template>

    <!-- Session actions for rows from other projects. Only archive/delete are
         offered here: pin/rename/tags/move are scoped to the project they are
         issued from, while these two accept ?project_path= directly. -->
    <Teleport to="body">
      <div
        v-if="contextMenu.visible"
        class="context-menu visible"
        :style="{ left: contextMenu.x + 'px', top: contextMenu.y + 'px' }"
        @click.stop
        @contextmenu.prevent.stop
      >
        <div class="context-menu-item" @click.stop="archiveFromMenu">
          <Archive :size="14" />
          {{ t('chat.actions.archiveSession') }}
        </div>
        <div class="context-menu-divider" />
        <div class="context-menu-item danger" @click.stop="destroyFromMenu">
          <Trash2 :size="14" />
          {{ t('chat.actions.destroySession') }}
        </div>
      </div>
      <div v-if="contextMenu.visible" class="ctx-overlay" @click="closeContextMenu" />
    </Teleport>
  </div>
</template>

<script setup>
import { ref, reactive, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Folder, Users, MoreVertical, Archive, Trash2 } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import { useAgents } from '@/composables/useAgents'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { useDialog } from '@/composables/useDialog.ts'
import { useToast } from '@/composables/useToast'
import { useSessionIdentity } from '@/composables/useSessionIdentity.ts'
import { toFixedCSS } from '@/composables/useSettingsConfig'
import { clampMenuToViewport, visibleContextMenu } from '@/utils/contextMenuClamp'
import { store } from '@/stores/app.ts'
import { appLog } from '@/utils/appLog'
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
const dialog = useDialog()
const toast = useToast()
const sessionIdentity = useSessionIdentity()
const listRef = ref(null)

const pendingOps = new Set()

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

// ── Row menu (archive / delete) ──
const contextMenu = reactive({ visible: false, x: 0, y: 0, sessionId: '', backend: '', projectPath: '', title: '', running: false })

function closeContextMenu() {
  contextMenu.visible = false
}

function clampContextMenu() {
  const pos = clampMenuToViewport(contextMenu, visibleContextMenu())
  contextMenu.x = pos.x
  contextMenu.y = pos.y
}

function showMenuFromButton(event, session) {
  const btn = event.currentTarget
  const rect = btn?.getBoundingClientRect?.()
  contextMenu.visible = true
  contextMenu.x = toFixedCSS(rect ? rect.right : (event.clientX ?? 0))
  contextMenu.y = toFixedCSS(rect ? rect.bottom : (event.clientY ?? 0))
  contextMenu.sessionId = session.id
  contextMenu.backend = session.backend || ''
  contextMenu.projectPath = session.projectPath || ''
  contextMenu.title = session.title || ''
  contextMenu.running = isRunning(session)
  nextTick(() => clampContextMenu())
}

function afterRemoved(sessionId, projectPath, data) {
  // Global list refreshes through this version bump (useCrossProjectSessions
  // watches it). Only the current project's header count belongs to this
  // project; another project's count is not ours to store.
  if (projectPath === store.state.projectRoot && typeof data?.sessionCount === 'number') {
    store.state.sessionCount = data.sessionCount
  }
  if (sessionId === sessionIdentity.currentSessionId.value) {
    void sessionIdentity.leaveGoneSession(sessionId, data?.replacementSessionId)
  }
  store.state.sessionListVersion++
}

async function archiveFromMenu() {
  const { sessionId, backend, projectPath } = contextMenu
  closeContextMenu()
  if (!sessionId || pendingOps.has(sessionId)) return
  const confirmed = await dialog.confirm(
    t(contextMenu.running ? 'session.confirmArchiveRunning' : 'session.confirmArchive'),
    { confirmText: t('chat.actions.archiveSession') },
  )
  if (!confirmed) return
  pendingOps.add(sessionId)
  try {
    const resp = await fetch(
      `/api/ai/session/archive?session_id=${encodeURIComponent(sessionId)}&backend=${encodeURIComponent(backend)}&project_path=${encodeURIComponent(projectPath)}`,
      { method: 'DELETE' },
    )
    const data = await resp.json()
    if (data.ok) {
      afterRemoved(sessionId, projectPath, data)
      toast.show(t('chat.session.archived', { count: data.sessionCount ?? '', max: store.state.sessionMaxCount }), { icon: 'archive', type: 'success', duration: 2000 })
    } else {
      toast.show(t('chat.session.archiveFailed'), { icon: 'warning', type: 'error' })
    }
  } catch (err) {
    appLog.e('GlobalSessionList', 'Failed to archive session:', err)
    toast.show(t('chat.session.archiveFailed'), { icon: 'warning', type: 'error' })
  } finally {
    pendingOps.delete(sessionId)
  }
}

async function destroyFromMenu() {
  const { sessionId, projectPath, title } = contextMenu
  closeContextMenu()
  if (!sessionId || pendingOps.has(sessionId)) return
  const confirmed = await dialog.confirm(
    t(contextMenu.running ? 'session.confirmDestroyRunning' : 'session.confirmDestroy', { title: title || t('session.unnamed') }),
    { confirmText: t('chat.actions.destroySession'), title: t('chat.actions.destroySession'), dangerous: true },
  )
  if (!confirmed) return
  pendingOps.add(sessionId)
  try {
    const base = `/api/ai/session/destroy?session_id=${encodeURIComponent(sessionId)}&project_path=${encodeURIComponent(projectPath)}`
    let resp = await fetch(base, { method: 'DELETE' })
    let data = await resp.json()
    if (resp.status === 409 && data.code === 'SessionUsedByTasks') {
      const names = Array.isArray(data.taskNames) ? data.taskNames.join(', ') : ''
      const confirmedAgain = await dialog.confirm(
        t('chat.session.destroyUsedByTasks', { names }),
        { dangerous: true, confirmText: t('chat.session.destroyConfirm') },
      )
      if (!confirmedAgain) return
      resp = await fetch(`${base}&force=1`, { method: 'DELETE' })
      data = await resp.json()
    }
    if (data.ok) {
      afterRemoved(sessionId, projectPath, data)
      toast.show(t('chat.session.destroyed'), { icon: 'delete', type: 'success', duration: 2000 })
    } else {
      toast.show(t('chat.session.destroyFailed'), { icon: 'warning', type: 'error' })
    }
  } catch (err) {
    appLog.e('GlobalSessionList', 'Failed to destroy session:', err)
    toast.show(t('chat.session.destroyFailed'), { icon: 'warning', type: 'error' })
  } finally {
    pendingOps.delete(sessionId)
  }
}
</script>

<style scoped>
.global-session-list {
  display: flex;
  flex-direction: column;
  padding: var(--space-2) 0 var(--space-6);
}
.global-session-row {
  display: flex;
  align-items: stretch;
  min-width: 0;
}
.global-session-item {
  position: relative;
  flex: 1;
  min-width: 0;
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  display: flex;
  align-items: flex-start;
  gap: calc(8 * var(--dp));
  padding: calc(8 * var(--dp)) calc(4 * var(--dp)) calc(9 * var(--dp)) calc(14 * var(--dp));
}
.global-session-row:hover .global-session-item {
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
.global-session-more-btn {
  flex-shrink: 0;
  width: calc(28 * var(--dp));
  border: none;
  background: transparent;
  color: var(--text-muted, #8a93a3);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-sm, 6px);
}
.global-session-more-btn:hover {
  background: color-mix(in srgb, var(--text-primary) 6%, transparent);
  color: var(--text-primary, #1a1a1a);
}
.global-session-more-btn:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: -2px;
}
.global-session-skeleton {
  padding: var(--space-2) calc(12 * var(--dp));
}
</style>
