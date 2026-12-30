<template>
  <div class="file-viewer">
    <!-- Common header -->
    <FileHeader
      v-if="file && !loading && !file.error"
      :file="file"
      :view-mode="markdownViewMode"
      :toc-open="tocOpen"
      :search-open="searchOpen"
      :word-wrap="wordWrap"
      :show-line-numbers="showLineNumbers"
      :sticky-scroll="stickyScroll"
      :overlay-open="fileNav.overlayOpen.value"
      :editing="editing"
      :visual-editing="editing && markdownEditMode === 'wysiwyg'"
      :can-navigate-back="canNavigateBack"
      :can-go-back-file="fileNav.canGoBack.value"
      :can-go-forward-file="fileNav.canGoForward.value"
      :back-label="backLabel"
      :html-inspect-active="htmlInspectActive"
      :can-translate="canTranslate"
      :translate-busy="translating"
      :encoding="fileEncoding"
      :detected-encoding="file?.encoding || ''"
      @set-encoding="handleSetEncoding"
      @translate="translateTo()"
      @delete="handleDeleteRequest(file.path)"
      @toggle-view="handleToggleViewRequest"
      @toggle-edit="handleToggleEdit"
      @edit-wysiwyg="handleWysiwygEdit"
      @show-details="emit('showDetails')"
      @open-git-history="emit('openGitHistory')"
      @toggle-toc="emit('toggleToc')"
      @toggle-search="handleToggleSearch"
      @open-as-text="handleOpenAsText"
      @toggle-word-wrap="toggleWordWrap"
      @toggle-line-numbers="toggleLineNumbers"
      @toggle-sticky-scroll="toggleStickyScroll"
      @refresh="emit('refresh')"
      @overlay-close="handleOverlayCloseRequest"
      @navigate-back="handleNavBack"
      @navigate-forward="handleNavForward"
      @share-link="emit('shareLink')"
      @export-html="handleExportHtml"
      @fit-width="handleFitWidth"
      @set-as-background="(path) => emit('setAsBackground', path)"
      @quote-in-chat="(path) => emit('quoteInChat', path)"
      @export-drawio="handleExportDrawio"
      @toggle-html-inspect="htmlInspectActive = !htmlInspectActive"
    />

    <!-- Translation exists: switch between the original document and the
         translated one. The translation is cached server-side by content, so
         the bar never triggers a second model call unless asked to. -->
    <div v-if="translateLang && !file?.isPdf" class="file-translate-bar">
      <button class="file-translate-chip" :class="{ 'is-active': !showingTranslation }" @click="showingTranslation = false">{{ t('file.translate.original') }}</button>
      <button class="file-translate-chip" :class="{ 'is-active': showingTranslation }" @click="showingTranslation = true">{{ t('file.translate.translation') }}</button>
      <span class="file-translate-lang">{{ translateLangLabel }}</span>
      <span class="file-translate-spacer" />
      <button class="file-translate-chip" :disabled="translating" @click="retranslate">{{ t('file.translate.retranslate') }}</button>
    </div>

    <!-- Content row: file content + (wide-screen) inline TOC dock -->
    <div class="file-viewer-body" :data-toc-side="tocDockSide">
      <div class="file-viewer-content" ref="contentRef">
        <!-- Loading (suppressed when external loading mask is active to avoid double flash).
             A preview has no rows to preserve, so the placeholder previews the
             text shape instead of centring a spinner in an empty pane. -->
        <div v-if="loading && !externalLoading" class="loading">
          <PanelSkeleton class="file-viewer-skeleton" variant="text" :rows="10" :label="t('common.loading')" />
        </div>

      <!-- Error -->
      <div v-else-if="file.error" class="error-bubble">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><circle cx="12" cy="12" r="10"/><line x1="12" y1="8" x2="12" y2="12"/><line x1="12" y1="16" x2="12.01" y2="16"/></svg>
        <span>{{ file.error }}</span>
      </div>

      <!-- PDF:原页 + 右侧译文栏（译文栏只在这份文件有译文时出现）。
           中间的分隔条复用 SplitDivider（其他分栏页都在用同一个），
           拖动调宽窄，默认宽窄与旧版 CSS 相同。 -->
      <div v-else-if="file.isPdf" class="pdf-trans-split" :class="{ 'is-stacked': pdfSplitStacked }">
        <PdfPreview
          ref="pdfPreviewRef"
          :file="file"
          :search-open="searchOpen"
          :blocks="pdfTransOpen ? pdfTransBlockList : []"
          @close-search="emit('closeSearch')"
          @pick-block="pickPdfBlockFromPage"
        />
        <template v-if="pdfTransOpen">
          <SplitDivider
            class="pdf-trans-divider"
            :orientation="pdfSplitStacked ? 'vertical' : 'horizontal'"
            @dragmove="onPdfSplitDrag"
          />
          <PdfTranslationPanel
            :style="pdfTransStyle"
            :pages="pdfTransPages"
            :translations="pdfTransMap"
            :pending="pdfTransPending"
            :selected-id="pdfTransSelected"
            :pick-seq="pdfTransPickSeq"
            :loading="pdfTransLoading"
            :file-path="file.path"
            :failed="pdfTransFailed"
            @pick="pickPdfBlock"
            @close="closePdfTranslation"
            @visible="requestPdfBlocks"
            @need-page="requestPdfPage"
          />
        </template>
      </div>

      <!-- Image -->
      <ImagePreview
        v-else-if="file.isImage"
        :file="file"
      />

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

      <!-- Office (Word/Excel/PPT) -->
      <OfficePreview
        v-else-if="file.isOffice"
        ref="officePreviewRef"
        :file="file"
      />

      <!-- Excalidraw diagram (opens directly in the editor) -->
      <ExcalidrawViewer
        v-else-if="file.isExcalidraw"
        ref="excalidrawViewerRef"
        :file="file"
      />

      <!-- draw.io diagram (editor is downloaded on first use, then iframed) -->
      <DrawioViewer
        v-else-if="file.isDrawio"
        ref="drawioViewerRef"
        :file="file"
        @request-close="handleDrawioRequestClose"
      />

      <!-- Archive: show the archive itself first (size, time, download), with
           an explicit button to browse its contents. -->
      <ArchiveInfoBody
        v-else-if="isArchive"
        :path="file.path"
        :name="file.name"
        :size="file.size"
        :modified="file.modified"
      />

      <!-- Too large -->
      <div v-else-if="file.tooLarge" class="raw-content-viewer">
        <UnsupportedFileBody
          :name="file.name"
          :path="file.path"
          :size="file.size"
          :description="t('file.viewer.fileTooLarge')"
        >
          <button class="download-btn" @click="handleDownload(file.path)">
            <Download :size="14" color="#fff" />
            {{ t('common.download') }}
          </button>
        </UnsupportedFileBody>
      </div>

      <!-- Binary file -->
      <div v-else-if="file.isBinary" class="raw-content-viewer">
        <UnsupportedFileBody
          :name="file.name"
          :path="file.path"
          :size="file.size"
          :description="t('file.viewer.binaryFile')"
        >
          <button class="download-btn" @click="handleDownload(file.path)">
            <Download :size="14" color="#fff" />
            {{ t('common.download') }}
          </button>
          <button class="open-as-text-btn" @click="handleOpenAsText">
            <Code2 :size="14" />
            {{ t('file.header.openAsText') }}
          </button>
          <button v-if="isAppMode" class="open-as-text-btn" @click="handleShareExternal">
            <Share2 :size="14" />
            {{ t('file.header.shareExternal') }}
          </button>
        </UnsupportedFileBody>
      </div>

      <!-- Markdown file -->
      <template v-else-if="isMarkdown">
        <!-- Rendered browse (not editing) -->
        <MarkdownPreview
          v-if="!editing && markdownViewMode === 'rendered'"
          ref="mdPreviewRef"
          :file="translatedMarkdownFile"
          :view-mode="markdownViewMode"
          :search-open="searchOpen"
          :word-wrap="wordWrap"
          :show-line-numbers="showLineNumbers"
          @delete="handleDeleteRequest(file.path)"
          @show-details="emit('showDetails')"
          @open-git-history="emit('openGitHistory')"
          @close-search="emit('closeSearch')"
          @capture-scroll="(entry) => emit('captureScroll', entry)"
        />
        <!-- Visual (WYSIWYG) editing — the second editing mode. Loaded lazily
             and only mounted while this mode is active. -->
        <MilkdownEditor
          v-else-if="editing && markdownEditMode === 'wysiwyg'"
          :key="file.path || '__untitled__'"
          ref="mdEditorRef"
          :content="file.content"
          :saving="saving"
          :file="file"
          @save="handleSave"
          @save-and-exit="handleSaveAndExit"
          @exit-edit="handleExitEdit"
        />
        <!-- Source/raw mode: a single CodeMirrorViewer for both browse and edit
             (editable toggles), so scroll survives the edit toggle. -->
        <!-- Source view with a translation: show the translated text instead of
             the raw source. Rendered markdown already gets the translated file
             above, so this branch is only reachable in source mode. -->
        <pre v-else-if="!editing && showingTranslation && textTranslation" class="file-translate-text hljs" v-html="translatedCodeHtml"></pre>
        <CodeMirrorViewer
          v-else
          ref="cmEditorRef"
          :file="file"
          :content="file.content"
          :language="rawFileLanguage"
          :word-wrap="wordWrap"
          :show-line-numbers="showLineNumbers"
          :sticky-scroll="stickyScroll"
          :editable="editing"
          :saving="saving"
          @save="handleSave"
          @save-and-exit="handleSaveAndExit"
          @cancel="editing = false"
          @exit-edit="handleExitEdit"
          @search-change="emit('searchChange', $event)"
        />
      </template>

      <!-- HTML file -->
      <template v-else-if="isHtml">
        <!-- Rendered browse. Gated on `!editing` like the markdown preview:
             starting an edit from here swaps in the source editor and leaving
             it returns to the rendered page, so the eye toggle never has to be
             pressed first. -->
        <div v-if="!editing && markdownViewMode === 'rendered'" class="html-preview-pane">
          <iframe
            ref="htmlPreviewRef"
            class="html-preview-iframe"
            :src="htmlPreviewSrc || undefined"
            :srcdoc="htmlPreviewSrc ? undefined : file.content"
            sandbox="allow-scripts allow-same-origin"
            @load="onHtmlPreviewLoad"
          />
          <!-- Inline find bar for the previewed document. The iframe owns its
               text nodes, so the bar is told which document to search (see
               PreviewSearchBar's `iframe` prop) — the host TreeWalker cannot
               reach them and a host Range cannot wrap them. -->
          <PreviewSearchBar
            ref="htmlSearchBarRef"
            :open="!!searchOpen"
            :iframe="htmlPreviewRef"
            @close="emit('closeSearch')"
          />
        </div>
        <CodeMirrorViewer
          v-else
          ref="cmEditorRef"
          :file="file"
          :content="file.content"
          language="xml"
          :word-wrap="wordWrap"
          :show-line-numbers="showLineNumbers"
          :sticky-scroll="stickyScroll"
          :editable="editing"
          :saving="saving"
          @save="handleSave"
          @save-and-exit="handleSaveAndExit"
          @cancel="editing = false"
          @exit-edit="handleExitEdit"
          @search-change="emit('searchChange', $event)"
        />
      </template>

      <!-- OpenAPI / Swagger spec file -->
      <template v-else-if="isOpenapi">
        <OpenApiPreview
          v-if="!editing && markdownViewMode === 'rendered'"
          :file="file"
          :view-mode="markdownViewMode"
          :chat-quote="true"
        />
        <div v-else class="raw-content-viewer">
          <CodeMirrorViewer
            ref="cmEditorRef"
            :file="file"
            :content="file.content"
            :language="rawFileLanguage"
            :word-wrap="wordWrap"
            :show-line-numbers="showLineNumbers"
            :sticky-scroll="stickyScroll"
            :editable="editing"
            :saving="saving"
            @save="handleSave"
            @save-and-exit="handleSaveAndExit"
            @cancel="editing = false"
            @exit-edit="handleExitEdit"
            @search-change="emit('searchChange', $event)"
          />
        </div>
      </template>

      <!-- CSV / TSV — rendered as a filterable, sortable data table -->
      <TablePreviewBody
        v-else-if="isTableRenderedView"
        ref="tablePreviewRef"
        :file="file"
        :translated="showingTranslation ? tableTranslation : null"
      />

      <!-- Code / plain text -->
      <div v-else class="raw-content-viewer">
        <div v-if="file.truncated" class="truncated-notice">
          <AlertTriangle :size="14" />
          {{ t('file.viewer.truncated') }}
        </div>
        <pre v-if="!editing && !isUntitled && showingTranslation && textTranslation" class="file-translate-text hljs" v-html="translatedCodeHtml"></pre>
        <CodeMirrorViewer
          v-else
          ref="cmEditorRef"
          :file="file"
          :content="file.content"
          :language="rawFileLanguage"
          :word-wrap="wordWrap"
          :show-line-numbers="showLineNumbers"
          :sticky-scroll="stickyScroll"
          :editable="editing || isUntitled"
          :saving="saving"
          :untitled="isUntitled"
          @save="handleSave"
          @save-and-exit="handleSaveAndExit"
          @cancel="editing = false"
          @exit-edit="handleExitEdit"
          @search-change="emit('searchChange', $event)"
        />
      </div>
      </div>

      <!-- Wide-screen inline TOC dock, inside the content area -->
      <TocDock
        v-if="docked && tocOpen"
        :file="tocFile"
        :pdf-outline="pdfOutline"
        :code-view="isCodeMirrorView"
        :side="tocDockSide"
        @close="emit('closeToc')"
        @jump="(line, anchorId) => emit('jump', line, anchorId)"
        @jump-page="emit('jumpPage', $event)"
      />
    </div>

    <!-- Shared diff drawer for all file types -->
    <DiffDrawer
      :visible="diffDrawer.effectiveOpen.value"
      :marker-type="drawerMarkerType"
      :char-diff="drawerCharDiff"
      :diff-lines="drawerDiffLines"
      @close="closeDrawer"
    />

    <!-- draw.io export chooser: format + where the artifact lands -->
    <DrawioExportDialog
      :open="drawioExportOpen"
      :dir-name="drawioExportDir"
      :busy="drawioExportBusy"
      @close="drawioExportOpen = false"
      @confirm="handleDrawioExport"
    />
  </div>
</template>

<script setup>
import { ref, computed, watch, onBeforeUnmount, onMounted, defineAsyncComponent } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { Download, Code2, AlertTriangle, Share2 } from 'lucide-vue-next'
import UnsupportedFileBody from './UnsupportedFileBody.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ImagePreview from '@/components/media/ImagePreview.vue'
import PdfPreview from '@/components/media/PdfPreview.vue'
import PdfTranslationPanel from '@/components/media/PdfTranslationPanel.vue'
import SplitDivider from '@/components/common/SplitDivider.vue'
import AudioPreview from '@/components/media/AudioPreview.vue'
import VideoPreview from '@/components/media/VideoPreview.vue'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent.ts'
import { readAppliedUIScale, UI_SCALE_EVENT } from '@/utils/uiScale'
const OfficePreview = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/media/OfficePreview.vue') }))
const ExcalidrawViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('./ExcalidrawViewer.vue') }))
const DrawioViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('./DrawioViewer.vue') }))
import DrawioExportDialog from './DrawioExportDialog.vue'
import MarkdownPreview from './MarkdownPreview.vue'
import TablePreviewBody from './TablePreviewBody.vue'
import ArchiveInfoBody from './ArchiveInfoBody.vue'
import PreviewSearchBar from './PreviewSearchBar.vue'
const CodeMirrorViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('./CodeMirrorViewer.vue') }))
const MilkdownEditor = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('./MilkdownEditor.vue') }))
const OpenApiPreview = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('./OpenApiPreview.vue') }))
import DiffDrawer from './DiffDrawer.vue'
import { useDiffDrawer } from '@/composables/useDiffDrawer.ts'
import { diffDrawer } from '@/composables/useMarkdownDiff.ts'
import { useFileScrollRestore } from '@/composables/useFileScrollRestore'
import { refreshTick, readTickAnnouncement } from '@/composables/useFileRefresh.ts'
import FileHeader from './FileHeader.vue'
import TocDock from './TocDock.vue'
import { getFileType } from '@/utils/fileType.ts'
import { parseTable } from '@/utils/csvTable'
import { apiPost, apiPostForm } from '@/utils/api'
import { TRANSLATE_TIMEOUT_MS } from '@/utils/apiTimeouts'
import { SUPPORTED_LOCALES } from '@/i18n/locales.ts'
import { highlightCode, languageVersion } from '@/utils/highlight'
import { store } from '@/stores/app.ts'
import { useAppMode } from '@/composables/useAppMode.ts'
import { useFileNavStack } from '@/composables/useFileNavStack.ts'
import { useFileEditor } from '@/composables/useFileEditor.ts'
import { useTocDockPreference } from '@/composables/useTocDockPreference.ts'
import { exportMarkdownToHtml, imageIssueReasonKey } from '@/utils/exportMarkdownHtml.ts'
import { DRAWIO_EXPORT_FORMATS, downloadExport, exportedFileName, saveExportToProject } from '@/utils/drawioExport.ts'
import { downloadBlob, downloadFileByPath } from '@/utils/download.ts'
import { buildHtmlPreviewSrc, buildTranslatedHtmlPreviewSrc, installPreviewFocusGuard, installPreviewLinkHandler, installPreviewScrollbar, installPreviewSearchStyles, watchPreviewTheme } from '@/utils/htmlPreview.ts'
import { stripModelPreamble } from '@/utils/translationCleanup.ts'
import { guessTextLang } from '@/utils/textLanguage'
import { attachIframeSelectionQuoteBridge, installIframeSearchShortcut, resolveIframeWindow } from '@/utils/iframeSelectionQuote.ts'
import { makeIframeQuoteShowHandler, useQuoteQuestion } from '@/composables/useQuoteQuestion.ts'
import { useHtmlInspect } from '@/composables/useHtmlInspect.ts'
import { useToast } from '@/composables/useToast.ts'
import { useFeatureFlags } from '@/composables/useFeatureFlags'
import { useCodeEditorSave } from '@/composables/useCodeEditorSave.ts'
import { encodingRevision, getPreferredEncoding, setPreferredEncoding } from '@/utils/fileEncoding'
import { wysiwygBlockReason } from '@/utils/markdownWysiwyg.ts'
import { getNative } from '@/utils/clawbenchNative'
import { appLog } from '@/utils/appLog'

