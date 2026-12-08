<template>
  <div class="share-view">
    <!-- Read-only top bar (not the app FileHeader) -->
    <div class="share-topbar">
      <img class="share-logo" src="/logo-64.png" alt="ClawBench" />
      <button
        v-if="canGoBack"
        class="share-btn share-back-btn"
        type="button"
        :title="t('share.back')"
        :aria-label="t('share.back')"
        @click="goBack"
      >
        <ArrowLeft :size="16" />
      </button>
      <span class="share-file-name" :title="file?.name || ''">{{ file?.name || '' }}</span>
      <!-- Source project, when the share rules allow naming it. A separate chip
           rather than a prefix on the file name: a bare project name glued to
           the title reads as part of the filename. -->
      <span v-if="projectName" class="share-project-chip" :title="projectName" data-role="share-project">
        {{ t('share.fromProject', { name: projectName }) }}
      </span>
      <span v-if="loading" class="share-status">{{ t('share.loading') }}</span>
      <span v-else-if="error" class="share-status share-error">{{ error }}</span>
      <!-- Unconditional: the right-hand actions (theme / download) must stay at
           the far edge in the loading and error states too, not drift next to
           the status text. -->
      <span class="share-spacer" />
      <div v-if="(hasToc || showToggleView) && !error" class="share-top-actions">
        <!-- Toggle between rendered preview and source (markdown/html/openapi) -->
        <button
          v-if="showToggleView"
          class="share-btn share-view-toggle"
          :class="{ active: viewMode === 'rendered' }"
          type="button"
          :title="viewMode === 'rendered' ? t('share.sourceView') : t('share.renderedView')"
          :aria-pressed="viewMode === 'rendered'"
          @click="toggleViewMode"
        >
          <Eye :size="16" />
        </button>
        <button
          v-if="hasToc"
          class="share-btn share-toc-toggle"
          type="button"
          :title="t('share.toggleToc')"
          data-action="share-toc"
          @click="tocOpen = !tocOpen"
        >
          <List :size="16" />
        </button>
      </div>
      <!-- draw.io only: fit the whole diagram back into the frame. The canvas
           zooms freely (that is what makes it usable), so a reader who zoomed
           in needs a one-tap way back to the whole picture. Placed outside
           .share-top-actions because a diagram has neither a TOC nor a
           rendered/source toggle, and this must not depend on them. -->
      <button
        v-if="isDrawio && canRenderInline && file && !error"
        class="share-btn share-fit-diagram"
        type="button"
        :title="t('share.fitDiagram')"
        :aria-label="t('share.fitDiagram')"
        data-action="share-fit-diagram"
        @click="fitDiagram"
      >
        <Scan :size="16" />
      </button>
      <!-- A real link, not a button: the href IS the file, so right-clicking it
           offers the browser's own "copy link address" / "save link as" — which
           is how a reader gets the direct URL without inspecting the network
           panel. The click handler is still what drives the progress bar. -->
      <a
        v-if="file && !error && allowDownload"
        class="share-btn share-btn--download"
        :href="downloadUrl"
        :title="t('share.download')"
        @click.prevent="handleDownload"
      >
        <Download :size="16" />
      </a>
      <!-- Both of these are ALWAYS available (not behind hasToc / error) and
           in a fixed order, so they never shift when the other actions appear:
           the theme picker is the one control a reader needs on a page that
           failed to load or whose palette is unreadable, and the fit switch is
           the answer to "why is this page so small on my monitor". -->
      <ShareFitButton />
      <ShareThemeButton />
    </div>

    <!-- Body: content + optional TOC -->
    <div class="share-body">
      <div
        class="share-content"
        :data-markdown-rendered="isMarkdownRenderedView || undefined"
        :data-html-rendered="isHtmlRenderedView || undefined"
        :data-table-rendered="isTableRenderedView || undefined"
        ref="contentRef"
      >
        <!-- Loading -->
        <div v-if="loading" class="share-center-hint share-center-hint--skeleton">
          <PanelSkeleton variant="text" :rows="10" :label="t('common.loading')" />
        </div>

        <!-- Error / invalid link -->
        <div v-else-if="error" class="share-error-state">
          <FileX2 :size="40" />
          <div class="share-error-title">{{ t(linkError ? 'share.linkUnavailableTitle' : 'share.invalidTitle') }}</div>
          <div class="share-error-desc">{{ error }}</div>
          <button v-if="linkError" class="share-btn share-error-back" type="button" @click="goBack">
            <ArrowLeft :size="14" />
            {{ t('share.back') }}
          </button>
        </div>

        <template v-else-if="file">
          <!-- Markdown rendered preview (default) -->
          <MarkdownPreview
            v-if="isMarkdown && canRenderInline && viewMode === 'rendered'"
            :file="file"
            view-mode="rendered"
            :word-wrap="wordWrap"
            @close-search="() => {}"
          />

          <!-- CSV / TSV rendered as a data table (search / sort / filter are
               local to the table; the share page is read-only). -->
          <div
            v-else-if="isTable && canRenderInline && viewMode === 'rendered'"
            class="share-fill-viewer"
          >
            <TablePreviewBody :file="file" />
          </div>

          <!-- PDF -->
          <PdfPreview
            v-else-if="file.isPdf"
            :file="file"
          />

          <!-- Image / SVG — block figure with a header (lightbox view button)
               matching the in-app markdown image blocks. Share viewers are
               read-only, so the header carries no attach/open actions. -->
          <div v-else-if="file.isImage" class="share-image-view">
            <div class="image-block-wrapper">
              <div class="image-block-header">
                <span class="image-block-header-actions">
                  <button
                    class="image-block-view-btn"
                    type="button"
                    :title="t('imageBlock.view')"
                    :aria-label="t('imageBlock.view')"
                  >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3H5a2 2 0 0 0-2 2v3"/><path d="M21 8V5a2 2 0 0 0-2-2h-3"/><path d="M3 16v3a2 2 0 0 0 2 2h3"/><path d="M16 21h3a2 2 0 0 0 2-2v-3"/></svg>
                  </button>
                </span>
              </div>
              <span class="lightbox-img-wrap">
                <img
                  class="share-image-img lightbox-img"
                  :key="shareImageUrl"
                  :src="shareImageUrl"
                  :alt="file.name"
                  draggable="false"
                />
              </span>
            </div>
          </div>

          <!-- Audio -->
          <AudioPreview
            v-else-if="file.isAudio"
            :file="file"
          />

          <!-- Video -->
          <VideoPreview
            v-else-if="file.isVideo"
            :file="file"
          />

          <!-- Office documents -->
          <OfficePreview
            v-else-if="file.isOffice"
            :file="file"
          />

          <!-- Excalidraw canvas. The in-app viewer IS an editor (there is no
               browse mode), so the share page mounts it read-only: view mode
               only (pan/zoom), no toolbars, no save button, and no editor
               registration on the shared back-gesture state. -->
          <div v-else-if="isExcalidraw && canRenderInline" class="share-fill-viewer">
            <ExcalidrawViewer :file="file" :readonly="true" />
          </div>

          <!-- draw.io diagram. Same story as Excalidraw: the viewer IS the
               editor, so it is mounted read-only (pan/zoom, no save path). If
               the server has not downloaded the editor yet, the viewer shows a
               note instead of offering an install — a public page has no
               session to trigger one with. -->
          <div v-else-if="isDrawio && canRenderInline" class="share-fill-viewer">
            <DrawioViewer ref="drawioViewerRef" :file="file" :readonly="true" />
          </div>

          <!-- OpenAPI / Swagger spec (rendered docs) -->
          <div v-else-if="isOpenapi && canRenderInline && viewMode === 'rendered'" class="share-fill-viewer">
            <OpenApiPreview :file="file" />
          </div>

          <!-- HTML rendered. Loaded by REAL URL (not srcdoc) so the document
               has its own base and its relative references — stylesheet, images,
               scripts, fonts — resolve beside it. A srcdoc document has no URL,
               inherits the share page's base (/share/{token}), and every
               `css/x.css` in it therefore 404s: a styled landing page rendered
               as unstyled black-on-white HTML.

               The URL is path-addressed (/doc/ + the file's own directory), so
               the browser derives the base for free. That endpoint serves
               text/html under a `sandbox allow-scripts …` CSP, which keeps the
               document in an OPAQUE ORIGIN — no cookies, no authenticated API,
               no parent DOM. `allow-scripts` mirrors the iframe sandbox below:
               a shared document legitimately runs its own JS, but nothing that
               needs an origin. Do NOT add `allow-same-origin` here: that pair
               would let the document remove its own sandbox.

               `allow-popups allow-popups-to-escape-sandbox` (in BOTH places —
               the flags are the intersection) are what make an outbound link
               clickable: without them a `target="_blank"` click is discarded
               silently, and with only `allow-popups` the new tab inherits the
               sandbox and the target page's own JS dies in an opaque origin.
               The popup runs at the TARGET's origin, never this one. -->
          <iframe
            v-else-if="isHtml && canRenderInline && viewMode === 'rendered'"
            class="share-html-iframe"
            :src="htmlPreviewSrc"
            sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox"
          />

          <!-- Raw source view for markdown/html/openapi after the view toggle,
               and code/plain text files which have no rendered preview.
               stickyScroll is disabled: the share SPA has no auth for the
               backend symbol API the sticky overlay would query.

               Wrapped in the fill-viewer box (position:absolute; inset:0) so the
               editor gets a DEFINITE height. .share-content is a block
               overflow:auto scroller, so a bare CodeMirrorViewer (flex:1) would
               size to content height; CodeMirror's own .cm-scroller would then
               never overflow, centeredScrollTop would compute maxScrollTop=0,
               and every TOC line jump would clamp to the top (i.e. not move). -->
          <div v-else-if="showRawSourceView" class="share-fill-viewer">
            <CodeMirrorViewer
              :file="file"
              :content="file.content"
              :language="rawLanguage"
              :editable="false"
              :word-wrap="wordWrap"
              :sticky-scroll="false"
            />
          </div>

          <!-- Binary / too-large / unsupported fallback: download. Also a real
               link (see the topbar one) so the URL is copyable from the
               browser's context menu. -->
          <div v-else class="share-center-hint share-unsupported">
            <FileIcon :path="file.name" :size="48" />
            <!-- The copy must follow the rule: "download it to view" is a lie
                 once the share forbids downloading. -->
            <div class="share-error-desc">
              {{ file.tooLarge
                ? t(allowDownload ? 'share.tooLarge' : 'share.tooLargeNoDownload')
                : t(allowDownload ? 'share.noPreview' : 'share.noPreviewNoDownload') }}
            </div>
            <a v-if="allowDownload" class="share-download-btn" :href="downloadUrl" @click.prevent="handleDownload">
              <Download :size="14" />
              {{ t('common.download') }}
            </a>
          </div>
        </template>
      </div>

      <!-- TOC rail (wide screens). Narrow screens render a slide-in drawer. -->
      <div v-if="hasToc && tocOpen && !isNarrow" class="share-toc" ref="tocRailRef">
        <div class="share-toc-title">{{ t('share.toc') }}</div>
        <button
          v-for="item in tocItems"
          :key="item.id"
          class="share-toc-item"
          :class="{ active: item.id === activeTocId }"
          :data-level="item.level"
          :style="{ paddingLeft: (8 + (item.level - 1) * 14) + 'px' }"
          :title="item.text"
          @click="scrollToTocItem(item)"
        >{{ item.text }}</button>
      </div>
    </div>

    <!-- Narrow-screen TOC drawer: backdrop + slide-in panel -->
    <Teleport to="body">
      <div v-if="isNarrow && hasToc && tocOpen" class="share-toc-drawer">
        <div class="share-toc-backdrop" @click="tocOpen = false" />
        <aside class="share-toc share-toc-panel" ref="tocDrawerRef">
          <div class="share-toc-title">{{ t('share.toc') }}</div>
          <button
            v-for="item in tocItems"
            :key="item.id"
            class="share-toc-item"
            :class="{ active: item.id === activeTocId }"
            :data-level="item.level"
            :style="{ paddingLeft: (8 + (item.level - 1) * 14) + 'px' }"
            :title="item.text"
            @click="scrollToTocItem(item); tocOpen = false"
          >{{ item.text }}</button>
        </aside>
      </div>
    </Teleport>

    <!-- Full-image viewer: view buttons (image blocks + rendered markdown) open
         here. Lightbox provides its own openLightbox/openMdImages via provide;
         its document-level click listener drives .image-block-view-btn. -->
    <Lightbox />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, watch, defineAsyncComponent, provide, readonly, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Download, Eye, FileX2, List, ArrowLeft, Scan } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import FileIcon from '@/components/common/FileIcon.vue'
