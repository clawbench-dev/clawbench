<template>
  <div class="md-editor">
    <div ref="hostRef" class="md-editor-host markdown-body" :data-file-path="file?.path || ''"></div>

    <!-- Table bar: shown while the caret sits inside a table. mousedown.prevent
         keeps the editor's selection alive, so the command applies to the cell
         the user was in instead of the collapsed caret. -->
    <div
      v-if="tableCtx && tableStyle"
      class="md-float-bar md-table-bar"
      :style="tableStyle"
      @mousedown.prevent
    >
      <button class="md-bar-btn" :title="t('file.editor.table.rowAbove')" @click="handleTableAction('row-above')">
        <ArrowUpToLine :size="14" /><span>{{ t('file.editor.table.row') }}</span>
      </button>
      <button class="md-bar-btn" :title="t('file.editor.table.rowBelow')" @click="handleTableAction('row-below')">
        <ArrowDownToLine :size="14" /><span>{{ t('file.editor.table.row') }}</span>
      </button>
      <button class="md-bar-btn" :title="t('file.editor.table.deleteRow')" :disabled="!tableCtx.canDeleteRow" @click="handleTableAction('row-delete')">
        <Trash2 :size="14" /><span>{{ t('file.editor.table.row') }}</span>
      </button>
      <span class="md-bar-sep"></span>
      <button class="md-bar-btn" :title="t('file.editor.table.colLeft')" @click="handleTableAction('col-left')">
        <ArrowLeftToLine :size="14" /><span>{{ t('file.editor.table.col') }}</span>
      </button>
      <button class="md-bar-btn" :title="t('file.editor.table.colRight')" @click="handleTableAction('col-right')">
        <ArrowRightToLine :size="14" /><span>{{ t('file.editor.table.col') }}</span>
      </button>
      <button class="md-bar-btn" :title="t('file.editor.table.deleteCol')" :disabled="!tableCtx.canDeleteCol" @click="handleTableAction('col-delete')">
        <Trash2 :size="14" /><span>{{ t('file.editor.table.col') }}</span>
      </button>
      <span class="md-bar-sep"></span>
      <button class="md-bar-btn" :class="{ active: tableCtx.alignment === 'left' }" :title="t('file.editor.table.alignLeft')" @click="handleTableAction('align-left')">
        <TextAlignStart :size="14" />
      </button>
      <button class="md-bar-btn" :class="{ active: tableCtx.alignment === 'center' }" :title="t('file.editor.table.alignCenter')" @click="handleTableAction('align-center')">
        <TextAlignCenter :size="14" />
      </button>
      <button class="md-bar-btn" :class="{ active: tableCtx.alignment === 'right' }" :title="t('file.editor.table.alignRight')" @click="handleTableAction('align-right')">
        <TextAlignEnd :size="14" />
      </button>
      <span class="md-bar-sep"></span>
      <button class="md-bar-btn is-danger" :title="t('file.editor.table.deleteTable')" @click="handleTableAction('table-delete')">
        <Table :size="14" />
      </button>
    </div>

    <!-- Inline format bar: shown for a non-empty text selection. -->
    <div
      v-if="formatCtx && formatStyle"
      class="md-float-bar md-format-bar"
      :style="formatStyle"
      @mousedown.prevent
    >
      <button class="md-bar-btn" :title="t('file.editor.format.bold')" @click="handleFormat('bold')"><Bold :size="14" /></button>
      <button class="md-bar-btn" :title="t('file.editor.format.italic')" @click="handleFormat('italic')"><Italic :size="14" /></button>
      <button class="md-bar-btn" :title="t('file.editor.format.strikethrough')" @click="handleFormat('strike')"><Strikethrough :size="14" /></button>
      <button class="md-bar-btn" :title="t('file.editor.format.code')" @click="handleFormat('code')"><Code :size="14" /></button>
      <span class="md-bar-sep"></span>
      <button class="md-bar-btn" :title="t('file.editor.format.link')" @click="handleFormat('link')"><Link :size="14" /></button>
    </div>

    <div class="code-editor-actions">
      <span class="code-editor-status">
        <span class="dirty-dot" v-if="dirty"></span>
      </span>
      <button class="editor-btn icon-btn" :disabled="saving || !canInsertTable" @mousedown.prevent @click="handleInsertTable" :title="t('file.editor.table.insert')">
        <Table :size="16" />
      </button>
      <button class="editor-btn icon-btn" :disabled="saving" @mousedown.prevent @click="handleUndo" :title="t('file.editor.undo')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M3 10h13a4 4 0 0 1 0 8H9"/><path d="M3 10l5-5M3 10l5 5"/></svg>
      </button>
      <button class="editor-btn icon-btn" :disabled="saving" @mousedown.prevent @click="handleRedo" :title="t('file.editor.redo')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M21 10H8a4 4 0 0 0 0 8h7"/><path d="M21 10l-5-5M21 10l-5 5"/></svg>
      </button>
      <button v-if="dirty" class="editor-btn icon-btn primary" :disabled="saving" @mousedown.prevent @click="emitSave()" :title="t('file.editor.save')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><polyline points="17 21 17 13 7 13 7 21"/><polyline points="7 3 7 8 15 8"/></svg>
      </button>
      <button class="editor-btn icon-btn" @mousedown.prevent @click="handleExit" :title="t('file.editor.exitEdit')">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M18 6L6 18M6 6l12 12"/></svg>
      </button>
    </div>
  </div>
