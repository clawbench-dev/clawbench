<template>
  <div v-if="messages.length > 0" class="queued-bar" :class="{ expanded }">
    <!-- The banner is a layout row holding two SIBLING buttons: the expand
         toggle, then the action. They cannot be nested (a <button> inside a
         <button> is invalid HTML), which is why the toggle is wrapped rather
         than the whole row being clickable. -->
    <div class="queued-bar-banner">
      <button
        class="queued-bar-header"
        type="button"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <LoadingIndicator class="queued-bar-spinner" size="sm" inline />
        <span class="queued-bar-status">
          <span class="queued-bar-title">{{ t('chat.pending.barTitle') }}</span>
          <!-- The count is only informative when there is more than one entry:
               for a single collapsed row the number repeats what the preview
               already shows ("排队中 1 看一下这个文件"). Expanded keeps it, since
               the badge then labels the list below. -->
          <span
            v-if="expanded || messages.length > 1"
            class="queued-bar-count count-badge"
          >{{ messages.length }}</span>
        </span>
        <span v-if="!expanded" class="queued-bar-preview">{{ nextPreview }}</span>
        <ChevronDown class="queued-bar-chevron" :size="14" />
      </button>

      <!-- Collapsed only: act on the NEXT message out without expanding first.
           Expanded rows carry their own action button, so this would duplicate
           it. Behaviour (insert vs interrupt) and the tooltip stay
           capability-dependent, exactly like the row button. -->
      <button
        v-if="!expanded && head"
        class="queued-bar-action queued-bar-header-action"
        :class="{ 'queued-bar-action-interrupt': !midTurnSupported }"
        type="button"
        :disabled="busy === head.queueId"
        :title="midTurnSupported ? t('chat.pending.insertHint') : t('chat.pending.interruptHint')"
        @click="$emit('action', head.queueId, midTurnSupported ? 'insert' : 'interrupt')"
      >
        <Zap v-if="midTurnSupported" :size="11" />
        <Square v-else :size="11" fill="currentColor" />
        {{ t('chat.pending.insert') }}
      </button>
    </div>

    <ul v-if="expanded" ref="listEl" class="queued-bar-list">
      <li
        v-for="(msg, index) in messages"
        :key="msg.queueId"
        class="queued-bar-item"
        :class="{ 'queued-bar-item-moved': movedId === msg.queueId }"
        :data-queue-id="msg.queueId"
      >
        <!-- Up/down arrows instead of drag: a button click is unambiguous on
             both a mouse and a touch screen, and the disabled state at the two
             ends shows exactly where the message can go. -->
        <div v-if="messages.length > 1" class="queued-bar-move">
          <button
            class="queued-bar-move-btn"
            type="button"
            :disabled="index === 0"
            :title="t('chat.pending.moveUp')"
            :aria-label="t('chat.pending.moveUp')"
            @click="moveBy(msg, -1)"
          >
            <ChevronUp :size="12" />
          </button>
          <button
            class="queued-bar-move-btn"
            type="button"
            :disabled="index === messages.length - 1"
            :title="t('chat.pending.moveDown')"
            :aria-label="t('chat.pending.moveDown')"
            @click="moveBy(msg, 1)"
          >
            <ChevronDown :size="12" />
          </button>
        </div>
        <div class="queued-bar-body">
          <div class="queued-bar-text">
            <span v-if="msg.source === 'scheduled'" class="queued-bar-source">{{ t('chat.pending.fromScheduledTask') }}</span>
            <span v-else-if="msg.source === 'delegate'" class="queued-bar-source">{{ t('delegate.resultSource') }}</span>
            {{ msg.text || t('chat.pending.attachment') }}
          </div>
          <div v-if="msg.files.length > 0" class="queued-bar-files">
            <!-- Quotes render through the SAME card as the input and a sent
                 bubble. They used to be a generic "file ref" pill, which lost the
                 label, the source type and the line range — the card told the
                 user nothing about what was actually queued. -->
            <QuoteCard
              v-for="(q, qi) in quoteFiles(msg)"
              :key="q.id || ('q' + qi)"
              :quote="fromFileEntry(normalizeFileEntry(q))"
            />
            <AttachmentTags :files="plainFiles(msg)" readonly />
          </div>
          <div class="queued-bar-actions">
            <button
              class="queued-bar-action"
              :class="{ 'queued-bar-action-interrupt': !midTurnSupported }"
              type="button"
              :disabled="busy === msg.queueId"
              :title="midTurnSupported ? t('chat.pending.insertHint') : t('chat.pending.interruptHint')"
              @click="$emit('action', msg.queueId, midTurnSupported ? 'insert' : 'interrupt')"
            >
              <Zap v-if="midTurnSupported" :size="11" />
              <Square v-else :size="11" fill="currentColor" />
              <!-- The label is deliberately CONSTANT: the button is always
                   "插话" regardless of whether the backend can join the running
                   turn. The behaviour still differs (insert vs interrupt) and is
                   conveyed by the icon and the tooltip, which stay
                   capability-dependent. -->
              {{ t('chat.pending.insert') }}
            </button>
            <button
              class="queued-bar-action"
              data-action="queue-edit"
              type="button"
              :disabled="busy === msg.queueId || editBusy === msg.queueId"
              :title="t('chat.pending.editHint')"
              @click="$emit('edit', msg.queueId)"
            >
              <Pencil :size="11" />
              {{ t('chat.pending.edit') }}
            </button>
            <button
              class="queued-bar-remove"
              type="button"
              :disabled="busy === msg.queueId"
              :title="t('chat.pending.remove')"
              @click="$emit('remove', msg.queueId)"
            >×</button>
          </div>
        </div>
      </li>
    </ul>

    <!-- Footer action, expanded only. Merging needs at least two entries, so it
         is absent (not disabled) for a single one — there is nothing it could
         do. Kept OUT of the per-row list: it acts on the WHOLE queue, so
         repeating it on every row would read as a per-row action. -->
    <div v-if="expanded && messages.length > 1" class="queued-bar-footer">
      <button
        class="queued-bar-action"
        type="button"
        :disabled="mergeBusy"
        :title="t('chat.pending.mergeHint')"
        @click="$emit('merge')"
      >
        <Merge :size="11" />
        {{ t('chat.pending.merge') }}
      </button>
    </div>
  </div>
