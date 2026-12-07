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
        :style="cardStyle"
        role="dialog"
        :aria-label="t('git.commitDetail.title')"
        @pointerdown.stop
      >
        <div class="code-preview-header commit-detail-head">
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

        <div class="cdp-body">
          <CommitDetailContent
            :sha="state.sha"
            :status="state.status"
            :detail="detail"
            @open-diff="openFileDiff"
          />
        </div>

        <div v-if="state.status === 'ready'" class="cdp-foot">
          <button class="fbtn fbtn-primary" type="button" @click="openInHistory">
            <FileDiff :size="14" />{{ t('git.commitDetail.viewChanges') }}
          </button>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileDiff, X } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import CommitDetailContent from '@/components/git/CommitDetailContent.vue'
// The card box, the quick preview's header/button chrome and the footer pill
// language. BottomSheet loads the last one for the drawer; the floating card is
// its own Teleport and has to pull all three itself.
import '@/assets/anchored-card.css'
import '@/assets/code-link-preview.css'
import '@/assets/modal-footer-btn.css'
import { placeNearAnchor, type CardPlacementResult } from '@/utils/codeLinkPreview'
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

// ── Placement (card only) ──────────────────────────────────────────────────
// The SAME placement function the file quick-preview uses (`placeNearAnchor`):
// four quadrants in a fixed priority (below-right, below-left, above-right,
// above-left), then a clamp into the safe area. It was previously re-derived
// here with different rules (centred under the anchor, edge margin 12 instead
// of 8), so the two cards moved differently for the same click.
const placement = ref<CardPlacementResult | null>(null)

/** Pre-layout estimate, matching the shared shell's own width cap. */
const ESTIMATED_WIDTH = 720
const ESTIMATED_HEIGHT = 260

const cardStyle = computed(() => {
  const p = placement.value
  if (!p) return {}
  const style: Record<string, string> = { left: p.cssLeft, top: p.cssTop }
  // The shell caps the height at min(65vh, 480dp); a placement that only has
  // less room than that (near the bottom edge, or flipped above) wins, so the
  // card never pokes out of the safe area. Same recipe as the preview's card.
  if (p.maxHeight && p.maxHeight > 0) {
    style.maxHeight = `min(65vh, calc(480 * var(--dp)), ${p.maxHeight}px)`
  }
  return style
})

function reposition(): void {
  if (!isCard.value) return
  const card = cardRef.value
  const anchor = state.anchorEl
  if (!card || !anchor) return
  // The message re-rendered (streaming, tab switch) and took the chip with it.
  if (!anchor.isConnected) {
    closeCommitDetailPopover()
    return
  }

  const viewportWidth = typeof window !== 'undefined' ? window.innerWidth : 1024
  const width = card.offsetWidth || Math.min(ESTIMATED_WIDTH, viewportWidth - 24)
  const height = card.offsetHeight || ESTIMATED_HEIGHT
  placement.value = placeNearAnchor(anchor.getBoundingClientRect(), width, height)
}

function scheduleReposition(): void {
  void nextTick(reposition)
}

watch(() => [state.visible, state.status, state.form, detail.value?.sha], scheduleReposition, { flush: 'post' })

// ── Dismissal ──────────────────────────────────────────────────────────────
// The drawer's dismissal (overlay tap, header tap, Esc, back gesture) belongs
// to BottomSheet, which already owns those listeners. Only the card needs the
// handlers below — running them in sheet mode would close the drawer twice.
function close(): void {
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

function onViewportChange(): void {
  if (state.visible) reposition()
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
  // Capture phase: message panes and drawers are their own scroll containers,
  // so a bubbling listener would miss them and the card would drift away from
  // its chip.
  window.addEventListener('scroll', onViewportChange, true)
  window.addEventListener('resize', onViewportChange)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('pointerdown', onPointerDownPrefetch)
  document.removeEventListener('pointerover', onPointerOver)
  document.removeEventListener('pointerout', onPointerOut)
  document.removeEventListener('keydown', onDocumentKeyDown)
  cancelPrefetch()
  window.removeEventListener('scroll', onViewportChange, true)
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

/* The preview's header is a drag handle; this card is not draggable, so the
   grab cursor would promise something that does not happen. */
.commit-detail-head {
  cursor: default;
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

/* Same footer as the drawer's: one right-aligned row of pills. */
.cdp-foot {
  display: flex;
  flex-shrink: 0;
  justify-content: flex-end;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-top: 1px solid var(--border-color);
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
