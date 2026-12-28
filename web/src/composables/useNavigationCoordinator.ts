import { computed, type Ref, type ComputedRef } from 'vue'
import { store as defaultStore } from '@/stores/app'
import { appLog } from '@/utils/appLog'
import { isAbsolutePath, dirName } from '@/utils/path'
import { isArchiveFilePath } from '@/utils/archivePreview'
import { openRecentFile } from '@/composables/useRecentFiles'
import { getFileScroll, getFileScrollEntry } from '@/utils/fileScrollCache'
import { gt as defaultGt } from '@/composables/useLocale'
import { useToast, type ToastIconKey } from '@/composables/useToast'
import { PANE_LEFT, PANE_RIGHT, type ActivePane } from '@/composables/useWideScreenLayout'
import {
  useNavigationContext,
  type NavigationSurface,
  type NavigationOrigin,
} from '@/composables/useNavigationContext'
import {
  surfaceToTab,
  surfaceLabelKey,
  resolveSourceSurface,
} from '@/composables/navigationSurfaces'
import { useFileNavStack } from '@/composables/useFileNavStack'
import { useDirectoryReturn } from '@/composables/useDirectoryReturn'
import { useFileBackTarget } from '@/composables/useFileBackTarget'
import { useNavigationStateMachine } from '@/composables/useNavigationStateMachine'
import { useFileVisit } from '@/composables/useFileVisit'
import { useOriginJump } from '@/composables/useOriginJump'
import { getMeetingView } from '@/composables/useMeetingViewState'

const TAG = 'Navigation'

export type OpenFileOverlayPayload = {
  path?: string
  lineStart?: number
  lineEnd?: number
  /** Canonical multi-range suffix ("90-91,309,938-943"), when annotated. */
  lineRanges?: string
  source?: string
}

export interface NavigationCoordinatorOptions {
  store?: typeof defaultStore
  fileNav?: ReturnType<typeof useFileNavStack>
  navigation?: ReturnType<typeof useNavigationContext>
  directoryReturn?: ReturnType<typeof useDirectoryReturn>
  browseFileSession: Ref<boolean>
  markdownViewMode: Ref<string>
  layout: {
    isWideScreen: Ref<boolean>
    activePane: Ref<ActivePane>
    activeTab: Ref<string>
    leftPanelActive: ComputedRef<string> | Ref<string>
    panelIsActive: (tabId: string) => boolean
    switchTab: (tab: string, force?: boolean) => void
    setActivePane: (pane: ActivePane) => void
    setLeftCollapsed: (collapsed: boolean) => void
  }
  fileEditor?: {
    isEditing: () => boolean
    exitEdit: () => void
  }
  viewActions?: {
    scrollToLine?: (start: number, end?: number, path?: string, anchorId?: string, lineRanges?: string) => void
    closeOverlayAndSync?: () => void
    handleOpenFileManager?: () => void
    isFileManagerMultiSelectActive?: () => boolean
    /** Browse search overlay active — transient layer inside the browse panel. */
    isFileManagerSearchActive?: () => boolean
    closeFileManagerSearch?: () => void
    exitFileManagerMultiSelect?: () => void
    /**
     * Ask the mounted file viewer for a fresh { scrollTop, anchor } snapshot of
     * the file being left, synchronously.
     *
     * Without it, captures read the module-level scroll cache, which only
     * refreshes on debounced scroll — a jump taken immediately after a fling
     * (or before any scroll at all) would bank a position from an earlier
     * moment and return the user there.
     */
    requestScrollCapture?: () => void
  }
  backHooks?: {
    hasTopmostOverlay?: () => boolean
    closeTopmostOverlay?: () => boolean
    canNavigateBack?: () => boolean
    handleBackNavigation?: () => boolean
  }
  i18n?: {
    t?: (key: string, args?: Record<string, unknown>) => string
    gt?: (key: string, args?: Record<string, unknown>) => string
  }
  toast?: {
    show: (msg: string, opts?: { icon?: ToastIconKey; type?: 'info' | 'error' | 'success'; duration?: number }) => void
  }
}

