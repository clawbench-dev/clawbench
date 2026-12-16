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
 * 两个状态共用一条，**分母永远是数据库总量**（已整理 + 待整理）：
 *  - 没跑：`improved / (improved + pending)`，文字「已整理 12 / 20」。
 *  - 跑着：同样显示「已整理 x / y」的总账（`improved` 是服务端现查的，
 *    已含本轮做完的），下面那行补一句「本轮 3 / 20」——用户要的是
 *    「总量永远在这」，本轮数字是补充信息，不是主数字。刷新前后数字不跳。
 * 下面那行永远回答「还有几个待整理」——那是用户最想知道的。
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

const value = computed(() => {
  // 跑着的时候也显示「已整理 x / y」的总账，而不是「本轮 3 / 20」——用户要的
  // 是「数据库总量永远在这」，本轮数字放到下面的提示行里。
  return t('selfImprove.progress.ratio', { done: done.value, total: total.value })
})

const hint = computed(() => {
  const parts: string[] = []
  if (pass.value) {
    parts.push(t('selfImprove.progress.passLine', { done: pass.value.done, total: pass.value.total }))
  }
  if (props.pending > 0) {
    parts.push(t('selfImprove.progress.remaining', { n: props.pending }))
  } else if (!pass.value && props.improved > 0) {
    parts.push(t('selfImprove.progress.allDone'))
  }
  return parts.join(' · ')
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
