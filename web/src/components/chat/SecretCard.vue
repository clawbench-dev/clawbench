<template>
  <div class="secret-card">
    <p class="secret-card__intro">{{ t('secretRequest.intro') }}</p>

    <div class="secret-card__row">
      <span class="secret-card__label">{{ t('secretRequest.nameLabel') }}</span>
      <code class="secret-card__name">{{ name }}</code>
    </div>
    <div v-if="description" class="secret-card__row">
      <span class="secret-card__label">{{ t('secretRequest.purposeLabel') }}</span>
      <span class="secret-card__text">{{ description }}</span>
    </div>
    <div v-if="reason" class="secret-card__row">
      <span class="secret-card__label">{{ t('secretRequest.reasonLabel') }}</span>
      <span class="secret-card__text">{{ reason }}</span>
    </div>

    <div class="secret-card__field" :class="{ 'is-invalid': !!error }">
      <label class="secret-card__field-label" :for="inputId">{{ t('secretRequest.valueLabel') }}</label>
      <div class="secret-card__input-row">
        <input
          :id="inputId"
          v-model="value"
          class="secret-card__input"
          :type="showValue ? 'text' : 'password'"
          autocomplete="new-password"
          :placeholder="t('secretRequest.placeholder')"
          :disabled="busy"
          @keydown.enter.prevent="save"
        />
        <button
          type="button"
          class="secret-card__toggle"
          :title="t('secretRequest.toggle')"
          :aria-label="t('secretRequest.toggle')"
          :disabled="busy"
          @click="showValue = !showValue"
        >
          <EyeOff v-if="showValue" :size="14" />
          <Eye v-else :size="14" />
        </button>
      </div>
    </div>

    <div v-if="remaining >= 0" class="secret-card__meta">
      <span class="secret-card__chip" :class="{ 'secret-card__chip--expired': expired }">
        <Clock :size="11" />
        {{ remaining > 0 ? t('secretRequest.countdown', { seconds: remaining }) : t('secretRequest.expired') }}
      </span>
    </div>

    <div v-if="error" class="secret-card__error">{{ error }}</div>

    <!-- 拒绝 / 保存落在弹窗底部 footer 里（由 CardDialogOverlay 传入的 footerEl
         承接）；没有 footerEl（单独挂载卡片）时就地渲染。 -->
    <Teleport :to="footerEl || 'body'" :disabled="!footerEl">
      <div class="secret-card__actions">
        <button type="button" class="fbtn fbtn--lg" :disabled="busy || expired" @click="decline">{{ t('secretRequest.cancel') }}</button>
        <button type="button" class="fbtn fbtn--lg fbtn-primary" :disabled="busy || expired" @click="save">{{ t('secretRequest.save') }}</button>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
/**
 * 凭证卡的正文：一句说明、凭证名、用途、为什么需要、打码输入框与拒绝 / 保存。
 *
 * 由 CardDialogOverlay 在所属会话的聊天面板里画出（`secret` 卡，dialog 呈现）：
 * 不再有「谁要凭证都弹在你面前」的全局弹窗。值只活在输入框里，提交后立即清空，
 * 不落本地存储、不打日志、不进 toast；保存成功时直接写进凭证库。
 *
 * 作答入口是 POST /api/secrets/request/respond（不是 /api/cards/answer）。倒计时
 * 归零只让按钮失效，真正的过期以服务端 card_update 为准。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock, Eye, EyeOff } from 'lucide-vue-next'
import type { PendingCard } from '@/composables/useCardPending'

const props = defineProps<{
  card: PendingCard
  /** 提交答案（save=false 是拒绝）；抛出带 status 的错误表示失败（404 = 已失效）。 */
  onAnswer?: (save: boolean, value: string) => Promise<void>
  /** 弹窗底部栏的挂载点；不传（单独用卡片）时按钮留在卡片里。 */
  footerEl?: HTMLElement | null
}>()

const { t } = useI18n()

