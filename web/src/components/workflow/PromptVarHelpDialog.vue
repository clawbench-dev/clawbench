<template>
  <ModalDialog :open="open" :title="title" @close="$emit('close')">
    <div class="wf-var-help-body">
      <template v-if="row">
        <section class="wf-var-help-section">
          <div class="wf-var-help-token">
            <span class="wf-var-help-desc">{{ row.desc }}</span>
          </div>
          <p class="wf-var-help-text">{{ content.what }}</p>
        </section>
        <section class="wf-var-help-section">
          <div class="wf-var-help-head">{{ t('workflow.node.varHelpExample') }}</div>
          <div class="wf-var-help-example">
            <p>{{ content.exampleBefore }}</p>
            <p class="wf-var-help-arrow">↓</p>
            <p>{{ content.exampleAfter }}</p>
          </div>
        </section>
        <section class="wf-var-help-section">
          <div class="wf-var-help-head">{{ t('workflow.node.varHelpNote') }}</div>
          <p class="wf-var-help-text">{{ content.note }}</p>
        </section>
        <p class="wf-var-help-foot">{{ t('workflow.node.varHelpFoot') }}</p>
      </template>
    </div>
    <template #footer>
      <button type="button" class="fbtn fbtn--lg fbtn-primary" @click="$emit('close')">{{ t('common.close') }}</button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
/**
 * 变量说明弹窗：点变量清单里的小问号打开。
 *
 * 每一类变量回答三件事：它取什么、写下来长什么样（替换前 → 替换后）、
 * 哪些地方容易想错。例子的文字里不出现裸 `{{`（会被 vue-i18n 当插值），
 * 变量名一律经 `{token}` 参数带进来。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import '@/assets/modal-footer-btn.css'
import type { PromptVarRow } from './PromptVarList.vue'

const props = defineProps<{
  open: boolean
  row: PromptVarRow | null
}>()

defineEmits<{ close: [] }>()

const { t } = useI18n()

const title = computed(() =>
  props.row ? t('workflow.node.varHelpTitle', { token: props.row.token }) : '',
)

const HELP_KINDS = {
  input: 'Input',
  prev: 'Prev',
  step: 'Step',
  now: 'Now',
  round: 'Round',
  trigger: 'Trigger',
  project: 'Project',
} as const

const content = computed(() => {
  const row = props.row
  const suffix = HELP_KINDS[row?.kind ?? 'input']
  const params = { token: row?.token || '', name: row?.name || '', prev: '{{prev}}' }
  return {
    what: t(`workflow.node.varHelp${suffix}What`, params),
    exampleBefore: t(`workflow.node.varHelp${suffix}Before`, params),
    exampleAfter: t(`workflow.node.varHelp${suffix}After`, params),
    note: t(`workflow.node.varHelp${suffix}Note`, params),
  }
})
</script>

<style scoped>
.wf-var-help-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  line-height: 1.5;
}

.wf-var-help-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.wf-var-help-token {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-var-help-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-var-help-head {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.wf-var-help-text {
  margin: 0;
  white-space: pre-line;
}

.wf-var-help-example {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  font-family: var(--font-mono, monospace);
  font-size: calc(11 * var(--dp));
  white-space: pre-line;
}

.wf-var-help-example p {
  margin: 0;
}

.wf-var-help-arrow {
  color: var(--text-muted);
}

.wf-var-help-foot {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
</style>
