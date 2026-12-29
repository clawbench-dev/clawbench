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
    <div v-else-if="sessions.length === 0" class="global-session-empty">
      <Inbox :size="36" class="global-session-empty-icon" aria-hidden="true" />
      <div class="global-session-empty-title">{{ t('session.globalEmptyTitle') }}</div>
      <div class="global-session-empty-desc">{{ t('session.globalEmptyDesc') }}</div>
    </div>
    <template v-else>
      <div
        v-for="(session, index) in sessions"
        :key="session.projectPath + '\u0000' + session.id"
        class="global-session-row"
        :class="{ 'is-running': isRunning(session) }"
      >
        <!-- Same bottom-edge comet as the project list (v-running-sweep). -->
        <span v-if="isRunning(session)" class="global-session-running-line">
          <i v-running-sweep class="global-session-running-band"></i>
        </span>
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
          <span class="global-session-main">
            <span class="global-session-title-line">
              <span class="global-session-title">{{ session.title }}</span>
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
          <!-- Right-hand status slot, same language as the project list:
               pending shield / unread dot. Running rows render nothing here
               (the bottom-edge comet carries progress). -->
          <span
            v-if="sessionStatus(session)"
            class="global-session-status"
            :class="`is-${sessionStatus(session)}`"
            :title="t(sessionStatus(session) === 'pending' ? 'session.statusPending' : 'session.statusUnread')"
            :aria-label="t(sessionStatus(session) === 'pending' ? 'session.statusPending' : 'session.statusUnread')"
            role="img"
          >
            <ShieldAlert v-if="sessionStatus(session) === 'pending'" :size="14" />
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

    <div ref="sentinelRef" class="global-session-sentinel" aria-hidden="true"></div>
    <div v-if="loadingMore" class="global-session-loading-more">{{ t('common.loading') }}</div>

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
        <div class="context-menu-item" @click.stop="togglePin">
          <component :is="contextMenu.pinned ? PinOff : Pin" :size="14" />
          {{ contextMenu.pinned ? t('common.unpin') : t('common.pin') }}
        </div>
        <div class="context-menu-item" @click.stop="renameFromMenu">
          <PencilLine :size="14" />
          {{ t('common.rename') }}
        </div>
        <div class="context-menu-item" @click.stop="openTagDialogFromMenu">
          <Tags :size="14" />
          {{ t('common.setTags') }}
        </div>
        <div
          v-if="canMoveFromMenu"
          class="context-menu-item"
          data-menu-item="move-project"
          @click.stop="openMoveDialogFromMenu"
        >
          <FolderInput :size="14" />
          {{ t('sessionMove.title') }}
        </div>
        <div
          v-if="shareAllowed && canShareFromMenu"
          class="context-menu-item"
          :class="{ active: isSessionShared(contextMenu.sessionId) }"
          @click.stop="openShareDialogFromMenu"
        >
          <MessageSquareShare :size="14" />
          {{ t('sessionShare.button') }}
          <span v-if="isSessionShared(contextMenu.sessionId)" class="wrap-check">✓</span>
        </div>
        <div class="context-menu-item" @click.stop="archiveFromMenu">
          <Archive :size="14" />
          {{ t('common.archive') }}
        </div>
        <div class="context-menu-divider" />
        <div class="context-menu-item danger" @click.stop="destroyFromMenu">
          <Trash2 :size="14" />
          {{ t('chat.actions.destroySession') }}
        </div>
      </div>
      <div v-if="contextMenu.visible" class="ctx-overlay" @click="closeContextMenu" />
    </Teleport>

    <SessionMoveDialog
      :open="moveDialog.open"
      :session-id="moveDialog.sessionId"
      :current-path="moveDialog.currentPath"
      :project-path="moveDialog.projectPath"
      @close="moveDialog.open = false"
      @moved="handleSessionMoved"
    />
    <SessionTagDialog
      :open="tagDialog.open"
      :session-id="tagDialog.sessionId"
      :project-path="tagDialog.projectPath"
      :initial-tags="tagDialog.initialTags"
      @close="tagDialog.open = false"
    />
    <SessionShareDialog
      :open="shareDialog.open"
      :session-id="shareDialog.sessionId"
      :project-path="shareDialog.projectPath"
      @close="shareDialog.open = false"
    />
  </div>
</template>

