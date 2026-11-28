<template>
  <div v-if="messages.length > 0" class="scheduled-bar" :class="{ expanded }">
    <!-- Same shell as the queued-message bar on purpose: both are "something
         waiting to happen" cards stacked above the input, so they must share
         the gutter, the corner radius and the row rhythm. Only the icon (clock
         instead of spinner) and the actions differ — a timed message is hours
         away, a queued one is about to run. -->
    <div class="scheduled-bar-banner">
      <button
        class="scheduled-bar-header"
        type="button"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <Clock class="scheduled-bar-icon" :size="13" />
        <span class="scheduled-bar-status">
          <span class="scheduled-bar-title">{{ t('chat.schedule.barTitle') }}</span>
          <span
            v-if="expanded || messages.length > 1"
            class="scheduled-bar-count count-badge"
          >{{ messages.length }}</span>
        </span>
        <span v-if="!expanded" class="scheduled-bar-preview">{{ headLabel }}</span>
        <ChevronDown class="scheduled-bar-chevron" :size="14" />
      </button>
    </div>

    <ul v-if="expanded" class="scheduled-bar-list">
      <li v-for="msg in sorted" :key="msg.id" class="scheduled-bar-item">
        <!-- The text itself opens the editor: the whole row is the thing being
             edited, and hunting for a small button is the interaction the
             queued bar already avoids. -->
        <button
          class="scheduled-bar-text"
          type="button"
          :title="t('chat.schedule.editHint')"
          @click="emit('edit', msg.id)"
        >{{ msg.text || t('chat.schedule.attachmentOnly') }}</button>

        <div v-if="msg.files && msg.files.length" class="scheduled-bar-files">
          <QuoteCard
            v-for="(q, qi) in quoteFiles(msg)"
            :key="q.id || ('q' + qi)"
            :quote="fromFileEntry(normalizeFileEntry(q))"
          />
          <AttachmentTags :files="plainFiles(msg)" readonly />
        </div>

        <div class="scheduled-bar-actions">
          <button
            type="button"
            class="scheduled-bar-action"
            :disabled="busy"
            @click="startEdit(msg, $event)"
          >
            {{ t('chat.schedule.changeTime') }}
          </button>
          <button
            type="button"
            class="scheduled-bar-action"
            data-action="scheduled-edit"
            :disabled="busy"
            :title="t('chat.schedule.editHint')"
            @click="emit('edit', msg.id)"
          >
            <Pencil :size="11" />
            {{ t('chat.schedule.edit') }}
          </button>
          <button
            class="scheduled-bar-remove"
            type="button"
            :disabled="busy"
            :title="t('chat.schedule.cancelSend')"
            @click="emit('cancel', msg.id)"
          >×</button>
        </div>
      </li>
    </ul>

    <!-- The same picker the composer uses, anchored to the row's button. One
         component means "改时间" and "定时发送" cannot drift apart. -->
    <ScheduleSendPopover
      v-model:show="editOpen"
      :target-element="editAnchor"
      :initial="editInitial"
      @confirm="onEditConfirm"
    />
  </div>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, Clock, Pencil } from 'lucide-vue-next'
import ScheduleSendPopover from './ScheduleSendPopover.vue'
import AttachmentTags from './AttachmentTags.vue'
import QuoteCard from './QuoteCard.vue'
import { formatDateTimeWithYear } from '@/utils/format'
import { isQuoteEntry, normalizeFileEntry } from '@/utils/fileAttachmentUtils'
import { fromFileEntry } from '@/utils/quoteItem'

const props = defineProps({
  messages: { type: Array, default: () => [] },
  busy: Boolean,
})
const emit = defineEmits(['cancel', 'reschedule', 'edit'])

const { t } = useI18n()

const expanded = ref(false)
const editOpen = ref(false)
const editingMsg = ref(null)
const editAnchor = ref(null)
const editInitial = ref(null)

/** Oldest first: the next one to go out is the one you most likely want. */
const sorted = computed(() =>
  [...props.messages].sort((a, b) => new Date(a.sendAt).getTime() - new Date(b.sendAt).getTime()),
)

const headLabel = computed(() => {
  const head = sorted.value[0]
  if (!head) return ''
  return `${formatDateTimeWithYear(head.sendAt)} · ${head.text || t('chat.schedule.attachmentOnly')}`
})

function quoteFiles(msg) {
  return (msg.files || []).filter((f) => isQuoteEntry(f))
}

function plainFiles(msg) {
  return (msg.files || []).filter((f) => !isQuoteEntry(f))
}

const UNIT_MS = [
  { unit: 'day', ms: 24 * 60 * 60 * 1000 },
  { unit: 'hour', ms: 60 * 60 * 1000 },
  { unit: 'minute', ms: 60 * 1000 },
]

