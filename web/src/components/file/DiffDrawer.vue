<template>
  <BottomSheet
    :open="visible"
    :auto="true"
    :transparent-overlay="true"
    size="wide"
    @close="emit('close')"
  >
    <template #header>
      <FileDiff :size="16" class="bs-header-icon" />
      <span class="diff-drawer-title">{{ title }}</span>
      <div class="diff-drawer-actions">
        <button
          v-if="canUndo"
          class="diff-action-btn"
          :disabled="busy"
          @click.stop="handleUndo"
        >
          <Undo2 :size="14" />
          <LoadingIndicator v-if="busy" size="sm" inline />
          <span v-else>{{ t('git.diffView.undo') }}</span>
        </button>
      </div>
    </template>
    <div class="diff-drawer-body">
      <!-- Unified diff table view with char-level highlighting -->
      <template v-if="diffLines && diffLines.length > 0">
        <table class="diff-table">
          <tr
            v-for="(row, i) in renderedRows"
            :key="i"
            class="diff-line"
            :class="[`diff-line-${row.type}`, { 'diff-line-ellipsis': row.isEllipsis }]"
          >
            <td class="diff-content"><span v-html="row.html" /></td>
          </tr>
        </table>
      </template>
      <!-- Fallback: inline char-level diff (legacy) -->
      <template v-else-if="charDiff">
        <div class="diff-inline-view">
          <span
            v-for="(seg, i) in segments"
            :key="i"
            :class="seg.cls"
          >{{ seg.text }}</span>
        </div>
      </template>
      <div v-else class="diff-drawer-empty">{{ t('git.diffView.noDiffDetails') }}</div>
    </div>
  </BottomSheet>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { Undo2, FileDiff } from 'lucide-vue-next'
import { diffOldContent, diffOldFilePath, clearDiffMarkers } from '@/composables/useMarkdownDiff.ts'
import type { CharDiff, DiffLine } from '@/composables/useMarkdownDiff.ts'
import { store } from '@/stores/app.ts'
import { useToast } from '@/composables/useToast.ts'
import { diffChars } from 'diff'
import { escapeHtml } from '@/utils/html.ts'

const { t } = useI18n()
const toast = useToast()

const props = defineProps({
  visible: { type: Boolean, default: false },
  markerType: { type: String, default: 'modified' },
  charDiff: { type: Object as () => CharDiff | null, default: null },
  diffLines: { type: Array as () => DiffLine[] | undefined, default: undefined },
})

const emit = defineEmits(['close'])

const busy = ref(false)

const title = computed(() => {
  const key = { modified: 'modified', deleted: 'deleted', added: 'added' }[props.markerType]
  return key ? t(`git.diffView.${key}`) : 'Diff'
})

const canUndo = computed(() => diffOldContent.value !== null)

async function handleUndo() {
  const filePath = diffOldFilePath.value
  const currentPath = store.state.currentFile?.path
  const oldContent = diffOldContent.value
  if (!filePath || filePath !== currentPath || oldContent === null) return

  busy.value = true
  try {
    // Undo writes the old text back; use the file's current charset so undoing
    // does not convert a GBK file to UTF-8 either.
    const encoding = store.state.currentFile?.encoding || ''
    const resp = await fetch('/api/file/write', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: filePath, content: oldContent, ...(encoding ? { encoding } : {}) }),
    })
    if (!resp.ok) throw new Error('write failed')
    await store.selectFile(filePath, false, false, false)
    clearDiffMarkers()
    emit('close')
    toast.show(t('git.diffView.undoSuccess'), { icon: 'success', type: 'success' })
  } catch {
    toast.show(t('git.diffView.undoFailed'), { icon: 'error', type: 'error' })
  } finally {
    busy.value = false
  }
}

// ─── Char-level highlighting for diff table rows ───

interface RenderedRow {
  type: string
  isEllipsis: boolean
  html: string
}

/**
 * Compute char-level diff for paired del/add lines.
 * Pairs adjacent del→add lines and runs diffChars on them,
 * generating HTML with <span class="diff-char-del/add"> for changed regions.
 */
const renderedRows = computed<RenderedRow[]>(() => {
  if (!props.diffLines || props.diffLines.length === 0) return []

  const lines = props.diffLines
  const result: RenderedRow[] = new Array(lines.length)
  // Track which add lines have been paired with a del line
  const pairedAdd = new Set<number>()

  // First pass: pair consecutive del→add lines and compute char-level highlights
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].type === 'del' && i + 1 < lines.length && lines[i + 1].type === 'add') {
      const delHtml = charDiffHtml(lines[i].content, lines[i + 1].content, 'del')
      const addHtml = charDiffHtml(lines[i].content, lines[i + 1].content, 'add')
      result[i] = { type: lines[i].type, isEllipsis: !!lines[i].isEllipsis, html: delHtml }
      result[i + 1] = { type: lines[i + 1].type, isEllipsis: !!lines[i + 1].isEllipsis, html: addHtml }
      pairedAdd.add(i + 1)
      i++ // skip the add line we just processed
    }
  }

  // Second pass: fill in unpaired lines (ctx, unpaired del, unpaired add, ellipsis)
  for (let i = 0; i < lines.length; i++) {
    if (result[i] !== undefined) continue
    result[i] = {
      type: lines[i].type,
      isEllipsis: !!lines[i].isEllipsis,
      html: escapeHtml(lines[i].content),
    }
  }

  return result
})

/**
 * Generate char-level diff HTML for one side (del or add) of a paired line.
 * Changed regions get <span class="diff-char-del"> or <span class="diff-char-add">.
 * Unchanged regions are plain escaped text.
 */