const { t, locale } = useI18n()
const { isAppMode } = useAppMode()
const toast = useToast()
const { drawerMarkerType, drawerCharDiff, drawerDiffLines, closeDrawer } = useDiffDrawer()
// diffDrawer is imported from useMarkdownDiff (encapsulated TabDrawer)

const props = defineProps({
    file: Object,
    tocOpen: Boolean,
    searchOpen: Boolean,
    markdownViewMode: String,
    externalLoading: Boolean,
    /** Inline TOC dock payload (wide-screen only). */
    tocFile: Object,
    pdfOutline: { type: Array, default: () => [] },
    /** Wide-screen layout — renders the inline TOC dock vs narrow drawer. */
    docked: { type: Boolean, default: false },
    canNavigateBack: Boolean,
    backLabel: String,
    /** Whether selecting text in the rendered HTML preview surfaces the quote
     *  bar. The main app enables it; the share SPA (no session/chat) keeps it
     *  off — the same gate OpenApiPreview uses. */
    chatQuote: { type: Boolean, default: false },
})
const emit = defineEmits(['delete', 'showDetails', 'openGitHistory', 'toggleToc', 'closeToc', 'toggleSearch', 'closeSearch', 'searchChange', 'toggleView', 'refresh', 'openFile', 'overlayClose', 'closeUntitled', 'navigateBack', 'navigateForward', 'shareLink', 'jump', 'jumpPage', 'setAsBackground', 'captureScroll', 'quoteInChat', 'openSearch'])

const fileNav = useFileNavStack()
const fileType = computed(() => props.file ? getFileType(props.file.name) : null)
const rawFileLanguage = computed(() => getFileType(props.file?.name)?.lang || 'plaintext')
const isMarkdown = computed(() => fileType.value?.isMarkdown || false)
const isHtml = computed(() => fileType.value?.isHtml || false)
const isOpenapi = computed(() => props.file?.subtype === 'openapi')
const isArchive = computed(() => Boolean(props.file?.isArchive || fileType.value?.isArchive))
// Delimited text (CSV/TSV) renders as a data table in the rendered view and
// falls back to the plain-text editor for source view / editing.
const isTableFile = computed(() => fileType.value?.isTable || false)
const isTableRenderedView = computed(
    () => isTableFile.value && !editing.value && props.markdownViewMode === 'rendered',
)
// Whether the current view is rendered by CodeMirrorViewer. Code/plain text is
// always CodeMirror. Markdown uses the SearchDrawer only for the rendered
// preview; raw source view and editing are CodeMirror. HTML/OpenAPI rendered
// views (iframe/ReDoc) fall back to the SearchDrawer as well — but an edit
// session started from that preview IS the source editor, so it counts as
// CodeMirror too. Media/binary/oversized/errored files never render CodeMirror.
const isCodeMirrorView = computed(() => {
    if (!props.file || props.file.isExcalidraw || props.file.isDrawio) return false
    if (props.file.isImage || props.file.isAudio || props.file.isVideo || props.file.isPdf || props.file.isOffice || props.file.isArchive) return false
    if (props.file.isBinary || props.file.tooLarge || props.file.error) return false
    if (isMarkdown.value) return (editing.value && markdownEditMode.value === 'source') || (!editing.value && props.markdownViewMode !== 'rendered')
    if (isHtml.value || isOpenapi.value) return editing.value || props.markdownViewMode !== 'rendered'
    if (isTableFile.value) return !isTableRenderedView.value
    return true
})
const loading = ref(false)
const contentRef = ref(null)
const pdfPreviewRef = ref(null)
const officePreviewRef = ref(null)
const htmlPreviewRef = ref(null)
/** CSV/TSV table view — owns its own search box. */
const tablePreviewRef = ref(null)
/** Inline find bar for the HTML preview's own document. */
const htmlSearchBarRef = ref(null)
/** Cache-buster for the HTML preview iframe (see htmlPreviewSrc). */
const htmlPreviewTimestamp = ref(Date.now())
/**
 * Last document content this preview was reloaded for.
 *
 * The reload must follow the BYTES, not the fact that a refresh ran: the
 * content watcher fires on every refresh (selectFile assigns the object), and
 * reloading the frame for identical content costs a full re-parse, script
 * re-run and re-layout of the previewed page for nothing.
 *
 * A plain `ref` rather than a module-level `let`: `<script setup>` compiles
 * every top-level binding into the setup function's return value, and a `let`
 * carrying a type annotation there is a parse error.
 */
const lastHtmlContent = ref(null)
/** Path `lastHtmlContent` belongs to, so a file switch always reloads. */
const lastHtmlPath = ref('')
/**
 * How many times the previewed document has been (re)navigated.
 *
 * Deliberately a plain module-local number, NOT a ref: it is a diagnostic
 * counter the tests observe (a document reload is a full re-parse + script
 * re-run + re-layout, so "was it reloaded?" is the behaviour being pinned).
 * Making it reactive would re-render the viewer for a number nothing displays.
 */