import Lightbox from '@/components/media/Lightbox.vue'
import PdfPreview from '@/components/media/PdfPreview.vue'
import AudioPreview from '@/components/media/AudioPreview.vue'
import VideoPreview from '@/components/media/VideoPreview.vue'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent.ts'
import MarkdownPreview from '@/components/file/MarkdownPreview.vue'
import TablePreviewBody from '@/components/file/TablePreviewBody.vue'
const CodeMirrorViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/CodeMirrorViewer.vue') }))
const OfficePreview = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/media/OfficePreview.vue') }))
const OpenApiPreview = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/OpenApiPreview.vue') }))
// Same vendor iframe the app mounts for .excalidraw/.xdraw, in read-only mode.
const ExcalidrawViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/ExcalidrawViewer.vue') }))
const DrawioViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/DrawioViewer.vue') }))
import { getFileType } from '@/utils/fileType.ts'
import { downloadUrlWithProgress } from '@/utils/download.ts'
import { flashElement } from '@/utils/domFlash'
import { extractToc, type TocItem } from '@/utils/toc.ts'
import { setShareToken, setSharedFile, shareApiUrl, shareDocUrl, encodeShareDocDir } from '@/share/shareMode'
import { SHARE_OPEN_FILE_EVENT, shareDeepLink } from '@/share/shareLinks'
import ShareThemeButton from './ShareThemeButton.vue'
import ShareFitButton from './ShareFitButton.vue'
import { shareNarrowQuery } from './shareScale'
import { UI_SCALE_EVENT } from '@/utils/uiScale'
import { shareThemeId } from './shareTheme'
import { buildLocalFileUrl } from '@/utils/download'
import { baseName, dirName } from '@/utils/path'
import { store } from '@/stores/app.ts'