</template>

<script setup>
import { ref, computed, watch, nextTick, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronUp, Zap, Square, Merge, Pencil } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import AttachmentTags from '@/components/chat/AttachmentTags.vue'
import QuoteCard from '@/components/chat/QuoteCard.vue'
import { isQuoteEntry, normalizeFileEntry } from '@/utils/fileAttachmentUtils'
import { fromFileEntry } from '@/utils/quoteItem'

const props = defineProps({
  /** Queued messages for the active session (from useMessageQueue). */
  messages: { type: Array, required: true },
  /** Whether the current backend can join the running turn (insert vs interrupt). */
  midTurnSupported: { type: Boolean, default: false },
  /** queueId of the entry whose action request is in flight. */
  busy: { type: String, default: '' },
  /** Whether the merge request is in flight. */
  mergeBusy: { type: Boolean, default: false },
  /**
   * queueId of the row whose edit save is in flight.
   *
   * Separate from `busy` (the insert/interrupt action) because a single string
   * can only name one row: sharing it would leave the edited row's neighbours
   * enabled while a save is running, or disable them for an unrelated action.
   */
  editBusy: { type: String, default: '' },
})

const emit = defineEmits(['remove', 'action', 'merge', 'edit', 'reorder'])

const { t } = useI18n()
const expanded = ref(false)

// ── Reordering ──
//
// The panel never writes the store: a click emits the FULL new id list, the
// parent applies it optimistically and POSTs /api/ai/queue/reorder. Keeping the
// order in one place is what makes a refused reorder (409, the queue changed
// underneath) a plain rollback.
const listEl = ref(null)

/** queueId of the row that just moved, for the brief highlight. */
const movedId = ref('')
let movedTimer = 0

