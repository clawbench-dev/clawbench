<template>
  <ModalDialog :open="open" :title="title" size="wide" :z-index="2600" @close="cancel">
    <template #header>
      <Code :size="16" class="modal-header-icon" />
      <span class="modal-title">{{ title }}</span>
    </template>

    <div class="cem-body">
      <TaskScriptEditor
        :model-value="draft"
        :language="language"
        :placeholder="placeholder"
        @update:model-value="(v: string) => (draft = v)"
      />
    </div>

    <template #footer>
      <button type="button" class="fbtn" @click="cancel">{{ t('common.cancel') }}</button>
      <button type="button" class="fbtn fbtn-primary" @click="confirm">{{ t('common.save') }}</button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
/**
 * 「点开一个代码框 → 在独立弹窗里编辑 → 确定写回」的通用弹窗。
 *
 * 编辑面直接复用 `TaskScriptEditor`（CodeMirror，语法高亮 + 撤销重做 + 语音输入），
 * 这里只负责草稿：打开时拷贝一份，编辑期间不改外面的值 —— 取消就是真的取消。
 */
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Code } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import TaskScriptEditor from '@/components/task/TaskScriptEditor.vue'

const props = withDefaults(defineProps<{
  open: boolean
  title: string
  modelValue: string
  language?: string
  placeholder?: string
}>(), {
  language: 'plaintext',
  placeholder: '',
})

const emit = defineEmits<{
  close: []
  save: [value: string]
}>()

const { t } = useI18n()
const draft = ref('')

// 每次打开都从外部的当前值起步：上一次取消/未保存的草稿不能漏到下一次。
watch(() => props.open, (open) => {
  if (open) draft.value = props.modelValue || ''
}, { immediate: true })

function cancel() {
  emit('close')
}

function confirm() {
  emit('save', draft.value)
  emit('close')
}
</script>

<style scoped>
/* modal-body 不带内边距，内容方自己加（见 modal-card.css） */
.cem-body {
  display: flex;
  flex-direction: column;
  padding: var(--space-4) var(--space-5);
  min-height: 0;
}

.cem-body :deep(.cm-content) {
  min-height: 40vh;
}

.cem-body :deep(.cm-editor) {
  max-height: 60vh;
}
</style>