let htmlPreviewReloads = 0
const quoteQuestion = useQuoteQuestion()
/** Selection→quote bridge for the previewed HTML document (null when detached). */
let disposeHtmlQuoteBridgeFn = null
/** Path of the document the bridge was attached to, for bar dismissal. */
let htmlQuoteBridgePath = ''
/** Ctrl+F forwarder installed inside the previewed document. */
let disposeHtmlSearchShortcut = null
/** Repaints the injected sheets when the app theme changes. */
let disposeHtmlThemeWatcher = null
/** Takes over outbound-link clicks the sandbox would otherwise swallow. */
let disposeHtmlLinkHandler = null
/** Keeps the previewed document from taking focus out of the app. */
let disposeHtmlFocusGuard = null

// ── Translating the preview ───────────────────────────────────
// Read-only views only: a translation replaces the displayed text, which must
// never happen under an editor's cursor.
const translateLang = ref('')
const showingTranslation = ref(false)
const translating = ref(false)
const textTranslation = ref('')
const tableTranslation = ref(null)
const htmlTranslateTs = ref(Date.now())
const htmlTranslateRefresh = ref(false)

/**
 * The translated source keeps its syntax colours: the text is passed through the
 * same highlighter the markdown code blocks use (identifiers, keywords and
 * punctuation survive translation, so the colours still line up). A language
 * from the lazy tier is warmed by the first call and repaints when it lands.
 */
const translatedCodeHtml = computed(() => {
    void languageVersion.value
    return highlightCode(textTranslation.value, rawFileLanguage.value)
})

const translateLangLabel = computed(
    () => SUPPORTED_LOCALES.find((l) => l.code === translateLang.value)?.label ?? translateLang.value,
)

const canTranslate = computed(() => {
    const f = props.file
    if (!f || editing.value || f.untitled || f.isBinary || f.tooLarge || f.error) return false
    if (isOpenapi.value) return false
    // A PDF has no text `content` — the preview renders the raw file. Its
    // translation is the reading rail beside the page, gated by the feature
    // switch (see pdfTransOpen below).
    if (f.isPdf) return pdfTransEnabled.value
    // The raw source of an HTML document is markup, not prose; only the
    // rendered page is worth translating.
    if (isHtml.value) return props.markdownViewMode === 'rendered'
    return !!f.content
})

// ── PDF 译文栏 ───────────────────────────────────────────────
// 译文按段翻、按段缓存：译文以块 id 为键，与按内容哈希缓存的服务端译文
// 配合使用。段落来自 /api/fs/pdf-text（每段带页内坐标），点某段回 PDF 框出
// 对应原文——这就是「点哪看哪」收进整篇译文里的那一半功能。
const { pdfTransEnabled } = useFeatureFlags()

/** Whether the translation rail is showing. */
const pdfTransOpen = ref(false)
/** Parsed paragraphs per page, as returned by /api/fs/pdf-text. */
const pdfTransPages = ref([])
/** block.id -> 中文译文 */
const pdfTransMap = ref({})
/** 正在翻的块：block.id -> true */
const pdfTransPending = ref({})
/** 当前选中的块 id（画在 PDF 上的高亮跟着它走）。 */
const pdfTransSelected = ref('')
/**
 * 在 PDF 页面上点中一段原文的次数。每次 +1，译文栏据此滚到 `pdfTransSelected`。
 * 用序号而不是靠 id 变化：同一段连点两次时 id 没变，但用户确实想再看一次。
 */
const pdfTransPickSeq = ref(0)
const pdfTransLoading = ref(false)
const pdfTransBusy = ref(false)
/** 翻失败过的块数：顶部状态用它区分「翻完了」和「翻失败」。 */
const pdfTransFailed = ref(0)
/**
 * Generation of the PDF translation state. Bumped whenever the file changes,
 * the feature is switched off or a new translation round starts, so a reply
 * that lands afterwards (a block translation of the previous file, a late
 * /pdf-text) is dropped instead of written into the new file's map.
 */
let pdfSeq = 0
/**
 * Blocks whose translation request is in flight (block id → AbortController).
 * Kept apart from the reactive `pdfTransPending` so aborting is a plain map
 * lookup; the reactive map mirrors it for the UI.
 */
const pdfTransInflight = new Map()
/** Block ids of the current document: block id → block (for lazy requests). */
const pdfTransBlockById = computed(() => {
    const out = {}
    for (const page of pdfTransPages.value) {
        for (const block of page.blocks || []) out[block.id] = block
    }
    return out
})
/**
 * 当前文档的全部段落（摊平成一列），交给 PdfPreview：
 * 在页面上单击某一段时，它拿这份名单和点击位置比出「点中了哪一段」。
 */
const pdfTransBlockList = computed(() =>
    pdfTransPages.value.flatMap((page) => page.blocks || []))
/**
 * 文档语言（页面原文的主要语言）：懒翻译是逐块翻的，语言不是整篇先取，
 * 而是用第一块有信号的原文猜 —— 只用于「原文已是目标语言」的提示。
 */
const pdfTransDocLang = ref('')
/** 图片页（认字）的请求控制器：page → AbortController，切文件 / 关功能时中止。 */
const pdfOcrInflight = new Map()

/**
 * 译文栏宽度（px）。0 = 还没拖过，走 CSS 里的默认宽度
 * `min(42%, 440px)`；一旦拖过就写死成 px，之后窗口怎么变都由
 * CSS 的 min/max 收口（见 .pdf-trans-split 的样式）。
 */
const pdfTransWidth = ref(0)
/** 译文栏高度（px），仅窄屏上下分栏时用。0 = 走 CSS 默认的 45%。 */
const pdfTransHeight = ref(0)
/** 译文栏可以拖到多窄：再窄就只看得到字头了。 */
const PDF_TRANS_MIN_WIDTH = 240
/** 原页至少留这么宽——公式和插图都在那边，不能被译文栏挤没。 */
const PDF_PAGE_MIN_WIDTH = 280
/** 窄屏上下分栏：译文栏最小高度、原页最小高度。 */
const PDF_TRANS_MIN_HEIGHT = 140
const PDF_PAGE_MIN_HEIGHT = 160
/**
 * 译文栏横向排版的容器最小宽度（设计像素）：原页 280 + 译文 240 + 留白。
 * 和文件管理器一样按容器自身宽度决定横排还是竖排，不看设备类型。
 */
const PDF_SPLIT_COLUMN_MIN_WIDTH = 680
const pdfSplitWidthDesignPx = ref(0)
let pdfSplitResizeObserver = null

function measurePdfSplitWidth() {
    const el = contentRef.value
    if (!el || typeof el.getBoundingClientRect !== 'function') return
    const cssWidth = el.getBoundingClientRect().width
    if (cssWidth > 0) pdfSplitWidthDesignPx.value = cssWidth / readAppliedUIScale()
}

function onPdfSplitScaleChange() {
    measurePdfSplitWidth()
}

/** 容器宽度不够就上下排，够了就左右排——与文件管理器预览分栏同一套判断。 */
const pdfSplitStacked = computed(() =>
    pdfSplitWidthDesignPx.value > 0 && pdfSplitWidthDesignPx.value < PDF_SPLIT_COLUMN_MIN_WIDTH,
)

const pdfTransStyle = computed(() => {
    if (pdfSplitStacked.value) {
        return pdfTransHeight.value > 0 ? { height: `${pdfTransHeight.value}px` } : undefined
    }
    return pdfTransWidth.value > 0 ? { width: `${pdfTransWidth.value}px` } : undefined
})

/**
 * 拖动分隔条：分隔条贴着译文栏靠原页的那条边，所以
 * - 左右分栏时「窗口右边缘到指针的距离」是译文栏宽度；
 * - 上下分栏时「窗口底边到指针的距离」是译文栏高度。
 */
function onPdfSplitDrag(clientPos) {
    const rect = contentRef.value?.querySelector('.pdf-trans-split')?.getBoundingClientRect()
        ?? contentRef.value?.getBoundingClientRect()
    if (!rect) return
    const scale = readAppliedUIScale()
    if (pdfSplitStacked.value) {
        const min = PDF_TRANS_MIN_HEIGHT * scale
        const max = Math.max(min, rect.height - PDF_PAGE_MIN_HEIGHT * scale)
        pdfTransHeight.value = Math.min(max, Math.max(min, rect.bottom - clientPos))
        return
    }
    const min = PDF_TRANS_MIN_WIDTH * scale
    const max = Math.max(min, rect.width - PDF_PAGE_MIN_WIDTH * scale)
    pdfTransWidth.value = Math.min(max, Math.max(min, rect.right - clientPos))
}

/** 清空全部 PDF 译文栏状态，并中止所有在飞的请求（换文件 / 关功能 / 重开）。 */
function resetPdfTranslation() {
    pdfSeq++
    // 眼前可见区、失败记录都只属于上一份文档，一起清掉：否则新文档的第一段
    // 会被旧的「失败过」标记挡住，永远不翻。
    pdfVisibleBlocks = []
    pdfVisiblePage = 0
    pdfFailedIds.clear()
    pdfTransFailed.value = 0
    for (const controller of pdfTransInflight.values()) controller.abort()
    pdfTransInflight.clear()
    for (const controller of pdfOcrInflight.values()) controller.abort()
    pdfOcrInflight.clear()
    pdfTransOpen.value = false
    pdfTransPages.value = []
    pdfTransMap.value = {}
    pdfTransPending.value = {}
    pdfTransSelected.value = ''
    pdfTransPickSeq.value = 0
    pdfTransLoading.value = false
    pdfTransBusy.value = false
    pdfTransDocLang.value = ''
}

/**
 * 目标语言：用户显式选过的优先，否则界面语言。若原文（第一块有语言的
 * 文字）已经是这个语言，翻过去只会逐段原样返回 —— 改用 translationTargets
 * 的规则（翻成其它支持的语言里的第一个），与划词工具条保持一致。
 */

/**
 * 译文目标语言：用户显式选过的优先，否则界面语言。
 *
 * 原文的第一块文字语言若已经等于目标语言（典型：英文界面打开中文 PDF），
 * 翻回去只会逐段原样返回 —— 这时改用另一个界面语言（zh ↔ en）。与划词工具条
 * 的 translationTargets 规则一致。
 */
function pdfTargetLang() {
    const ui = translateLang.value || uiLang()
    const firstText = pdfTransPages.value.flatMap((p) => (p.blocks || []).map((b) => b.text || ''))[0] || ''
    const src = guessTextLang(firstText)
    // 源语言与界面语言不同 → 翻成界面语言；相同（如英文界面打开中文文档）→
    // 换另一个界面语言（zh ↔ en），否则模型把原文原样返回。
    if (src !== '' && src === ui) return ui === 'zh' ? 'en' : 'zh'
    return ui
}

/**
 * 译文栏打开（或重新请求）后：只预置服务端缓存的译文；逐块翻译交给
 * 译文栏的可见性观察（懒翻译）—— 哪段滚到眼前才翻哪段。
 * `targetLang` 取一次快照：中途界面语言变了也不会让同一次打开混两种语言。
 */