function moveBy(msg, delta) {
  const ids = props.messages.map((m) => m.queueId)
  const from = ids.indexOf(msg.queueId)
  const to = from + delta
  if (from < 0 || to < 0 || to >= ids.length) return
  ids.splice(from, 1)
  ids.splice(to, 0, msg.queueId)
  // Whole order, not a from/to pair: the server applies it wholesale, so a
  // reorder cannot half-land if the queue moved in between.
  emit('reorder', ids)
  flashMoved(msg.queueId)
}

/**
 * Highlight the moved row for a moment. Without it a one-place move is a quiet
 * row swap that reads as "nothing happened" — the reported "no feedback".
 */
function flashMoved(id) {
  movedId.value = id
  clearTimeout(movedTimer)
  movedTimer = setTimeout(() => { movedId.value = '' }, 600)
}

// Rows jump when their order changes unless the delta is animated. Capture
// each row's position BEFORE the re-render (a pre-flush watcher still sees the
// old DOM), then translate it from the old spot to the new one.
watch(
  () => props.messages.map((m) => m.queueId).join('\u0000'),
  async () => {
    const before = new Map()
    const oldRows = listEl.value ? listEl.value.querySelectorAll('.queued-bar-item') : []
    for (const row of oldRows) {
      before.set(row.dataset.queueId, row.getBoundingClientRect().top)
    }
    if (before.size === 0) return
    await nextTick()
    const rows = listEl.value ? listEl.value.querySelectorAll('.queued-bar-item') : []
    for (const row of rows) {
      const prevTop = before.get(row.dataset.queueId)
      if (prevTop === undefined) continue
      const delta = prevTop - row.getBoundingClientRect().top
      // jsdom has no Web Animations API; the move still applies, it just
      // cannot be animated there.
      if (!delta || typeof row.animate !== 'function') continue
      row.animate(
        [{ transform: `translateY(${delta}px)` }, { transform: 'translateY(0)' }],
        { duration: 180, easing: 'cubic-bezier(0.2, 0.8, 0.3, 1)' },
      )
    }
  },
  { flush: 'pre' },
)

onBeforeUnmount(() => {
  clearTimeout(movedTimer)
})

// Collapse back when the queue empties. The root `v-if="messages.length > 0"`
// hides the CARD, but it does not unmount this component — so `expanded` would
// survive the gap and the next batch of queued messages would appear already
// expanded, even though the panel is supposed to start collapsed. Resetting on
// the empty transition (not on every change) keeps the user's expand/collapse
// choice while a queue is in progress.
watch(() => props.messages.length, (len) => {
  if (len === 0) expanded.value = false
})

// Collapsed header shows the NEXT message to be sent, so the queue is readable
// without expanding. Attachment-only entries fall back to the same label the
// expanded row uses. Single-line + ellipsis in CSS bounds the width.
const nextPreview = computed(() => {
  const first = props.messages[0]
  if (!first) return ''
  return first.text || t('chat.pending.attachment')
})

// The entry the collapsed banner's action button acts on: the NEXT one out.
// Same head the preview shows, so the button and the text always agree.
const head = computed(() => props.messages[0] || null)

/** Quote entries of a row (rendered as reference chips — see the template). */
function quoteFiles(msg) {
  return (msg.files || []).filter((f) => isQuoteEntry(f))
}

/** Everything else: files, directories and URLs, rendered as shared cards. */
function plainFiles(msg) {
  return (msg.files || []).filter((f) => !isQuoteEntry(f))
}
</script>

<style scoped>
.queued-bar {
  flex-shrink: 0;
  /* Same horizontal inset + bottom rhythm as the plan card (.plan-panel) and
     the same corner radius as its collapsed chip (.plan-chip), so the two
     cards stack as one column when both are visible.
     --chat-content-card-gutter centres the card once the pane is wider than
     the chat measure and keeps its original 10px gutter below that. */
  margin: 0 var(--chat-content-card-gutter) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
  background: var(--bg-secondary);
  overflow: hidden;
}

