<template>
  <!-- Row 2: File Meta & Remaining Action Tools.

       This is the ONE tool row shared by every CodeLinkPreview surface — the
       desktop floating card, the file manager's docked pane, and the touch
       BottomSheet. Before extraction the sheet rendered its own
       `.code-preview-sheet-row2` + a bottom pill-button footer while the other
       two rendered this row, so the same preview had two different toolbars.
       Keep the surfaces on this markup: any divergence here is the bug. -->
  <div class="code-preview-meta" @pointerdown="onRowPointerDown">
    <ActionBar
      class="code-preview-meta-bar"
      mode="menu"
      size="bar"
      :always-more="hasMenuExtra"
      v-tip
    >
    <!-- The line/size summary is a fixed item: ActionBar pins it to its natural
         width while measuring, so "does it fit" is answered about the tools. -->
    <div class="code-preview-meta-info">
      <span>{{ metaText || t('file.codePreview.title') }}</span>
    </div>

    <!-- Rendered / Source toggle (Markdown / HTML; always shown for a
         renderable document, even with a line range) -->
    <button
      v-if="showRenderToggle"
      class="code-preview-btn"
      :class="{ active: isRenderedView }"
      :aria-pressed="isRenderedView"
      :title="isRenderedView ? t('file.codePreview.sourceView') : t('file.codePreview.renderedView')"
      :aria-label="isRenderedView ? t('file.codePreview.sourceView') : t('file.codePreview.renderedView')"
      @click="onToggleRenderView"
    >
      <Eye :size="12" />
    </button>
    <!-- Element inspect mode (rendered HTML only): hover to outline, click to
         quote the element. Sits beside the render toggle because it only means
         anything while the rendered page is showing. -->
    <button
      v-if="showInspectToggle"
      class="code-preview-btn"
      :class="{ active: isInspecting }"
      :aria-pressed="isInspecting"
      :title="t('file.header.inspectElement')"
      :aria-label="t('file.header.inspectElement')"
      @click="onToggleInspect"
    >
      <ScanSearch :size="12" />
    </button>
    <!-- Viewer Tools: Find, Wrap, Line Numbers, Refresh (code-slice view only) -->
    <button
      v-if="showTextTools && !isRenderedView"
      ref="firstActionBtnRef"
      class="code-preview-btn"
      :class="{ active: isSearchOpen }"
      :title="t('file.codePreview.findInPreview')"
      :aria-label="t('file.codePreview.findInPreview')"
      @click="$emit('toggle-search')"
    >
      <Search :size="12" />
    </button>
    <button
      v-if="showTextTools && !isRenderedView"
      class="code-preview-btn"
      :class="{ active: isWordWrap }"
      :title="isWordWrap ? t('file.codePreview.unwrap') : t('file.codePreview.wrap')"
      :aria-label="isWordWrap ? t('file.codePreview.unwrap') : t('file.codePreview.wrap')"
      :aria-pressed="isWordWrap"
      @click="onToggleWordWrap"
    >
      <TextWrap :size="12" />
    </button>
    <button
      v-if="showTextTools && !isRenderedView"
      class="code-preview-btn"
      :class="{ active: showLineNumbers }"
      :aria-pressed="showLineNumbers"
      :title="t('file.header.lineNumbers')"
      :aria-label="t('file.header.lineNumbers')"
      @click="onToggleLineNumbers"
    >
      <Hash :size="12" />
    </button>
    <button
      class="code-preview-btn"
      :title="t('file.codePreview.refresh')"
      :aria-label="t('file.codePreview.refresh')"
      @click="$emit('refresh')"
    >
      <RefreshCw :size="12" />
    </button>
    <span class="code-preview-actions-divider" />

    <!-- Actions: Quote, Copy Code (code view). Then the contiguous file
         tools — Copy Path / Open Directory (reveal) / Open File — with no
         dividers between them, in that left-to-right order. -->
    <button
      v-if="showTextTools"
      class="code-preview-btn"
      :title="t('file.codePreview.quoteToChat')"
      :aria-label="t('file.codePreview.quoteToChat')"
      @click="$emit('quote')"
    >
      <MessageSquare :size="12" />
    </button>
    <CopyButton
      v-if="showTextTools && !isRenderedView"
      :copied="copied"
      :size="12"
      title-key="file.codePreview.copy"
      copied-key="file.codePreview.copied"
      class="code-preview-btn"
      @click="$emit('copy')"
    />

    <!-- Copy Path -->
    <CopyButton
      :copied="isPathCopied"
      :size="12"
      title-key="file.codePreview.copyPath"
      copied-key="file.codePreview.pathCopied"
      class="code-preview-btn copy-path-btn"
      @click="$emit('copy-path')"
    ><template #icon><Link :size="12" /></template></CopyButton>
    <!-- Open Directory (reveal in tree) -->
    <button
      class="code-preview-btn"
      :title="t('file.codePreview.revealInTree')"
      :aria-label="t('file.codePreview.revealInTree')"
      @click="$emit('reveal')"
    >
      <Folder :size="12" />
    </button>
    <!-- Open File / View Details.
         A too-large file used to swap this for a wide text button reading
         "View details / Download", which was 4x the width of every other
         control in the row (111px vs 26px) and broke the icon strip. It
         also did nothing different: it called the same openFull() as the
         normal case. So the icon is used in both cases, and only the
         tooltip changes — it carries the "download" affordance for an
         oversize file. -->
    <button
      v-if="!isDirView"
      class="code-preview-btn"
      :title="tooLarge ? t('file.codePreview.viewDetails') : t('file.codePreview.openFull')"
      :aria-label="tooLarge ? t('file.codePreview.viewDetails') : t('file.codePreview.openFull')"
      @click="$emit('open-full')"
    >
      <ExternalLink :size="12" />
    </button>
    <!-- Zoom image (image targets only): opens the shared Lightbox.
         Sits directly beside Open File — both are file-level actions, so
         they stay grouped and separate from the code tools above. -->
    <button
      v-if="isImageTarget"
      class="code-preview-btn"
      :title="t('file.codePreview.openLightbox')"
      :aria-label="t('file.codePreview.openLightbox')"
      @click="$emit('view-lightbox')"
    >
      <Maximize2 :size="12" />
    </button>

    <!-- File-level actions promoted into the row (same set the full-screen
         viewer's header exposes). Anything that does not fit folds into the
         "more" menu, which is why this bar is mode="menu". -->
    <button
      v-if="!isDirView"
      class="code-preview-btn"
      :title="t('common.download')"
      :aria-label="t('common.download')"
      @click="$emit('download')"
    >
      <Download :size="12" />
    </button>
    <button
      class="code-preview-btn"
      :class="{ active: isFavorited }"
      :title="isFavorited
        ? t(isDirView ? 'file.favorite.removeTitle' : 'file.favorite.removeFile')
        : t(isDirView ? 'file.favorite.add' : 'file.favorite.addFile')"
      :aria-label="isFavorited
        ? t(isDirView ? 'file.favorite.removeTitle' : 'file.favorite.removeFile')
        : t(isDirView ? 'file.favorite.add' : 'file.favorite.addFile')"
      :aria-pressed="isFavorited"
      @click="$emit('toggle-favorite')"
    >
      <Star :size="12" :fill="isFavorited ? 'currentColor' : 'none'" />
    </button>
    <button
      v-if="shareAllowed"
      class="code-preview-btn"
      :class="{ active: isShared }"
      :title="t('file.header.shareLink')"
      :aria-label="t('file.header.shareLink')"
      @click="$emit('share-link')"
    >
      <ScreenShare :size="12" />
    </button>
    <button
      v-if="mailEnabled"
      class="code-preview-btn"
      :title="t('file.header.sendByMail')"
      :aria-label="t('file.header.sendByMail')"
      @click="$emit('send-by-mail')"
    >
      <Mail :size="12" />
    </button>
    <button
      class="code-preview-btn"
      :title="t('file.header.details')"
      :aria-label="t('file.header.details')"
      @click="$emit('details')"
    >
      <Info :size="12" />
    </button>

    <!-- Low-frequency actions: reachable from the "more" menu only. -->
    <template #menu-extra>
      <button v-if="showFileHistory" class="ab-menu-item" @click="$emit('file-history')">
        <GitBranch :size="14" />
        {{ t('file.header.fileHistory') }}
      </button>
      <button v-if="showExportHtml" class="ab-menu-item" @click="$emit('export-html')">
        <FileOutput :size="14" />
        {{ t('file.header.exportHtml') }}
      </button>
      <button v-if="showOpenAsText" class="ab-menu-item" @click="$emit('open-as-text')">
        <Code2 :size="14" />
        {{ t('file.header.openAsText') }}
      </button>
      <button v-if="showSetAsBackground" class="ab-menu-item" @click="$emit('set-as-background')">
        <Image :size="14" />
        {{ t('file.header.setAsBackground') }}
      </button>
    </template>
    </ActionBar>
    <!-- Encoding: a TEXT control, so it sits beside the icon bar, not inside it
         (ActionBar's button box would squash it to a 24dp square — see the
         design guide). Same gate as the other text tools. The face shows the
         detected charset while on Auto, so the user can see what is on screen
         without opening the menu. -->
    <FileEncodingSelect
      v-if="showTextTools && !isRenderedView"
      compact
      class="code-preview-meta-encoding"
      :encoding="encoding"
      :detected-encoding="detectedEncoding"
      @pointerdown.stop
      @change="onEncodingChange"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Code2, Download, ExternalLink, Eye, FileOutput, Folder, GitBranch, Hash, Image, Info, Link, Mail, Maximize2, MessageSquare, RefreshCw, ScanSearch, ScreenShare, Search, Star, TextWrap } from 'lucide-vue-next'