</template>

<script setup>
/**
 * WYSIWYG markdown editing (Milkdown), the second way to edit a markdown file.
 *
 * Source editing stays on CodeMirror; this component is only mounted while the
 * user picked the visual mode, so it can be loaded lazily (FileViewer imports
 * it through defineAsyncComponent) — the editor stack is ~200KB and has no
 * business in the first-screen bundle.
 *
 * The component deliberately mirrors CodeMirrorViewer's contract
 * (handleExit / isDirty / save / saveAndExit / exitEdit) so FileViewer's dirty
 * guard, back gesture and save flow keep working without branching per editor.
 *
 * Markdown stays the source of truth: the document is parsed on mount and
 * serialized back on save, which means the file is rewritten in this editor's
 * normal form. Table column padding and list markers can shift; that is why
 * FileViewer refuses files whose structure would be destroyed (frontmatter).
 */
import { ref, shallowRef, onMounted, onBeforeUnmount, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import {
    ArrowDownToLine,
    ArrowLeftToLine,
    ArrowRightToLine,
    ArrowUpToLine,
    Bold,
    Code,
    Italic,
    Link,
    Strikethrough,
    Table,
    TextAlignCenter,
    TextAlignEnd,
    TextAlignStart,
    Trash2,
} from 'lucide-vue-next'
import { Editor, rootCtx, defaultValueCtx, editorViewOptionsCtx, prosePluginsCtx, editorViewCtx } from '@milkdown/kit/core'
import {
    commonmark,
    imageSchema,
    toggleEmphasisCommand,
    toggleInlineCodeCommand,
    toggleLinkCommand,
    toggleStrongCommand,
} from '@milkdown/kit/preset/commonmark'
import { gfm, insertTableCommand, toggleStrikethroughCommand } from '@milkdown/kit/preset/gfm'
import { history, undoCommand, redoCommand } from '@milkdown/kit/plugin/history'
import { listener, listenerCtx } from '@milkdown/kit/plugin/listener'
import { callCommand, getMarkdown, $view, replaceAll } from '@milkdown/kit/utils'
import { resolveMarkdownImageSrc } from '@/utils/markdownImageSrc.ts'
import { createMathPlugins } from './milkdownMath.ts'
import { createCodeBlockView, createHighlightPlugin } from './milkdownCodeBlock.ts'
import { createHtmlBlockView } from './milkdownHtmlBlock.ts'
import { createHeadingAnchorPlugin } from './milkdownHeadingAnchors.ts'
import {
    createSelectionPlugin,
    createTableContextPlugin,
    readSelection,
    readTableContext,
    runTableAction,
} from './milkdownTable.ts'
import { useDialog } from '@/composables/useDialog.ts'
import { appLog } from '@/utils/appLog.ts'

const props = defineProps({
    /** Original file text — the round-trip baseline for the dirty check. */
    content: { type: String, default: '' },
    saving: { type: Boolean, default: false },
    /** Open file; only `path` is used (resolving relative image srcs). */
    file: { type: Object, default: null },
})
const emit = defineEmits(['save', 'saveAndExit', 'exitEdit'])

const { t } = useI18n()
const dialog = useDialog()

const hostRef = ref(null)
const editor = shallowRef(null)
const dirty = ref(false)
/** Caret's table context, reported by the table plugin. */
const tableCtx = ref(null)
/** Viewport-relative style for the table bar; null hides it. */
const tableStyle = ref(null)
/** Non-empty text selection the format bar serves; null hides it. */
const formatCtx = ref(null)
const formatStyle = ref(null)
/** A table may be inserted at the caret (plain paragraph, not a cell). */
const canInsertTable = ref(false)
/** Last persisted text. Saving rewrites props.content, which advances this. */
const baseline = ref(props.content || '')
/**
 * The exact string handed to the save flow. A successful save comes back as
 * `props.content`; matching it lets the baseline advance even when the user
 * kept typing while the write was in flight.
 */
let pendingSave = null

/** Current document as markdown. Synchronous: Milkdown's serializer runs here. */
function getValue() {
    if (!editor.value) return baseline.value
    try {
        return editor.value.action(getMarkdown())
    } catch {
        return baseline.value
    }
}

function isDirty() {
    // A serializer failure must never read as "clean": that would let the exit
    // path discard edits without a prompt. Treat it as dirty instead.
    try {
        if (!editor.value) return false
        return editor.value.action(getMarkdown()) !== baseline.value
    } catch {
        return true
    }
}

function handleUndo() {
    editor.value?.action(callCommand(undoCommand.key))
}
function handleRedo() {
    editor.value?.action(callCommand(redoCommand.key))
}

/** The box the floating bars are positioned inside (`.md-editor`). */
function editorBox() {
    return hostRef.value?.parentElement?.getBoundingClientRect() ?? null
}

/**
 * Anchor the table bar above the table's top edge, right-aligned to it. Both
 * coordinates are recomputed on scroll: the bar is absolutely positioned in the
 * editor box while the document scrolls inside it, so a CSS anchor would drift.
 * When the table scrolls out of the reading area the bar follows it out of the
 * box and the editor's overflow clips it — no explicit visibility test needed.
 */
function updateTablePosition() {
    const ctx = tableCtx.value
    const view = editor.value?.ctx.get(editorViewCtx)
    const box = editorBox()
    if (!ctx || !view || !box) {
        tableStyle.value = null
        return
    }
    const dom = view.nodeDOM(ctx.tablePos)
    if (!(dom instanceof HTMLElement)) {
        tableStyle.value = null
        return
    }
    const tableRect = dom.getBoundingClientRect()
    // No room above (the table starts the document): sit on its first row
    // instead of being clipped by the editor's overflow.
    const above = tableRect.top - box.top >= 40
    const top = above ? tableRect.top - box.top - 6 : tableRect.top - box.top + 2
    const right = tableRect.right - box.left
    const left = tableRect.left - box.left
    // Right-aligned to the table's edge when there is room for the bar to the
    // left of it; otherwise it hangs off the table's left edge, but never so
    // far right that the bar would be cut off by the editor's overflow.
    const alignRight = right > 360
    const x = alignRight ? right : Math.max(0, Math.min(left, box.width - 360))
    tableStyle.value = {
        top: `${top}px`,
        left: `${x}px`,
        transform: `translate(${alignRight ? '-100%' : '0'}, ${above ? '-100%' : '0'})`,
    }
}

/** Same idea for the inline format bar, anchored to the selection's top edge. */
function updateFormatPosition() {
    const info = formatCtx.value
    const view = editor.value?.ctx.get(editorViewCtx)
    const box = editorBox()
    if (!info || !view || !box) {
        formatStyle.value = null
        return
    }
    const start = view.coordsAtPos(info.from)
    const end = view.coordsAtPos(info.to)
    const above = Math.min(start.top, end.top) - box.top >= 40
    const top = above
        ? Math.min(start.top, end.top) - box.top - 6
        : Math.max(start.bottom, end.bottom) - box.top + 6
    formatStyle.value = {
        top: `${top}px`,
        left: `${(start.left + end.right) / 2 - box.left}px`,
        transform: `translate(-50%, ${above ? '-100%' : '0'})`,
    }
}

let positionFrame = 0
function refreshPositions() {
    if (positionFrame) return
    positionFrame = requestAnimationFrame(() => {
        positionFrame = 0
        updateTablePosition()
        updateFormatPosition()
    })
}

const tableContextPlugin = createTableContextPlugin((ctx) => {
    tableCtx.value = ctx
    void nextTick(updateTablePosition)
})

/** Both pieces of chrome derive from one selection report. */
function applySelection(ctx) {
    formatCtx.value = !ctx.empty && !ctx.blocked ? { from: ctx.from, to: ctx.to } : null
    canInsertTable.value = ctx.canInsertBlock
    void nextTick(updateFormatPosition)
}
const selectionPlugin = createSelectionPlugin(applySelection)

/**
 * The plugins report on every change, but their first report runs while
 * `editor` is still being assigned — a document that opens with the caret in a
 * table (or with a selection) would never position its bar. Re-read both
 * contexts once the editor exists.
 */
function refreshChrome() {
    const view = editor.value?.ctx.get(editorViewCtx)
    if (!view) return
    tableCtx.value = readTableContext(view.state)
    applySelection(readSelection(view.state))
    void nextTick(() => {
        updateTablePosition()
        updateFormatPosition()
    })
}

function handleTableAction(action) {
    const view = editor.value?.ctx.get(editorViewCtx)
    if (!view) return
    runTableAction(view, action)
    void nextTick(updateTablePosition)
}

function handleInsertTable() {
    if (!canInsertTable.value) return
    editor.value?.action(callCommand(insertTableCommand.key, { row: 3, col: 3 }))
    editor.value?.ctx.get(editorViewCtx)?.focus()
}

const FORMAT_COMMANDS = {
    bold: toggleStrongCommand,
    italic: toggleEmphasisCommand,
    strike: toggleStrikethroughCommand,
    code: toggleInlineCodeCommand,
}

async function handleFormat(kind) {
    if (!editor.value) return
    if (kind === 'link') {
        const href = await dialog.prompt(t('file.editor.format.linkPrompt'), {
            title: t('file.editor.format.link'),
            value: 'https://',
            // A URL is a single token; the 3-row textarea invited a stray newline.
            singleLine: true,
        })
        if (!href) return
        editor.value.action(callCommand(toggleLinkCommand.key, { href }))
    } else {
        editor.value.action(callCommand(FORMAT_COMMANDS[kind].key))
    }
    editor.value?.ctx.get(editorViewCtx)?.focus()
}

/**
 * Image node view: markdown stores `screenshots/a.png`, the browser needs
 * `/api/fs/raw/docs/screenshots/a.png`. The document keeps the original src, so
 * only the rendered <img> is rewritten (and re-rewritten on every node update).
 */
// One cache-busting stamp per editor session: a fresh Date.now() on every node
// update would give the <img> a new URL on each keystroke and refetch it.
const imageStamp = Date.now()

const imageView = $view(imageSchema.node, () => (node) => {
    const img = document.createElement('img')
    img.className = 'md-editor-image'
    const apply = (n) => {
        img.src = resolveMarkdownImageSrc(n.attrs.src, props.file?.path, imageStamp)
        img.alt = n.attrs.alt || ''
        if (n.attrs.title) img.title = n.attrs.title
        else img.removeAttribute('title')
    }
    apply(node)
    return {
        dom: img,
        update: (next) => {
            if (next.type.name !== 'image') return false
            apply(next)
            return true
        },
        // Setting src from the node view is our own write, not a document edit.
        ignoreMutation: () => true,
    }
})

// Formulas are atoms; double-clicking one edits its LaTeX in a prompt.
const mathPlugins = createMathPlugins((value) =>
    dialog.prompt(t('file.editor.editMath'), { value, title: t('file.editor.editMath') }),
)

// Raw HTML blocks (a README's centred hero image, an author's <div> callout)
// are rendered in place instead of showing their tags. The atom keeps the
// source, so a save writes back exactly what was there; double-click edits it.
const htmlBlockView = createHtmlBlockView({
    filePath: () => props.file?.path,
    stamp: imageStamp,
    edit: (value) => dialog.prompt(t('file.editor.editHtml'), {
        value,
        title: t('file.editor.editHtml'),
        enterInsertsNewline: true,
    }),
})
const codeBlockView = createCodeBlockView()
const highlightPlugin = createHighlightPlugin()
const headingAnchorPlugin = createHeadingAnchorPlugin()

function emitSave() {
    const value = getValue()
    pendingSave = value
    emit('save', value)
}

// Ctrl/Cmd+S mirrors the save button. Registered on the host (not window) so it
// only fires while the editor owns focus.
function handleKeydown(e) {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault()
        // isDirty() reads the live document: the listener that drives the dot is
        // debounced, so a keystroke followed immediately by Ctrl+S would still
        // look clean for a moment.
        if (isDirty() && !props.saving) emitSave()
    }
}