/* The collapsed banner is a row of two sibling buttons: the expand toggle
   (flex:1) and the action button, pinned right. */
.queued-bar-banner {
  display: flex;
  align-items: center;
}

.queued-bar-header {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  /* Matches .plan-chip's rhythm: a 4px/10px box with a 6px gap. The old
     2px/4px box with a 4px gap is what made the card feel cramped. */
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-2) var(--space-5);
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  /* The header is a <button>, which the UA stylesheet centres. Pin the text
     left so the title/preview read as a left-aligned row. */
  text-align: left;
  /* Matches the execution-plan chip title (.plan-chip__text). The queue used
     --font-size-2xs (10px), which is the BADGE size — too small for a card's
     primary text. */
  font-size: var(--font-size-sm);
}

.queued-bar-spinner {
  --li-color: var(--accent-color, currentColor);
}

.queued-bar-status {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  text-align: left;
}

.queued-bar-title {
  white-space: nowrap;
}

/* Shape/geometry comes from the shared .count-badge (css/components.css); a
   scoped rule here would outrank it, so keep only colour + weight. The badge
   separates the count from the message preview, which otherwise read as one
   run-on sentence ("排队中 · 2 看一下这个文件"). */
.queued-bar-count {
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-weight: var(--font-weight-semibold);
}

.queued-bar-preview {
  flex: 1;
  min-width: 0;
  /* Fainter than the title so it reads as secondary information, and clipped
     to one line so a long message can never grow the collapsed header. */
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  /* The header is a <button>, which the UA stylesheet centres. Without this the
     preview (a flex item, so it still takes the free space) renders its text
     centred inside that space — reported as "the summary is centred". */
  text-align: left;
}

.queued-bar-chevron {
  transition: transform var(--duration-base);
  flex-shrink: 0;
  /* Keeps the chevron at the right edge in BOTH states. The collapsed preview
     already fills the row with flex:1, but it is absent when expanded — without
     this the chevron would sit flush against the title instead. */
  margin-left: auto;
}

.queued-bar.expanded .queued-bar-chevron {
  transform: rotate(180deg);
}

.queued-bar-list {
  list-style: none;
  margin: 0;
  /* Inset matches the header's horizontal padding so rows line up with the
     title text, and the bottom inset gives the last row room to breathe. */
  padding: 0 var(--space-5) var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  /* Bounded so this list can never crowd out the message area when the plan
     card is ALSO expanded (its timeline is capped at 240px the same way). */
  max-height: min(40vh, calc(240 * var(--dp)));
  overflow-y: auto;
}

.queued-bar-item {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.08));
  transition: box-shadow var(--duration-base);
}

/* The row that just moved. A one-place swap is easy to miss, so the outline
   flashes once and fades — the click visibly did something. */
.queued-bar-item-moved {
  animation: queued-bar-move-flash 0.6s ease;
}

@keyframes queued-bar-move-flash {
  0% {
    box-shadow: inset 0 0 0 1px var(--accent-color);
  }
  100% {
    box-shadow: inset 0 0 0 1px transparent;
  }
}

/* Up/down buttons. Kept in their own column so the two ends can be disabled
   independently and the row text keeps a stable left edge. */
.queued-bar-move {
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  align-self: flex-start;
}

.queued-bar-move-btn {
  width: 22px;
  height: 16px;
  display: grid;
  place-items: center;
  padding: 0;
  border: none;
  border-radius: var(--radius-xs);
  background: rgba(127, 127, 127, 0.14);
  color: var(--text-secondary);
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base);
}

.queued-bar-move-btn:disabled {
  opacity: 0.3;
  cursor: default;
}

@media (hover: hover) {
  .queued-bar-move-btn:not(:disabled):hover {
    background: rgba(127, 127, 127, 0.28);
    color: var(--text-primary);
  }
}

.queued-bar-body {
  flex: 1;
  min-width: 0;
}

.queued-bar-source {
  display: inline-block;
  margin-right: var(--space-2);
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary, #f1f3f5);
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
}