async function collectPdfTranslation() {
    if (pdfTransBusy.value) return
    const seq = ++pdfSeq
    const startPath = props.file?.path ?? ''
    pdfTransBusy.value = true
    pdfTransLoading.value = true
    try {
        const targetLang = translateLang.value || uiLang()
        const res = await apiPost('/api/fs/pdf-text', {
            path: startPath,
            targetLang,
        }, {
            timeoutMs: TRANSLATE_TIMEOUT_MS,
        })
        if (seq !== pdfSeq || (props.file?.path ?? '') !== startPath) return
        const rawPages = Array.isArray(res?.pages) ? res.pages : []
        // Every block carries its page number: 点某一段译文要知道跳回哪一页。
        // 后端给的是「页 → 块」，这里摊平成块自己的字段，点击路径就只有一层。
        const pages = rawPages.map((p) => ({
            ...p,
            blocks: (p.blocks ?? []).map((b) => ({ ...b, page: p.page })),
        }))
        pdfTransPages.value = pages
        pdfTransOpen.value = true
        pdfTransSelected.value = ''
        pdfTransDocLang.value = ''
        // 后端把已经翻过的段落译文一起带回来：先直接铺上，只翻没缓存的，
        // 这样重新打开同一份 PDF 时计数不会又从 0 往上爬。
        const cached = res?.translations && typeof res.translations === 'object' ? res.translations : {}
        const prefilled = {}
        for (const [id, text] of Object.entries(cached)) {
            if (typeof text === 'string' && text) prefilled[id] = stripModelPreamble(text)
        }
        pdfTransMap.value = prefilled
        pdfTransPending.value = {}
        pdfTransDocLang.value = pdfDocLangOf(pages)
        // 文字块由译文栏报「眼前看得见哪些」（requestPdfBlocks）来决定翻谁，
        // 图片页在那一页停留够久才认字（requestPdfPage）：打开一份文档不发任何模型请求。
    } catch (e) {
        if (seq !== pdfSeq || (props.file?.path ?? '') !== startPath) return
        appLog.w('FileViewer', 'pdf text extraction failed', e)
        toast.show(e instanceof Error && e.message ? e.message : t('file.pdfTrans.failed'), { type: 'error', icon: 'warning' })
    } finally {
        if (seq === pdfSeq) {
            pdfTransBusy.value = false
            pdfTransLoading.value = false
        }
    }
}

/** 整篇原文的粗猜语言：取前几块里第一段能猜出来的文字。 */
function pdfDocLangOf(pages) {
    for (const page of pages ?? []) {
        for (const block of page.blocks ?? []) {
            const guess = guessTextLang(block.text || '')
            if (guess) return guess
        }
    }
    return ''
}

/**
 * 图片页不在这里主动认字：认字一次要把整页渲染成 PNG 发给视觉模型，
 * 几十页扫描件一打开就全发是浪费。译文栏在那一页停留够久时 emit need-page，
 * 由 requestPdfPage 按需发起（同一页只认一次，切文件/关功能时中止）。
 */

/**
 * 图片页：把这一页渲染成图片发给后端，让能看图的模型认出原文，
 * 认出来的文字当作这一页唯一的一块，后面照常翻译。
 * 同一页只认一次（ocrRequested / ocrPending）；seq 变了（换文件 / 关功能）
 * 迟到的结果直接丢弃。
 */
async function recognizePdfPage(page, seq = pdfSeq, startPath = props.file?.path ?? '') {
    if (page.ocrPending || page.ocrRequested) return
    page.ocrRequested = true
    page.ocrPending = true
    page.error = ''
    const controller = new AbortController()
    pdfOcrInflight.set(page.page, controller)
    try {
        const blob = await pdfPreviewRef.value?.pageImageBlob?.(page.page)
        if (seq !== pdfSeq || (props.file?.path ?? '') !== startPath) return
        if (!blob) throw new Error(t('file.pdfTrans.failed'))
        const form = new FormData()
        form.append('page', String(page.page))
        form.append('image', blob, `page-${page.page}.png`)
        const res = await apiPostForm('/api/fs/pdf-page-text', form, { timeoutMs: TRANSLATE_TIMEOUT_MS, signal: controller.signal })
        if (seq !== pdfSeq || (props.file?.path ?? '') !== startPath) return
        const text = String(res?.text ?? '').trim()
        if (!text) {
            page.error = t('file.pdfTrans.noText')
            return
        }
        page.blocks = [{ id: `p${page.page}-0`, text, page: page.page }]
        page.error = ''
    } catch (e) {
        if (seq !== pdfSeq || (props.file?.path ?? '') !== startPath) return
        if (controller.signal.aborted) return
        appLog.w('FileViewer', 'pdf page recognition failed', e)
        page.error = pdfPageErrorText(e)
    } finally {
        if (pdfOcrInflight.get(page.page) === controller) pdfOcrInflight.delete(page.page)
        if (seq === pdfSeq) page.ocrPending = false
    }
}

/** 把识别接口的错误码翻成这一页下面那句提示。 */
function pdfPageErrorText(e) {
    const key = e && typeof e === 'object' ? e.msgKey : ''
    if (key === 'PdfTransNeedVisionModel') return t('file.pdfTrans.needVisionModel')
    if (key === 'TranslateNoModel') return t('file.pdfTrans.noModel')
    if (e instanceof Error && e.message) return e.message
    return t('file.pdfTrans.failed')
}

/**
 * 译文栏报来「眼前看得见的块」（按离视口中心由近到远排好的 id）。
 *
 * 没有队列：只认眼前这一屏。翻完一段后由 pumpPdfTranslate 重新问一遍
 * 用户现在看到哪儿 —— 所以永远先翻眼睛正看着的那段，滚过去扫过的段
 * 不留记录、不排队。
 */
function requestPdfBlocks(ids) {
    pdfVisibleBlocks = Array.isArray(ids) ? ids.slice() : []
    pdfVisiblePage = 0
    for (const id of pdfVisibleBlocks) {
        const block = pdfTransBlockById.value[id]
        if (block?.page) {
            pdfVisiblePage = Number(block.page)
            break
        }
    }
    // 翻失败过的块：滚走（不在眼前了）就撤销「别再试」的标记，滚回来会再试一次。
    for (const id of [...pdfFailedIds]) {
        if (!pdfVisibleBlocks.includes(id)) pdfFailedIds.delete(id)
    }
    pdfTransFailed.value = pdfFailedIds.size
    pumpPdfTranslate()
}

/** 译文栏滚到了某页：图片页（还没认过字）这时才去认。 */
function requestPdfPage(pageNum) {
    if (!pdfTransOpen.value) return
    const page = pdfTransPages.value.find((p) => p.page === pageNum)
    if (!page) return
    if (page.kind === 'image' && !page.blocks?.length && !page.error && !page.ocrRequested && !page.ocrPending) {
        void recognizePdfPage(page, pdfSeq, props.file?.path ?? '')
    }
}

/**
 * 眼下能开始翻的块，按「用户现在看的顺序」排：
 * 1. 眼前这一屏里还没翻、没在翻、没失败过的块（最近的那块在最前）；
 * 2. 眼前翻完了，就沿当前页往外扩：往下 PDF_TRANSLATE_LOOKAHEAD_PAGES 页、
 *    往上同样的页数，翻完就停，不再往后找。
 */
const PDF_TRANSLATE_CONCURRENCY = 2
/** 续翻范围：当前页往下/往上各几页。先写死，将来要调再挪进配置。 */
const PDF_TRANSLATE_LOOKAHEAD_PAGES = 3
let pdfTranslateActive = 0
/** 眼前看得见的块 id，按离视口中心由近到远。 */
let pdfVisibleBlocks = []
/** 当前可见区所在的页（用来定续翻范围的起点）。 */
let pdfVisiblePage = 0
/** 翻失败过的块：不自动重发，滚走再滚回来才重试。 */
const pdfFailedIds = new Set()

/** 一块值不值得现在去翻（有原文、没译文、没在翻、没失败过）。 */
function pdfBlockTranslatable(block) {
    if (!block || !block.text) return false
    if (pdfTransMap.value[block.id] || pdfTransPending.value[block.id]) return false
    return !pdfFailedIds.has(block.id)
}
/** 眼前这一屏的待翻块，按离视口中心由近到远。 */
function visibleTranslatableBlocks() {
    const byId = pdfTransBlockById.value
    const out = []
    for (const id of pdfVisibleBlocks) {
        const block = byId[id]
        if (pdfBlockTranslatable(block)) out.push(block)
    }
    return out
}

/**
 * 续翻范围里的待翻块：当前页往下/往上各 N 页，页内按文档顺序。
 *
 * 起点页只用「用户眼前正在看的页」——一屏都没看到（文档刚打开，还没滚动）就
 * 什么都不翻，否则打开一份 PDF 就会立刻把第 1 页送去翻。
 */
function lookaheadTranslatableBlocks() {
    const pages = pdfTransPages.value
    if (!pages.length) return []
    const anchor = pdfVisiblePage
    if (!anchor) return []
    const out = []
    for (const page of pages) {
        const n = page.page
        if (n < anchor - PDF_TRANSLATE_LOOKAHEAD_PAGES || n > anchor + PDF_TRANSLATE_LOOKAHEAD_PAGES) continue
        for (const block of page.blocks || []) {
            if (pdfBlockTranslatable(block)) out.push(block)
        }
    }
    return out
}

/**
 * 挑下一批要翻的块：先把眼前这一屏翻完（包括等正在翻的那几段），眼前没活了
 * 才顺着当前页上下各 N 页续翻。只挑还没在翻的；并发满了就等，翻完一段再问
 * 一次「现在该翻谁」。
 */
function nextPdfBlocks(limit = PDF_TRANSLATE_CONCURRENCY) {
    const visible = visibleTranslatableBlocks()
    if (!visible.length && pdfVisibleBusy()) return []
    const pool = visible.length ? visible : lookaheadTranslatableBlocks()
    const out = []
    for (const block of pool) {
        if (pdfTransPending.value[block.id] || pdfTransInflight.has(block.id)) continue
        if (out.some((b) => b.id === block.id)) continue
        out.push(block)
        if (out.length >= limit) break
    }
    return out
}

/** 眼前这一屏里还有段在翻（等它们落地再决定下一段，别抢跑去看别处）。 */
function pdfVisibleBusy() {
    return pdfVisibleBlocks.some((id) => pdfTransPending.value[id] || pdfTransInflight.has(id))
}

/**
 * 推进翻译：并发有坑就挑下一批。每翻完一段（成功或失败）都会再调一次，
 * 所以用户滚到哪儿，下一段就先翻哪儿 —— 没有队列，滚过的段不留记录。
 */
function pumpPdfTranslate() {
    if (!pdfTransOpen.value) return
    while (pdfTranslateActive < PDF_TRANSLATE_CONCURRENCY) {
        const next = nextPdfBlocks(PDF_TRANSLATE_CONCURRENCY - pdfTranslateActive)
        if (!next.length) return
        for (const block of next) {
            pdfTranslateActive++
            void translatePdfBlock(block.id, block, pdfSeq).finally(() => {
                pdfTranslateActive--
                pumpPdfTranslate()
            })
        }
    }
}

/** 翻一块（已在 pdfTransMap 或 pending 里的不重发）。 */
async function translatePdfBlock(id, block, enqueuedSeq = pdfSeq) {
    if (enqueuedSeq !== pdfSeq) return
    if (pdfTransMap.value[id] || pdfTransPending.value[id]) return
    const seq = pdfSeq
    const startPath = props.file?.path ?? ''
    const targetLang = pdfTargetLang()
    const controller = new AbortController()
    pdfTransInflight.set(id, controller)
    pdfTransPending.value = { ...pdfTransPending.value, [id]: true }
    try {
        const res = await apiPost('/api/ai/translate', {
            text: block.text,
            targetLang,
        }, { timeoutMs: TRANSLATE_TIMEOUT_MS, signal: controller.signal })
        if (seq !== pdfSeq || (props.file?.path ?? '') !== startPath) return
        const zh = stripModelPreamble(res?.translation?.text ?? res?.translation ?? '')
        if (!zh) {
            pdfFailedIds.add(id)
            pdfTransFailed.value = pdfFailedIds.size
            return
        }
        pdfFailedIds.delete(id)
        pdfTransFailed.value = pdfFailedIds.size
        pdfTransMap.value = { ...pdfTransMap.value, [id]: zh }
    } catch (e) {
        if (seq !== pdfSeq || controller.signal.aborted) return
        appLog.w('FileViewer', 'pdf block translation failed', e)
        pdfFailedIds.add(id)
        pdfTransFailed.value = pdfFailedIds.size
    } finally {
        if (pdfTransInflight.get(id) === controller) pdfTransInflight.delete(id)
        if (seq === pdfSeq) {
            const next = { ...pdfTransPending.value }
            delete next[id]
            pdfTransPending.value = next
        }
    }
}

/** 点右侧某一段译文 → 左边跳到那一页并框出对应原文。 */
function pickPdfBlock(block) {
    pdfTransSelected.value = block.id
    pdfPreviewRef.value?.highlightBlock?.(block)
}

