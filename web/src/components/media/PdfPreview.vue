<template>
  <div class="pdf-preview-container">
    <!-- Pages -->
    <div class="pdf-pages-scroll" ref="scrollRef" @scroll="onScroll" @touchstart.passive="onTouchStart" @touchmove="onTouchMove" @touchend="onTouchEnd" @touchcancel="onTouchEnd" @wheel="onWheel">
      <div ref="innerRef" class="pdf-pages-inner" :style="pagesInnerStyle">
        <div
          v-for="page in pageCount"
          :key="page"
          class="pdf-page-wrapper"
          :data-page="page"
          :style="pageStyle(page)"
        >
          <canvas :ref="el => setCanvasRef(page, el)" class="pdf-page-canvas" width="0" height="0" />
          <div class="pdf-detail-layer" aria-hidden="true" />
          <!-- Transparent, selectable text over the canvas. This is the ONLY
               selectable content in a PDF preview: without it a drag selects
               nothing, so neither the quote bar nor find could ever trigger. -->
          <div
            :ref="el => setTextLayerRef(page, el)"
            class="pdf-text-layer"
            data-quotable
            :data-file-path="file.path"
          />
        </div>
      </div>
    </div>

    <SearchBar
      ref="searchBarRef"
      :open="!!searchOpen"
      :can-nav="searchTotal > 0"
      :match-text="searchCountText"
      :model-value="searchQuery"
      :case-sensitive="searchCaseSensitive"
      :regexp="searchRegexp"
      :whole-word="searchWholeWord"
      :labels="searchLabels"
      @input="onSearchInput"
      @prev="goPrevMatch"
      @next="goNextMatch"
      @close="closeSearch"
      @enter="onSearchEnter"
      @escape="closeSearch"
      @case-change="(v) => setSearchOption('caseSensitive', v)"
      @regexp-change="(v) => setSearchOption('regexp', v)"
      @word-change="(v) => setSearchOption('wholeWord', v)"
    />

    <!-- Global loading overlay. The PDF is a page, so the placeholder mimics a
         page of text on the viewer's own dark backdrop. -->
    <div v-if="loading" class="pdf-loading-overlay">
      <PanelSkeleton class="pdf-loading-skeleton" variant="text" :rows="12" :label="t('file.viewer.pdfLoading')" />
    </div>

    <!-- Error -->
    <div v-if="error" class="pdf-error">
      <FileX :size="48" />
      <div class="pdf-error-title">{{ t('file.viewer.pdfLoadFailed') }}</div>
      <div class="pdf-error-desc">{{ error }}</div>
      <button class="pdf-download-link" @click="handleDownload">
        <Download :size="14" />
        {{ t('common.download') }}
      </button>
    </div>
  </div>
</template>

