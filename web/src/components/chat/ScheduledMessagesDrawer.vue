<template>
  <ModalDialog
    :open="open"
    :title="t('chat.schedule.allTitle')"
    size="narrow"
    @close="emit('close')"
  >
    <div class="scheduled-all">
      <div v-if="loading" class="scheduled-all-empty">
        <LoadingIndicator size="sm" inline />
      </div>
      <div v-else-if="items.length === 0" class="scheduled-all-empty">
        {{ t('chat.schedule.allEmpty') }}
      </div>
      <ul v-else class="scheduled-all-list">
        <li v-for="msg in items" :key="msg.id" class="scheduled-all-item" :class="{ finished: msg.status !== 'pending' }">
          <div class="scheduled-all-head">
            <button
              v-if="msg.sessionTitle"
              type="button"
              class="scheduled-all-session"
              :title="t('chat.schedule.openSession')"
              @click="emit('jump', msg.sessionId)"
            >
              {{ msg.sessionTitle }}
            </button>
            <span class="scheduled-all-time">
              <Clock :size="11" />
              {{ formatDateTimeWithYear(msg.sendAt) }}
            </span>
            <span v-if="msg.status !== 'pending'" class="scheduled-all-status">{{ statusLabel(msg) }}</span>
          </div>
          <div class="scheduled-all-text">{{ msg.text || t('chat.schedule.attachmentOnly') }}</div>
          <div v-if="msg.status === 'pending'" class="scheduled-all-actions">
            <button type="button" class="scheduled-all-btn" :disabled="busyId === msg.id" @click="cancel(msg)">
              {{ t('chat.schedule.cancelSend') }}
            </button>
          </div>
        </li>
      </ul>
    </div>
    <template #footer>
      <button class="fbtn" type="button" @click="emit('close')">{{ t('common.close') }}</button>
    </template>
  </ModalDialog>
</template>

<script setup>
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { apiDelete, apiGet } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { formatDateTimeWithYear } from '@/utils/format'
import { useToast } from '@/composables/useToast'

const props = defineProps({
  open: Boolean,
})

const emit = defineEmits(['close', 'jump', 'changed'])

const { t } = useI18n()
const toast = useToast()
const TAG = 'scheduled'

const items = ref([])
const loading = ref(false)
const busyId = ref(0)

async function load() {
  loading.value = true
  try {
    const data = await apiGet('/api/ai/scheduled?all=1')
    items.value = data.items ?? []
  } catch (err) {
    appLog.w(TAG, 'load all failed', err)
  } finally {
    loading.value = false
  }
}

async function cancel(msg) {
  busyId.value = msg.id
  try {
    await apiDelete(`/api/ai/scheduled?session_id=${encodeURIComponent(msg.sessionId)}&id=${msg.id}`)
    emit('changed', msg.sessionId)
    await load()
  } catch (err) {
    // 409 = already sent/cancelled; reload so the row shows the truth instead of
    // leaving a stale "pending" entry the user keeps trying to cancel.
    appLog.w(TAG, 'cancel failed', err)
    toast.show(t('chat.schedule.cancelFailed'), { icon: 'warning', type: 'info' })
    await load()
  } finally {
    busyId.value = 0
  }
}

function statusLabel(msg) {
  switch (msg.error) {
    case 'cancelled_by_user': return t('chat.schedule.stateCancelled')
    case 'session_missing': return t('chat.schedule.stateSessionMissing')
    case 'session_archived': return t('chat.schedule.stateSessionArchived')
    case 'expired': return t('chat.schedule.stateExpired')
    case 'deliver_failed': return t('chat.schedule.stateFailed')
    default: return msg.status === 'sent' ? t('chat.schedule.stateSent') : t('chat.schedule.stateFailed')
  }
}

watch(() => props.open, (open) => {
  if (open) void load()
})
</script>

<style scoped>
.scheduled-all {
  /* ModalDialog's body has no inset of its own — every consumer adds one. */
  padding: var(--space-4) var(--space-5);
}

.scheduled-all-empty {
  display: flex;
  justify-content: center;
  padding: var(--space-6) 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.scheduled-all-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-height: min(60vh, calc(420 * var(--dp)));
  overflow-y: auto;
}

.scheduled-all-item {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.08));
}

.scheduled-all-item.finished {
  opacity: var(--opacity-muted);
}

.scheduled-all-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.scheduled-all-session {
  border: none;
  background: none;
  padding: 0;
  cursor: pointer;
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  max-width: 60%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.scheduled-all-time {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.scheduled-all-status {
  margin-left: auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.scheduled-all-text {
  margin-top: var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  line-height: var(--line-height-snug);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.scheduled-all-actions {
  display: flex;
  justify-content: flex-end;
  margin-top: var(--space-1);
}

.scheduled-all-btn {
  border: none;
  cursor: pointer;
  padding: 1px calc(7 * var(--dp));
  border-radius: var(--radius-full);
  background: rgba(127, 127, 127, 0.16);
  color: #e08a8a;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-relaxed);
}

.scheduled-all-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: default;
}
</style>
