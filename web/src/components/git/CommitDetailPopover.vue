<template>
  <Teleport to="body">
    <Transition name="commit-detail-pop">
      <div
        v-if="state.visible"
        ref="cardRef"
        class="commit-detail-pop"
        :class="{ 'is-above': pos.above }"
        :style="cardStyle"
        role="dialog"
        :aria-label="t('git.commitDetail.title')"
        @pointerdown.stop
      >
        <span class="cdp-caret" :style="{ left: `${pos.caretX}px` }" aria-hidden="true" />

        <div class="cdp-head">
          <span class="cdp-head-title">{{ t('git.commitDetail.title') }}</span>
          <button
            class="cdp-icon-btn"
            :class="{ 'is-done': copied }"
            type="button"
            :title="copied ? t('git.commitDetail.copied') : t('git.commitDetail.copySha')"
            :aria-label="copied ? t('git.commitDetail.copied') : t('git.commitDetail.copySha')"
            @click="copyFullSha"
          >
            <Check v-if="copied" :size="12" />
            <Copy v-else :size="12" />
          </button>
          <button
            class="cdp-icon-btn"
            type="button"
            :title="t('git.commitDetail.close')"
            :aria-label="t('git.commitDetail.close')"
            @click="close"
          >
            <X :size="12" />
          </button>
        </div>

        <div class="cdp-body">
          <!-- Loading: same box either way, so the card does not jump when the
               commit lands and the flip-above decision has to be redone. -->
          <template v-if="state.status === 'loading'">
            <div class="cdp-sk-row">
              <span class="cdp-sk" style="width: 104px; height: 15px" />
              <span class="cdp-sk" style="width: 46px; height: 13px" />
            </div>
            <span class="cdp-sk cdp-sk-line" style="width: 86%" />
            <span class="cdp-sk cdp-sk-line" style="width: 62%" />
            <span class="cdp-sk cdp-sk-line" style="width: 74%; margin-top: 14px" />
          </template>

          <p v-else-if="state.status === 'error'" class="cdp-error">
            {{ t('git.commitDetail.loadFailed') }}
          </p>

          <template v-else-if="detail">
            <div class="cdp-sha-row">
              <span class="cdp-sha">{{ state.sha }}</span>
              <span
                v-for="ref in detail.refs"
                :key="ref"
                class="cdp-ref"
                :class="{ 'is-head': ref === 'HEAD' }"
              >{{ ref }}</span>
              <span v-if="detail.isMerge" class="cdp-ref is-merge">{{ t('git.commitDetail.merge') }}</span>
            </div>

            <p class="cdp-subject">{{ detail.subject }}</p>
            <p v-if="detail.body" class="cdp-message">{{ detail.body }}</p>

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
              <li v-for="file in visibleFiles" :key="file.path" class="cdp-file">
                <span class="cdp-type" :class="`is-${file.type.charAt(0).toLowerCase()}`">{{ file.type.charAt(0) }}</span>
                <span class="cdp-file-path" :title="file.path">{{ file.path }}</span>
                <span v-if="!file.binary" class="cdp-file-num">
                  <span v-if="file.added" class="cdp-add">+{{ file.added }}</span>
                  <span v-if="file.deleted" class="cdp-del">-{{ file.deleted }}</span>
                </span>
              </li>
            </ul>
            <p v-if="hiddenFileCount > 0" class="cdp-more">
              {{ t('git.commitDetail.moreFiles', { n: hiddenFileCount }) }}
            </p>
          </template>
        </div>

        <div v-if="state.status === 'ready'" class="cdp-foot">
          <button class="cdp-btn primary" type="button" @click="openInHistory">
            {{ t('git.commitDetail.viewChanges') }}
          </button>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy, X } from 'lucide-vue-next'
import { copyText } from '@/utils/clipboard'
import { formatRelativeTime } from '@/utils/format'
import { getZoomedViewport } from '@/utils/viewportCoords'
import { closeCommitDetailPopover, useCommitDetailPopover } from '@/composables/useCommitDetailPopover'

const { t, locale } = useI18n()
const { state } = useCommitDetailPopover()

