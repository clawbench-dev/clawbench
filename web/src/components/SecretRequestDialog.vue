<template>
  <ModalDialog
    :open="!!request"
    :title="t('secretRequest.title')"
    size="narrow"
    :z-index="2600"
    @close="cancel"
  >
    <div v-if="request" class="secret-req">
      <p class="secret-req__intro">{{ t('secretRequest.intro') }}</p>
      <div class="secret-req__row">
        <span class="secret-req__label">{{ t('secretRequest.nameLabel') }}</span>
        <code class="secret-req__name">{{ request.name }}</code>
      </div>
      <div v-if="request.description" class="secret-req__row">
        <span class="secret-req__label">{{ t('secretRequest.purposeLabel') }}</span>
        <span class="secret-req__text">{{ request.description }}</span>
      </div>
      <div v-if="request.reason" class="secret-req__row">
        <span class="secret-req__label">{{ t('secretRequest.reasonLabel') }}</span>
        <span class="secret-req__text">{{ request.reason }}</span>
      </div>

      <div class="field" :class="{ 'field--invalid': !!errorMsg }">
        <label class="field__label" for="secret-request-value">{{ t('secretRequest.valueLabel') }}</label>
        <div class="secret-req__input-row">
          <input
            id="secret-request-value"
            v-model="value"
            class="field__input"
            :type="showValue ? 'text' : 'password'"
            autocomplete="new-password"
            :placeholder="t('secretRequest.placeholder')"
            :disabled="submitting"
            @keydown.enter.prevent="save"
          />
          <button
            class="icon-btn"
            type="button"
            :title="t('secretRequest.toggle')"
            :aria-label="t('secretRequest.toggle')"
            @click="showValue = !showValue"
          >
            <EyeOff v-if="showValue" :size="14" />
            <Eye v-else :size="14" />
          </button>
        </div>
        <span v-if="errorMsg" class="field__error">{{ errorMsg }}</span>
      </div>

      <div class="secret-req__meta">
        <span v-if="remaining > 0" class="secret-req__chip">{{ t('secretRequest.countdown', { seconds: remaining }) }}</span>
        <span v-else-if="remaining === 0" class="secret-req__chip secret-req__chip--expired">{{ t('secretRequest.expired') }}</span>
      </div>
    </div>

    <template #footer>
      <button type="button" class="fbtn" :disabled="submitting" @click="cancel">
        {{ t('secretRequest.cancel') }}
      </button>
      <button type="button" class="fbtn fbtn-primary" :disabled="submitting" @click="save">
        {{ t('secretRequest.save') }}
      </button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Eye, EyeOff } from 'lucide-vue-next'
import ModalDialog from './common/ModalDialog.vue'
import { useSecretRequest } from '@/composables/useSecretRequest'

const { t } = useI18n()
const { queue, close, respond } = useSecretRequest()

const request = computed(() => queue.value[0] ?? null)
const value = ref('')
const showValue = ref(false)
const errorMsg = ref('')
const submitting = ref(false)
const remaining = ref(-1)
let ticker: ReturnType<typeof setInterval> | null = null

function stopTicker() {
  if (ticker) {
    clearInterval(ticker)
    ticker = null
  }
}

function tick() {
  if (!request.value) return
  if (!request.value.expires_at) {
    remaining.value = -1
    return
  }
  const ms = request.value.expires_at - Date.now()
  remaining.value = ms > 0 ? Math.ceil(ms / 1000) : 0
  if (remaining.value === 0) {
    stopTicker()
    close(request.value.id)
  }
}

watch(request, (req) => {
  stopTicker()
  value.value = ''
  showValue.value = false
  errorMsg.value = ''
  submitting.value = false
  if (!req) {
    remaining.value = -1
    return
  }
  tick()
  if (remaining.value > 0) ticker = setInterval(tick, 500)
}, { immediate: true })

onBeforeUnmount(stopTicker)

function cancel() {
  const req = request.value
  if (!req || submitting.value) return
  void respond(req.id, false)
}

async function save() {
  const req = request.value
  if (!req || submitting.value) return
  if (!value.value) {
    errorMsg.value = t('secretRequest.valueRequired')
    return
  }
  submitting.value = true
  errorMsg.value = ''
  const res = await respond(req.id, true, value.value)
  submitting.value = false
  if (!res.ok) {
    if (!res.expired) errorMsg.value = res.error || t('secretRequest.saveFailed', { error: '' })
    return
  }
  value.value = ''
}
</script>

<style scoped>
.secret-req {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-7);
  font-size: var(--font-size-md);
}
.secret-req__intro {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
.secret-req__row {
  display: flex;
  gap: var(--space-4);
  align-items: baseline;
}
.secret-req__label {
  flex-shrink: 0;
  width: calc(56 * var(--dp));
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.secret-req__name {
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
}
.secret-req__text {
  color: var(--text-primary);
  line-height: var(--line-height-normal);
  overflow-wrap: anywhere;
}
.field {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.field__label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.field__input {
  width: 100%;
  height: calc(32 * var(--dp));
  padding: 0 var(--space-6);
  font-size: var(--font-size-md);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  outline: none;
}
.field__input:focus {
  border-color: var(--accent-color);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-color) 20%, transparent);
}
.field--invalid .field__input {
  border-color: var(--color-red);
}
.field__error {
  font-size: var(--font-size-xs);
  color: var(--color-red);
}
.secret-req__input-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}
.secret-req__input-row .field__input {
  flex: 1;
}
.secret-req__meta {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-height: calc(18 * var(--dp));
}
.secret-req__chip {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.secret-req__chip--expired {
  color: var(--color-red);
}
</style>