const pad = (n) => String(n).padStart(2, '0')

function toInputValue(date) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
    + `T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

/**
 * What the picker should open with.
 *
 * The delay the message was created with is `sendAt - createdAt`, which is what
 * the user typed the first time — reopening on "30 分钟" is what makes a small
 * adjustment a single edit instead of retyping the whole thing. When that
 * difference does not divide evenly by a day/hour/minute (the message was set
 * to an absolute time), fall back to that exact time so the picker does not
 * show something like "4640 分钟".
 */
function initialFor(msg) {
  const send = new Date(msg.sendAt).getTime()
  const created = msg.createdAt ? new Date(msg.createdAt).getTime() : NaN
  const total = send - created
  if (Number.isFinite(total) && total >= 60 * 1000) {
    for (const u of UNIT_MS) {
      if (total % u.ms === 0) {
        return { mode: 'relative', amount: String(total / u.ms), unit: u.unit }
      }
    }
  }
  return { mode: 'absolute', absolute: toInputValue(new Date(send)) }
}

function startEdit(msg, event) {
  editingMsg.value = msg
  editAnchor.value = event?.currentTarget || null
  editInitial.value = initialFor(msg)
  editOpen.value = true
}

function onEditConfirm(sendAtISO) {
  const msg = editingMsg.value
  editOpen.value = false
  if (msg) emit('reschedule', msg.id, sendAtISO)
  editingMsg.value = null
}

// A cancelled/rescheduled row can disappear while the picker is open; closing
// it then keeps the panel from editing a row that is no longer there.
watch(() => props.messages, (list) => {
  if (!editOpen.value || !editingMsg.value) return
  if (!list.some((m) => m.id === editingMsg.value.id)) {
    editOpen.value = false
    editingMsg.value = null
  }
})
</script>

<style scoped>
/* Geometry is copied from .queued-bar verbatim — same gutter, radius and
   rhythm — because the two cards stack above the input and must read as one
   column. The only intentional difference is the border colour token fallback. */
.scheduled-bar {
  flex-shrink: 0;
  /* This card sits directly under the transcript (the queued bar, when it is
     there, sits below it), so it needs a top inset of its own — the queued bar
     never shows one because a scheduled bar is usually above it. */
  margin: var(--space-2) var(--chat-content-card-gutter) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
  background: var(--bg-secondary);
  overflow: hidden;
}

.scheduled-bar-banner {
  display: flex;
  align-items: center;
}

.scheduled-bar-header {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-2) var(--space-5);
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  text-align: left;
  font-size: var(--font-size-sm);
}

.scheduled-bar-icon {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.scheduled-bar-status {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  text-align: left;
}

.scheduled-bar-title {
  white-space: nowrap;
}

.scheduled-bar-count {
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-weight: var(--font-weight-semibold);
}

.scheduled-bar-preview {
  flex: 1;
  min-width: 0;
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  text-align: left;
}

.scheduled-bar-chevron {
  transition: transform var(--duration-base);
  flex-shrink: 0;
  margin-left: auto;
}

.scheduled-bar.expanded .scheduled-bar-chevron {
  transform: rotate(180deg);
}

.scheduled-bar-list {
  list-style: none;
  margin: 0;
  padding: 0 var(--space-5) var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-height: min(40vh, calc(240 * var(--dp)));
  overflow-y: auto;
}

.scheduled-bar-item {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.08));
}

/* The row text is a <button> so clicking it opens the editor, but it must read
   as plain text: no chrome, no padding, the same wrapping rules as a queued
   row. */
.scheduled-bar-text {
  display: block;
  width: 100%;
  padding: 0;
  background: none;
  border: none;
  cursor: pointer;
  text-align: left;
  font-family: inherit;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  line-height: var(--line-height-snug);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.scheduled-bar-files {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1);
  margin-top: var(--space-1);
  min-width: 0;
}

.scheduled-bar-files :deep(.chat-attachment-tags) {
  flex: 1 1 auto;
  min-width: 0;
  padding: 0;
  gap: var(--space-2);
}

.scheduled-bar-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.scheduled-bar-action {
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

.scheduled-bar-action:disabled,
.scheduled-bar-remove:disabled {
  opacity: var(--opacity-muted);
  cursor: default;
}

@media (hover: hover) {
  .scheduled-bar-action:not(:disabled):hover {
    background: rgba(127, 127, 127, 0.28);
  }
}

.scheduled-bar-remove {
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  padding: 0 var(--space-1);
  font-size: var(--font-size-md);
  line-height: 1;
  transition: color var(--duration-base);
  margin-left: auto;
}

@media (hover: hover) {
  .scheduled-bar-remove:not(:disabled):hover {
    color: var(--text-primary);
  }
}
</style>