// Exit edit mode with the same save / discard / cancel confirmation the source
// editor uses. Returns true when editing really ends, false when the user
// cancels — FileViewer chains navigation actions on that answer.
async function handleExit() {
    if (!isDirty()) {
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
        pendingSave = getValue()
        emit('saveAndExit', pendingSave)
        return true
    }
    if (choice === null) {
        emit('exitEdit')
        return true
    }
    return false
}

let mounted = true

onMounted(async () => {
    const host = hostRef.value
    if (!host) return
    host.addEventListener('keydown', handleKeydown)
    host.addEventListener('scroll', refreshPositions, { passive: true })
    window.addEventListener('resize', refreshPositions)
    try {
        editor.value = await Editor.make()
            .config((ctx) => {
                ctx.set(rootCtx, host)
                ctx.set(defaultValueCtx, baseline.value)
                ctx.set(editorViewOptionsCtx, { editable: () => true })
                ctx.get(listenerCtx).markdownUpdated((_ctx, markdown) => {
                    dirty.value = markdown !== baseline.value
                })
                // ProseMirror plugins (not Milkdown plugins) go through this ctx.
                ctx.update(prosePluginsCtx, (plugins) => [
                    ...plugins,
                    highlightPlugin,
                    headingAnchorPlugin,
                    tableContextPlugin,
                    selectionPlugin,
                ])
            })
            .use(commonmark)
            .use(gfm)
            .use(history)
            .use(listener)
            .use(imageView)
            .use(mathPlugins)
            .use(htmlBlockView)
            .use(codeBlockView)
            .create()
        if (!mounted) {
            // Unmounted while the async create was in flight.
            await editor.value.destroy()
            editor.value = null
        } else {
            // The baseline is the editor's OWN serialization of what it parsed,
            // not the raw file text: Milkdown normalizes some syntax (table
            // column padding, list markers), so comparing against the file would
            // mark every such document dirty the moment it opens and prompt
            // "save changes?" before the user touched anything.
            baseline.value = getValue()
            dirty.value = false
            refreshChrome()
        }
    } catch (err) {
        // Creating the editor must never leave the user stuck in a blank pane:
        // log it and hand control back so the viewer can fall back to source.
        appLog.e('MilkdownEditor', 'failed to create editor', err)
        emit('exitEdit')
    }
})

