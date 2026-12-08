<template>
  <!-- Touch / narrow viewport: the same drawer container the file quick-preview
       uses (BottomSheet, content-sized). A floating card has no room to sit
       beside a chip on a phone, and would cover the message it came from. -->
  <BottomSheet
    v-if="state.visible && state.form === 'sheet'"
    :open="state.visible"
    auto
    size="wide"
    panel-class="commit-detail-sheet-panel"
    class="commit-detail-sheet"
    :title="t('git.commitDetail.title')"
    @close="close"
  >
    <!-- Standard drawer header, matching the file preview's: short SHA first,
         the subject underneath as the draggable description line. -->
    <template #header>
      <span class="bs-header-title commit-detail-sheet-title">{{ state.sha }}</span>
      <div v-if="detail?.subject" class="bs-header-description commit-detail-sheet-subject">
        {{ detail.subject }}
      </div>
    </template>

    <div class="commit-detail-sheet-body">
      <CommitDetailContent
        :sha="state.sha"
        :status="state.status"
        :detail="detail"
        @open-diff="openFileDiff"
      />
    </div>

    <!-- Conditional slot: while the commit is loading (or failed) there is no
         action, so the slot is not provided at all. A always-present slot would
         render an empty `.bs-footer` bar under the content on the narrow
         drawer, where BottomSheet only shows a footer when one is supplied. -->
    <template v-if="state.status === 'ready'" #footer>
      <button class="fbtn fbtn-primary" type="button" @click="openInHistory">
        <FileDiff :size="14" />{{ t('git.commitDetail.viewChanges') }}
      </button>
    </template>
  </BottomSheet>

  <!-- Wide screen with a fine pointer: a card anchored to the chip.
       The box is the shared `.anchored-card` shell and the rows are the quick
       preview's own header/button classes, so this card is the same object as
       the file preview — same width, radius, shadow, stacking tier and header
       metrics — instead of a look-alike. -->
  <Teleport v-else to="body">
    <Transition name="commit-detail-pop">
      <div
        v-if="state.visible"
        ref="cardRef"
        class="anchored-card commit-detail-pop"
        :class="{ 'is-dragging': isDraggingCard, 'is-resizing': isResizingCard, 'is-user-sized': isUserSized }"
        :style="cardStyle"
        role="dialog"
        :aria-label="t('git.commitDetail.title')"
        @pointerdown.stop
      >
        <div class="code-preview-header commit-detail-head" @pointerdown="onDragPointerDown">
          <div class="code-preview-title">
            <span class="commit-detail-head-title">{{ t('git.commitDetail.title') }}</span>
          </div>
          <div class="code-preview-header-actions">
            <button
              class="code-preview-btn"
              type="button"
              :title="t('git.commitDetail.close')"
              :aria-label="t('git.commitDetail.close')"
              @click="close"
            >
              <X :size="12" />
            </button>
          </div>
        </div>

        <!-- Row 2: the quick preview's own meta/tool row (same ActionBar, same
             classes, same row height). Without it the commit card was one row
             of chrome against the preview's two, and the two cards read as
             different components even though their box is identical. The
             commit's summary takes the meta slot; the one action is a tool
             button, exactly like the preview's tools. -->
        <ActionBar class="code-preview-meta" mode="scroll" size="bar" @pointerdown="onDragPointerDown">
          <div class="code-preview-meta-info">
            <span>{{ metaText }}</span>
          </div>
          <button
            v-if="state.status === 'ready'"
            class="code-preview-btn"
            type="button"
            :title="t('git.commitDetail.viewChanges')"
            :aria-label="t('git.commitDetail.viewChanges')"
            @click="openInHistory"
          >
            <FileDiff :size="12" />
            <span class="action-label">{{ t('git.commitDetail.viewChanges') }}</span>
          </button>
        </ActionBar>

        <div class="cdp-body">
          <CommitDetailContent
            :sha="state.sha"
            :status="state.status"
            :detail="detail"
            @open-diff="openFileDiff"
          />
        </div>

        <!-- Same grip as the quick preview's card: drag to size, double-click to
             reset. The class carries the look and the hit box. -->
        <span
          class="code-preview-resize-grip"
          :title="t('file.codePreview.resizeHint')"
          aria-hidden="true"
          @pointerdown="onResizePointerDown"
        />
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileDiff, X } from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import CommitDetailContent from '@/components/git/CommitDetailContent.vue'
// The card box, the quick preview's header/button chrome and the footer pill
// language. BottomSheet loads the last one for the drawer; the floating card is
// its own Teleport and has to pull all three itself.
import '@/assets/anchored-card.css'
import '@/assets/code-link-preview.css'
import '@/assets/modal-footer-btn.css'
import { placeNearAnchor, type CardPlacementResult } from '@/utils/codeLinkPreview'
import { useAnchoredCard } from '@/composables/useAnchoredCard'
import {
  closeCommitDetailPopover,
  prefetchCommitDetail,
  useCommitDetailPopover,
} from '@/composables/useCommitDetailPopover.ts'