import CopyButton from '@/components/common/CopyButton.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import FileEncodingSelect from '@/components/file/FileEncodingSelect.vue'
import { useToast } from '@/composables/useToast'
import { ENCODING_AUTO } from '@/utils/fileEncoding'

const { t } = useI18n()
const toast = useToast()

const props = withDefaults(defineProps<{
  /** Line/size (or entry-count) summary shown on the left. Empty falls back to
   *  the generic "preview" label. */
  metaText?: string
  /** Text-slice tools are meaningful only for a code/markdown body. */
  showTextTools?: boolean
  showRenderToggle?: boolean
  isRenderedView?: boolean
  /** Element inspect toggle (rendered HTML only). */
  showInspectToggle?: boolean
  isInspecting?: boolean
  isDirView?: boolean
  isImageTarget?: boolean
  /** The open control's tooltip becomes "view details / download". */
  tooLarge?: boolean
  isSearchOpen?: boolean
  isWordWrap?: boolean
  showLineNumbers?: boolean
  copied?: boolean
  isPathCopied?: boolean
  /** Current target is bookmarked (star toggle state). */
  isFavorited?: boolean
  /** Feature gates for the promoted file actions (same flags the full viewer
   *  header uses). */
  mailEnabled?: boolean
  shareAllowed?: boolean
  /** The target already has an active public share link. */
  isShared?: boolean
  /** Low-frequency actions that live in the "more" menu only. */
  showFileHistory?: boolean
  showExportHtml?: boolean
  showOpenAsText?: boolean
  showSetAsBackground?: boolean
  /** The encoding to request: "auto" or a canonical label. */
  encoding?: string
  /** The charset the server actually used ("" when unknown/binary). */
  detectedEncoding?: string
  /** Row pointerdown. Floating passes its drag starter; docked/sheet pass a
   *  no-op (their row is not a drag handle). */
  onRowPointerDown?: (e: PointerEvent) => void
  /** Custom fast-tooltip hooks. The sheet passes no-ops: it has no card
   *  element to anchor the tooltip to, so it relies on native `title`. */
}>(), {
  metaText: '',
  showTextTools: false,
  showRenderToggle: false,
  isRenderedView: false,
  showInspectToggle: false,
  isInspecting: false,
  isDirView: false,
  isImageTarget: false,
  tooLarge: false,
  isSearchOpen: false,
  isWordWrap: true,
  showLineNumbers: true,
  copied: false,
  isPathCopied: false,
  isFavorited: false,
  mailEnabled: false,
  shareAllowed: false,
  isShared: false,
  showFileHistory: false,
  showExportHtml: false,
  showOpenAsText: false,
  showSetAsBackground: false,
  encoding: ENCODING_AUTO,
  detectedEncoding: '',
  onRowPointerDown: () => {},
})