<script setup>
import {
  Download, FileX,
} from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import SearchBar from '@/components/common/SearchBar.vue'
import { ref, computed, watch, onMounted, onUnmounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { buildLocalFileUrl, downloadFileByPath } from '@/utils/download.ts'
import { flashElement } from '@/utils/domFlash'
import {
  SEARCH_MARK_ACTIVE_CLASS,
  SEARCH_MARK_CLASS,
  buildSearchRegex,
  collectTextMatches,
  unwrapSearchMarks,
  wrapTextMatch,
} from '@/utils/documentSearch.ts'
import { countItemMatches, locatePageMatch } from '@/utils/pdfTextSearch.ts'
import {
  MAX_CANVAS_PIXELS,
  MAX_CANVAS_PIXELS_TOUCH,
  canvasOutputScale,
  containsPdfRegion,
  paddedPdfRegion,
  pickPagesToRelease,
  pinchPreviewTransform,
  visiblePdfRegion,
} from '@/utils/pdfRenderBudget.ts'

const MIN_SCALE = 0.25
const MAX_SCALE = 5.0
const RENDER_PADDING = 1
/** Re-render the visible pages this long after the last zoom step, so a run
 *  of Ctrl+wheel ticks costs one render instead of one per tick. */
const RERENDER_DELAY_MS = 120
const DETAIL_SCROLL_DELAY_MS = 80
/** Canvases kept painted; farther pages drop their bitmap (pdf.js's own viewer
 *  keeps a similar buffer). Visible pages are never dropped. */
const MAX_RENDERED_PAGES = 10
/** Page proxies requested per worker round trip when caching viewports. */
const VIEWPORT_BATCH = 32

function clampScale(value) {
  return Math.max(MIN_SCALE, Math.min(value, MAX_SCALE))
}

function maxCanvasPixels() {
  const coarse = typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches
  return coarse ? MAX_CANVAS_PIXELS_TOUCH : MAX_CANVAS_PIXELS
}

/** Resolve when the main thread is idle, so text layers (one measured span
 *  per text run) are not built in the middle of a drag. */
function whenIdle() {
  if (typeof window.requestIdleCallback !== 'function') return Promise.resolve()
  return new Promise((resolve) => window.requestIdleCallback(() => resolve(), { timeout: 300 }))
}

const { t } = useI18n()

const props = defineProps({
  file: Object,
  /** Inline find bar open state (owned by the file overlay, like the
      markdown/HTML previews). */
  searchOpen: Boolean,
})
const emit = defineEmits(['closeSearch'])

// PDF outline (bookmarks) for TOC
const outline = ref([])

// Flatten PDF outline tree into TocItem-like list.
// `out` is the shared accumulator passed down the recursion so every item gets
// a globally unique id (`pdf-toc-N`). A per-call local array would restart the
// counter at 0 for every sibling branch, producing duplicate ids — two TOC
// entries then match the same active id and highlight together.
function flattenOutline(items, level = 1, out = []) {
  for (const item of items) {
    const title = item.title || ''
    let page = 0
    // Try to extract page number from dest
    if (item.dest) {
      if (typeof item.dest === 'string') {
        // Named dest — resolve later; store as string for now
        page = -1 // marker: needs resolution
      } else if (Array.isArray(item.dest) && item.dest.length > 0) {
        // dest[0] is a page ref object
        page = -1 // will resolve below
      }
    }
    // pdfjs-dist: item.dest can be resolved via pdfDoc.getDestination()
    out.push({
      level,
      text: title,
      id: `pdf-toc-${out.length}`,
      line: page, // reuse 'line' as page number for TocDrawer compatibility
      _dest: item.dest,
    })
    if (item.items && item.items.length > 0) {
      flattenOutline(item.items, level + 1, out)
    }
  }
  return out
}

// Resolve page numbers for outline items
async function resolveOutlinePages(items) {
  if (!pdfDoc) return
  for (const item of items) {
    if (item._dest) {
      try {
        let dest = item._dest
        if (typeof dest === 'string') {
          dest = await pdfDoc.getDestination(dest)
        }
        if (Array.isArray(dest) && dest.length > 0) {
          const pageRef = dest[0]
          const pageIndex = await pdfDoc.getPageIndex(pageRef)
          item.line = pageIndex + 1 // 1-based page number
        }
      } catch {
        item.line = 0
      }
    }
    delete item._dest
  }
}

// PDF.js state
let pdfDoc = null
// Loaded module, kept so the text-layer / text-index paths can use it without
// re-importing per call.
let pdfjsLib = null
const pageCount = ref(0)
const currentPage = ref(1)
const scale = ref(1.0)
const loading = ref(true)
const error = ref('')

// DOM refs
const scrollRef = ref(null)
const innerRef = ref(null)
const canvasRefs = {}
const searchBarRef = ref(null)

// Text layer per page. Built once per page (positions are percentages, so a
// zoom only needs the CSS scale variable to change) — rebuilding would drop
// any search marks and lose the user's selection.
const textLayerRefs = {}
const textLayers = {}
const textLayerTasks = {}

// Per-page render bookkeeping to avoid concurrent renders of the same page.
// Both the scale watcher (renderVisiblePages) and the IntersectionObserver can
// request the same page at once; overlapping page.render() calls corrupt the
// canvas (e.g. appears upside down on first paint) until a later re-render.
const renderTasks = {} // pageNum -> RenderTask
const renderGen = {} // pageNum -> generation counter

// Observer for lazy rendering
let observer = null
/** pageNum -> scale the page was (or is being) rendered at. A page is stale,
 *  not missing, after a zoom: its old bitmap stays on screen, stretched by CSS,
 *  until the new one is ready. */
const renderedPages = new Map()
/** Pages whose canvas currently holds a bitmap (drawn and not released). */
const paintedPages = new Set()
/** Pages intersecting the observer's root margin, kept by the observer. */
const visiblePages = new Set()
let rerenderTimer = 0
let detailTimer = 0
let detailResizeObserver = null
let lastContainerWidth = 0
const detailJobs = new Map()
const paintedDetails = new Map()

// Viewport info per page (from pdf.getPage at scale=1) — the ROTATED viewport,
// i.e. the page as the viewer shows it (pdf.js applies the page's /Rotate).
const pageViewports = ref([])
// Rotation (/Rotate, degrees) per page, parallel to pageViewports. A block's
// coordinates from the server are in the page's own unrotated user space, so a
// /Rotate 90/270 page needs the box mapped through the rotation before it can
// be placed as a percentage of the displayed page.
const pageRotations = ref([])

// ── Find in document ────────────────────────────────────────────────────────
// The text layer is the only searchable text, but it exists only for rendered
// pages. Counting therefore runs against a per-page text index built from
// getTextContent() (no DOM), while the <mark> highlights are applied to every
// page whose text layer happens to be built.
const searchQuery = ref('')
const searchCaseSensitive = ref(false)
const searchRegexp = ref(false)
const searchWholeWord = ref(false)
/** Per-page match counts, 1-based (`counts[0]` unused). */
const searchCounts = ref([])
const searchActive = ref(0)
/** Per-page text items (index 0 unused). */
const pageTextItems = ref([])
let searchIndexPromise = null
let currentSearchRegex = null
/** page -> marks wrapped in that page's text layer. */
let marksByPage = {}

const searchTotal = computed(() => searchCounts.value.reduce((sum, n) => sum + (n || 0), 0))

const searchCountText = computed(() => {
  if (!searchQuery.value.trim()) return ''
  if (searchTotal.value === 0) return '0/0'
  return `${searchActive.value + 1}/${searchTotal.value}`
})

const searchLabels = computed(() => ({
  find: t('file.editor.searchPanel.find'),
  previous: t('file.editor.searchPanel.previous'),
  next: t('file.editor.searchPanel.next'),
  matchCase: t('file.editor.searchPanel.matchCase'),
  regexp: t('file.editor.searchPanel.regexp'),
  byWord: t('file.editor.searchPanel.byWord'),
  close: t('file.editor.searchPanel.close'),
}))

// Computed
const mediaUrl = computed(() =>
  buildLocalFileUrl(props.file.path)
)

const pagesInnerStyle = computed(() => {
  if (pageViewports.value.length === 0) return {}
  let maxW = 0
  for (const vp of pageViewports.value) {
    if (vp) maxW = Math.max(maxW, Math.ceil(vp.width * scale.value))
  }
  return maxW ? { minWidth: maxW + 'px' } : {}
})

// The text layer is laid out at scale 1 (positions are percentages of the
// page, font sizes are in PDF units), so zoom only has to publish the current
// scale as a CSS variable — see the .pdf-text-layer rules below.
//
// Explicit dimensions reserve page geometry even when a bitmap is absent or
// content-visibility skips its off-screen children.
function pageStyle(page) {
  const style = { '--total-scale-factor': String(scale.value) }
  const vp = pageViewports.value[page - 1]
  if (vp) {
    style.width = `${Math.max(1, Math.floor(vp.width * scale.value))}px`
    style.height = `${Math.max(1, Math.floor(vp.height * scale.value))}px`
  }
  return style
}

// Methods
function setCanvasRef(page, el) {
  if (el) canvasRefs[page] = el
  else delete canvasRefs[page]
}

function setTextLayerRef(page, el) {
  if (el) textLayerRefs[page] = el
  else delete textLayerRefs[page]
}

async function loadPdf() {
  loading.value = true
  error.value = ''
  renderedPages.clear()
  paintedPages.clear()
  visiblePages.clear()
  resetTextLayers()
  resetSearchState()

  try {
    // Use pdfjs-dist's *legacy* builds which bundle core-js polyfills for
    // older engines (mobile WebViews, Chrome < 133). The modern build hard
    // requires Uint8Array.prototype.toHex (Chromium 133+, used in worker for
    // PDF fingerprints), URL.parse (126+) and Promise.try (134+). The worker
    // must come from the same legacy tree or the handshake dies mid-parse.
    // Cost: worker grows ~50KB (core-js). On new engines, polyfills are no-ops.
    // 改用 legacy 构建（内嵌 core-js），兼容旧引擎。现代构建硬依赖
    // toHex/URL.parse/Promise.try，旧引擎上报错或永久转圈。主模块与 worker
    // 必须来自同一 legacy 树，否则握手中途失败。代价：worker +50KB。
    pdfjsLib = await import('pdfjs-dist/legacy/build/pdf.mjs')
    const workerUrl = await import('pdfjs-dist/legacy/build/pdf.worker.min.mjs?url')
    pdfjsLib.GlobalWorkerOptions.workerSrc = workerUrl.default || workerUrl

    const loadingTask = pdfjsLib.getDocument(mediaUrl.value)
    pdfDoc = await loadingTask.promise
    pageCount.value = pdfDoc.numPages
    currentPage.value = 1

    // Cache viewports at scale=1 for all pages. Fetched in batches: a single
    // Promise.all over a 1000-page document holds every page proxy at once,
    // while one round trip per page wastes the worker's batching. The batch
    // size keeps both bounded.
    const doc = pdfDoc
    const viewports = new Array(doc.numPages)
    const rotations = new Array(doc.numPages).fill(0)
    for (let start = 1; start <= doc.numPages; start += VIEWPORT_BATCH) {
      const end = Math.min(doc.numPages, start + VIEWPORT_BATCH - 1)
      await Promise.all(Array.from({ length: end - start + 1 }, async (_, i) => {
        const page = await doc.getPage(start + i)
        const vp = page.getViewport({ scale: 1 })
        viewports[start + i - 1] = vp
        rotations[start + i - 1] = ((vp.rotation % 360) + 360) % 360
      }))
      // Another file replaced this document while the batch was in flight.
      if (pdfDoc !== doc) return
    }
    pageViewports.value = viewports
    pageRotations.value = rotations

    loading.value = false
    await nextTick()

    // Extract PDF outline (bookmarks/TOC)
    try {
      const rawOutline = await pdfDoc.getOutline()
      if (rawOutline && rawOutline.length > 0) {
        const flat = flattenOutline(rawOutline)
        await resolveOutlinePages(flat)
        outline.value = flat
      } else {
        outline.value = []
      }
    } catch {
      outline.value = []
    }

    fitWidth()
    setupObserver()
    // Switching files resets the index/counts but keeps the query, so a bar
    // that is already open must be re-run against the new document.
    if (props.searchOpen && searchQuery.value) void runSearch()
  } catch (e) {
    loading.value = false
    error.value = e.message || t('upload.unknownError')
  }
}

async function renderPage(pageNum, force = false) {
  if (!pdfDoc || (renderedPages.get(pageNum) === scale.value && !force)) return
  const canvas = canvasRefs[pageNum]
  if (!canvas) return

  // Bump generation and cancel any in-flight render for this page so we never
  // have two page.render() calls drawing to the same canvas concurrently.
  const gen = (renderGen[pageNum] || 0) + 1
  renderGen[pageNum] = gen
  if (renderTasks[pageNum]) {
    renderTasks[pageNum].cancel()
    renderTasks[pageNum] = null
  }

  const renderScale = scale.value
  const doc = pdfDoc
  renderedPages.set(pageNum, renderScale)
  let offscreen = null

  try {
    const page = await doc.getPage(pageNum)
    if (renderGen[pageNum] !== gen || pdfDoc !== doc) return
    const viewport = page.getViewport({ scale: renderScale })

    // Backing store at the device pixel ratio, capped by a pixel budget: an
    // uncapped zoomed page on a ~3x phone asks for tens of megapixels.
    const outputScale = canvasOutputScale(
      viewport.width, viewport.height, window.devicePixelRatio || 1, maxCanvasPixels(),
    )
    // A page that already shows a bitmap (zoom re-render) is drawn off-screen
    // and swapped in when done. Resizing the visible canvas would blank it
    // for the whole render, which reads as flicker while zooming.
    if (paintedPages.has(pageNum)) offscreen = document.createElement('canvas')
    const target = offscreen || canvas
    target.width = Math.max(1, Math.floor(viewport.width * outputScale))
    target.height = Math.max(1, Math.floor(viewport.height * outputScale))
    const ctx = target.getContext('2d')
    if (!ctx || ctx.isContextLost?.()) throw new Error('PDF page canvas unavailable')
    // PDF.js clears the canvas before applying this transform. Pre-scaling
    // the context would also shrink that clear when outputScale is below 1.
    const transform = [outputScale, 0, 0, outputScale, 0, 0]
    const task = page.render({ canvasContext: ctx, viewport, transform })
    renderTasks[pageNum] = task
    await task.promise
    if (renderGen[pageNum] !== gen || pdfDoc !== doc) return
    if (ctx.isContextLost?.()) throw new Error('PDF page canvas lost')
    if (offscreen) {
      const display = canvas.getContext('2d')
      if (!display || display.isContextLost?.()) throw new Error('PDF display canvas unavailable')
      canvas.width = offscreen.width
      canvas.height = offscreen.height
      display.drawImage(offscreen, 0, 0)
    }
    paintedPages.add(pageNum)
    trimRenderedPages()

    await whenIdle()
    if (renderGen[pageNum] !== gen) return
    await ensureTextLayer(pageNum, page)
    if (currentSearchRegex) {
      applyPageHighlights(pageNum)
      applyActiveMark()
    }
  } catch {
    if (renderGen[pageNum] === gen) {
      renderedPages.delete(pageNum)
      if (!paintedPages.has(pageNum)) canvas.width = canvas.height = 0
    }
  } finally {
    if (offscreen) {
      offscreen.width = 0
      offscreen.height = 0
    }
    if (renderGen[pageNum] === gen && renderTasks[pageNum]) {
      renderTasks[pageNum] = null
    }
  }
}

function disposeDetailCanvas(canvas) {
  canvas.remove()
  canvas.width = canvas.height = 0
}

function cancelDetailJob(pageNum) {
  const job = detailJobs.get(pageNum)
  detailJobs.delete(pageNum)
  job?.task?.cancel()
}

function releaseDetail(pageNum) {
  cancelDetailJob(pageNum)
  const detail = paintedDetails.get(pageNum)
  if (detail) disposeDetailCanvas(detail.canvas)
  paintedDetails.delete(pageNum)
}

async function renderDetail(pageNum, layer, visible, width, height, dpr, maxPixels) {
  const renderScale = scale.value
  const painted = paintedDetails.get(pageNum)
  if (painted?.scale === renderScale && painted.dpr === dpr && containsPdfRegion(painted.region, visible)) {
    cancelDetailJob(pageNum)
    return
  }
  const pending = detailJobs.get(pageNum)
  if (pending?.scale === renderScale && pending.dpr === dpr && containsPdfRegion(pending.region, visible)) return

  cancelDetailJob(pageNum)
  const region = paddedPdfRegion(visible, width, height, dpr, maxPixels)
  const job = { region, scale: renderScale, dpr, task: null }
  const doc = pdfDoc
  detailJobs.set(pageNum, job)
  let canvas = null

  try {
    const page = await doc.getPage(pageNum)
    if (detailJobs.get(pageNum) !== job) return
    const cssWidth = region.right - region.left
    const cssHeight = region.bottom - region.top
    const ratio = canvasOutputScale(cssWidth, cssHeight, dpr, maxPixels)
    canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.floor(cssWidth * ratio))
    canvas.height = Math.max(1, Math.floor(cssHeight * ratio))
    Object.assign(canvas.style, {
      left: `${region.left}px`, top: `${region.top}px`,
      width: `${cssWidth}px`, height: `${cssHeight}px`,
    })
    const ctx = canvas.getContext('2d')
    if (!ctx || ctx.isContextLost?.()) return
    const viewport = page.getViewport({ scale: renderScale })
    const transform = [ratio, 0, 0, ratio, -region.left * ratio, -region.top * ratio]
    job.task = page.render({ canvasContext: ctx, viewport, transform })
    await job.task.promise
    if (detailJobs.get(pageNum) !== job || ctx.isContextLost?.()) return
    if (painted) disposeDetailCanvas(painted.canvas)
    layer.append(canvas)
    paintedDetails.set(pageNum, { ...job, canvas })
    canvas = null
  } catch {
    // A cancelled or failed detail leaves the page bitmap and any old detail
    // intact. The next viewport update can retry.
  } finally {
    if (canvas) disposeDetailCanvas(canvas)
    if (detailJobs.get(pageNum) === job) detailJobs.delete(pageNum)
  }
}

