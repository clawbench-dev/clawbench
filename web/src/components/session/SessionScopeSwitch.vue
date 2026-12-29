<template>
  <div class="session-scope-switch" role="tablist" :aria-label="t('session.scopeSwitchLabel')">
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
/* Restored pre-feature bottom tab bar: full-width equal tabs, top divider,
   active tab tinted with the accent colour. */
.session-scope-switch {
  display: flex;
  flex: 0 0 auto;
  align-self: stretch;
  width: 100%;
  border-top: 1px solid var(--border-color, #dee2e6);
  background: var(--bg-secondary, #fff);
}
.session-scope-tab {
  flex: 1 1 0;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-muted, #999);
  font: inherit;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-snug);
  cursor: pointer;
  transition: color var(--duration-base), background var(--duration-base);
}
.session-scope-tab + .session-scope-tab {
  border-left: 1px solid var(--border-color, #dee2e6);
}
.session-scope-tab.active {
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 8%, transparent);
}
@media (hover: hover) {
  .session-scope-tab:not(.active):hover {
    color: var(--text-primary, #1a1a1a);
    background: color-mix(in srgb, var(--text-primary) 5%, transparent);
  }
}
.session-scope-tab:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: -2px;
}
</style>
