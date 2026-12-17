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
            v-model="showOriginalChecked"
            type="checkbox"
            class="settings-item__switch-input"
            :aria-label="t('file.pdfTrans.original')"
          />
          <span class="settings-item__switch-track"></span>
        </span>
      </label>
      <button
        class="pdf-trans-close"
        type="button"
        :title="t('common.close')"
        :aria-label="t('common.close')"
        @click="$emit('close')"
      >
        <X :size="13" />
      </button>
    </header>

    <div v-if="!pages.length" class="pdf-trans-empty">
      {{ loading ? t('common.loading') : emptyText }}
    </div>

    <!-- data-quotable is what makes a drag here surface the same
         「讨论 / 引用」 menu as chat and the other file previews (see
         quotableContainer in useQuoteQuestion). Without it a selection in the
         translation is invisible to the quote system. -->
    <div v-else class="pdf-trans-body" ref="bodyRef" data-quotable :data-file-path="filePath">
      <section v-for="page in pages" :key="page.page" class="pdf-trans-page" v-bind="pageObserveAttrs(page)">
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
          <!-- 译文按 Markdown 渲染：图片页是模型认出来的，它被要求用
               ## 标题、- 列表、表格排版，照搬源码会把那些符号显示出来。
               原文仍是纯文本（PDF 提取出来的没有 Markdown）。 -->
          <span class="pdf-trans-zh" v-html="textHtml(block)"></span>
          <span v-if="showOriginal" class="pdf-trans-en">{{ block.text }}</span>
        </p>
      </section>
    </div>
  </aside>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Languages, X } from 'lucide-vue-next'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { escapeHtml } from '@/utils/html'

const { t } = useI18n()

/** 是否在译文下面同时显示原文；默认只显示译文。 */
const showOriginal = ref(false)
const showOriginalChecked = computed({
  get: () => showOriginal.value,
  set: (v) => { showOriginal.value = !!v },
})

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
  /**
   * 懒翻译：一块进入可视区后才向父组件要它的译文（emit `need`）。
   * 没有这一步，打开一份 100 段的 PDF 会把 100 段逐块串行送给模型。
   */
  lazy: { type: Boolean, default: true },
})

/** 总块数 / 已译数 —— 翻译是一段一段来的，所以进度要能看见。 */
const blockCount = computed(() =>
  props.pages.reduce((n, p) => n + (p.blocks?.length || 0), 0))

const doneCount = computed(() => Object.keys(props.translations).length)

const emptyText = computed(() => t('file.pdfTrans.noText'))

const emit = defineEmits(['pick', 'close', 'need', 'need-page'])

const bodyRef = ref(null)

/** 已经报给父组件要过的块 id：只报一次，父组件负责去重（已在翻/已翻好）。 */
let requested = new Set()
/** 上一次同步时的 pages 引用：换了引用 = 换了一份文档。 */
let lastPages = null
/** 可视区观察器：一块进入可视区就向父组件要它的译文（emit `need`）。 */
let blockObserver = null
/** 正在被观察的块元素（块 id → 元素）。 */
const watchedEls = new Map()
/** 图片页（无文字块）：页元素进入可视区时才认字。 */
let pageObserver = null
const watchedPages = new Map()
/** 图片页元素是否已经进过视口（认字由父组件派发，进了就不用再观察）。 */
const pageSeen = new WeakSet()

function pageNeedsRecognition(page) {
  return !(page.kind !== 'image' || page.blocks?.length || page.error || page.ocrRequested || page.ocrPending)
}

function pageObserveAttrs(page) {
  if (!props.lazy || typeof IntersectionObserver === 'undefined') return {}
  if (!pageNeedsRecognition(page)) return {}
  return { 'data-pdf-trans-page': String(page.page) }
}

function unobservePage(pageNum) {
  const el = watchedPages.get(pageNum)
  if (!el) return
  watchedPages.delete(pageNum)
  pageObserver?.unobserve(el)
}

