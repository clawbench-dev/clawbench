<template>
  <div v-if="(commit || isWorkingTree) && (showCommitInfo || filePath)" class="diff-meta-panel" :class="{ 'is-actions-disabled': disableFileActions }">
    <template v-if="filePath">
      <div class="diff-meta-row">
        <span class="diff-meta-label">{{ t('git.commitMeta.file') }}</span>
        <span
          class="diff-meta-value diff-meta-file-name diff-meta-annotation"
          :title="fileActionTitle('git.commitMeta.openFile')"
          @click="openFile"
        >{{ fileName }}</span>
        <button
          class="diff-meta-open-btn"
          type="button"
          :title="fileActionTitle('git.commitMeta.openFile')"
          :aria-label="fileActionTitle('git.commitMeta.openFile')"
          :disabled="disableFileActions"
          @click.stop="openFile"
          v-html="FILE_OPEN_ICON_SVG"
        ></button>
      </div>
      <div class="diff-meta-row">
        <span class="diff-meta-label">{{ t('git.commitMeta.path') }}</span>
        <span
          class="diff-meta-value diff-meta-file-path diff-meta-annotation"
          :title="fileActionTitle('git.commitMeta.revealInManager')"
          @click="revealFile"
        >{{ filePath }}</span>
        <button
          class="diff-meta-open-btn"
          type="button"
          :title="fileActionTitle('git.commitMeta.revealInManager')"
          :aria-label="fileActionTitle('git.commitMeta.revealInManager')"
          :disabled="disableFileActions"
          @click.stop="revealFile"
          v-html="FILE_OPEN_ICON_SVG"
        ></button>
      </div>
    </template>
    <template v-if="showCommitInfo && isWorkingTree">
      <div class="diff-meta-row diff-meta-row-msg">
        <span class="diff-meta-label">{{ t('git.commitMeta.description') }}</span>
        <span class="diff-meta-value">{{ t('git.commitMeta.workingTreeChanges') }}</span>
      </div>
    </template>
    <!-- Commit identity (SHA / author / time / subject / body / line counts)
         belongs to the CHANGE LIST only — that page already shows it once, and
         repeating the whole block above every diff buried the changes. The
         diff header (showCommitInfo=false) carries just the file rows above;
         with no file selected yet it renders nothing at all. -->
    <template v-else-if="showCommitInfo && commit">
      <div class="diff-meta-row">
        <span class="diff-meta-label">SHA</span>
        <span class="diff-meta-value diff-meta-sha" :class="{ 'sha-copied': shaCopied }" @click="copySHA" :title="t('git.commitMeta.clickToCopy')">{{ commit.sha.substring(0, 8) }}<span v-if="shaCopied" class="sha-copied-text">{{ t('git.commitMeta.copied') }}</span></span>
      </div>
      <div class="diff-meta-row">
        <span class="diff-meta-label">{{ t('git.commitMeta.author') }}</span>
        <span class="diff-meta-value">{{ commit.author }}</span>
      </div>
      <div class="diff-meta-row">
        <span class="diff-meta-label">{{ t('git.commitMeta.time') }}</span>
        <span class="diff-meta-value">{{ formatDate(commit.date) }}</span>
      </div>
      <div class="diff-meta-row diff-meta-row-msg">
        <span class="diff-meta-label">{{ t('git.commitMeta.description') }}</span>
        <span class="diff-meta-value">{{ commit.msg }}</span>
      </div>
      <!-- Body and line counts come from the same commit-detail endpoint the
           chat hash card uses (shared cache), so the panel states what the
           commit actually did instead of only its subject line. -->
      <div v-if="bodyHtml" class="diff-meta-row">
        <span class="diff-meta-label">{{ t('git.commitMeta.body') }}</span>
        <!-- Markdown, same renderer and same options as the chat hash card's
             body (utils/commitMessage.ts) — the two surfaces must agree on what
             a commit body looks like. -->
        <div class="diff-meta-value diff-meta-body markdown-body" v-html="bodyHtml" />
      </div>
      <div v-if="detail && detail.totalFiles > 0" class="diff-meta-row">
        <span class="diff-meta-label">{{ t('git.commitMeta.changes') }}</span>
        <span class="diff-meta-value">
          {{ t('git.commitMeta.fileCount', { n: detail.totalFiles }) }}
          <span v-if="detail.added" class="diff-meta-add">+{{ detail.added }}</span>
          <span v-if="detail.deleted" class="diff-meta-del">-{{ detail.deleted }}</span>
        </span>
      </div>
    </template>
  </div>
