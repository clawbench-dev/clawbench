<template>
  <div class="share-security-fields" :class="{ 'share-security-fields--row': layout === 'row' }">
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
          class="fbtn share-security-clear"
          data-action="clear-share-password"
          @click="emit('update:clearPassword', true)"
        >
          {{ t('shareSecurity.clear') }}
        </button>
        <button
          v-if="clearPassword"
          type="button"
          class="fbtn share-security-clear"
          @click="emit('update:clearPassword', false); emit('update:password', '')"
        >
          {{ t('shareSecurity.undoClear') }}
        </button>
      </div>
      <span v-if="layout === 'stack'" class="share-security-hint">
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
      <span v-if="layout === 'stack'" class="share-security-hint">{{ t('shareSecurity.ttlHint') }}</span>
    </label>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
// 「清除 / 撤销」走共享的 .fbtn 药丸：形状与配色都在这张表里，组件不再自己画一份。
import '@/assets/modal-footer-btn.css'

const props = withDefaults(
  defineProps<{
    password: string
    ttlDays: string
    clearPassword?: boolean
    mode?: 'create' | 'edit'
    hasPassword?: boolean
    defaultTtlDays?: number
    /**
     * `stack` (default) puts the label above the input, with its hint line — the
     * share dialogs read as a form. `row` puts label and input on one line, for
     * the create-meeting form's compact card where two extra label lines would
     * be half the card; the placeholder carries what the hint said, so the hint
     * lines are left out there.
     */
    layout?: 'stack' | 'row'
  }>(),
  { layout: 'stack' },
)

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
  height: calc(24 * var(--dp));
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
}

.share-security-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.4;
}

/* Row layout (create-meeting form): label and input on one line. The label is
   a fixed column so the two inputs line up. */
.share-security-fields--row .share-security-field {
  flex-direction: row;
  align-items: center;
  gap: var(--space-4);
}
.share-security-fields--row .share-security-label {
  flex: 0 0 auto;
  min-width: calc(56 * var(--dp));
  font-size: var(--font-size-sm);
  white-space: nowrap;
}
.share-security-fields--row .share-security-row {
  flex: 1 1 auto;
  min-width: 0;
}
/* Same height and text size as the create form's own field rows (30dp, md):
   the two rows sit in the same card and must read as one form. */
.share-security-fields--row .share-security-input {
  height: calc(30 * var(--dp));
  font-size: var(--font-size-md);
}
</style>
