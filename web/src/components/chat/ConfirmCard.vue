<template>
  <div class="confirm-card">
    <p v-if="card.detail" class="confirm-card__detail">{{ card.detail }}</p>
    <div v-if="remaining >= 0" class="confirm-card__meta">
      <span class="confirm-card__chip" :class="{ 'confirm-card__chip--expired': remaining === 0 }">
        <Clock :size="11" />
        {{ remaining > 0 ? t('cardConfirm.countdown', { seconds: remaining }) : t('cardConfirm.expired') }}
      </span>
      <span class="confirm-card__warn">{{ t('cardConfirm.irreversible') }}</span>
    </div>
    <div class="confirm-card__actions">
      <button
        v-for="opt in options"
        :key="opt.id"
        type="button"
        class="fbtn confirm-card__option"
        :class="optionClass(opt)"
        :disabled="busy || expired"
        @click="choose(opt.id)"
      >{{ opt.label }}</button>
    </div>
    <div v-if="error" class="confirm-card__error">{{ error }}</div>
  </div>
</template>

<script setup lang="ts">
/**
 * 需确认卡的正文：一句「动的是谁」、倒计时与选项按钮。
 *
 * 由 CardDialogOverlay 在所属会话的聊天面板里画出（dialog 呈现）；选项来自卡
 * 片数据（确认卡的选项 id 是不透明令牌，答回来时原样交回服务端）。过期由服务端
 * 决定——倒计时归零只让按钮失效，真正的过期是 card_update 事件。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock } from 'lucide-vue-next'
import type { PendingCard, PendingCardOption } from '@/composables/useCardPending'

const props = defineProps<{
  card: PendingCard
  /** 提交答案；抛出带 status 的错误表示失败（409 = 已被别人答了 / 已过期）。 */
  onAnswer?: (answers: Array<{ id: string; selected: string[]; custom?: string }>) => Promise<void>
}>()

const { t } = useI18n()
const busy = ref(false)
const error = ref('')

const options = computed<PendingCardOption[]>(() => {
  const raw = props.card?.data?.options
  if (!Array.isArray(raw)) return []
  return (raw as Array<Record<string, unknown>>)
    .map((o) => ({
      id: String(o.id || ''),
      label: String(o.label || o.id || ''),
      kind: typeof o.kind === 'string' ? o.kind : '',
    }))
    .filter((o) => o.id !== '')
})

/** 剩余秒数；-1 表示没有过期时间（不显示倒计时）。 */
const remaining = ref(-1)
const expired = computed(() => remaining.value === 0)
let ticker: ReturnType<typeof setInterval> | null = null

function stopTicker() {
  if (ticker) {
    clearInterval(ticker)
    ticker = null
  }
}

function tick() {
  const at = Number(props.card?.expiresAt || 0)
  if (!at) {
    remaining.value = -1
    stopTicker()
    return
  }
  const ms = at - Date.now()
  remaining.value = ms > 0 ? Math.ceil(ms / 1000) : 0
  if (remaining.value <= 0) stopTicker()
}

watch(() => props.card?.cardId, () => {
  stopTicker()
  error.value = ''
  busy.value = false
  tick()
  if (remaining.value > 0) ticker = setInterval(tick, 500)
}, { immediate: true })

onBeforeUnmount(stopTicker)

function optionClass(opt: PendingCardOption): string {
  if (opt.kind === 'allow_once' || opt.kind === 'allow_always') return 'fbtn-primary'
  return ''
}

async function choose(optionId: string): Promise<void> {
  if (busy.value || expired.value) return
  busy.value = true
  error.value = ''
  try {
    await props.onAnswer?.([{ id: 'decision', selected: [optionId] }])
  } catch (err) {
    const status = (err as { status?: number })?.status
    if (status !== 409) error.value = t('cardConfirm.notDelivered')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.confirm-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3, 10px);
  min-width: 0;
}

.confirm-card__detail {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.confirm-card__meta {
  display: flex;
  align-items: center;
  gap: var(--space-2, 8px);
  flex-wrap: wrap;
  font-size: var(--font-size-sm, 0.875rem);
}

.confirm-card__chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--accent-color, #3b82f6) 12%, transparent);
}

.confirm-card__chip--expired {
  background: color-mix(in srgb, var(--color-danger, #dc2626) 14%, transparent);
}

.confirm-card__warn {
  color: var(--text-secondary, inherit);
}

.confirm-card__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2, 8px);
}

.confirm-card__error {
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--color-danger, #dc2626);
}
</style>