onBeforeUnmount(() => {
    mounted = false
    hostRef.value?.removeEventListener('keydown', handleKeydown)
    hostRef.value?.removeEventListener('scroll', refreshPositions)
    window.removeEventListener('resize', refreshPositions)
    if (positionFrame) cancelAnimationFrame(positionFrame)
    const ed = editor.value
    editor.value = null
    if (ed) void ed.destroy()
})

/**
 * Content changed underneath us. Three cases, in order:
 *
 * 1. Our own save came back (or nothing actually changed): advance the baseline.
 * 2. The user typed while the save was in flight: `props.content` is the text we
 *    handed to the write, so advance the baseline to it and recompute dirty
 *    against the live document (it stays dirty — those newer edits are unsaved).
 * 3. An external change (file rewritten on disk, or the user accepted the
 *    "reload?" prompt): adopt it. When the buffer was dirty the prompt already
 *    asked; when it was clean the source editor replaces its document the same
 *    way. Ignoring it would let the next save silently overwrite the new text.
 */
let applyingExternal = false
watch(() => props.content, (next) => {
    if (applyingExternal || !editor.value) return
    const value = next || ''
    if (value === getValue()) {
        pendingSave = null
        baseline.value = value
        dirty.value = false
        return
    }
    if (pendingSave !== null && value === pendingSave) {
        pendingSave = null
        baseline.value = value
        dirty.value = getValue() !== baseline.value
        return
    }
    applyingExternal = true
    try {
        editor.value.action(replaceAll(value, true))
        pendingSave = null
        baseline.value = getValue()
        dirty.value = false
    } catch (err) {
        // Parsing the replacement failed: keep the current buffer (dirty) rather
        // than leaving a half-applied document.
        appLog.e('MilkdownEditor', 'failed to apply external content', err)
        dirty.value = true
    } finally {
        applyingExternal = false
    }
})

