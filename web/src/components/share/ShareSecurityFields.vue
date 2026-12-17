<template>
  <div class="share-security-fields">
    <label class="share-security-field">
      <span class="share-security-label">{{ t('shareSecurity.password') }}</span>
      <div class="share-security-row">
        <input
          class="share-security-input"
          type="password"
          autocomplete="new-password"
          data-role="share-password-input"
          :value="password"
          :disabled="clearPassword"
          :placeholder="passwordPlaceholder"
          @input="emit('update:password', ($event.target as HTMLInputElement).value)"
        />
        <button
          v-if="mode === 'edit' && hasPassword && !clearPassword"
          type="button"
          class="share-security-clear"
          data-action="clear-share-password"
          @click="emit('update:clearPassword', true)"
        >
          {{ t('shareSecurity.clear') }}
        </button>
        <button
          v-if="clearPassword"
          type="button"
          class="share-security-clear"
          @click="emit('update:clearPassword', false); emit('update:password', '')"
        >
          {{ t('shareSecurity.undoClear') }}
        </button>
      </div>
      <span class="share-security-hint">
        {{ clearPassword ? t('shareSecurity.willClear') : t('shareSecurity.passwordHint') }}
      </span>
    </label>

    <label class="share-security-field">
      <span class="share-security-label">{{ t('shareSecurity.ttl') }}</span>
      <input
        class="share-security-input"
        type="number"
        min="0"
        step="1"
        inputmode="numeric"
        data-role="share-ttl-input"
        :value="ttlDays"
        :placeholder="ttlPlaceholder"
        @input="emit('update:ttlDays', ($event.target as HTMLInputElement).value)"
      />
      <span class="share-security-hint">{{ t('shareSecurity.ttlHint') }}</span>
    </label>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  password: string
  ttlDays: string
  clearPassword?: boolean
  mode?: 'create' | 'edit'
  hasPassword?: boolean
  defaultTtlDays?: number
}>()

const emit = defineEmits<{
  (e: 'update:password', value: string): void
  (e: 'update:ttlDays', value: string): void
  (e: 'update:clearPassword', value: boolean): void
}>()

const { t } = useI18n()

const passwordPlaceholder = computed(() => {
  if (props.mode === 'edit') {
    return props.hasPassword ? t('shareSecurity.passwordKeepSet') : t('shareSecurity.passwordKeepUnset')
  }
  return t('shareSecurity.passwordOptional')
})

const ttlPlaceholder = computed(() => {
  if (props.mode === 'edit') return t('shareSecurity.ttlKeep')
  const days = props.defaultTtlDays ?? 0
  return days > 0
    ? t('shareSecurity.ttlDefaultDays', { days })
    : t('shareSecurity.ttlDefaultNever')
})
</script>

<style scoped>
.share-security-fields {
  display: flex;
  flex-direction: column;
  gap: var(--space-3, 6px);
}

.share-security-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1, 2px);
  min-width: 0;
}

.share-security-label {
  font-size: var(--font-size-xs, 12px);
  color: var(--text-secondary);
}

.share-security-row {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
}

.share-security-input {
  flex: 1 1 auto;
  min-width: 0;
  height: calc(28 * var(--dp));
  padding: 0 var(--space-4, 8px);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-xs, 12px);
  font-family: inherit;
}

.share-security-input:focus {
  outline: none;
  border-color: var(--accent-color);
}

.share-security-input:disabled {
  opacity: 0.55;
}

.share-security-clear {
  flex: 0 0 auto;
  height: calc(28 * var(--dp));
  padding: 0 var(--space-4, 8px);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm, 6px);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-xs, 12px);
  cursor: pointer;
}

.share-security-clear:hover {
  color: var(--text-primary);
  border-color: var(--accent-color);
}

.share-security-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.4;
}
</style>