function renderVisibleDetails() {
  const scroller = scrollRef.value
  if (!scroller || !pdfDoc || pinch || rerenderTimer) return
  const bounds = scroller.getBoundingClientRect()
  const left = bounds.left + scroller.clientLeft
  const top = bounds.top + scroller.clientTop
  const view = { left, top, right: left + scroller.clientWidth, bottom: top + scroller.clientHeight }
  const dpr = window.devicePixelRatio || 1
  const maxPixels = maxCanvasPixels()
  const needed = new Set()
  for (const pageNum of visiblePages) {
    const wrapper = canvasRefs[pageNum]?.parentElement
    const vp = pageViewports.value[pageNum - 1]
    if (!wrapper || !vp) continue
    const region = visiblePdfRegion(wrapper.getBoundingClientRect(), view)
    if (!region) continue
    if (!renderedPages.has(pageNum)) void renderPage(pageNum)
    const width = vp.width * scale.value
    const height = vp.height * scale.value
    if (canvasOutputScale(width, height, dpr, maxPixels) >= dpr) continue
    needed.add(pageNum)
    void renderDetail(pageNum, wrapper.querySelector('.pdf-detail-layer'), region, Math.floor(width), Math.floor(height), dpr, maxPixels)
  }
  for (const pageNum of new Set([...paintedDetails.keys(), ...detailJobs.keys()])) {
    if (!needed.has(pageNum)) releaseDetail(pageNum)
  }
}

