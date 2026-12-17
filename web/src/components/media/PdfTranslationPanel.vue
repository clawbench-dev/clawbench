<template>
  <aside class="pdf-trans-panel" :class="{ 'is-empty': !pages.length }">
    <!-- 顶部状态：还在翻就扫一条，翻完/失败就停。绝对定位，不挤内容。 -->
    <BusyBar :visible="status === 'translating'" :label="t('file.pdfTrans.statusTranslating')" />
    <header class="pdf-trans-head">
      <Languages :size="14" />
      <span class="pdf-trans-title">{{ t('file.pdfTrans.title') }}</span>
      <span class="pdf-trans-count" v-if="blockCount > 0">{{ doneCount }} / {{ blockCount }}</span>
      <span v-if="statusText" class="pdf-trans-status" :class="`is-${status}`">
        <LoadingIndicator v-if="status === 'translating'" size="sm" inline />
        <span class="pdf-trans-status-text">{{ statusText }}</span>
      </span>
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
        <div class="pdf-trans-page-label">
          <span>{{ t('file.pdfTrans.page', { n: page.page }) }}</span>
          <!-- 这一页还有段在翻（或图片页在认字）就转个圈，翻完自动消失。 -->
          <LoadingIndicator v-if="pageBusy(page)" size="sm" inline />
        </div>
        <p v-if="page.kind === 'image' && !(page.blocks && page.blocks.length)" class="pdf-trans-note">
          {{ pageNote(page) }}
        </p>
        <p
          v-for="block in page.blocks || []"
          :key="block.id"
          class="pdf-trans-block"
          :class="{ 'is-selected': block.id === selectedId, 'is-pending': !!pending[block.id] }"
          :data-block-id="block.id"
          @click="$emit('pick', block)"
        >
          <!-- 正在翻：文字位置换成几条占位灰条（扫光由 .skeleton-block 承载），
               上面一行小转圈 + 「翻译中…」。占位条数按原文长短估，最多 3 条。 -->
          <template v-if="pending[block.id] && !translations[block.id]">
            <span class="pdf-trans-busy">
              <LoadingIndicator size="sm" inline />
              <span class="pdf-trans-busy-text">{{ t('file.pdfTrans.translating') }}</span>
            </span>
            <span class="pdf-trans-placeholder" aria-hidden="true">
              <i
                v-for="(w, i) in placeholderWidths(block)"
                :key="i"
                class="skeleton-block pdf-trans-placeholder-line"
                :style="{ width: w }"
              ></i>
            </span>
          </template>
          <!-- 译文按 Markdown 渲染：图片页是模型认出来的，它被要求用
               ## 标题、- 列表、表格排版，照搬源码会把那些符号显示出来。
               原文仍是纯文本（PDF 提取出来的没有 Markdown）。 -->
          <span v-else class="pdf-trans-zh" v-html="textHtml(block)"></span>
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
import BusyBar from '@/components/common/BusyBar.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { escapeHtml } from '@/utils/html'

const { t } = useI18n()

/** 图片页停留多久才算「真的在看这一页」：快速滚过的页不发认字请求。 */
const PAGE_RECOGNIZE_DELAY_MS = 200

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
  /** 当前选中块 id（点右侧 → 左边高亮的那一段）。 */
  selectedId: { type: String, default: '' },
  /**
   * 父组件在 PDF 页面上点中一段原文时加一：译文栏据此滚到 `selectedId` 那一段。
   * 用序号是因为同一段连点两次时 selectedId 没变，但用户确实想再看一次。
   */
  pickSeq: { type: Number, default: 0 },
  loading: Boolean,
  filePath: { type: String, default: '' },
  /** 当前文档里翻译失败的块数：顶部状态用它区分「翻完了」和「翻失败」。 */
  failed: { type: Number, default: 0 },
  /**
   * 懒翻译：只有眼前看得见的块才向父组件要译文（emit `visible`）。
   * 没有这一步，打开一份 100 段的 PDF 会把 100 段逐块串行送给模型。
   */
  lazy: { type: Boolean, default: true },
})

