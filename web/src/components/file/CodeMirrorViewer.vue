<template>
  <div class="cm-viewer" :class="{ 'is-editable': editable, 'cm-readonly': !editable }">
    <div ref="editorHost" class="cm-host"></div>

    <!-- Change navigation: prev/next over the diff markers, plus clear. Hidden
         while editing (the toolbar owns the surface then). -->
    <FileChangeNav
      v-if="!editable"
      :count="changeNav.count.value"
      :index="changeNav.index.value"
      @prev="changeNav.prev"
      @next="changeNav.next"
      @clear="clearChanges"
    />
    <div v-if="editable" class="code-editor-actions">
      <span class="code-editor-status">
        <span class="dirty-dot" v-if="dirty"></span>
      </span>
      <button class="editor-btn icon-btn" :disabled="!canUndo || saving" @mousedown.prevent @click="handleUndo" :title="t('file.editor.undo')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M3 10h13a4 4 0 0 1 0 8H9"/><path d="M3 10l5-5M3 10l5 5"/></svg>
      </button>
      <button class="editor-btn icon-btn" :disabled="!canRedo || saving" @mousedown.prevent @click="handleRedo" :title="t('file.editor.redo')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M21 10H8a4 4 0 0 0 0 8h7"/><path d="M21 10l-5-5M21 10l-5 5"/></svg>
      </button>
      <!-- Untitled buffers always offer Save: an empty (or reverted) new file has
           nothing dirty to detect, yet still needs its first save to be named. -->
      <button v-if="dirty || untitled" class="editor-btn icon-btn primary" :disabled="saving" @mousedown.prevent @click="emit('save', getValue())" :title="t('file.editor.save')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><polyline points="17 21 17 13 7 13 7 21"/><polyline points="7 3 7 8 15 8"/></svg>
      </button>
      <button class="editor-btn icon-btn" @mousedown.prevent @click="handleExit" :title="t('file.editor.exitEdit')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M18 6L6 18M6 6l12 12"/></svg>
      </button>
    </div>
  </div>
</template>