defineExpose({
    getValue,
    isDirty,
    handleExit,
    /** The Milkdown instance; tests drive ProseMirror state through it. */
    getEditor: () => editor.value,
})
</script>

<style scoped>
.md-editor {
    position: relative;
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    overflow: hidden;
}
/* The host doubles as the reading column (.markdown-body supplies the width,
   padding and typography); it owns the scroll so the toolbar stays put. */
.md-editor-host {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overflow-x: hidden;
}
/* Floating editing bars (table controls, inline format). Their coordinates are
   computed from the anchored DOM node on scroll, so they stay put relative to
   the document instead of the editor box. width: max-content overrides the
   shrink-to-fit rule for absolute elements — anchored at the table's right
   edge, the available space to the right is near zero and the buttons would
   wrap into a vertical column. max-width still folds it on narrow screens. */
.md-float-bar {
    position: absolute;
    z-index: 20;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: calc(2 * var(--dp));
    width: max-content;
    max-width: calc(100% - 16px);
    padding: calc(3 * var(--dp));
    border: 1px solid var(--border-color);
    border-radius: var(--radius-lg);
    background: var(--bg-elevated);
    box-shadow: var(--shadow-md);
    user-select: none;
}
.md-bar-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: calc(3 * var(--dp));
    min-width: calc(26 * var(--dp));
    height: calc(26 * var(--dp));
    padding: 0 calc(6 * var(--dp));
    border: none;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text-secondary);
    font-size: var(--font-size-xs);
    line-height: 1;
    cursor: pointer;
}
@media (hover: hover) {
    .md-bar-btn:hover:not(:disabled) {
        color: var(--text-primary);
        background: color-mix(in srgb, var(--text-primary) 12%, transparent);
    }
}
.md-bar-btn.active {
    color: var(--text-primary);
    background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}
