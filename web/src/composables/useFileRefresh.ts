/**
 * useFileRefresh — shared logic for refreshing the currently viewed file
 * while preserving scroll position and highlighting changes.
 *
 * Used by three independent refresh triggers:
 * 1. Manual refresh (refresh button in FileHeader / FileManager)
 * 2. fsnotify auto-refresh (useFileWatch WebSocket file_change event)
 * 3. Chat-driven refresh (ChatPanel onFileModified callback)
 *
 * Two highlight mechanisms within a unified flow:
 * - Markdown rendered mode: block-level diff markers (no flash animation)
 * - Code/raw files: line-level diff + two-phase flash (red delete → blue add)
 */
import { ref, shallowRef, watch } from 'vue'
import { store } from '@/stores/app.ts'
import { computeDiff, wholeLineRanges } from '@/utils/diffUtils.ts'
import type { LineDiff } from '@/utils/diffUtils.ts'
import {
  computeMarkdownDiff,
  offscreenExtractBlocks,
  diffMarkers,
  diffOldContent,
  diffOldFilePath,
  clearDiffMarkers,
  computeCodeDiffMarkers,
} from '@/composables/useMarkdownDiff.ts'
import {
  recordBaseline,
  getBaseline,
  clearBaseline,
} from '@/composables/useFileChangeBaseline.ts'
import { getFileType } from '@/utils/fileType.ts'
import { getPreferredEncoding } from '@/utils/fileEncoding'
import { useFileEditor } from '@/composables/useFileEditor.ts'
import { useDialog } from '@/composables/useDialog.ts'
import { overlayScopeTargetForTab } from '@/composables/overlayScope'
import i18n from '@/i18n'

// ─── Flash state (consumed by CodePreview for code/raw files) ───

export type FlashType = 'delete' | 'add'

/** A range of characters to highlight within a single line (0-based, inclusive start, exclusive end) */
export interface FlashRange {
    line: number   // 1-based line number
    start: number   // 0-based char offset within the line (string offset, not char index)
    end: number     // 0-based char offset (exclusive; use Infinity for "rest of line")
}

/**
 * Reactive flash ranges — CodePreview reads this to wrap characters
 * in <span class="char-flash-{type}"> during rendering.
 *
 * IMPORTANT: Must always be reassigned (not mutated in-place) for Vue
 * reactivity to trigger the watch in CodePreview.
 */
export const flashRanges = ref<FlashRange[]>([])
export const flashType = ref<FlashType>('add')
let flashTimer: ReturnType<typeof setTimeout> | null = null

// Generation counter to prevent race conditions with concurrent refreshCurrentFile calls
let refreshGeneration = 0
// Whether a refresh is currently in-flight. Exported as a reactive ref so
// refresh buttons (FileManagerContent / FileHeader) can show a spin that
// tracks the real load duration instead of a fixed timer.
export const isRefreshing = ref(false)
// Bumped on EVERY completed refresh, including one that found the content
// unchanged.
//
// Surfaces that render the file from its CONTENT (`watch(currentFile.content)`)
// are unaffected by a no-op refresh — nothing to re-render. But an HTML preview
// renders the document from its URL, so "the user asked for a refresh" must
// reach it even when the bytes are identical: a page can change appearance
// without changing a byte of its own source (an external stylesheet, script or
// image it references), and re-running the document is the whole point of the
// button. Keying the preview off the content alone made refresh look dead in
// exactly that case.
export const refreshTick = ref(0)
// What the tick above is announcing, so URL-rendered surfaces can tell "the
// user asked to re-run this document" from "some refresh completed".
//
// Strictly older than `refreshTick` (it is written BEFORE the bump), so a
// watcher of `refreshTick` reads it through `readTickAnnouncement()` and gets
// the announcement that belongs to its tick without subscribing to it.
export const tickRefreshAnnouncement = shallowRef<{ path: string; contentChanged: boolean }>({
  path: '',
  contentChanged: false,
})
// Read the announcement that belongs to the current `refreshTick`: call from
// inside a `watch(refreshTick, …)`. Deliberately a plain getter, not a ref:
// the watcher must be keyed on the tick alone (the announcement is written
// just before the tick, in the same synchronous block).
export function readTickAnnouncement(): { path: string; contentChanged: boolean } {
  return tickRefreshAnnouncement.value
}
// `contentChanged` is true when the refresh actually rewrote `currentFile`
// (new bytes, or a file switch): the surface's own content watcher already
// reloaded for that, so a second reload off `refreshTick` would parse and run
// the document twice. False on a no-op refresh — same bytes, no watcher fired,
// and the tick is the only chance to re-run it (the refresh button case).
// `path` is the file the refresh was for; a preview showing anything else
// ignores the tick.
// If a new refresh arrives while one is in-flight, we defer it// If a new refresh arrives while one is in-flight, we defer it
let pendingRefreshOptions: { loadDir?: boolean; clearOnError?: boolean } | null = null