function scheduleDetails() {
  clearTimeout(detailTimer)
  detailTimer = setTimeout(renderVisibleDetails, DETAIL_SCROLL_DELAY_MS)
}

/**
 * Drop a page's bitmap. The canvas keeps its CSS size, so layout and scroll
 * position are unchanged; the page repaints when it scrolls back into range.
 */
function releasePage(pageNum) {
  renderGen[pageNum] = (renderGen[pageNum] || 0) + 1
  if (renderTasks[pageNum]) {
    renderTasks[pageNum].cancel()
    renderTasks[pageNum] = null
  }
  renderedPages.delete(pageNum)
  paintedPages.delete(pageNum)
  releaseDetail(pageNum)
  const canvas = canvasRefs[pageNum]
  if (canvas) {
    canvas.width = 0
    canvas.height = 0
  }
}

/** Keep at most MAX_RENDERED_PAGES painted, releasing the farthest first. */
function trimRenderedPages() {
  const release = pickPagesToRelease(
    renderedPages.keys(), visiblePages, currentPage.value, MAX_RENDERED_PAGES, RENDER_PADDING,
  )
  for (const pageNum of release) releasePage(pageNum)
}

/**
 * Build the selectable text overlay for a page (once per page).
 *
 * `getViewport({scale: 1})` on purpose: every geometry the text layer emits is
 * either a percentage of the page or a font size in PDF units, so the current
 * zoom is applied purely through `--total-scale-factor` (see pageStyle).
 * That keeps the layer valid across zoom changes instead of rebuilding it.
 */
async function ensureTextLayer(pageNum, page) {
  if (textLayerTasks[pageNum]) return textLayerTasks[pageNum]
  const container = textLayerRefs[pageNum]
  if (!container || !pdfjsLib) return
  const task = (async () => {
    const layer = new pdfjsLib.TextLayer({
      textContentSource: page.streamTextContent(),
      container,
      viewport: page.getViewport({ scale: 1 }),
    })
    textLayers[pageNum] = layer
    await layer.render()
  })()
  textLayerTasks[pageNum] = task
  try {
    await task
  } catch {
    // Allow a retry on the next render request.
    delete textLayerTasks[pageNum]
    delete textLayers[pageNum]
  }
}

/** Drop every built text layer (file switch / teardown). */
function resetTextLayers() {
  for (const key of Object.keys(textLayerTasks)) {
    textLayers[key]?.cancel?.()
    delete textLayerTasks[key]
    delete textLayers[key]
  }
  for (const key of Object.keys(textLayerRefs)) {
    if (textLayerRefs[key]) textLayerRefs[key].textContent = ''
  }
  marksByPage = {}
}

// ── Find: index, counting, highlighting ─────────────────────────────────────

function resetSearchState() {
  searchIndexPromise = null
  pageTextItems.value = []
  searchCounts.value = []
  searchActive.value = 0
  currentSearchRegex = null
  marksByPage = {}
}

/**
 * Per-page text items, built once per document.
 *
 * `getTextContent()` runs in the pdf.js worker and never touches the DOM, so
 * this stays cheap for documents whose pages are far from the viewport — the
 * alternative (building every text layer up front) would cost a span + canvas
 * measurement per text item on every page.
 */
function buildSearchIndex() {
  if (searchIndexPromise) return searchIndexPromise
  searchIndexPromise = (async () => {
    const items = []
    for (let i = 1; i <= pageCount.value; i++) {
      try {
        const page = await pdfDoc.getPage(i)
        const content = await page.getTextContent()
        items[i] = content.items
          .map((it) => (typeof it.str === 'string' ? it.str : ''))
          .filter((s) => s.length > 0)
      } catch {
        items[i] = []
      }
    }
    pageTextItems.value = items
  })()
  return searchIndexPromise
}

async function runSearch() {
  clearSearchMarks()
  searchCounts.value = []
  searchActive.value = 0
  const query = searchQuery.value
  if (!query.trim() || !pdfDoc) {
    currentSearchRegex = null
    return
  }
  await buildSearchIndex()
  // A newer keystroke superseded this run while the index was building.
  if (searchQuery.value !== query) return

  const re = buildSearchRegex(query, {
    caseSensitive: searchCaseSensitive.value,
    regexp: searchRegexp.value,
    wholeWord: searchWholeWord.value,
  })
  currentSearchRegex = re
  const counts = []
  for (let i = 1; i <= pageCount.value; i++) {
    counts[i] = countItemMatches(pageTextItems.value[i], re)
  }
  searchCounts.value = counts
  // Every built text layer, including pages whose canvas was released: their
  // text stays selectable, so their matches must stay marked.
  for (const key of Object.keys(textLayers)) applyPageHighlights(Number(key))
  applyActiveMark()
}

/** Wrap every match inside one page's text layer. */
function applyPageHighlights(pageNum) {
  const container = textLayerRefs[pageNum]
  if (!container || !currentSearchRegex) return
  unwrapSearchMarks(container, SEARCH_MARK_CLASS)
  const matches = collectTextMatches(container, currentSearchRegex)
  const marks = []
  // Reverse order: wrapping splits text nodes, so earlier offsets stay valid
  // only when later matches are wrapped first.
  for (let i = matches.length - 1; i >= 0; i--) {
    const mark = wrapTextMatch(matches[i], SEARCH_MARK_CLASS)
    if (mark) marks.unshift(mark)
  }
  marksByPage[pageNum] = marks
}

function clearSearchMarks() {
  for (const key of Object.keys(marksByPage)) {
    const container = textLayerRefs[Number(key)]
    if (container) unwrapSearchMarks(container, SEARCH_MARK_CLASS)
  }
  marksByPage = {}
}

/** Mark the active match; returns its page/local location (null when none). */
function applyActiveMark() {
  const loc = locatePageMatch(searchCounts.value, searchActive.value)
  for (const [key, marks] of Object.entries(marksByPage)) {
    const page = Number(key)
    marks.forEach((mark, i) => {
      mark.classList.toggle(
        SEARCH_MARK_ACTIVE_CLASS,
        !!loc && loc.page === page && loc.localIndex === i,
      )
    })
  }
  return loc
}

/** Scroll to the active match, rendering its page first if it is cold. */
async function jumpToActiveMatch() {
  const loc = locatePageMatch(searchCounts.value, searchActive.value)
  if (!loc || !pdfDoc) return
  // A never-rendered page may not have a selectable text layer yet.
  if (!renderedPages.has(loc.page)) await renderPage(loc.page)
  const page = await pdfDoc.getPage(loc.page)
  await ensureTextLayer(loc.page, page)
  applyPageHighlights(loc.page)
  const active = applyActiveMark()
  const mark = active ? marksByPage[loc.page]?.[loc.localIndex] : null
  if (mark) {
    mark.scrollIntoView({ behavior: 'auto', block: 'center' })
    flashElement(mark, { className: 'search-match-flash' })
  } else {
    scrollToPage(loc.page)
  }
}

