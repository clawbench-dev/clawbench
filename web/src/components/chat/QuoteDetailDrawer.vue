<template>
  <BottomSheet :open="open" auto size="wide" @close="$emit('close')">
    <template #header>
      <MessageSquare :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('quoteBar.drawerTitle') }}</span>
    </template>

    <div v-if="quote" class="qd-content">
      <!-- Source line: what this quote came from, plus the jump action.
           A chat-message or free-form selection quote has nothing to open, so
           the button is hidden rather than rendered as a no-op.
           The type badge (icon + label) states WHAT KIND of thing was quoted —
           a file reads very differently from a CI run or a scheduled task, and
           the source label alone does not say which it is. -->
      <div class="qd-source-row">
        <span class="qd-type" :title="typeLabel">
          <component :is="typeIcon" :size="13" class="qd-type-icon" />
          <span class="qd-type-label">{{ typeLabel }}</span>
        </span>
        <span class="qd-source" :title="quote.filePath || quote.text">
          {{ sourceLabel }}
        </span>
        <button
          v-if="canJump"
          class="qd-jump"
          :title="t('quoteBar.jumpToSource')"
          :aria-label="t('quoteBar.jumpToSource')"
          @click="handleJump"
        >
          <ExternalLink :size="14" />
        </button>
      </div>

      <!-- Quoted content, verbatim and read-only.
           Hidden entirely when there is no text: a whole-object quote (a file or
           an issue/PR reference) carries only a label, and an empty <pre> read as
           a rendering bug rather than as "this quote references the object". -->
      <template v-if="quote.text">
        <div class="qd-section-title">{{ t('quoteBar.quotedContent') }}</div>
        <pre class="qd-quoted-text">{{ quote.text }}</pre>
      </template>

      <!-- Annotation.
           Editable only for a STAGED quote (one still in the chat input). Once
           the message has been sent the quote is part of the conversation
           record, so the annotation is shown read-only — it stays visible
           because it is context the user wrote, but it is no longer theirs to
           change.
           The editable case saves explicitly: the staged copy lives in memory,
           so an implicit save on close would be invisible. -->
      <div class="qd-section-title">{{ t('quoteBar.annotation') }}</div>
      <textarea
        v-if="editable"
        ref="noteRef"
        v-model="note"
        class="qd-note-input"
        rows="3"
        :placeholder="t('quoteBar.notePlaceholder')"
        :disabled="saving"
        @keydown.ctrl.enter.prevent="handleSave"
        @keydown.meta.enter.prevent="handleSave"
      />
      <p v-else-if="quote.note" class="qd-note-readonly">{{ quote.note }}</p>
      <p v-else class="qd-note-empty">{{ t('quoteBar.noAnnotation') }}</p>
    </div>

    <template #footer>
      <!-- A sent quote has nothing to save, so only Close is offered. -->
      <button v-if="!editable" class="fbtn fbtn--lg fbtn-primary" @click="$emit('close')">
        {{ t('common.close') }}
      </button>
      <template v-else>
        <button class="fbtn fbtn--lg" @click="$emit('close')">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn--lg fbtn-primary" :disabled="!dirty || saving" @click="handleSave">
          <LoadingIndicator v-if="saving" size="sm" inline />
          <span v-else>{{ t('common.save') }}</span>
        </button>
      </template>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessageSquare, ExternalLink } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { quoteLabel, quoteLineRange, resolveQuoteType, type QuoteItem } from '@/utils/quoteItem'
import { canJumpQuoteToSource } from '@/utils/quoteJump'
import { QUOTE_TYPE_ICON, QUOTE_TYPE_LABEL_KEY } from '@/utils/quoteSourceMeta'

const props = withDefaults(defineProps<{
  open: boolean
  quote: QuoteItem | null
  /**
   * Whether the quote is still staged (in the chat input) or already sent.
   *
   * A staged quote's annotation is the user's own draft and stays editable. A
   * sent one is part of the conversation record and is shown read-only — the
   * drawer must not offer an edit affordance for it.
   */
  mode?: 'staged' | 'sent'
  /** True while the save request is in flight. */
  saving?: boolean
}>(), {
  mode: 'staged',
  saving: false,
})

const emit = defineEmits<{
  close: []
  save: [note: string]
  jump: [quote: QuoteItem]
}>()

const { t } = useI18n()
const noteRef = ref<HTMLTextAreaElement | null>(null)

// Local draft, seeded from the quote. Kept separate from the prop so the input
// is not clobbered mid-typing by a parent re-render, and so `dirty` can be
// computed without mutating the source.
const note = ref('')
let focusTimer: ReturnType<typeof setTimeout> | null = null

/**
 * Whether the annotation can be edited.
 *
 * Only a staged quote is editable. A sent quote's annotation is part of the
 * conversation record: the user asked for it to be read-only, and offering an
 * edit that silently writes to the DB is the worse failure.
 *
 * Declared BEFORE the watcher below, which reads it and runs immediately.
 */
