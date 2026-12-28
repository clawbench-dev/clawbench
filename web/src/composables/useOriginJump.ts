import { nextTick, type Ref } from 'vue'
import { store as defaultStore } from '@/stores/app'
import { getFileType } from '@/utils/fileType'
import { setFileScroll } from '@/utils/fileScrollCache'
import { gt as defaultGt } from '@/composables/useLocale'
import { useToast, type ToastIconKey } from '@/composables/useToast'
import { PANE_RIGHT, type ActivePane } from '@/composables/useWideScreenLayout'
import {
  useNavigationContext,
  resolveJumpOriginTab,
  isSameVisit,
  shouldSettleOrigin,
  type NavigationSurface,
  type NavigationOrigin,
} from '@/composables/useNavigationContext'
import { normalizeSurface } from '@/composables/navigationSurfaces'
import { useFileNavStack } from '@/composables/useFileNavStack'
import { useDirectoryReturn } from '@/composables/useDirectoryReturn'
import { useFileVisit } from '@/composables/useFileVisit'
import { getMeetingView, setMeetingReturn, type MeetingDetailTab } from '@/composables/useMeetingViewState'

/**
 * The "jump origin" half of navigation: recording where a cross-surface jump
 * came from, and going back there.
 *
 * Split out of useNavigationCoordinator alongside useFileVisit.
 */
export interface OriginJumpOptions {
  store?: typeof defaultStore
  fileNav?: ReturnType<typeof useFileNavStack>
  navigation?: ReturnType<typeof useNavigationContext>
  directoryReturn?: ReturnType<typeof useDirectoryReturn>
  fileVisit: ReturnType<typeof useFileVisit>
  browseFileSession: Ref<boolean>
  markdownViewMode: Ref<string>
  layout: {
    isWideScreen: Ref<boolean>
    activePane: Ref<ActivePane>
    activeTab: Ref<string>
    switchTab: (tab: string, force?: boolean) => void
    setActivePane: (pane: ActivePane) => void
  }
  closeOverlayAndSync?: () => void
  i18n?: {
    t?: (key: string, args?: Record<string, unknown>) => string
    gt?: (key: string, args?: Record<string, unknown>) => string
  }
  toast?: {
    show: (msg: string, opts?: { icon?: ToastIconKey; type?: 'info' | 'error' | 'success'; duration?: number }) => void
  }
}

