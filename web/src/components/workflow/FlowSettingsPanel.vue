<template>
  <aside class="wf-inspector wf-flow-settings" data-role="workflow-settings-panel">
    <div class="wf-inspector-head">
      <span class="wf-inspector-title">
        <Settings :size="14" />
        {{ t('workflow.settings.title') }}
        <FieldHelp :text="t('workflow.settings.hint')" />
      </span>
      <button class="wf-inspector-close" :title="t('common.close')" :aria-label="t('common.close')" @click="$emit('close')">
        <X :size="14" />
      </button>
    </div>

    <!-- 作用域：原在画布标题栏的胶囊，搬进这里。点一下在项目级 / 全局级之间切换，
         说明放悬停提示里；跟开关行同一排法：标签在左、控件在右。
         快照页（hideScope）隐藏：快照里没有作用域数据。 -->
    <div v-if="!hideScope" class="wf-switch-row">
      <span class="wf-switch-label">
        {{ t('workflow.settings.scope') }}
        <FieldHelp :text="t('workflow.settings.scopeHint')" />
      </span>
      <ScopeBadge
        data-role="workflow-scope-toggle"
        :scope="scope"
        :hint="scope === 'global' ? t('workflow.list.scopeGlobalHint') : t('workflow.list.scopeProjectHint')"
        interactive
        size="md"
        :disabled="readonly"
        @click="$emit('toggle-scope')"
      />
    </div>

    <div class="wf-switch-row">
      <span class="wf-switch-label">
        {{ t('workflow.canvas.autoApprove') }}
        <FieldHelp :text="t('workflow.canvas.autoApproveHint')" />
      </span>
      <SwitchControl
        :model-value="!!settings.autoApprove"
        :disabled="readonly"
        @update:model-value="(v) => { settings.autoApprove = v; emit('change') }"
      />
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.runTimeoutMin') }} <FieldHelp :text="runTimeoutMinHelp" /></label>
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
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.concurrency') }} <FieldHelp :text="concurrencyHelp" /></label>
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
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.defaultTimeoutSec') }} <FieldHelp :text="defaultTimeoutSecHelp" /></label>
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
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.settings.defaultMaxLoops') }} <FieldHelp :text="defaultMaxLoopsHelp" /></label>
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
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import type { WorkflowGraphSettings } from './api'
import '@/assets/form-controls.css'
import '@/assets/workflow-inspector.css'

const props = withDefaults(defineProps<{
  settings: WorkflowGraphSettings
  readonly: boolean
  /** 流程作用域：project（项目级）/ global（全局级）。 */
  scope?: 'project' | 'global'
  /** 隐藏作用域行（快照页：只读快照里没有作用域数据）。 */
  hideScope?: boolean
}>(), { scope: 'project', hideScope: false })

const emit = defineEmits<{ change: []; close: []; 'toggle-scope': [] }>()

const { t } = useI18n()
const { getServerValue } = useSettingsConfig()

// 占位提示里显示「当前全局值」，让人知道留空会用多少。
const globalConcurrency = computed(() => Number(getServerValue('workflow.concurrency')) || 3)
const globalRunTimeoutMin = computed(() => Number(getServerValue('workflow.run_timeout_min')) || 120)

// 「留空 = 跟随全局：N」这类规则并进问号说明里（不再在输入框下面占一行）。
const runTimeoutMinHelp = computed(() =>
  `${t('workflow.settings.runTimeoutMinHint')} ${t('workflow.settings.leaveBlankGlobal', { v: globalRunTimeoutMin.value })}`)
const concurrencyHelp = computed(() =>
  `${t('workflow.settings.concurrencyHint')} ${t('workflow.settings.leaveBlankGlobal', { v: globalConcurrency.value })}`)
const defaultTimeoutSecHelp = computed(() =>
  `${t('workflow.settings.defaultTimeoutSecHint')} ${t('workflow.settings.leaveBlankDefault', { v: 1800 })}`)
const defaultMaxLoopsHelp = computed(() =>
  `${t('workflow.settings.defaultMaxLoopsHint')} ${t('workflow.settings.leaveBlankDefault', { v: 3 })}`)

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