function onSearchInput(value) {
  searchQuery.value = value
  searchActive.value = 0
  void runSearch()
}

function setSearchOption(key, value) {
  if (key === 'caseSensitive') searchCaseSensitive.value = value
  else if (key === 'regexp') searchRegexp.value = value
  else searchWholeWord.value = value
  searchActive.value = 0
  void runSearch()
}

function onSearchEnter(shiftKey) {
  if (shiftKey) goPrevMatch()
  else goNextMatch()
}

function goNextMatch() {
  if (searchTotal.value === 0) return
  searchActive.value = (searchActive.value + 1) % searchTotal.value
  void jumpToActiveMatch()
}

function goPrevMatch() {
  if (searchTotal.value === 0) return
  searchActive.value = (searchActive.value - 1 + searchTotal.value) % searchTotal.value
  void jumpToActiveMatch()
}

function closeSearch() {
  clearSearchMarks()
  emit('closeSearch')
}

// After a zoom, re-render the pages on screen at the new scale. Pages that
// are rendered at another scale are stale, and renderPage redraws them; pages
// that come into view later render at the current scale through the observer.
function scheduleRerender() {
  if (rerenderTimer) clearTimeout(rerenderTimer)
  // Nothing painted yet (first fit-to-width): no stale bitmap to look at, so
  // render right away instead of showing empty pages for the delay.
  if (paintedPages.size === 0) {
    rerenderTimer = 0
    renderVisiblePages()
    renderVisibleDetails()
    return
  }
  rerenderTimer = setTimeout(() => {
    rerenderTimer = 0
    renderVisiblePages()
    renderVisibleDetails()
  }, RERENDER_DELAY_MS)
}

function renderVisiblePages() {
  if (!scrollRef.value || pageCount.value === 0) return
  // The observer already knows what is on screen; asking every wrapper for
  // its rect would force a layout per page.
  if (visiblePages.size > 0) {
    for (const pageNum of visiblePages) renderPage(pageNum)
    return
  }
  // Before the observer's first report (initial fit-to-width), measure.
  const containerTop = scrollRef.value.getBoundingClientRect().top
  const containerH = scrollRef.value.clientHeight
  for (let i = 1; i <= pageCount.value; i++) {
    const wrapper = canvasRefs[i]?.parentElement
    if (!wrapper) continue
    const rect = wrapper.getBoundingClientRect()
    // Render pages within viewport + generous padding
    if (rect.bottom >= containerTop - 500 && rect.top <= containerTop + containerH + 500) {
      renderPage(i)
    }
  }
}

/**
 * The page under a client point, as fractions of that page's box. Captured
 * before a zoom and restored after it, so the content under the fingers (or
 * the mouse) stays put instead of the zoom pivoting on the top-left corner.
 */
function captureAnchor(clientX, clientY) {
  const pages = visiblePages.size > 0
    ? [...visiblePages]
    : Array.from({ length: pageCount.value }, (_, i) => i + 1)
  let best = null
  let bestDistance = Infinity
  for (const pageNum of pages) {
    const wrapper = canvasRefs[pageNum]?.parentElement
    if (!wrapper) continue
    const rect = wrapper.getBoundingClientRect()
    if (!rect.width || !rect.height) continue
    const distance = clientY < rect.top ? rect.top - clientY : clientY > rect.bottom ? clientY - rect.bottom : 0
    if (distance < bestDistance) {
      bestDistance = distance
      best = {
        page: pageNum,
        fx: (clientX - rect.left) / rect.width,
        fy: (clientY - rect.top) / rect.height,
      }
      if (distance === 0) break
    }
  }
  return best
}

function restoreAnchor(anchor, clientX, clientY) {
  const el = scrollRef.value
  const wrapper = anchor && canvasRefs[anchor.page]?.parentElement
  if (!el || !wrapper) return
  const rect = wrapper.getBoundingClientRect()
  el.scrollLeft += rect.left + anchor.fx * rect.width - clientX
  el.scrollTop += rect.top + anchor.fy * rect.height - clientY
}

/** Zoom to `nextScale`, keeping the content at (clientX, clientY) in place. */
async function zoomAt(nextScale, clientX, clientY, anchor = captureAnchor(clientX, clientY)) {
  scale.value = clampScale(nextScale)
  await nextTick()
  restoreAnchor(anchor, clientX, clientY)
  scheduleDetails()
}

/**
 * Scroll only the PDF's own scroller so `target` (inside it) lands `offset`
 * px below the top of the visible area — or centered when offset is null.
 *
 * Never use scrollIntoView here: it scrolls EVERY scrollable ancestor, and the
 * translation split puts the PDF inside `.pdf-trans-panel`'s scroll chain, so
 * jumping to a paragraph also scrolled the translation rail itself out of view.
 * The container's overflow, scrollTop arithmetic is the only thing that moves.
 */
function scrollTargetIntoView(scroller, target, { align = 'center' } = {}) {
  if (!scroller || !target) return
  const scrollerRect = scroller.getBoundingClientRect()
  const rect = target.getBoundingClientRect()
  const delta = align === 'start'
    ? rect.top - scrollerRect.top - scroller.clientTop
    : rect.top + rect.height / 2 - (scrollerRect.top + scroller.clientTop + scroller.clientHeight / 2)
  const maxScroll = Math.max(0, scroller.scrollHeight - scroller.clientHeight)
  const next = Math.min(maxScroll, Math.max(0, scroller.scrollTop + delta))
  scroller.scrollTop = next
}

// Navigation
function scrollToPage(pageNum) {
  const el = scrollRef.value
  if (!el) return
  const pageWrapper = el.querySelector(`[data-page="${pageNum}"]`)
  if (pageWrapper) {
    scrollTargetIntoView(el, pageWrapper, { align: 'start' })
  }
}

function fitWidth() {
  if (!scrollRef.value || pageViewports.value.length === 0) return
  const containerWidth = scrollRef.value.clientWidth
  const vp = pageViewports.value[0]
  if (vp) {
    scale.value = Math.max(MIN_SCALE, Math.min(containerWidth / vp.width, MAX_SCALE))
  }
}

/** Container resized (split-pane drag, window resize): refit width and refresh
 *  the high-DPR detail layers. Height-only changes skip the refit so the zoom
 *  stays put. */
function onContainerResize() {
  const scroller = scrollRef.value
  if (scroller) {
    const width = scroller.clientWidth
    if (width > 0 && width !== lastContainerWidth) {
      lastContainerWidth = width
      fitWidth()
    }
  }
  scheduleDetails()
}

// Pinch-to-zoom (touch).
//
// While the fingers move, the whole page column is only CSS-transformed (a
// compositor-friendly scale + translate around the fingers); the real scale is
// committed once, when the pinch ends. Committing on every touchmove resized
// every canvas, restyled every text span and restarted the page renders 60+
// times a second, which is what made pinching stutter on phones.
let pinch = null
let pinchRafId = 0

function touchMidpoint(touches) {
  return {
    x: (touches[0].clientX + touches[1].clientX) / 2,
    y: (touches[0].clientY + touches[1].clientY) / 2,
  }
}

