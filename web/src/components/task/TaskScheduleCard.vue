<template>
  <div class="overview-card">
    <h3 class="card-title">
      <CalendarClock class="card-icon" :size="14" />
      {{ t('task.overview.schedule') }}
    </h3>
    <div class="overview-row">
      <span class="overview-value font-mono">{{ cronExpr }}</span>
      <span class="overview-subtext">{{ humanizeCron(cronExpr) }}</span>
    </div>
    <div class="overview-divider"></div>
    <div class="overview-row">
      <span class="overview-label">{{ t('chat.contentBlocks.repeat') }}</span>
      <span class="overview-value">{{ repeatLabel(repeatMode, maxRuns) }}</span>
    </div>
    <div v-if="runCount > 0" class="overview-row">
      <span class="overview-label">{{ t('chat.contentBlocks.statusExecutions', { count: runCount }) }}</span>
    </div>
    <div v-if="nextRunAt" class="overview-row highlight">
      <span class="overview-label">{{ t('chat.contentBlocks.nextRun') }}</span>
      <span class="overview-value">{{ formatDateTimeWithYear(nextRunAt) }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { CalendarClock } from 'lucide-vue-next'
import { humanizeCron, repeatLabel, formatDateTimeWithYear } from '@/utils/format'
import '@/assets/task-overview-card.css'

const { t } = useI18n()

const props = defineProps<{
  task: Record<string, unknown>
}>()

const cronExpr = computed(() => (props.task.cronExpr as string) || '')
const repeatMode = computed(() => (props.task.repeatMode as string) || 'unlimited')
const maxRuns = computed(() => (props.task.maxRuns as number) || 0)
const runCount = computed(() => (props.task.runCount as number) || 0)
const nextRunAt = computed(() => props.task.nextRunAt as string | undefined)
</script>

<style scoped>
/* Card chrome (.overview-card / .card-title / .card-icon) is global — see
   assets/task-overview-card.css. Only this card's own rows live here. */
.overview-divider {
  height: 1px;
  background: var(--border-color, #e5e5e5);
  margin: var(--space-1) 0;
}
.overview-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
}
.overview-row.highlight {
  background: rgba(0, 102, 204, 0.05);
  padding: var(--space-3);
  border-radius: var(--radius-sm, 6px);
  margin: calc(-2 * var(--dp)) calc(-6 * var(--dp));
}
.overview-row.highlight .overview-value {
  color: var(--accent-color, #0066cc);
  font-weight: var(--font-weight-medium);
}
.overview-label {
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #666);
  flex-shrink: 0;
}
.overview-value {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  text-align: right;
  overflow-wrap: break-word;
}
.overview-value.font-mono {
  font-family: var(--font-mono);
  background: var(--bg-primary, #fff);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-color, #e5e5e5);
  font-size: var(--font-size-sm);
}
.overview-subtext {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
}
</style>
