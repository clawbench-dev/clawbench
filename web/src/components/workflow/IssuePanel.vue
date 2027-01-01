<template>
  <!-- Teleport: the canvas pane clips at its right edge, so the dropdown must
       leave it entirely. -->
  <Teleport to="body">
    <div v-show="visible" class="wf-issue-panel" :style="{ top: panelTop + 'px', left: panelLeft + 'px' }" data-role="workflow-issues">
      <div class="wf-issue-head">
        <span>{{ t('workflow.check.title') }}</span>
        <button class="wf-issue-close" :title="t('common.close')" @click="$emit('close')">
          <X :size="13" />
        </button>
      </div>
      <div v-if="issues.length === 0" class="wf-issue-empty">{{ t('workflow.check.ok') }}</div>
      <button
        v-for="(issue, i) in issues"
        :key="i"
        type="button"
        class="wf-issue-item"
        :data-kind="issue.kind || 'structure'"
        @click="$emit('locate', issue)"
      >
        <span class="wf-issue-badge" :data-kind="issue.kind || 'structure'">{{ issueBadge(issue) }}</span>
        <span class="wf-issue-msg">{{ issue.message }}</span>
      </button>
    </div>
    <div v-if="visible" class="wf-issue-backdrop" @click="$emit('close')" />
  </Teleport>
</template>

<script setup lang="ts">
/**
 * The "check" list (spec 8.7): structure problems plus configuration gaps in
 * one list. Each row names the node/edge it belongs to; clicking it jumps to
 * that node/edge on the canvas.
 */
import { useI18n } from 'vue-i18n'
import { X } from 'lucide-vue-next'
import type { CheckIssue } from './api'

defineProps<{
  visible: boolean
  issues: CheckIssue[]
  panelTop: number
  panelLeft: number
}>()

defineEmits<{
  close: []
  locate: [issue: CheckIssue]
}>()

const { t } = useI18n()

/** 每类问题的小标签：结构 / 配置 / 提醒（提醒不拦运行）。 */
function issueBadge(issue: CheckIssue): string {
  if (issue.kind === 'config') return t('workflow.check.config')
  if (issue.kind === 'hint') return t('workflow.check.hint')
  return t('workflow.check.structure')
}
</script>

<style scoped>
.wf-issue-backdrop {
  position: fixed;
  inset: 0;
  z-index: var(--z-context-menu-backdrop, 500);
}

.wf-issue-panel {
  position: fixed;
  z-index: calc(var(--z-context-menu-backdrop, 500) + 1);
  width: calc(280 * var(--dp));
  max-height: 60vh;
  overflow-y: auto;
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-md);
  padding: var(--space-2) 0;
}

.wf-issue-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 var(--space-3) var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.wf-issue-close {
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
}

.wf-issue-empty {
  padding: var(--space-2) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--color-success, #2f9e44);
}

.wf-issue-item {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  width: 100%;
  border: none;
  background: none;
  text-align: left;
  padding: var(--space-1) var(--space-3);
  cursor: pointer;
  color: var(--text-primary);
  font-size: var(--font-size-xs);
}

.wf-issue-item:hover {
  background: var(--bg-hover);
}

.wf-issue-badge {
  flex: none;
  font-size: calc(9 * var(--dp));
  padding: 0 4px;
  border-radius: var(--radius-xs);
  background: var(--bg-hover);
  color: var(--text-muted);
}

.wf-issue-item[data-kind='structure'] .wf-issue-badge {
  color: var(--color-danger, #d33);
}

.wf-issue-item[data-kind='config'] .wf-issue-badge {
  color: var(--color-warning, #e08a00);
}

/* 提醒（不拦运行）：强调色标签 + 左侧一条细竖线，别跟真错误混成一类。 */
.wf-issue-item[data-kind='hint'] .wf-issue-badge {
  color: var(--accent-color, #458588);
  background: color-mix(in srgb, var(--accent-color, #458588) 14%, transparent);
}
.wf-issue-item[data-kind='hint'] {
  box-shadow: inset 2px 0 0 var(--accent-color, #458588);
}

.wf-issue-msg {
  line-height: 1.4;
}
</style>