function charDiffHtml(oldText: string, newText: string, side: 'del' | 'add'): string {
  // No `timeout`: jsdiff aborts on wall-clock time and returns undefined, which
  // would render as "no changed characters" — a wrong answer that looks valid.
  const changes = diffChars(oldText, newText)
  if (!changes) {
    // Could not diff: mark the whole side as changed rather than showing it as
    // unchanged.
    return `<span class="${side === 'del' ? 'diff-char-del' : 'diff-char-add'}">${escapeHtml(side === 'del' ? oldText : newText)}</span>`
  }
  const cls = side === 'del' ? 'diff-char-del' : 'diff-char-add'
  let html = ''
  for (const change of changes) {
    const escaped = escapeHtml(change.value)
    if (side === 'del' ? change.removed : change.added) {
      html += `<span class="${cls}">${escaped}</span>`
    } else if (!change.removed && !change.added) {
      html += escaped
    }
    // On the del side, skip added changes; on the add side, skip removed changes
  }
  return html
}

// ─── Legacy inline char diff fallback ───

interface Segment {
  text: string
  cls: string
}

const segments = computed<Segment[]>(() => {
  if (!props.charDiff?.changes) return []
  const result: Segment[] = []
  for (const change of props.charDiff.changes) {
    if (change.added) {
      result.push({ text: change.value, cls: 'diff-seg-add' })
    } else if (change.removed) {
      result.push({ text: change.value, cls: 'diff-seg-del' })
    } else {
      result.push({ text: change.value, cls: 'diff-seg-common' })
    }
  }
  return result
})
</script>

<style scoped>
.diff-drawer-body {
  overflow: auto;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.diff-drawer-title {
  flex: 1;
  font-weight: var(--font-weight-semibold);
  font-size: var(--font-size-lg);
  color: var(--text-primary);
}

.diff-drawer-actions {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-shrink: 0;
}

.diff-action-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
  background: none;
  border: none;
  cursor: pointer;
  padding: 0;
  transition: color var(--duration-base);
}

@media (hover: hover) {
  .diff-action-btn:hover:not(:disabled) {
    color: var(--text-primary);
  }
}

.diff-action-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.diff-drawer-empty {
  padding: var(--space-6) var(--space-7);
  color: var(--text-muted);
  font-style: italic;
}

/* ─── Unified diff table ─── */

.diff-table {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
  /* Breathing room above the first and below the last diff line: without it the
     first line sits flush against the sheet header and the last against the
     screen edge. Vertical only — the cells already own horizontal padding. */
  margin: var(--space-6) 0;
}

.diff-content {
  padding: 0 var(--space-6);
  white-space: pre-wrap;
  word-break: break-all;
  overflow-wrap: break-word;
  min-width: 0;
}

/* Deleted lines.
   The row tint and its leading rail are declared once in css/diff-rows.css and
   shared with every other diff surface; only the text colour is local. The
   inline char-level spans below are brighter than the row tint so a changed
   run still reads as a distinct mark inside the row. */
.diff-line-del .diff-content {
  color: #dc2626;
}

/* Added lines */
.diff-line-add .diff-content {
  color: #16a34a;
}

/* Context lines.
   No border-left: changed rows carry their rail as a background gradient, so
   there is no box to align against and a transparent border here would inset
   context rows by 2px relative to them. */
.diff-line-ctx .diff-content {
  color: var(--text-secondary);
}

/* Ellipsis separator */
.diff-line-ellipsis .diff-content {
  color: var(--text-muted);
  text-align: center;
  padding: var(--space-1) var(--space-6);
  letter-spacing: calc(2 * var(--dp));
}

/* ─── Char-level highlighting within diff lines ───
   Deliberately deeper than the row tint (--diff-*-bg, 20%): a changed run has
   to read as a mark *inside* an already-tinted row, not as a second row colour.
   Derived from the theme's status colours rather than the row tokens so the two
   depths stay independent — retuning the row tint must not flatten these. */

.diff-char-del {
  background: color-mix(in srgb, var(--color-red) 42%, transparent);
  border-radius: var(--radius-xs);
}

.diff-char-add {
  background: color-mix(in srgb, var(--color-green) 42%, transparent);
  border-radius: var(--radius-xs);
}

/* ─── Inline char diff (legacy fallback) ─── */

.diff-inline-view {
  padding: var(--space-6) var(--space-7);
  white-space: pre-wrap;
  word-break: break-all;
}

.diff-seg-common {
  color: var(--text-primary);
}

.diff-seg-del {
  background: rgba(255, 80, 80, 0.2);
  color: var(--text-primary);
  text-decoration: line-through;
  text-decoration-color: rgba(255, 80, 80, 0.6);
  border-radius: var(--radius-xs);
}

.diff-seg-add {
  background: rgba(100, 200, 255, 0.2);
  color: var(--text-primary);
  border-radius: var(--radius-xs);
}
</style>

<style>
/* Dark theme adjustments.
   Only the text colours are per-surface: the row tints themselves are handled
   centrally by the --diff-*-bg dark override in css/variables.css. */
[data-theme-base="dark"] .diff-line-del .diff-content {
  color: #f87171;
}
[data-theme-base="dark"] .diff-line-add .diff-content {
  color: #4ade80;
}
[data-theme-base="dark"] .diff-char-del {
  background: color-mix(in srgb, var(--color-red) 48%, transparent);
}
[data-theme-base="dark"] .diff-char-add {
  background: color-mix(in srgb, var(--color-green) 48%, transparent);
}
[data-theme-base="dark"] .diff-seg-del {
  background: rgba(255, 80, 80, 0.25);
}
[data-theme-base="dark"] .diff-seg-add {
  background: rgba(100, 200, 255, 0.25);
}
</style>