.md-bar-btn.is-danger:not(:disabled) {
    color: var(--color-red);
}
.md-bar-btn:disabled {
    opacity: var(--opacity-muted);
    cursor: default;
    pointer-events: none;
}
.md-bar-sep {
    width: 1px;
    height: calc(16 * var(--dp));
    margin: 0 calc(2 * var(--dp));
    background: var(--border-color);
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
/* ProseMirror's editable surface is created at runtime, so scoped rules cannot
   reach it — these must stay global (same reason CodeMirrorViewer keeps its
   .cm-* rules in an unscoped block). Typography comes from .markdown-body. */
.md-editor-host .ProseMirror {
    outline: none;
    min-height: 100%;
    padding-bottom: calc(80 * var(--dp));
    white-space: pre-wrap;
    overflow-wrap: break-word;
}
/* Milkdown wraps the editable surface in a `.milkdown` div; without a height it
   collapses to content height and the empty area below the last block cannot be
   clicked to place the caret. */
.md-editor-host .milkdown {
    min-height: 100%;
}
.md-editor-host .ProseMirror > *:first-child {
    margin-top: 0;
}
.md-editor-host .ProseMirror-selectednode {
    outline: 2px solid var(--accent-color);
}
/* ProseMirror wraps every cell's text in a paragraph, and the reading view's
   `p { margin-bottom: 1em }` would add an empty line under each cell — every
   table row would grow ~1em taller than the same table in the preview (whose
   cells are plain text). Only spacing between paragraphs inside a cell stays. */
.md-editor-host .ProseMirror th p,
.md-editor-host .ProseMirror td p {
    margin: 0;
}
.md-editor-host .ProseMirror th p + p,
.md-editor-host .ProseMirror td p + p {
    margin-top: 0.5em;
}
.md-editor-host .md-editor-image {
    max-width: 100%;
    height: auto;
    border-radius: var(--radius-md);
    vertical-align: bottom;
}
/* Raw HTML: a complete element owns its line, a lone void element stays in the
   text flow. The block is rendered, not editable — double-click edits source. */
.md-editor-host .md-html-block {
    display: block;
    margin: 0.4em 0;
    /* The editable surface inherits pre-wrap; the authored source's newlines
       and indentation must not turn into visible gaps inside rendered HTML. */
    white-space: normal;
}
.md-editor-host .md-html-block img {
    max-width: 100%;
    height: auto;
}
/* Rendered formulas (atoms): inline ones sit in the text flow, display ones
   take a centred block like the preview's `.katex-display`. Double-click edits
   the source, so give them a pointer cursor and no text selection. */
.md-editor-host .md-math-inline,
.md-editor-host .md-math-block {
    cursor: pointer;
    user-select: none;
}
.md-editor-host .md-math-block {
    margin: 1em 0;
    overflow-x: auto;
    overflow-y: hidden;
}
/* Mermaid preview sits above the still-editable fenced source. */
.md-editor-host .md-code-block {
    margin: 1em 0;
}
.md-editor-host .md-code-preview {
    margin-bottom: var(--space-4);
}
.md-editor-host .md-code-preview .mermaid {
    margin: 0;
}
</style>
