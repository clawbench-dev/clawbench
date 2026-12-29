<template>
  <div class="session-scope-switch seg seg--fill" role="tablist" :aria-label="t('session.scopeSwitchLabel')">
    <button
      type="button"
      role="tab"
      class="session-scope-tab seg-btn"
      :class="{ active: modelValue === 'project' }"
      :aria-selected="modelValue === 'project'"
      data-scope="project"
      @click="select('project')"
    >{{ t('session.tabProject') }}</button>
    <button
      type="button"
      role="tab"
      class="session-scope-tab seg-btn"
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
/* The shared segmented control (.seg / .seg-btn in css/components.css) — the
   same one the self-improve panel and drawer toolbars use: joined buttons,
   restrained radius, active = solid accent with white text. Only the fill
   layout (split the footer width evenly) belongs to this host. */
.session-scope-switch {
  flex: 1 1 auto;
  min-width: 0;
}
</style>
