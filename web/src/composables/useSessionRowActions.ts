/**
 * useSessionRowActions — the ONE implementation of the session row ⋮ menu and
 * its actions, shared by the project list and the global list.
 *
 * Both lists differ only in where their rows come from; pin/rename/tags/move/
 * share/archive/delete behave identically and all pass the session's owning
 * project path so cross-project rows work without switching projects.
 */
import { reactive, computed, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { useDialog } from '@/composables/useDialog.ts'
import { useToast } from '@/composables/useToast'
import { useSessionIdentity, renameSessionById, clearUsageStateById } from '@/composables/useSessionIdentity.ts'
import { useSessionShare } from '@/composables/useSessionShare'
import { useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { buildRenameGenerateOptions } from '@/utils/sessionRename'
import { baseName } from '@/utils/path.ts'
import { apiPatch } from '@/utils/api.ts'
import { toFixedCSS } from '@/composables/useSettingsConfig'
import { clampMenuToViewport, visibleContextMenu } from '@/utils/contextMenuClamp'
import { store } from '@/stores/app.ts'
import { appLog } from '@/utils/appLog'

const TAG = 'SessionRowActions'

export interface RowSession {
  id: string
  backend?: string
  projectPath?: string
  title?: string
  running?: boolean
  pinned?: boolean
  sessionType?: string
  tags?: Array<{ name: string; scope?: string }>
  [key: string]: unknown
}

export interface SessionRowActionOptions {
  /** Current row source (project rows or global rows). */
  getSessions: () => RowSession[]
  /** Live running check (row.running may lag behind the running set). */
  isRunning?: (session: RowSession) => boolean
  /** Called when a moved session is the currently open one (host switches project). */
  onSelectMoved?: (sessionId: string, backend: string | undefined, targetPath: string) => void
  /** Current open session id (host prop; falls back to the identity singleton). */
  getCurrentSessionId?: () => string | undefined
}

export function useSessionRowActions(options: SessionRowActionOptions) {
  const { t } = useI18n()
  const dialog = useDialog()
  const toast = useToast()
  const sessionIdentity = useSessionIdentity()
  const { isSessionShared } = useSessionShare()
  const shareAllowed = useShareKindAllowed('sessions')
  const pendingOps = new Set<string>()

  const contextMenu = reactive({
    visible: false,
    x: 0,
    y: 0,
    sessionId: '',
    backend: '',
    projectPath: '',
    title: '',
    running: false,
    pinned: false,
    sessionType: '',
  })

  const moveDialog = reactive({ open: false, sessionId: '', currentPath: '', projectPath: '' })
  const tagDialog = reactive({ open: false, sessionId: '', projectPath: '', initialTags: [] as string[], sessionTitle: '' })
  const shareDialog = reactive({ open: false, sessionId: '', projectPath: '' })

  function findSession(sessionId: string): RowSession | undefined {
    return options.getSessions().find(s => s.id === sessionId)
  }

  function currentSessionId(): string {
    return options.getCurrentSessionId?.() || sessionIdentity.currentSessionId.value || ''
  }

  function projectPathOf(session: RowSession | undefined): string {
    return session?.projectPath || store.state.projectRoot || ''
  }

  function sessionRunning(session: RowSession | undefined): boolean {
    if (!session) return false
    return !!(session.running || options.isRunning?.(session))
  }

  function closeContextMenu() {
    contextMenu.visible = false
  }

  function clampContextMenu() {
    const pos = clampMenuToViewport(contextMenu, visibleContextMenu())
    contextMenu.x = pos.x
    contextMenu.y = pos.y
  }

  function openContextMenu(x: number, y: number, sessionId: string, pinned: boolean) {
    contextMenu.visible = true
    contextMenu.x = toFixedCSS(x)
    contextMenu.y = toFixedCSS(y)
    contextMenu.sessionId = sessionId
    contextMenu.pinned = !!pinned
    nextTick(() => clampContextMenu())
  }

  function showMenuFromButton(event: { currentTarget?: HTMLElement | null; clientX?: number; clientY?: number }, session: RowSession) {
    const btn = event.currentTarget
    const rect = btn?.getBoundingClientRect?.()
    const x = rect ? rect.right : (event.clientX ?? 0)
    const y = rect ? rect.bottom : (event.clientY ?? 0)
    contextMenu.visible = true
    contextMenu.x = toFixedCSS(x)
    contextMenu.y = toFixedCSS(y)
    contextMenu.sessionId = session.id
    contextMenu.backend = session.backend || ''
    contextMenu.projectPath = projectPathOf(session)
    contextMenu.title = session.title || ''
    contextMenu.running = sessionRunning(session)
    contextMenu.pinned = !!session.pinned
    contextMenu.sessionType = session.sessionType || 'chat'
    nextTick(() => clampContextMenu())
  }

  const canMoveFromMenu = computed(() => {
    const type = contextMenu.sessionType || 'chat'
    return type === 'chat' || type === 'group' || type === 'workflow' || type === 'workflow_cron'
  })
  const canShareFromMenu = computed(() => {
    const type = contextMenu.sessionType || 'chat'
    return type !== 'workflow' && type !== 'workflow_cron'
  })

  async function togglePin(sessionId: string = contextMenu.sessionId, currentPinned: boolean = contextMenu.pinned) {
    closeContextMenu()
    if (!sessionId) return
    const session = findSession(sessionId)
    const projectPath = projectPathOf(session)
    const next = !currentPinned
    if (session) session.pinned = next
    try {
      await apiPatch(
        `/api/ai/session/update?session_id=${encodeURIComponent(sessionId)}&project_path=${encodeURIComponent(projectPath)}`,
        { pinned: next },
      )
      store.state.sessionListVersion++
    } catch (err) {
      if (session) session.pinned = currentPinned
      appLog.e(TAG, 'Failed to toggle pin:', err)
    }
  }

  async function renameSessionFromMenu(sessionId: string = contextMenu.sessionId) {
    closeContextMenu()
    const session = findSession(sessionId)
    if (!session) return
    const projectPath = projectPathOf(session)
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

  function openTagDialogFromMenu(sessionId: string = contextMenu.sessionId) {
    closeContextMenu()
    const session = findSession(sessionId)
    if (!session) return
    tagDialog.sessionId = sessionId
    tagDialog.projectPath = projectPathOf(session)
    tagDialog.initialTags = (session.tags || []).map(tag => tag.name)
    tagDialog.sessionTitle = session.title || ''
    tagDialog.open = true
  }

  function openMoveDialogFromMenu(sessionId: string = contextMenu.sessionId) {
    closeContextMenu()
    const session = findSession(sessionId)
    if (!session) return
    const projectPath = projectPathOf(session)
    moveDialog.sessionId = sessionId
    moveDialog.currentPath = projectPath
    moveDialog.projectPath = projectPath
    moveDialog.open = true
  }

  function openShareDialogFromMenu(sessionId: string = contextMenu.sessionId) {
    closeContextMenu()
    const session = findSession(sessionId)
    if (!session) return
    if (!shareAllowed.value) { notifyFeatureDisabled(); return }
    shareDialog.sessionId = sessionId
    shareDialog.projectPath = projectPathOf(session)
    shareDialog.open = true
  }

  function handleSessionMoved(targetPath: string) {
    const movedId = moveDialog.sessionId
    const session = findSession(movedId)
    toast.show(t('sessionMove.success', { name: baseName(targetPath) }), {
      icon: 'folder',
      type: 'success',
      duration: 2000,
    })
    if (movedId && movedId === currentSessionId()) {
      options.onSelectMoved?.(movedId, session?.backend, targetPath)
      return
    }
    store.state.sessionListVersion++
  }

  function afterRemoved(session: RowSession, projectPath: string, data: { sessionCount?: number; replacementSessionId?: string }) {
    clearUsageStateById(session.id)
    if (projectPath === store.state.projectRoot && typeof data?.sessionCount === 'number') {
      store.state.sessionCount = data.sessionCount
    }
    if (session.id === currentSessionId()) {
      void sessionIdentity.leaveGoneSession(session.id, data?.replacementSessionId)
    }
    store.state.sessionListVersion++
  }

  async function performArchive(session: RowSession) {
    if (pendingOps.has(session.id)) return
    pendingOps.add(session.id)
    const projectPath = projectPathOf(session)
    try {
      const resp = await fetch(
        `/api/ai/session/archive?session_id=${encodeURIComponent(session.id)}&backend=${encodeURIComponent(session.backend || '')}&project_path=${encodeURIComponent(projectPath)}`,
        { method: 'DELETE' },
      )
      const data = await resp.json()
      if (data.ok) {
        afterRemoved(session, projectPath, data)
        toast.show(
          t('chat.session.archived', { count: data.sessionCount ?? '', max: store.state.sessionMaxCount }),
          { icon: 'archive', type: 'success', duration: 2000 },
        )
      } else {
        toast.show(t('chat.session.archiveFailed'), { icon: 'warning', type: 'error' })
      }
    } catch (err) {
      appLog.e(TAG, 'Failed to archive session:', err)
      toast.show(t('chat.session.archiveFailed'), { icon: 'warning', type: 'error' })
    } finally {
      pendingOps.delete(session.id)
    }
  }

  async function archiveSession(sessionId: string = contextMenu.sessionId) {
    const session = findSession(sessionId)
    if (!session) return
    const running = sessionRunning(session)
    const confirmed = await dialog.confirm(
      t(running ? 'session.confirmArchiveRunning' : 'session.confirmArchive'),
      {
        confirmText: t('chat.actions.archiveSession'),
        extraText: t('chat.archive.destroyBtn'),
        extraPrimedText: t('chat.archive.destroyBtnPrimed'),
        onExtraAction: () => { void destroyFromMenu(sessionId) },
      },
    )
    if (confirmed) await performArchive(session)
  }

  function archiveFromMenu(sessionId: string = contextMenu.sessionId) {
    closeContextMenu()
    return archiveSession(sessionId)
  }

  async function performDestroy(session: RowSession) {
    if (pendingOps.has(session.id)) return
    pendingOps.add(session.id)
    const projectPath = projectPathOf(session)
    try {
      const base = `/api/ai/session/destroy?session_id=${encodeURIComponent(session.id)}&project_path=${encodeURIComponent(projectPath)}`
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
        afterRemoved(session, projectPath, data)
        toast.show(t('chat.session.destroyed'), { icon: 'delete', type: 'success', duration: 2000 })
      } else {
        toast.show(t('chat.session.destroyFailed'), { icon: 'warning', type: 'error' })
      }
    } catch (err) {
      appLog.e(TAG, 'Failed to destroy session:', err)
      toast.show(t('chat.session.destroyFailed'), { icon: 'warning', type: 'error' })
    } finally {
      pendingOps.delete(session.id)
    }
  }

  async function destroyFromMenu(sessionId: string = contextMenu.sessionId) {
    closeContextMenu()
    const session = findSession(sessionId)
    if (!session) return
    const running = sessionRunning(session)
    const confirmed = await dialog.confirm(
      t(running ? 'session.confirmDestroyRunning' : 'session.confirmDestroy', { title: session.title || t('session.unnamed') }),
      { confirmText: t('chat.actions.destroySession'), title: t('chat.actions.destroySession'), dangerous: true },
    )
    if (confirmed) await performDestroy(session)
  }

  return {
    contextMenu,
    moveDialog,
    tagDialog,
    shareDialog,
    canMoveFromMenu,
    canShareFromMenu,
    shareAllowed,
    isSessionShared,
    closeContextMenu,
    openContextMenu,
    showMenuFromButton,
    togglePin,
    renameSessionFromMenu,
    openTagDialogFromMenu,
    openMoveDialogFromMenu,
    openShareDialogFromMenu,
    handleSessionMoved,
    archiveSession,
    archiveFromMenu,
    destroyFromMenu,
  }
}
