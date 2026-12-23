<template>
  <aside class="wf-inspector">
    <div class="wf-inspector-head">
      <span class="wf-inspector-title">
        <GitBranch :size="14" />
        {{ t('workflow.edge.title') }}
      </span>
      <button class="wf-inspector-delete" :title="t('workflow.edge.delete')" @click="$emit('delete')">
        <Trash2 :size="14" />
      </button>
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.label') }}</label>
      <input v-model="edge.label" class="wf-input" :disabled="readonly" :placeholder="t('workflow.edge.labelPlaceholder')" @input="emit('change')" />
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.fromTo') }}</label>
      <div class="wf-readonly">{{ fromName }} → {{ toName }}</div>
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.when') }}</label>
      <!-- 设置页那套分段控件（.seg/.seg-btn）：选中实心主题色 + 白字，按文字宽收紧，
           不被 column 布局拉满整行。 -->
      <div class="seg wf-seg">
        <button
          v-for="opt in whenOptions"
          :key="opt.value"
          type="button"
          class="seg-btn"
          :class="{ active: (edge.when || 'success') === opt.value }"
          data-action="workflow-edge-when"
          @click="setWhen(opt.value as EdgeWhen)"
        >{{ opt.label }}</button>
      </div>
    </div>

    <div v-if="conditionSupported" class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.condition') }} <FieldHelp :text="t('workflow.edge.condPromptHint')" /></label>
      <textarea
        :value="edge.condition.prompt"
        class="wf-input wf-condition-prompt"
        rows="3"
        :disabled="readonly"
        :placeholder="t('workflow.edge.condPromptPlaceholder')"
        @input="onConditionPromptInput(($event.target as HTMLTextAreaElement).value)"
      ></textarea>
    </div>

    <label class="wf-switch-row">
      <span class="wf-switch">
        <input v-model="edge.default" type="checkbox" :disabled="readonly" @change="emit('change')" />
        <span class="wf-switch-track"></span>
      </span>
      <span class="wf-switch-label">{{ t('workflow.edge.isDefault') }}</span>
      <FieldHelp :text="t('workflow.edge.isDefaultHint')" />
    </label>

    <div v-if="isBackEdge" class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.maxLoops') }} <FieldHelp :text="t('workflow.edge.maxLoopsHint')" /></label>
      <input v-model.number="edge.maxLoops" type="number" class="wf-input" min="1" max="20" :disabled="readonly" @input="emit('change')" />
    </div>
    <p v-else-if="!edge.default" class="wf-hint wf-hint-warn">{{ t('workflow.edge.notBackEdge') }}</p>
  </aside>
</template>

<script setup lang="ts">
/**
 * Right-hand panel for the selected edge. Same in-place editing model as the
 * node inspector; the canvas owns persistence and validation.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GitBranch, Trash2 } from 'lucide-vue-next'
import FieldHelp from './FieldHelp.vue'
import type { EdgeWhen, WorkflowEdge } from './api'

const props = defineProps<{
  edge: WorkflowEdge
  fromName: string
  toName: string
  /** 目标在上游 ⇒ 回边，才显示循环上限。 */
  isBackEdge: boolean
  /** 起点节点支持条件提示词（只有智能体节点会收到注入的说明；脚本站点不显示）。 */
  conditionSupported: boolean
  readonly: boolean
}>()

const emit = defineEmits<{ delete: []; change: [] }>()

const { t } = useI18n()

const edge = computed(() => props.edge)

const whenOptions = computed<Array<{ value: EdgeWhen; label: string }>>(() => [
  { value: 'success', label: t('workflow.edge.whenSuccess') },
  { value: 'failure', label: t('workflow.edge.whenFailure') },
  { value: 'always', label: t('workflow.edge.whenAlways') },
])

function setWhen(value: EdgeWhen) {
  if ((props.edge.when || 'success') === value) return
  props.edge.when = value
  emit('change')
}

/** 文本框留空 = 无条件；填了文字 = 条件提示词。 */
function onConditionPromptInput(v: string) {
  props.edge.condition.prompt = v
  props.edge.condition.type = v.trim() ? 'prompt' : 'none'
  emit('change')
}
</script>

<style scoped>
.wf-inspector {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  overflow-y: auto;
  height: 100%;
}

.wf-inspector-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.wf-inspector-title {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.wf-inspector-delete {
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
}

.wf-inspector-delete:hover {
  color: var(--color-danger, #d33);
}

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

/* 分段控件按文字宽收紧，不被 .wf-field 的 column 布局拉满整行. */
.wf-seg {
  align-self: flex-start;
}

.wf-readonly {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  padding: calc(8 * var(--dp)) calc(10 * var(--dp));
  border-radius: var(--radius-sm);
  background: var(--bg-hover);
}

.wf-condition-prompt {
  resize: vertical;
  font-family: inherit;
  line-height: 1.45;
}

.wf-input {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-family: inherit;
  font-size: var(--font-size-md);
  line-height: var(--input-line-height);
  padding: calc(8 * var(--dp)) calc(10 * var(--dp));
}

/* 与 NodeInspector 同一套：下拉框和输入框同高同圆角 */
.wf-inspector :deep(.menu-select) {
  min-height: calc(36 * var(--dp));
  border-radius: var(--radius-sm);
}

.wf-switch-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-switch {
  position: relative;
  display: inline-flex;
  flex: none;
}

.wf-switch input {
  position: absolute;
  inset: 0;
  opacity: 0;
  margin: 0;
  cursor: pointer;
}

.wf-switch-track {
  width: calc(30 * var(--dp));
  height: calc(17 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--border-color);
  position: relative;
  transition: background var(--duration-base);
}

.wf-switch-track::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: calc(13 * var(--dp));
  height: calc(13 * var(--dp));
  border-radius: 50%;
  background: #fff;
  transition: transform var(--duration-base);
}

.wf-switch input:checked + .wf-switch-track {
  background: var(--accent-color);
}

.wf-switch input:checked + .wf-switch-track::after {
  transform: translateX(calc(13 * var(--dp)));
}

.wf-switch-label {
  font-size: var(--font-size-xs);
  color: var(--text-primary);
}

.wf-hint {
  margin: 0;
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}

.wf-hint-warn {
  color: var(--color-warning, #e08a00);
}
</style>
