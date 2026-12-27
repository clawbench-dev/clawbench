<template>
  <button
    type="button"
    class="wf-run-mode-chip"
    :class="{ 'is-on': unattended }"
    data-action="workflow-unattended"
    :aria-pressed="unattended"
    :disabled="disabled"
    :title="title"
    :aria-label="unattended ? t('workflow.run.unattended') : t('workflow.run.interactive')"
    @click="emit('toggle')"
  >
    <Bot :size="11" />
    {{ unattended ? t('workflow.run.unattended') : t('workflow.run.interactive') }}
  </button>
</template>

<script setup lang="ts">
/**
 * 这次运行的模式状态位（交互式 / 无人值守）。概览状态条与节点阶段条共用同一
 * 颗按钮——状态位不是动作按钮，点它才切换，只管这一次运行。
 */
import { useI18n } from 'vue-i18n'
import { Bot } from 'lucide-vue-next'

defineProps<{
  unattended: boolean
  disabled: boolean
  title: string
}>()

const emit = defineEmits<{ toggle: [] }>()
const { t } = useI18n()
</script>

<style scoped>
.wf-run-mode-chip {
  margin-left: auto;
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: 999px;
  font-size: var(--font-size-xs);
  padding: 1px var(--space-3);
  cursor: pointer;
  white-space: nowrap;
}

.wf-run-mode-chip.is-on {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

.wf-run-mode-chip:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