export function useOriginJump(options: OriginJumpOptions) {
  const store = options.store ?? defaultStore
  const fileNav = options.fileNav ?? useFileNavStack()
  const navigation = options.navigation ?? useNavigationContext()
  const browseFileSession = options.browseFileSession
  const directoryReturn = options.directoryReturn ?? useDirectoryReturn(browseFileSession)
  const fileVisit = options.fileVisit
  const markdownViewMode = options.markdownViewMode
  const closeOverlayAndSync = options.closeOverlayAndSync ?? (() => {})
  const { isWideScreen, activePane, activeTab, switchTab, setActivePane } = options.layout
  const gt = options.i18n?.gt ?? defaultGt
  const t = options.i18n?.t ?? ((key: string, args?: Record<string, unknown>) => gt(key, args))
  const toast = options.toast ?? useToast()

  let applyingOriginReturn = false
  let directoryRequestId = 0

  function isApplyingOriginReturn(): boolean {
    return applyingOriginReturn
  }

  /** Invalidate every in-flight directory jump and hand out the next token. */
  function nextDirectoryRequestId(): number {
    return ++directoryRequestId
  }

  /** The token the newest directory jump owns; older jumps compare against it. */
  function currentDirectoryRequestId(): number {
    return directoryRequestId
  }

  function settleOriginForTab(tab: string): void {
    if (!shouldSettleOrigin(navigation.origin.value, tab, {
      pending: directoryReturn.pending(),
      currentFilePath: store.state.currentFile?.path,
    })) return
    directoryReturn.clear()
    navigation.consume()
  }

  /**
   * Park the meeting view a Back press must restore.
   *
   * The panel's `active` watcher runs a tick after `switchTab()`, by which time
   * `returnToOrigin` has already consumed the origin. This one-shot hand-off is
   * what survives that ordering (see useMeetingViewState).
   */
  function parkMeetingReturn(surface: NavigationSurface | string, target: Partial<NavigationOrigin>): void {
    if (surface !== 'live') return
    const current = getMeetingView()
    const token = target.meetingToken ?? current.token
    if (!token) return
    const tab = (target.meetingTab ?? current.tab) as MeetingDetailTab
    setMeetingReturn(token, tab)
  }

  function beginExternalJump(surface: NavigationSurface | string, label: string, target: Partial<NavigationOrigin> = {}): void {
    browseFileSession.value = false
    const normSurface = (normalizeSurface(surface) ?? surface) as NavigationSurface
    const currentTab = resolveJumpOriginTab(normSurface, activeTab.value, {
      isWideScreen: isWideScreen.value,
      chatPaneActive: isWideScreen.value ? activePane.value === PANE_RIGHT : activeTab.value === 'chat',
    })
    fileNav.closeOverlay()
    const origin: NavigationOrigin = {
      surface: normSurface,
      tab: currentTab,
      label,
      ...target,
    }
    // Callers start jumps from chat/task/history/forge/terminal surfaces; a
    // jump from the file view is a file-stack push (see handleOpenFileOverlay),
    // so there is deliberately no 'file' branch here.
    if (navigation.start(origin)) {
      parkMeetingReturn(normSurface, target)
      return
    }
    if (!isSameVisit(navigation.origin.value, origin)) {
      directoryReturn.clear()
      navigation.replace(origin)
      parkMeetingReturn(normSurface, target)
    } else {
      // Same visit (e.g. a second file opened from the same meeting tab): the
      // return target is still this meeting, and the tab may have changed.
      parkMeetingReturn(normSurface, target)
    }
  }

  async function returnToOrigin(): Promise<boolean> {
    const origin = navigation.origin.value
    if (!origin) return false

    nextDirectoryRequestId()
    fileVisit.captureCurrentFileState()

    applyingOriginReturn = true
    try {
      if (origin.tab) {
        if (isWideScreen.value && origin.tab === 'chat') {
          setActivePane(PANE_RIGHT)
        } else {
          switchTab(origin.tab)
        }
      }

      if (origin.filePath) {
        if (origin.scrollEntry !== undefined) {
          setFileScroll(origin.filePath, origin.scrollEntry)
        } else if (origin.scrollTop !== undefined) {
          setFileScroll(origin.filePath, origin.scrollTop)
        }
        const targetViewMode = origin.viewMode ?? (getFileType(origin.filePath).isMarkdown ? 'rendered' : undefined)
        if (targetViewMode) {
          markdownViewMode.value = targetViewMode
        }
        const ok = await store.selectFile(origin.filePath)
        if (!ok) {
          toast.show(t('file.toast.fileNotFoundReturned'), { type: 'error', icon: 'warning', duration: 2000 })
          directoryReturn.clear()
          navigation.consume()
          return true
        }
        await nextTick()
        fileVisit.restoreVisit(origin, origin.filePath)
      } else if (origin.surface !== 'file') {
        closeOverlayAndSync()
      }
    } finally {
      applyingOriginReturn = false
    }

    const restoredVisit = directoryReturn.restore()
    if (!restoredVisit) {
      navigation.consume()
    } else if (typeof restoredVisit.directory === 'string') {
      void store.navigateToDir(restoredVisit.directory)
    }
    return true
  }

  return {
    isApplyingOriginReturn,
    nextDirectoryRequestId,
    currentDirectoryRequestId,
    settleOriginForTab,
    parkMeetingReturn,
    beginExternalJump,
    returnToOrigin,
  }
}
