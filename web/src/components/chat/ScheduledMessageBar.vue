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

        <div v-if="editingId === msg.id" class="scheduled-edit">
          <input
            v-model="editValue"
            type="datetime-local"
            class="scheduled-edit-input"
            :min="minValue"
            :max="maxValue"
          />
          <button type="button" class="scheduled-action primary" :disabled="busy" @click="saveEdit(msg)">
            {{ t('chat.schedule.save') }}
          </button>
          <button type="button" class="scheduled-action" @click="editingId = null">
            {{ t('common.cancel') }}
          </button>
          <div v-if="editError" class="scheduled-edit-error">{{ editError }}</div>
        </div>
        <div v-else class="scheduled-item-actions">
          <button type="button" class="scheduled-action" :disabled="busy" @click="startEdit(msg)">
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
  </div>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, Clock } from 'lucide-vue-next'
import { formatDateTimeWithYear } from '@/utils/format'

const props = defineProps({
  messages: { type: Array, default: () => [] },
  busy: Boolean,
})

const emit = defineEmits(['cancel', 'reschedule', 'open-all'])

const { t } = useI18n()

const expanded = ref(false)
const editingId = ref(null)
const editValue = ref('')
const editError = ref('')

const MAX_LEAD_MS = 31 * 24 * 60 * 60 * 1000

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
const minValue = computed(() => toInputValue(new Date(Date.now() + 60 * 1000)))
const maxValue = computed(() => toInputValue(new Date(Date.now() + MAX_LEAD_MS)))

function startEdit(msg) {
  editingId.value = msg.id
  editValue.value = toInputValue(new Date(msg.sendAt))
  editError.value = ''
}

function saveEdit(msg) {
  editError.value = ''
  if (!editValue.value) {
    editError.value = t('chat.schedule.invalid')
    return
  }
  const picked = new Date(editValue.value)
  if (!Number.isFinite(picked.getTime())) {
    editError.value = t('chat.schedule.invalid')
    return
  }
  // A silent return here would look like the save button does nothing.
  if (picked.getTime() < Date.now() - 60 * 1000) {
    editError.value = t('chat.schedule.inPast')
    return
  }
  if (picked.getTime() > Date.now() + MAX_LEAD_MS) {
    editError.value = t('chat.schedule.tooFar')
    return
  }
  emit('reschedule', msg.id, picked.toISOString())
  editingId.value = null
}

// A cancelled/rescheduled row can disappear while its inline editor is open;
// dropping the editor then keeps the list from rendering an editor for a row
// that is no longer there.
watch(() => props.messages, (list) => {
  if (editingId.value === null) return
  if (!list.some(m => m.id === editingId.value)) editingId.value = null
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

.scheduled-edit-error {
  flex-basis: 100%;
  font-size: var(--font-size-xs);
  color: #e08a8a;
}

.scheduled-item-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.scheduled-edit {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
}

.scheduled-edit-input {
  flex: 1 1 auto;
  min-width: 0;
  padding: calc(4 * var(--dp)) var(--space-2);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.28));
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-family: inherit;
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
