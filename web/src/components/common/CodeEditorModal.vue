<template>
  <BottomSheet :open="open" auto maximized size="wide" @close="cancel">
    <template #header>
      <Code :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ title }}</span>
    </template>

    <div class="cem-body">
      <slot name="toolbar" />
      <TaskScriptEditor
        ref="editorRef"
        :model-value="draft"
        :language="language"
        :placeholder="placeholder"
        @update:model-value="(v: string) => (draft = v)"
      />
      <!-- 附在编辑区下方的辅助区（例如提示词的变量清单）。 -->
      <slot name="below" />
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" @click="cancel">{{ t('common.cancel') }}</button>
      <button type="button" class="fbtn fbtn--lg fbtn-primary" @click="confirm">{{ t('common.save') }}</button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
/**
 * 「点开一个代码框 → 在独立面板里编辑 → 确定写回」的通用编辑器。
 *
 * 用 BottomSheet 而不是 ModalDialog：移动端是底部抽屉，桌面端（宽屏）自动
 * 呈现为居中的模态卡片（同一个组件、同一套外观），与其它编辑面板一致。
 *
 * 编辑面直接复用 `TaskScriptEditor`（CodeMirror，语法高亮 + 撤销重做 + 语音输入），
 * 这里只负责草稿：打开时拷贝一份，编辑期间不改外面的值 —— 取消就是真的取消。
 */
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Code } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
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
const editorRef = ref<{ getView: () => { state: { selection: { main: { from: number; to: number } } }; dispatch: (spec: unknown) => void; focus: () => void } } | null>(null)

/**
 * 在光标处插入一段文本（提示词面板的变量按钮用）。
 * 编辑区的选区就是用户当前的光标；没有光标时追加到末尾。
 */
function insertText(text: string) {
  const view = editorRef.value?.getView()
  if (!view) {
    draft.value = (draft.value || '') + text
    return
  }
  const doc = draft.value || ''
  const sel = view.state.selection.main
  const from = Math.min(sel.from, doc.length)
  const to = Math.min(sel.to, doc.length)
  draft.value = doc.slice(0, from) + text + doc.slice(to)
  // 让编辑器状态跟上新草稿，并把光标放到插入内容之后
  view.dispatch({ changes: { from, to, insert: text }, selection: { anchor: from + text.length } })
  view.focus()
}

defineExpose({ insertText })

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
/* .bs-body 不带内边距，内容方自己加（见 BottomSheet 的注释）。 */
.cem-body {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  padding: var(--space-4) var(--space-5);
}

/* 编辑区铺满整个抽屉/卡片，内容区做成直角矩形：带圆角时边框在左上角
   会缺一块（CodeMirror 自己画的圆角边框和滚动区叠在一起）。 */
.cem-body :deep(.task-script-editor),
.cem-body :deep(.tse-host) {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

.cem-body :deep(.cm-editor) {
  flex: 1;
  min-height: calc(40 * var(--dp));
  max-height: none;
  border-radius: 0;
}

.cem-body :deep(.cm-scroller) {
  overflow: auto;
}
</style>
