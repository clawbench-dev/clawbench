<template>
  <div class="cdp-content">
    <!-- Loading: same box either way, so the card does not jump when the
         commit lands and the flip-above decision has to be redone. The spinner
         and the wording are the honest part — a couple of grey bars alone read
         as a broken card, not as work in progress. -->
    <template v-if="status === 'loading'">
      <div class="cdp-loading-row" role="status" aria-live="polite">
        <span class="cdp-spinner" aria-hidden="true" />
        <span class="cdp-loading-text">{{ t('git.commitDetail.loading') }}</span>
      </div>
      <div class="cdp-sk-row">
        <span class="cdp-sk" style="width: 104px; height: 15px" />
        <span class="cdp-sk" style="width: 46px; height: 13px" />
      </div>
      <span class="cdp-sk cdp-sk-line" style="width: 86%" />
      <span class="cdp-sk cdp-sk-line" style="width: 62%" />
      <span class="cdp-sk cdp-sk-line" style="width: 74%; margin-top: 14px" />
    </template>

    <p v-else-if="status === 'error'" class="cdp-error">
      {{ t('git.commitDetail.loadFailed') }}
    </p>

    <template v-else-if="detail">
      <div class="cdp-sha-row">
        <span class="cdp-sha">{{ sha }}</span>
        <button
          class="cdp-icon-btn"
          :class="{ 'is-done': copied }"
          type="button"
          :title="copied ? t('git.commitDetail.copied') : t('git.commitDetail.copySha')"
          :aria-label="copied ? t('git.commitDetail.copied') : t('git.commitDetail.copySha')"
          @click.stop="copyFullSha"
        >
          <Check v-if="copied" :size="12" />
          <Copy v-else :size="12" />
        </button>
        <span
          v-for="ref in detail.refs"
          :key="ref"
          class="cdp-ref"
          :class="{ 'is-head': ref === 'HEAD' }"
        >{{ ref }}</span>
        <span v-if="detail.isMerge" class="cdp-ref is-merge">{{ t('git.commitDetail.merge') }}</span>
      </div>

      <p class="cdp-subject">{{ detail.subject }}</p>
      <!-- Rendered as Markdown: a commit body is written in it (lists, bold,
           fenced snippets, links), and this is the place the user opens to read
           the author's reasoning. See utils/commitMessage.ts for the pipeline. -->
      <div v-if="bodyHtml" class="cdp-message markdown-body" v-html="bodyHtml" />

      <div class="cdp-meta">
        <span class="cdp-avatar">{{ detail.author.slice(0, 1) }}</span>
        <span class="cdp-author">{{ detail.author }}</span>
        <span class="cdp-dot">·</span>
        <span :title="absoluteDate">{{ relativeDate }}</span>
        <template v-if="detail.parents.length">
          <span class="cdp-dot">·</span>
          <span>{{ detail.isMerge ? t('git.commitDetail.mergeParents') : t('git.commitDetail.parent') }}</span>
          <span class="cdp-mono">{{ detail.parents.map(shortSha).join(', ') }}</span>
        </template>
      </div>

      <div class="cdp-sep" />

      <div class="cdp-files-head">
        <b>{{ t('git.commitDetail.fileCount', { n: detail.totalFiles }) }}</b>
        <span v-if="detail.added" class="cdp-add">+{{ detail.added }}</span>
        <span v-if="detail.deleted" class="cdp-del">-{{ detail.deleted }}</span>
      </div>

      <p v-if="!detail.files.length" class="cdp-empty">{{ t('git.commitDetail.noFiles') }}</p>
      <ul v-else class="cdp-files">
        <!-- Two lines per file, like the history view's file list: name on top,
             directory below. A single path-first line ellipsised at the END,
             which is exactly where the file name lives — so the name was the
             first thing squeezed out (`web/src/components/git/CommitDeta…`). -->
        <li v-for="file in visibleFiles" :key="file.path">
          <!-- A row is a button: clicking it opens this file's diff in the
               history view (same destination as the card's footer action, one
               file deep). Rows were plain text before, so the only way to see
               what a file actually changed was to go through the footer and
               then find it again in the list. -->
          <button
            type="button"
            class="cdp-file"
            :title="t('git.commitDetail.openFileDiff', { path: file.path })"
            :aria-label="t('git.commitDetail.openFileDiff', { path: file.path })"
            @click="emit('open-diff', file.path)"
          >
            <span class="cdp-type" :class="`is-${file.type.charAt(0).toLowerCase()}`">{{ file.type.charAt(0) }}</span>
            <span class="cdp-file-info">
              <span class="cdp-file-name">{{ fileSplit(file.path).name }}</span>
              <span v-if="fileSplit(file.path).dir" class="cdp-file-dir">{{ fileSplit(file.path).dir }}</span>
            </span>
            <span v-if="!file.binary" class="cdp-file-num">
              <span v-if="file.added" class="cdp-add">+{{ file.added }}</span>
              <span v-if="file.deleted" class="cdp-del">-{{ file.deleted }}</span>
            </span>
          </button>
        </li>
      </ul>
      <p v-if="hiddenFileCount > 0" class="cdp-more">
        {{ t('git.commitDetail.moreFiles', { n: hiddenFileCount }) }}
      </p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy } from 'lucide-vue-next'