function touchDistance(touches) {
  return Math.hypot(
    touches[0].clientX - touches[1].clientX,
    touches[0].clientY - touches[1].clientY,
  )
}

function onTouchStart(e) {
  if (e.touches.length !== 2 || pinch || !innerRef.value) return
  const distance = touchDistance(e.touches)
  if (!(distance > 0)) return
  const mid = touchMidpoint(e.touches)
  const rect = innerRef.value.getBoundingClientRect()
  pinch = {
    startDistance: distance,
    startScale: scale.value,
    startX: mid.x,
    startY: mid.y,
    x: mid.x,
    y: mid.y,
    ratio: 1,
  }
  const style = innerRef.value.style
  style.transformOrigin = `${mid.x - rect.left}px ${mid.y - rect.top}px`
  style.willChange = 'transform'
}

function onTouchMove(e) {
  if (!pinch || e.touches.length !== 2) return
  // Two fingers belong to the zoom; do not let them also pan the scroller.
  e.preventDefault()
  const mid = touchMidpoint(e.touches)
  const target = clampScale(pinch.startScale * touchDistance(e.touches) / pinch.startDistance)
  pinch.ratio = target / pinch.startScale
  pinch.x = mid.x
  pinch.y = mid.y
  if (!pinchRafId) pinchRafId = requestAnimationFrame(applyPinchPreview)
}

function applyPinchPreview() {
  pinchRafId = 0
  if (pinch) showPinchPreview(pinch)
}

function showPinchPreview(p) {
  if (innerRef.value) innerRef.value.style.transform = pinchPreviewTransform(p)
}

function onTouchEnd(e) {
  if (!pinch || e.touches.length >= 2) return
  void finishPinch()
}

function clearPinchPreview() {
  if (pinchRafId) {
    cancelAnimationFrame(pinchRafId)
    pinchRafId = 0
  }
  const style = innerRef.value?.style
  if (style) {
    style.transform = ''
    style.transformOrigin = ''
    style.willChange = ''
  }
}

async function finishPinch() {
  const p = pinch
  pinch = null
  if (!p) return
  // Measure the anchor on the previewed (transformed) layout, i.e. what the
  // user sees under their fingers right now, then commit the real scale.
  showPinchPreview(p)
  const anchor = captureAnchor(p.x, p.y)
  clearPinchPreview()
  await zoomAt(p.startScale * p.ratio, p.x, p.y, anchor)
}

// Ctrl+scroll-to-zoom (desktop)
function onWheel(e) {
  if (e.ctrlKey || e.metaKey) {
    // Prevent browser page zoom while we zoom the PDF instead.
    e.preventDefault()
    const delta = e.deltaY > 0 ? -0.1 : 0.1
    void zoomAt(scale.value + delta, e.clientX, e.clientY)
  }
}

// Scroll tracking
let scrollRafId = 0
function onScroll() {
  if (!pinch) scheduleDetails()
  if (scrollRafId) return
  scrollRafId = requestAnimationFrame(() => {
    scrollRafId = 0
    updateCurrentPage()
  })
}

function updateCurrentPage() {
  if (!scrollRef.value || pageCount.value === 0) return
  const containerTop = scrollRef.value.getBoundingClientRect().top
  const containerH = scrollRef.value.clientHeight
  let bestPage = currentPage.value
  let bestOverlap = 0
  // Only the pages near the viewport can overlap it; measuring every wrapper
  // on every scroll frame grows with the document.
  const pages = visiblePages.size > 0
    ? visiblePages
    : Array.from({ length: pageCount.value }, (_, i) => i + 1)
  for (const pageNum of pages) {
    const wrapper = canvasRefs[pageNum]?.parentElement
    if (!wrapper) continue
    const rect = wrapper.getBoundingClientRect()
    const overlapTop = Math.max(rect.top, containerTop)
    const overlapBottom = Math.min(rect.bottom, containerTop + containerH)
    const overlap = Math.max(0, overlapBottom - overlapTop)
    if (overlap > bestOverlap) {
      bestOverlap = overlap
      bestPage = pageNum
    }
  }
  if (bestPage !== currentPage.value) {
    currentPage.value = bestPage
  }
}

// IntersectionObserver for lazy rendering
function setupObserver() {
  if (observer) observer.disconnect()
  visiblePages.clear()
  observer = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      const pageNum = parseInt(entry.target.dataset.page, 10)
      if (!(pageNum >= 1 && pageNum <= pageCount.value)) continue
      if (!entry.isIntersecting) {
        visiblePages.delete(pageNum)
        continue
      }
      visiblePages.add(pageNum)
      // Not forced: a page already rendered at this scale keeps its bitmap.
      // Forcing here redrew the page and both neighbours every time any page
      // entered the margin, which is most of what made dragging stutter.
      renderPage(pageNum)
      for (let i = Math.max(1, pageNum - RENDER_PADDING); i <= Math.min(pageCount.value, pageNum + RENDER_PADDING); i++) {
        if (i !== pageNum) renderPage(i)
      }
    }
    scheduleDetails()
  }, {
    root: scrollRef.value,
    rootMargin: '200px 0px',
  })

  nextTick(() => {
    const wrappers = scrollRef.value?.querySelectorAll('.pdf-page-wrapper')
    wrappers?.forEach(wrapper => observer?.observe(wrapper))
  })
}

// Download
function handleDownload() {
  downloadFileByPath(props.file.path)
}

// Cancel all in-flight page renders (used on teardown / file switch).
function cancelAllRenders() {
  clearTimeout(detailTimer)
  for (const pageNum of new Set([...paintedDetails.keys(), ...detailJobs.keys()])) releaseDetail(pageNum)
  for (const pageNum of Object.keys(renderGen)) renderGen[pageNum]++
  for (const key of Object.keys(renderTasks)) {
    if (renderTasks[key]) {
      renderTasks[key].cancel()
      renderTasks[key] = null
    }
  }
}

// Lifecycle
onMounted(() => {
  loadPdf()
  if (typeof ResizeObserver === 'function' && scrollRef.value) {
    lastContainerWidth = scrollRef.value.clientWidth
    detailResizeObserver = new ResizeObserver(onContainerResize)
    detailResizeObserver.observe(scrollRef.value)
  }
})

onUnmounted(() => {
  if (observer) { observer.disconnect(); observer = null }
  detailResizeObserver?.disconnect()
  cancelAllRenders()
  resetTextLayers()
  if (pdfDoc) { pdfDoc.destroy(); pdfDoc = null }
  if (scrollRafId) { cancelAnimationFrame(scrollRafId); scrollRafId = 0 }
  if (rerenderTimer) { clearTimeout(rerenderTimer); rerenderTimer = 0 }
  pinch = null
  clearPinchPreview()
})

// Re-load when file changes
watch(() => props.file?.path, (newPath, oldPath) => {
  if (newPath && newPath !== oldPath) {
    if (observer) { observer.disconnect(); observer = null }
    cancelAllRenders()
    if (rerenderTimer) { clearTimeout(rerenderTimer); rerenderTimer = 0 }
    if (pdfDoc) { pdfDoc.destroy(); pdfDoc = null }
    loadPdf()
  }
})

// Re-render when scale changes: instant CSS resize (the old bitmap stretches),
// then one settled high-res render of the visible pages.
watch(scale, () => {
  for (const pageNum of new Set([...paintedDetails.keys(), ...detailJobs.keys()])) releaseDetail(pageNum)
  scheduleRerender()
}, { flush: 'post' })