// ─── Self-save suppression ───
// When the user saves a file through the editor, we already update the in-memory
// content in place (store.markSaved). But the write also touches the disk, which
// triggers fsnotify → the backend pushes a `file_change` SSE event → an
// auto-refresh would re-fetch the same content, causing a visible flash. Track
// recently-saved paths so the watcher can skip that redundant refresh.
const savedAtByPath = new Map<string, number>()
export function markFileSaved(path: string, windowMs = 2000): void {
    savedAtByPath.set(path, Date.now() + windowMs)
}
export function wasRecentlySaved(path: string): boolean {
    const until = savedAtByPath.get(path)
    if (until === undefined) return false
    if (Date.now() > until) {
        savedAtByPath.delete(path)
        return false
    }
    return true
}

function clearFlash() {
    if (flashTimer) { clearTimeout(flashTimer); flashTimer = null }
    flashRanges.value = []
    flashType.value = 'add'
}

function scheduleClearFlash(ms: number) {
    if (flashTimer) clearTimeout(flashTimer)
    flashTimer = setTimeout(() => { flashRanges.value = []; flashType.value = 'add'; flashTimer = null }, ms)
}

// ─── Scroll helpers ───

function getScrollContainer(): HTMLElement | null {
  return (document.querySelector('.markdown-body') || document.querySelector('.raw-content-pre')) as HTMLElement | null
}

/**
 * Save scroll position as { scrollTop, lineHeight } so we can restore it
 * even after content changes alter scrollHeight. Uses pixel scrollTop directly
 * rather than a ratio, which breaks when content is added/removed.
 */
function getScrollPosition(): number {
  const el = getScrollContainer()
  return el ? el.scrollTop : 0
}

/**
 * Restore scroll position after content update.
 * Uses the saved scrollTop pixel value directly — this keeps the viewport
 * anchored to the same absolute position. If content was added above the
 * viewport, the user sees new content scroll in from the top, which is
 * the natural behavior. If content was removed above, the viewport
 * stays at the same absolute offset.
 */
function restoreScrollPosition(scrollTop: number): void {
  if (scrollTop <= 0) return
  const startTime = Date.now()
  const MAX_WAIT = 3000

  function tryRestore() {
    const el = getScrollContainer()
    if (!el) {
      if (Date.now() - startTime < MAX_WAIT) requestAnimationFrame(tryRestore)
      return
    }
    // Only restore if the content is tall enough
    if (el.scrollHeight - el.clientHeight <= 0) {
      if (Date.now() - startTime < MAX_WAIT) requestAnimationFrame(tryRestore)
      return
    }
    el.scrollTop = Math.min(scrollTop, el.scrollHeight - el.clientHeight)
  }
  requestAnimationFrame(() => requestAnimationFrame(tryRestore))
}

// ─── Pre-fetch helper (does NOT update store) ───

async function prefetchFileContent(path: string): Promise<string | null> {
    try {
        // Same per-file encoding pick the store's selectFile uses, so the
        // pre-fetched text decodes identically and the diff stays meaningful.
        const encoding = getPreferredEncoding(path)
        const url = `/api/fs/file/${encodeURIComponent(path)}` +
            (encoding && encoding !== 'auto' ? `?encoding=${encodeURIComponent(encoding)}` : '')
        const resp = await fetch(url)
        if (!resp.ok) return null
        const data = await resp.json()
        // Don't try to diff binary or too-large files
        if (data.isBinary || data.tooLarge || data.error) return null
        return data.content ?? null
    } catch {
        return null
    }
}

