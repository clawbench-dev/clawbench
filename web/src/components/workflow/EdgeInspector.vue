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
      <input v-model="edge.label" class="form-input wf-input" :disabled="readonly" :placeholder="t('workflow.edge.labelPlaceholder')" @input="emit('change')" />
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.fromTo') }}</label>
      <div class="wf-readonly">{{ fromName }} → {{ toName }}</div>
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.condition') }} <FieldHelp :text="t('workflow.edge.condPromptHint')" /></label>
      <textarea
        :value="edge.condition.prompt"
        class="form-input form-textarea wf-input wf-condition-prompt"
        rows="3"
        :disabled="readonly"
        :placeholder="t('workflow.edge.condPromptPlaceholder')"
        @input="onConditionPromptInput(($event.target as HTMLTextAreaElement).value)"
      ></textarea>
    </div>

    <div class="wf-switch-row">
      <SwitchControl
        :model-value="edge.default"
        :disabled="readonly"
        @update:model-value="(v) => { edge.default = v; emit('change') }"
      />
      <span class="wf-switch-label">{{ t('workflow.edge.isDefault') }}</span>
      <FieldHelp :text="t('workflow.edge.isDefaultHint')" />
    </div>

    <div v-if="isBackEdge" class="wf-field">
      <label class="wf-label">{{ t('workflow.edge.maxLoops') }} <FieldHelp :text="t('workflow.edge.maxLoopsHint')" /></label>
      <input
        :value="maxLoopsValue"
        type="number"
        class="form-input wf-input"
        min="1"
        max="20"
        :placeholder="maxLoopsPlaceholder"
        :disabled="readonly"
        @input="onMaxLoopsInput(($event.target as HTMLInputElement).value)"
      />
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
import SwitchControl from '@/components/common/SwitchControl.vue'
import type { WorkflowEdge } from './api'
import '@/assets/form-controls.css'
import '@/assets/workflow-inspector.css'

const props = defineProps<{
  edge: WorkflowEdge
  fromName: string
  toName: string
  /** 目标在上游 ⇒ 回边，才显示循环上限。 */
  isBackEdge: boolean
  readonly: boolean
  /** 流程默认循环上限（次）；边留空时用它。0 = 未配，按 3。 */
  defaultMaxLoops?: number
}>()

const emit = defineEmits<{ delete: []; change: [] }>()

const { t } = useI18n()

const edge = computed(() => props.edge)

// 循环上限：空 = 跟随流程默认（画布头部齿轮里的「默认循环上限」），
// 填了才写进这条边自己的 maxLoops。
const maxLoopsValue = computed(() => (props.edge.maxLoops && props.edge.maxLoops > 0 ? props.edge.maxLoops : ''))
const maxLoopsPlaceholder = computed(() => String(props.defaultMaxLoops || 3))
function onMaxLoopsInput(v: string) {
  const n = Number(v)
  props.edge.maxLoops = v.trim() === '' || !Number.isFinite(n) || n <= 0 ? 0 : Math.round(n)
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

/* .wf-field / .wf-label live in assets/workflow-inspector.css (global). */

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

/* .wf-input / .wf-condition-prompt 的外观归全局 form-controls.css
   （.form-input / .form-textarea），这里不留任何外观声明。 */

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