/**
 * 点左边 PDF 上的一段原文 → 右边译文栏滚到对应的那一段，同时在页面上框出
 * 这一段（和点右边译文时的那个半透明蓝框一样）。
 *
 * 框只画、不滚：用户刚点的就是那儿，再滚一遍反而把页面拽走。
 */
function pickPdfBlockFromPage(block) {
    if (!block?.id) return
    pdfTransSelected.value = block.id
    // 同一段连点两次也要能滚回去：selectedId 没变，靠序号加一通知译文栏。
    pdfTransPickSeq.value++
    pdfPreviewRef.value?.highlightBlock?.(block, { scroll: false })
}

/**
 * 关掉译文栏。
 *
 * 只把栏收起来，译文本身留着：重新点「翻译」时直接铺已缓存的译文，
 * 不用再翻一遍。页面上那个框要跟着撤掉——它是点栏里某一段画的。
 */
function closePdfTranslation() {
    pdfTransOpen.value = false
    pdfTransSelected.value = ''
    pdfPreviewRef.value?.clearHighlight?.()
}

/** The markdown preview reads the file it is given; swap in the translation. */
const translatedMarkdownFile = computed(() => {
    const f = props.file
    if (!f || !showingTranslation.value || !textTranslation.value) return f
    return { ...f, content: textTranslation.value }
})

/**
 * The target language of a translation: the interface's own language.
 *
 * There is no picker any more. The reader is already reading the interface
 * language, so it is the only sensible target and asking would be a second
 * click for the one possible answer. `SUPPORTED_LOCALES` bounds the value — the
 * server rejects anything else.
 */
function uiLang() {
    return String(locale.value || 'zh')
}

async function translateTo(lang = uiLang(), refresh = false) {
    const f = props.file
    if (!f || translating.value) return
    translating.value = true
    try {
        if (isHtml.value) {
            // The preview endpoint translates the document server-side and
            // serves it with a <base>, so relative assets keep working.
            translateLang.value = lang
            showingTranslation.value = true
            htmlTranslateRefresh.value = refresh
            htmlTranslateTs.value = Date.now()
            return
        }
        if (f.isPdf) {
            // PDF: the translation is a rail beside the page, not a replacement
            // for it — the page itself must stay readable (formulas and
            // figures live there as vector content).
            translateLang.value = lang
            await collectPdfTranslation()
            return
        }
        if (isTableRenderedView.value) {
            const parsed = parseTable(f.content ?? '', f.name ?? '')
            const cells = [...parsed.headers, ...parsed.rows.flat()]
            const res = await apiPost('/api/ai/translate/fragments', {
                fragments: cells,
                targetLang: lang,
                refresh,
            }, { timeoutMs: TRANSLATE_TIMEOUT_MS })
            const headers = res.translations.slice(0, parsed.headers.length)
            const rows = []
            let at = parsed.headers.length
            for (const row of parsed.rows) {
                rows.push(res.translations.slice(at, at + row.length))
                at += row.length
            }
            tableTranslation.value = { headers, rows }
        } else {
            const res = await apiPost('/api/ai/translate', {
                text: f.content ?? '',
                targetLang: lang,
                refresh,
            }, { timeoutMs: TRANSLATE_TIMEOUT_MS })
            textTranslation.value = res.translation.text
        }
        translateLang.value = lang
        showingTranslation.value = true
    } catch (e) {
        appLog.w('FileViewer', 'translate failed', e)
        const message = e instanceof Error && e.message ? e.message : t('file.translate.failed')
        toast.show(message, { type: 'error', icon: 'warning' })
    } finally {
        translating.value = false
    }
}

function retranslate() {
    if (translateLang.value) void translateTo(translateLang.value, true)
}

// A different file must not inherit the previous one's translation.
watch(() => props.file?.path, () => {
    translateLang.value = ''
    showingTranslation.value = false
    textTranslation.value = ''
    tableTranslation.value = null
    htmlTranslateRefresh.value = false
    // The PDF translation rail belongs to the file that was open: leaving it
    // up would show the previous document's paragraphs beside a new page.
    resetPdfTranslation()
    pdfPreviewRef.value?.clearHighlight?.()
})

// Turning the feature off must fold a rail that is already open (and stop the
// per-block requests that would now be rejected with 409 anyway).
watch(pdfTransEnabled, (enabled) => {
    if (!enabled) resetPdfTranslation()
})

// HTML preview loads the document through /api/fs/raw/ rather than inlining it
// via srcdoc, so the browser resolves the document's own relative references
// (stylesheets, scripts, images, fonts) against its real URL instead of the
// app's root. The URL rules (including the srcdoc fallback for absolute paths)
// and the sandbox trade live in buildHtmlPreviewSrc — the single source of
// truth shared with the quick code-link preview pane. See fileViewerSandbox.test.ts.
const htmlPreviewSrc = computed(() => {
    const path = props.file?.path || ''
    if (translateLang.value && showingTranslation.value) {
        return buildTranslatedHtmlPreviewSrc(
            path, translateLang.value, htmlTranslateTs.value, htmlTranslateRefresh.value,
        )
    }
    return buildHtmlPreviewSrc(path, htmlPreviewTimestamp.value)
})

/** Give the previewed document the app's scrollbar bar and search-match
 *  highlight styles (see installPreviewScrollbar / installPreviewSearchStyles).
 *  Runs on every load — including the srcdoc fallback and reloads — and both
 *  helpers are idempotent. Also (re)attaches the selection→quote bridge: a
 *  reload is a NEW document, so the previous bridge's listeners are gone.
 *
 *  The bar's colours are resolved from the host theme, so the theme watcher is
 *  (re)registered here too: a theme switch while the preview is open must
 *  repaint it, and a reload must not stack listeners. */
function onHtmlPreviewLoad() {
    htmlTranslateRefresh.value = false
    // A real reload replaces the document under the inspector, so the selected
    // element no longer exists. The first load has no inspector yet (no-op).
    htmlInspect.onDocumentLoad()
    installPreviewScrollbar(htmlPreviewRef.value)
    installPreviewSearchStyles(htmlPreviewRef.value)
    disposeHtmlThemeWatcher?.()
    disposeHtmlThemeWatcher = watchPreviewTheme(() => htmlPreviewRef.value)
    // The sandbox has no `allow-popups`, so a previewed page's `target="_blank"`
    // links are dead taps; hand them to the system browser instead.
    disposeHtmlLinkHandler?.()
    disposeHtmlLinkHandler = installPreviewLinkHandler(htmlPreviewRef.value)
    // A previewed page that focuses itself on blur/timer would otherwise pull
    // the caret out of the chat box (see installPreviewFocusGuard).
    disposeHtmlFocusGuard?.()
    disposeHtmlFocusGuard = installPreviewFocusGuard(htmlPreviewRef.value)
    void attachHtmlQuoteBridge()
    attachHtmlSearchShortcut()
}

/**
 * Make Ctrl+F work while focus is inside the previewed document.
 *
 * Keydowns in the frame never reach the host, so App.vue's global handler is
 * blind to them: the user clicks into the preview, presses Ctrl+F, and gets the
 * browser's own find bar instead of ours. The listener lives in the frame and
 * asks the app to open the inline find bar (which searches that same document).
 */
function attachHtmlSearchShortcut() {
    disposeHtmlSearchShortcut?.()
    disposeHtmlSearchShortcut = null
    const win = htmlPreviewRef.value?.contentWindow
    if (!win) return
    disposeHtmlSearchShortcut = installIframeSearchShortcut(win, () => emit('openSearch'))
}

/**
 * Bridge text selections inside the previewed HTML document to the shared quote
 * bar.
 *
 * The iframe is a separate document: its `selectionchange` never reaches the
 * host, and its pointer events do not bubble here, so the global
 * useQuoteQuestion handler is blind to it. The same factory the OpenAPI preview
 * uses re-creates the pipeline inside that document (see
 * attachIframeSelectionQuoteBridge).
 */
async function attachHtmlQuoteBridge() {
    if (!props.chatQuote) return
    const win = await resolveIframeWindow(() => htmlPreviewRef.value)
    if (!win) return
    // ALWAYS dispose and re-attach — never dedupe on the window.
    //
    // An earlier version returned early when `htmlQuoteBridgeWin === win`, on
    // the assumption that "a real reload is a different contentWindow". That
    // assumption is wrong: after an iframe navigates, Chromium hands back the
    // SAME WindowProxy and only `contentDocument` is replaced (measured: same
    // window, different document). So the guard did the opposite of what it
    // claimed — the old listeners were left attached to a destroyed document,
    // the fresh document was skipped because the window compared equal, and
    // selecting text in the preview stopped producing a quote bar at all, with
    // no error. A reload here is the MAIN path: an fsnotify refresh or an AI
    // edit bumps `htmlPreviewTimestamp` and re-navigates the iframe.
    //
    // Re-attaching is cheap and safe: `disposeHtmlQuoteBridge` only removes
    // listeners and deliberately leaves the quote bar alone, so a user halfway
    // through typing a comment on the same file keeps their text. The search
    // shortcut right above already re-attaches unconditionally for the same
    // reason.
    disposeHtmlQuoteBridge()
    htmlQuoteBridgePath = props.file?.path || ''
    disposeHtmlQuoteBridgeFn = attachIframeSelectionQuoteBridge({
        win,
        filePath: () => props.file?.path || '',
        // Shared with the other two iframe hosts (inline quick preview, OpenAPI
        // docs): it maps the frame's anchor into host coordinates, shows the bar
        // immediately (the bridge already debounced), and suppresses the in-page
        // bar on Android where the system selection menu is the affordance.
        // Hand-written copies drifted — one of them silently dropped `anchor`,
        // which is exactly the "menu pops up at the top" defect.
        show: makeIframeQuoteShowHandler(quoteQuestion.showBar, 'html'),
        hide: () => quoteQuestion.hideBar('html'),
    })
}

/**
 * Tear down the bridge (listeners only).
 *
 * Deliberately does NOT touch the quote bar: a re-attach happens whenever the
 * previewed document reloads — including an fsnotify refresh of the SAME file —
 * and the user may be halfway through typing a comment. Only the paths that
 * leave the document for good (see detachHtmlQuoteBridge) dismiss the bar.
 */
function disposeHtmlQuoteBridge() {
    if (disposeHtmlQuoteBridgeFn) {
        disposeHtmlQuoteBridgeFn()
        disposeHtmlQuoteBridgeFn = null
    }
}

/**
 * Tear down the bridge AND dismiss a quote bar whose text came from it.
 *
 * Once the iframe (or the file) is gone the quoted text cannot be reopened, so
 * leaving the bar up would offer to send something the user can no longer see.
 * The check is by file path rather than unconditional — a bar opened from
 * somewhere else (a chat selection) must survive a file switch.
 */
function detachHtmlQuoteBridge() {
    disposeHtmlQuoteBridge()
    const staged = quoteQuestion.quoteData.value
    if (htmlQuoteBridgePath && staged?.filePath === htmlQuoteBridgePath) {
        quoteQuestion.hideBar('html')
    }
    htmlQuoteBridgePath = ''
}

// Edit mode (source text editing via CodeEditor).
// Shared at module level so the global back gesture (App.vue) can exit edit
// mode first instead of navigating back / closing the file while editing.
//
// An unsaved Untitled buffer IS an edit session: it opens in edit mode and stays
// there, which is what makes the back state machine run the save/discard
// confirmation before anything leaves it. It has no read-only form to fall back
// to, though, so every exit ends the visit — VSCode closes the untitled tab. The
// back-gesture path does that in handleExitEditRequest below; the header/nav
// paths navigate away through guardExitEdit.
const fileEditor = useFileEditor()
const editing = fileEditor.editing
const isUntitled = computed(() => !!props.file?.untitled)