import { copyText } from '@/utils/clipboard'
import { formatRelativeTime } from '@/utils/format'
import { renderCommitMessageHtml } from '@/utils/commitMessage.ts'
import type { CommitDetail, CommitDetailStatus } from '@/composables/useCommitDetailPopover.ts'

/**
 * The commit's content — SHA, subject, message body, author/time, parents and
 * the changed files.
 *
 * Shared verbatim by both shapes the overlay takes (floating card on a wide
 * screen, bottom drawer on touch / narrow). It is a component rather than a
 * duplicated template because the two shells only differ in their chrome:
 * the drawer gets BottomSheet's header, drag handle and overlay, the card gets
 * a caret and a close button. Everything the user actually reads is here.
 */
const props = defineProps<{
  /** The SHA as written in the message (what the user clicked). */
  sha: string
  status: CommitDetailStatus
  detail: CommitDetail | null
}>()

const emit = defineEmits<{
  /** A file row was clicked: open this path's diff for the commit. */
  (e: 'open-diff', path: string): void
}>()

const { t, locale } = useI18n()

/** Rows listed before the rest are summarised as "还有 N 个". */
const MAX_FILE_ROWS = 8

const copied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | null = null

const visibleFiles = computed(() => props.detail?.files.slice(0, MAX_FILE_ROWS) ?? [])
const hiddenFileCount = computed(() =>
  Math.max(0, (props.detail?.totalFiles ?? 0) - visibleFiles.value.length)
)

/** The message body, rendered once per distinct text (see commitMessage.ts). */
const bodyHtml = computed(() => renderCommitMessageHtml(props.detail?.body ?? ''))

const relativeDate = computed(() => formatRelativeTime(props.detail?.date ?? ''))
const absoluteDate = computed(() => {
  const raw = props.detail?.date
  if (!raw) return ''
  const d = new Date(raw)
  if (!Number.isFinite(d.getTime())) return raw
  return d.toLocaleString(locale.value === 'zh' ? 'zh-CN' : 'en-US')
})

const shortSha = (sha: string) => sha.slice(0, 7)

/**
 * Split a path into its file name and parent directory.
 *
 * Same split the history view's file rows use (see GitHistoryContent), so a
 * commit's files read the same way in the card and in the drill-down list.
 */
function fileSplit(path: string): { name: string; dir: string } {
  const idx = path.lastIndexOf('/')
  return idx >= 0
    ? { name: path.slice(idx + 1), dir: path.slice(0, idx) }
    : { name: path, dir: '' }
}

/** Copies the FULL sha — the abbreviated one on screen is not addressable. */
function copyFullSha(): void {
  const sha = props.detail?.sha
  if (!sha) return
  copyText(sha, () => {
    copied.value = true
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      copied.value = false
      copyTimer = null
    }, 1500)
  })
}

onBeforeUnmount(() => {
  if (copyTimer) clearTimeout(copyTimer)
})
</script>

<style scoped>
.cdp-sha-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.cdp-sha {
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
  font-weight: 600;
  letter-spacing: 0.01em;
}

.cdp-icon-btn {
  flex: 0 0 auto;
  display: grid;
  place-items: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-xs);
  background: none;
  color: var(--text-muted);
  cursor: pointer;
  transition: color var(--duration-base), background var(--duration-base);
}

.cdp-icon-btn:hover {
  color: var(--text-primary);
  background: var(--bg-tertiary);
}

.cdp-icon-btn.is-done {
  color: var(--color-green);
}

.cdp-ref {
  padding: 0 var(--space-2);
  border-radius: var(--radius-full, 999px);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  white-space: nowrap;
  /* Tinted toward the surrounding text rather than painted the accent itself —
     the same recipe the hash chip uses, so it stays legible on every theme. */
  color: color-mix(in srgb, var(--accent-color) 55%, currentColor);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}

.cdp-ref.is-head {
  color: var(--color-green);
  background: color-mix(in srgb, var(--color-green) 16%, transparent);
}

.cdp-ref.is-merge {
  color: var(--color-orange);
  background: color-mix(in srgb, var(--color-orange) 16%, transparent);
}