<script setup>
import { ref, shallowRef, computed, watch, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { Compartment, EditorState, RangeSetBuilder } from '@codemirror/state'
import { EditorView, lineNumbers, Decoration, gutter, GutterMarker, keymap } from '@codemirror/view'
import { defaultKeymap, historyKeymap, history, indentWithTab, undo, redo, undoDepth, redoDepth } from '@codemirror/commands'
import { search, highlightSelectionMatches, findNext, findPrevious, getSearchQuery } from '@codemirror/search'
import { searchPanel, searchPanelField, openSearchPanelCommand, closeSearchPanelCommand } from '@/utils/codeMirrorSearchPanel'
import { syntaxHighlighting } from '@codemirror/language'
import { buildLangExtension, buildCompletionExtension } from '@/utils/codeEditorLang'
import { registerEditorView, unregisterEditorView } from '@/composables/useFileScrollRestore'
import { codeHighlightStyle } from '@/utils/codeHighlightStyle'
import { diffMarkers, openDiffDrawer, clearDiffMarkers } from '@/composables/useMarkdownDiff.ts'
import { flashRanges, flashType, syncMarkersFor } from '@/composables/useFileRefresh.ts'
import { clearBaseline } from '@/composables/useFileChangeBaseline.ts'
import { useChangeNav } from '@/composables/useChangeNav.ts'
import FileChangeNav from '@/components/file/FileChangeNav.vue'
import { parseLineRanges, flattenLineNumbers } from '@/utils/lineRanges.ts'
import { useQuoteQuestion, isPointerPressed } from '@/composables/useQuoteQuestion.ts'
import { buildOverlayDecorations } from '@/utils/codeMirrorOverlay.ts'
import { LINE_FLASH_MS, flashElement } from '@/utils/domFlash'
import { useDialog } from '@/composables/useDialog.ts'
import { useCodeStickyScroll } from '@/composables/useCodeStickyScroll.ts'
import { parseGoToLine } from '@/utils/goToLine.ts'
import { registerVoiceHost } from '@/utils/voiceTarget'
import { codeMirrorVoiceHost } from '@/utils/codeMirrorVoice'

const props = defineProps({
    file: Object,
    content: { type: String, default: '' },
    language: { type: String, default: 'plaintext' },
    wordWrap: { type: Boolean, default: false },
    showLineNumbers: { type: Boolean, default: true },
    /** VS Code-style sticky scroll: pin enclosing scope definition lines to the top. */
    stickyScroll: { type: Boolean, default: true },
    /** false = read-only browse (default); true = source editing */
    editable: { type: Boolean, default: false },
    saving: { type: Boolean, default: false },
    /**
     * A new, not-yet-named buffer. Save stays available regardless of the dirty
     * flag (naming an empty file is the whole point) and Ctrl+S is never a no-op.
     */
    untitled: { type: Boolean, default: false },
})
const emit = defineEmits(['save', 'saveAndExit', 'cancel', 'exitEdit', 'searchChange'])

const { t, locale } = useI18n()
const editorHost = ref(null)
// EditorView must be stored in a shallowRef: Vue's ref() wraps objects in a
// reactive Proxy, and CodeMirror's undo/redo build transactions against the
// raw EditorState identity. Operating on the proxied view/state yields a
// "transaction doesn't start from the previous state" RangeError that silently
// breaks the Undo/Redo buttons.
const view = shallowRef(null)
// Voice dictation reaches this editor through a registered host (see
// utils/codeMirrorVoice): focus lands on `.cm-content`, which is a
// contenteditable div, so `voiceTarget` cannot splice text in on its own.
let unregisterVoiceHost = null
const diffLineMap = ref(new Map())

// ─── Change navigation (prev/next over the markers) ───
// One target per marker: its first line, sorted ascending (markers may arrive
// grouped per change, not in document order). Keeping the markers alongside the
// sorted lines lets the flash step back from a target index to its marker id.
const sortedMarkers = computed(() =>
    [...diffMarkers.value].sort((a, b) => (a.lineNumbers?.[0] ?? 1) - (b.lineNumbers?.[0] ?? 1))
)
const markerLines = computed(() => sortedMarkers.value.map(m => m.lineNumbers?.[0] ?? 1))
// A programmatic jump (scrollToLine) must not be read back as a user scroll:
// the viewport-line event would then re-derive the index from wherever the
// flash left the viewport, snapping the pill off the change just selected.
let suppressScrollSync = false
const changeNav = useChangeNav(
    markerLines,
    (i) => {
        const marker = sortedMarkers.value[i]
        const line = markerLines.value[i]
        if (!marker || !line) return
        suppressScrollSync = true
        scrollToLine(line)
        // Highlight the gutter rail we landed on, mirroring the markdown
        // surface. scrollToLine flashes the changed LINE; this makes the M/D/+
        // rail itself light up so the target reads at a glance.
        requestAnimationFrame(() => {
            suppressScrollSync = false
            flashGutterRail(marker.id)
        })
    },
    computed(() => props.file?.path),
)

/** Highlight the diff-gutter marker with the given id after the nav lands on it. */
function flashGutterRail(markerId) {
    // Match on the dataset rather than a CSS attribute selector: marker ids can
    // contain characters a selector would need escaping for, and CSS.escape is
    // absent in some environments (jsdom). CodeMirror only renders the visible
    // lines, so an off-screen marker simply has no element to flash.
    const els = editorHost.value?.querySelectorAll('.cm-diff-gutter-marker')
    if (!els) return
    for (const el of els) {
        if (el.dataset.markerId === markerId) {
            flashElement(el, { className: 'cm-diff-gutter-rail-flash' })
            return
        }
    }
}

/**
 * Follow manual scrolling on the code surface: the editor already emits
 * `cm-editor-viewport-line` (the line at the viewport's vertical middle), which
 * TocPanel consumes. Reuse it so the pill's "current change" tracks what the
 * reader is looking at, matching the markdown surface's scroll tracking.
 */
function onViewportLine(e) {
    if (suppressScrollSync) return
    const d = e.detail
    if (!d || (d.path && d.path !== props.file?.path)) return
    // Targets are line numbers, so the viewport-middle line is the position to
    // sync from (last change at or above it).
    changeNav.syncIndexFromScroll(d.line)
}

/** Drop this file's baseline and its published markers. */
function clearChanges() {
    const path = props.file?.path
    if (path) clearBaseline(path)
    clearDiffMarkers()
}
const quoteQuestion = useQuoteQuestion()
const dialog = useDialog()
const canUndo = ref(false)
const canRedo = ref(false)
const dirty = ref(false)

// Font family follows the global --font-mono CSS variable (set by Settings →
// Appearance). EditorView.theme emits these as real CSS rules, so a
// var(--font-mono) reference resolves live against <html> and re-renders
// automatically when the user changes the font — no watcher needed.
const MONO_FONT = "var(--font-mono)"

const codeMirrorTheme = EditorView.theme({
    '&': {
        backgroundColor: 'var(--code-bg)',
        color: 'var(--text-primary)',
    },
    '.cm-content': {
        fontFamily: MONO_FONT,
        fontSize: 'var(--font-size-md)',
        lineHeight: '1.6',
        caretColor: 'var(--accent-color)',
        padding: '0 0 24px 0',
        minWidth: 'max-content',
    },
    '.cm-scroller': {
        fontFamily: MONO_FONT,
        lineHeight: '1.6',
    },
    '.cm-gutters': {
        backgroundColor: 'var(--code-bg)',
        color: 'var(--text-muted)',
        border: 'none',
        borderRight: '1px solid var(--border-color)',
    },
    '.cm-lineNumbers .cm-gutterElement': {
        color: 'var(--text-muted)',
        opacity: 'var(--opacity-muted)',
        minWidth: '1.2em',
        padding:'0 var(--space-3) 0 var(--space-4)',
    },
    '.cm-lineNumbers .cm-gutterElement:hover': {
        opacity: '1',
        color: 'var(--accent-color)',
    },
    '.cm-diff-gutter .cm-gutterElement': {
        padding:'0 var(--space-1)',
        minWidth: '18px',
    },
    '.cm-activeLine': { backgroundColor: 'color-mix(in srgb, var(--accent-color) 7%, transparent)' },
    '.cm-activeLineGutter': { backgroundColor: 'color-mix(in srgb, var(--accent-color) 7%, transparent)' },
    '.cm-cursor, &.cm-focused .cm-cursor': { borderLeftColor: 'var(--accent-color)' },
    '&.cm-focused .cm-selectionBackground, ::selection, .cm-selectionBackground, .cm-content ::selection': {
        backgroundColor: 'color-mix(in srgb, var(--accent-color) 25%, transparent)',
    },
    '.cm-selectionMatch': { backgroundColor: 'color-mix(in srgb, var(--accent-color) 18%, transparent)' },
})

// Sticky scroll (browse mode only): pin enclosing scope definition lines to the top.
const stickyScrollEnabled = () => props.stickyScroll && !props.editable
const sticky = useCodeStickyScroll({
    highlighter: codeHighlightStyle,
    onStickyClick: (lineNum) => scrollToLine(lineNum),
})

// ─── Compartments for dynamically toggled extensions ───
const readonlyCompartment = new Compartment()
const langCompartment = new Compartment()
const lineNumbersCompartment = new Compartment()
const wrapCompartment = new Compartment()
const overlayCompartment = new Compartment()
const jumpFlashCompartment = new Compartment()
const completionCompartment = new Compartment()
const searchCompartment = new Compartment()

// Gutter markers for diff markers (M/D/+), clickable to open the diff drawer.
class DiffGutterMarker extends GutterMarker {
    constructor(marker) { super(); this.marker = marker }
    toDOM() {
        const span = document.createElement('span')
        span.className = `cm-diff-gutter-marker cm-diff-gutter-${this.marker.type}`
        span.dataset.markerId = this.marker.id
        span.textContent = this.marker.label
        span.title = this.marker.ariaLabel
        span.setAttribute('aria-label', this.marker.ariaLabel)
        return span
    }
}

const diffGutter = gutter({
    class: 'cm-diff-gutter',
    lineMarker(_view, line) {
        const marker = diffLineMap.value.get(line.number)
        return marker ? new DiffGutterMarker(marker) : null
    },
    initialSpacer: () => null,
    lineMarkerChange: (update) => update.docChanged,
})

// ─── Interactions (click path / diff gutter, double-click copy + quote) ───
function handleEditorClick(event) {
    const target = event.target
    const gutterMarker = target.closest?.('.cm-diff-gutter-marker')
    if (gutterMarker) {
        event.preventDefault()
        event.stopPropagation()
        const id = gutterMarker.getAttribute('data-marker-id')
        const marker = diffMarkers.value.find(m => m.id === id)
        if (marker) openDiffDrawer(marker)
        return true
    }
    return false
}

const interactionExtension = EditorView.domEventHandlers({
    click(event, editor) { return handleEditorClick(event, editor) },
})

// ─── Selection-based quote question (read-only mode) ───
// CodeMirror keeps its selection internally, so the global selectionchange handler
// never fires for it. Watch selection changes here and surface the quote bar with
// accurate line numbers from the editor state.
let selDebounceTimer = null
function maybeShowQuoteBar() {
    if (props.editable) return
    const editor = view.value
    if (!editor) return
    // The search panel moves the selection onto each match as the user
    // navigates (findNext/select all). That is not a user quote gesture, so
    // suppress the quote bar while search is active.
    if (editor.state.field(searchPanelField, false)) return
    const sel = editor.state.selection.main
    if (sel.empty) {
        quoteQuestion.hideBar('code')
        return
    }
    const text = editor.state.sliceDoc(sel.from, sel.to).trim()
    if (!text) return
    // Skip while a pointer is still pressed: the selection is mid-drag and not
    // final. Surfacing the bar here would show a half-selected range and, on
    // desktop, steal focus when the bar expands. pointerup re-runs this check.
    if (isPointerPressed()) return
    const startLine = editor.state.doc.lineAt(sel.from).number
    const endLine = editor.state.doc.lineAt(sel.to).number
    quoteQuestion.showBar({
        text,
        filePath: props.file?.path || '',
        language: props.language,
        startLine,
        endLine,
    }, { delay: 0, source: 'code' })
}

function handleSelectionChange(update) {
    if (props.editable) return
    if (!update.selectionSet && !update.docChanged) return
    if (selDebounceTimer) clearTimeout(selDebounceTimer)
    selDebounceTimer = setTimeout(maybeShowQuoteBar, 200)
}

// The pointer release ends a drag-select: re-evaluate the now-final internal
// selection instead of waiting for another selectionSet update.
function onDocPointerUp() {
    if (props.editable) return
    if (selDebounceTimer) {
        clearTimeout(selDebounceTimer)
        selDebounceTimer = null
    }
    maybeShowQuoteBar()
}

const selectionExtension = EditorView.updateListener.of(handleSelectionChange)

// Re-measure the sticky overlay whenever the editor geometry changes (resize,
// line-number toggle, wrap toggle, doc height shifts) so its content offset and
// full-width row stay aligned with the code lines.
const geometryExtension = EditorView.updateListener.of((update) => {
    if (update.geometryChanged) sticky.refresh()
})

// ─── Edit state tracking (undo/redo availability, dirty) ───
// Track the saved content snapshot so dirty = current doc differs from saved version.
let savedSnapshot = ''
function handleEditStateChange(update) {
    if (!props.editable) return
    if (!update.docChanged && !update.selectionSet) return
    const state = update.state
    canUndo.value = undoDepth(state) > 0
    canRedo.value = redoDepth(state) > 0
    dirty.value = state.doc.toString() !== savedSnapshot
}

const editStateExtension = EditorView.updateListener.of(handleEditStateChange)

// ─── Overlay decorations (diff lines + flash + clickable paths) ───
function recomputeOverlay() {
    const editor = view.value
    if (!editor) return
    const state = editor.state
    const { decorations, diffLines } = buildOverlayDecorations(state, diffMarkers.value, flashRanges.value, flashType.value)
    diffLineMap.value = diffLines
    // Only mount the diff gutter while diff markers exist; otherwise it would
    // occupy a gutter column even when line numbers are hidden.
    const ext = diffMarkers.value.length > 0 ? [diffGutter] : []
    editor.dispatch({
        effects: overlayCompartment.reconfigure([...ext, EditorView.decorations.of(decorations)]),
    })
}

// ─── Scroll-to-line (search/TOC jump) with flash ───
// Jump instantly: the target line scroll is applied synchronously, so the
// line-flash added right after lands on a line already inside the viewport
// (a smooth scroll could sweep the viewport for hundreds of ms, finishing
// long after the 1.2s flash ended).
let flashTimer = null
function centeredScrollTop(editor, pos) {
    const scroller = editor.scrollDOM
    const block = editor.lineBlockAt(pos)
    const viewportHeight = scroller.clientHeight
    const maxScrollTop = Math.max(0, scroller.scrollHeight - viewportHeight)
    const centeredTop = block.top - (viewportHeight - block.height) / 2
    return Math.min(maxScrollTop, Math.max(0, centeredTop))
}
function scrollToLine(line, lineEnd, lineRanges) {
    const editor = view.value
    if (!editor) return
    const target = Math.min(Math.max(1, line || 1), editor.state.doc.lines)
    const pos = editor.state.doc.line(target).from
    editor.scrollDOM.scrollTop = centeredScrollTop(editor, pos)
    const builder = new RangeSetBuilder()
    // Multi-range annotations flash every listed line; CodeMirror virtualizes
    // its DOM so decorations (unlike the sliced preview) are not window-capped.
    const ranges = lineRanges ? parseLineRanges(lineRanges) : []
    const lineNumbers = ranges.length > 0
        ? flattenLineNumbers(ranges, editor.state.doc.lines)
        : (() => {
            const last = Math.min(lineEnd || target, editor.state.doc.lines)
            const out = []
            for (let n = target; n <= last; n++) out.push(n)
            return out
        })()
    for (const n of lineNumbers) {
        if (n < 1 || n > editor.state.doc.lines) continue
        const l = editor.state.doc.line(n)
        builder.add(l.from, l.from, Decoration.line({ class: 'line-flash' }))
    }
    const flashDeco = builder.finish()
    editor.dispatch({ effects: jumpFlashCompartment.reconfigure(EditorView.decorations.of(flashDeco)) })
    // CodeMirror virtualizes its DOM, so there is no animationend to observe —
    // the decoration must be cleared on a timer aligned with the CSS flash
    // duration (LINE_FLASH_MS, mirroring --flash-duration in code-viewer.css).
    if (flashTimer) clearTimeout(flashTimer)
    flashTimer = setTimeout(() => {
        editor.dispatch({ effects: jumpFlashCompartment.reconfigure(EditorView.decorations.of(Decoration.none)) })
    }, LINE_FLASH_MS)
}

let pendingScrollRequestId = null
let pendingScrollRAF = null
/** Deferred focus for the search panel (see openSearch/cancelSearchFocusFrame). */
let searchFocusFrame = null

// ─── Viewport-line events (drives TOC scroll-follow in code view) ────────────
// CodeMirror virtualizes its DOM — only visible lines exist as elements — so an
// IntersectionObserver cannot reliably track the active line. Instead the
// editor reports a line on scroll via a window event, which the TOC panel
// listens to for highlighting.
let viewportScroller = null
let viewportScrollHandler = null
let viewportScrollRAF = 0

function attachViewportLineDispatch() {
    const editor = view.value
    if (!editor) return
    viewportScroller = editor.scrollDOM
    viewportScrollHandler = () => {
        if (viewportScrollRAF) return
        viewportScrollRAF = requestAnimationFrame(() => {
            viewportScrollRAF = 0
            const v = view.value
            const scroller = viewportScroller
            if (!v || !scroller) return
            // Report the line at the *vertical middle* of the viewport, not the
            // top edge. The top edge is unreliable for scroll-follow: the
            // sticky-scroll overlay pins an enclosing scope row there, and when
            // a long section begins mid-viewport the "deepest symbol at the
            // top" is usually ahead of what the user is reading. CodeMirror's
            // block layout resolves wrapped lines correctly, so a line at
            // mid-viewport height maps to the visible content anchor.
            const block = v.lineBlockAtHeight(scroller.scrollTop + scroller.clientHeight * 0.5)
            const line = v.state.doc.lineAt(block.from).number
            window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', { detail: { line, path: props.file?.path } }))
        })
    }
    viewportScroller.addEventListener('scroll', viewportScrollHandler, { passive: true })
}

function detachViewportLineDispatch() {
    if (viewportScrollHandler && viewportScroller) {
        viewportScroller.removeEventListener('scroll', viewportScrollHandler)
    }
    if (viewportScrollRAF) cancelAnimationFrame(viewportScrollRAF)
    viewportScroller = null
    viewportScrollHandler = null
    viewportScrollRAF = 0
}

function onScrollToLine(e) {
    const d = e.detail
    if (!d || typeof d.line !== 'number') return
    if (d.path && d.path !== props.file?.path) return
    if (pendingScrollRequestId === d.requestId) return
    pendingScrollRequestId = d.requestId

    const applyWhenLaidOut = () => {
        if (pendingScrollRequestId !== d.requestId) return
        const editor = view.value
        if (!editor || (d.path && d.path !== props.file?.path)) {
            pendingScrollRequestId = null
            return
        }
        const scroller = editor.scrollDOM
        // A newly mounted editor can have content but no measured viewport for
        // one or more frames. Wait for layout before calculating the center.
        if (scroller.clientHeight <= 0 && scroller.scrollHeight > 0) {
            pendingScrollRAF = requestAnimationFrame(applyWhenLaidOut)
            return
        }
        pendingScrollRequestId = null
        pendingScrollRAF = null
        window.dispatchEvent(new CustomEvent('cancel-scroll-restore'))
        scrollToLine(d.line, d.lineEnd, d.lineRanges)
        window.dispatchEvent(new CustomEvent('cm-scroll-to-line-handled', { detail: { requestId: d.requestId } }))
    }
    // Always defer the first measurement by one frame so the editor has its
    // final height after a rendered/raw view transition.
    pendingScrollRAF = requestAnimationFrame(applyWhenLaidOut)
}

// ─── Assemble extensions ───
// All extensions are passed directly to EditorState at creation — NO basicSetup,
// NO vue-codemirror. Toggleable parts live in top-level Compartments, which
// CodeMirror reconfigures reliably (verified against raw CodeMirror).
// Localized labels for the custom search panel.
function searchPhrases() {
    const zh = locale.value === 'zh'
    return {
        find: zh ? '查找' : 'Find',
        replace: zh ? '替换' : 'Replace',
        next: zh ? '下一个' : 'Next',
        previous: zh ? '上一个' : 'Previous',
        matchCase: zh ? '区分大小写' : 'Match case',
        regexp: zh ? '正则' : 'Regexp',
        byWord: zh ? '全词匹配' : 'By word',
        replaceAction: zh ? '替换' : 'Replace',
        replaceAllAction: zh ? '全部替换' : 'Replace all',
        close: zh ? '关闭' : 'Close',
    }
}

function buildAllExtensions() {
    return [
        readonlyCompartment.of(props.editable ? [] : [EditorState.readOnly.of(true)]),
        langCompartment.of([]), // placeholder; loaded async in mountLang()
        completionCompartment.of([]), // placeholder; loaded async in mountCompletion()
        lineNumbersCompartment.of(props.showLineNumbers ? [lineNumbers()] : []),
        wrapCompartment.of(props.wordWrap ? [EditorView.lineWrapping] : []),
        codeMirrorTheme,
        syntaxHighlighting(codeHighlightStyle),
        history(),
        // Tab/Space indent handling. CodeMirror 6 leaves Tab unbound by default,
        // so without indentWithTab the browser's native tab traversal swallows
        // the key while editing. It is a no-op in read-only mode (indentMore
        // returns false), and autocomplete's Tab (choose candidate) still takes
        // precedence while the completion popup is open.
        keymap.of([
            { key: 'Mod-s', run: handleSaveShortcut, preventDefault: true },
            // Ctrl/Cmd+G — go to line (issue #547). Bound ahead of the search
            // compartment, which no longer claims Mod-g for match-next.
            { key: 'Mod-g', run: openGoToLine, preventDefault: true },
            ...defaultKeymap, ...historyKeymap, indentWithTab,
        ]),
        searchCompartment.of([
            // Search state + match highlighting from @codemirror/search.
            // `search()` also carries the built-in panel's base theme, but the
            // panel itself is only created by openSearchPanel() — which this
            // component never calls — so only the state/highlight are active.
            search({ top: false }),
            highlightSelectionMatches(),
            // Custom-rendered search panel (see codeMirrorSearchPanel.ts).
            searchPanel({
                readonly: !props.editable,
                phrases: searchPhrases(),
            }),
            // Mod-f opens and focuses the panel (it does NOT toggle — see
            // openSearch); Mod-Shift-g jumps matches. The built-in searchKeymap
            // is not used so its openSearchPanel side effect never creates the
            // built-in panel.
            //
            // Mod-g is deliberately NOT match-next: Ctrl+G is the universal
            // "go to line" shortcut (issue #547), bound in the editor keymap
            // above. Match navigation stays on F3 / Shift+F3, matching what
            // @codemirror/search itself binds.
            keymap.of([
                // Same open-and-focus behaviour as the App-level Ctrl+F route:
                // a repeat press while the panel is open must refocus, not close.
                { key: 'Mod-f', run: () => { openSearch(); return true }, preventDefault: true },
                { key: 'F3', run: () => findNextSafe(), preventDefault: true },
                { key: 'Shift-F3', run: () => findPrevSafe(), preventDefault: true },
                { key: 'Mod-Shift-g', run: () => findPrevSafe(), preventDefault: true },
            ]),
            // Report panel open/close so the header search button highlight
            // stays in sync (see comment above; Vue can't watch this state).
            EditorView.updateListener.of((update) => {
                const now = update.state.field(searchPanelField, false)
                const before = update.startState.field(searchPanelField, false)
                if (now !== before) emit('searchChange', now)
            }),
        ]),
        interactionExtension,
        selectionExtension,
        editStateExtension,
        geometryExtension,
        jumpFlashCompartment.of([]),
        overlayCompartment.of([]),
    ]
}

/** Load the language extension asynchronously and apply it to the lang compartment. */
async function mountLang() {
    const ext = await buildLangExtension(props.language)
    if (view.value) {
        view.value.dispatch({ effects: langCompartment.reconfigure(ext) })
    }
}

let completionGeneration = 0

/** Load the completion extension asynchronously for languages that provide one.
 *  Only active in editable mode — read-only browsing has no completion.
 *  Uses a generation counter to discard stale results when the language prop
 *  changes while a previous mountCompletion is still in-flight. */
async function mountCompletion() {
    const gen = ++completionGeneration
    if (!props.editable) {
        // Clear any previous completion extension when switching to read-only
        if (view.value) {
            view.value.dispatch({ effects: completionCompartment.reconfigure([]) })
        }
        return
    }
    const ext = await buildCompletionExtension(props.language)
    if (gen !== completionGeneration || !view.value) return
    view.value.dispatch({ effects: completionCompartment.reconfigure(ext) })
}

function reconfigure(compartment, ext) {
    if (view.value) {
        view.value.dispatch({ effects: compartment.reconfigure(ext) })
    }
}

/** Set inputmode="none" on .cm-content to suppress mobile soft keyboard in read-only mode. */
function updateInputMode() {
    const editor = view.value
    if (!editor) return
    const contentEl = editor.contentDOM
    if (contentEl) {
        contentEl.inputMode = props.editable ? '' : 'none'
    }
}

onMounted(() => {
    view.value = new EditorView({
        parent: editorHost.value,
        state: EditorState.create({ doc: props.content || '', extensions: buildAllExtensions() }),
    })
    // Read-only browsing must not accept dictation: the factory answers null
    // and voiceTarget falls back to the capsule.
    const editor = view.value
    unregisterVoiceHost = registerVoiceHost(editor.dom, () =>
        props.editable ? codeMirrorVoiceHost(editor) : null,
    )
    updateInputMode()
    savedSnapshot = props.content || ''
    recomputeOverlay()
    mountLang()
    mountCompletion()
    sticky.init(view.value, props.file?.path, stickyScrollEnabled())
    // The scroll-restore composable looks editors up by scroll container
    // instead of importing @codemirror/view (that import used to pull this
    // whole chunk into the first screen).
    registerEditorView(view.value.scrollDOM, view.value)
    window.addEventListener('cm-scroll-to-line', onScrollToLine)
    window.addEventListener('cm-editor-viewport-line', onViewportLine)
    document.addEventListener('pointerup', onDocPointerUp)
    attachViewportLineDispatch()
    restoreMarkers()
})

onUnmounted(() => {
    window.removeEventListener('cm-scroll-to-line', onScrollToLine)
    window.removeEventListener('cm-editor-viewport-line', onViewportLine)
    document.removeEventListener('pointerup', onDocPointerUp)
    detachViewportLineDispatch()
    if (pendingScrollRAF) cancelAnimationFrame(pendingScrollRAF)
    pendingScrollRAF = null
    cancelSearchFocusFrame()
    pendingScrollRequestId = null
    if (flashTimer) clearTimeout(flashTimer)
    if (selDebounceTimer) clearTimeout(selDebounceTimer)
    sticky.teardown()
    if (view.value) unregisterEditorView(view.value.scrollDOM)
    unregisterVoiceHost?.()
    unregisterVoiceHost = null
    view.value?.destroy()
    view.value = null
})

// Reconfigure toggleable compartments when their props change.
watch([() => props.editable], () => {
    reconfigure(readonlyCompartment, props.editable ? [] : [EditorState.readOnly.of(true)])
    updateInputMode()
    // Reset edit state when entering edit mode
    canUndo.value = false
    canRedo.value = false
    dirty.value = false
    savedSnapshot = props.content || ''
    mountCompletion()
})
watch([() => props.showLineNumbers], () => {
    reconfigure(lineNumbersCompartment, props.showLineNumbers ? [lineNumbers()] : [])
    // Line numbers shift the content right; re-measure the sticky overlay offset.
    sticky.refresh()
})
watch([() => props.wordWrap], () => {
    reconfigure(wrapCompartment, props.wordWrap ? [EditorView.lineWrapping] : [])
    sticky.refresh()
})
watch([() => props.language], () => { mountLang(); mountCompletion() })

// Sticky scroll: enable/disable when browse/edit mode or the toggle changes.
// Re-init on enabling so definition lines are re-fetched against the current doc.
watch(stickyScrollEnabled, (on) => {
    if (on) {
        sticky.init(view.value, props.file?.path, true)
    } else {
        sticky.setEnabled(false)
    }
})

// Rebuild overlay decorations whenever diff/flash/path inputs change.
watch([diffMarkers, flashRanges, flashType, () => props.content], recomputeOverlay)

// Update the document when the file content changes (file switch / refresh).
// Re-create the editor state to clear undo history so the dirty indicator resets.
watch(() => props.content, (c) => {
    const editor = view.value
    if (!editor) return
    const next = c || ''
    if (editor.state.doc.toString() !== next) {
        editor.setState(EditorState.create({ doc: next, extensions: buildAllExtensions() }))
        updateInputMode()
        canUndo.value = false
        canRedo.value = false
        dirty.value = false
        // setState() rebuilds extensions from scratch, which seeds the lang
        // compartment empty. Re-apply the language so syntax highlighting
        // survives an in-place content refresh (e.g. after a quote-driven edit
        // deletes lines and the file reloads with the same language prop).
        mountLang()
        mountCompletion()
    }
    savedSnapshot = next
    // Recompute dirty even when the doc already equals the new content (the
    // common case after saving the exact text): savedSnapshot just changed, so
    // the doc now matches the saved version and the editor must become clean.
    // The `dirty.value = false` above only runs when the doc actually differed.
    dirty.value = editor.state.doc.toString() !== next
    // Sticky def lines may have shifted; clear the highlight cache and recompute.
    if (view.value) sticky.refresh()
})

// Re-init sticky scroll when switching to a different file (new symbol set).
// Also re-derive the change markers from the accumulated baseline: this
// component is NOT remounted on a file switch (it watches file.path), so the
// baseline is what lets switch-away-and-back restore the markers.
watch(() => props.file?.path, (path) => {
    if (view.value) sticky.init(view.value, path, stickyScrollEnabled())
    restoreMarkers()
})

/** Re-derive this file's markers from the accumulated baseline. */
function restoreMarkers() {
    const f = props.file
    // `content === ''` is a valid (empty) file, not "not loaded" — `null` is the
    // not-loaded/binary marker. See MarkdownPreview.restoreMarkers.
    if (f?.path && f.content !== null && f.content !== undefined) syncMarkersFor(f.path, 'code', f.content)
}

function getValue() {
    return view.value ? view.value.state.doc.toString() : (props.content || '')
}

function handleUndo() {
    if (view.value) undo(view.value)
}

function handleRedo() {
    if (view.value) redo(view.value)
}

// Open the custom search panel and put the caret in its input (used by the
// toolbar search button and the global Ctrl+F routing). The search extension is
// always mounted, so this works in both browse and edit mode.
//
// Idempotent on purpose: Ctrl+F with the panel already open must REFOCUS the
// input (the user may have clicked back into the code), never close it — a
// toggle here made a second Ctrl+F silently dismiss the bar.
function openSearch() {
    const editor = view.value
    if (!editor) return
    if (!editor.state.field(searchPanelField, false)) {
        openSearchPanelCommand(editor)
    }
    // The panel is display:none until the plugin's update() runs, which happens
    // synchronously inside dispatch(); the next frame covers the rAF-based
    // focus/select that SearchBar itself schedules when `open` flips.
    focusSearchInput(editor)
    cancelSearchFocusFrame()
    searchFocusFrame = requestAnimationFrame(() => {
        searchFocusFrame = null
        // Only if the panel is still open: the user may have dismissed it (or
        // clicked into the code) in the intervening frame, and yanking focus
        // back into a closed bar would be a new bug.
        if (view.value && view.value.state.field(searchPanelField, false)) {
            focusSearchInput(view.value)
        }
    })
}

function cancelSearchFocusFrame() {
    if (searchFocusFrame !== null) {
        cancelAnimationFrame(searchFocusFrame)
        searchFocusFrame = null
    }
}

// Close the panel and clear its query (toolbar toggle, Escape).
function closeSearch() {
    cancelSearchFocusFrame()
    const editor = view.value
    if (editor) closeSearchPanelCommand(editor)
}

// Report the search panel open/close state so the header search button can
// stay highlighted in sync (App drives the highlight via viewSearchActive).
// A Vue watch can't track CodeMirror's searchPanelField (it's not a Vue
// reactive), so this is driven by an EditorView.updateListener instead — see
// the searchCompartment below.

// F3 / Shift-F3 (and Mod-Shift-g) jump to the next/previous match. These are
// the bindings @codemirror/search itself uses; Mod-g belongs to go-to-line.
//
// The bindings set preventDefault, so a command that returns false still
// swallows the key. That makes "no query yet" a case we must handle: opening the
// search panel is what the user wants from F3 there, and returning true keeps
// the key from being both handled and (browser) find-next'd. If the panel is
// already open with an empty query, openSearchPanelCommand is a no-op — focus
// the input instead so the keypress visibly lands somewhere.
function hasSearchQuery(editor) {
    const query = getSearchQuery(editor.state)
    return !!(query && query.valid && query.search)
}
function focusSearchInput(editor) {
    editor.dom.querySelector('.cm-search input[name=search]')?.focus()
}
function navigateMatch(step) {
    const editor = view.value
    if (!editor) return false
    if (!hasSearchQuery(editor)) {
        if (editor.state.field(searchPanelField, false)) {
            focusSearchInput(editor)
            return true
        }
        return openSearchPanelCommand(editor)
    }
    return step(editor)
}
function findNextSafe() {
    return navigateMatch(findNext)
}
function findPrevSafe() {
    return navigateMatch(findPrevious)
}

/**
 * Ctrl/Cmd+G — "go to line" (issue #547).
 *
 * Mod-g used to mean "next search match". It is reassigned here because Ctrl+G
 * is the universal go-to-line shortcut; match navigation keeps F3 / Shift+F3
 * (what @codemirror/search itself binds) and the existing Mod-Shift-g.
 *
 * The prompt accepts absolute lines, ±N relative lines and percentages (see
 * parseGoToLine). The jump reuses the same instant-scroll + flash path as TOC
 * clicks, including the scroll-restore cancellation that keeps FileViewer's
 * remembered position from snapping the viewport back.
 */
async function promptGoToLine(editor, currentLine, totalLines) {
    const answer = await dialog.prompt(t('file.editor.goToLine.message'), {
        title: t('file.editor.goToLine.title'),
        value: String(currentLine),
        placeholder: t('file.editor.goToLine.placeholder'),
        confirmText: t('file.editor.goToLine.confirm'),
        // A line number is a single token: the multi-line textarea would let the
        // user insert a newline that `parseGoToLine` then rejects as invalid.
        singleLine: true,
    })
    if (answer === null) return
    const target = parseGoToLine(answer, currentLine, totalLines)
    if (target === null) {
        await dialog.alert(t('file.editor.goToLine.invalid'), {
            title: t('file.editor.goToLine.title'),
        })
        return
    }
    // The prompt is async; the editor can be gone by the time it resolves
    // (project switch rebuilds the view). Nothing to jump in that case.
    if (view.value !== editor) return
    // Same ordering as onScrollToLine: cancel a pending scroll restore before
    // moving, so FileViewer cannot override the target we just jumped to.
    window.dispatchEvent(new CustomEvent('cancel-scroll-restore'))
    scrollToLine(target)
    // Move the caret to the target line WITHOUT scrolling it into view: the
    // scroll position is already set by scrollToLine (centered), and letting
    // CodeMirror scroll would snap the target to the top edge.
    //
    // The caret is not cosmetic here. openGoToLine derives both the pre-filled
    // value and the base for "+N"/"-N" from `selection.main.head`, so leaving it
    // behind makes the next Ctrl+G pre-fill the old line and makes a relative
    // offset resolve from the wrong place.
    editor.dispatch({
        selection: { anchor: editor.state.doc.line(target).from },
        scrollIntoView: false,
    })
    // focus() uses preventScroll, so restoring the caret does not undo the jump.
    editor.focus()
}

function openGoToLine() {
    const editor = view.value
    if (!editor) return false
    const currentLine = editor.state.doc.lineAt(editor.state.selection.main.head).number
    const totalLines = editor.state.doc.lines
    void promptGoToLine(editor, currentLine, totalLines)
    return true
}

// Ctrl/Cmd+S save shortcut (Mod = Ctrl on Windows/Linux, Cmd on Mac). Mirrors
// the save button: only when editing, dirty, and not already saving.
function handleSaveShortcut() {
    if (!props.editable || (!dirty.value && !props.untitled) || props.saving) return false
    emit('save', getValue())
    return true
}

// Exit edit mode. If there are unsaved changes, confirm whether to save,
// discard, or cancel (stay editing) instead of silently exiting.
// Returns true if the edit actually exits (save or discard), false if the
// user cancels and stays editing. Callers can use this to chain a follow-up
// action (e.g. opening the preview) only after edit mode has really ended.
async function handleExit() {
    if (!dirty.value) {
        emit('exitEdit')
        return true
    }
    const choice = await dialog.confirm(t('file.editor.confirmExit'), {
        confirmText: t('file.editor.save'),
        cancelText: t('common.cancel'),
        extraText: t('file.editor.dontSave'),
        extraPrimedText: t('common.confirm'),
        onExtraAction: () => {},
    })
    if (choice === true) {
        // Save and exit (FileViewer's handleSaveAndExit reloads content and leaves edit mode).
        emit('saveAndExit', getValue())
        return true
    } else if (choice === null) {
        // Discard changes and exit.
        emit('exitEdit')
        return true
    }
    // choice === false → user cancelled; stay in edit mode.
    return false
}

// openGoToLine MUST be listed here: <script setup> only exposes what
// defineExpose names, and FileViewer calls it through the component ref. Left
// out, the App-level Ctrl+G handler (the path taken when the editor is not yet
// focused — i.e. right after opening a file) silently does nothing.
defineExpose({ getValue, scrollToLine, getView: () => view.value, handleExit, isDirty: () => dirty.value, openSearch, closeSearch, openGoToLine })
</script>

<style scoped>
.cm-viewer {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-height: 0;
    overflow: hidden;
    background: var(--code-bg);
    position: relative;
}
/* Edit mode: tint the whole code area with the accent color so browse vs edit
   are clearly distinct at a glance. */
.cm-viewer.is-editable {
    --code-bg-editing: color-mix(in srgb, var(--accent-color) 6%, var(--code-bg));
    background: var(--code-bg-editing);
}
.cm-host {
    flex: 1;
    min-height: 0;
    overflow: hidden;
    position: relative;
}
.code-editor-actions {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    justify-content: flex-end;
    padding: var(--space-3) var(--space-6);
    border-top: 1px solid var(--border-color);
    background: var(--bg-secondary);
    flex-shrink: 0;
}
.code-editor-status {
    margin-right: auto;
    display: flex;
    align-items: center;
}
.dirty-dot {
    width: calc(8 * var(--dp));
    height: calc(8 * var(--dp));
    border-radius: 50%;
    background: var(--accent-color);
    flex-shrink: 0;
    transition: opacity var(--duration-slow);
}
.editor-btn.icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: calc(5 * var(--dp)) var(--space-4);
    line-height: 1;
}
.editor-btn {
    padding: calc(5 * var(--dp)) calc(14 * var(--dp));
    border: 1px solid var(--border-color);
    border-radius: var(--radius-lg);
    background: transparent;
    color: var(--text-secondary);
    font-size: var(--font-size-sm);
    font-weight: var(--font-weight-medium);
    cursor: pointer;
}
@media (hover: hover) {
  .editor-btn:hover { border-color: var(--accent-color); color: var(--accent-color); }
  .editor-btn.primary:hover { filter: brightness(1.1); }
}
.editor-btn.primary { background: var(--accent-color); border-color: var(--accent-color); color: #fff; }
.editor-btn:disabled { opacity: var(--opacity-muted); cursor: not-allowed; pointer-events: none; }
</style>

<style>
/* Search-panel styles live in the shared SearchBar component
   (components/common/SearchBar.vue → assets/search-bar.css), which both the
   CodeMirror panel and the markdown preview render. Only the .cm-panels host
   positioning is needed here.

   CodeMirror DOM (`.cm-editor`, `.cm-scroller`, `.cm-content`) is injected
   dynamically, so it lacks the scoped attribute — these rules MUST be global.
   Mirrors the browse-mode CodePreview styles. */

/* Bound the editor to the host (viewport) height so the scroller can overflow
   and scroll vertically. CM forces its own editor sizing, so we use !important. */
.cm-host .cm-editor {
    height: 100% !important;
    overflow: hidden;
}
/* In edit mode, tint the CodeMirror editor background and gutters to match the
   tinted container so the whole editable region reads as one distinct block. */
.cm-viewer.is-editable .cm-editor,
.cm-viewer.is-editable .cm-gutters {
    background: var(--code-bg-editing);
}
.cm-host .cm-editor .cm-scroller {
    height: 100% !important;
    overflow-y: auto;
}
/* Allow horizontal scroll for long lines when NOT wrapping (min-width: max-content).
   When wrapping is enabled (cm-lineWrapping), relax so soft-wrap actually wraps. */
.cm-host .cm-content.cm-lineWrapping {
    min-width: 0;
}

.cm-viewer.cm-readonly .cm-cursor,
.cm-viewer.cm-readonly .cm-activeLine,
.cm-viewer.cm-readonly .cm-activeLineGutter {
    display: none;
}

/* Read-only mode keeps CodeMirror's default selection: text is selectable by
   drag (desktop) / long-press (mobile) and copyable with Ctrl/Cmd+C. The
   selection-driven quote bar reacts to CodeMirror's internal selection changes.
   No user-select override is applied to the content. */

/* Diff marker gutter label */
.cm-diff-gutter-marker {
    display: inline-block;
    min-width: calc(16 * var(--dp));
    text-align: center;
    font-size: var(--font-size-xs);
    font-weight: var(--font-weight-semibold);
    line-height: var(--line-height-relaxed);
    cursor: pointer;
    user-select: none;
    border-radius: var(--radius-xs);
    padding: 0 var(--space-1);
}
@media (hover: hover) {
    .cm-diff-gutter-marker:hover {
        background: color-mix(in srgb, var(--accent-color) 20%, transparent);
    }
}
/* Change-navigation landed on this gutter label: pulse it in the marker's own
   accent. Class toggled by flashElement(); keyframes + reduced-motion handling
   live in code-viewer.css (the shared flash family). */
.cm-diff-gutter-rail-flash {
    animation: diff-rail-flash var(--flash-duration, 0.7s) ease-out forwards;
}
/* Diff line backgrounds + leading rail.
   Declared in the shared diff-row stylesheet (css/diff-rows.css) so a changed
   line reads the same here as in the git history, the diff drawer and the chat
   tool-call edits. The gutter labels below stay local: they are this surface's
   own M/D/+ affordance. */
.cm-diff-gutter-M { color: var(--diff-mod-accent); }
.cm-diff-gutter-D { color: var(--diff-del-accent); }
.cm-diff-gutter-A { color: var(--diff-add-accent); }

/* Word-wrap mode */
.cm-viewer .cm-lineWrapping { word-break: break-all; }

/* Sticky scroll overlay (VS Code-style pinned scope definition lines).
   The overlay is injected into .cm-scroller as a sibling of .cm-content, so
   position:sticky pins it to the scroller's top while the code scrolls beneath.
   height:0 keeps it from pushing content; rows overflow above it. */
.cm-viewer .sticky-scroll-overlay {
    /* Vertically sticky only (top:0). NO left constraint — on the horizontal axis it
       stays in the flex row's normal flow, so it scrolls left/right with the content
       lines just like a normal line. */
    position: sticky;
    top: 0;
    height: 0;
    width: 0;
    overflow: visible;
    /* .cm-scroller is display:flex; a sticky overlay in the flex row must take no
       width so it doesn't shrink the .cm-content. Rows overflow to full width via
       --sticky-width. */
    flex: 0 0 0;
    /* Below the line-number gutter (z-index:200): when the sticky rows slide left on
       horizontal scroll, the fixed line numbers stay on top instead of being covered.
       Still above the code content so the sticky rows are visible over it. */
    z-index: 5;
    pointer-events: none;
}
.cm-viewer .sticky-line {
    /* Full-width row from the editor's left edge (covers the gutter region like
       VS Code), so the bar isn't pushed right by the line-number column. */
    position: absolute;
    left: 0;
    width: var(--sticky-width, 100%);
    min-width: 0;
    background: var(--code-bg);
    border-bottom: 1px solid var(--border-color);
    opacity: var(--opacity-hover);
    cursor: pointer;
    font-family: var(--font-mono);
    font-size: var(--font-size-md);
    line-height: calc(20.8 * var(--dp));
    pointer-events: auto;
}
@media (hover: hover) {
    .cm-viewer .sticky-line:hover {
        opacity: 1;
        background: var(--bg-tertiary);
    }
}
/* Code text starts after the line-number gutter (--sticky-left), so it aligns with
   the content text and doesn't overlap the fixed line numbers. */
.cm-viewer .sticky-line-code {
    position: absolute;
    left: var(--sticky-left, 0);
    top: 0;
    height: 100%;
    overflow: hidden;
    white-space: pre;
}
.cm-viewer .cm-lineWrapping .sticky-line-code {
    white-space: pre-wrap;
    word-break: break-all;
    overflow-wrap: break-word;
}

/* Autocomplete tooltip */
.cm-viewer .cm-tooltip {
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  box-shadow: 0 calc(4 * var(--dp)) calc(12 * var(--dp)) rgba(0, 0, 0, 0.3);
}
.cm-viewer .cm-tooltip-autocomplete {
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
  max-height: calc(200 * var(--dp));
}
.cm-viewer .cm-tooltip-autocomplete ul li {
  padding: var(--space-1) var(--space-4) var(--space-1) var(--space-2);
}
.cm-viewer .cm-completionIcon {
  width: calc(16 * var(--dp));
  font-size: var(--font-size-xs);
  opacity: var(--opacity-soft);
}
.cm-viewer .cm-completionIcon-class::after { color: var(--code-syntax-type); }
.cm-viewer .cm-completionIcon-constant::after { color: var(--code-syntax-number); }
.cm-viewer .cm-completionIcon-enum::after { color: var(--code-syntax-type); }
.cm-viewer .cm-completionIcon-function::after { color: var(--code-syntax-function); }
.cm-viewer .cm-completionIcon-interface::after { color: var(--code-syntax-type); }
.cm-viewer .cm-completionIcon-keyword::after { color: var(--code-syntax-keyword); }
.cm-viewer .cm-completionIcon-method::after { color: var(--code-syntax-function); }
.cm-viewer .cm-completionIcon-namespace::after { color: var(--code-syntax-type); }
.cm-viewer .cm-completionIcon-property::after { color: var(--code-syntax-property); }
.cm-viewer .cm-completionIcon-text::after { color: var(--text-muted); }
.cm-viewer .cm-completionIcon-type::after { color: var(--code-syntax-type); }
.cm-viewer .cm-completionIcon-variable::after { color: var(--code-syntax-variable); }
.cm-viewer .cm-completionLabel {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: calc(300 * var(--dp));
}
.cm-viewer .cm-completionDetail {
  color: var(--text-muted);
  font-style: italic;
}
.cm-viewer .cm-activeCompletion {
  background: color-mix(in srgb, var(--accent-color) 20%, transparent);
  color: var(--text-primary);
}
.cm-viewer .cm-completionMatchedText {
  color: var(--accent-color);
  font-weight: var(--font-weight-semibold);
}

/* Search panel (custom-rendered via the shared SearchBar component). The
   .cm-panels host is appended to view.dom by codeMirrorSearchPanel.ts; the
   SearchBar component (with its full-width bottom-bar layout and all control
   styles) lives in components/common/SearchBar.vue + assets/search-bar.css. */
.cm-viewer .cm-panels {
  background: transparent;
  border: none;
}
.cm-viewer .cm-textfield-autofill {
  color-scheme: dark;
}
</style>