const emit = defineEmits<{
  (e: 'toggle-render-view'): void
  (e: 'toggle-inspect'): void
  (e: 'toggle-search'): void
  (e: 'toggle-word-wrap'): void
  (e: 'toggle-line-numbers'): void
  (e: 'set-encoding', encoding: string): void
  (e: 'refresh'): void
  (e: 'quote'): void
  (e: 'copy'): void
  (e: 'copy-path'): void
  (e: 'reveal'): void
  (e: 'open-full'): void
  (e: 'view-lightbox'): void
  (e: 'download'): void
  (e: 'toggle-favorite'): void
  (e: 'share-link'): void
  (e: 'send-by-mail'): void
  (e: 'details'): void
  (e: 'file-history'): void
  (e: 'export-html'): void
  (e: 'open-as-text'): void
  (e: 'set-as-background'): void
}>()

/** Whether any "more" menu entry exists, so the bar keeps the trigger shown. */
const hasMenuExtra = computed(() =>
  Boolean(props.showFileHistory || props.showExportHtml || props.showOpenAsText || props.showSetAsBackground)
)

/**
 * Click feedback for the toggles in this row.
 *
 * Their whole visible difference is the colour of a 12px icon, which does not
 * read as "on" or "off" — a click that turns word wrap off should say so. The
 * toast reports the state the click just produced, so it must run BEFORE the
 * emit changes the prop: `next` is computed from the current value.
 */
function reportToggle(nameKey: string, next: boolean): void {
  toast.show(
    t(next ? 'file.toggleToast.on' : 'file.toggleToast.off', { name: t(nameKey) }),
    { icon: next ? 'eye' : 'blocked', type: 'info', duration: 1800 },
  )
}

function onToggleWordWrap(): void {
  reportToggle('file.toggleNames.wordWrap', !props.isWordWrap)
  emit('toggle-word-wrap')
}

function onToggleLineNumbers(): void {
  reportToggle('file.toggleNames.lineNumbers', !props.showLineNumbers)
  emit('toggle-line-numbers')
}

function onToggleRenderView(): void {
  // `isRenderedView` is true while the RENDERED view is up, so turning the
  // switch "on" here means going back to the rendered preview.
  reportToggle('file.toggleNames.renderedView', !props.isRenderedView)
  emit('toggle-render-view')
}

function onToggleInspect(): void {
  reportToggle('file.toggleNames.inspectElement', !props.isInspecting)
  emit('toggle-inspect')
}

function onEncodingChange(encoding: string): void {
  emit('set-encoding', encoding)
}

/** The search toggle doubles as the F2 focus target (see CodeLinkPreview). */
const firstActionBtnRef = ref<HTMLButtonElement | null>(null)

defineExpose({ focusFirstAction: () => firstActionBtnRef.value?.focus() })
</script>
