<template>
  <div class="overview-card">
    <h3 class="card-title">
      <Webhook class="card-icon" :size="14" />
      <span class="card-title-text">{{ t('task.webhook.title') }}</span>
    </h3>

    <!-- A paused webhook task answers 409 to every POST: the caller sees an
         error, the task silently stays idle. Say so outright rather than
         leaving the user to wonder why nothing happens. -->
    <div v-if="paused" class="webhook-paused-note">
      <AlertTriangle :size="13" />
      <span>{{ t('task.webhook.pausedNote') }}</span>
    </div>

    <div class="overview-row webhook-url-row">
      <div class="overview-label">{{ t('task.webhook.url') }}</div>
      <div class="overview-value">
        <!-- Every address the server is reachable on (same widget the share
             dialogs use): the browser's own origin is often localhost, which
             the sender cannot reach. -->
        <ShareAddressList v-if="links.length" :links="links" />
        <span v-else class="muted">—</span>
      </div>
    </div>
    <div class="overview-row">
      <div class="overview-label">{{ t('task.webhook.method') }}</div>
      <div class="overview-value">POST</div>
    </div>
    <div class="webhook-card-hint">{{ t('task.webhook.hint') }}</div>
  </div>
</template>

<script setup lang="ts">
/**
 * Overview card for a webhook-triggered task.
 *
 * Separate from the other trigger cards for the same reason they are separate
 * from each other: almost no field is shared. A cron card here would show an
 * empty schedule and "next run: none", neither of which describes the task.
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Webhook } from 'lucide-vue-next'
import ShareAddressList from '@/components/common/ShareAddressList.vue'
import { buildShareLinks, type ShareLink } from '@/composables/useShareLinks'
import '@/assets/task-overview-card.css'

const props = defineProps<{ task: Record<string, unknown> }>()
const { t } = useI18n()

const paused = computed(() => (props.task.status as string) === 'paused')

const links = ref<ShareLink[]>([])

watch(
  () => props.task.webhookToken as string,
  async (token) => {
    if (!token) {
      links.value = []
      return
    }
    links.value = await buildShareLinks(`/api/webhook/tasks/${token}`)
  },
  { immediate: true },
)
</script>

<style scoped>
/* The URL row: the address field must take all the width the label leaves
   over, otherwise the shared `.overview-row` (justify-content: space-between,
   value sized to its content) leaves a dead gap between label and field. The
   label also sits at the top rather than centred, so it stays put when the
   "show all addresses" list expands below the field. */
.webhook-url-row {
  align-items: flex-start;
}
.webhook-url-row .overview-value {
  flex: 1;
  min-width: 0;
  text-align: left;
}

.webhook-card-hint {
  font-size: var(--font-size-xs, 11px);
  line-height: 1.6;
  color: var(--text-hint);
}
.webhook-paused-note {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2, 4px);
  padding: calc(6 * var(--dp)) calc(8 * var(--dp));
  border-radius: var(--radius-md, 6px);
  background: color-mix(in srgb, var(--color-warning, #d97706) 12%, transparent);
  color: var(--text-secondary);
  font-size: var(--font-size-xs, 11px);
  line-height: 1.5;
}
</style>
