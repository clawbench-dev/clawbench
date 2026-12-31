<template>
  <aside class="wf-inspector wf-flow-settings" data-role="workflow-settings-panel">
    <div class="wf-inspector-head">
      <span class="wf-inspector-title">
        <Settings :size="14" />
        {{ t('workflow.settings.title') }}
      </span>
      <button class="wf-inspector-delete" :title="t('common.close')" @click="$emit('close')">
        <X :size="14" />
      </button>
    </div>

    <p class="wf-hint">{{ t('workflow.settings.hint') }}</p>

    <div class="wf-switch-row">
      <SwitchControl
        :model-value="!!settings.autoApprove"
        :disabled="readonly"
        @update:model-value="(v) => { settings.autoApprove = v; emit('change') }"
      />
      <span class="wf-switch-label">{{ t('workflow.canvas.autoApprove') }}</span>
      <FieldHelp :text="t('workflow.canvas.autoApproveHint')" />
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.runTimeoutMin') }} <FieldHelp :text="t('workflow.settings.runTimeoutMinHint')" /></label>
      <input
        :value="numValue('runTimeoutMin')"
        type="number"
        class="form-input wf-input"
        min="5"
        max="1440"
        :placeholder="String(globalRunTimeoutMin)"
        :disabled="readonly"
        @input="onNumInput('runTimeoutMin', ($event.target as HTMLInputElement).value)"
      />
      <p class="wf-hint">{{ t('workflow.settings.leaveBlankGlobal', { v: globalRunTimeoutMin }) }}</p>
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.concurrency') }} <FieldHelp :text="t('workflow.settings.concurrencyHint')" /></label>
      <input
        :value="numValue('concurrency')"
        type="number"
        class="form-input wf-input"
        min="1"
        max="10"
        :placeholder="String(globalConcurrency)"
        :disabled="readonly"
        @input="onNumInput('concurrency', ($event.target as HTMLInputElement).value)"
      />
      <p class="wf-hint">{{ t('workflow.settings.leaveBlankGlobal', { v: globalConcurrency }) }}</p>
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.defaultTimeoutSec') }} <FieldHelp :text="t('workflow.settings.defaultTimeoutSecHint')" /></label>
      <input
        :value="numValue('defaultTimeoutSec')"
        type="number"
        class="form-input wf-input"
        min="60"
        max="7200"
        placeholder="1800"
        :disabled="readonly"
        @input="onNumInput('defaultTimeoutSec', ($event.target as HTMLInputElement).value)"
      />
      <p class="wf-hint">{{ t('workflow.settings.leaveBlankDefault', { v: 1800 }) }}</p>
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.defaultMaxLoops') }} <FieldHelp :text="t('workflow.settings.defaultMaxLoopsHint')" /></label>
      <input
        :value="numValue('defaultMaxLoops')"
        type="number"
        class="form-input wf-input"
        min="1"
        max="20"
        placeholder="3"
        :disabled="readonly"
        @input="onNumInput('defaultMaxLoops', ($event.target as HTMLInputElement).value)"
      />
      <p class="wf-hint">{{ t('workflow.settings.leaveBlankDefault', { v: 3 }) }}</p>
    </div>
  </aside>
</template>

<script setup lang="ts">
/**
 * 流程级配置面板（画布头部齿轮 → 右侧面板）。
 *
 * 四项数值留空 = 跟随全局设置（设置 → 工作流）；填了按这条流程算。
 * 就地改传入的 settings 对象，保存走画布的整图保存。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Settings, X } from 'lucide-vue-next'
import FieldHelp from './FieldHelp.vue'
import SwitchControl from '@/components/common/SwitchControl.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import type { WorkflowGraphSettings } from './api'
import '@/assets/form-controls.css'
import '@/assets/workflow-inspector.css'

const props = defineProps<{
  settings: WorkflowGraphSettings
  readonly: boolean
}>()

const emit = defineEmits<{ change: []; close: [] }>()

const { t } = useI18n()
const { getServerValue } = useSettingsConfig()

// 占位提示里显示「当前全局值」，让人知道留空会用多少。
const globalConcurrency = computed(() => Number(getServerValue('workflow.concurrency')) || 3)
const globalRunTimeoutMin = computed(() => Number(getServerValue('workflow.run_timeout_min')) || 120)

type NumKey = 'runTimeoutMin' | 'concurrency' | 'defaultTimeoutSec' | 'defaultMaxLoops'

function numValue(key: NumKey): string | number {
  const v = props.settings[key]
  return v && v > 0 ? v : ''
}

function onNumInput(key: NumKey, raw: string) {
  const n = Number(raw)
  props.settings[key] = raw.trim() === '' || !Number.isFinite(n) || n <= 0 ? 0 : Math.round(n)
  emit('change')
}
</script>