// Share the resolved theme id with child components (OpenApiPreview reads it via
// inject('theme') to pick Swagger UI colors). It is the SPA-wide reactive ref,
// NOT a snapshot of the attribute at mount: the topbar's theme picker can
// switch the palette at any time, and an iframe-based viewer that captured the
// old id would keep its old colours until the page was reloaded.
provide('theme', readonly(shareThemeId))

/** The file payload returned by the share /file endpoint (FileContent JSON)
 *  extended with the viewer flags set by decorateFile. */
interface ShareFile {
  name: string
  path: string
  content: string
  isBinary?: boolean
  isPdf?: boolean
  isImage?: boolean
  isAudio?: boolean
  isVideo?: boolean
  isOffice?: boolean
  isHtml?: boolean
  isExcalidraw?: boolean
  isDrawio?: boolean
  tooLarge?: boolean
  subtype?: string
}

const { t } = useI18n()

const props = withDefaults(defineProps<{
  /** Open this file instead of the one named by ?path=. A folder share hands
   *  the file the reader clicked straight down, so the view does not have to
   *  re-derive it from the URL. */
  initialPath?: string
  /** Offer a Back affordance that LEAVES this view (emits `back-out`) once no
   *  in-document history remains. Used when mounted for a file inside a shared
   *  folder: Back then returns to the folder listing instead of reloading the
   *  (directory) share target. */
  canBackOut?: boolean
  /** Whether the server's share rules allow downloading. False hides BOTH
   *  download affordances (the topbar link and the fallback button): the
   *  download endpoint answers 403 in that case, and a button that only ever
   *  produces an error is worse than no button. */
  allowDownload?: boolean
  /** Source project name to show in the topbar, '' when the server hides it. */
  projectName?: string
}>(), {
  initialPath: '',
  canBackOut: false,
  allowDownload: true,
  projectName: '',
})

const emit = defineEmits<{ (e: 'back-out'): void }>()

// ─── State ───
const loading = ref(true)
const error = ref('')
/** True when the failure is a followed link (not the shared file itself). */
const linkError = ref(false)
const file = ref<ShareFile | null>(null)
/**
 * Absolute path of the file currently on screen. Empty = the shared file
 * itself. When a relative link inside the document is followed this holds the
 * referenced file's path, and the document switches in place.
 */
