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