/**
 * The commit-hash overlay, in the two shapes the file quick-preview uses:
 * a floating card anchored to the chip (wide screen), or a bottom drawer
 * (touch / narrow viewport).
 *
 * The shape is decided once, when the chip is clicked (`form` on the shared
 * state, set through useOverlayForm), and then held — resizing the window must
 * not swap a card for a drawer under the user's cursor. Everything the user
 * reads lives in CommitDetailContent; this file only owns chrome, placement
 * and dismissal.
 */
const { t } = useI18n()
const { state } = useCommitDetailPopover()

const detail = computed(() => state.detail)

const cardRef = ref<HTMLElement | null>(null)

/** True while the card shape is showing (the drawer owns its own geometry). */
const isCard = computed(() => state.form === 'card')

// ── Placement + drag/resize (card only) ────────────────────────────────────
// Both come from the file quick-preview's own implementations: `placeNearAnchor`
// for the four-quadrant placement, and `useAnchoredCard` for dragging, resizing
// and the inline box. Re-deriving either here is how the two cards drifted
// apart the first time.
const placement = ref<CardPlacementResult | null>(null)

/** Pre-layout estimate, matching the shared shell's own width cap. */
const ESTIMATED_WIDTH = 720
const ESTIMATED_HEIGHT = 260

const {
  isDraggingCard,
  isResizingCard,
  isUserSized,
  cardStyle,
  onDragPointerDown,
  onResizePointerDown,
  resetCard,
  syncPlacementWithCard,
  clampCurrentPosition,
  bindAnchor,
} = useAnchoredCard({
  cardRef,
  enabled: () => isCard.value,
  placement,
  updatePlacement: (anchor, width, height) => {
    placement.value = placeNearAnchor(anchor.getBoundingClientRect(), width, height)
  },
  // This card has no pinned/transient modes: once the user drags it, it simply
  // stays where it was dropped until it closes.
  pin: () => {},
})
bindAnchor(() => state.anchorEl)

/** Row-2 summary: the same "meta text" slot the preview uses for line/size. */
const metaText = computed(() => {
  const d = detail.value
  if (!d) return state.sha
  const parts = [state.sha, t('git.commitDetail.fileCount', { n: d.totalFiles })]
  if (d.added) parts.push(`+${d.added}`)
  if (d.deleted) parts.push(`-${d.deleted}`)
  return parts.join(' · ')
})

/**
 * First-paint estimate, before the card has been measured.
 *
 * Runs synchronously so the very first frame is already in the right place — a
 * card that paints at the fallback corner and jumps on the next tick is the
 * flicker the quick preview never had.
 */
function estimatePlacement(): void {
  const anchor = state.anchorEl
  if (!isCard.value || !anchor?.isConnected) return
  const viewportWidth = typeof window !== 'undefined' ? window.innerWidth : 1024
  const width = Math.min(ESTIMATED_WIDTH, viewportWidth - 24)
  placement.value = placeNearAnchor(anchor.getBoundingClientRect(), width, ESTIMATED_HEIGHT)
}