// ─── Is current file a markdown file? ───

function isCurrentFileMarkdown(): boolean {
    const name = store.state.currentFile?.name
    if (!name) return false
    return getFileType(name)?.isMarkdown || false
}

/**
 * True when the file is being edited in the browser with unsaved changes AND
 * the on-disk content differs from what's currently loaded — i.e. an external
 * modification that would otherwise silently clobber the user's in-progress
 * edits. If there are no unsaved changes, refresh silently.
 */
function shouldPromptExternalReload(newContent: string | null, oldContent: string | null): boolean {
    if (newContent === null) return false
    if (newContent === oldContent) return false
    const editor = useFileEditor()
    return editor.isEditing() && editor.isEditorDirty()
}

/** Ask the user whether to reload an externally-modified file. */
function confirmExternalReload(): Promise<boolean> {
    const t = i18n.global.t
    return useDialog().confirm(t('file.editor.externalChange'), {
        title: t('file.editor.externalChangeTitle'),
        confirmText: t('file.editor.reload'),
        cancelText: t('file.editor.keepChanges'),
        scopeTarget: overlayScopeTargetForTab('view'),
    })
}

/**
 * Check if a markdown file is currently displayed in rendered mode
 * (vs raw/code mode). Returns true when `.markdown-body .markdown-content`
 * is present in the DOM.
 */
function isMarkdownRenderedMode(): boolean {
    return !!document.querySelector('.markdown-body .markdown-content')
}

// ─── Clear flash on file navigation ───

watch(() => store.state.currentFile?.path, (newPath, oldPath) => {
    if (newPath !== oldPath) {
        clearFlash()
        // Reset the published markers AND the diff-drawer side effects
        // (diffOldContent / diffOldFilePath / closeDiffDrawer). Clearing only
        // diffMarkers left the drawer open on the previous file's diff with a
        // dead Undo (its path guard rejects) — markdown happened to call this
        // from its own watcher, code files had no other closer.
        //
        // This does NOT touch the accumulated baseline, which is what actually
        // persists: the baseline must survive so switching away and back
        // restores the markers. The consuming component re-derives via
        // syncMarkersFor on mount.
        clearDiffMarkers()
    }
})

// ─── Main refresh function ───

const DELETE_FLASH_MS = 1200
const ADD_FLASH_CLEAR_MS = 2000

/** Preview surface. The two surfaces have different marker shapes and derive differently. */
export type ChangeSurface = 'markdown' | 'code'

/**
 * Recompute and publish the markers for the current file + surface from the
 * accumulated baseline.
 *
 * This is the single publish point — it replaces the scattered
 * clearDiffMarkers() calls so "switch file / switch surface / external refresh"
 * all run the same baseline logic and markers survive navigation.
 *
 * **This only DERIVES; it never creates a baseline.** Seeding the baseline is
 * the refresh path's job — only it knows the pre-change content. Seeding here
 * would make merely opening a file establish a baseline.
 *
 * - No baseline → no markers (no change observed yet).
 * - Baseline present → markers = diff(baseline, currentContent).
 * - Content equal to baseline → no markers (the caller drops the baseline).
 */
export function syncMarkersFor(path: string, surface: ChangeSurface, currentContent: string): void {
  const baseline = path ? getBaseline(path) : null
  if (baseline === null || baseline === currentContent) {
    clearDiffMarkers()
    return
  }

  if (surface === 'markdown') {
    const oldBlocks = offscreenExtractBlocks(baseline)
    const newBlocks = offscreenExtractBlocks(currentContent)
    // Only require a non-empty OLD baseline: a baseline that rendered to zero
    // blocks would otherwise mark the whole document as "added". The new side
    // may legitimately be empty (file edited down to nothing) — that is the
    // "all deleted" case, which computeMarkdownDiff returns as `del-all`.
    const result = (oldBlocks.length > 0)
      ? computeMarkdownDiff(oldBlocks, newBlocks)
      : null
    if (result && result.hasChanges) {
      diffMarkers.value = result.markers
      diffOldContent.value = baseline
      diffOldFilePath.value = path
    } else {
      clearDiffMarkers()
    }
    return
  }

  const lineDiff = computeDiff(baseline, currentContent)
  const markers = computeCodeDiffMarkers(lineDiff, baseline, currentContent)
  if (markers.length > 0) {
    diffMarkers.value = markers
    diffOldContent.value = baseline
    diffOldFilePath.value = path
  } else {
    clearDiffMarkers()
  }
}

