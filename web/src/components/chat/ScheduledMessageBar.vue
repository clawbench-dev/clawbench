<template>
  <div v-if="messages.length > 0" class="scheduled-bar" :class="{ expanded }">
    <!-- Deliberately NOT the queued bar: "waiting in the queue" and "waiting for
         a clock time" look alike at a glance but mean opposite things (one is
         about to run, the other may be hours away). The clock icon plus the
         explicit send time is what keeps them apart. -->
    <div class="scheduled-bar-banner">
      <button
        class="scheduled-bar-header"
        type="button"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <Clock class="scheduled-bar-icon" :size="13" />
        <span class="scheduled-bar-title">{{ t('chat.schedule.barTitle') }}</span>
        <span v-if="expanded || messages.length > 1" class="count-badge scheduled-bar-count">{{ messages.length }}</span>
        <span v-if="!expanded" class="scheduled-bar-preview">{{ headLabel }}</span>
        <ChevronDown class="scheduled-bar-chevron" :size="14" />
      </button>
    </div>

    <ul v-if="expanded" class="scheduled-bar-list">
      <li v-for="msg in sorted" :key="msg.id" class="scheduled-bar-item">
        <div class="scheduled-item-time">
          <Clock :size="11" />
          <span>{{ formatDateTimeWithYear(msg.sendAt) }}</span>
        </div>
        <div class="scheduled-item-text">{{ msg.text || t('chat.schedule.attachmentOnly') }}</div>
        <!-- Attachments are stored with the message and sent with it; showing
             the count is what stops "did my file survive until 12:30?" from
             becoming a guess. -->
        <div v-if="msg.files && msg.files.length" class="scheduled-item-files">
          {{ t('chat.schedule.fileCount', { n: msg.files.length }) }}
        </div>

        <div class="scheduled-item-actions">
          <button type="button" class="scheduled-action" :disabled="busy" @click="startEdit(msg, $event)">
            {{ t('chat.schedule.changeTime') }}
          </button>
          <button type="button" class="scheduled-action danger" :disabled="busy" @click="emit('cancel', msg.id)">
            {{ t('chat.schedule.cancelSend') }}
          </button>
        </div>
      </li>
    </ul>
    <button v-if="expanded" type="button" class="scheduled-bar-all" @click="emit('open-all')">
      {{ t('chat.schedule.viewAll') }}
    </button>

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
import { ChevronDown, Clock } from 'lucide-vue-next'
import { formatDateTimeWithYear } from '@/utils/format'
import ScheduleSendPopover from './ScheduleSendPopover.vue'

const props = defineProps({
  messages: { type: Array, default: () => [] },
  busy: Boolean,
})

const emit = defineEmits(['cancel', 'reschedule', 'open-all'])

const { t } = useI18n()

const expanded = ref(false)
const editOpen = ref(false)
const editAnchor = ref(null)
const editInitial = ref(null)
const editingMsg = ref(null)

const sorted = computed(() => [...props.messages].sort(
  (a, b) => new Date(a.sendAt).getTime() - new Date(b.sendAt).getTime(),
))

/** Collapsed summary: the time of the next message to go out. */
const headLabel = computed(() => {
  const next = sorted.value[0]
  if (!next) return ''
  return `${formatDateTimeWithYear(next.sendAt)} · ${next.text || t('chat.schedule.attachmentOnly')}`
})

const pad = n => String(n).padStart(2, '0')
function toInputValue(date) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
    + `T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

const UNIT_MS = [
  { unit: 'day', ms: 24 * 60 * 60 * 1000 },
  { unit: 'hour', ms: 60 * 60 * 1000 },
  { unit: 'minute', ms: 60 * 1000 },
]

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
  if (!list.some(m => m.id === editingMsg.value.id)) {
    editOpen.value = false
    editingMsg.value = null
  }
})
</script>

<style scoped>
.scheduled-bar {
  margin: 0 var(--space-4) var(--space-2);
  border-radius: var(--radius-lg);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.18));
  overflow: hidden;
}

.scheduled-bar-banner {
  display: flex;
  align-items: stretch;
}

.scheduled-bar-header {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  text-align: left;
}

.scheduled-bar-icon {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.scheduled-bar-title {
  flex-shrink: 0;
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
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
  flex-shrink: 0;
  margin-left: auto;
  transition: transform var(--duration-base);
}

.scheduled-bar.expanded .scheduled-bar-chevron {
  transform: rotate(180deg);
}

.scheduled-bar-list {
  list-style: none;
  margin: 0;
  padding: 0 var(--space-4) var(--space-3);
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

/* Cross-session entry point. Kept OUTSIDE the bounded list so it stays visible
   when the list is scrolled to its cap. */
.scheduled-bar-all {
  display: block;
  width: 100%;
  padding: var(--space-2) var(--space-4) var(--space-3);
  background: none;
  border: none;
  cursor: pointer;
  color: var(--accent-color, #0066cc);
  font-size: var(--font-size-xs);
  text-align: left;
}

.scheduled-item-time {
  display: flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.scheduled-item-text {
  margin-top: var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  line-height: var(--line-height-snug);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.scheduled-item-files {
  margin-top: calc(2 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.scheduled-item-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.scheduled-action {
  border: none;
  cursor: pointer;
  padding: 1px calc(7 * var(--dp));
  border-radius: var(--radius-full);
  background: rgba(127, 127, 127, 0.16);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-relaxed);
  transition: background var(--duration-base), color var(--duration-base);
}

.scheduled-action.primary {
  background: var(--accent-color, #0066cc);
  color: #fff;
}

.scheduled-action.danger {
  color: #e08a8a;
}

.scheduled-action:disabled {
  opacity: var(--opacity-muted);
  cursor: default;
}

@media (hover: hover) {
  .scheduled-action:not(:disabled):hover {
    background: rgba(127, 127, 127, 0.28);
  }
  .scheduled-action.primary:not(:disabled):hover {
    filter: brightness(1.08);
  }
}
</style>