// The find bar is owned by the overlay (like the markdown/HTML previews), so
// opening it must re-run whatever query was left from a previous open, and
// closing it must drop every mark it wrapped.
watch(() => props.searchOpen, (open) => {
  if (open) {
    if (searchQuery.value) void runSearch()
  } else {
    clearSearchMarks()
    searchCounts.value = []
    searchActive.value = 0
    currentSearchRegex = null
  }
})

// ── 译文栏 ↔ 页面联动 ────────────────────────────────────────
// 译文栏在 FileViewer 里（PDF 页面的右侧）。点其中一段译文，就要在页面这
// 边把它对应的原文段落框出来：坐标是 PDF 点（y 朝上），页面元素用的是
// CSS 像素（y 朝下），换算只在这一处做。
let hlEl = null
let hlTimer = 0

/** Target width of a page screenshot sent to the vision model. */
const PAGE_IMAGE_WIDTH = 1400

/**
 * Render one page off-screen and return it as a PNG blob.
 *
 * Used for image-only (scanned) pages: the server has no PDF renderer, so the
 * client hands it the rendered page. Rendered independently of what is on
 * screen — the page may never have been painted (lazy rendering), and zooming
 * must not affect the uploaded resolution.
 */
async function pageImageBlob(pageNum) {
  if (!pdfDoc) throw new Error('PDF not loaded')
  const page = await pdfDoc.getPage(pageNum)
  const base = page.getViewport({ scale: 1 })
  const scale = Math.min(3, Math.max(1.2, PAGE_IMAGE_WIDTH / Math.max(1, base.width)))
  const viewport = page.getViewport({ scale })
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.floor(viewport.width))
  canvas.height = Math.max(1, Math.floor(viewport.height))
  try {
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('PDF page canvas unavailable')
    // PDF pages are transparent where they have no ink; fill white so the
    // uploaded image is a readable page rather than black in some decoders.
    ctx.fillStyle = '#ffffff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    await page.render({ canvasContext: ctx, viewport }).promise
    const blob = await new Promise((resolve) => canvas.toBlob(resolve, 'image/png'))
    if (!blob) throw new Error('PDF page image export failed')
    return blob
  } finally {
    canvas.width = 0
    canvas.height = 0
  }
}

/**
 * Map a server-side block box (PDF points, y UP, the page's UNROTATED user
 * space) to percentages of the displayed page box (viewer top-left origin,
 * after the page's /Rotate has been applied).
 *
 * pdf.js's viewport.transform encodes exactly that mapping; we apply it by
 * hand so the geometry stays pure and testable. For rotation 0 this reduces
 * to the plain `x / width`, `(height - y2) / height` formula.
 */
function blockBoxPercent(block, vp, rotationDeg) {
  const rotation = ((rotationDeg % 360) + 360) % 360
  // Displayed viewport size: rotation 90/270 swaps the page's width and height.
  // The viewport passed in (page.getViewport({scale:1})) already carries the
  // rotated dimensions, so derive the unrotated page size from the rotation:
  // for 90/270 the viewport's width IS the page height.
  const swapped = rotation === 90 || rotation === 270
  const displayW = vp.width || 1
  const displayH = vp.height || 1
  const pageW = swapped ? displayH : displayW
  const pageH = swapped ? displayW : displayH
  const { x, x2, y, y2 } = block
  let left, top, width, height
  switch (rotation) {
    case 90:
      // pdf.js PageViewport transform for rotation 90 (v = pageH - y):
      // u = v, v' = pageW - x; the displayed box is pageH wide, pageW tall.
      left = (pageH - y2) / displayW
      width = (y2 - y) / displayW
      top = (pageW - x2) / displayH
      height = (x2 - x) / displayH
      break
    case 180:
      // u = pageW - x, v' = v.
      left = (pageW - x2) / displayW
      width = (x2 - x) / displayW
      top = (pageH - y2) / displayH
      height = (y2 - y) / displayH
      break
    case 270:
      // u = pageH - v = y, v' = x; the displayed box is pageH wide, pageW tall.
      left = y / displayW
      width = (y2 - y) / displayW
      top = x / displayH
      height = (x2 - x) / displayH
      break
    default:
      left = x / displayW
      width = (x2 - x) / displayW
      top = (pageH - y2) / displayH
      height = (y2 - y) / displayH
      break
  }
  return { left: left * 100, top: top * 100, width: width * 100, height: height * 100 }
}

/**
 * 在页面上框出一段原文。
 *
 * block 是 /api/fs/pdf-text 给的一块：page + x/x2/y/y2（PDF 坐标）。
 * 「一跳 + 一闪」：先滚到那一页，再画框——框在视口外时画了也看不见。
 */
function highlightBlock(block) {
  if (!block || !block.page) return
  const wrap = scrollRef.value?.querySelector(`[data-page="${block.page}"]`)
  if (!wrap) return
  // 图片页识别出来的整页文字没有段落坐标，只跳回那一页。
  const hasBox = ['x', 'x2', 'y', 'y2'].every((k) => typeof block[k] === 'number' && Number.isFinite(block[k]))
  if (!hasBox) {
    scrollToPage(block.page)
    return
  }
  const vp = pageViewports.value[block.page - 1]
  if (!vp || !vp.scale) return
  const box = blockBoxPercent(block, vp, pageRotations.value[block.page - 1] || 0)

  // 用百分比定位：页面盒子的尺寸随缩放/分屏变化，框会跟着走，
  // 不用在缩放或容器尺寸变化时重算像素。
  hlEl?.remove()
  hlEl = document.createElement('div')
  hlEl.className = 'pdf-hl'
  hlEl.style.left = `${box.left}%`
  hlEl.style.top = `${box.top}%`
  hlEl.style.width = `${box.width}%`
  hlEl.style.height = `${box.height}%`
  wrap.appendChild(hlEl)
  hlEl.classList.add('pdf-hl-pulse')
  clearTimeout(hlTimer)
  hlTimer = setTimeout(() => { hlEl?.classList.remove('pdf-hl-pulse') }, 900)

  // Scroll the HIGHLIGHT into view, not the page: a paragraph can sit near the
  // bottom of a tall page, and scrolling the page to the middle would leave
  // the highlighted line below the fold. Instant (not smooth): smooth scrolling
  // lost the race against the page's own re-render — the page the block was on
  // had not been painted yet, so the smooth scroll had nothing to land on and
  // the view stayed put. Only the PDF's own scroller moves (see
  // scrollTargetIntoView): scrollIntoView also scrolled the translation rail.
  scrollTargetIntoView(scrollRef.value, hlEl, { align: 'center' })

  // A page far from the viewport may not be painted yet — make sure it is,
  // otherwise the box is drawn on an empty canvas and the user sees nothing.
  if (!renderedPages.has(block.page)) void renderPage(block.page)
}

/**
 * 撤掉页面上那个框。
 *
 * 译文栏关掉时调：框是点译文栏里某一段画上去的，栏没了它就没有对应物了，
 * 留着只会让人以为还选中着什么。
 */
function clearHighlight() {
  clearTimeout(hlTimer)
  hlEl?.remove()
  hlEl = null
}

// Expose outline and scrollToPage for TOC integration
defineExpose({
  outline,
  scrollToPage,
  fitWidth,
  renderPage,
  highlightBlock,
  clearHighlight,
  blockBoxPercent,
  pageImageBlob,
  focusSearch() {
    searchBarRef.value?.focus()
  },
  closeSearch,
})
</script>

