<template>
  <aside class="pdf-trans-panel" :class="{ 'is-empty': !pages.length }">
    <header class="pdf-trans-head">
      <Languages :size="14" />
      <span class="pdf-trans-title">{{ t('file.pdfTrans.title') }}</span>
      <span class="pdf-trans-count" v-if="blockCount > 0">{{ doneCount }} / {{ blockCount }}</span>
      <span class="pdf-trans-spacer" />
      <label
        class="pdf-trans-orig-toggle"
        :title="showOriginal ? t('file.pdfTrans.hideOriginal') : t('file.pdfTrans.showOriginal')"
      >
        <span class="pdf-trans-orig-label">{{ t('file.pdfTrans.original') }}</span>
        <span class="settings-item__switch">
          <input
            v-model="showOriginal"
            type="checkbox"
            class="settings-item__switch-input"
            :aria-label="t('file.pdfTrans.original')"
          />
          <span class="settings-item__switch-track"></span>
        </span>
      </label>
    </header>

    <div v-if="!pages.length" class="pdf-trans-empty">
      {{ loading ? t('common.loading') : emptyText }}
    </div>

    <!-- data-quotable is what makes a drag here surface the same
         「讨论 / 引用」 menu as chat and the other file previews (see
         quotableContainer in useQuoteQuestion). Without it a selection in the
         translation is invisible to the quote system. -->
    <div v-else class="pdf-trans-body" ref="bodyRef" data-quotable :data-file-path="filePath">
      <section v-for="page in pages" :key="page.page" class="pdf-trans-page">
        <div class="pdf-trans-page-label">{{ t('file.pdfTrans.page', { n: page.page }) }}</div>
        <p v-if="page.kind === 'image' && !(page.blocks && page.blocks.length)" class="pdf-trans-note">
          {{ pageNote(page) }}
        </p>
        <p
          v-for="block in page.blocks || []"
          :key="block.id"
          class="pdf-trans-block"
          :class="{ 'is-selected': block.id === selectedId }"
          :data-block-id="block.id"
          @click="$emit('pick', block)"
        >
          <span class="pdf-trans-zh">{{ textOf(block) }}</span>
          <span v-if="showOriginal" class="pdf-trans-en">{{ block.text }}</span>
        </p>
      </section>
    </div>
  </aside>
</template>

<script setup>
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Languages } from 'lucide-vue-next'

const { t } = useI18n()

const props = defineProps({
  /** 按页的段落（来自 /api/fs/pdf-text），每块带坐标。 */
  pages: { type: Array, default: () => [] },
  /** block.id -> 已译好的中文；缺的表示还没翻（或正在翻）。 */
  translations: { type: Object, default: () => ({}) },
  /** 正在翻译的块 id 集合。 */
  pending: { type: Object, default: () => ({}) },
  /** 当前选中的块 id（点右侧 → 左边高亮的那一段）。 */
  selectedId: { type: String, default: '' },
  loading: Boolean,
  filePath: { type: String, default: '' },
})

defineEmits(['pick'])

const bodyRef = ref(null)

/** 是否在译文下面同时显示原文；默认只显示译文。 */
const showOriginal = ref(false)

/** 总块数 / 已译数 —— 翻译是一段一段来的，所以进度要能看见。 */
const blockCount = computed(() =>
  props.pages.reduce((n, p) => n + (p.blocks?.length || 0), 0))

const doneCount = computed(() => Object.keys(props.translations).length)

const emptyText = computed(() => t('file.pdfTrans.noText'))

/**
 * 一块显示什么：译好了显示译文，正在翻显示「翻译中…」，都没则显示原文。
 *
 * 显示原文而不是留空：一块还没轮到的译文，用户仍然能读到内容，不会看到
 * 一屏空白。
 */
function textOf(block) {
  if (props.translations[block.id]) return props.translations[block.id]
  if (props.pending[block.id]) return t('file.pdfTrans.translating')
  return block.text
}

/**
 * 图片页还没变成文字时显示什么：认字失败的原因，或「翻译中…」。
 * 后端明确说没有能看图的模型时，这一页必须有句话，不能空着。
 */
function pageNote(page) {
  if (page.error) return page.error
  return t('file.pdfTrans.translating')
}
</script>

<style scoped>
.pdf-trans-panel {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  height: 100%;
  border-left: 1px solid var(--border-color);
  background: var(--bg-primary);
}

.pdf-trans-head {
  display: flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  padding: calc(8 * var(--dp)) calc(12 * var(--dp));
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}
.pdf-trans-title { font-size: var(--font-size-sm, 12px); font-weight: 600; }
.pdf-trans-count { font-size: var(--font-size-xs, 11px); color: var(--text-hint); }
.pdf-trans-spacer { flex: 1; }
.pdf-trans-orig-toggle {
  display: inline-flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  flex-shrink: 0;
  cursor: pointer;
  color: var(--text-secondary);
  font-size: var(--font-size-xs, 11px);
  user-select: none;
}
.pdf-trans-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: calc(24 * var(--dp));
  color: var(--text-hint);
  font-size: var(--font-size-sm, 12px);
  text-align: center;
}

.pdf-trans-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: calc(10 * var(--dp)) calc(12 * var(--dp));
  user-select: text;
}
.pdf-trans-page + .pdf-trans-page { margin-top: calc(18 * var(--dp)); }
.pdf-trans-page-label {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
  margin-bottom: calc(6 * var(--dp));
}
.pdf-trans-note {
  margin: 0 0 calc(10 * var(--dp));
  padding: calc(6 * var(--dp)) calc(8 * var(--dp));
  border-radius: var(--radius-sm, 4px);
  background: var(--bg-tertiary);
  color: var(--text-hint);
  font-size: var(--font-size-sm, 12px);
  line-height: 1.6;
}
.pdf-trans-block {
  margin: 0 0 calc(10 * var(--dp));
  font-size: var(--font-size-sm, 12px);
  line-height: 1.75;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-primary);
  cursor: pointer;
  border-radius: var(--radius-sm, 4px);
  padding: calc(2 * var(--dp)) calc(4 * var(--dp));
  margin-left: calc(-4 * var(--dp));
  transition: background .12s;
}
/* 中英对照：译文在上，原文缩一格、浅色压在下面，一眼能对上。 */
.pdf-trans-zh { display: block; }
.pdf-trans-en {
  display: block;
  margin-top: calc(2 * var(--dp));
  padding-left: calc(10 * var(--dp));
  border-left: 2px solid var(--border-color);
  font-size: var(--font-size-xs, 11px);
  line-height: 1.6;
  color: var(--text-secondary);
}
.pdf-trans-block:hover { background: var(--bg-tertiary); }
.pdf-trans-block.is-selected {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}
</style>