/**
 * Element inspect mode for the rendered HTML preview.
 *
 * The iframe is inline in this component, so the mode lives here too. The bar
 * is the shared host-level quote bar: an inspected element produces the same
 * 讨论/引用 card as a text selection, only with an identity line and a
 * "select parent" action.
 */
const htmlInspectActive = ref(false)
const htmlInspect = useHtmlInspect({
    active: htmlInspectActive,
    iframe: () => htmlPreviewRef.value,
    filePath: () => props.file?.path || '',
    bar: () => quoteQuestion,
    onHint: () => toast.show(t('file.header.inspectHint'), { type: 'info', icon: 'eye' }),
})
// Leaving the rendered view (source mode, editing) removes the frame the
// inspector is attached to; the mode must not come back with the next document.
watch([editing, () => props.markdownViewMode], () => { htmlInspectActive.value = false })

/**
 * Inspect mode replaces text-selection quoting for the duration.
 *
 * The selection bridge dismisses the shared bar whenever a press ends with an
 * empty selection — which in inspect mode is EVERY click — so it would close
 * the element bar moments after it appeared. Detached on enter, re-attached on
 * exit so ordinary selection quoting returns.
 */
watch(htmlInspectActive, (on) => {
    if (on) {
        disposeHtmlQuoteBridge()
        return
    }
    if (props.chatQuote && htmlPreviewRef.value) void attachHtmlQuoteBridge()
})
const { saving, saveFile } = useCodeEditorSave()
const cmEditorRef = ref(null)
const excalidrawViewerRef = ref(null)
const drawioViewerRef = ref(null)
const mdPreviewRef = ref(null)
/**
 * Which editor the current markdown edit session uses. Source is the default
 * and the only mode for untitled buffers; the visual mode is opted into from
 * the header's "Visual edit" button.
 */
const markdownEditMode = ref('source')
const mdEditorRef = ref(null)

// Keep the shared edit-mode flag in step with the editor actually on screen.
// The TOC dock reads it: its source-editor outline is the saved file (stale
// while typing), while the visual editor owns a live outline and may keep the
// dock visible.
watch([editing, markdownEditMode], ([isEditing, mode]) => {
    fileEditor.setEditingMode(isEditing ? (isMarkdown.value && mode === 'wysiwyg' ? 'wysiwyg' : 'source') : '')
}, { immediate: true })

/** The editor that currently owns the markdown text, if any. */
function activeTextEditor() {
    if (isMarkdown.value && markdownEditMode.value === 'wysiwyg') return mdEditorRef.value
    return cmEditorRef.value
}
/**
 * Resolves when an in-flight first save of an Untitled buffer finishes (true on
 * success). The editor's exit flow emits 'saveAndExit' without awaiting the
 * save, so the close has to wait here — otherwise the viewer, and the filename
 * prompt it is showing, would be torn down mid-save.
 */
let untitledSavePromise = null

// The global back handler calls exitEdit() → run the active editor's exit flow,
// which confirms save/discard/cancel when there are unsaved changes. For
// Excalidraw files the iframe editor registers its own flow; otherwise it's
// CodeMirrorViewer.
//
// The state machine's 'edit' step navigates nowhere on its own, so an Untitled
// buffer — which has no read-only form to fall back to — has to close itself
// once the flow settles (VSCode closes the untitled tab). It cannot use
// 'overlayClose' for that: the close would route back into the state machine,
// which is still busy with this very step and would swallow it. Hence the
// dedicated 'closeUntitled' event. The other exit paths (header X / nav) already
// navigate through guardExitEdit's action, so they need nothing extra.
function handleExitEditRequest() {
    if (props.file?.isDrawio) {
        drawioViewerRef.value?.requestExit?.()
        return
    }
    if (props.file?.isExcalidraw) {
        excalidrawViewerRef.value?.requestExit?.()
        return
    }
    if (!isUntitled.value) {
        const active = activeTextEditor()
        if (active) {
            active.handleExit?.()
            return
        }
        // Editor chunk still loading — nothing can be dirty yet.
        return
    }
    Promise.resolve(cmEditorRef.value?.handleExit?.()).then(async (exited) => {
        if (exited !== true) return // user cancelled — stay in the buffer
        // A "save" choice returns before its write (and filename prompt) settle.
        // Awaiting that promise covers the failure cases too: a cancelled prompt
        // or a failed write resolves false and leaves the buffer open.
        if (untitledSavePromise) {
            const pending = untitledSavePromise
            untitledSavePromise = null
            if (!(await pending)) return
        }
        emit('closeUntitled')
    })
}

let unregisterExitEdit = null
let unregisterDirtyGetter = null
let unregisterLeaveGuard = null
onMounted(() => {
    unregisterExitEdit = fileEditor.registerExitEditHandler(handleExitEditRequest)
    unregisterDirtyGetter = fileEditor.registerDirtyGetter(() => activeTextEditor()?.isDirty?.() ?? false)
    // A project switch unmounts this viewer and would silently drop unsaved
    // edits. Reuse the canonical guard (save/discard/cancel) without the back
    // gesture's untitled close side effect, so the switch aborts only when the
    // user cancels or a save fails.
    unregisterLeaveGuard = fileEditor.registerLeaveGuard(() => guardExitEdit(() => {}))
})
onBeforeUnmount(() => {
    if (unregisterExitEdit) {
        unregisterExitEdit()
        unregisterExitEdit = null
    }
    if (unregisterDirtyGetter) {
        unregisterDirtyGetter()
        unregisterDirtyGetter = null
    }
    if (unregisterLeaveGuard) {
        unregisterLeaveGuard()
        unregisterLeaveGuard = null
    }
})

// Save and stay in edit mode. Clicking save / Ctrl+S only persists the file,
// it does not leave the edit view so the user can keep making edits.
//
// The first save of an Untitled buffer names the file and clears its `untitled`
// flag, which is what kept the editor editable. Edit mode must therefore be
// entered explicitly, or the buffer would silently turn read-only the moment it
// was saved — the opposite of what the user just asked for.
async function handleSave(content) {
    const wasUntitled = isUntitled.value
    const ok = await saveFile(props.file?.path || '', content)
    if (ok && wasUntitled) {
        editing.value = true
    }
}

// Save and then exit edit mode. Used by the exit flows (back / toggle view)
// which confirm save-or-discard; only these paths leave the edit view.
//
// An Untitled buffer's first save is asynchronous (it prompts for a filename),
// so the promise is exposed for handleExitEditRequest to await before closing.
// The close itself is not emitted here: every caller of this handler navigates
// away through guardExitEdit's action, and closing here as well would do it
// twice. Only the back gesture's 'edit' step — which navigates nowhere — closes
// on its own, in handleExitEditRequest.
async function handleSaveAndExit(content) {
    const save = saveFile(props.file?.path || '', content)
    if (isUntitled.value) untitledSavePromise = save
    const ok = await save
    if (ok) {
        editing.value = false
    }
}

// Discard-and-exit, or a plain exit with nothing to save. Pure state change —
// see handleSaveAndExit for why the close is not emitted here.
function handleExitEdit() {
    editing.value = false
}

function handleToggleSearch() {
    // Route the toggle upward: App's openFileSearch() sets the header-button
    // highlight (viewSearchActive) and then focuses the active search UI
    // (CodeMirror panel or the markdown preview inline bar) via focusSearchInput.
    emit('toggleSearch')
}

function focusSearchInput() {
    // Focus (not toggle) the active search UI. CodeMirror views open the
    // editor's own search panel; the rendered markdown preview focuses its
    // inline search bar (opened via the searchOpen prop); the rendered HTML
    // preview focuses its own inline bar, which searches the preview iframe's
    // document.
    if (isCodeMirrorView.value) {
        cmEditorRef.value?.openSearch?.()
    } else if (!editing.value && props.markdownViewMode === 'rendered' && isMarkdown.value) {
        mdPreviewRef.value?.focusSearchInput?.()
    } else if (!editing.value && props.markdownViewMode === 'rendered' && isHtml.value) {
        htmlSearchBarRef.value?.focus?.()
    } else if (isTableRenderedView.value) {
        tablePreviewRef.value?.focusSearch?.()
    } else if (props.file?.isPdf) {
        // PDF keeps its find bar inside the preview: matches are counted from
        // the document text index and highlighted in the page text layers.
        pdfPreviewRef.value?.focusSearch?.()
    }
}

/**
 * Dismiss the active search UI. The mirror of focusSearchInput, and the only
 * way to close the CodeMirror panel from outside: focusing it is idempotent
 * (a repeat Ctrl+F must not close the bar), so the toolbar toggle cannot use
 * it as a close.
 */
function closeSearchInput() {
    if (isCodeMirrorView.value) {
        cmEditorRef.value?.closeSearch?.()
    } else if (isTableRenderedView.value) {
        tablePreviewRef.value?.closeSearch?.()
    } else if (props.file?.isPdf) {
        pdfPreviewRef.value?.closeSearch?.()
    }
}

/**
 * Ctrl/Cmd+G — go to line (issue #547).
 *
 * Only CodeMirror surfaces have line numbers, so rendered previews (markdown,
 * HTML, OpenAPI, media) return false and let the shortcut fall through to the
 * browser instead of opening a prompt that cannot be honoured.
 */
function openGoToLine() {
    if (!isCodeMirrorView.value) return false
    // Strictly `=== true`: a missing/older child implementation must not claim
    // the key, or App would preventDefault a shortcut nobody handled.
    return cmEditorRef.value?.openGoToLine?.() === true
}

function handleToggleEdit() {
    if (editing.value) {
        // Exiting edit mode via the header Edit button: confirm unsaved changes
        // (save/discard/cancel) exactly like the back gesture and navigation.
        return guardExitEdit(() => {})
    }
    const saved = scrollRestore.captureScroll(scrollRestore.currentScrollEl())
    markdownEditMode.value = 'source'
    editing.value = true
    scrollRestore.restoreAfterContainerSwitch(saved)
}

/**
 * Enter the visual (WYSIWYG) markdown editor. Refused up front for files whose
 * structure the visual document model cannot represent (frontmatter) — the
 * source editor stays available for those.
 */
function handleWysiwygEdit() {
    if (editing.value) return
    const reason = wysiwygBlockReason(props.file?.content)
    if (reason) {
        toast.show(t('file.header.wysiwygBlockedFrontmatter'), { type: 'error' })
        return
    }
    const saved = scrollRestore.captureScroll(scrollRestore.currentScrollEl())
    markdownEditMode.value = 'wysiwyg'
    editing.value = true
    scrollRestore.restoreAfterContainerSwitch(saved)
}

// Confirm-and-exit edit mode before an action that would leave the current
// file's edit view. If there are unsaved changes, the active editor's exit
// flow (CodeMirrorViewer.handleExit or ExcalidrawViewer.requestExit) prompts
// save/discard/cancel; the action only runs once edit mode has really ended
// (save completed or changes discarded). Returns true if the action may
// proceed, false if the user cancelled or a save failed.
async function guardExitEdit(action) {
    // draw.io behaves like Excalidraw: the editor IS the view, so there is no
    // edit-mode bookkeeping — just confirm the diagram is saved.
    if (props.file?.isDrawio) {
        const exited = await drawioViewerRef.value?.requestExit?.()
        if (exited !== true) return false
        action()
        return true
    }
    // Excalidraw opens directly in the editor and never leaves "edit mode",
    // so the CodeMirror editing/exit bookkeeping doesn't apply — just confirm
    // the scene is saved (requestExit resolves once the write completes).
    if (props.file?.isExcalidraw) {
        const exited = await excalidrawViewerRef.value?.requestExit?.()
        if (exited !== true) return false
        action()
        return true
    }
    // Untitled buffers are always in an editor session, whether or not they are
    // dirty — an empty new file still needs its save/discard decision before the
    // visit is closed.
    if (editing.value || isUntitled.value) {
        const active = activeTextEditor()
        const exited = active?.handleExit ? await active.handleExit() : true
        if (exited !== true) return false
        // The "save and exit" path clears editing asynchronously; wait for it so
        // dependent UI (e.g. MarkdownPreview gated on !editing) is consistent.
        await waitEditingCleared()
        if (editing.value) return false // save still in flight / failed — abort
    }
    action()
    return true
}

