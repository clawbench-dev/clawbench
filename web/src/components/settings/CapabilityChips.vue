<template>
  <!-- The filter chip row of a capability list: one chip per source with its
       row count. Chips with zero rows are hidden — an empty filter is noise.

       Used on its own by the global skills page (no bulk buttons there) and as
       the first row of CapabilityFilterBar in the two per-agent drawers. -->
  <div class="cap-chips">
    <button
      v-for="f in visibleChips"
      :key="f.id"
      type="button"
      class="cap-chips__chip"
      :class="{ 'is-active': modelValue === f.id }"
      :data-filter="f.id"
      @click="emit('update:modelValue', f.id)"
    >
      {{ f.label }}<span class="cap-chips__n">{{ f.count }}</span>
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { CapabilityChip } from '@/composables/useCapabilityFilter'

const props = defineProps<{
  chips: CapabilityChip[]
  /** Currently selected filter id. */
  modelValue: string
}>()

const emit = defineEmits<{ 'update:modelValue': [id: string] }>()

const visibleChips = computed(() => props.chips.filter((c) => c.count > 0))
</script>

<style scoped>
.cap-chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.cap-chips__chip {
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
.cap-chips__chip:hover {
  background: var(--bg-hover);
}
.cap-chips__chip.is-active {
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 50%, transparent);
  color: var(--accent-color);
}
.cap-chips__n {
  opacity: 0.7;
  font-variant-numeric: tabular-nums;
}
</style>
