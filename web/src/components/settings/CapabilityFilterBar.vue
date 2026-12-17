<template>
  <!-- Shared control strip for the two per-agent capability drawers (MCP and
       skills): a row of filter chips (each with a count) plus 全选 / 取消全选.
       Both buttons act on the CURRENT filter only — that is what makes them
       useful on a 150-skill list: filter to "其他智能体" then clear the lot. -->
  <div class="cap-filter">
    <div class="cap-filter__chips">
      <button
        v-for="f in visibleChips"
        :key="f.id"
        type="button"
        class="cap-filter__chip"
        :class="{ 'is-active': modelValue === f.id }"
        :data-filter="f.id"
        @click="emit('update:modelValue', f.id)"
      >
        {{ f.label }}<span class="cap-filter__n">{{ f.count }}</span>
      </button>
    </div>
    <div class="cap-filter__bulk">
      <button
        type="button"
        class="fbtn"
        data-action="select-visible"
        :disabled="visibleCount === 0 || saving"
        @click="emit('select', true)"
      >
        {{ t('settings.items.capFilterSelectAll', { count: visibleCount }) }}
      </button>
      <button
        type="button"
        class="fbtn"
        data-action="clear-visible"
        :disabled="visibleCount === 0 || saving"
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
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
// The bulk buttons wear the shared .fbtn pill; a component that uses it must
// load the sheet itself rather than rely on an ancestor having done so.
import '@/assets/modal-footer-btn.css'

/** One filter chip: id, label, and how many rows carry it. */
export interface CapFilterChip {
  id: string
  label: string
  count: number
}

const props = defineProps<{
  chips: CapFilterChip[]
  /** Currently selected filter id. */
  modelValue: string
  /** How many rows the current filter leaves visible (the bulk buttons act on them). */
  visibleCount: number
  /** A save is in flight: the bulk buttons must not accept a click that would be dropped. */
  saving?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [id: string]
  select: [on: boolean]
}>()

const { t } = useI18n()

/** Chips with zero rows are hidden: an empty filter is just noise. */
const visibleChips = computed(() => props.chips.filter((c) => c.count > 0))
</script>

<style scoped>
.cap-filter {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.cap-filter__chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.cap-filter__chip {
  font: inherit;
  font-size: var(--font-size-xs);
  padding: 0 var(--space-4);
  border-radius: var(--radius-full);
  border: 1px solid var(--border-color);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  line-height: 1.9;
}
.cap-filter__chip:hover {
  background: var(--bg-hover);
}
.cap-filter__chip.is-active {
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 50%, transparent);
  color: var(--accent-color);
}
.cap-filter__n {
  opacity: 0.7;
  font-variant-numeric: tabular-nums;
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