/**
 * Place (or re-place) the card.
 *
 * `force` re-derives the position from the anchor; without it the card only
 * moves when it would otherwise poke out of the viewport. That distinction is
 * the whole reason the file preview stays put: its card is `position: fixed`,
 * so scrolling the chat must NOT re-run placement — doing that made this card
 * chase its anchor up and down the screen (and flip quadrants as it went).
 */
function reposition(force = false): void {
  if (!isCard.value) return
  const card = cardRef.value
  const anchor = state.anchorEl
  if (!card || !anchor) return
  // A stale instance (its card was removed) must not touch the shared state:
  // its own anchor is always detached, so without this guard it would close the
  // card some OTHER instance is showing.
  if (!card.isConnected) return
  // The message re-rendered (streaming, tab switch) and took the chip with it.
  if (!anchor.isConnected) {
    closeCommitDetailPopover()
    return
  }
  syncPlacementWithCard(force)
}

function scheduleReposition(force = false): void {
  if (force) estimatePlacement()
  void nextTick(() => reposition(force))
}

// Opening (and switching to another commit) is a fresh placement; the content
// arriving is not — the card keeps its spot and only nudges if it now overflows.
watch(
  () => [state.visible, state.form, detail.value?.sha],
  () => scheduleReposition(true),
  { flush: 'post' }
)
watch(() => state.status, () => scheduleReposition(false), { flush: 'post' })

// ── Dismissal ──────────────────────────────────────────────────────────────
// The drawer's dismissal (overlay tap, header tap, Esc, back gesture) belongs
// to BottomSheet, which already owns those listeners. Only the card needs the
// handlers below — running them in sheet mode would close the drawer twice.
function close(): void {
  // A dragged/resized card must not carry that box over to the next commit.
  resetCard()
  placement.value = null
  closeCommitDetailPopover()
}

function onDocumentPointerDown(e: PointerEvent): void {
  if (!state.visible || !isCard.value) return
  const target = e.target as Node | null
  if (target && cardRef.value?.contains(target)) return
  // A click on another chip is that chip's own toggle — let the click handler
  // decide, otherwise the card would close and immediately reopen.
  if (target instanceof Element && target.closest('.chat-commit-hash, .chat-commit-open-btn')) return
  close()
}

function onDocumentKeyDown(e: KeyboardEvent): void {
  if (e.key === 'Escape' && state.visible && isCard.value) close()
}

// Only a real viewport change re-places the card.
function onViewportChange(): void {
  if (state.visible && isCard.value) clampCurrentPosition()
}

/**
 * Scroll never moves the card — that is the whole point of `position: fixed`,
 * and it is what the file quick-preview does. It is watched for ONE reason: the
 * chip can be unmounted by a re-render while the list scrolls, and a card left
 * floating with no anchor is worse than no card.
 */
function onScroll(): void {
  if (!state.visible || !isCard.value) return
  const anchor = state.anchorEl
  if (anchor && !anchor.isConnected) closeCommitDetailPopover()
}

// ── Prefetch ───────────────────────────────────────────────────────────────
// The detail endpoint runs a few git commands, which is long enough to be felt
// when it only starts after the click. Warming the cache as soon as the pointer
// rests on a chip (or a finger touches it) makes the open effectively instant;
// a cached or in-flight SHA costs nothing, and both paths share one request.
const HOVER_PREFETCH_MS = 90
let prefetchTimer: ReturnType<typeof setTimeout> | null = null

function chipSha(e: Event): string {
  const target = e.target as Element | null
  const chip = target?.closest?.('.chat-commit-hash[data-commit-sha]') as HTMLElement | null
  // The little git button beside the chip jumps away instead of opening the
  // card, so it has nothing to prefetch.
  return chip?.getAttribute('data-commit-sha') ?? ''
}

function cancelPrefetch(): void {
  if (prefetchTimer) {
    clearTimeout(prefetchTimer)
    prefetchTimer = null
  }
}

