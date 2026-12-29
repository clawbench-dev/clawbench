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
      <SessionRow
        v-for="(session, index) in sessions"
        :key="session.projectPath + '\u0000' + session.id"
        :data-session-id="session.id"
        :data-project-path="session.projectPath"
        :class="{
          active: session.id === currentSessionId,
          running: isRunning(session),
          pinned: !!session.pinned,
          'session-row-active': listNav.activeIndex.value === index,
        }"
        :session="session"
        :active="session.id === currentSessionId"
        :running="isRunning(session)"
        :blocked="!!session.pendingCard"
        :status="sessionStatus(session)"
        :show-project-tag="true"
        :project-label="projectLabel(session)"
        :project-style="projectStyle(session)"
        @select="select(session)"
        @menu="showMenuFromButton"
      />
    </template>

    <div ref="sentinelRef" class="global-session-sentinel" aria-hidden="true"></div>
    <div v-if="loadingMore" class="global-session-loading-more">{{ t('common.loading') }}</div>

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
import { useI18n } from 'vue-i18n'
import {
  Inbox, Archive, Trash2, Pin, PinOff, PencilLine, Tags, FolderInput, MessageSquareShare,
} from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import SessionRow from '@/components/session/SessionRow.vue'
import SessionMoveDialog from '@/components/session/SessionMoveDialog.vue'
import SessionTagDialog from '@/components/session/SessionTagDialog.vue'
import SessionShareDialog from '@/components/session/SessionShareDialog.vue'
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
import { projectTagStyle, projectTagLabels } from '@/utils/projectTag'

const props = defineProps({
  sessions: { type: Array, default: () => [] },
  loading: { type: Boolean, default: false },
  currentSessionId: String,
  currentProjectPath: String,
  runningSessionIds: { type: Set, default: () => new Set() },
  isActive: { type: Boolean, default: true },
  hasMore: { type: Boolean, default: false },
  loadingMore: { type: Boolean, default: false },
})

const emit = defineEmits(['select', 'load-more'])
const { t } = useI18n()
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

function sessionStatus(session) {
  if (session?.pendingCard) return 'pending'
  if ((session?.unreadCount ?? 0) > 0) return 'unread'
  return ''
}

// Duplicate-basename projects get their abbreviated path appended; colours are
// deterministic per project path.
const projectLabels = computed(() => projectTagLabels(props.sessions))
function projectLabel(session) {
  return projectLabels.value.get(session.projectPath) || session.projectName || session.projectPath || ''
}
function projectStyle(session) {
  return projectTagStyle(session.projectPath || '')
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
  scrollSelector: '.session-item',
  scrollContainer: () => listRef.value,
})

useListKeys({ isOpen: () => props.isActive, nav: listNav })
watch(() => props.sessions.length, () => listNav.reset())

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
  const el = listRef.value?.querySelector('.session-row.active')
  if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ behavior: 'auto', block: 'nearest' })
})

// ── Row menu ──
const contextMenu = reactive({ visible: false, x: 0, y: 0, sessionId: '', backend: '', projectPath: '', title: '', running: false, pinned: false, sessionType: '' })

function closeContextMenu() { contextMenu.visible = false }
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
    icon: 'folder', type: 'success', duration: 2000,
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

function afterRemoved(sessionId, projectPath, data) {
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
.global-session-sentinel { height: 1px; }
.global-session-loading-more {
  padding: calc(8 * var(--dp));
  text-align: center;
  font-size: var(--font-size-xs);
  color: var(--text-muted, #8a93a3);
}
.global-session-skeleton { padding: var(--space-2) calc(12 * var(--dp)); }
</style>