function onPageVisible(entries) {
  for (const entry of entries) {
    if (!isMeaningfullyVisible(entry)) continue
    const el = entry.target
    const num = Number(el.dataset?.pdfTransPage)
    if (!num) continue
    pageSeen.add(el)
    unobservePage(num)
    const page = props.pages.find((p) => p.page === num)
    if (!page || !pageNeedsRecognition(page)) continue
    emit('need-page', num)
  }
}

function syncObservedPages(rootEl) {
  const live = new Set()
  for (const p of props.pages) {
    if (pageNeedsRecognition(p)) live.add(p.page)
  }
  for (const [num, el] of [...watchedPages]) {
    if (!el.isConnected || !live.has(num)) unobservePage(num)
  }
  if (!live.size) return
  if (!pageObserver) {
    pageObserver = new IntersectionObserver(onPageVisible, {
      root: rootEl,
      rootMargin: '100px 0px',
    })
  }
  for (const el of rootEl.querySelectorAll('[data-pdf-trans-page]')) {
    const num = Number(el.dataset.pdfTransPage)
    if (!live.has(num) || pageSeen.has(el)) continue
    if (watchedPages.get(num) === el) continue
    unobservePage(num)
    watchedPages.set(num, el)
    pageObserver.observe(el)
  }
}

function needsTranslation(block) {
  return !props.translations[block.id] && !props.pending[block.id]
}

function unobserveBlock(id) {
  const el = watchedEls.get(id)
  if (!el) return
  watchedEls.delete(id)
  blockObserver?.unobserve(el)
}

/**
 * Is the entry meaningfully visible? A block taller than the panel (or a very
 * short panel) touches the root with a tiny intersection ratio even when only
 * its edge is in view; treating that as "visible" would enqueue the whole
 * document at once. Require either a real share of the block inside the view
 * or a real share of the panel covered by the block.
 */
function isMeaningfullyVisible(entry) {
  if (!entry.isIntersecting) return false
  const blockHeight = entry.boundingClientRect?.height || 0
  const rootHeight = entry.rootBounds?.height || 0
  const ratio = typeof entry.intersectionRatio === 'number' ? entry.intersectionRatio : 1
  if (ratio >= 0.5) return true
  // Taller than half the panel: count it once it fills half of the panel.
  const visiblePx = entry.intersectionRect?.height || 0
  return blockHeight > rootHeight && rootHeight > 0 && visiblePx >= rootHeight * 0.5
}

function onBlockVisible(entries) {
  for (const entry of entries) {
    if (!isMeaningfullyVisible(entry)) continue
    const el = entry.target
    const id = el.dataset?.blockId || ''
    if (!id) continue
    unobserveBlock(id)
    if (requested.has(id)) continue
    const page = props.pages.find((p) => (p.blocks || []).some((b) => b.id === id))
    const block = page?.blocks?.find((b) => b.id === id)
    if (!block || !needsTranslation(block)) continue
    requested.add(id)
    emit('need', id)
  }
}

/**
 * 每次渲染后同步观察列表：新出现的未译块开始观察；已译好或正在翻的块取消
 * 观察；页数据整体替换（换文件）时清掉旧请求记录。环境没有
 * IntersectionObserver（jsdom）时什么都不做——没有懒翻，由父组件照常翻译。
 */
function syncObservedBlocks() {
  if (!props.lazy) return
  if (typeof IntersectionObserver === 'undefined') return
  const rootEl = bodyRef.value
  if (!rootEl) return

  // 页数据换了（文件切换 / 新请求）：上一份文档的请求记录整体作废。
  if (props.pages !== lastPages) {
    lastPages = props.pages
    requested = new Set()
  }

  if (!blockObserver) {
    blockObserver = new IntersectionObserver(onBlockVisible, {
      root: rootEl,
      rootMargin: '100px 0px',
    })
  }
  const blocks = new Map()
  for (const p of props.pages) {
    for (const b of p.blocks || []) blocks.set(b.id, b)
  }
  for (const [id, el] of [...watchedEls]) {
    if (!el.isConnected || !blocks.has(id)) unobserveBlock(id)
  }
  for (const el of rootEl.querySelectorAll('.pdf-trans-block')) {
    const id = el.dataset?.blockId || ''
    const block = blocks.get(id)
    if (!block) continue
    if (!needsTranslation(block) || requested.has(id)) {
      unobserveBlock(id)
      continue
    }
    if (watchedEls.get(id) === el) continue
    unobserveBlock(id)
    watchedEls.set(id, el)
    blockObserver.observe(el)
  }
  syncObservedPages(rootEl)
}