const currentPath = ref('')
/** Absolute path of the shared file (the link's original target). */
const sharedPath = ref('')
/** History entries this view pushed, so Back only unwinds its own stack.
 *  A ref (not a plain counter): the Back affordance is derived from it and must
 *  re-render when a link is followed. */
const pushedDepth = ref(0)
const tocOpen = ref(true)
/**
 * Narrow layout: the TOC moves to a slide-in drawer over the content.
 *
 * The threshold is a DESIGN width (900), so it is scaled by the applied factor
 * — the share page sizes itself to the screen, and a bigger UI needs more
 * window before a side rail leaves the text readable. See shareNarrowQuery.
 */
const isNarrow = ref(false)
let tocMq: MediaQueryList | null = null
function syncNarrow() {
  if (typeof window.matchMedia !== 'function') return // jsdom / non-browser
  isNarrow.value = window.matchMedia(shareNarrowQuery()).matches
}
/**
 * Re-create the media query after the interface scale changed.
 *
 * `shareNarrowQuery()` bakes the scale into the px threshold, so the query
 * string itself is stale the moment the reader flips the fit switch — and the
 * cached MediaQueryList only fires `change` when the WINDOW crosses its own
 * (old) threshold, which may never happen. Without this the outline rail stays
 * on a window that is now too narrow for it, squeezing the text, until the
 * reader happens to resize the window.
 */
function rebuildNarrowQuery() {
  if (typeof window.matchMedia !== 'function') return // jsdom / non-browser
  tocMq?.removeEventListener('change', syncNarrow)
  tocMq = window.matchMedia(shareNarrowQuery())
  tocMq.addEventListener('change', syncNarrow)
  const wasNarrow = isNarrow.value
  syncNarrow()
  // Crossing the breakpoint resets the outline to its mode's default, the same
  // way opening a document does (see the `tocOpen = !isNarrow` in the loader).
  // Without it, turning the switch on leaves the reader staring at a drawer
  // that appeared unrequested and covers the page — including the switch that
  // opened it.
  if (isNarrow.value !== wasNarrow) tocOpen.value = !isNarrow.value
}
const wordWrap = ref(false)
const contentRef = ref<HTMLElement | null>(null)
const tocItems = ref<TocItem[]>([])
/** Id of the section the reader is currently in; drives `.share-toc-item.active`
 *  in both the wide rail and the narrow drawer. */
const activeTocId = ref('')
const tocRailRef = ref<HTMLElement | null>(null)
const tocDrawerRef = ref<HTMLElement | null>(null)
/** 'rendered' (preview) | 'raw' (source code). Only used by file types that
 *  have both a rendered preview and a viewable source (markdown/html/openapi). */
const viewMode = ref<'rendered' | 'raw'>('rendered')

// ─── Parse token from /share/{token} ───
function parseTokenFromPath(): string {
  const m = location.pathname.match(/^\/share\/([^/]+)\/?$/)
  return m ? decodeURIComponent(m[1]) : ''
}

/** Download URL for the file on screen: the referenced file when the document
 *  was switched by following a link, otherwise the shared file itself. */
const downloadUrl = computed(() => {
  if (!file.value) return ''
  const url = shareApiUrl('download')
  if (!isSharedFile.value && file.value.path) {
    return `${url}?path=${encodeURIComponent(file.value.path)}`
  }
  return url
})

/** True while the original shared file is on screen (not a followed link). */
const isSharedFile = computed(() => !currentPath.value || currentPath.value === sharedPath.value)

/** Download the file on screen, showing the in-product progress bar. */
function handleDownload() {
  if (!downloadUrl.value || !file.value) return
  downloadUrlWithProgress(downloadUrl.value, file.value.name || 'download')
}

/** Whether Back should be offered: this view pushed at least one entry, or the
 *  host told it Back leaves the view entirely (a file inside a folder share). */
const canGoBack = computed(() => pushedDepth.value > 0 || props.canBackOut)

/** Full-size token-scoped URL for the single-file image / SVG preview. */
const shareImageUrl = computed(() => {
  if (!file.value?.path) return ''
  return buildLocalFileUrl(file.value.path)
})

/**
 * Iframe URL for the rendered HTML preview — the document's REAL url, so it has
 * its own base and its relative references resolve beside it.
 *
 * The base is the file's own directory, encoded as one opaque segment (see
 * `shareDocUrl`). Empty when no file is loaded; the iframe branch also requires
 * `isHtml`.
 */
const htmlPreviewSrc = computed(() => {
  const path = file.value?.path
  if (!path) return ''
  const dir = dirName(path) || '/'
  return shareDocUrl(encodeShareDocDir(dir), baseName(path))
})

const rawLanguage = computed(() => {
  if (!file.value?.name) return 'plaintext'
  return getFileType(file.value.name)?.lang || 'plaintext'
})

const isMarkdown = computed(() => {
  if (!file.value) return false
  return !!getFileType(file.value.name)?.isMarkdown
})

const isHtml = computed(() => {
  if (!file.value) return false
  return !!getFileType(file.value.name)?.isHtml
})

const isOpenapi = computed(() => file.value?.subtype === 'openapi' || false)

/** Excalidraw scene (.excalidraw / .xdraw). The backend reports the subtype by
 *  extension, exactly like the app's file store does. */
const isExcalidraw = computed(() => file.value?.isExcalidraw === true)
const isDrawio = computed(() => file.value?.isDrawio === true)

/** The mounted draw.io canvas (an async component, so the ref fills in late).
 *  Typed by the one method this page calls: `defineExpose` is not visible to
 *  `ref(null)` (its type would collapse to `never`). */
const drawioViewerRef = ref<{ fitToScreen?: () => void } | null>(null)