<script setup>
import { ref, reactive, computed, watch, nextTick } from 'vue'
import { RunningSweepDirective } from '@/directives/runningSweep'
import { useI18n } from 'vue-i18n'
import { Folder, Users, MoreVertical, Archive, Trash2, ShieldAlert, Pin, PinOff, PencilLine, Tags, FolderInput, MessageSquareShare, Inbox } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import SessionMoveDialog from '@/components/session/SessionMoveDialog.vue'
import SessionTagDialog from '@/components/session/SessionTagDialog.vue'
import SessionShareDialog from '@/components/session/SessionShareDialog.vue'
import { useAgents } from '@/composables/useAgents'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { useInfiniteScroll } from '@/composables/useInfiniteScroll'
import { useDialog } from '@/composables/useDialog.ts'
import { useToast } from '@/composables/useToast'
import { useSessionIdentity, renameSessionById } from '@/composables/useSessionIdentity.ts'
import { useSessionShare } from '@/composables/useSessionShare'
import { useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { buildRenameGenerateOptions } from '@/utils/sessionRename'
import { baseName } from '@/utils/path.ts'
import { apiPatch } from '@/utils/api.ts'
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

const vRunningSweep = RunningSweepDirective

const emit = defineEmits(['select'])
const { t } = useI18n()
const { getAgentBackend, getAgentName, getAgentAvatar, getAgentModel } = useAgents()
const dialog = useDialog()
const toast = useToast()
const sessionIdentity = useSessionIdentity()
const { isSessionShared } = useSessionShare()
const shareAllowed = useShareKindAllowed('sessions')
const listRef = ref(null)
const sentinelRef = ref(null)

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

function sessionStatus(session) {
  if (session?.pendingCard) return 'pending'
  if ((session?.unreadCount ?? 0) > 0) return 'unread'
  return ''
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

const { arm: armSentinel, disarm: disarmSentinel } = useInfiniteScroll({
  target: () => sentinelRef.value,
  root: () => listRef.value,
  threshold: 0.1,
  rootMargin: '120px',
  canLoad: () => props.hasMore && !props.loadingMore && !props.loading,
  onLoad: () => emit('load-more'),
})

watch(
  () => [props.sessions.length, props.hasMore, props.loading],
  async () => {
    await nextTick()
    if (props.sessions.length > 0 && props.hasMore) armSentinel()
    else disarmSentinel()
  },
  { immediate: true },
)

watch(() => props.currentSessionId, async (id) => {
  if (!id) return
  await nextTick()
  scrollActiveIntoView()
})

defineExpose({ scrollActiveIntoView })

// ── Row menu (archive / delete) ──
const contextMenu = reactive({ visible: false, x: 0, y: 0, sessionId: '', backend: '', projectPath: '', title: '', running: false, pinned: false, sessionType: '' })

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
  contextMenu.pinned = !!session.pinned
  contextMenu.sessionType = session.sessionType || 'chat'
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

function findSession(sessionId) {
  return props.sessions.find(s => s.id === sessionId)
}

const canMoveFromMenu = computed(() => {
  const type = contextMenu.sessionType || 'chat'
  return type === 'chat' || type === 'group' || type === 'workflow' || type === 'workflow_cron'
})

const canShareFromMenu = computed(() => {
  const type = contextMenu.sessionType || 'chat'
  return type !== 'workflow' && type !== 'workflow_cron'
})

async function togglePin() {
  const { sessionId, pinned, projectPath } = contextMenu
  closeContextMenu()
  if (!sessionId) return
  const next = !pinned
  const session = findSession(sessionId)
  if (session) session.pinned = next
  try {
    await apiPatch(
      `/api/ai/session/update?session_id=${encodeURIComponent(sessionId)}&project_path=${encodeURIComponent(projectPath)}`,
      { pinned: next },
    )
    store.state.sessionListVersion++
  } catch (err) {
    if (session) session.pinned = pinned
    appLog.e('GlobalSessionList', 'Failed to toggle pin:', err)
  }
}

async function renameFromMenu() {
  const { sessionId, projectPath } = contextMenu
  closeContextMenu()
  const session = findSession(sessionId)
  if (!session) return
  const current = session.title || ''
  const newTitle = await dialog.prompt(
    t('chat.sessionRename.prompt'),
    {
      title: t('chat.sessionRename.title'),
      value: current,
      placeholder: t('chat.sessionRename.placeholder'),
      confirmText: t('common.confirm'),
      cancelText: t('common.cancel'),
      ...buildRenameGenerateOptions(sessionId, projectPath),
    },
  )
  if (newTitle === null || newTitle.trim() === '' || newTitle.trim() === current) return
  const ok = await renameSessionById(sessionId, newTitle, projectPath)
  if (ok) session.title = newTitle.trim()
}

const moveDialog = reactive({ open: false, sessionId: '', currentPath: '', projectPath: '' })
function openMoveDialogFromMenu() {
  const { sessionId, projectPath } = contextMenu
  closeContextMenu()
  moveDialog.sessionId = sessionId
  moveDialog.currentPath = projectPath
  moveDialog.projectPath = projectPath
  moveDialog.open = true
}
function handleSessionMoved(targetPath) {
  const movedId = moveDialog.sessionId
  toast.show(t('sessionMove.success', { name: baseName(targetPath) }), {
    icon: 'folder',
    type: 'success',
    duration: 2000,
  })
  if (movedId && movedId === props.currentSessionId) {
    const session = findSession(movedId)
    emit('select', movedId, session?.backend, targetPath)
    return
  }
  store.state.sessionListVersion++
}

const tagDialog = reactive({ open: false, sessionId: '', projectPath: '', initialTags: [] })
function openTagDialogFromMenu() {
  const { sessionId, projectPath } = contextMenu
  closeContextMenu()
  const session = findSession(sessionId)
  tagDialog.sessionId = sessionId
  tagDialog.projectPath = projectPath
  tagDialog.initialTags = (session?.tags || []).map(tag => tag.name)
  tagDialog.open = true
}

const shareDialog = reactive({ open: false, sessionId: '', projectPath: '' })
function openShareDialogFromMenu() {
  const { sessionId, projectPath } = contextMenu
  closeContextMenu()
  if (!shareAllowed.value) { notifyFeatureDisabled(); return }
  shareDialog.sessionId = sessionId
  shareDialog.projectPath = projectPath
  shareDialog.open = true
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
.global-session-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: calc(6 * var(--dp));
  padding: calc(48 * var(--dp)) calc(20 * var(--dp));
  text-align: center;
  color: var(--text-muted, #8a93a3);
}
.global-session-empty-icon {
  color: color-mix(in srgb, var(--text-primary) 22%, transparent);
  margin-bottom: calc(2 * var(--dp));
}
.global-session-empty-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary, #5b6472);
}
.global-session-empty-desc {
  font-size: var(--font-size-xs);
  line-height: 1.6;
  max-width: 24em;
}
.global-session-sentinel {
  height: 1px;
}
.global-session-loading-more {
  padding: calc(8 * var(--dp));
  text-align: center;
  font-size: var(--font-size-xs);
  color: var(--text-muted, #8a93a3);
}
.global-session-row {
  position: relative;
  display: flex;
  align-items: stretch;
  min-width: 0;
  overflow: hidden;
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
.global-session-running-line {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: calc(3 * var(--dp));
  overflow: hidden;
  pointer-events: none;
  z-index: 1;
}
.global-session-running-line::before {
  content: '';
  position: absolute;
  inset: 0;
  background: var(--running-track);
}
.global-session-running-band {
  display: block;
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  width: 38%;
  background: linear-gradient(90deg, transparent, var(--running-comet) 72%, var(--running-head));
  filter: drop-shadow(0 0 calc(4 * var(--dp)) var(--running-comet));
  transform: translateX(-105.26%);
}
.global-session-status {
  flex-shrink: 0;
  width: calc(14 * var(--dp));
  height: calc(14 * var(--dp));
  margin-left: var(--space-4);
  align-self: center;
  box-sizing: border-box;
}
.global-session-status.is-pending {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--status-dot-pending, #f59e0b);
  animation: global-session-status-pulse 1.6s ease-in-out infinite;
}
.global-session-status.is-unread {
  border-radius: 50%;
  background: radial-gradient(circle, var(--status-dot, #ef4444) 4px, transparent 4px);
}
@keyframes global-session-status-pulse {
  0%, 100% { transform: scale(1); opacity: 1; }
  50% { transform: scale(1.18); opacity: 0.45; }
}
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
  align-self: flex-start;
  align-items: center;
  gap: calc(4 * var(--dp));
  width: fit-content;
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