/** 总块数 / 已译数 —— 翻译是一段一段来的，所以进度要能看见。 */
const blockCount = computed(() =>
  props.pages.reduce((n, p) => n + (p.blocks?.length || 0), 0))

const doneCount = computed(() => Object.keys(props.translations).length)

/** 还在翻：有块在飞、正文还在抽，或某张图片页在认字。 */
const busy = computed(() =>
  Object.keys(props.pending).length > 0
  || props.loading
  || props.pages.some((p) => p.ocrPending))

/**
 * 顶部状态：translating（在翻）/ done（停下了）/ failed（一段都没翻成）/ ''（没东西可翻）。
 * 「停下」不是永久结束——用户滚到新的地方会自动接着翻，所以文案只说「已结束」。
 */
const status = computed(() => {
  if (busy.value) return 'translating'
  if (blockCount.value === 0 && !props.pages.some((p) => p.kind === 'image')) return ''
  if (props.failed > 0 && doneCount.value === 0) return 'failed'
  // 一段都没翻过（刚打开、还没滚到任何一段）：没有可说的状态，别急着说「已结束」。
  if (doneCount.value === 0) return ''
  return 'done'
})

const statusText = computed(() => {
  if (status.value === 'translating') return t('file.pdfTrans.statusTranslating')
  if (status.value === 'failed') return t('file.pdfTrans.statusFailed')
  if (status.value === 'done') return t('file.pdfTrans.statusDone')
  return ''
})

const emptyText = computed(() => t('file.pdfTrans.noText'))

const emit = defineEmits(['pick', 'close', 'visible', 'need-page'])

const bodyRef = ref(null)

/** 上一次同步时的 pages 引用：换了引用 = 换了一份文档。 */
let lastPages = null
/** 可视区观察器：盯着块进出视口，谁在眼前就报谁。 */
let blockObserver = null
/** 当前在视口里的块（block.id → 元素）。 */
const visibleEls = new Map()
/** 图片页（无文字块）：在视口里停留够久才认字。 */
let pageObserver = null
/** 图片页元素（page → 元素）。 */
const watchedPages = new Map()
/** 当前在视口里的图片页页码。 */
const visiblePages = new Set()
/** 图片页的「停留计时器」（page → timeout id）。 */
const pageTimers = new Map()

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

function clearPageTimer(pageNum) {
  const timer = pageTimers.get(pageNum)
  if (timer) {
    clearTimeout(timer)
    pageTimers.delete(pageNum)
  }
}

function onPageVisible(entries) {
  for (const entry of entries) {
    const el = entry.target
    const num = Number(el.dataset?.pdfTransPage)
    if (!num) continue
    if (!isMeaningfullyVisible(entry)) {
      visiblePages.delete(num)
      clearPageTimer(num)
      continue
    }
    visiblePages.add(num)
    if (pageTimers.has(num)) continue
    // 停留够久才算「在看这一页」：一路滚过去的一屏一屏不认字。
    pageTimers.set(num, setTimeout(() => {
      pageTimers.delete(num)
      if (!visiblePages.has(num)) return
      const page = props.pages.find((p) => p.page === num)
      if (!page || !pageNeedsRecognition(page)) return
      emit('need-page', num)
    }, PAGE_RECOGNIZE_DELAY_MS))
  }
}

function syncObservedPages(rootEl) {
  const live = new Set()
  for (const p of props.pages) {
    if (pageNeedsRecognition(p)) live.add(p.page)
  }
  for (const [num, el] of [...watchedPages]) {
    if (!rootEl.contains(el) || !live.has(num)) {
      clearPageTimer(num)
      visiblePages.delete(num)
      unobservePage(num)
    }
  }
  if (!live.size) return
  if (!pageObserver) {
    pageObserver = new IntersectionObserver(onPageVisible, {
      root: rootEl,
      rootMargin: '0px',
      threshold: [0, 0.5],
    })
  }
  for (const el of rootEl.querySelectorAll('[data-pdf-trans-page]')) {
    const num = Number(el.dataset.pdfTransPage)
    if (!live.has(num)) continue
    if (watchedPages.get(num) === el) continue
    unobservePage(num)
    watchedPages.set(num, el)
    pageObserver.observe(el)
  }
}

