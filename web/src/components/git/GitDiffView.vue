<template>
  <div v-if="loading" class="git-diff-loading git-diff-loading--skeleton">
    <PanelSkeleton variant="text" :rows="12" :label="t('common.loading')" />
  </div>
  <div v-else-if="empty" class="git-diff-empty">{{ t('git.diffView.noChanges') }}</div>
  <!-- `data-quote-source` labels text selected inside the diff so the quote bar
       (useQuoteQuestion) can name the file. It is deliberately NOT
       `data-file-path`: that attribute marks a markdown body as an attachable
       file (mdBlockAttach/mdMermaidAttach), which would sprout "add to chat"
       buttons on every block. An empty value is passed through so
       getQuoteSource returns null and the quote falls back to a generic
       selection label rather than an empty one.

       `data-quote-commit` carries the commit the diff belongs to, so a quoted
       hunk can jump back to that commit (not just to the file, which is what
       the path alone would open). -->
  <div
    v-else
    :class="['git-diff-scroll', { 'no-wrap': noWrap }]"
    :data-quote-source="quoteLabel"
    :data-quote-commit="commitSha || ''"
    data-quote-language="diff"
    v-html="html"
    @click="onDiffClick"
  />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import { openFilePath } from '@/composables/useFilePathAnnotation.ts'
const { t } = useI18n()

const props = defineProps({
  loading: Boolean,
  empty: Boolean,
  html: { type: String, default: '' },
  noWrap: Boolean,
  filePath: { type: String, default: '' },
  /** Commit this diff shows. Lets a quoted hunk jump back to the commit. */
  commitSha: { type: String, default: '' },
})

/**
 * Source label for a quote taken from the diff.
 *
 * The commit is named in the label when known, because "which commit" is the
 * user's question in a history view — the file path alone does not answer it.
 * Falls back to the bare path so the label is never empty when a file is known.
 */
const quoteLabel = computed(() => {
  if (!props.commitSha) return props.filePath || ''
  const short = props.commitSha.slice(0, 7)
  return props.filePath ? `${short} ${props.filePath}` : short
})

function onDiffClick(event: MouseEvent) {
  const target = event.target as HTMLElement

  // New line number click → open file at that line (old line numbers not clickable)
  const linum = target.closest('.diff-linum-new')
  if (linum && props.filePath) {
    const line = linum.getAttribute('data-line')
    if (line) {
      event.preventDefault()
      event.stopPropagation()
      openFilePath(props.filePath, parseInt(line, 10), undefined, 'history')
      return
    }
  }

  // Header button clicks (wrap / linum toggle)
  const btn = target.closest('.diff-hunk-wrap-btn, .diff-hunk-linum-btn')
  if (!btn) return

  event.preventDefault()
  event.stopPropagation()

  const hunk = btn.closest('.diff-hunk')
  if (!hunk) return

  const action = btn.getAttribute('data-action')

  if (action === 'wrap') {
    hunk.classList.toggle('diff-hunk-wrap')
    btn.classList.toggle('is-wrapped')
    const isWrapped = hunk.classList.contains('diff-hunk-wrap')
    btn.setAttribute('title', isWrapped ? t('diffBlock.wrapOn') : t('diffBlock.wrapOff'))
  } else if (action === 'linum') {
    const showing = hunk.classList.contains('diff-hunk-no-linum')
    if (showing) {
      hunk.classList.remove('diff-hunk-no-linum')
      btn.classList.add('is-on')
    } else {
      hunk.classList.add('diff-hunk-no-linum')
      btn.classList.remove('is-on')
    }
    const isOn = btn.classList.contains('is-on')
    btn.setAttribute('title', isOn ? t('diffBlock.lineNumOn') : t('diffBlock.lineNumOff'))
  }
}
</script>

<style scoped>
.git-diff-loading {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
}

/* Diff lines fill the pane; a centred block would be a narrow column. */
.git-diff-loading--skeleton {
  align-items: stretch;
  justify-content: flex-start;
  min-width: 0;
  /* 对齐真实 diff：hunk 卡片离边 --space-2、表头文字再缩 --space-4。 */
  --panel-skeleton-inset: calc(12 * var(--dp));
}

.git-diff-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-lg);
}

.git-diff-scroll {
  padding: 0;
  margin-top: var(--space-4);
  -webkit-overflow-scrolling: touch;
}

