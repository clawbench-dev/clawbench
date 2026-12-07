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
      <CommitDetailContent :sha="state.sha" :status="state.status" :detail="detail" />
    </div>

    <!-- Conditional slot: while the commit is loading (or failed) there is no
         action, so the slot is not provided at all. A always-present slot would
         render an empty `.bs-footer` bar under the content on the narrow
         drawer, where BottomSheet only shows a footer when one is supplied. -->
    <template v-if="state.status === 'ready'" #footer>
      <button class="cdp-btn primary" type="button" @click="openInHistory">
        {{ t('git.commitDetail.viewChanges') }}
      </button>
    </template>
  </BottomSheet>

  <!-- Wide screen with a fine pointer: a card anchored to the chip. -->
  <Teleport v-else to="body">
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
            class="cdp-close-btn"
            type="button"
            :title="t('git.commitDetail.close')"
            :aria-label="t('git.commitDetail.close')"
            @click="close"
          >
            <X :size="12" />
          </button>
        </div>

        <div class="cdp-body">
          <CommitDetailContent :sha="state.sha" :status="state.status" :detail="detail" />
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
import { X } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import CommitDetailContent from '@/components/git/CommitDetailContent.vue'
import { getZoomedViewport } from '@/utils/viewportCoords'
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

/** Gap between the chip and the card, and the smallest margin to a viewport edge. */
const ANCHOR_GAP = 8
const EDGE_MARGIN = 12

const cardRef = ref<HTMLElement | null>(null)

/** True while the card shape is showing (the drawer owns its own geometry). */
const isCard = computed(() => state.form === 'card')

// ── Placement (card only) ──────────────────────────────────────────────────
// Anchored under the chip, flipped above when there is no room below, and
// clamped horizontally into the viewport. Re-run whenever the content grows
// (skeleton → loaded) because the card's height decides whether it fits.
const pos = reactive({ left: 0, top: 0, above: false, caretX: 20 })

const cardStyle = computed(() => ({
  left: `${pos.left}px`,
  top: `${pos.top}px`,
}))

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
</script>

<style scoped>
/* Anchored card, not a modal: it sits next to the chip it describes and dims
   nothing behind it. Colours all come from theme tokens, so every one of the
   themes gets a readable card without a per-theme rule. */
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

.cdp-close-btn {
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

.cdp-close-btn:hover {
  color: var(--text-primary);
  background: var(--bg-tertiary);
}

.cdp-body {
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-4) var(--space-4) var(--space-2);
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