/**
 * 把「眼前看得见的块」按离视口中心由近到远报给父组件（emit `visible`）。
 *
 * 父组件据此决定下一段翻谁：翻完一段永远先翻用户眼睛正看着的那段，
 * 滚过去看过的段不留记录、不排队。
 */
function emitVisibleBlocks() {
  const root = bodyRef.value
  const rootRect = typeof root?.getBoundingClientRect === 'function' ? root.getBoundingClientRect() : null
  const center = rootRect && rootRect.height ? rootRect.top + rootRect.height / 2 : 0
  const items = []
  for (const [id, el] of visibleEls) {
    // `isConnected` is false for a component mounted detached (tests), so liveness
    // is "still inside this panel's body".
    if (!root?.contains(el)) {
      visibleEls.delete(id)
      continue
    }
    const rect = typeof el.getBoundingClientRect === 'function' ? el.getBoundingClientRect() : null
    const dist = rect && rect.height ? Math.abs(rect.top + rect.height / 2 - center) : 0
    items.push({ id, dist })
  }
  items.sort((a, b) => a.dist - b.dist)
  emit('visible', items.map((i) => i.id))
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
  let changed = false
  for (const entry of entries) {
    const el = entry.target
    const id = el.dataset?.blockId || ''
    if (!id) continue
    const visible = isMeaningfullyVisible(entry)
    if (visible && !visibleEls.has(id)) {
      visibleEls.set(id, el)
      changed = true
    } else if (!visible && visibleEls.has(id)) {
      visibleEls.delete(id)
      changed = true
    }
  }
  if (changed) emitVisibleBlocks()
}

/**
 * 每次渲染后同步观察列表：每一块都一直盯着（进出视口都要知道），图片页只盯
 * 还没认字的。页数据整体替换（换文件）时清掉旧的可见记录。环境没有
 * IntersectionObserver（jsdom）时什么都不做——没有懒翻，由父组件照常翻译。
 *
 * 这里刻意不跳过「已译好/正在翻」的块：用户滚走滚回时，父组件要靠这份可见
 * 名单判断「现在该翻谁」，名单缺人就等于丢了一次机会。
 */
function syncObservedBlocks() {
  if (!props.lazy) return
  if (typeof IntersectionObserver === 'undefined') return
  const rootEl = bodyRef.value
  if (!rootEl) return

  // 页数据换了（文件切换 / 新请求）：上一份文档的可见记录整体作废。
  if (props.pages !== lastPages) {
    const hadDoc = lastPages !== null
    lastPages = props.pages
    visibleEls.clear()
    visiblePages.clear()
    for (const num of [...pageTimers.keys()]) clearPageTimer(num)
    if (hadDoc) emit('visible', [])
  }

  if (!blockObserver) {
    blockObserver = new IntersectionObserver(onBlockVisible, {
      root: rootEl,
      rootMargin: '0px',
      threshold: [0, 0.5],
    })
  }
  const blocks = new Set()
  for (const p of props.pages) {
    for (const b of p.blocks || []) blocks.add(b.id)
  }
  for (const [id, el] of [...visibleEls]) {
    if (!rootEl.contains(el) || !blocks.has(id)) {
      visibleEls.delete(id)
      blockObserver.unobserve(el)
    }
  }
  for (const el of rootEl.querySelectorAll('.pdf-trans-block')) {
    const id = el.dataset?.blockId || ''
    if (!id || !blocks.has(id)) continue
    if (visibleEls.get(id) === el) continue
    blockObserver.observe(el)
  }
  syncObservedPages(rootEl)
}

watch(
  () => [props.pages, props.translations, props.pending],
  () => { nextTick(syncObservedBlocks) },
  { immediate: true },
)

