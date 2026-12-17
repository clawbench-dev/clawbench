<template>
  <!-- 「上次整理」一行：三种状态分开写，失败必须说出来（设计 7.8）。
       失败时用户会以为「最近没什么可学的」，这比报一个错更糟。 -->
  <div v-if="line" class="si-lastrun" :class="`is-${line.tone}`" :data-last-run-status="line.status">
    <component :is="line.icon" :size="12" />
    <span class="si-lastrun__text">{{ line.text }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { CheckCircle2, AlertCircle, Clock } from 'lucide-vue-next'
import { formatDateTime } from '@/utils/format'
import type { LastRun } from '@/plugins/selfimprove/types'

const props = defineProps<{ run: LastRun }>()
const { t } = useI18n()

interface Line {
  tone: 'ok' | 'error' | 'muted'
  icon: Component
  text: string
  status: string
}

const line = computed<Line | null>(() => {
  const run = props.run
  if (!run || run.status === 'never' || (!run.at && run.status !== 'running')) {
    return { tone: 'muted', icon: Clock, text: t('selfImprove.lastRun.never'), status: 'never' }
  }
  if (run.status === 'running') {
    return { tone: 'muted', icon: Clock, text: t('selfImprove.lastRun.running'), status: 'running' }
  }
  if (run.status === 'failed') {
    return {
      tone: 'error',
      icon: AlertCircle,
      text: t('selfImprove.lastRun.failed', { error: run.error || t('selfImprove.lastRun.unknownError') }),
      status: 'failed',
    }
  }
  // 手动停止：不是失败——已经处理完的保留了进度，剩下的留到下次。要说出来，
  // 但不能红，和失败区分开。
  if (run.stopped) {
    return {
      tone: 'muted',
      icon: Clock,
      text: t('selfImprove.lastRun.stopped', { n: run.sessions ?? 0 }),
      status: 'stopped',
    }
  }
  return {
    tone: 'ok',
    icon: CheckCircle2,
    // 「处理了 N 个归档会话，提出 M 条」(design 10). The session count is
    // absent on records written before the per-session pass; fall back to the
    // old wording rather than printing a fake 0.
    text: typeof run.sessions === 'number'
      ? t('selfImprove.lastRun.done', { n: run.sessions, m: run.suggestions })
      : t('selfImprove.lastRun.ok', { at: formatDateTime(run.at as string), n: run.suggestions }),
    status: 'ok',
  }
})
</script>

<style scoped>
.si-lastrun {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0 var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-lastrun.is-error {
  color: var(--color-red);
}

.si-lastrun__text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
