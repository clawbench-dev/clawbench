<template>
  <div class="session-scope-switch" role="tablist" :aria-label="t('session.scopeSwitchLabel')">
    <span class="scope-thumb" :class="{ 'is-global': modelValue === 'global' }" aria-hidden="true"></span>
    <button
      type="button"
      role="tab"
      class="scope-option"
      :class="{ active: modelValue === 'project' }"
      :aria-selected="modelValue === 'project'"
      data-scope="project"
      @click="select('project')"
    >{{ t('session.tabProject') }}</button>
    <button
      type="button"
      role="tab"
      class="scope-option"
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
.session-scope-switch {
  position: relative;
  display: flex;
  align-items: center;
  margin: calc(8 * var(--dp)) calc(10 * var(--dp)) calc(10 * var(--dp));
  padding: calc(3 * var(--dp));
  border-radius: calc(10 * var(--dp));
  background: color-mix(in srgb, var(--text-primary) 7%, transparent);
  flex-shrink: 0;
}
.scope-thumb {
  position: absolute;
  top: calc(3 * var(--dp));
  bottom: calc(3 * var(--dp));
  left: calc(3 * var(--dp));
  width: calc(50% - 3 * var(--dp));
  border-radius: calc(8 * var(--dp));
  background: var(--bg-primary, #fff);
  box-shadow: 0 calc(1 * var(--dp)) calc(3 * var(--dp)) rgba(15, 23, 42, .12);
  transition: transform .18s ease;
  pointer-events: none;
}
.scope-thumb.is-global {
  transform: translateX(100%);
}
.scope-option {
  position: relative;
  z-index: 1;
  flex: 1;
  height: calc(28 * var(--dp));
  border: none;
  background: transparent;
  color: var(--text-secondary, #5b6472);
  font: inherit;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  border-radius: calc(8 * var(--dp));
  cursor: pointer;
  transition: color .18s ease;
}
.scope-option.active {
  color: var(--accent-color, #0066cc);
}
.scope-option:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: -2px;
}
</style>