/**
 * Fit the whole diagram back into the frame.
 *
 * The canvas zooms freely, so a reader who pinched in can end up looking at a
 * fragment with no way back except the browser's reload. draw.io's own
 * floating toolbar (fit / zoom out) is hover-only, so on a touch screen it
 * never appears — this button is the touch-sized way back to the whole picture.
 */
function fitDiagram() {
  drawioViewerRef.value?.fitToScreen?.()
}

const isTable = computed(() => {
  if (!file.value) return false
  return !!getFileType(file.value.name)?.isTable
})

const isTextContent = computed(() => {
  if (!file.value) return false
  if (file.value.isBinary || file.value.tooLarge) return false
  return typeof file.value.content === 'string' && file.value.content.length > 0
})

/** Whether the file's content is present in this response and therefore
 *  renderable in place. False for metadata-only responses (binary sniffed, or
 *  over the backend's inline cap → tooLarge), which fall back to download. */
const canRenderInline = computed(() => !file.value?.tooLarge)

/** Whether the file has a rendered preview AND a readable source (markdown
 *  rendered preview, HTML rendered iframe, OpenAPI/Swagger docs) — i.e. the
 *  source/rendered toggle button is shown. */
const showToggleView = computed(() =>
  isTextContent.value && canRenderInline.value && (isMarkdown.value || isHtml.value || isOpenapi.value || isTable.value))

/** Whether the current file body is rendered through CodeMirrorViewer (the raw
 *  source view). True for code/plain text files and for markdown/html/openapi/
 *  table after the user toggles to source. Drives the toggle button + TOC line
 *  jumps. */
const showRawSourceView = computed(() => {
  if (!isTextContent.value) return false
  // A diagram is rendered by the canvas viewer, never as its JSON source: the
  // app has no source mode for it either.
  if (isExcalidraw.value || isDrawio.value) return false
  if (isMarkdown.value || isHtml.value || isOpenapi.value || isTable.value) return viewMode.value === 'raw'
  return true
})

/** Rendered markdown preview is active. Its reading column is capped at 900px
 *  by the shared .markdown-preview .markdown-body rule (css/content.css), the
 *  same as the in-app file viewer, so the wide-screen .share-content cap must
 *  be lifted here to let the scrollbar hug the viewport edge. */
const isMarkdownRenderedView = computed(() => isMarkdown.value && viewMode.value === 'rendered')

/** Rendered HTML preview is active (sandboxed <iframe srcdoc>). The iframe
 *  fills its parent, so the wide-screen .share-content cap must be lifted here
 *  to let the page use the full width beside the TOC — a fixed 1080px column
 *  would letterbox arbitrary HTML layouts. No reading-column rule replaces the
 *  cap (unlike markdown): the HTML controls its own layout. */
const isHtmlRenderedView = computed(() => isHtml.value && viewMode.value === 'rendered')

/** Rendered CSV/TSV table is active. Like HTML it must escape the 1080px
 *  reading-column cap: a data table needs the full width. */
const isTableRenderedView = computed(() => isTable.value && viewMode.value === 'rendered')

const hasToc = computed(() => {
  if (!file.value || error.value) return false
  if (file.value.isBinary || file.value.tooLarge) return false
  // Mirror the file browser: OpenAPI renders through its own Swagger UI
  // sidebar (fileSupportsToc returns false for openapi in rendered view),
  // so no heading outline is extracted or shown.
  if (file.value.subtype === 'openapi') return false
  // A canvas has no headings to outline — and the scene JSON would produce a
  // bogus (or empty) outline.
  if (isExcalidraw.value || isDrawio.value) return false
  // HTML rendered preview is a sandboxed <iframe srcdoc>: its inner DOM is
  // unreachable from here, so a source-derived outline can neither index the
  // rendered headings nor jump to them. Hide the TOC in that mode — it comes
  // back in source view, where entries jump by line through the code viewer.
  if (isHtml.value && viewMode.value === 'rendered') return false
  // The table view has no headings to outline; source view still has one.
  if (isTable.value && viewMode.value === 'rendered') return false
  return isMarkdown.value || isTextContent.value
})

// ─── File shape (mirrors store.selectFile extension detection) ───
function decorateFile(data: ShareFile): ShareFile {
  const lower = (data.name || '').toLowerCase()
  const imageExts = ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.bmp', '.ico', '.tiff', '.tif', '.avif']
  const audioExts = ['.mp3', '.wav', '.ogg', '.m4a', '.aac', '.flac', '.wma', '.opus']
  const videoExts = ['.mp4', '.mkv', '.avi', '.mov', '.webm', '.flv', '.wmv', '.m4v', '.3gp', '.m3u8']
  const officeExts = ['.docx', '.xlsx', '.pptx', '.xls']
  if (lower.endsWith('.pdf')) data.isPdf = true
  if (imageExts.some(e => lower.endsWith(e))) data.isImage = true
  if (audioExts.some(e => lower.endsWith(e))) data.isAudio = true
  if (videoExts.some(e => lower.endsWith(e))) data.isVideo = true
  if (officeExts.some(e => lower.endsWith(e))) data.isOffice = true
  const htmlExts = ['.html', '.htm', '.xhtml']
  if (htmlExts.some(e => lower.endsWith(e))) data.isHtml = true
  if (data.subtype === 'excalidraw') data.isExcalidraw = true
  if (data.subtype === 'drawio') data.isDrawio = true
  return data
}

/**
 * Load the shared file (targetPath === '') or a file the document references
 * (?path= on the token-scoped content endpoint). Both return the same
 * FileContent JSON, so every preview branch below is reused unchanged.
 */
