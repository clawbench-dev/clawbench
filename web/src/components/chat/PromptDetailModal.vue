<template>
  <!-- 提示词详情：点「这一步的提示词」那一行后弹出，正文直接平铺渲染后的
       Markdown（ContentBlocks + .markdown-body 排版，不套气泡壳），不是另写
       一份纯文本预览。正文通过默认插槽由 ChatMessageItem 传入，这样它注入的
       chatRender 渲染函数与气泡同源。 -->
  <ModalDialog :open="open" size="wide" :z-index="2500" @close="$emit('close')">
    <template #header>
      <span class="modal-header-icon"><Megaphone :size="16" aria-hidden="true" /></span>
      <span class="modal-title">{{ title || t('chat.message.promptDetailTitle') }}</span>
    </template>
    <div class="prompt-detail-body">
      <slot />
    </div>
    <template #footer>
      <button class="fbtn fbtn--lg" type="button" @click="$emit('close')">{{ t('common.close') }}</button>
      <CopyButton
        v-if="text"
        :text="text"
        class="fbtn fbtn--lg"
        :label="t('common.copy')"
        title-key="common.copy"
        copied-key="common.copied"
        :duration="2000"
      />
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { Megaphone } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import CopyButton from '@/components/common/CopyButton.vue'

defineProps<{
  open: boolean
  /** 完整提示词原文（复制用）。 */
  text: string
  /** 不传用默认标题「这一步的提示词」。 */
  title?: string
}>()

defineEmits<{ close: [] }>()

const { t } = useI18n()
</script>

<style scoped>
/* ModalDialog 的 .modal-body 没有内边距，每个消费方自己补（与 ChatMetadataModal 同档）。
   底色取助手消息气泡同一档 --bg-tertiary，正文像一块气泡浮在弹窗里。 */
.prompt-detail-body {
  padding: var(--space-4) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  background: var(--bg-tertiary);
}
</style>