</template>

<script setup>
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { copyText } from '@/utils/clipboard.ts'
import { baseName } from '@/utils/path.ts'
import { FILE_OPEN_ICON_SVG } from '@/composables/useFilePathAnnotation.ts'
import { fetchCommitDetail } from '@/composables/useCommitDetailPopover.ts'
import { renderCommitMessageHtml } from '@/utils/commitMessage.ts'
const { t, locale } = useI18n()

const props = defineProps({
  commit: Object,
  isWorkingTree: Boolean,
  filePath: String,
  /**
   * Render the commit identity block (SHA / author / time / subject / body /
   * line counts). The change list keeps it; the per-file diff header turns it
   * off so the same block does not appear on both sides of the split view.
   */
  showCommitInfo: { type: Boolean, default: true },
  /**
   * True while the panel describes a commit from a branch other than the
   * checked-out one. The workspace does not hold that branch's files, so
   * "open" / "reveal" would either open a different version or fail outright.
   */
  disableFileActions: Boolean,
})

// Both row actions are delegated to the host. The panel renders inside the
// wide-screen history tab AND inside the mobile file-history bottom sheet, and
// only the host knows which surface the jump originates from (history tab vs.
// the file viewer's own stack) and how to record it as a return target.
// Navigating from inside the panel would strand the destination with no origin,
// so Back would walk up the directory tree instead of returning here. This
// mirrors the breadcrumb's open-file emit, which both hosts already handle.
const emit = defineEmits(['open-file', 'reveal-file'])

const shaCopied = ref(false)

/**
 * Commit body and line counts for the selected commit.
 *
 * Loaded here rather than passed down: four hosts render this panel (history
 * tab, mobile sheet, and each one's file view) and all of them already have the
 * list's `commit` object, which carries only the subject line. The endpoint's
 * response is cached per SHA and shared with the chat hash card, so opening the
 * same commit in both places costs one request.
 */
const detail = ref(null)

/** The message body, rendered once per distinct text (see commitMessage.ts). */
const bodyHtml = computed(() => renderCommitMessageHtml(detail.value?.body ?? ''))

watch(
  () => [props.isWorkingTree, props.commit?.sha],
  async ([isWorkingTree, sha]) => {
    detail.value = null
    if (isWorkingTree || !sha) return
    const loaded = await fetchCommitDetail(sha)
    // The selection may have moved while the request was in flight.
    if (props.commit?.sha === sha) detail.value = loaded
  },
  { immediate: true }
)

// Show file name only when the path is available — the meta row renders
// whatever per-file info exists and hides the rest.
const fileName = computed(() => {
  return props.filePath ? baseName(props.filePath) : ''
})

function copySHA() {
  if (!props.commit?.sha) return
  copyText(props.commit.sha, () => {
    shaCopied.value = true
    setTimeout(() => { shaCopied.value = false }, 1500)
  })
}

/** Tooltip for a file action, replacing it with the reason when disabled. */
function fileActionTitle(key) {
  return props.disableFileActions ? t('git.branchView.fileActionsDisabled') : t(key)
}

function openFile() {
  if (props.disableFileActions) return
  emit('open-file', props.filePath)
}

function revealFile() {
  if (props.disableFileActions) return
  emit('reveal-file', props.filePath)
}

function formatDate(dateStr) {
  if (!dateStr) return ''
  try {
    const d = new Date(dateStr)
    return d.toLocaleString(locale.value === 'zh' ? 'zh-CN' : 'en-US', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  } catch {
    return dateStr
  }
}
</script>

<style scoped>
.diff-meta-panel {
  padding: var(--space-6) calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color, #dee2e6);
  background: var(--bg-secondary, #f8f9fa);
  display: flex;
  flex-direction: column;
  gap: calc(5 * var(--dp));
  flex-shrink: 0;
}

.diff-meta-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-5);
  font-size: var(--font-size-md);
}