async function loadFile(targetPath: string) {
  loading.value = true
  error.value = ''
  linkError.value = false
  // A fresh file always opens in its rendered/preview view. (Mirrors the App's
  // file-view reset on file change — guards against reusing this instance for
  // another file while still toggled to source.)
  viewMode.value = 'rendered'
  // Reset the TOC up front: a failed load must not leave the previous file's
  // outline on screen.
  tocItems.value = []
  activeTocId.value = ''
  try {
    const url = targetPath
      ? `${shareApiUrl('content')}?path=${encodeURIComponent(targetPath)}`
      : shareApiUrl('file')
    const resp = await fetch(url)
    if (!resp.ok) {
      // A followed link can fail while the shared file itself is still fine
      // (deleted target, directory, or outside the share's scope) — say which,
      // and keep Back available so the reader is not stranded.
      if (targetPath) {
        linkError.value = true
        error.value = t('share.linkUnavailable')
      } else {
        error.value = t('share.notFound')
      }
      file.value = null
      return
    }
    const data = await resp.json()
    decorateFile(data)
    file.value = data
    currentPath.value = targetPath || data.path || ''
    if (!targetPath) {
      sharedPath.value = data.path || ''
      setSharedFile(data.path, data.name)
    }

    // Build TOC for markdown / text content.
    if (isTextContent.value) {
      const lang = isMarkdown.value ? 'markdown' : (rawLanguage.value || 'plaintext')
      if (typeof data.content === 'string' && data.content) {
        tocItems.value = extractToc(data.content, lang)
      }
    }
    // A freshly opened document is read from the top: start the outline on its
    // first section (mirrors the in-app TocPanel).
    releaseTocFollowHold()
    activeTocId.value = tocItems.value[0]?.id || ''
    // Keep store project/home roots empty so markdown file-path annotations
    // inside the shared doc cannot resolve to clickable in-app file opens.
    store.state.projectRoot = store.state.projectRoot || ''
    store.state.homeDir = store.state.homeDir || ''
    // Desktop opens with the TOC rail visible; narrow screens default closed
    // (opened on demand via the top-bar button → slide-in drawer).
    tocOpen.value = !isNarrow.value
    // A newly opened document starts at the top. Done after the DOM swap
    // (nextTick) so the new content's height is in place before we reset.
    await nextTick()
    contentRef.value?.scrollTo({ top: 0 })
  } finally {
    loading.value = false
  }
}

/** A deep-link target from the URL (?path=), or '' for the shared file. */
function targetFromUrl(): string {
  try {
    return new URLSearchParams(location.search).get('path') || ''
  } catch {
    return ''
  }
}

/** Follow a relative link inside the document: switch in place, push history. */
function openLinkedFile(target: string) {
  if (!target || target === currentPath.value) return
  try {
    history.pushState({ sharePath: target }, '', shareDeepLink(target))
    pushedDepth.value += 1
  } catch {
    // History unavailable (rare); the in-place switch still works.
  }
  void loadFile(target)
}

function goBack() {
  if (pushedDepth.value > 0) {
    // popstate handler performs the actual load.
    history.back()
    return
  }
  if (props.canBackOut) {
    // A file opened from a folder listing: Back returns to the folder rather
    // than loading the (directory) share target, which has no file content.
    emit('back-out')
    return
  }
  // No history entry to unwind (e.g. reloaded directly on a deep link): fall
  // back to the shared file itself.
  void loadFile('')
}

/** Browser Back/Forward within this share. */
function onPopState() {
  const target = targetFromUrl()
  if (target === currentPath.value) return
  if (pushedDepth.value > 0) pushedDepth.value -= 1
  void loadFile(target)
}

/** A link inside the rendered document was clicked (shareLinks.ts). */
function onShareOpenFile(e: Event) {
  const path = (e as CustomEvent).detail?.path
  if (typeof path === 'string' && path) openLinkedFile(path)
}

function scrollToHeading(id: string) {
  const root = contentRef.value
  if (!root) return
  const el = root.querySelector(`#${CSS.escape(id)}`)
  if (!el) return
  // Scroll ONLY the content column (never the outer page / header). A bare
  // scrollIntoView({smooth}) would scroll every scrollable ancestor and, during
  // the multi-frame animation, drift off target when async content (images,
  // mermaid, tables) reflows — pushing the topbar out of view. Compute the
  // heading's absolute position inside .share-content and scroll just that
  // container, matching the two-phase approach used for the in-app viewer.
  const targetTop = el.getBoundingClientRect().top - root.getBoundingClientRect().top + root.scrollTop
  root.scrollTo({ top: targetTop, behavior: 'smooth' })
  // Flash the jumped heading (reuses the canonical .line-flash animation,
  // same as the in-app markdown preview anchor jump).
  flashElement(el)
}

// ─── TOC scroll-follow ───
// Highlight the section currently in view, so the outline tracks reading
// instead of only reacting to clicks. Two drivers, mirroring the in-app
// TocPanel: rendered markdown follows the content scroller's geometry, and
// CodeMirror-rendered bodies (raw source view) follow the editor's
// `cm-editor-viewport-line` event, because it virtualizes its DOM.

/** A heading becomes "current" once its top passes this distance from the top
 *  of the content viewport. */
const TOC_SPY_OFFSET = 60
let tocSpyFrame = 0

function syncActiveTocFromScroll() {
  const root = contentRef.value
  const items = tocItems.value
  if (!root || !items.length || showRawSourceView.value) return
  // While the smooth jump from a TOC click is still animating, the viewport
  // sweeps across every section in between — keep the clicked item instead.
  if (tocFollowHeld()) return
  const rootTop = root.getBoundingClientRect().top
  let current = items[0]
  for (const item of items) {
    const el = root.querySelector(`#${CSS.escape(item.id)}`)
    if (!el) continue
    if (el.getBoundingClientRect().top - rootTop > TOC_SPY_OFFSET) break
    current = item
  }
  activeTocId.value = current.id
}

