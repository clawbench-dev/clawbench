<template>
  <!-- Shared control strip for the two per-agent capability drawers (MCP and
       skills): a row of filter chips (each with a count) plus 全选 / 取消全选.
       Both buttons act on the CURRENT filter only — that is what makes them
       useful on a 150-skill list: filter to "其他专家" then clear the lot. -->
  <div class="cap-filter">
    <CapabilityChips :chips="chips" :model-value="modelValue" @update:model-value="emit('update:modelValue', $event)" />
    <div class="cap-filter__bulk">
      <button
        type="button"
        class="fbtn"
        data-action="select-visible"
        :disabled="visibleCount === 0 || saving || readonly"
        @click="emit('select', true)"
      >
        {{ t('settings.items.capFilterSelectAll', { count: visibleCount }) }}
      </button>
      <button
        type="button"
        class="fbtn"
        data-action="clear-visible"
        :disabled="visibleCount === 0 || saving || readonly"
        @click="emit('select', false)"
      >
        {{ t('settings.items.capFilterSelectNone', { count: visibleCount }) }}
      </button>
      <div class="cap-filter__search">
        <slot name="search" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
// The bulk buttons wear the shared .fbtn pill; a component that uses it must
// load the sheet itself rather than rely on an ancestor having done so.
import '@/assets/modal-footer-btn.css'
import CapabilityChips from './CapabilityChips.vue'
import type { CapabilityChip } from '@/composables/useCapabilityFilter'

/** Kept as an alias so existing importers keep their type name. */
export type CapFilterChip = CapabilityChip

defineProps<{
  chips: CapabilityChip[]
  /** Currently selected filter id. */
  modelValue: string
  /** How many rows the current filter leaves visible (the bulk buttons act on them). */
  visibleCount: number
  /** A save is in flight: the bulk buttons must not accept a click that would be dropped. */
  saving?: boolean
  /** View-only mode (workflow snapshot): the bulk buttons do nothing. */
  readonly?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [id: string]
  select: [on: boolean]
}>()

const { t } = useI18n()
</script>

<style scoped>
.cap-filter {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.cap-filter__bulk {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.cap-filter__bulk .fbtn {
  padding: var(--space-2) var(--space-4);
  font-size: var(--font-size-xs);
}
/* The search box takes the remaining width of the row. It lives in this
   component (not the drawers) so the two drawers cannot drift on it. */
.cap-filter__search {
  flex: 1;
  min-width: calc(140 * var(--dp));
}
</style>