.cdp-subject {
  margin: var(--space-3) 0 0;
  font-size: var(--font-size-md);
  font-weight: 600;
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.cdp-message {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  overflow-wrap: anywhere;
  /* Deliberately NOT capped or faded. A commit message's paragraphs are the
     part the user opened the card to read, and the shell around this content
     scrolls (the card body, the drawer body) — clipping it here just hid the
     rest with no way to reach it.

     The markdown-body defaults are for a page-sized document (centred, 900dp
     wide, padded); inside the card the surrounding chrome already provides all
     of that. */
  max-width: none;
  margin-inline: 0;
  padding: 0;
  background: transparent;
}

/* Inside a 420dp card, a heading at page scale would out-shout the subject line
   above it. Keep markdown's structure, drop its display sizes. */
.cdp-message :deep(h1),
.cdp-message :deep(h2),
.cdp-message :deep(h3),
.cdp-message :deep(h4),
.cdp-message :deep(h5),
.cdp-message :deep(h6) {
  margin: var(--space-3) 0 var(--space-2);
  font-size: var(--font-size-md);
  font-weight: 600;
  line-height: 1.4;
}

.cdp-message :deep(p) {
  margin: 0 0 var(--space-3);
}

.cdp-message :deep(ul),
.cdp-message :deep(ol) {
  margin: 0 0 var(--space-3);
  padding-left: var(--space-7);
}

.cdp-message :deep(pre) {
  margin: var(--space-2) 0 var(--space-3);
  padding: var(--space-3) var(--space-4);
  font-size: var(--font-size-xs);
}

/* Last block's bottom margin would double with the meta row's spacing below. */
.cdp-message :deep(> :last-child) {
  margin-bottom: 0;
}

.cdp-meta {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
  margin-top: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.cdp-avatar {
  flex: 0 0 auto;
  display: grid;
  place-items: center;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: 50%;
  background: var(--bg-tertiary);
  font-size: var(--font-size-xs);
  font-weight: 600;
  color: var(--text-secondary);
}

.cdp-author {
  color: var(--text-primary);
}

.cdp-dot {
  color: var(--text-hint);
}

.cdp-mono {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.cdp-sep {
  height: 1px;
  margin: var(--space-3) calc(-1 * var(--space-4)) 0;
  background: var(--border-color);
}

.cdp-files-head {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  margin: var(--space-3) 0 var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.cdp-files-head b {
  color: var(--text-primary);
  font-weight: 600;
}

.cdp-files {
  list-style: none;
  margin: 0;
  padding: 0;
}

/* A row is a <button> in the markup, so every browser default has to be undone
   before it can look like a list row. Full width and a left-aligned label are
   the two that matter — a button centres its content and shrinks to fit. */
.cdp-file {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: 3px var(--space-2);
  margin: 0 calc(-1 * var(--space-2));
  border: none;
  border-radius: var(--radius-xs);
  background: none;
  font: inherit;
  font-size: var(--font-size-sm);
  color: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--duration-fast) ease;
}

@media (hover: hover) {
  .cdp-file:hover {
    background: var(--bg-tertiary);
  }
}

.cdp-file:active {
  background: var(--bg-tertiary);
}

.cdp-file:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: -2px;
}

.cdp-type {
  flex: 0 0 auto;
  width: calc(15 * var(--dp));
  text-align: center;
  border-radius: var(--radius-xs);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  font-weight: 700;
}

.cdp-type.is-m {
  color: var(--color-orange);
  background: color-mix(in srgb, var(--color-orange) 16%, transparent);
}

.cdp-type.is-a {
  color: var(--color-green);
  background: color-mix(in srgb, var(--color-green) 16%, transparent);
}

.cdp-type.is-d {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 16%, transparent);
}

/* Name over directory. The name is the identifying part, so it gets the first
   line and the brighter colour; the directory is context and may ellipsise. */
.cdp-file-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.cdp-file-name {
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cdp-file-dir {
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── Loading ──────────────────────────────────────────────────────────── */
.cdp-loading-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-bottom: var(--space-3);
}

.cdp-spinner {
  flex: 0 0 auto;
  width: calc(13 * var(--dp));
  height: calc(13 * var(--dp));
  border: 2px solid color-mix(in srgb, var(--accent-color) 25%, transparent);
  border-top-color: var(--accent-color);
  border-radius: 50%;
  animation: cdp-spin 0.7s linear infinite;
}

.cdp-loading-text {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

@keyframes cdp-spin {
  to { transform: rotate(360deg); }
}

@media (prefers-reduced-motion: reduce) {
  .cdp-spinner { animation: none; border-left-color: var(--accent-color); }
}

.cdp-file-num {
  flex: 0 0 auto;
  display: flex;
  gap: var(--space-1);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
}

.cdp-add {
  color: var(--color-green);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
}

.cdp-del {
  color: var(--color-red);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
}

.cdp-more,
.cdp-empty,
.cdp-error {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.cdp-error {
  color: var(--text-secondary);
}

/* ── Loading skeleton ─────────────────────────────────────────────────── */
.cdp-sk-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.cdp-sk {
  display: block;
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary);
  animation: cdp-pulse 1.1s ease-in-out infinite;
}

.cdp-sk-line {
  height: 12px;
  margin-top: var(--space-2);
}

@keyframes cdp-pulse {
  0%, 100% { opacity: 0.55; }
  50% { opacity: 1; }
}
</style>