const inputId = computed(() => `secret-card-value-${props.card.cardId}`)
const name = computed(() => cardField('name'))
const description = computed(() => cardField('description'))
const reason = computed(() => cardField('reason'))

function cardField(key: string): string {
  const raw = props.card?.data?.[key]
  return typeof raw === 'string' ? raw : ''
}

const value = ref('')
const showValue = ref(false)
const busy = ref(false)
const error = ref('')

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
  value.value = ''
  showValue.value = false
  error.value = ''
  busy.value = false
  tick()
  if (remaining.value > 0) ticker = setInterval(tick, 500)
}, { immediate: true })

onBeforeUnmount(() => {
  stopTicker()
  // 卡片离开时把值一起丢掉（只剩组件内存里的这一份）。
  value.value = ''
})

async function submit(save: boolean): Promise<void> {
  if (busy.value || expired.value) return
  if (save && !value.value) {
    error.value = t('secretRequest.valueRequired')
    return
  }
  busy.value = true
  error.value = ''
  const submitted = value.value
  try {
    await props.onAnswer?.(save, save ? submitted : '')
    // 提交后清空输入框（保存成功时弹层会收起，这里只是不让值留在内存里）。
    value.value = ''
  } catch (err) {
    const status = (err as { status?: number })?.status
    // 404 = 卡片已失效，弹层会把它拿掉，不用再显示错误。
    if (status !== 404) {
      error.value = save ? t('secretRequest.saveFailed') : t('secretRequest.cancelFailed')
    }
  } finally {
    busy.value = false
  }
}

function save(): Promise<void> {
  return submit(true)
}

function decline(): Promise<void> {
  return submit(false)
}
</script>

<style scoped>
.secret-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3, 10px);
  min-width: 0;
}

.secret-card__intro {
  margin: 0;
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
  line-height: var(--line-height-normal, 1.5);
}

.secret-card__row {
  display: flex;
  align-items: baseline;
  gap: var(--space-3, 8px);
  min-width: 0;
}

.secret-card__label {
  flex: 0 0 auto;
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
}

.secret-card__name {
  font-family: var(--font-mono, monospace);
  font-weight: var(--font-weight-semibold, 600);
  padding: 1px var(--space-2, 6px);
  border-radius: var(--radius-xs, 4px);
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.14));
  overflow-wrap: anywhere;
}

.secret-card__text {
  line-height: var(--line-height-normal, 1.5);
  overflow-wrap: anywhere;
}

.secret-card__field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2, 6px);
  min-width: 0;
}

.secret-card__field-label {
  font-size: var(--font-size-sm, 0.875rem);
  font-weight: var(--font-weight-semibold, 600);
}

.secret-card__input-row {
  display: flex;
  align-items: center;
  gap: var(--space-2, 8px);
  min-width: 0;
}

.secret-card__input {
  flex: 1;
  min-width: 0;
  height: calc(32 * var(--dp, 1px));
  padding: 0 var(--space-3, 8px);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.3));
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary, transparent);
  color: inherit;
  font: inherit;
  outline: none;
}

.secret-card__input:focus {
  border-color: var(--accent-color, #3b82f6);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-color, #3b82f6) 20%, transparent);
}

.secret-card__field.is-invalid .secret-card__input {
  border-color: var(--color-red, #dc2626);
}

.secret-card__toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: calc(32 * var(--dp, 1px));
  height: calc(32 * var(--dp, 1px));
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.3));
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary, transparent);
  color: inherit;
  cursor: pointer;
}

.secret-card__meta {
  display: flex;
  align-items: center;
  gap: var(--space-2, 8px);
  flex-wrap: wrap;
  font-size: var(--font-size-sm, 0.875rem);
}

.secret-card__chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--accent-color, #3b82f6) 12%, transparent);
}

.secret-card__chip--expired {
  background: color-mix(in srgb, var(--color-red, #dc2626) 14%, transparent);
}

.secret-card__error {
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--color-red, #dc2626);
}

.secret-card__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2, 8px);
}
</style>
