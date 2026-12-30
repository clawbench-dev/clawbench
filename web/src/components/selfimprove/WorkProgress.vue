<template>
  <!-- 整理进度（header 里的紧凑版）：数字 + 一小段细条。
       header 只有 36dp 高，放不下原来那张卡片和整行说明，所以这里只留
       「已整理 x / y」和一根短条；完整说明（正在整理 / 全部整理完了）
       放进悬停提示。本轮细节仍在正文里（SelfImprovePanel 的那行）。 -->
  <span
    v-if="visible"
    class="si-progress"
    data-work-progress
    role="progressbar"
    aria-valuemin="0"
    aria-valuemax="100"
    :aria-valuenow="percent"
    :aria-label="label"
    v-tip
    :title="tip"
  >
    <span v-if="pass" class="si-progress__dot" aria-hidden="true"></span>
    <span class="si-progress__value">{{ value }}</span>
    <span class="si-progress__track" aria-hidden="true">
      <span class="si-progress__fill" :style="{ width: percent + '%' }"></span>
    </span>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

/**
 * 整理进度（header 紧凑版）。
 *
 * 两个状态共用一条，**分母永远是数据库总量**（已整理 + 待整理）：
 *  - 没跑：`improved / (improved + pending)`，显示「已整理 12 / 20」。
 *  - 跑着：同样显示总量账（`improved` 是服务端现查的，已含本轮做完的），
 *    数字前面多一个呼吸小圆点。
 * 计数读不到（countsKnown=false）就整块不画：显示一个 0 会被读成
 * 「已经没什么要整理的了」，比不显示更糟。
 */
const props = defineProps<{
  /** 还有多少条待整理（服务端不受「每晚最多处理几个」限制） */
  pending: number
  /** 已经整理过多少条 */
  improved: number
  /** 服务端是否真的读到了这两个数 */
  countsKnown: boolean
  /** 正在跑的这一轮；空闲时为 null */
  progress: { total: number; done: number } | null
}>()

const { t } = useI18n()

/** 这一轮有没有东西可画（total 为 0 的「跑着」等于没进度可讲）。 */
const pass = computed(() => (props.progress && props.progress.total > 0 ? props.progress : null))
/** 一共多少条已归档会话：已整理 + 待整理。**这是数据库的总量，刷新前后都不变。** */
const total = computed(() => props.improved + props.pending)

const visible = computed(() => props.countsKnown && (total.value > 0 || !!pass.value))

/**
 * 进度条的分子直接用服务端的 `improved`：它每次都是现查数据库，已经包含
 * 这一轮刚做完的会话（每处理完一个就写账本行）。所以**不能**再加
 * `pass.done` —— 那会把同一个会话算两遍，界面出现「已整理 21 / 20」。
 */
const done = computed(() => props.improved)
const percent = computed(() => {
  if (total.value <= 0) return 0
  return Math.min(100, Math.round((done.value / total.value) * 100))
})

const label = computed(() => {
  if (pass.value) return t('selfImprove.progress.running')
  return t('selfImprove.progress.label')
})

const value = computed(() => t('selfImprove.progress.ratio', { done: done.value, total: total.value }))

/** 悬停提示：完整的一句话（header 里只放得下数字，说明搬到这里）。 */
const tip = computed(() => {
  const parts = [label.value, value.value]
  if (!pass.value && props.pending === 0 && props.improved > 0) {
    parts.push(t('selfImprove.progress.allDone'))
  }
  return parts.join(' · ')
})
</script>

<style scoped>
.si-progress {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: nowrap;
  cursor: default;
}

.si-progress__value {
  font-variant-numeric: tabular-nums;
}

/* 跑着的时候数字前面亮一个呼吸小圆点，表明这一轮在动。 */
.si-progress__dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--accent-color);
  flex-shrink: 0;
  animation: si-progress-breathe 1.2s ease-in-out infinite;
}

@keyframes si-progress-breathe {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

@media (prefers-reduced-motion: reduce) {
  .si-progress__dot { animation: none; opacity: 1; }
}

/* 轨道用「文字色混进底色」而不是 --bg-tertiary：36 套主题里有 15 套
   secondary↔tertiary 差不到 1.12，那样整条轨道会直接看不见。 */
.si-progress__track {
  width: calc(48 * var(--dp));
  height: calc(4 * var(--dp));
  border-radius: var(--radius-full);
  background: color-mix(in srgb, var(--text-primary) 14%, transparent);
  overflow: hidden;
  flex-shrink: 0;
}

.si-progress__fill {
  display: block;
  height: 100%;
  border-radius: var(--radius-full);
  background: var(--accent-color);
  transition: width var(--duration-base) ease;
}
</style>