.queued-bar-text {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  /* Expanded rows show the FULL message — wrapping is the whole point of
     expanding, so this must NOT clip like the collapsed preview does.
     pre-wrap keeps the line breaks the user typed; anywhere lets a long
     unbroken token (URL, path) break instead of overflowing the row. */
  line-height: var(--line-height-snug);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.queued-bar-files {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1);
  margin-top: var(--space-1);
  min-width: 0;
}

/* The shared attachment strip brings the input box's own inset; this row
   already provides one, so drop it and let the cards line up with the text
   above. It keeps its horizontal scroll, which is what stops a long file list
   from stretching the row. */
.queued-bar-files :deep(.chat-attachment-tags) {
  flex: 1 1 auto;
  min-width: 0;
  padding: 0;
  gap: var(--space-2);
}

.queued-bar-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

/* Footer action row (merge). Sits below the bounded list, so it stays visible
   without scrolling even when the list is at its cap. Shares the list's
   horizontal inset so it lines up with the row text above it. */
.queued-bar-footer {
  display: flex;
  flex-wrap: nowrap;
  justify-content: flex-end;
  justify-content: safe flex-end;
  padding: 0 var(--space-5) var(--space-4);
  overflow-x: auto;
  overflow-y: hidden;
}

.queued-bar-action {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  background: rgba(127, 127, 127, 0.16);
  border: none;
  border-radius: var(--radius-full);
  cursor: pointer;
  color: var(--text-secondary);
  padding: 1px calc(7 * var(--dp));
  font-size: var(--font-size-xs);
  line-height: var(--line-height-relaxed);
  transition: background var(--duration-base), color var(--duration-base);
}

.queued-bar-action:disabled,
.queued-bar-remove:disabled {
  opacity: var(--opacity-muted);
  cursor: default;
}

.queued-bar-action-interrupt {
  color: #e08a8a;
}

/* The collapsed banner's action button, rendered as a STANDALONE HALF-CAPSULE
   capping the card's right endpoint. Its shape is deliberately asymmetric:
     - LEFT  = 0 (square)      → a straight vertical cut, so the control reads
       as a SEGMENT attached to the banner (a piece bolted on) rather than a
       free-floating pill. This is what makes it look "assembled into" the bar.
     - RIGHT = card inner radius → follows the card's own corner so the outer
       end closes the card cleanly instead of overshooting it.
   It stretches to the banner's full height (it is an endpoint, not a chip), and
   must not shrink, or a long preview would squeeze the label.
   The right radius is `--radius-lg` minus the card's 1px border: matching the
   card's INNER corner is what makes the two radii read as one continuous edge.
   Note this is a component-local class (no global rule to outrank), so unlike
   the shared `.count-badge` the geometry belongs here. */
.queued-bar-header-action {
  flex-shrink: 0;
  align-self: stretch;
  /* Four values: TL TR BR BL. The left pair is a deliberate 0 — the square cut
     is the point, so it is written literally rather than tokenised (matching
     the design guide's rule that 0 is not a token: it expresses a decision). */
  border-radius: 0 calc(var(--radius-lg) - 1px) calc(var(--radius-lg) - 1px) 0;
  /* A distinct surface so the cap reads as its own control against the card
     (same --bg-tertiary-on---bg-secondary pairing the count badge uses). */
  background: var(--bg-tertiary);
  /* No right margin: the cap sits flush against the card's right edge. */
  padding: 0 var(--space-5) 0 var(--space-4);
}

@media (hover: hover) {
  .queued-bar-action:not(:disabled):hover {
    background: rgba(127, 127, 127, 0.28);
  }
}

.queued-bar-remove {
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  padding: 0 var(--space-1);
  font-size: var(--font-size-md);
  line-height: 1;
  transition: color var(--duration-base);
  /* Pin the delete control to the right edge; the action button stays left. */
  margin-left: auto;
}

@media (hover: hover) {
  .queued-bar-remove:not(:disabled):hover {
    color: var(--text-primary);
  }
}
</style>
