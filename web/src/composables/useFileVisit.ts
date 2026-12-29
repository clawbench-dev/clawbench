import { nextTick, type Ref } from 'vue'
import { store as defaultStore } from '@/stores/app'
import { getFileType } from '@/utils/fileType'
import { getFileScroll, getFileScrollEntry, setFileScroll, type FileScrollEntry } from '@/utils/fileScrollCache'
import { gt as defaultGt } from '@/composables/useLocale'
import { useToast, type ToastIconKey } from '@/composables/useToast'
import { useFileNavStack } from '@/composables/useFileNavStack'

/**
 * The "file visit" half of navigation: moving between files inside the viewer
 * and banking each visit's reading position so Back can restore it.
 *
 * Split out of useNavigationCoordinator, which used to hold this alongside the
 * cross-surface jump origin and the eight event entry points in one 800-line
 * composable.
 */
export interface FileVisitOptions {
  store?: typeof defaultStore
  fileNav?: ReturnType<typeof useFileNavStack>
  markdownViewMode: Ref<string>
  /** Ask the mounted file viewer for a fresh { scrollTop, anchor } snapshot. */
  requestScrollCapture?: () => void
  scrollToLine?: (start: number, end?: number, path?: string, anchorId?: string, lineRanges?: string) => void
  /** Only `gt` is used here — the file-not-found toast goes through it. */
  i18n?: {
    gt?: (key: string, args?: Record<string, unknown>) => string
  }
  toast?: {
    show: (msg: string, opts?: { icon?: ToastIconKey; type?: 'info' | 'error' | 'success'; duration?: number }) => void
  }
}

/** The view-state a recorded visit carries, whichever stack it came from. */
interface VisitLocation {
  path?: string
  lineStart?: number
  lineEnd?: number
  lineRanges?: string
  viewMode?: string
  scrollTop?: number
  scrollEntry?: FileScrollEntry
}

export function useFileVisit(options: FileVisitOptions) {
  const store = options.store ?? defaultStore
  const fileNav = options.fileNav ?? useFileNavStack()
  const markdownViewMode = options.markdownViewMode
  const requestScrollCapture = options.requestScrollCapture ?? (() => {})
  const scrollToLine = options.scrollToLine ?? (() => {})
  const gt = options.i18n?.gt ?? defaultGt
  const toast = options.toast ?? useToast()

  /**
   * Bank where the user is in the current file before leaving it.
   *
   * Reads the live viewer first: the module-level scroll cache only refreshes on
   * debounced scroll, so on its own it is a fling behind. Falls back to the
   * cache when no viewer is mounted, and leaves the recorded position untouched
   * when neither has anything — never to another file's leftover offset.
   */
  function captureCurrentFileState(pathOverride?: string | null): void {
    const currentPath = store.state.currentFile?.path
    const path = pathOverride ?? currentPath
    if (!path) return
    if (!pathOverride || pathOverride === currentPath) {
      requestScrollCapture()
    }
    // Only borrow the nav stack's own entry when it describes the same file —
    // banking another visit's snapshot here would send the user to the wrong
    // place on return.
    const isCurrentFile = fileNav.currentLocation.value?.path === path
    const navEntry = isCurrentFile
      ? fileNav.currentLocation.value?.scrollEntry
      : undefined
    const cachedEntry = getFileScrollEntry(path) ?? navEntry
    const cachedScroll = getFileScroll(path) ?? (isCurrentFile ? fileNav.currentLocation.value?.scrollTop : undefined)
    // Pass `undefined` (not 0) when the cache holds nothing: updateCurrent
    // skips undefined, keeping a position this visit already recorded from a
    // live capture. Writing 0 here would silently discard it.
    if (isCurrentFile) {
      fileNav.updateCurrent({
        viewMode: markdownViewMode.value,
        scrollTop: cachedScroll,
        scrollEntry: cachedEntry,
      })
    }
  }

  function handleCaptureFileScroll(scroll: number | FileScrollEntry): void {
    const currentPath = store.state.currentFile?.path
    if (!currentPath) return
    if (fileNav.currentLocation.value?.path === currentPath) {
      if (typeof scroll === 'number') {
        fileNav.updateCurrent({ scrollTop: scroll })
      } else if (scroll && typeof scroll === 'object') {
        fileNav.updateCurrent({ scrollTop: scroll.scrollTop, scrollEntry: scroll })
      }
    }
    setFileScroll(currentPath, scroll)
  }

  function openFileInViewer(path: string, opts: { lineStart?: number; lineEnd?: number; lineRanges?: string } = {}): void {
    const { lineStart, lineEnd, lineRanges } = opts
    if (lineStart) {
      markdownViewMode.value = 'raw'
    } else if (getFileType(path).isMarkdown) {
      markdownViewMode.value = 'rendered'
    }
    fileNav.openFile(path, { lineStart, lineEnd, lineRanges, viewMode: markdownViewMode.value })
    if (lineStart) {
      if (lineRanges) scrollToLine(lineStart, lineEnd, path, undefined, lineRanges)
      else scrollToLine(lineStart, lineEnd, path)
    }
  }

  /**
   * Put a recorded visit back on screen: restore its reading position, or fall
   * back to the line it was opened at.
   *
   * Shared by goBackFile and returnToOrigin, which used to carry two copies of
   * exactly this block. The recorded reading position wins over lineStart: a
   * visit opened via a line-numbered link keeps its original line forever, but
   * by return time the user has usually scrolled elsewhere — jumping back to
   * the landing line would discard that.
   *
   * A recorded 0 does not count as "captured": it is what a viewer reports
   * before the async scroll-to-line has landed, so treating it as a real
   * position would dump the user at the top of the file instead of the line
   * they were sent to.
   */
  function restoreVisit(location: VisitLocation, path: string): void {
    const recordedTop = location.scrollEntry?.scrollTop ?? location.scrollTop
    if (typeof recordedTop === 'number' && recordedTop > 0) {
      // Pixels are only comparable when the pane layout is unchanged. Leaving
      // and returning in the same view mode means content heights match, so
      // pixel offset directly applies.
      const sameView = !location.viewMode || location.viewMode === markdownViewMode.value
      window.dispatchEvent(new CustomEvent('restore-file-scroll', {
        detail: {
          scrollTop: recordedTop,
          scrollEntry: location.scrollEntry,
          preferPx: sameView,
        },
      }))
    } else if (location.lineStart) {
      if (location.lineRanges) scrollToLine(location.lineStart, location.lineEnd, path, undefined, location.lineRanges)
      else scrollToLine(location.lineStart, location.lineEnd, path)
    }
  }

  async function goBackFile(): Promise<boolean> {
    captureCurrentFileState()
    const location = fileNav.previousLocation.value
    if (!location?.path) return false
    const previousPath = location.path

    if (location.scrollEntry !== undefined) {
      setFileScroll(previousPath, location.scrollEntry)
    } else if (location.scrollTop !== undefined) {
      setFileScroll(previousPath, location.scrollTop)
    }
    const targetViewMode = location.viewMode ?? (getFileType(previousPath).isMarkdown ? 'rendered' : undefined)
    if (targetViewMode) {
      markdownViewMode.value = targetViewMode
    }
    const ok = await store.selectFile(previousPath)
    if (!ok) {
      toast.show(gt('file.toast.fileNotFound'), { type: 'error', icon: 'warning', duration: 2000 })
      return false
    }
    fileNav.goBack()

    await nextTick()
    restoreVisit(location, previousPath)
    return true
  }

  return {
    captureCurrentFileState,
    handleCaptureFileScroll,
    openFileInViewer,
    restoreVisit,
    goBackFile,
  }
}
