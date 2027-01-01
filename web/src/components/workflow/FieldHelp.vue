<template>
  <span class="field-help" v-tip="{ text, tap: true }" :data-tip="text" :aria-label="text" tabindex="0">
    <CircleHelp :size="size" aria-hidden="true" />
  </span>
</template>

<script setup lang="ts">
/**
 * The little question mark that carries a setting's explanation.
 *
 * Long hints used to sit inline under a switch as a whole extra paragraph —
 * they take up room the panel does not have and are read once at best. Here
 * the hint lives behind a hover/focus chip instead, so every explanation in
 * the workflow inspectors looks and behaves the same way.
 *
 * The chip is the app's one tooltip (`v-tip`, directives/tip.ts) — never a
 * native `title`, which waits a second and does not show at all on Android.
 * `v-tip` is registered globally in App.vue, so this template needs no import.
 */
import { CircleHelp } from 'lucide-vue-next'

withDefaults(defineProps<{
  /** The explanation shown in the chip. */
  text: string
  /** Icon size in px. */
  size?: number
}>(), { size: 13 })
</script>

<style scoped>
.field-help {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  color: var(--text-muted);
  cursor: help;
  /* The chip also opens on keyboard focus / long press, so it must be focusable. */
  line-height: 0;
}

.field-help:hover,
.field-help:focus-visible {
  color: var(--text-primary);
  outline: none;
}
</style>