.diff-meta-label {
  color: var(--text-muted, #999);
  flex-shrink: 0;
  width: calc(36 * var(--dp));
  padding-top: 1px;
}

.diff-meta-value {
  color: var(--text-primary, #212529);
  word-break: break-all;
}

.diff-meta-sha {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--accent-color, #4a90d9);
  cursor: pointer;
  border-radius: var(--radius-xs);
  padding: 1px var(--space-2);
  transition: background var(--duration-base);
}

@media (hover: hover) {
  .diff-meta-sha:hover {
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.sha-copied-text {
  color: var(--color-green, #16a34a);
  font-size: var(--font-size-xs);
  font-weight: 400;
}

.diff-meta-row-msg .diff-meta-value {
  font-weight: var(--font-weight-medium);
}

/* Rendered Markdown, a step quieter than the subject above it.
   `word-break: break-all` comes from .diff-meta-value (fine for a bare path,
   wrong for prose — it breaks mid-word); `overflow-wrap: anywhere` still keeps a
   stray long URL inside the panel without mangling every line. */
.diff-meta-body {
  flex: 1;
  min-width: 0;
  word-break: normal;
  overflow-wrap: anywhere;
  font-weight: 400;
  color: var(--text-secondary, #495057);
  font-size: var(--font-size-sm);
  /* The markdown-body defaults are sized for a page, not for a meta row. */
  max-width: none;
  margin: 0;
  padding: 0;
  background: transparent;
}

.diff-meta-body :deep(> :last-child) {
  margin-bottom: 0;
}

.diff-meta-body :deep(pre) {
  margin: var(--space-2) 0;
  padding: var(--space-2) var(--space-4);
  font-size: var(--font-size-xs);
}

.diff-meta-add,
.diff-meta-del {
  margin-left: var(--space-2);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}

.diff-meta-add {
  color: var(--color-green, #16a34a);
}

.diff-meta-del {
  color: var(--color-red, #dc2626);
}

.diff-meta-file-name {
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── Clickable file annotations ──
   The file name opens the file, the path reveals it in the file manager.
   The label is the primary affordance; the trailing button repeats the same
   action for users who expect an explicit control (matching the chat-side
   .chat-file-open-btn convention). */
.diff-meta-annotation {
  cursor: pointer;
  border-radius: var(--radius-xs);
  padding: 1px var(--space-2);
  margin-left: calc(var(--space-2) * -1);
  transition: background var(--duration-base), color var(--duration-base);
  min-width: 0;
}

/* A commit from another branch: the workspace does not hold these files, so
   the two file actions are inert. Muting them (rather than hiding them) keeps
   the row's shape stable while the reason lives in the tooltip. */
.is-actions-disabled .diff-meta-annotation {
  cursor: default;
  color: var(--text-muted, #999);
}

@media (hover: hover) {
  .is-actions-disabled .diff-meta-annotation:hover {
    background: transparent;
    color: var(--text-muted, #999);
  }
}

.is-actions-disabled .diff-meta-open-btn {
  cursor: default;
  opacity: var(--opacity-disabled, 0.45);
}

@media (hover: hover) {
  .diff-meta-annotation:hover {
    background: color-mix(in srgb, var(--text-muted, #999) 15%, transparent);
    color: var(--text-primary, #333);
  }
}

.diff-meta-open-btn {
  background: none;
  border: none;
  padding: var(--space-1);
  cursor: pointer;
  color: var(--text-muted, #999);
  border-radius: var(--radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: color var(--duration-base), background var(--duration-base);
  font-size: var(--font-size-sm);
  line-height: 1;
  vertical-align: baseline;
  flex-shrink: 0;
  align-self: center;
}

.diff-meta-open-btn svg {
  display: block;
}

/* Keyboard users reach these buttons via Tab; without a focus ring the
   focused control is invisible (matches the repo's .code-preview-btn). */
.diff-meta-open-btn:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: -1px;
}

@media (hover: hover) {
  .diff-meta-open-btn:hover {
    color: var(--accent-color, #4a90d9);
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.diff-meta-file-path {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #555);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

</style>