watch(
  () => [props.pages, props.translations, props.pending],
  () => { nextTick(syncObservedBlocks) },
  { immediate: true },
)

onMounted(() => {
  // A freshly mounted observer must see the existing blocks even though the
  // ref callbacks have already run (the watch above may have run before mount).
  nextTick(syncObservedBlocks)
})
onBeforeUnmount(() => {
  blockObserver?.disconnect()
  blockObserver = null
  pageObserver?.disconnect()
  pageObserver = null
  watchedEls.clear()
  watchedPages.clear()
  requested = new Set()
  lastPages = null
})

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
 * 同一块内容，渲染成 HTML：译文走 Markdown，未译/翻译中仍是纯文本。
 *
 * 只对译文开 Markdown：原文是 PDF 里抠出来的（或模型照图抄的），里面的
 * `#`、`*`、`|` 就是字符本身，渲染它会把公式和代码改样。译文是我们让模型
 * 排的版，才需要按 Markdown 解释。
 */
function textHtml(block) {
  if (props.translations[block.id]) {
    return renderMarkdownHtml(props.translations[block.id], {
      sanitize: true,
      skipEnhancements: true,
      wrapTables: false,
    })
  }
  return `<p>${escapeHtml(textOf(block))}</p>`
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
.pdf-trans-close {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  padding: calc(2 * var(--dp));
  border: none;
  border-radius: var(--radius-xs, 3px);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.pdf-trans-close:hover {
  background: var(--bg-tertiary);
  color: var(--text-primary);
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
/* 译文是渲染后的 Markdown（图片页由模型排版）：块级元素要挤进这一块
   的小字号节奏里，不然 .markdown-body 的默认外边距会把一块撑成一篇。 */
.pdf-trans-zh :deep(p),
.pdf-trans-zh :deep(ul),
.pdf-trans-zh :deep(ol),
.pdf-trans-zh :deep(blockquote),
.pdf-trans-zh :deep(pre),
.pdf-trans-zh :deep(table) {
  margin: calc(4 * var(--dp)) 0;
  font-size: inherit;
  line-height: inherit;
  color: inherit;
}
.pdf-trans-zh :deep(h1),
.pdf-trans-zh :deep(h2),
.pdf-trans-zh :deep(h3),
.pdf-trans-zh :deep(h4),
.pdf-trans-zh :deep(h5),
.pdf-trans-zh :deep(h6) {
  margin: calc(6 * var(--dp)) 0 calc(3 * var(--dp));
  font-size: inherit;
  line-height: inherit;
  font-weight: var(--font-weight-semibold);
  border: 0;
  padding: 0;
  color: inherit;
}
.pdf-trans-zh :deep(> :first-child) { margin-top: 0; }
.pdf-trans-zh :deep(> :last-child) { margin-bottom: 0; }
.pdf-trans-zh :deep(ul),
.pdf-trans-zh :deep(ol) { padding-left: calc(18 * var(--dp)); }
.pdf-trans-zh :deep(li) { margin: calc(2 * var(--dp)) 0; }
.pdf-trans-zh :deep(code) {
  font-size: 0.95em;
  padding: 0 2px;
  border-radius: var(--radius-xs, 3px);
  background: var(--bg-tertiary);
}
.pdf-trans-zh :deep(pre) {
  padding: calc(6 * var(--dp)) calc(8 * var(--dp));
  border-radius: var(--radius-sm, 4px);
  background: var(--bg-tertiary);
  overflow-x: auto;
  white-space: pre;
}
.pdf-trans-zh :deep(table) {
  border-collapse: collapse;
  width: 100%;
}
.pdf-trans-zh :deep(th),
.pdf-trans-zh :deep(td) {
  padding: calc(2 * var(--dp)) calc(4 * var(--dp));
  border: 1px solid var(--border-color);
  text-align: left;
}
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