/**
 * 在 PDF 页面上点了一段原文 → 右边滚到它对应的译文段。
 *
 * 只滚译文栏自己的滚动区（不碰别的祖先），直接写 scrollTop，不做平滑滚动：
 * 平滑滚动会和页面渲染抢时间，跳得慢半拍还落不到位置。
 *
 * 等一次渲染再滚：那一段可能刚从「翻译中」变成译文，高度变了，按旧位置滚会
 * 停在半截。
 */
function scrollBlockIntoView(id) {
  if (!id) return
  const root = bodyRef.value
  if (!root) return
  const el = root.querySelector(`[data-block-id="${id}"]`)
  if (!el) return
  const rootRect = root.getBoundingClientRect()
  const rect = el.getBoundingClientRect()
  // 按「目标块在内容里的位置」算，不按两次测量的差值：两次测量之间页面
  // 可能已经滚过（第一帧滚完，第二帧再测就是 0 了），差值会把第二帧的
  // 校正变成一次跳到底。
  const delta = rect.top - rootRect.top - root.clientTop
    + root.scrollTop + rect.height / 2 - root.clientHeight / 2
  const maxScroll = Math.max(0, root.scrollHeight - root.clientHeight)
  root.scrollTop = Math.min(maxScroll, Math.max(0, delta))
}

/**
 * 父组件每在 PDF 上点中一段原文，就把 pickSeq 加一 —— 译文栏据此滚到
 * `selectedId` 那一段。
 *
 * 用序号而不是盯着 selectedId 变：同一段连点两次，selectedId 没变，
 * 但用户确实想再看一次（中间可能已经把译文栏滚走了）。
 */
watch(() => props.pickSeq, async () => {
  if (!props.selectedId) return
  await nextTick()
  scrollBlockIntoView(props.selectedId)
  // 译文刚出来时高度会再变一次：再等一帧，按新高度校正一次位置。
  await nextTick()
  scrollBlockIntoView(props.selectedId)
})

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
  for (const num of [...pageTimers.keys()]) clearPageTimer(num)
  visibleEls.clear()
  visiblePages.clear()
  watchedPages.clear()
  lastPages = null
})

/** 这一页还有段在翻（或图片页在认字）→ 页标题旁边转个圈。 */
function pageBusy(page) {
  if (page.ocrPending) return true
  return (page.blocks || []).some((b) => !!props.pending[b.id] && !props.translations[b.id])
}

/**
 * 占位灰条的宽度：按原文长短估几行，最多 3 条，最后一条短一截——
 * 一眼看得出「这里正在生成一段文字」。
 */
function placeholderWidths(block) {
  const len = (block.text || '').length
  if (len < 60) return ['100%', '60%']
  if (len < 220) return ['100%', '92%', '60%']
  return ['100%', '94%', '58%']
}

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
  position: relative;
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
/* 顶部状态：在翻带一个小转圈，停下/失败只有文字，不转。 */
.pdf-trans-status {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  flex-shrink: 0;
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
  white-space: nowrap;
}
.pdf-trans-status.is-translating { color: var(--accent-color); }
.pdf-trans-status.is-failed { color: var(--color-orange, var(--text-secondary)); }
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
  display: flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
  margin-bottom: calc(6 * var(--dp));
}
/* 页标题里的小转圈：比 sm 档再小一点，才压得住 11px 的标签。 */
.pdf-trans-page-label :deep(.li-spinner) { --li-size: calc(10 * var(--dp)); }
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
/* 正在翻的那一段：淡主题色底（比「已选中」轻），里面是占位灰条。 */
.pdf-trans-block.is-pending {
  background: color-mix(in srgb, var(--accent-color) 7%, transparent);
  cursor: default;
}
.pdf-trans-busy {
  display: flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  margin-bottom: calc(5 * var(--dp));
  font-size: var(--font-size-xs, 11px);
  line-height: 1.4;
  color: var(--accent-color);
}
.pdf-trans-busy :deep(.li-spinner) { --li-size: calc(10 * var(--dp)); }
.pdf-trans-placeholder {
  display: flex;
  flex-direction: column;
  gap: calc(6 * var(--dp));
}
.pdf-trans-placeholder-line {
  --skeleton-radius: var(--radius-xs, 3px);
  height: calc(9 * var(--dp));
}
</style>
