<template>
  <div class="wf-palette">
    <div class="wf-palette-title">{{ t('workflow.canvas.palette') }}</div>
    <button type="button" class="wf-palette-item" data-node-type="agent" :disabled="readonly" @click="$emit('add', 'agent')">
      <Bot :size="15" />
      <span>{{ t('workflow.node.typeAgent') }}</span>
    </button>
    <button type="button" class="wf-palette-item" data-node-type="script" :disabled="readonly" @click="$emit('add', 'script')">
      <TerminalSquare :size="15" />
      <span>{{ t('workflow.node.typeScript') }}</span>
    </button>
    <p class="wf-palette-hint">{{ t('workflow.canvas.paletteHint') }}</p>
  </div>
</template>

<script setup lang="ts">
/**
 * Left rail of the canvas: the two node kinds you can drop in. Clicking adds
 * one at the viewport centre (spec 12.3) — there is no drag-from-rail in v1.
 */
import { useI18n } from 'vue-i18n'
import { Bot, TerminalSquare } from 'lucide-vue-next'
import type { NodeType } from './api'

defineProps<{ readonly: boolean }>()
defineEmits<{ add: [type: NodeType] }>()

const { t } = useI18n()
</script>

<style scoped>
.wf-palette {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-4);
  border-right: 1px solid var(--border-color);
  background: var(--bg-secondary);
  width: calc(110 * var(--dp));
  flex: none;
  overflow-y: auto;
}

.wf-palette-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
  margin-bottom: var(--space-1);
}

.wf-palette-item {
  display: flex;
  align-items: center;
  gap: 6px;
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: calc(6 * var(--dp)) var(--space-3);
  cursor: pointer;
  text-align: left;
}

.wf-palette-item:hover:not(:disabled) {
  border-color: var(--accent-color);
  color: var(--accent-color);
}

.wf-palette-hint {
  margin: var(--space-2) 0 0;
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  line-height: 1.5;
}
</style>
