<template>
  <label class="delegate-brief">
    {{ label ?? t('delegate.brief') }}
    <textarea v-model="value" rows="1" :placeholder="hint" />
    <!-- The mirror sizes the row without collapsing the focused textarea. Keep the final empty line. -->
    <span class="brief-measure" aria-hidden="true">{{ value || hint }}&#8203;</span>
  </label>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ label?: string; placeholder?: string }>()
const value = defineModel<string>()
const { t } = useI18n()
const hint = computed(() => props.placeholder ?? t('delegate.briefPlaceholder'))
</script>

<style scoped>
.delegate-brief {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  flex-shrink: 0;
  min-width: 0;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
}
textarea, .brief-measure {
  grid-area: 2 / 1;
  box-sizing: border-box;
  min-height: calc(44 * var(--dp));
  max-height: min(25dvh, calc(6 * var(--input-line-height) + 2 * var(--space-3) + 2px));
  min-width: 0;
  width: 100%;
  overflow: hidden;
  padding: var(--space-3);
  font: inherit;
  line-height: var(--input-line-height);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  border: 1px solid var(--border-color);
}
textarea {
  align-self: stretch;
  resize: none;
  overflow-y: auto;
  color: var(--text-primary);
  background: var(--bg-secondary);
  border-radius: var(--radius-sm);
}
.brief-measure { visibility: hidden; }
</style>
