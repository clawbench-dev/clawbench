<template>
  <!-- 整理进度：一共多少个已归档会话、已经整理了几个、还剩几个。
       位置在「上次整理」那行下面、两个页签上面——它是「这一摊事做到哪了」
       的总结，不是某一条记忆/技能的内容，所以不能塞进两个页签里的任一个。 -->
  <div v-if="visible" class="si-progress" data-work-progress>
    <div class="si-progress__head">
      <span class="si-progress__label">{{ label }}</span>
      <span class="si-progress__value">{{ value }}</span>
    </div>
    <div
      class="si-progress__track"
      role="progressbar"
      aria-valuemin="0"
      aria-valuemax="100"
      :aria-valuenow="percent"
      :aria-label="label"
    >
      <div class="si-progress__fill" :style="{ width: percent + '%' }"></div>
    </div>
    <p v-if="hint" class="si-progress__hint">{{ hint }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

/**
 * 整理进度条。
 *
 * 两个状态共用一条：**正在跑的那一轮** 与 **积压的整体进度**。
 *  - 跑着：`progress.total` 是这一轮挑了几条，`done` 是已做完几条；
 *    文字用「正在整理 3 / 12」，条走的是这一轮的百分比。
 *  - 没跑：`improved / (improved + pending)` 是「一共多少已归档会话里
 *    已经整理了多少」，文字用「已整理 12 / 20」。
 * 不管哪个状态，下面那行永远回答「还有几个待整理」——那是用户最想知道的。
 *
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
/** 一共多少条已归档会话：已整理 + 待整理。 */
const total = computed(() => props.improved + props.pending)

const visible = computed(() => props.countsKnown && (total.value > 0 || !!pass.value))

const label = computed(() => {
  if (pass.value) {
    return t('selfImprove.progress.running', { done: pass.value.done, total: pass.value.total })
  }
  return t('selfImprove.progress.label')
})

const value = computed(() => {
  if (pass.value) return `${percent.value}%`
  return t('selfImprove.progress.ratio', { done: props.improved, total: total.value })
})

const percent = computed(() => {
  if (pass.value) {
    return Math.min(100, Math.round((pass.value.done / pass.value.total) * 100))
  }
  if (total.value <= 0) return 0
  return Math.min(100, Math.round((props.improved / total.value) * 100))
})

const hint = computed(() => {
  if (props.pending > 0) {
    return t('selfImprove.progress.remaining', { n: props.pending })
  }
  if (props.improved > 0) return t('selfImprove.progress.allDone')
  return ''
})
</script>

<style scoped>
.si-progress {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
}

.si-progress__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.si-progress__label {
  min-width: 0;
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.si-progress__value {
  flex-shrink: 0;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}

/* 轨道用「文字色混进底色」而不是 --bg-tertiary：36 套主题里有 15 套
   secondary↔tertiary 差不到 1.12，那样整条轨道会直接看不见。 */
.si-progress__track {
  height: calc(6 * var(--dp));
  border-radius: var(--radius-full);
  background: color-mix(in srgb, var(--text-primary) 14%, transparent);
  overflow: hidden;
}

.si-progress__fill {
  height: 100%;
  border-radius: var(--radius-full);
  background: var(--accent-color);
  transition: width var(--duration-base) ease;
}

.si-progress__hint {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
</style>
