<template>
  <!-- Shared shell for the two per-agent capability drawers (MCP, skills).
       Same skeleton in both: title + one-line explanation, a control strip,
       one scrolling checklist, and a footer with the live count. The two
       contents differ, the chrome must not. -->
  <BottomSheet :open="open" auto @close="emit('close')">
    <template #header>
      <span class="bs-header-icon">
        <component :is="icon" :size="16" />
      </span>
      <span class="bs-header-title">{{ title }}</span>
    </template>

    <div class="cap-drawer">
      <div class="cap-drawer__top">
        <p class="cap-drawer__sub">{{ subtitle }}</p>
        <div v-if="$slots.toolbar" class="cap-drawer__toolbar">
          <slot name="toolbar" />
        </div>
        <slot name="banner" />
      </div>
      <div class="cap-drawer__list">
        <slot />
      </div>
    </div>

    <template #footer>
      <span class="cap-drawer__count">{{ countText }}</span>
      <!-- 只读时底部只给「关闭」：橙色的主按钮在别处是「保存」，只读里留着会让人以为能提交。 -->
      <button
        type="button"
        :class="readonly ? 'fbtn fbtn--lg' : 'fbtn fbtn--lg fbtn-primary'"
        data-action="capability-done"
        @click="emit('close')"
      >
        {{ readonly ? t('common.close') : t('common.done') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import type { Component } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import '@/assets/modal-footer-btn.css'

defineProps<{
  open: boolean
  icon: Component
  title: string
  subtitle: string
  /** Footer summary, e.g. "已启用 2 / 5 个服务". */
  countText: string
  /** View-only: the footer's primary action becomes a plain close button. */
  readonly?: boolean
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
</script>

<style scoped>
.cap-drawer {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

/* .bs-body has no padding of its own (see BottomSheet): every consumer adds
   its own. This one insets the explanation and the control strip, while the
   list stays flush so its hairlines run the full width. */
.cap-drawer__top {
  flex: none;
  padding: var(--space-5) var(--space-7) var(--space-3);
}

.cap-drawer__sub {
  margin: 0 0 var(--space-4);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-muted);
}

.cap-drawer__toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-wrap: wrap;
}

.cap-drawer__list {
  flex: 1;
  min-height: 0;
  /* Hug the content for a short list, cap the height for a long one so the
     sheet does not grow past the viewport and the toolbar stays put. `auto`
     mode alone would let the whole body scroll (toolbar included). The height
     cap is local on purpose: the shared `.settings-scroll-list` caps at 360dp
     for inline cards, which would make a drawer list needlessly short.
     `overscroll-behavior` is the part worth sharing: reaching the end of the
     list must not scroll the page behind the sheet. */
  max-height: 60vh;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding-bottom: var(--space-4);
}

.cap-drawer__count {
  flex: 1;
  min-width: 0;
  margin-right: var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