// Preview / toggle-view request. When a markdown file is being edited, the
// rendered preview is gated on `!editing`, so opening it must first exit edit
// mode (with dirty confirmation). If the user cancels, stay put.
function handleToggleViewRequest() {
    return guardExitEdit(() => emit('toggleView'))
}

// File navigation / closing all leave the current edit view, so they go through
// the same dirty-save confirmation as the back gesture and toggle-view.
// Snapshot where the user is in the current file.
//
// Rendered markdown owns the authoritative capture: it holds the live
// .markdown-body element and refreshes the module-level cache itself. Delegate
// to it so the two paths cannot drift — it also emits 'captureScroll' up the
// chain, so the caller must not emit again.
function captureScroll() {
    if (!editing.value && isMarkdown.value && props.markdownViewMode === 'rendered') {
        const entry = mdPreviewRef.value?.captureCurrentScrollState?.()
        if (entry) return entry
    }
    const el = scrollRestore.currentScrollEl()
    // captureScroll only comes back empty when there is no live pane at all,
    // so there is no pixel-only fallback to emit here.
    const saved = scrollRestore.captureScroll(el)
    if (saved) {
        emit('captureScroll', saved)
        return saved
    }
    return null
}

function handleNavBack() {
    captureScroll()
    return guardExitEdit(() => emit('navigateBack'))
}
function handleNavForward() {
    return guardExitEdit(() => emit('navigateForward'))
}
function handleOverlayCloseRequest() {
    return guardExitEdit(() => emit('overlayClose'))
}
function handleDeleteRequest(path) {
    return guardExitEdit(() => emit('delete', path))
}

// Resolve once edit mode has been left, or after a timeout so callers never
// hang. Callers still re-check `editing` afterwards.
function waitEditingCleared(timeoutMs = 5000) {
    return new Promise((resolve) => {
        if (!editing.value) return resolve()
        const start = Date.now()
        const timer = setInterval(() => {
            if (!editing.value || Date.now() - start > timeoutMs) {
                clearInterval(timer)
                resolve()
            }
        }, 50)
    })
}

// Expose PDF outline and scrollToPage for TOC integration
const pdfOutline = computed(() => pdfPreviewRef.value?.outline || [])
const pdfScrollToPage = (pageNum) => pdfPreviewRef.value?.scrollToPage(pageNum)

// Fit-width: reset zoom to fit container width
function handleFitWidth() {
    pdfPreviewRef.value?.fitWidth()
    officePreviewRef.value?.fitWidth()
}

// Word wrap & line numbers preferences from settings config
const { localConfig, setLocalConfig } = useSettingsConfig()
const wordWrap = computed(() => !!localConfig.wordWrap)
const showLineNumbers = computed(() => localConfig.lineNumbers !== false)
const stickyScroll = computed(() => localConfig.stickyScroll !== false)
// Wide-screen inline TOC dock side (left/right). Toggled by a button in the
// dock header; kept in sync with the dock via the shared preference module.
const { tocDockSide } = useTocDockPreference()

function toggleWordWrap() {
    setLocalConfig('wordWrap', !wordWrap.value)
}

function toggleLineNumbers() {
    setLocalConfig('lineNumbers', !showLineNumbers.value)
}

function toggleStickyScroll() {
    setLocalConfig('stickyScroll', !stickyScroll.value)
}

// Scroll-position save/restore (cross-file reopen + rendered↔raw pane swaps)
// is delegated to the useFileScrollRestore composable; the viewer only declares
// what content it renders. Positions persist in the module-level fileScrollCache
// so they survive unmount/remount (overlay close → file manager → recent reopen).
const scrollRestore = useFileScrollRestore({
    contentRoot: () => contentRef.value,
    file: () => props.file,
    markdownViewMode: () => props.markdownViewMode,
    editing: () => editing.value,
    loading: () => loading.value,
    isMarkdown: () => isMarkdown.value,
    isHtml: () => isHtml.value,
    isOpenapi: () => isOpenapi.value,
    isTable: () => isTableFile.value,
})

onMounted(() => {
    scrollRestore.start()
    measurePdfSplitWidth()
    if (typeof ResizeObserver !== 'undefined' && contentRef.value) {
        pdfSplitResizeObserver = new ResizeObserver(measurePdfSplitWidth)
        pdfSplitResizeObserver.observe(contentRef.value)
    }
    window.addEventListener(UI_SCALE_EVENT, onPdfSplitScaleChange)
})

onBeforeUnmount(() => {
    pdfSplitResizeObserver?.disconnect()
    pdfSplitResizeObserver = null
    window.removeEventListener(UI_SCALE_EVENT, onPdfSplitScaleChange)
    resetPdfTranslation()
    scrollRestore.dispose()
    // The bridge lives in the previewed document; leaving it attached would
    // keep listeners alive on a document nothing can see.
    detachHtmlQuoteBridge()
    disposeHtmlSearchShortcut?.()
    disposeHtmlSearchShortcut = null
    disposeHtmlThemeWatcher?.()
    disposeHtmlThemeWatcher = null
    disposeHtmlLinkHandler?.()
    disposeHtmlLinkHandler = null
    disposeHtmlFocusGuard?.()
    disposeHtmlFocusGuard = null
})

// Save/restore scroll position when switching files. The watcher keeps the
// viewer-level responsibilities (edit-mode reset, loading flags); the scroll
// bookkeeping itself is delegated to the composable, preserving the original
// ordering: save the outgoing file → reset edit mode → schedule a restore.
watch(() => props.file, (f, oldF) => {
    scrollRestore.onFileWillChange()
    // The previewed document belongs to the outgoing file; its bridge must not
    // outlive it (switching to a non-HTML file unmounts the iframe without a
    // load event to re-attach through).
    detachHtmlQuoteBridge()
    disposeHtmlSearchShortcut?.()
    disposeHtmlSearchShortcut = null

    // An unsaved Untitled buffer opens directly in edit mode — there is no
    // read-only form of a file that does not exist yet. Set here rather than by
    // the opener because this watcher also runs on mount (immediate), after the
    // opener has returned, so it is the only place that reliably covers it.
    editing.value = !!f?.untitled
    // A pending first-save belongs to the buffer being left; carrying it into the
    // next file would let a stale success trigger that file's untitled close.
    untitledSavePromise = null

    if (!f) {
        loading.value = true
        scrollRestore.onFileChanged(null, false)
        return
    }
    if (f.isImage || f.isPdf || f.isAudio || f.isVideo || f.isOffice || f.isExcalidraw || f.isDrawio || f.isArchive || f.isBinary || f.tooLarge || f.error) {
        loading.value = false
    } else {
        loading.value = f.content == null
    }
    scrollRestore.onFileChanged(f, f?.path !== oldF?.path)
}, { immediate: true })

// Watched on PATH as well as content: `selectFile` reassigns the object on every
// refresh, so the content watcher below fires for refreshes that changed
// nothing. Subscribing to the path here means the reload decision can be made
// where the bytes actually change, while a file switch still arrives even when
// both files happen to have identical content.
// Existing content on mount is what the preview is already showing: the frame's
// initial `src` was built from it, so the first watcher pass (immediate) must
// not count as a reload.
lastHtmlPath.value = props.file?.path || ''
lastHtmlContent.value = props.file?.content ?? null

watch(() => [props.file?.path, props.file?.content], ([path, content]) => {
    if (!props.file) return
    if (props.file.isImage || props.file.isPdf || props.file.isAudio || props.file.isVideo || props.file.isOffice || props.file.isExcalidraw || props.file.isDrawio || props.file.isArchive || props.file.isBinary || props.file.tooLarge || props.file.error) return
    loading.value = content == null
    // Content loaded, try restore or attach listener
    if (content != null) {
        scrollRestore.onContentReady()
    }
    // The HTML preview iframe loads the document by URL, so a content change
    // (fsnotify-driven refresh, or an AI edit) does NOT re-render it the way the
    // old srcdoc binding did. Bump the cache-buster to force a re-fetch.
    //
    // BUT only when the bytes really changed. `Object.assign` in selectFile
    // fires this watcher on every refresh even when the content is identical,
    // and every bump is a FULL document reload of the previewed page: re-parse,
    // re-run its scripts, re-lay-out, re-measure. An AI turn or a chat-driven
    // refresh of any OTHER file used to reload the preview for nothing, which
    // is the "opening an HTML file makes the whole app stutter" report. The
    // deliberate "re-run even a no-op refresh" case is the refresh BUTTON, and
    // that is served by the refreshTick watcher below — not by this one.
    //
    // The first content to arrive after a path change always reloads (the
    // document on screen is the previous file's).
    if (isHtml.value && (content !== lastHtmlContent.value || path !== lastHtmlPath.value)) {
        lastHtmlPath.value = path || ''
        lastHtmlContent.value = content
        htmlPreviewReloads++
        htmlPreviewTimestamp.value = Date.now()
    }
})

/**
 * Re-run the previewed document on every refresh, even a no-op one.
 *
 * The content watcher above only fires when the BYTES changed, but a previewed
 * page can change appearance without its own source changing — an external
 * stylesheet, script or image it references. Clicking refresh in that case
 * produced no visible effect at all (same content ⇒ same `?t=` ⇒ no navigation),
 * which reads as a dead button. `refreshTick` is bumped by every completed
 * refresh, so this is the signal that the user asked, not that the file moved.
 *
 * The timestamp is monotonic rather than `Date.now()` so two refreshes in the
 * same millisecond still change the URL.
 */
watch(refreshTick, () => {
    // A refresh that rewrote the content already reloaded this preview via the
    // content watcher above; reloading again would parse and run the document
    // twice. Another file's refresh is none of our business.
    const announcement = readTickAnnouncement()
    if (announcement.contentChanged) return
    if (announcement.path !== (props.file?.path || '')) return
    if (isHtml.value) htmlPreviewTimestamp.value += 1
})

// Sync scroll position when toggling rendered <-> raw view for a markdown file.
// Runs as a pre-flush watcher: the pane being left is still mounted, so we
// capture its anchor before the new pane swaps in.
watch(() => props.markdownViewMode, (newMode, oldMode) => {
    if (newMode === oldMode) return
    // Toggling to source unmounts the HTML preview iframe without a load event,
    // so the bridge into its document has to be dropped here.
    if (isHtml.value) {
        detachHtmlQuoteBridge()
        disposeHtmlSearchShortcut?.()
        disposeHtmlSearchShortcut = null
    }
    if (!isMarkdown.value || !props.file?.content) return
    const oldEl = scrollRestore.scrollElFor(oldMode, editing.value)
    const saved = scrollRestore.captureScroll(oldEl)
    if (saved) scrollRestore.restoreAfterContainerSwitch(saved)
})

function handleOpenAsText() {
    if (!props.file?.path) return
    store.selectFile(props.file.path, false, false, false, true)
}

// ── Text encoding ──────────────────────────────────────────────────────────
// The pick is remembered per file (utils/fileEncoding) and the store re-reads
// the file with it; the server reports back the charset it actually used.
// `encodingRevision` is read so the label refreshes when the pick changes
// (the preference map itself is a plain module-level object).
const fileEncoding = computed(() => {
  void encodingRevision.value
  return getPreferredEncoding(props.file?.path)
})

function handleSetEncoding(encoding) {
    const path = props.file?.path
    if (!path) return
    // Switching encoding re-reads the file, which replaces the editor buffer;
    // doing that while editing would silently discard unsaved edits. The
    // selector is disabled while editing (see FileHeader), this is the guard.
    if (editing.value) return
    setPreferredEncoding(path, encoding)
    // Keep forceText for a file opened via "Open as text": without it the
    // re-request returns isBinary and the placeholder comes back.
    void store.selectFile(path, false, false, false, props.file?.forcedText === true)
}