const editable = computed(() => props.mode === 'staged')

watch(
  () => [props.open, props.quote?.id, props.mode] as const,
  ([open]) => {
    if (focusTimer) { clearTimeout(focusTimer); focusTimer = null }
    if (!open) return
    note.value = props.quote?.note || ''
    // Nothing to focus in read-only mode (there is no textarea).
    if (!editable.value) return
    // Focus only AFTER the slide-up animation finishes (BottomSheet: 250ms).
    // Focusing during it makes the browser scroll the still-animating,
    // overflow-hidden panel to reveal the focused textarea, which fights the
    // slide and reads as the drawer bouncing. Every other drawer that
    // auto-focuses an input waits for the same reason (SearchDrawer,
    // UserMsgIndexDrawer both use 300ms).
    focusTimer = setTimeout(() => {
      focusTimer = null
      noteRef.value?.focus({ preventScroll: true })
    }, 300)
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (focusTimer) { clearTimeout(focusTimer); focusTimer = null }
})

const dirty = computed(() => note.value !== (props.quote?.note || ''))

const canJump = computed(() => (props.quote ? canJumpQuoteToSource(props.quote) : false))

/** The kind of source this quote came from, for the icon + label badge. */
const quoteType = computed(() => (props.quote ? resolveQuoteType(props.quote) : 'selection'))

const typeIcon = computed(() => QUOTE_TYPE_ICON[quoteType.value])

const typeLabel = computed(() => t(QUOTE_TYPE_LABEL_KEY[quoteType.value]))

/**
 * Jump to the source, closing the drawer first.
 *
 * The drawer must not stay open over the surface it navigated to: the jump
 * switches tabs / opens a file / scrolls to a message, and leaving a modal over
 * the destination hides the very thing the user asked to see.
 *
 * `close` is emitted before `jump` so the drawer starts sliding out while the
 * (possibly async) navigation runs, rather than waiting on it.
 */
function handleJump() {
  if (!props.quote) return
  emit('close')
  emit('jump', props.quote)
}

/**
 * Label for the source line.
 *
 * A real label (a file path, "owner/repo#7", a session name) always wins — it
 * is what tells the user which source this came from. Only a quote with no
 * label at all falls back to a generic kind label, so the row is never blank.
 */
const sourceLabel = computed(() => {
  const q = props.quote
  if (!q) return ''
  const labelled = `${quoteLabel(q)}${quoteLineRange(q)}`
  if (labelled) return labelled
  if (q.sourceKind === 'message') return t('quoteBar.messageQuote')
  if (q.sourceKind === 'selection') return t('quoteBar.selectionQuote')
  return ''
})

function handleSave() {
  if (!dirty.value || props.saving) return
  emit('save', note.value)
}
</script>

<style scoped>
.qd-content {
  padding: var(--space-4) var(--space-7) var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.qd-source-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

/* Type badge: states WHAT KIND of source this is (file / CI run / task / …).
   Fixed to its content and never shrinks, so a long source label truncates
   instead of squeezing the badge. */
.qd-type {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  padding: calc(2 * var(--dp)) var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  color: var(--accent-color, #0066cc);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  line-height: 1.4;
  white-space: nowrap;
}

.qd-type-icon {
  flex-shrink: 0;
}

.qd-source {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex: 1;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qd-jump {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
  .qd-jump:hover {
    color: var(--accent-color, #0066cc);
    background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
  }
}

.qd-section-title {
  margin-top: var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted, #999);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
}

/* Quoted content: read-only, scrollable when long, monospace so code quotes
   keep their alignment. */
.qd-quoted-text {
  margin: 0;
  padding: var(--space-3) var(--space-4);
  max-height: 40vh;
  overflow: auto;
  background: var(--bg-tertiary);
  border-left: 2px solid var(--accent-color, #0066cc);
  border-radius: 0;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.qd-note-input {
  width: 100%;
  box-sizing: border-box;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  background: var(--bg-primary, #fff);
  color: var(--text-primary);
  font-family: inherit;
  font-size: var(--font-size-md);
  line-height: var(--input-line-height, 20px);
  resize: vertical;
  outline: none;
}

.qd-note-input:focus {
  border-color: var(--accent-color, #0066cc);
}

/* Read-only annotation (a sent quote).
   Deliberately styled like the quoted-content block rather than as a disabled
   input: it is information to read, not a control that happens to be off.
   `white-space: pre-wrap` keeps the user's own line breaks. */
.qd-note-readonly {
  margin: 0;
  padding: var(--space-3) var(--space-4);
  background: var(--bg-tertiary);
  border-left: 2px solid var(--border-color);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* No annotation on a sent quote: say so rather than leaving the section
   header dangling over nothing. */
.qd-note-empty {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted, #999);
  font-style: italic;
}
</style>