function onPointerOver(e: PointerEvent): void {
  const sha = chipSha(e)
  if (!sha) return
  cancelPrefetch()
  prefetchTimer = setTimeout(() => {
    prefetchTimer = null
    prefetchCommitDetail(sha)
  }, HOVER_PREFETCH_MS)
}

function onPointerOut(): void {
  cancelPrefetch()
}

/** Touch has no hover: a finger landing on the chip is the earliest signal. */
function onPointerDownPrefetch(e: PointerEvent): void {
  const sha = chipSha(e)
  if (!sha) return
  cancelPrefetch()
  prefetchCommitDetail(sha)
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointerDown)
  document.addEventListener('pointerdown', onPointerDownPrefetch)
  document.addEventListener('pointerover', onPointerOver)
  document.addEventListener('pointerout', onPointerOut)
  document.addEventListener('keydown', onDocumentKeyDown)
  // Capture phase: message panes and drawers are their own scroll containers.
  window.addEventListener('scroll', onScroll, true)
  window.addEventListener('resize', onViewportChange)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('pointerdown', onPointerDownPrefetch)
  document.removeEventListener('pointerover', onPointerOver)
  document.removeEventListener('pointerout', onPointerOut)
  document.removeEventListener('keydown', onDocumentKeyDown)
  cancelPrefetch()
  window.removeEventListener('scroll', onScroll, true)
  window.removeEventListener('resize', onViewportChange)
})

// ── Actions ────────────────────────────────────────────────────────────────
/** The overlay's one destination: the commit's files in the Git history tab. */
function openInHistory(): void {
  const sha = detail.value?.sha ?? state.sha
  close()
  if (sha) window.dispatchEvent(new CustomEvent('navigate-to-commit', { detail: { sha } }))
}

/**
 * Open one file's diff for this commit — the same destination, one level deeper.
 *
 * The `path` half of the event is what makes the history host drill straight
 * into the diff instead of stopping at the commit's file list.
 */
function openFileDiff(path: string): void {
  const sha = detail.value?.sha ?? state.sha
  close()
  if (sha) window.dispatchEvent(new CustomEvent('navigate-to-commit', { detail: { sha, path } }))
}
</script>

<style scoped>
/* Only what this card adds on top of the shared shell (.anchored-card) and the
   quick preview's own header/button classes. Everything about the box — size,
   radius, shadow, background, stacking tier — lives in assets/anchored-card.css
   and must NOT be restated here: two declarations are how the two cards drifted
   apart in the first place. */

/* The header IS the drag handle, exactly like the preview's — so it keeps the
   grab cursor from `.code-preview-header` and adds nothing. */
.commit-detail-head {
  cursor: inherit;
}

.commit-detail-head-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  letter-spacing: 0.04em;
  text-transform: uppercase;
  color: var(--text-muted);
}

/* Inset matches the preview's meta row (--space-3/--space-6), so the two cards
   share the same left edge for their content. */
.cdp-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-4) var(--space-6) var(--space-2);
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

<style>
/* Drawer chrome for the commit detail. NON-SCOPED on purpose: BottomSheet
   renders inside <Teleport to="body">, so this component's scope attribute
   never lands on .bs-body's ancestors and a scoped `:deep` rule cannot match
   (same reason as SessionDrawer's footer override). panelClass is bound on
   .bs-panel itself, so the selectors below are reliable.

   Content-sized, like the file preview's drawer: the sheet is opened with
   BottomSheet's `auto`, which this max-height keeps from being beaten by the
   base .bs-panel rules. */
.bs-panel.commit-detail-sheet-panel {
  top: auto !important;
  max-height: 100% !important;
}

/* .bs-body ships with NO padding (see modal-card.css) — the consumer must add
   its own, and the narrow drawer has no scroll rules of its own, so the body
   scrolls here. */
.bs-panel.commit-detail-sheet-panel > .bs-body {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
}

.commit-detail-sheet-body {
  padding: var(--space-4);
}

.commit-detail-sheet-title {
  font-family: var(--font-mono);
}

.commit-detail-sheet-subject {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