function onContentScroll() {
  if (tocSpyFrame) return
  tocSpyFrame = requestAnimationFrame(() => {
    tocSpyFrame = 0
    syncActiveTocFromScroll()
  })
}

/** Raw/source view: highlight the deepest entry at or above the line at the
 *  middle of the editor's viewport. */
function onEditorViewportLine(e: Event) {
  if (!showRawSourceView.value || tocFollowHeld()) return
  const detail = (e as CustomEvent).detail
  const line = detail?.line
  if (typeof line !== 'number') return
  // Only this document's editor: another viewer (a stacked panel) may emit too.
  if (detail.path && detail.path !== file.value?.path) return
  let match: TocItem | null = null
  for (const item of tocItems.value) {
    if (typeof item.line !== 'number') continue
    if (item.line > line) break
    match = item
  }
  if (match) activeTocId.value = match.id
}

/** After a TOC click, hold the clicked item for the duration of the smooth
 *  scroll (and the heading flash) so the follow does not flicker through the
 *  sections it passes on the way. Same window as the in-app TocPanel. */
const TOC_FOLLOW_HOLD_MS = 1500
let tocFollowHoldUntil = 0
let tocFollowHoldTimer: ReturnType<typeof setTimeout> | null = null

function holdTocFollow() {
  tocFollowHoldUntil = Date.now() + TOC_FOLLOW_HOLD_MS
  if (tocFollowHoldTimer) clearTimeout(tocFollowHoldTimer)
  tocFollowHoldTimer = setTimeout(() => {
    tocFollowHoldUntil = 0
    tocFollowHoldTimer = null
  }, TOC_FOLLOW_HOLD_MS)
}

function tocFollowHeld() {
  return Date.now() < tocFollowHoldUntil
}

function releaseTocFollowHold() {
  if (tocFollowHoldTimer) clearTimeout(tocFollowHoldTimer)
  tocFollowHoldTimer = null
  tocFollowHoldUntil = 0
}

// Keep the active entry inside the outline's visible area when scroll-follow
// moves past the fold (and when a drawer is opened mid-document, so it starts
// on the section being read rather than at the top of the list).
// `block: 'nearest'` is a no-op for an already-visible row, so normal scrolling
// produces no feedback loop.
watch([activeTocId, tocOpen, isNarrow], () => {
  nextTick(() => {
    const panel = isNarrow.value ? tocDrawerRef.value : tocRailRef.value
    const el = panel?.querySelector<HTMLElement>('.share-toc-item.active')
    el?.scrollIntoView?.({ block: 'nearest' })
  })
})

// ─── View toggle ───

function toggleViewMode() {
  viewMode.value = viewMode.value === 'rendered' ? 'raw' : 'rendered'
  // The body DOM is replaced by the toggle, so re-derive the highlight from the
  // view that just appeared (CodeMirror reports its own line as it settles).
  nextTick(syncActiveTocFromScroll)
}

// ─── TOC jump routing ───
// CodeMirror-rendered bodies (pure code files, or markdown/html/openapi toggled
// to source) have no heading DOM, so TOC entries jump by line through the
// `cm-scroll-to-line` window event CodeMirrorViewer listens for. Rendered
// markdown previews keep the old heading-anchor jump.

// The CodeMirror viewer is an async chunk (defineAsyncComponent). A user can
// click a TOC entry right after toggling to source, while the editor is still
// loading and its window listener is not yet registered. The first dispatch is
// synchronous (lowest latency when the editor is already mounted); if the
// editor has not acknowledged it via `cm-scroll-to-line-handled`, retry every
// animation frame until it does (or a frame budget runs out), so an
// immediately-after-toggle click is never lost.
const LINE_SCROLL_MAX_ATTEMPTS = 60
let lineScrollRequestId = 0
let activeLineScrollCancel: (() => void) | null = null

function scrollToCodeLine(line: number) {
  const f = file.value
  if (!f?.path) return
  // Capture for use inside the rAF-retry closure (narrowing is lost there).
  const filePath = f.path
  const requestId = ++lineScrollRequestId
  let attempts = 0
  let handled = false

  activeLineScrollCancel?.()

  function onHandled(e: Event) {
    if ((e as CustomEvent).detail?.requestId !== requestId) return
    handled = true
    cleanup()
  }

  function cleanup() {
    window.removeEventListener('cm-scroll-to-line-handled', onHandled)
    if (activeLineScrollCancel === cleanup) activeLineScrollCancel = null
  }

  activeLineScrollCancel = cleanup
  window.addEventListener('cm-scroll-to-line-handled', onHandled)

  function tryScroll() {
    attempts += 1
    window.dispatchEvent(new CustomEvent('cm-scroll-to-line', {
      detail: { line, path: filePath, requestId },
    }))
    if (!handled && attempts < LINE_SCROLL_MAX_ATTEMPTS) {
      requestAnimationFrame(tryScroll)
    } else {
      cleanup()
    }
  }
  tryScroll()
}

function scrollToTocItem(item: TocItem) {
  // Highlight the target immediately and hold it through the jump, so the
  // follow does not trail behind the animation.
  activeTocId.value = item.id
  holdTocFollow()
  if (showRawSourceView.value) {
    if (item.line) scrollToCodeLine(item.line)
    return
  }
  scrollToHeading(item.id)
}