export function useNavigationCoordinator(options: NavigationCoordinatorOptions) {
  const store = options.store ?? defaultStore
  const fileNav = options.fileNav ?? useFileNavStack()
  const navigation = options.navigation ?? useNavigationContext()
  const browseFileSession = options.browseFileSession
  const directoryReturn = options.directoryReturn ?? useDirectoryReturn(browseFileSession)
  const markdownViewMode = options.markdownViewMode
  const {
    isWideScreen,
    activePane,
    activeTab,
    leftPanelActive,
    panelIsActive,
    switchTab,
    setActivePane,
    setLeftCollapsed,
  } = options.layout

  const gt = options.i18n?.gt ?? defaultGt
  const t = options.i18n?.t ?? ((key: string, args?: Record<string, unknown>) => gt(key, args))
  const toast = options.toast ?? useToast()

  const scrollToLine = options.viewActions?.scrollToLine ?? (() => {})
  const closeOverlayAndSync = options.viewActions?.closeOverlayAndSync ?? (() => {})
  const handleOpenFileManager = options.viewActions?.handleOpenFileManager ?? (() => {})
  const isFileManagerMultiSelectActive = options.viewActions?.isFileManagerMultiSelectActive ?? (() => false)
  const isFileManagerSearchActive = options.viewActions?.isFileManagerSearchActive ?? (() => false)
  const closeFileManagerSearch = options.viewActions?.closeFileManagerSearch ?? (() => {})
  const exitFileManagerMultiSelect = options.viewActions?.exitFileManagerMultiSelect ?? (() => {})
  const requestScrollCapture = options.viewActions?.requestScrollCapture ?? (() => {})

  const hasTopmostOverlay = options.backHooks?.hasTopmostOverlay ?? (() => false)
  const closeTopmostOverlay = options.backHooks?.closeTopmostOverlay ?? (() => false)
  const canNavigateBack = options.backHooks?.canNavigateBack ?? (() => false)
  const handleBackNavigation = options.backHooks?.handleBackNavigation ?? (() => false)

  const isEditing = options.fileEditor?.isEditing ?? (() => false)
  const exitEdit = options.fileEditor?.exitEdit ?? (() => {})

  const fileVisit = useFileVisit({
    store,
    fileNav,
    markdownViewMode,
    requestScrollCapture,
    scrollToLine,
    i18n: { t, gt },
    toast,
  })

  const originJump = useOriginJump({
    store,
    fileNav,
    navigation,
    directoryReturn,
    fileVisit,
    browseFileSession,
    markdownViewMode,
    layout: { isWideScreen, activePane, activeTab, switchTab, setActivePane },
    closeOverlayAndSync,
    i18n: { t, gt },
    toast,
  })

  const {
    captureCurrentFileState,
    handleCaptureFileScroll,
    openFileInViewer,
    goBackFile,
  } = fileVisit

  const {
    isApplyingOriginReturn,
    nextDirectoryRequestId,
    currentDirectoryRequestId,
    settleOriginForTab,
    beginExternalJump,
    returnToOrigin,
  } = originJump

  /**
   * The "Back to …" label for a surface. The keys live in the surface table
   * (navigationSurfaces.ts) — this is only the i18n lookup.
   */
  function surfaceLabel(surface: NavigationSurface | string): string {
    return t(surfaceLabelKey(surface))
  }

  /**
   * Whether the browsed directory has a parent to walk up to. Must match what
   * navigateToParentDir can actually do: at a filesystem root ("/", "C:/")
   * dirName is self-referential, so the walk is a no-op there even though
   * currentDir is a non-empty string.
   */
  function hasParentDir(): boolean {
    const dir = store.state.currentDir
    if (dir === '') return false // already at the project root
    return dirName(dir) !== dir
  }

  const fileBackTarget = useFileBackTarget(() => ({
    browseSession: browseFileSession.value,
    canGoBackFile: fileNav.canGoBack.value,
    hasOrigin: navigation.hasOrigin.value,
  }))

  const { navigateBack, canHandleBack } = useNavigationStateMachine({
    hasTopmostOverlay,
    closeTopmostOverlay,
    isEditing,
    exitEdit,
    // Browse search results / multi-select are transient layers inside the
    // browse panel. Back dismisses them (no navigation) before any
    // file/origin/dir step. The search bar is resident, but its results layer is
    // only "active" while a query is typed. The two layers can coexist (you can
    // multi-select search results), so they are NOT mutually exclusive: back
    // peels the search results layer first, then multi-select on the next press.
    canExitSearch: () => panelIsActive('browse') && isFileManagerSearchActive(),
    exitSearch: closeFileManagerSearch,
    canExitMultiSelect: () => panelIsActive('browse') && isFileManagerMultiSelectActive(),
    exitMultiSelect: exitFileManagerMultiSelect,
    canGoBackFile: () => panelIsActive('view') && fileNav.overlayOpen.value && fileBackTarget.value === 'file',
    goBackFile,
    hasOrigin: () => !(panelIsActive('view') && fileBackTarget.value === 'browse') && navigation.hasOrigin.value,
    returnToOrigin,
    // Must mirror what goBackDir can actually DO, not merely "there is a dir".
    // At a filesystem root ("/", "C:/") dirName is self-referential, so
    // navigateToParentDir is a no-op — yet `currentDir !== ''` is true there,
    // which reported "can go back", consumed the Back press, and left the user
    // with a dead key (no fall-through to the other handlers either).
    canGoBackDir: () => panelIsActive('browse') && !isFileManagerMultiSelectActive() && hasParentDir(),
    goBackDir: async () => {
      await store.navigateToParentDir()
      return true
    },
    closeOverlay: () => {
      if (fileNav.overlayOpen.value && panelIsActive('view')) {
        closeOverlayAndSync()
        browseFileSession.value = false
        switchTab('browse', true)
        return true
      }
      return false
    },
    canCloseOverlay: () => fileNav.overlayOpen.value && panelIsActive('view'),
    canHandleOther: canNavigateBack,
    handleOther: handleBackNavigation,
  })

  const canNavigateBackInView = computed(() => fileBackTarget.value !== null)

  const viewBackLabel = computed(() => {
    if (fileBackTarget.value === 'browse') return t('file.nav.back')
    if (fileNav.canGoBack.value) {
      const prev = fileNav.previousLocation.value
      const prevName = prev?.path ? prev.path.split('/').pop() : ''
      return prevName ? t('file.nav.backToFile', { name: prevName }) : t('common.back')
    }
    if (navigation.hasOrigin.value) {
      return navigation.originLabel.value || t('common.back')
    }
    return t('common.back')
  })

  async function handleNavigateBack(): Promise<void> {
    await navigateBack('header')
  }

  /**
   * Jump into a directory inside the project, recording the jump origin so Back
   * returns to the surface the jump started from.
   *
   * `revealPath` additionally locates an entry inside the target directory
   * (reveal-in-manager). Reveal must go through here rather than the standalone
   * navToFileInManager primitive: only this path records an origin, so calling
   * navToFileInManager directly strands the file manager with no return target
   * and Back walks up the directory tree instead of returning to the caller.
   */
  async function handleOpenDirectoryFromContext(
    path?: string | null,
    source?: NavigationSurface | string,
    revealPath?: string | null,
  ): Promise<void> {
    if (path === undefined || path === null) return
    const reqId = nextDirectoryRequestId()
    const surface: string = source ?? (isWideScreen.value && activePane.value === PANE_RIGHT ? 'chat' : leftPanelActive.value)
    const file = store.state.currentFile
    const fromFileView = (surface === 'view' || surface === 'file') && !!file?.path

    if (fromFileView && file) {
      captureCurrentFileState()
      const location = fileNav.currentLocation.value
      directoryReturn.enter({
        surface: 'file',
        tab: 'view',
        label: t('file.nav.backToFile', { name: file.name || file.path.split('/').pop() }),
        filePath: file.path,
        viewMode: markdownViewMode.value,
        lineStart: location?.lineStart,
        lineEnd: location?.lineEnd,
        lineRanges: location?.lineRanges,
        scrollTop: location?.scrollTop ?? getFileScroll(file.path) ?? 0,
        scrollEntry: location?.scrollEntry ?? getFileScrollEntry(file.path),
      }, store.state.currentDir)
    } else {
      // The surface table decides both "is this a place you can jump back to"
      // and what to call it — the hand-written 11-name whitelist that used to
      // live here was one of the five places a new surface had to be added.
      const jumpSurface = resolveSourceSurface(surface)
      if (jumpSurface) {
        const extra: Partial<NavigationOrigin> = jumpSurface === 'chat'
          ? { tab: 'chat' }
          : jumpSurface === 'live'
            ? { meetingToken: getMeetingView().token || undefined, meetingTab: getMeetingView().tab }
            : {}
        beginExternalJump(jumpSurface, surfaceLabel(jumpSurface), extra)
      }
    }

    const originTab = surfaceToTab(surface)
    const abandonJump = () => {
      // `app` has no static tab id (it is `app:<id>`, known only to the caller),
      // so a null here is expected rather than a bug.
      if (originTab === null && surface !== 'app') {
        appLog.w(TAG, `handleOpenDirectoryFromContext: unknown surface "${surface}"`)
      }
      if (fromFileView) {
        directoryReturn.restore()
      } else {
        navigation.consume()
      }
      switchTab(originTab ?? (leftPanelActive.value as string), true)
    }

    handleOpenFileManager()
    try {
      const suppressed = store.state.dirLoading
      const ok = await store.navigateToDir(path)
      if (reqId !== currentDirectoryRequestId()) return
      if (!ok) {
        if (suppressed) return
        abandonJump()
        return
      }
      if (isWideScreen.value) {
        setLeftCollapsed(false)
        setActivePane(PANE_LEFT)
      }
      switchTab('browse', true)
      // Reveal the requested entry now that the listing is on screen. This must
      // come after the await above: the file manager registers its
      // highlight-file-item listener in onMounted, so dispatching earlier (while
      // the browse panel is still mounting) would lose the event. The handler
      // retries internally until the entry renders, so no extra delay is needed
      // here; `revealPath` may be the directory itself (open-directory from a
      // directory annotation), which highlights its own row.
      if (revealPath) {
        window.dispatchEvent(new CustomEvent('highlight-file-item', { detail: { path: revealPath } }))
      }
    } catch (err) {
      if (reqId !== currentDirectoryRequestId()) return
      abandonJump()
      appLog.e(TAG, 'handleOpenDirectoryFromContext error:', err)
    }
  }

  function handleOpenDirectoryFromEvent(e: Event | CustomEvent<{ path?: string; source?: NavigationSurface; revealPath?: string }>): void {
    const custom = e as CustomEvent<{ path?: string; source?: NavigationSurface; revealPath?: string }>
    const path = custom?.detail?.path
    if (path !== undefined && path !== null) {
      void handleOpenDirectoryFromContext(path, custom.detail?.source, custom.detail?.revealPath)
    }
  }

  async function handleSelectFile(path: string): Promise<void> {
    const surface: NavigationSurface = panelIsActive('history') ? 'history' : 'chat'
    const label = surfaceLabel(surface)
    const ok = await store.selectFile(path)
    if (ok) {
      beginExternalJump(surface, label)
      switchTab('view')
      openFileInViewer(path)
    }
  }

  async function handleBrowseSelectFile(path: string): Promise<void> {
    if (isFileManagerMultiSelectActive()) return
    fileNav.closeOverlay()
    browseFileSession.value = true
    const ok = await store.selectFile(path)
    if (ok) {
      openFileInViewer(path)
      switchTab('view')
    } else {
      browseFileSession.value = false
    }
  }

  async function handleTaskOpenFile(filePath: string, lineStart?: number): Promise<void> {
    const ok = await store.selectFile(filePath)
    if (ok) {
      beginExternalJump('task', surfaceLabel('task'))
      switchTab('view')
      openFileInViewer(filePath, { lineStart })
    }
  }

  async function handleOverlayClose(e?: Event | CustomEvent<{ force?: boolean }>): Promise<void> {
    const custom = e as CustomEvent<{ force?: boolean }>
    if (custom?.detail?.force) {
      closeOverlayAndSync()
      browseFileSession.value = false
      return
    }
    await navigateBack('close')
  }

  async function handleOverlayOpenFile(payload: string | { path: string; lineStart?: number; lineEnd?: number; lineRanges?: string }): Promise<void> {
    const { path, lineStart, lineEnd, lineRanges } = typeof payload === 'string' ? { path: payload, lineStart: undefined, lineEnd: undefined, lineRanges: undefined } : payload
    const prevPath = fileNav.currentFilePath.value
    // Snapshot the outgoing file from the live DOM before pushing the new one.
    captureCurrentFileState(prevPath)

    // A directory annotation opens as a directory listing, not as a file. The
    // project-relative form is probed through /api/dir; an ABSOLUTE path is
    // project-external, which /api/dir refuses — so it is classified through
    // the shared existence endpoint instead, which stats absolute paths
    // directly. Without this branch an external directory annotation clicked
    // inside the viewer would be sent to selectFile and fail as a 404.
    const isExternalPath = isAbsolutePath(path)
    // An archive file is a real file on disk whose details view opens first;
    // the directory probe cannot tell it from its own contents (the backend
    // lists the archive root as a directory), so it is never probed here.
    try {
      if (!isArchiveFilePath(path)) {
        const resp = isExternalPath
          ? await fetch('/api/file/batch-exists', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ paths: [path] }),
            })
          : await fetch(`/api/dir?path=${encodeURIComponent(path)}`)
        if (resp.ok) {
          const isDir = isExternalPath
            ? ((await resp.json() as { results?: Record<string, string> }).results?.[path] === 'dir')
            : true
          if (isDir) {
            await handleOpenDirectoryFromContext(path)
            return
          }
        }
      }
    } catch {
      // Not a directory, fall through
    }

    const isExternal = isExternalPath
    const ok = await store.selectFile(path)
    if (ok) {
      openFileInViewer(path, { lineStart, lineEnd, lineRanges })
      if (isExternal) {
        toast.show(gt('file.toast.externalFile'), { icon: 'info', type: 'info', duration: 2000 })
      }
    }
  }

  async function handleAppHeaderRecentFileSelect(path: string): Promise<void> {
    const isCurrentFileView = panelIsActive('view') && fileNav.overlayOpen.value && store.state.currentFile?.path
    if (isCurrentFileView) {
      captureCurrentFileState()
      const ok = await openRecentFile(path, (p: string) => store.selectFile(p))
      if (ok) {
        switchTab('view')
        openFileInViewer(path)
      }
      return
    }

    const surface: NavigationSurface = (isWideScreen.value ? activePane.value === PANE_RIGHT : activeTab.value === 'chat')
      ? 'chat'
      : panelIsActive('tasks')
      ? 'task'
      : panelIsActive('history')
      ? 'history'
      : panelIsActive('browse')
      ? 'browse'
      : 'file'

    const ok = await openRecentFile(path, (p: string) => store.selectFile(p))
    if (ok) {
      if (surface === 'browse') {
        fileNav.closeOverlay()
        browseFileSession.value = true
      } else if (surface === 'chat' || surface === 'task' || surface === 'history') {
        const label = surfaceLabel(surface)
        beginExternalJump(surface, label, surface === 'chat' ? { tab: 'chat' } : {})
      } else {
        fileNav.closeOverlay()
        browseFileSession.value = false
      }
      switchTab('view')
      openFileInViewer(path)
    }
  }

  function handleOpenFileOverlay(
    e: Event | CustomEvent<OpenFileOverlayPayload> | { detail?: OpenFileOverlayPayload } | OpenFileOverlayPayload
  ): void {
    const detail = (e && typeof e === 'object' && 'detail' in e && (e as { detail?: OpenFileOverlayPayload }).detail)
      ? (e as { detail: OpenFileOverlayPayload }).detail
      : (e as OpenFileOverlayPayload)
    const { path, lineStart, lineEnd, lineRanges, source } = detail || {}
    if (!path) return

    const isCurrentFileView = panelIsActive('view') && fileNav.overlayOpen.value

    // Where did this file come from? One table answers it (navigationSurfaces):
    // an explicit `source` wins, otherwise the layout decides. The old chain
    // OR-ed the current tab into every branch, so an explicit source could be
    // overridden by whichever tab happened to be open.
    const chatPaneActive = isWideScreen.value ? activePane.value === PANE_RIGHT : activeTab.value === 'chat'
    const surface = resolveSourceSurface(source, {
      chatPaneActive,
      leftPanelActive: leftPanelActive.value,
    })

    // Bank the outgoing file's reading position before it is replaced — a file
    // opened from another surface still takes the place of the one on screen.
    if (isCurrentFileView || source === 'file') {
      captureCurrentFileState(fileNav.currentFilePath.value)
    }

    // `surface === null` means the jump has nowhere to return to: an in-file
    // link (or a jump from the file manager) is a push on the file stack, and
    // Back unwinds that stack first.
    if (surface) {
      const extra: Partial<NavigationOrigin> = surface === 'chat'
        ? { tab: 'chat' }
        : surface === 'live'
          ? { meetingToken: getMeetingView().token || undefined, meetingTab: getMeetingView().tab }
          : {}
      beginExternalJump(surface, surfaceLabel(surface), extra)
    }

    switchTab('view')
    openFileInViewer(path, { lineStart, lineEnd, lineRanges })
  }

  return {
    isApplyingOriginReturn,
    invalidateDirectoryRequests: () => {
      nextDirectoryRequestId()
    },
    settleOriginForTab,
    beginExternalJump,
    surfaceLabel,
    handleCaptureFileScroll,
    openFileInViewer,
    goBackFile,
    returnToOrigin,
    fileBackTarget,
    canNavigateBackInView,
    viewBackLabel,
    navigateBack,
    canHandleBack,
    handleNavigateBack,
    handleOpenDirectoryFromContext,
    handleOpenDirectoryFromEvent,
    handleSelectFile,
    handleBrowseSelectFile,
    handleTaskOpenFile,
    handleOverlayClose,
    handleOverlayOpenFile,
    handleAppHeaderRecentFileSelect,
    handleOpenFileOverlay,
  }
}