/**
 * Refresh the currently viewed file content while preserving scroll position.
 *
 * Unified flow:
 * - Markdown rendered mode: block-level diff + persistent markers (no flash)
 * - Code/raw files: line-level diff + two-phase flash (red delete → blue add) + persistent markers
 *
 * Deduplication: if a refresh is already in-flight, the new call is deferred
 * and merged — when the current refresh completes, one more refresh runs with
 * the latest options.  This prevents concurrent refreshes from fighting over
 * flashRanges / diffMarkers (which caused the "first edit misses deletion
 * flash and markers" bug).
 *
 * @param options.loadDir - Also refresh the directory listing (default: false)
 * @param options.clearOnError - If the file fails to load, clear currentFile (default: false)
 */
export async function refreshCurrentFile(options: {
  loadDir?: boolean
  clearOnError?: boolean
} = {}): Promise<void> {
  // Dedup: if a refresh is already running, just remember to do another one after
  if (isRefreshing.value) {
    // Merge: if either wants loadDir or clearOnError, keep that
    if (pendingRefreshOptions) {
      if (options.loadDir) pendingRefreshOptions.loadDir = true
      if (options.clearOnError) pendingRefreshOptions.clearOnError = true
    } else {
      pendingRefreshOptions = { ...options }
    }
    return
  }
  isRefreshing.value = true
  let announcedPath = ''
  let contentChanged = false

  try {
    const outcome = await doRefreshCurrentFile(options)
    announcedPath = outcome.path
    contentChanged = outcome.contentChanged
  } finally {
    isRefreshing.value = false
    // Announced AFTER the content settled, so a URL-rendered surface re-runs
    // against the new bytes rather than the old ones. Bumped even when nothing
    // changed on disk — see refreshTick; `contentChanged` tells them whether
    // their content watcher already reloaded (then the tick is a no-op for them).
    tickRefreshAnnouncement.value = { path: announcedPath, contentChanged }
    refreshTick.value += 1
    // If a refresh was deferred while we were running, execute it now
    if (pendingRefreshOptions) {
      const opts = pendingRefreshOptions
      pendingRefreshOptions = null
      await refreshCurrentFile(opts)
    }
  }
}

/**
 * Internal implementation — always runs serially (caller ensures dedup).
 *
 * Unified flow for both markdown and code files:
 *   1. Common preamble (save old content, scroll ratio, prefetch)
 *   2. Diff computation (branch: block-level for markdown, line-level for code)
 *   3. Phase 1: Red-flash deletions (code only)
 *   4. Phase 2: Store update (common)
 *   5. Apply markers (common)
 *   6. Phase 3: Blue-flash additions (code only)
 *   7. Restore scroll (common)
 */