onMounted(() => {
  rebuildNarrowQuery()
  // The scale is part of the query string, so flipping the fit switch needs a
  // fresh MediaQueryList — see rebuildNarrowQuery. UI_SCALE_EVENT (not `resize`)
  // is the only signal, because scaling does not change the viewport.
  window.addEventListener(UI_SCALE_EVENT, rebuildNarrowQuery)

  const token = parseTokenFromPath()
  if (!token) {
    error.value = t('share.invalidUrl')
    loading.value = false
    return
  }
  setShareToken(token)
  // A deep link (?path=) opens straight to a referenced file; a folder share
  // passes the clicked file in as a prop.
  void loadFile(props.initialPath || targetFromUrl())
  window.addEventListener(SHARE_OPEN_FILE_EVENT, onShareOpenFile)
  window.addEventListener('popstate', onPopState)
  // Scroll-follow of the outline (rendered view) + the editor's viewport line
  // (raw source view).
  contentRef.value?.addEventListener('scroll', onContentScroll, { passive: true })
  window.addEventListener('cm-editor-viewport-line', onEditorViewportLine)
})

onBeforeUnmount(() => {
  window.removeEventListener(UI_SCALE_EVENT, rebuildNarrowQuery)
  tocMq?.removeEventListener('change', syncNarrow)
  tocMq = null
  contentRef.value?.removeEventListener('scroll', onContentScroll)
  if (tocSpyFrame) cancelAnimationFrame(tocSpyFrame)
  tocSpyFrame = 0
  releaseTocFollowHold()
  window.removeEventListener('cm-editor-viewport-line', onEditorViewportLine)
  window.removeEventListener(SHARE_OPEN_FILE_EVENT, onShareOpenFile)
  window.removeEventListener('popstate', onPopState)
})
</script>

<style scoped>
/* Structural chrome (.share-view/.share-topbar/.share-body/.share-content/
   .share-toc/.share-btn/…) lives in css/share-chrome.css — the SAME source the
   markdown HTML export embeds. Only page-specific rules stay below. */

.share-status { font-size: var(--font-size-sm); color: var(--text-muted, #656d76); }
.share-error { color: #cf222e; }

.share-center-hint {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-6);
  height: 100%;
  padding: calc(32 * var(--dp));
  text-align: center;
}

/* Placeholder fills the reading column and left-aligns like the real body. */
.share-center-hint--skeleton {
  align-items: stretch;
  justify-content: flex-start;
  text-align: left;
}

.share-error-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  height: 100%;
  padding: calc(32 * var(--dp));
  color: var(--text-muted, #656d76);
  text-align: center;
}

.share-error-title { font-size: var(--font-size-2xl); font-weight: var(--font-weight-semibold); color: var(--text-primary, #1f2328); }
.share-error-desc { font-size: var(--font-size-md); max-width: calc(480 * var(--dp)); overflow-wrap: break-word; }

.share-html-iframe {
  width: 100%;
  height: 100%;
  border: none;
}

/* OpenAPI preview fills the visible content area. .share-content is an
   overflow:auto scroller whose height is determined by its children, so a
   flex:1 child would collapse to content height. Pin the viewer to the
   scroller's visible viewport instead. */
.share-fill-viewer {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  display: flex;
  flex-direction: column;
}

/* Download button of the "no preview / too large" fallback.
   `border: none` and `font-family: inherit` are NOT decoration: this element
   used to be an `<a href download>`, and when it became a `<button>` (so the
   download could report progress) it inherited the UA button chrome — a 2px
   OUTSET border framed the accent fill, and the label fell back to the UA's
   13.33px Arial instead of the page font. Both were visible on every
   un-previewable share. Same rule as design-guide §buttons: a class reused
   from an `<a>` must reset its own border. */
.share-download-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-7);
  border: none;
  border-radius: var(--radius-sm);
  background: var(--accent-color, #0969da);
  color: #fff;
  text-decoration: none;
  font-family: inherit;
  font-size: var(--font-size-lg);
  cursor: pointer;
}

/* Back affordance shown when the reader followed a link into another file. */
.share-back-btn { flex-shrink: 0; }

.share-error-back {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-2);
  cursor: pointer;
}

/* Single-file image / SVG: centered full-bleed host around the shared
   .image-block figure (header + image). */
.share-image-view {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 100%;
  padding: calc(24 * var(--dp));
  box-sizing: border-box;
  background: var(--bg-primary, #fff);
  overflow: auto;
}

/* The global .image-block-wrapper is width:fit-content for markdown text flow;
   inside the full-screen share host it must fit the available space and center
   the image (the action toolbar now floats over the image top-right corner). */
.share-image-view .image-block-wrapper {
  margin: 0;
  max-width: 100%;
  max-height: 100%;
}

.share-image-view .share-image-img {
  display: block;
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
}

/* Narrow-screen TOC drawer (backdrop + slide-in panel) is defined in
   css/share-chrome.css so both share views use one copy. The panel reuses
   .share-toc from the same file for sizing/item styles. */

/* On very wide screens the content column would stretch content (PDFs, code)
   unreasonably wide. Cap it and center it, leaving generous side margins. */
@media (min-width: 1100px) {
  .share-content {
    max-width: calc(1080 * var(--dp));
    margin: 0 auto;
  }
}

/* Rendered previews align with the in-app file viewer: markdown's reading
   column is capped at 900px by the shared .markdown-body padding rule, and the
   HTML iframe is self-laying-out. In both cases the .share-content wide-screen
   cap must NOT shrink the scroll container — otherwise the scrollbar would
   float mid-window instead of hugging the edge (markdown) or the HTML page
   would be letterboxed inside a fixed column (HTML). */
@media (min-width: 1100px) {
  .share-content[data-markdown-rendered],
  .share-content[data-html-rendered],
  .share-content[data-table-rendered] {
    max-width: none;
    margin: 0;
  }
}
</style>