<style scoped>
.pdf-preview-container {
  display: flex;
  flex-direction: column;
  height: 100%;
  position: relative;
  background: var(--bg-primary);
}

/* Pages scroll area */
.pdf-pages-scroll {
  flex: 1;
  overflow: auto;
  padding: var(--space-4) 0;
  background: #525659;
  touch-action: pan-x pan-y;
  overscroll-behavior: contain;
}

.pdf-pages-inner {
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-6);
}

.pdf-page-wrapper {
  position: relative;
  background: #fff;
  box-shadow: 0 1px calc(4 * var(--dp)) rgba(0, 0, 0, 0.2);
  border-radius: var(--radius-xs);
  flex-shrink: 0;
  /* The inline width and height reserve space for skipped children. */
  content-visibility: auto;
}

.pdf-page-canvas {
  display: block;
  width: 100%;
  height: 100%;
  border-radius: var(--radius-xs);
}

/* 译文栏点一段 → 页面框出它对应的原文段落。
   线条比背景醒目，但半透明，底下的文字仍然读得出来。

   The border is mixed down to 55% like the active search mark, not the solid
   accent: a solid 2px frame reads as a hard edge drawn over the page, and the
   paragraph inside it stops looking like text.

   :deep() because the element is created with document.createElement (not by
   the template): it never gets the scoped attribute, so a plain `.pdf-hl`
   selector here would not match it and the box would be drawn with no border
   and no background — present in the DOM and invisible on screen. */
:deep(.pdf-hl) {
  position: absolute;
  border: 1px solid color-mix(in srgb, var(--accent-color) 55%, transparent);
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  border-radius: 2px;
  pointer-events: none;
  z-index: 2;
}
@keyframes pdf-hl-pulse {
  0%   { box-shadow: 0 0 0 0 color-mix(in srgb, var(--accent-color) 85%, transparent); }
  100% { box-shadow: 0 0 0 12px transparent; }
}
:deep(.pdf-hl-pulse) { animation: pdf-hl-pulse .9s ease-out; }

.pdf-detail-layer {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
}

.pdf-detail-layer :deep(canvas) {
  position: absolute;
  display: block;
}

/* Global loading overlay */
.pdf-loading-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  background: #525659;
  color: rgba(255, 255, 255, 0.7);
  gap: var(--space-6);
  z-index: 10;
}

/* The placeholder sits on the dark PDF chrome, so its blocks must be light —
   override the primitive's two colour variables rather than restating the
   gradient (see the note on .skeleton-block in css/components.css). */
.pdf-loading-skeleton {
  width: min(calc(560 * var(--dp)), 80%);
  --skeleton-fill: rgba(255, 255, 255, 0.18);
  --skeleton-sheen: rgba(255, 255, 255, 0.32);
}

/* Error */
.pdf-error {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: calc(48 * var(--dp)) calc(24 * var(--dp));
  text-align: center;
  color: var(--text-muted);
  background: var(--bg-primary);
}

.pdf-error > svg {
  width: calc(48 * var(--dp));
  height: calc(48 * var(--dp));
  margin-bottom: var(--space-6);
}

.pdf-error-title {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  margin-bottom: var(--space-4);
}

.pdf-error-desc {
  font-size: var(--font-size-lg);
  margin-bottom: var(--space-8);
  max-width: calc(400 * var(--dp));
  overflow-wrap: break-word;
}

.pdf-download-link {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-3) var(--space-7);
  background: var(--accent-color);
  color: #fff;
  border: none;
  border-radius: var(--radius-lg);
  text-decoration: none;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  gap: var(--space-3);
  transition: filter var(--duration-base);
}

@media (hover: hover) {
  .pdf-download-link:hover {
    filter: brightness(1.15);
  }
}

/* Dark theme */
:global([data-theme-base="dark"]) .pdf-pages-scroll {
  background: #2a2d30;
}

:global([data-theme-base="dark"]) .pdf-page-wrapper {
  background: #1a1a1a;
  box-shadow: 0 1px calc(4 * var(--dp)) rgba(0, 0, 0, 0.5);
}

:global([data-theme-base="dark"]) .pdf-loading-overlay {
  background: #2a2d30;
}
</style>

<style>
/* Selectable text overlay.
 *
 * Copied from pdfjs-dist's `.textLayer` block (web/pdf_viewer.css) rather than
 * importing that stylesheet, which would also restyle the app. Every position
 * the layer emits is a percentage of the page and every font size is in PDF
 * units, so the layer itself is scale-independent: the current zoom arrives as
 * `--total-scale-factor`, set inline on .pdf-page-wrapper.
 *
 * Text is transparent (the canvas paints the glyphs); only the selection
 * background and search marks are visible.
 */
.pdf-text-layer {
  position: absolute;
  inset: 0;
  overflow: clip;
  opacity: 1;
  line-height: 1;
  text-align: initial;
  -webkit-text-size-adjust: none;
  text-size-adjust: none;
  forced-color-adjust: none;
  transform-origin: 0 0;
  caret-color: CanvasText;
  z-index: 1;
  --min-font-size: 1;
  --text-scale-factor: calc(var(--total-scale-factor) * var(--min-font-size));
  --min-font-size-inv: calc(1 / var(--min-font-size));
}

.pdf-text-layer :is(span, br) {
  color: transparent;
  position: absolute;
  white-space: pre;
  cursor: text;
  transform-origin: 0% 0%;
}

.pdf-text-layer > :not(.markedContent),
.pdf-text-layer .markedContent span:not(.markedContent) {
  z-index: 1;
  --font-height: 0;
  font-size: calc(var(--text-scale-factor) * var(--font-height));
  --scale-x: 1;
  --rotate: 0deg;
  transform: rotate(var(--rotate)) scaleX(var(--scale-x)) scale(var(--min-font-size-inv));
}

.pdf-text-layer .markedContent {
  display: contents;
}

.pdf-text-layer span[role="img"] {
  user-select: none;
  cursor: default;
}

/* Keep the layer's glyphs invisible while selected.
 *
 * The text layer is a fallback-font approximation of the canvas: its letter
 * advances drift from the rendered page, more so the longer the line. Browsers
 * repaint selected text with the highlight colour, so a selection used to paint
 * those drifted glyphs ON TOP of the canvas ones — invisible where the
 * highlight is opaque (desktop), but a visible doubled/offset copy on Android,
 * whose highlight is translucent and whose selected text stays dark.
 *
 * Forcing the selected text transparent leaves only the tint, so the user sees
 * the crisp canvas glyphs they were reading. The background must be stated
 * explicitly: an author `::selection` rule replaces the platform highlight
 * entirely, and without it the selection would not be visible at all.
 */
.pdf-text-layer ::selection {
  color: transparent;
  -webkit-text-fill-color: transparent;
  background: var(--selection-bg, rgba(31, 111, 235, 0.2));
}

/* Search marks. Same colours as `.markdown-body mark.md-search-match` (see
   PreviewSearchBar) so both find bars look identical; the text stays
   transparent so the canvas glyphs remain the visible ones. */
.pdf-text-layer mark.md-search-match {
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 28%, transparent);
  color: transparent;
  padding: 0;
}

.pdf-text-layer mark.md-search-match-active {
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 55%, transparent);
}
</style>