/* Unified diff layout */
.git-diff-scroll :deep(.diff-unified-view) {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.git-diff-scroll :deep(.diff-hunk) {
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: 0;
  margin: 0 var(--space-2, 4px);
  overflow: hidden;
}

/* ─── Header bar (func name left, actions right) ─── */
.git-diff-scroll :deep(.diff-hunk-header) {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  font-family: var(--font-mono);
  background: var(--bg-tertiary, #f0f0f0);
  padding: calc(3 * var(--dp)) var(--space-4);
  user-select: none;
  min-height: calc(24 * var(--dp));
  border-bottom: 1px solid var(--border-color, #e5e5e5);
}

/* ─── Function name (left side) ─── */
.git-diff-scroll :deep(.diff-hunk-func) {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #555);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ─── Actions (right side) ─── */
.git-diff-scroll :deep(.diff-hunk-actions-row) {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
}

.git-diff-scroll :deep(.diff-hunk-wrap-btn) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  padding: 0;
  opacity: var(--opacity-muted);
  transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
  outline: none;
  box-shadow: none;
}

.git-diff-scroll :deep(.diff-hunk-linum-btn) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  padding: 0;
  opacity: var(--opacity-muted);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-bold);
  font-family: var(--font-mono);
  transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
  outline: none;
  box-shadow: none;
}

@media (hover: hover) {
  .git-diff-scroll :deep(.diff-hunk-wrap-btn:hover),
  .git-diff-scroll :deep(.diff-hunk-linum-btn:hover) {
    opacity: 1;
    color: var(--text-secondary, #555);
    background: var(--bg-secondary, #e9ecef);
  }
}

.git-diff-scroll :deep(.diff-hunk-wrap-btn:active),
.git-diff-scroll :deep(.diff-hunk-linum-btn:active) {
  background: var(--border-color, #dee2e6);
}

.git-diff-scroll :deep(.diff-hunk-wrap-btn.is-wrapped) {
  opacity: var(--opacity-hover);
  color: var(--accent-color, #4a90d9);
}

@media (hover: hover) {
  .git-diff-scroll :deep(.diff-hunk-wrap-btn.is-wrapped:hover) {
    opacity: 1;
  }
}

.git-diff-scroll :deep(.diff-hunk-linum-btn.is-on) {
  opacity: var(--opacity-hover);
  color: var(--accent-color, #4a90d9);
}

@media (hover: hover) {
  .git-diff-scroll :deep(.diff-hunk-linum-btn.is-on:hover) {
    opacity: 1;
  }
}

.git-diff-scroll :deep(.diff-hunk-body) {
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
}

.git-diff-scroll :deep(.diff-table) {
  width: max-content;
  min-width: 100%;
  border-collapse: collapse;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

/* ─── Word-wrap toggle: wrap mode ─── */
.git-diff-scroll :deep(.diff-hunk.diff-hunk-wrap .diff-hunk-body) {
  overflow-x: hidden;
}

.git-diff-scroll :deep(.diff-hunk.diff-hunk-wrap .diff-table) {
  width: 100%;
}

.git-diff-scroll :deep(.diff-hunk.diff-hunk-wrap .diff-content) {
  white-space: pre-wrap;
  word-break: break-all;
  overflow-wrap: break-word;
}

.git-diff-scroll :deep(.diff-linum) {
  width: 1%;
  min-width: calc(30 * var(--dp));
  padding: 0 var(--space-2);
  text-align: right;
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
  user-select: none;
  white-space: nowrap;
  background: var(--bg-tertiary, #f8f8f8);
  border-right: 1px solid var(--border-color, #e5e5e5);
}

/* ─── New line number: clickable when data-line is present ─── */
.git-diff-scroll :deep(.diff-linum-new[data-line]) {
  cursor: pointer;
}

@media (hover: hover) {
  .git-diff-scroll :deep(.diff-linum-new[data-line]:hover) {
    color: var(--accent-color, #4a90d9);
    text-decoration: underline;
  }
}

.git-diff-scroll :deep(.diff-content) {
  padding: 0 var(--space-3);
  white-space: pre;
  min-width: 0;
}

/* ─── Line number toggle: show ─── */
.git-diff-scroll :deep(.diff-hunk.diff-hunk-no-linum .diff-linum) {
  display: none;
}

/* Line type colors.
   The tint and the leading rail come from the shared diff-row stylesheet
   (css/diff-rows.css) — see it for why a rail is required alongside the
   colour. Only the gutter's own colouring is per-surface. */
.git-diff-scroll :deep(.diff-line-del .diff-linum) {
  color: var(--diff-del-accent);
  opacity: var(--opacity-muted);
}

.git-diff-scroll :deep(.diff-line-add .diff-linum) {
  color: var(--diff-add-accent);
  opacity: var(--opacity-muted);
}

.git-diff-scroll :deep(.diff-line-ctx .diff-content) {
  color: var(--text-primary, #212529);
}

/* Fallback raw diff */
.git-diff-scroll :deep(.diff-raw) {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  white-space: pre-wrap;
  word-break: break-all;
  color: var(--text-primary, #212529);
  margin: 0;
}
</style>
