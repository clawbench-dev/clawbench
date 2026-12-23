<template>
  <div class="wf-field">
    <label class="wf-label">{{ label }}</label>
    <div class="wf-var-card">
      <div
        v-for="v in rows"
        :key="v.token"
        class="wf-var-row"
        :class="{ 'is-used': v.used }"
        v-tip="v.hint"
        :data-tip="v.hint"
      >
        <code class="wf-var-token">{{ v.token }}</code>
        <span class="wf-var-desc">{{ v.desc }}</span>
        <Check v-if="v.used" class="wf-var-check" :size="12" />
        <button
          type="button"
          class="fbtn wf-var-insert"
          :disabled="disabled"
          data-action="workflow-var-insert"
          @click="$emit('insert', v.token)"
        >{{ t('workflow.node.insertVar') }}</button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 提示词可插入的变量清单：三类变量（本次输入 / 上一步产出 / 指定前序节点）
 * 同一个样式、同一个层级，已用到的行打勾。面板与编辑抽屉复用这一份。
 */
import { useI18n } from 'vue-i18n'
import { Check } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'

export interface PromptVarRow {
  token: string
  desc: string
  hint: string
  used: boolean
}

defineProps<{
  label: string
  rows: PromptVarRow[]
  disabled: boolean
}>()

defineEmits<{ insert: [token: string] }>()

const { t } = useI18n()
</script>

<style scoped>
.wf-field {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.wf-label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

/* 与「能力」卡片同一套外壳：浅底 + 描边 + 圆角 */
.wf-var-card {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-1) var(--space-2);
  max-height: calc(180 * var(--dp));
  overflow-y: auto;
}

.wf-var-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  padding: calc(4 * var(--dp)) var(--space-2);
  border-radius: var(--radius-sm);
}

.wf-var-row + .wf-var-row {
  border-top: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
}

/* 变量名做成代码块（等宽 + 底色 + 描边），和旁边无衬线、浅色的白话描述明显区分开。 */
.wf-var-token {
  flex: none;
  font-family: var(--font-mono, monospace);
  font-size: calc(11 * var(--dp));
  color: var(--text-primary);
  background: var(--bg-primary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  padding: 1px 5px;
  white-space: nowrap;
}

.wf-var-row.is-used .wf-var-token {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 45%, var(--border-color));
}

.wf-var-desc {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-var-check {
  flex: none;
  color: var(--accent-color);
}

.wf-var-insert {
  flex: none;
  height: calc(20 * var(--dp));
  padding: 0 var(--space-3);
  border-radius: var(--radius-sm);
  font-size: calc(10 * var(--dp));
}
</style>