/** Rows the card lists before it summarises the rest as "还有 N 个". */
const MAX_FILE_ROWS = 8

/** Gap between the chip and the card, and the smallest margin to a viewport edge. */
const ANCHOR_GAP = 8
const EDGE_MARGIN = 12

const cardRef = ref<HTMLElement | null>(null)
const copied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | null = null

const detail = computed(() => state.detail)
const visibleFiles = computed(() => detail.value?.files.slice(0, MAX_FILE_ROWS) ?? [])
const hiddenFileCount = computed(() => Math.max(0, (detail.value?.totalFiles ?? 0) - visibleFiles.value.length))

const relativeDate = computed(() => formatRelativeTime(detail.value?.date ?? ''))
const absoluteDate = computed(() => {
  const raw = detail.value?.date
  if (!raw) return ''
  const d = new Date(raw)
  if (!Number.isFinite(d.getTime())) return raw
  return d.toLocaleString(locale.value === 'zh' ? 'zh-CN' : 'en-US')
})

const shortSha = (sha: string) => sha.slice(0, 7)

// ── Placement ──────────────────────────────────────────────────────────────
// Anchored under the chip, flipped above when there is no room below, and
// clamped horizontally into the viewport. Re-run whenever the content grows
// (skeleton → loaded) because the card's height decides whether it fits.
const pos = reactive({ left: 0, top: 0, above: false, caretX: 20 })

const cardStyle = computed(() => ({
  left: `${pos.left}px`,
  top: `${pos.top}px`,
}))

function reposition(): void {
  const card = cardRef.value
  const anchor = state.anchorEl
  if (!card || !anchor) return
  // The message re-rendered (streaming, tab switch) and took the chip with it.
  if (!anchor.isConnected) {
    closeCommitDetailPopover()
    return
  }

  const rect = anchor.getBoundingClientRect()
  const vp = getZoomedViewport()
  const width = card.offsetWidth || 380
  const height = card.offsetHeight || 220

  const maxLeft = Math.max(EDGE_MARGIN, vp.width - width - EDGE_MARGIN)
  const left = Math.min(Math.max(rect.left + rect.width / 2 - width / 2, EDGE_MARGIN), maxLeft)

  let top = rect.bottom + ANCHOR_GAP
  let above = false
  if (top + height > vp.height - EDGE_MARGIN) {
    const flipped = rect.top - height - ANCHOR_GAP
    if (flipped >= EDGE_MARGIN) {
      top = flipped
      above = true
    } else {
      // No room on either side (a tall card in a short viewport): sit inside.
      top = Math.max(EDGE_MARGIN, vp.height - height - EDGE_MARGIN)
    }
  }

  pos.left = Math.round(left)
  pos.top = Math.round(top)
  pos.above = above
  // The caret keeps pointing at the chip, but never past the card's corners.
  pos.caretX = Math.round(Math.min(Math.max(rect.left + rect.width / 2 - left, 14), width - 14))
}

function scheduleReposition(): void {
  void nextTick(reposition)
}

watch(() => [state.visible, state.status, detail.value?.sha], scheduleReposition, { flush: 'post' })

// ── Dismissal ──────────────────────────────────────────────────────────────
function close(): void {
  closeCommitDetailPopover()
}

function onDocumentPointerDown(e: PointerEvent): void {
  if (!state.visible) return
  const target = e.target as Node | null
  if (target && cardRef.value?.contains(target)) return
  // A click on another chip is that chip's own toggle — let the click handler
  // decide, otherwise the card would close and immediately reopen.
  if (target instanceof Element && target.closest('.chat-commit-hash, .chat-commit-open-btn')) return
  close()
}

function onDocumentKeyDown(e: KeyboardEvent): void {
  if (e.key === 'Escape' && state.visible) close()
}

function onViewportChange(): void {
  if (state.visible) reposition()
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointerDown)
  document.addEventListener('keydown', onDocumentKeyDown)
  // Capture phase: message panes and drawers are their own scroll containers,
  // so a bubbling listener would miss them and the card would drift away from
  // its chip.
  window.addEventListener('scroll', onViewportChange, true)
  window.addEventListener('resize', onViewportChange)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('keydown', onDocumentKeyDown)
  window.removeEventListener('scroll', onViewportChange, true)
  window.removeEventListener('resize', onViewportChange)
  if (copyTimer) clearTimeout(copyTimer)
})