// The encoding can be changed from the quick-preview card on the other side of
// the screen; when the remembered pick no longer matches what this file was
// actually read with, re-read it so the label and the text stay in sync.
watch(
    () => [fileEncoding.value, props.file?.path, props.file?.requestedEncoding],
    () => {
        const path = props.file?.path
        if (!path || editing.value) return
        // A switch made right here already started a re-read; don't stack a
        // second request for the same pick.
        if (store.state.fileLoading) return
        const wanted = fileEncoding.value
        const used = props.file?.requestedEncoding || 'auto'
        if (wanted === used) return
        void store.selectFile(path, false, false, false, props.file?.forcedText === true)
    }
)

function handleDownload(path) {
    downloadFileByPath(path, props.file?.name)
}

async function handleExportHtml() {
    if (!props.file?.path) return
    const file = props.file
    // Export must re-render from source markdown (shared preview pipeline),
    // so it no longer depends on the live .markdown-body DOM being rendered.
    if (file.content == null) return

    toast.show(t('file.header.exportingHtml'), { icon: 'file', type: 'info', duration: 0 })
    try {
        const result = await exportMarkdownToHtml({
            content: file.content,
            path: file.path,
            projectRoot: store.state.projectRoot,
            homeDir: store.state.homeDir,
            fileName: file.name,
            locale: locale.value,
        })
        const htmlName = file.name.replace(/\.md$/i, '.html')
        downloadBlob(result.html, htmlName, 'text/html')
        const msgs = [t('file.header.exportHtmlSuccess')]
        if (result.issues.length > 0) {
            const MAX_DETAILS = 3
            const detailText = result.issues.slice(0, MAX_DETAILS).map(i => `${i.path}: ${t(imageIssueReasonKey(i.reason))}`).join('; ')
            const suffix = result.issues.length > MAX_DETAILS ? ` ...${t('file.header.exportHtmlMore', { n: result.issues.length - MAX_DETAILS })}` : ''
            msgs.push(`${t('file.header.exportHtmlSkippedImages', { n: result.issues.length })} ${detailText}${suffix}`)
        }
        toast.show(msgs.join('. '), { icon: 'success', type: 'success', duration: 4000 })
    } catch {
        toast.show(t('file.header.exportHtmlFailed'), { icon: 'error', type: 'error', duration: 3000 })
    }
}

// --- draw.io export -------------------------------------------------------
// drawio disables its own "Export as" menu in embed mode, so the entry point
// lives here and the artifact is produced over the embed protocol instead.
const drawioExportOpen = ref(false)
const drawioExportBusy = ref(false)

/** Directory the diagram lives in — where "save to project" puts the artifact. */
const drawioExportDir = computed(() => {
    const path = props.file?.path || ''
    const idx = path.lastIndexOf('/')
    return idx > 0 ? path.slice(0, idx) : ''
})

/** drawio's own "Save & Exit": it has already saved, so close without asking again. */
function handleDrawioRequestClose() {
    emit('overlayClose')
}

function handleExportDrawio() {
    if (!props.file?.isDrawio) return
    drawioExportOpen.value = true
}

async function handleDrawioExport({ format, destination }) {
    const viewer = drawioViewerRef.value
    const spec = DRAWIO_EXPORT_FORMATS.find(f => f.id === format)
    if (!viewer?.requestExport || !spec) return

    drawioExportBusy.value = true
    toast.show(t('file.drawioExport.working'), { icon: 'file', type: 'info', duration: 0 })
    try {
        const { data } = await viewer.requestExport(format)
        const name = exportedFileName(props.file?.name || '', spec.ext)
        if (destination === 'project') {
            const saved = await saveExportToProject(data, name, drawioExportDir.value)
            toast.show(t('file.drawioExport.saved', { path: saved }), { icon: 'success', type: 'success', duration: 4000 })
            // The artifact lands in the diagram's directory; refresh silently so
            // it appears in the file list without a loading flash.
            void store.loadFiles(store.state.currentDir, true)
        } else {
            downloadExport(data, name)
            toast.show(t('file.drawioExport.downloaded'), { icon: 'success', type: 'success', duration: 3000 })
        }
        drawioExportOpen.value = false
    } catch (err) {
        toast.show((err && err.message) || t('file.drawioExport.failed'), { icon: 'error', type: 'error', duration: 4000 })
    } finally {
        drawioExportBusy.value = false
    }
}

function handleShareExternal() {
    const native = getNative()
    if (!native || !native.shareFile) return
    const path = props.file?.path
    if (!path) return
    const ft = fileType.value
    let mimeType = '*/*'
    if (ft?.isImage) mimeType = 'image/*'
    else if (ft?.isVideo) mimeType = 'video/*'
    else if (ft?.isAudio) mimeType = 'audio/*'
    else if (ft?.isPdf) mimeType = 'application/pdf'
    else {
        const ext = path.split('.').pop()?.toLowerCase()
        if (ext === 'zip' || ext === 'tar' || ext === 'gz') mimeType = 'application/zip'
    }
    native.shareFile(path, mimeType)?.catch(() => {})
}

// Expose for parent (App.vue) to access PDF TOC
defineExpose({
    pdfOutline,
    pdfScrollToPage,
    focusSearchInput,
    closeSearchInput,
    openGoToLine,
    captureScroll,
    /** Test-only: how many times the HTML preview document was navigated. */
    _htmlPreviewReloads: () => htmlPreviewReloads,
    /** Test-only: current cache-buster of the HTML preview URL. */
    _htmlPreviewTimestamp: () => htmlPreviewTimestamp.value,
})
</script>

<style scoped>
/* ── Translation bar / translated text ── */
.file-translate-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2, 4px) var(--space-4, 8px);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
  flex-wrap: wrap;
}
.file-translate-chip {
  padding: calc(3 * var(--dp)) calc(8 * var(--dp));
  border: none;
  border-radius: var(--radius-sm, 4px);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs, 11px);
  cursor: pointer;
  white-space: nowrap;
}
.file-translate-chip.is-active {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}
.file-translate-chip:disabled {
  opacity: 0.5;
  cursor: default;
}
.file-translate-lang {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
}
.file-translate-spacer {
  flex: 1;
}
.file-translate-text {
  flex: 1;
  min-height: 0;
  margin: 0;
  padding: var(--space-4, 8px);
  overflow: auto;
  font-family: inherit;
  font-size: var(--font-size-sm, 12px);
  line-height: 1.65;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-primary);
}

.file-viewer {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-height: 0;
    overflow: hidden;
    position: relative;
}

/* Content row: file content + optional inline TOC dock (wide-screen) */
.file-viewer-body {
    display: flex;
    flex: 1;
    flex-direction: row;
    min-height: 0;
    min-width: 0;
    overflow: hidden;
}

.file-viewer-content {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-height: 0;
    min-width: 0;
}

/* PDF 译文栏：原页在左、译文在右。
   The page keeps at least half the width — formulas and figures live there
   and must stay readable while the translation is open. */
.pdf-trans-split {
    display: flex;
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: hidden;
}
/* 复用的分隔条：跟 TOC dock、会议侧栏同一条线（`resize-divider.css`）。 */
.pdf-trans-divider {
    flex: 0 0 auto;
    margin: 0;
}
.pdf-trans-split > :first-child {
    flex: 1;
    min-width: 0;
    /* 上下分栏时也必须有：否则原页按内容高度撑开，会把译文栏挤出可视区。 */
    min-height: 0;
}
.pdf-trans-split > .pdf-trans-panel {
    width: min(42%, 440px);
    flex-shrink: 0;
    min-width: calc(240 * var(--dp));
    /* The inline width (from the divider drag) must win over the default above,
       but the minimums still clamp it — a wide drag can never starve the page. */
    max-width: calc(100% - calc(280 * var(--dp)));
}
/* 容器宽度不够时上下排（由 JS 按容器宽度加 .is-stacked，不看设备/视口）。 */
.pdf-trans-split.is-stacked { flex-direction: column; }
.pdf-trans-split.is-stacked > .pdf-trans-panel {
    width: auto !important;
    height: 45%;
    /* 拖宽用的内联宽度是横向的，上下分栏时必须放掉。 */
    max-width: none;
    min-height: 0;
    border-left: 0;
    border-top: 1px solid var(--border-color);
}

/* TOC dock side: reorder the flex children so the dock renders on the left
   when the user chose that side (default right keeps the current order). */
.file-viewer-body[data-toc-side="left"] .file-viewer-content {
    order: 1;
}
.file-viewer-body[data-toc-side="left"] .toc-dock {
    order: 0;
}

/* The placeholder layout (icon / title / desc / actions) lives in
   UnsupportedFileBody.vue, shared with the quick-preview pane. Only the action
   buttons below are viewer-specific. */
.open-as-text-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: calc(5 * var(--dp)) var(--space-6);
    background: transparent;
    color: var(--text-secondary);
    border: 1px solid var(--border-color);
    border-radius: var(--radius-lg);
    font-size: var(--font-size-sm);
    font-weight: var(--font-weight-medium);
    cursor: pointer;
    transition: all var(--duration-base);
    gap: var(--space-2);
    line-height: 1;
}

.open-as-text-btn svg {
    flex-shrink: 0;
}

@media (hover: hover) {
  .open-as-text-btn:hover {
      border-color: var(--accent-color);
      color: var(--accent-color);
  }
}

.download-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: calc(5 * var(--dp)) var(--space-6);
    background: var(--accent-color);
    color: #fff;
    border: none;
    border-radius: var(--radius-lg);
    text-decoration: none;
    font-size: var(--font-size-sm);
    font-weight: var(--font-weight-medium);
    transition: filter var(--duration-base);
    gap: var(--space-2);
    line-height: 1;
}

.download-btn svg {
    flex-shrink: 0;
}

@media (hover: hover) {
  .download-btn:hover {
      filter: brightness(1.15);
  }
}

.loading {
    display: flex;
    align-items: center;
    justify-content: center;
    /* Vertical only: the horizontal inset belongs to the skeleton, so it can
       match the markdown column it stands in for. */
    padding: calc(40 * var(--dp)) 0;
}

/* The placeholder owns its own width: the wrapper centres, but a text skeleton
   squeezed to its content would not line up with the real paragraph. It also
   takes the markdown reading column's measure and inset (`.markdown-body`:
   900dp cap, 10dp padding) — at the wrapper's old 40dp the first line sat 30dp
   right of where the preview text lands. */
.file-viewer-skeleton {
    width: 100%;
    max-width: min(calc(900 * var(--dp)), 100%);
    margin: 0 auto;
    --panel-skeleton-inset: calc(10 * var(--dp));
}


.error-bubble {
    display: inline-flex;
    align-items: center;
    gap: var(--space-3);
    background: rgba(239, 68, 68, 0.1);
    color: var(--color-red);
    padding: var(--space-3) var(--space-6);
    border-radius: calc(20 * var(--dp));
    font-size: var(--font-size-md);
    margin: calc(24 * var(--dp)) auto;
    max-width: 90%;
    line-height: var(--line-height-snug);
    align-self: center;
}

.html-preview-pane {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-height: 0;
    min-width: 0;
}

.html-preview-iframe {
    flex: 1;
    width: 100%;
    height: 100%;
    border: none;
    background: #fff;
}

.truncated-notice {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    padding: var(--space-3) var(--space-6);
    background: rgba(245, 158, 11, 0.1);
    color: var(--color-orange);
    font-size: var(--font-size-sm);
    border-bottom: 1px solid rgba(245, 158, 11, 0.2);
}
</style>

<style>
[data-theme-base="dark"] .error-bubble {
    background: rgba(239, 68, 68, 0.15);
    color: #fca5a5;
}

[data-theme-base="dark"] .truncated-notice {
    background: rgba(245, 158, 11, 0.15);
    color: #fbbf24;
    border-bottom-color: rgba(245, 158, 11, 0.3);
}
</style>
