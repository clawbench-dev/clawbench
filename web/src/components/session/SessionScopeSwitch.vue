<template>
  <div class="session-scope-switch" role="tablist" :aria-label="t('session.scopeSwitchLabel')">
    <span class="session-scope-thumb" :class="{ 'is-global': modelValue === 'global' }" aria-hidden="true"></span>
    <button
      type="button"
      role="tab"
      class="session-scope-tab"
      :class="{ active: modelValue === 'project' }"
      :aria-selected="modelValue === 'project'"
      data-scope="project"
      @click="select('project')"
    >{{ t('session.tabProject') }}</button>
    <button
      type="button"
      role="tab"
      class="session-scope-tab"
      :class="{ active: modelValue === 'global' }"
      :aria-selected="modelValue === 'global'"
      data-scope="global"
      @click="select('global')"
    >{{ t('session.tabGlobal') }}</button>
  </div>
</template>

<script setup>
import { useI18n } from 'vue-i18n'

const props = defineProps({
  modelValue: { type: String, default: 'project' },
})
const emit = defineEmits(['update:modelValue'])
const { t } = useI18n()

function select(value) {
  if (value === props.modelValue) return
  emit('update:modelValue', value)
}
</script>

<style scoped>
/* Half-pill switch: one capsule split in two halves — the active half is a
   solid accent pill with white text, the inactive half sits on a tinted track
   that is visibly different from the footer's own surface. The pill slides. */
.session-scope-switch {
  position: relative;
  flex: 1 1 auto;
  min-width: 0;
  display: grid;
  grid-template-columns: 1fr 1fr;
  padding: calc(2 * var(--dp));
  border-radius: 999px;
  background: var(--bg-hover, rgba(0, 0, 0, 0.04));
  border: 1px solid var(--border-color, #dee2e6);
}
.session-scope-thumb {
  position: absolute;
  top: calc(2 * var(--dp));
  bottom: calc(2 * var(--dp));
  left: calc(2 * var(--dp));
  width: calc(50% - 2 * var(--dp));
  border-radius: 999px;
  background: var(--accent-color, #4a90d9);
  box-shadow: 0 1px 3px color-mix(in srgb, var(--accent-color, #4a90d9) 45%, transparent);
  transition: transform var(--duration-base) ease;
  pointer-events: none;
}
.session-scope-thumb.is-global {
  transform: translateX(100%);
}
.session-scope-tab {
  position: relative;
  z-index: 1;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: calc(3 * var(--dp)) calc(6 * var(--dp));
  border: none;
  border-radius: 999px;
  background: transparent;
  color: var(--text-secondary, #495057);
  font: inherit;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  line-height: 1.3;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--duration-base);
}
/* White label on the solid accent pill, in every theme. */
.session-scope-tab.active {
  color: #fff;
  font-weight: var(--font-weight-semibold);
}
@media (hover: hover) {
  .session-scope-tab:not(.active):hover {
    color: var(--text-primary, #212529);
  }
}
.session-scope-tab:focus-visible {
  outline: 2px solid var(--accent-color, #4a90d9);
  outline-offset: -2px;
}
</style>