// ── Actions ────────────────────────────────────────────────────────────────
function copyFullSha(): void {
  const sha = detail.value?.sha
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

/** The card's one destination: the commit's files in the Git history tab. */
function openInHistory(): void {
  const sha = detail.value?.sha ?? state.sha
  close()
  if (sha) window.dispatchEvent(new CustomEvent('navigate-to-commit', { detail: { sha } }))
}
</script>

<style scoped>
/* Anchored card, not a modal: it sits next to the chip it describes and dims
   nothing behind it. Colours all come from theme tokens, so every one of the
   20 themes gets a readable card without a per-theme rule. */
.commit-detail-pop {
  position: fixed;
  z-index: var(--z-popover);
  display: flex;
  flex-direction: column;
  width: min(calc(420 * var(--dp)), calc(100vw - calc(24 * var(--dp))));
  max-height: min(calc(430 * var(--dp)), 60vh);
  background: var(--bg-primary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  box-shadow: 0 calc(8 * var(--dp)) calc(26 * var(--dp)) rgba(0, 0, 0, 0.18);
  color: var(--text-primary);
  font-family: var(--font-ui);
  font-size: var(--font-size-sm);
  line-height: 1.6;
  text-align: left;
}

/* Caret: points at the chip so the card reads as belonging to that hash. */
.cdp-caret {
  position: absolute;
  top: calc(-5 * var(--dp));
  width: calc(9 * var(--dp));
  height: calc(9 * var(--dp));
  margin-left: calc(-4 * var(--dp));
  background: var(--bg-primary);
  border-left: 1px solid var(--border-color);
  border-top: 1px solid var(--border-color);
  transform: rotate(45deg);
  border-top-left-radius: 2px;
}

.commit-detail-pop.is-above .cdp-caret {
  top: auto;
  bottom: calc(-5 * var(--dp));
  border-left: none;
  border-top: none;
  border-right: 1px solid var(--border-color);
  border-bottom: 1px solid var(--border-color);
}

.cdp-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  padding: var(--space-1) var(--space-2) var(--space-1) var(--space-4);
  border-bottom: 1px solid var(--border-color);
}

.cdp-head-title {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-xs);
  letter-spacing: 0.04em;
  text-transform: uppercase;
  color: var(--text-muted);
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

.cdp-body {
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-4) var(--space-4) var(--space-2);
}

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

.cdp-ref {
  padding: 0 var(--space-2);
  border-radius: var(--radius-pill, 999px);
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
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  /* Long bodies fade out instead of growing the card past its cap; the whole
     message is still reachable by selecting it in the history view. */
  max-height: 5.2em;
  overflow: hidden;
  mask-image: linear-gradient(180deg, #000 62%, transparent);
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

.cdp-file {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 1px 0;
  font-size: var(--font-size-sm);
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

.cdp-file-path {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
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

.cdp-foot {
  display: flex;
  flex-shrink: 0;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-top: 1px solid var(--border-color);
}

.cdp-btn {
  font: inherit;
  font-size: var(--font-size-sm);
  line-height: 1.4;
  padding: var(--space-1) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  background: var(--bg-primary);
  color: var(--text-secondary);
  cursor: pointer;
}

.cdp-btn:hover {
  color: var(--text-primary);
  background: var(--bg-tertiary);
}

.cdp-btn.primary {
  border-color: color-mix(in srgb, var(--accent-color) 45%, var(--border-color));
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
  color: color-mix(in srgb, var(--accent-color) 70%, var(--text-primary));
}

.cdp-btn.primary:hover {
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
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

/* ── Enter / leave ────────────────────────────────────────────────────── */
.commit-detail-pop-enter-active,
.commit-detail-pop-leave-active {
  transition: opacity var(--duration-fast) ease, transform var(--duration-fast) ease;
}

.commit-detail-pop-enter-from,
.commit-detail-pop-leave-to {
  opacity: 0;
  transform: translateY(-4px);
}
</style>