async function doRefreshCurrentFile(options: {
  loadDir?: boolean
  clearOnError?: boolean
}): Promise<{ path: string; contentChanged: boolean }> {
  const none = { path: '', contentChanged: false }
  const { loadDir = false, clearOnError = false } = options
  const gen = ++refreshGeneration

  const currentFilePath = store.state.currentFile?.path
  const currentFile = store.state.currentFile

  // Save old content for change detection
  const oldContent = currentFile?.content ?? null
  const oldPath = currentFilePath

  // Save scroll position before refresh
  const savedScrollTop = getScrollPosition()

  // Refresh directory listing if requested
  if (loadDir && store.state.currentDir !== undefined) {
    store.loadFiles(store.state.currentDir, false, 0, true)
  }

  if (!currentFilePath) return none

  // Determine diff mode
  const isMarkdown = isCurrentFileMarkdown() && isMarkdownRenderedMode()

  // ─── Phase 0: Pre-fetch + diff computation ───

  const newContent = await prefetchFileContent(currentFilePath)
  if (gen !== refreshGeneration) return none

  // ─── External-change guard ───
  // If the user is editing this file and it changed on disk elsewhere, ask
  // before replacing the buffer so their in-progress edits aren't silently
  // discarded. Declining aborts the whole refresh (no store update, no flash).
  if (shouldPromptExternalReload(newContent, oldContent)) {
      const reload = await confirmExternalReload()
      if (!reload) {
          clearFlash()
          clearDiffMarkers()
          return none
      }
  }

  let diffResult: LineDiff | null = null
  let hasDeletions = false

  if (!isMarkdown && oldContent && newContent !== null && newContent !== oldContent) {
      // Line-level diff drives the delete/add flash only. Persistent markers are
      // derived from the accumulated baseline in syncMarkersFor below.
      diffResult = computeDiff(oldContent, newContent)
      hasDeletions = diffResult.deletedInOld.length > 0 || diffResult.deletedChars.size > 0
  }

  // ─── Phase 1: Red-flash deletions (code only) ───

  if (!isMarkdown && hasDeletions && diffResult) {
      const delRanges: FlashRange[] = [
          ...wholeLineRanges(diffResult.deletedInOld),
          ...wholeLineRanges([...diffResult.deletedChars.keys()]),
      ]

      flashRanges.value = delRanges
      flashType.value = 'delete'

      await new Promise<void>(resolve => setTimeout(resolve, DELETE_FLASH_MS))

      // Stale generation: just exit — don't clearFlash because the current
      // generation may have already set its own flash state.
      if (gen !== refreshGeneration || store.state.currentFile?.path !== oldPath) {
          return none
      }
  }

  // ─── Phase 2: Update store with new content (common) ───

  const selectOk = await store.selectFile(
    currentFilePath,
    currentFile?.isImage,
    currentFile?.isAudio,
    false,
    false,
    clearOnError, // silent: deleted file should close without an error toast
    true, // noLoading: refresh should not show loading mask (avoids flicker on auto-refresh)
  )

  if (gen !== refreshGeneration) return none

  // File was deleted or became unavailable — clear viewer and clean nav stack
  if (clearOnError && !selectOk) {
    if (isMarkdown) clearDiffMarkers()
    else clearFlash()
    store.closeCurrentFile(currentFilePath)
    return none
  }

  // ─── Apply markers via the accumulated baseline (common) ───

  const surface: ChangeSurface = isMarkdown ? 'markdown' : 'code'
  const appliedContent = store.state.currentFile?.content ?? newContent
  if (appliedContent !== null) {
    const existing = getBaseline(currentFilePath)
    if (existing === null) {
      // First observed change: seed the baseline with the content as it was
      // BEFORE this refresh, so markers accumulate from here on.
      if (oldContent !== null && oldContent !== appliedContent) {
        recordBaseline(currentFilePath, oldContent)
      }
    } else if (existing === appliedContent) {
      // The file returned to its baseline — drop it so the marker clears and the
      // next change starts a fresh baseline.
      clearBaseline(currentFilePath)
    }
    syncMarkersFor(currentFilePath, surface, appliedContent)
  }

  // ─── Phase 3: Blue-flash additions (code only) ───

  if (isMarkdown) {
      // Markdown path: no flash animation, clear any stale flash state
      clearFlash()
  } else if (diffResult) {
      const addRanges: FlashRange[] = [
          ...wholeLineRanges(diffResult.addedInNew),
          ...wholeLineRanges([...diffResult.addedChars.keys()]),
      ]

      if (addRanges.length > 0) {
          flashRanges.value = addRanges
          flashType.value = 'add'
          scheduleClearFlash(ADD_FLASH_CLEAR_MS)
      } else {
          clearFlash()
      }
  } else {
      clearFlash()
  }

  // ─── Restore scroll position (common) ───

  restoreScrollPosition(savedScrollTop)

  // What `selectFile` put into the store decides whether a content-driven
  // preview already reloaded: rewritten bytes, or the file it was showing was
  // replaced (e.g. an office document drops `content`). A failed select (no
  // clearOnError) leaves currentFile untouched and changed nothing either.
  const nextFile = store.state.currentFile
  const contentChanged =
    selectOk &&
    !!nextFile &&
    (nextFile.path !== oldPath || (nextFile.content ?? null) !== oldContent)
  return { path: currentFilePath, contentChanged }
}

export { getScrollContainer, getScrollPosition, restoreScrollPosition }
