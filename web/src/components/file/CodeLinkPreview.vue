<template>
  <!-- Touch Device: BottomSheet mode -->
  <BottomSheet
    v-if="preview.visible.value && preview.mode.value === 'sheet'"
    :open="preview.visible.value"
    auto
    size="wide"
    panel-class="code-preview-sheet-panel"
    class="code-preview-sheet"
    :title="sheetTitle"
    @close="preview.close()"
  >
    <!-- Standard drawer header (same structure as TocDrawer / FileDetailsDrawer):
         icon + file title + scrollable full path, with the high-frequency
         view tools (copy path / search / wrap) on the right. -->
    <template #header>
      <span class="bs-header-icon">
        <FileIcon :path="targetFilePath" :size="18" />
      </span>
      <span ref="sheetTitleRef" class="bs-header-title code-preview-sheet-title">
        {{ fileBaseName }}<span v-if="lineRangeText" class="code-preview-line-ref">{{ lineRangeText }}</span>
      </span>
      <div
        v-if="fileDirPath && !titleOverflows"
        class="bs-header-description code-preview-sheet-dir-marquee"
      >
        <!-- Parent directory only (no file name). Hidden when the file name
             needs the space; otherwise draggable to reveal the full path. -->
        <HeaderMarquee :text="fileDirPath">{{ fileDirPath }}</HeaderMarquee>
      </div>
    </template>

    <div class="code-preview-sheet-body" :class="{ 'is-fill-view': isFillView }">
      <!-- The drawer reuses the SAME tool row as the floating card and the
           file manager's docked pane (CodePreviewToolbar). It previously had a
           sheet-only tool row here plus a pill-button footer below, so the same
           preview wore two different toolbars depending on where it was
           opened. One toolbar, no surface-specific variant.
           The custom fast tooltip is not wired here: the sheet has no card
           element to anchor it to, so native `title` is used. -->
      <CodePreviewToolbar
        :meta-text="contextMeta"
        :show-text-tools="showTextTools"
        :show-render-toggle="showRenderToggle"
        :is-rendered-view="isRenderedView"
        :show-inspect-toggle="isHtmlView && isRenderedView"
        :is-inspecting="htmlInspectActive"
        :is-dir-view="isDirView"
        :is-image-target="isImageTarget"
        :too-large="tooLarge"
        :is-search-open="isSearchOpen"
        :is-word-wrap="isWordWrap"
        :show-line-numbers="showLineNumbers"
        :copied="copied"
        :is-path-copied="isPathCopied"
        :is-favorited="isFavorited"
        :mail-enabled="mailEnabled"
        :share-allowed="shareAllowed"
        :is-shared="isShared"
        :show-file-history="showFileHistory"
        :show-export-html="showExportHtml"
        :show-open-as-text="showOpenAsText"
        :show-set-as-background="showSetAsBackground"
        :encoding="effectiveEncoding"
        :detected-encoding="detectedEncoding"
        @toggle-render-view="toggleRenderView"
        @toggle-inspect="htmlInspectActive = !htmlInspectActive"
        @toggle-search="toggleSearch"
        @toggle-word-wrap="toggleWordWrap"
        @toggle-line-numbers="toggleLineNumbers"
        @set-encoding="setEncoding"
        @refresh="preview.refresh()"
        @quote="handleQuoteToChat"
        @copy="handleCopy"
        @copy-path="handleCopyPath"
        @reveal="handleRevealInTree"
        @open-full="preview.openFull()"
        @view-lightbox="handleViewLightbox"
        @download="handleDownload"
        @toggle-favorite="handleToggleFavorite"
        @share-link="handleShareLink"
        @send-by-mail="handleSendByMail"
        @details="detailsOpen = true"
        @file-history="handleFileHistory"
        @export-html="handleExportHtml"
        @open-as-text="handleOpenAsText"
        @set-as-background="handleSetAsBackground"
      />
      <!-- Notices -->
      <template v-if="showSnippetNotices">
        <div v-if="preview.isLargeFile.value" class="code-preview-notice notice-warning">
          {{ t('file.codePreview.largeFileNotice') }}
        </div>
        <div v-if="preview.slicedCode.value?.lineOutOfRange" class="code-preview-notice notice-warning">
          {{ t('file.codePreview.lineOutOfRange') }}
        </div>
        <div v-if="preview.slicedCode.value?.renderTruncated" class="code-preview-notice notice-info">
          {{ t('file.codePreview.truncatedNotice', { size: '512KB' }) }}
        </div>
        <div v-if="preview.windowTruncated.value" class="code-preview-notice notice-warning">
          {{ t('file.codePreview.windowTruncatedNotice') }}
        </div>
      </template>

      <!-- Mobile In-Preview Search Bar. Gated on showTextTools too: retargeting
           an open search onto a binary/media/directory file must not leave a
           dead search bar over a body with nothing to search. -->
      <div v-if="isSearchOpen && showTextTools" class="code-preview-search-bar">
        <input
          ref="sheetSearchInputRef"
          v-model="searchQuery"
          class="code-preview-search-input"
          :placeholder="t('file.codePreview.findPlaceholder')"
          @keydown.enter.exact.prevent="findNext"
          @keydown.shift.enter.exact.prevent="findPrev"
          @keydown.esc.prevent="closeSearch"
        />
        <span class="code-preview-search-count">
          {{ searchQuery ? (totalMatches > 0 ? t('file.codePreview.matchIndex', { current: activeMatchIndex + 1, total: totalMatches }) : t('file.codePreview.noMatches')) : '' }}
        </span>
        <button class="code-preview-btn icon-only" :disabled="totalMatches === 0" :title="t('file.codePreview.findPrev')" @click="findPrev">
          <ChevronUp :size="12" />
        </button>
        <button class="code-preview-btn icon-only" :disabled="totalMatches === 0" :title="t('file.codePreview.findNext')" @click="findNext">
          <ChevronDown :size="12" />
        </button>
        <button class="code-preview-btn icon-only" :title="t('file.codePreview.findClose')" @click="closeSearch">
          <X :size="12" />
        </button>
      </div>

      <!-- Content Area: unsupported / directory listing / media / rendered
           Markdown / code -->
      <UnsupportedFileBody
        v-if="isUnsupportedView"
        :name="fileBaseName"
        :path="targetFilePath"
        :size="unsupportedSize"
        :description="unsupportedDescription"
      >
        <button class="code-preview-download-btn" @click="handleDownload">
          <Download :size="14" />
          {{ t('common.download') }}
        </button>
      </UnsupportedFileBody>
      <DirPreviewBody
        v-else-if="isDirView"
        chromeless
        :entries="preview.dirEntries.value"
        :loading="preview.dirLoading.value"
        :error="preview.dirError.value"
        :visible="preview.dirEntryVisible"
        :dir-name="dirViewName"
        :dir-path="dirViewPath"
        @open-file="preview.openDirFile"
        @open-dir="preview.openDirChild"
        @open-self="preview.openDirChild('')"
        @closed="preview.close()"
      />
      <ArchiveInfoBody
        v-else-if="isArchiveView"
        :key="`archive-${preview.mediaRefreshNonce?.value ?? 0}`"
        :path="targetFilePath"
        :size="preview.fileContent.value?.size"
      />
      <MediaPreviewBody
        v-else-if="isMediaView"
        ref="bodyRef"
        :path="targetFilePath"
        :kind="mediaKind"
        :refresh-nonce="preview.mediaRefreshNonce?.value ?? 0"
        @loaded="onMediaLoaded"
      />
      <OfficePreview
        v-else-if="isOfficeView"
        :key="`office-${preview.mediaRefreshNonce?.value ?? 0}`"
        :file="officeFile"
      />
      <ExcalidrawViewer
        v-else-if="isExcalidrawView && bodyReady"
        :file="diagramFile"
        :readonly="true"
      />
      <DrawioViewer
        v-else-if="isDrawioView && bodyReady"
        :file="diagramFile"
        :readonly="true"
        :allow-install="true"
      />
      <TablePreviewBody
        v-else-if="isRenderedView && isTableView && bodyReady"
        :file="tableFile"
      />
      <OpenApiPreview
        v-else-if="isRenderedView && isOpenapiView && openapiReady"
        :file="specFile"
        :chat-quote="true"
      />
      <HtmlPreviewBody
        v-else-if="isRenderedView && isHtmlView"
        ref="bodyRef"
        :status="preview.status.value"
        :error-message-text="errorMessageText"
        :error-code="preview.errorCode.value"
        :html-src="htmlPreviewSrc"
        :html-content="htmlPreviewContent"
        :file-path="targetFilePath"
        :on-open-search="openSearch"
        :chat-quote="true"
        v-model:inspect-active="htmlInspectActive"
        @refresh="preview.refresh()"
      />
      <MarkdownPreviewBody
        v-else-if="isRenderedView && isMarkdownView"
        ref="bodyRef"
        :status="preview.status.value"
        :error-message-text="errorMessageText"
        :error-code="preview.errorCode.value"
        :rendered-html="renderedHtml"
        :file-path="targetFilePath"
        :remaining-above="remainingAbove"
        :remaining-below="remainingBelow"
        :loading-direction="loadingDirection"
        :load-more-blocked="loadMoreBlocked"
        :load-more-above="loadMoreAbove"
        :load-more-below="loadMoreBelow"
        @refresh="preview.refresh()"
      />
      <CodePreviewBody
        v-else
        ref="bodyRef"
        :status="preview.status.value"
        :error-message-text="errorMessageText"
        :error-code="preview.errorCode.value"
        :is-word-wrap="isWordWrap"
        :show-line-numbers="showLineNumbers"
        :code-lines="codeLines"
        :matching-line-indices="matchingLineIndices"
        :active-match-index="activeMatchIndex"
        :remaining-above="remainingAbove"
        :remaining-below="remainingBelow"
        :loading-direction="loadingDirection"
        :load-more-blocked="loadMoreBlocked"
        :load-more-above="loadMoreAbove"
        :load-more-below="loadMoreBelow"
        @refresh="preview.refresh()"
      />
    </div>

  </BottomSheet>

  <!-- Desktop Floating: Teleport to body. When docked, Teleport is disabled so
       the very same card markup renders in place inside the caller's pane —
       one template, no duplication. -->
  <Teleport
    v-else-if="preview.visible.value && preview.mode.value !== 'sheet'"
    :disabled="docked"
    to="body"
  >
    <div
      ref="cardRef"
      class="code-link-preview-floating anchored-card"
      :class="{
        'is-dragging': isDraggingCard,
        'is-resizing': isResizingCard,
        'is-media': isMediaView,
        'is-page-content': growsToAvailableHeight,
        'is-fill-view': isFillView,
        'is-docked': docked,
        'is-user-sized': cardW !== null || cardH !== null,
      }"
      role="dialog"
      :aria-label="t('file.codePreview.title')"
      :style="cardStyle"
      tabindex="-1"
      @pointerenter="preview.onCardPointerEnter"
      @pointerleave="onCardPointerLeave"
      @focusin="preview.onCardFocusIn"
      @focusout="preview.onCardFocusOut"
      @keydown.esc.stop.prevent="handleEscape"
    >
      <!-- Titlebar / Drag Handle: Row 1 (File Path + Copy Path Button).
           Rendered in every non-sheet mode, including docked: the docked pane
           reuses this row so the tool row below has the full pane width. The
           only docked difference is that Pin is suppressed (nothing floats to
           pin — see the guard on that button). -->
      <div class="code-preview-header" @pointerdown="onDragPointerDown" v-tip>
        <div
          class="code-preview-title"
          :title="fullPathTooltipText"
        >
          <div class="code-preview-title-path">
            <span v-if="fileDirPath" class="code-preview-title-dir">{{ fileDirPath }}/</span>
            <span class="code-preview-title-file">
              <span class="code-preview-filename">{{ fileBaseName }}</span>
              <span v-if="lineRangeText" class="code-preview-line-ref">{{ lineRangeText }}</span>
            </span>
          </div>
        </div>

        <div class="code-preview-header-actions" @pointerdown.stop>
          <!-- Window Controls: Pin + Close live in the header on wide screens.
               Pin is meaningless when docked (nothing floats to pin). -->
          <button
            v-if="!docked"
            class="code-preview-btn"
            :class="{ 'is-pinned': preview.isPinned.value }"
            :aria-pressed="preview.isPinned.value"
            :title="preview.isPinned.value ? t('file.codePreview.unpin') : t('file.codePreview.pin')"
            :aria-label="preview.isPinned.value ? t('file.codePreview.unpin') : t('file.codePreview.pin')"
            @click="handleTogglePin"
          >
            <Pin :size="12" :fill="preview.isPinned.value ? 'currentColor' : 'none'" />
          </button>
          <button
            class="code-preview-btn close"
            :title="t('file.codePreview.close')"
            :aria-label="t('file.codePreview.close')"
            @click="handleClose()"
          >
            <X :size="12" />
          </button>
        </div>
      </div>

      <!-- Row 2: the shared tool row (CodePreviewToolbar) — the same one the
           touch sheet and the file manager's docked pane render. Only the
           floating card passes the drag starter + custom tooltip hooks. -->
      <CodePreviewToolbar
        ref="floatingToolbarRef"
        :meta-text="contextMeta"
        :show-text-tools="showTextTools"
        :show-render-toggle="showRenderToggle"
        :is-rendered-view="isRenderedView"
        :show-inspect-toggle="isHtmlView && isRenderedView"
        :is-inspecting="htmlInspectActive"
        :is-dir-view="isDirView"
        :is-image-target="isImageTarget"
        :too-large="tooLarge"
        :is-search-open="isSearchOpen"
        :is-word-wrap="isWordWrap"
        :show-line-numbers="showLineNumbers"
        :copied="copied"
        :is-path-copied="isPathCopied"
        :is-favorited="isFavorited"
        :mail-enabled="mailEnabled"
        :share-allowed="shareAllowed"
        :is-shared="isShared"
        :show-file-history="showFileHistory"
        :show-export-html="showExportHtml"
        :show-open-as-text="showOpenAsText"
        :show-set-as-background="showSetAsBackground"
        :encoding="effectiveEncoding"
        :detected-encoding="detectedEncoding"
        :on-row-pointer-down="onDragPointerDown"
        @toggle-render-view="toggleRenderView"
        @toggle-inspect="htmlInspectActive = !htmlInspectActive"
        @toggle-search="toggleSearch"
        @toggle-word-wrap="toggleWordWrap"
        @toggle-line-numbers="toggleLineNumbers"
        @set-encoding="setEncoding"
        @refresh="preview.refresh()"
        @quote="handleQuoteToChat"
        @copy="handleCopy"
        @copy-path="handleCopyPath"
        @reveal="handleRevealInTree"
        @open-full="preview.openFull()"
        @view-lightbox="handleViewLightbox"
        @download="handleDownload"
        @toggle-favorite="handleToggleFavorite"
        @share-link="handleShareLink"
        @send-by-mail="handleSendByMail"
        @details="detailsOpen = true"
        @file-history="handleFileHistory"
        @export-html="handleExportHtml"
        @open-as-text="handleOpenAsText"
        @set-as-background="handleSetAsBackground"
      />

      <!-- Desktop In-Preview Search Bar (gated on showTextTools, see above) -->
      <div v-if="isSearchOpen && showTextTools" class="code-preview-search-bar" @pointerdown.stop v-tip>
        <input
          ref="searchInputRef"
          v-model="searchQuery"
          class="code-preview-search-input"
          :placeholder="t('file.codePreview.findPlaceholder')"
          @keydown.enter.exact.prevent="findNext"
          @keydown.shift.enter.exact.prevent="findPrev"
          @keydown.esc.prevent="closeSearch"
        />
        <span class="code-preview-search-count">
          {{ searchQuery ? (totalMatches > 0 ? t('file.codePreview.matchIndex', { current: activeMatchIndex + 1, total: totalMatches }) : t('file.codePreview.noMatches')) : '' }}
        </span>
        <button
          class="code-preview-btn"
          :disabled="totalMatches === 0"
          :title="t('file.codePreview.findPrev')"
          @click="findPrev"
        >
          <ChevronUp :size="12" />
        </button>
        <button
          class="code-preview-btn"
          :disabled="totalMatches === 0"
          :title="t('file.codePreview.findNext')"
          @click="findNext"
        >
          <ChevronDown :size="12" />
        </button>
        <button
          class="code-preview-btn"
          :title="t('file.codePreview.findClose')"
          @click="closeSearch"
        >
          <X :size="12" />
        </button>
      </div>

      <!-- Notices -->
      <div v-if="showSnippetNotices" class="code-preview-notices">
        <div v-if="preview.isLargeFile.value" class="code-preview-notice notice-warning">
          {{ t('file.codePreview.largeFileNotice') }}
        </div>
        <div v-if="preview.slicedCode.value?.lineOutOfRange" class="code-preview-notice notice-warning">
          {{ t('file.codePreview.lineOutOfRange') }}
        </div>
        <div v-if="preview.slicedCode.value?.renderTruncated" class="code-preview-notice notice-info">
          {{ t('file.codePreview.truncatedNotice', { size: '512KB' }) }}
        </div>
        <div v-if="preview.windowTruncated.value" class="code-preview-notice notice-warning">
          {{ t('file.codePreview.windowTruncatedNotice') }}
        </div>
      </div>

      <!-- Body / Scroll pane: unsupported / directory listing / media /
           rendered Markdown / source code slice -->
      <UnsupportedFileBody
        v-if="isUnsupportedView"
        :name="fileBaseName"
        :path="targetFilePath"
        :size="unsupportedSize"
        :description="unsupportedDescription"
      >
        <button class="code-preview-download-btn" @click="handleDownload">
          <Download :size="14" />
          {{ t('common.download') }}
        </button>
      </UnsupportedFileBody>
      <DirPreviewBody
        v-else-if="isDirView"
        chromeless
        :entries="preview.dirEntries.value"
        :loading="preview.dirLoading.value"
        :error="preview.dirError.value"
        :visible="preview.dirEntryVisible"
        :dir-name="dirViewName"
        :dir-path="dirViewPath"
        @open-file="preview.openDirFile"
        @open-dir="preview.openDirChild"
        @open-self="preview.openDirChild('')"
        @closed="preview.close()"
      />
      <ArchiveInfoBody
        v-else-if="isArchiveView"
        :key="`archive-${preview.mediaRefreshNonce?.value ?? 0}`"
        :path="targetFilePath"
        :size="preview.fileContent.value?.size"
      />
      <MediaPreviewBody
        v-else-if="isMediaView"
        ref="bodyRef"
        :path="targetFilePath"
        :kind="mediaKind"
        :refresh-nonce="preview.mediaRefreshNonce?.value ?? 0"
        @loaded="onMediaLoaded"
      />
      <OfficePreview
        v-else-if="isOfficeView"
        :key="`office-${preview.mediaRefreshNonce?.value ?? 0}`"
        :file="officeFile"
      />
      <ExcalidrawViewer
        v-else-if="isExcalidrawView && bodyReady"
        :file="diagramFile"
        :readonly="true"
      />
      <DrawioViewer
        v-else-if="isDrawioView && bodyReady"
        :file="diagramFile"
        :readonly="true"
        :allow-install="true"
      />
      <TablePreviewBody
        v-else-if="isRenderedView && isTableView && bodyReady"
        :file="tableFile"
      />
      <OpenApiPreview
        v-else-if="isRenderedView && isOpenapiView && openapiReady"
        :file="specFile"
        :chat-quote="true"
      />
      <HtmlPreviewBody
        v-else-if="isRenderedView && isHtmlView"
        ref="bodyRef"
        :status="preview.status.value"
        :error-message-text="errorMessageText"
        :error-code="preview.errorCode.value"
        :html-src="htmlPreviewSrc"
        :html-content="htmlPreviewContent"
        :file-path="targetFilePath"
        :on-open-search="openSearch"
        :chat-quote="true"
        v-model:inspect-active="htmlInspectActive"
        @refresh="preview.refresh()"
      />
      <MarkdownPreviewBody
        v-else-if="isRenderedView && isMarkdownView"
        ref="bodyRef"
        :status="preview.status.value"
        :error-message-text="errorMessageText"
        :error-code="preview.errorCode.value"
        :rendered-html="renderedHtml"
        :file-path="targetFilePath"
        :remaining-above="remainingAbove"
        :remaining-below="remainingBelow"
        :loading-direction="loadingDirection"
        :load-more-blocked="loadMoreBlocked"
        :load-more-above="loadMoreAbove"
        :load-more-below="loadMoreBelow"
        @refresh="preview.refresh()"
      />
      <CodePreviewBody
        v-else
        ref="bodyRef"
        :status="preview.status.value"
        :error-message-text="errorMessageText"
        :error-code="preview.errorCode.value"
        :is-word-wrap="isWordWrap"
        :show-line-numbers="showLineNumbers"
        :code-lines="codeLines"
        :matching-line-indices="matchingLineIndices"
        :active-match-index="activeMatchIndex"
        :remaining-above="remainingAbove"
        :remaining-below="remainingBelow"
        :loading-direction="loadingDirection"
        :load-more-blocked="loadMoreBlocked"
        :load-more-above="loadMoreAbove"
        :load-more-below="loadMoreBelow"
        @refresh="preview.refresh()"
      />
      <!-- Resize grip. Only on the floating card: the docked pane is sized by
           the caller's split and the touch sheet by its content, so a grabber
           there would fight a layout that already owns the box.

           A corner grip rather than three edge strips on purpose — the body
           scrolls to the card's right and bottom edges, so an edge strip would
           sit on top of the scrollbar and steal its drags. The corner overlaps
           only the scrollbar CORNER, which is empty (the app's bar has no
           stepper buttons), the same trade `<textarea>`'s own resize grip
           makes. -->
      <span
        v-if="!docked"
        class="code-preview-resize-grip"
        :title="t('file.codePreview.resizeHint')"
        aria-hidden="true"
        @pointerdown="onResizePointerDown"
      />

      <!-- File-level dialogs/drawers opened from the shared tool row. Each is
           mounted only while open and loaded on demand so the preview chunk
           does not pull the share/markdown-export machinery in on every card.
           They live INSIDE the Teleport so the component keeps a single root
           node (the dialogs teleport themselves to body anyway). -->
      <ShareLinkDialog
        v-if="shareDialogOpen"
        :open="shareDialogOpen"
        :file="shareDialogFile"
        :is-dir="isDirView"
        @close="shareDialogOpen = false"
      />
      <FileDetailsDrawer
        v-if="detailsOpen"
        :file="detailsFile"
        :open="detailsOpen"
        @close="detailsOpen = false"
      />
      <GitHistoryDrawer
        v-if="historyOpen"
        :open="historyOpen"
        mode="file"
        :file="detailsFile"
        @close="historyOpen = false"
        @open-file="onHistoryOpenFile"
      />
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount, nextTick, inject, defineAsyncComponent, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronUp, Download, Pin, X } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import { refreshTick, readTickAnnouncement } from '@/composables/useFileRefresh.ts'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent'
import CodePreviewToolbar from '@/components/file/CodePreviewToolbar.vue'
import CodePreviewBody from '@/components/file/CodePreviewBody.vue'
import MarkdownPreviewBody from '@/components/file/MarkdownPreviewBody.vue'
import HtmlPreviewBody from '@/components/file/HtmlPreviewBody.vue'
import MediaPreviewBody from '@/components/file/MediaPreviewBody.vue'
import TablePreviewBody from '@/components/file/TablePreviewBody.vue'
import DirPreviewBody from '@/components/file/DirPreviewBody.vue'
import ArchiveInfoBody from '@/components/file/ArchiveInfoBody.vue'
import UnsupportedFileBody from '@/components/file/UnsupportedFileBody.vue'
// Heavy, type-specific bodies load on demand: the quick preview is opened from
// chat, so its chunk must not pull in the office/docx/excel/pptx runtimes (or
// the diagram editors) for every code-slice preview.
const OfficePreview = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/media/OfficePreview.vue') }))
const ExcalidrawViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/ExcalidrawViewer.vue') }))
const DrawioViewer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/DrawioViewer.vue') }))
const OpenApiPreview = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/OpenApiPreview.vue') }))
const ShareLinkDialog = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/ShareLinkDialog.vue') }))
const FileDetailsDrawer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/file/FileDetailsDrawer.vue') }))
const GitHistoryDrawer = defineAsyncComponent(buildAsyncComponentOptions({ loader: () => import('@/components/git/GitHistoryDrawer.vue') }))
import FileIcon from '@/components/common/FileIcon.vue'
import HeaderMarquee from '@/components/common/HeaderMarquee.vue'
import { highlightCode } from '@/utils/globals'
import { languageVersion } from '@/utils/highlight'
import { formatFileSize, getFileType } from '@/utils/fileType'
import { copyText } from '@/utils/clipboard'
import { buildLocalFileUrl, downloadBlob, downloadFileByPath } from '@/utils/download'
import { buildHtmlPreviewSrc } from '@/utils/htmlPreview'
import { splitHighlightedHtml, SCROLL_LOAD_STEP } from '@/utils/codeLinkPreview'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { useAnchoredCard } from '@/composables/useAnchoredCard'
import { quoteItemFromTarget } from '@/utils/quoteItem.ts'
import { store } from '@/stores/app'
import { navToFileInManager, openFilePath } from '@/composables/useFilePathAnnotation'
import type { useCodeLinkPreview } from '@/composables/useCodeLinkPreview'
import { useToast } from '@/composables/useToast'
import { useFavorites } from '@/composables/useFavorites'
import { useFileShare } from '@/composables/useFileShare'
import { useFeatureFlags, useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { isDockTabHidden } from '@/composables/useDockPlugins'
import { sendPathsByMail } from '@/utils/mailAttach'
import { setWallpaperFromPath } from '@/utils/themeBackground'
import { isInsideArchive } from '@/utils/archivePreview'
import { apiGet } from '@/utils/api'
import { buildPreviewUrl } from '@/utils/codeLinkPreview'
// The box (size/radius/shadow/stacking) is the shared anchored-card shell; the
// preview's own stylesheet below only carries its variants and inner chrome.
import '@/assets/anchored-card.css'
import '@/assets/code-link-preview.css'

const props = withDefaults(defineProps<{
  preview: ReturnType<typeof useCodeLinkPreview>
  /** Render inline in the caller's pane (file manager bottom pane) instead of
   *  as a body-teleported floating card. Suppresses drag + float placement. */
  docked?: boolean
}>(), {
  docked: false,
})

const { t, locale } = useI18n()
const { localConfig, setLocalConfig } = useSettingsConfig()
const toast = useToast()
const { isFavorited: isPathFavorited, addFavorite, removeFavorite, refresh: refreshFavorites } = useFavorites()
const { refreshFileShare, isFileShared } = useFileShare()
const { mailEnabled } = useFeatureFlags()
const shareAllowed = useShareKindAllowed('files')
const historyTabHidden = computed(() => isDockTabHidden('history'))
const quoteQuestion = useQuoteQuestion()
const activeTab = inject<Ref<string> | undefined>('activeTab', undefined)
/** Shared full-screen image viewer, provided by App.vue (and the share SPA).
 *  Injected rather than imported so this card stays free of the Lightbox's
 *  document-level listeners unless the action is actually used. The third arg
 *  carries the file path so the Lightbox resolves the right filename / sibling
 *  navigation / download target — a preview click does not open the file. */
const openLightbox = inject<((url: string, svg?: string, filePath?: string) => void) | null>('openLightbox', null)

/**
 * The docked pane reuses the floating card's chrome — the same header row
 * (directory path + Pin + Close) and the same meta row (line/size summary +
 * tools). Only Pin is suppressed, because there is nothing to float or pin.
 *
 * It previously rendered a special ONE-row layout: the header was hidden and
 * the file name, tool strip and Close were all crammed into the meta row, with
 * the strip scrolling horizontally when it could not fit. That existed to save
 * ~27px in a short pane, but it forced the tool row to compete with the file
 * name for width and made the tool set reachable only by sideways scrolling.
 * With a full header row the tool row gets the whole pane width instead.
 *
 * The shape is identical on every platform — do NOT reintroduce a
 * `(pointer: coarse)` / `is-compact` split.
 */

const emit = defineEmits<{
  /** Fired after the preview is dismissed. Docked callers use it to collapse
   *  their pane; floating callers ignore it. */
  (e: 'closed'): void
}>()

/** Close the preview. Docked callers get a `closed` event so they can collapse
 *  the pane (the pane is otherwise always visible while preview mode is on). */
function handleClose() {
  props.preview.close()
  emit('closed')
}

// Reuse the global "show line numbers" file-viewer setting so the code-link
// preview follows the same preference as the main editor.
const showLineNumbers = computed(() => localConfig.lineNumbers !== false)

function toggleLineNumbers() {
  setLocalConfig('lineNumbers', !showLineNumbers.value)
}

// ── Rendered Markdown document view ────────────────────────────────────────
// A Markdown file previewed WITHOUT a line range defaults to a read-only
// rendered document (see useCodeLinkPreview.showPreview). The render mode is
// switchable via the eye toggle, but only when the current target qualifies:
// non-Markdown files and line-annotated Markdown paths stay on the source
// slice view.

// HTML for the rendered document view, produced lazily through the shared
// markdown pipeline. Built as a string whenever the source slice changes and
// the rendered view is visible. The builder is imported lazily so the heavy
// markdown/katex/mermaid pipeline is only loaded when an actual Markdown file
// renders (code-only previews and unit tests that mock the pipeline never pull
// those modules in).
const renderedHtml = ref('')

let renderedSliceKey = ''

const isRenderedView = computed(() => props.preview.effectiveRenderMode?.value === 'rendered')
const showRenderToggle = computed(() => Boolean(props.preview.canRenderDocument?.value))
/** The rendered target is an HTML document (rendered by iframe, not the
 *  markdown pipeline). Markdown keeps using MarkdownPreviewBody. */
const isHtmlView = computed(() => Boolean(props.preview.isHtml?.value))

// ── Type-specific bodies ───────────────────────────────────────────────────
// Every one of these is a view of the composable's single `previewKind`
// classification (see utils/filePreviewKind.ts), so the card cannot drift from
// the full-screen viewer's type support.
/** CSV / TSV rendered as the shared data table. */
const isTableView = computed(() => Boolean(props.preview.isTableView?.value))
/** Office documents (docx / xlsx / pptx / xls) rendered from their raw URL. */
const isOfficeView = computed(() => Boolean(props.preview.isOfficeView?.value))
/** Archive container — entry browser (list + entry preview). */
const isArchiveView = computed(() => Boolean(props.preview.isArchiveView?.value))
/** Excalidraw / draw.io scenes, mounted read-only in their editors. */
const isExcalidrawView = computed(() => Boolean(props.preview.isExcalidrawView?.value))
const isDrawioView = computed(() => Boolean(props.preview.isDrawioView?.value))
/** OpenAPI / Swagger specs rendered through the shared Swagger UI. */
const isOpenapiView = computed(() => Boolean(props.preview.isOpenapiView?.value))
/** Bodies that own their box (table / office / diagram / OpenAPI docs). An
 *  unsupported target (binary / too large) keeps the compact placeholder box. */
const isFillView = computed(() => Boolean(props.preview.isFillView?.value) && !isUnsupportedView.value)
/** The markdown renderer is the fallback for a rendered view: HTML, tables and
 *  OpenAPI specs each have their own body above it, and `canRenderDocument`
 *  guarantees nothing else can be in the rendered view. */
const isMarkdownView = computed(() =>
  isRenderedView.value && !isHtmlView.value && !isTableView.value && !isOpenapiView.value
)
/** True once the fetched content is usable — a table / spec / diagram body is
 *  mounted only then, so it never renders an empty document while loading. */
const bodyReady = computed(() => props.preview.status.value === 'ready')
/** Swagger UI needs the WHOLE spec. The first (windowed) response already
 *  carries the subtype, but its content is a truncated document; the body waits
 *  for the whole-file upgrade (no `windowStart`) before mounting. */
const openapiReady = computed(() =>
  bodyReady.value && props.preview.fileContent.value?.windowStart === undefined
)

// ── Media body (image / SVG / video / audio / PDF) ─────────────────────────
// When the target is a media file the card renders MediaPreviewBody instead of
// the code/markdown bodies, and all text-viewer tools (search, wrap, line
// numbers, copy code, rendered/source toggle) are hidden — they are meaningless
// for media.
const isMediaView = computed(() => Boolean(props.preview.isMediaTarget?.value))
/** Image targets (raster + SVG) get a Lightbox action; video/audio/PDF do not
 *  — the Lightbox renders images only. `isImageTarget` already returns false
 *  for a directory target, so a directory named `assets.png` stays a listing. */
const isImageTarget = computed(() => Boolean(props.preview.isImageTarget?.value))
const mediaKind = computed<'image' | 'video' | 'audio' | 'pdf' | null>(() => {
  const p = props.preview
  if (p.isImageTarget?.value) return 'image'
  if (p.isVideoTarget?.value) return 'video'
  if (p.isAudioTarget?.value) return 'audio'
  if (p.isPdfTarget?.value) return 'pdf'
  return null
})
// Text-slice tools are only meaningful when a code/markdown body is showing.
// An unsupported file (binary / past the whole-file cap) renders the
// placeholder instead, so it has no searchable, wrappable or copyable text
// either — the same rule the full-screen viewer applies. Office documents and
// diagrams are opaque bodies: their own toolbars own their controls.
const showTextTools = computed(() =>
  !isMediaView.value
  && !isDirView.value
  && !isUnsupportedView.value
  && !isOfficeView.value
  && !isArchiveView.value
  && !isExcalidrawView.value
  && !isDrawioView.value
)

// ── Text encoding ──────────────────────────────────────────────────────────
// The composable owns the pick and the detected charset; the toolbar only
// displays them and emits the choice back.
const effectiveEncoding = computed(() => props.preview.effectiveEncoding?.value ?? 'auto')
const detectedEncoding = computed(() => props.preview.detectedEncoding?.value ?? '')

function setEncoding(encoding: string): void {
  props.preview.setEncoding?.(encoding)
}

/** Code-slice notices ("large file", "truncated window") describe the line
 *  slice. A table / spec / diagram shows its whole document, so they would be
 *  false there. */
const showSnippetNotices = computed(() =>
  !isOfficeView.value
  && !isArchiveView.value
  && !isExcalidrawView.value
  && !isDrawioView.value
  && !(isRenderedView.value && (isTableView.value || isOpenapiView.value))
)

/**
 * The file cannot be sliced as text (binary sniff, or past the whole-file cap)
 * — the body renders the unsupported placeholder instead, matching the
 * full-screen viewer's presentation.
 */
const isUnsupportedView = computed(() =>
  props.preview.errorCode.value === 'binary' || props.preview.errorCode.value === 'too-large'
)

// ── Directory body ─────────────────────────────────────────────────────────
// A directory annotation has no file content, so the card lists it with the
// same control the file manager's docked pane uses (DirPreviewBody). The
// listing replaces the code/markdown/media bodies entirely, and every
// text-viewer tool is hidden — none of them mean anything for a directory.
const isDirView = computed(() => Boolean(props.preview.isDirTarget?.value))

/** Base name of the listed directory, for the card's title. */
const dirViewName = computed(() => {
  const p = props.preview.target.value?.filePath || ''
  const base = p.replace(/\/+$/, '').split('/').pop()
  return base || p
})

/** Project-relative path of the listed directory, for thumbnail URLs. */
const dirViewPath = computed(() => props.preview.target.value?.filePath || '')

function toggleRenderView() {
  props.preview.toggleRenderMode?.()
}

watch(
  () => [
    props.preview.status.value,
    props.preview.slicedCode.value?.code,
    props.preview.target.value?.filePath,
    isRenderedView.value,
    // A fenced block whose grammar is in the lazy tier renders uncoloured on
    // the first pass; re-render when that grammar lands.
    languageVersion.value,
  ],
  async () => {
    // Leaving the rendered view (closed, switched target, toggled to source)
    // clears the cached slice so re-opening the same file re-renders it.
    //
    // HTML is rendered by the iframe body, not the markdown pipeline, so skip
    // it here — otherwise opening any HTML file would pull in the heavy
    // markdown/katex/mermaid pipeline for a result nothing consumes.
    if (!isRenderedView.value || isHtmlView.value || props.preview.status.value !== 'ready') {
      renderedHtml.value = ''
      renderedSliceKey = ''
      return
    }
    const filePath = props.preview.target.value?.filePath || ''
    const code = props.preview.slicedCode.value?.code
    if (!filePath || code === undefined) return
    // The grammar version is part of the key: without it the slice guard below
    // would short-circuit the re-render that a freshly loaded grammar triggers,
    // leaving the block permanently uncoloured.
    const sliceKey = `${filePath}::${code.length}::${code.slice(0, 120)}::${languageVersion.value}`
    if (sliceKey === renderedSliceKey) return
    renderedSliceKey = sliceKey
    try {
      const { buildPreviewMarkdownHtml } = await import('@/utils/previewMarkdown')
      renderedHtml.value = buildPreviewMarkdownHtml({
        content: code,
        path: filePath,
      })
    } catch {
      // Fall back to the source slice if rendering fails for any reason.
      renderedHtml.value = ''
    }
  },
  { immediate: true }
)

// ── Rendered HTML document view ─────────────────────────────────────────────
// An HTML target renders in a sandboxed iframe loaded by real URL (see
// buildHtmlPreviewSrc), so its own relative references resolve beside it and
// the COMPLETE document shows with no line slicing. External (absolute-path)
// files have no usable URL and fall back to srcdoc, which needs the raw text —
// the composable fetches HTML whole for exactly this reason.
//
// The `?t=` cache-buster is bumped whenever the target or its content changes,
// so a rewritten HTML file re-renders instead of the iframe serving the cached
// document.
const htmlPreviewTimestamp = ref(Date.now())

/**
 * The (path, content) pair this preview was last reloaded for.
 *
 * Same reason as the full-screen viewer: the watcher below fires whenever the
 * target object is replaced — including a refresh that changed nothing — and
 * every bump is a FULL reload of the previewed document. Reloading for
 * identical bytes costs a re-parse, a script re-run and a re-layout of the
 * card for no visible change. The deliberate "re-run even a no-op refresh"
 * case is the refresh BUTTON, handled by the refreshTick watcher below.
 */
let lastHtmlTarget: { path: string; content: string | null } | null = null

/**
 * Element inspect mode for the rendered HTML body.
 *
 * The toggle lives in the shared tool row; the body (this component's child)
 * owns the in-document inspector and reports when the mode ends on its own
 * (bar closed, Esc, document reloaded). A different file or a switch out of the
 * rendered view must not carry the mode over.
 */
const htmlInspectActive = ref(false)

watch(
  () => [
    props.preview.target.value?.filePath,
    props.preview.fileContent.value?.content,
  ],
  () => {
    const path = props.preview.target.value?.filePath || ''
    const content = props.preview.fileContent.value?.content ?? null
    const prev = lastHtmlTarget
    lastHtmlTarget = { path, content }
    // Only a genuine change of target or bytes needs the document re-run. The
    // inspector still resets on every pass: a reload replaces the document it
    // was pointing into.
    if (!prev || prev.path !== path || prev.content !== content) {
      htmlPreviewTimestamp.value = Date.now()
    }
    htmlInspectActive.value = false
  },
  // `immediate` so the state the card MOUNTS with is recorded as already
  // handled: the frame's initial URL was built from it, so the first later pass
  // must be able to tell "nothing changed" from "this is the first thing I see"
  // — without it every mount left `lastHtmlTarget` null and the first refresh
  // reloaded the document regardless of its bytes.
  { immediate: true },
)

watch(isRenderedView, (rendered) => {
  if (!rendered) htmlInspectActive.value = false
})

// A refresh must re-run the document even when the file's BYTES did not change:
// the page can pick up a new external stylesheet / script / image, which is
// exactly what the button is for. Without this the URL (and therefore the
// navigation) stayed identical and the card looked frozen. Monotonic rather than
// `Date.now()` so two refreshes in one millisecond still differ.
watch(refreshTick, () => {
  // A refresh that rewrote the content already reloaded this preview through
  // the watcher above; another file's refresh must not touch it.
  const announcement = readTickAnnouncement()
  if (announcement.contentChanged) return
  if (announcement.path !== (props.preview.target.value?.filePath || '')) return
  if (isHtmlView.value) htmlPreviewTimestamp.value += 1
})

const htmlPreviewSrc = computed(() =>
  buildHtmlPreviewSrc(props.preview.target.value?.filePath || '', htmlPreviewTimestamp.value)
)

/** Raw document text for the srcdoc fallback (external / absolute paths). */
const htmlPreviewContent = computed(() => props.preview.fileContent.value?.content || '')

const STORAGE_KEY_WRAP = 'clawbench:code-preview-word-wrap'

const cardRef = ref<HTMLElement | null>(null)
// The currently-rendered code pane (sheet mode OR floating mode — only one
// renders at a time), typed as the exposed instance of CodePreviewBody.
const bodyRef = ref<{ scrollToTargetLine: () => void; scrollLineIntoView: (i: number) => void } | null>(null)
/** The shared tool row, so F2 can focus its first action button. */
const floatingToolbarRef = ref<{ focusFirstAction: () => void } | null>(null)
const copied = ref(false)
const isWordWrap = ref<boolean>(true)

// ── Sheet header title overflow detection ──
// The drawer header shows the file name first and the parent-dir path second.
// When the file name would not fit even with the path hidden, the path is not
// rendered at all so the name gets every pixel available.
const sheetTitleRef = ref<HTMLElement | null>(null)
const titleOverflows = ref(false)
let titleResizeObserver: ResizeObserver | null = null

function measureSheetTitle() {
  const title = sheetTitleRef.value
  if (!title) return
  const header = title.parentElement // the .bs-header flex row
  if (!header) return
  // Reserve the leading file icon + paddings. A parent-dir marquee that would
  // only get a sliver (< 60px) is not worth showing — the file name should
  // never be starved for space.
  const MIN_PATH_PX = 60
  const avail = header.clientWidth - 40 // icon (24) + gaps/padding
  // No layout (e.g. tests / display:none): keep the path visible by default.
  if (!(header.clientWidth > 0)) {
    titleOverflows.value = false
    return
  }
  const titleNeeds = title.scrollWidth
  titleOverflows.value = titleNeeds + MIN_PATH_PX > Math.max(1, avail)
}

watch(
  () => [props.preview.target.value?.filePath, props.preview.target.value?.lineStart, props.preview.target.value?.lineEnd, props.preview.target.value?.lineRanges, props.preview.visible.value],
  () => {
    // Let the DOM settle with the new title before measuring.
    nextTick(() => measureSheetTitle())
  }
)

try {
  const saved = localStorage.getItem(STORAGE_KEY_WRAP)
  if (saved !== null) {
    isWordWrap.value = saved === 'true'
  }
} catch {
  // ignore
}

// In-preview Search
const isSearchOpen = ref(false)
const searchQuery = ref('')
const activeMatchIndex = ref(0)
const searchInputRef = ref<HTMLInputElement | null>(null)
const sheetSearchInputRef = ref<HTMLInputElement | null>(null)

/**
 * Open the search bar and focus its input. Idempotent: a repeat Ctrl+F while
 * the bar is already open must REFOCUS it (the user may have clicked back into
 * the body), never dismiss it.
 */
const openSearch = () => {
  // Search only makes sense when a text body is showing. Guarding here (rather
  // than only at the button) also covers the Ctrl+F shortcut, which is handled
  // on window and would otherwise open a dead search bar over a directory
  // listing or a media file — neither has searchable lines.
  if (!showTextTools.value) return
  isSearchOpen.value = true
  focusSearchField()
}

/** Toolbar button: open when closed, dismiss when already open. */
const toggleSearch = () => {
  if (isSearchOpen.value) closeSearch()
  else openSearch()
}

const focusSearchField = () => {
  nextTick(() => {
    const el = props.preview.mode.value === 'sheet' ? sheetSearchInputRef.value : searchInputRef.value
    el?.focus()
    el?.select()
  })
}

const closeSearch = () => {
  isSearchOpen.value = false
  searchQuery.value = ''
  activeMatchIndex.value = 0
}

const matchingLineIndices = computed<number[]>(() => {
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return []
  const code = props.preview.slicedCode.value?.code || ''
  const lines = code.split('\n')
  const indices: number[] = []
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].toLowerCase().includes(q)) {
      indices.push(i)
    }
  }
  return indices
})

const totalMatches = computed(() => matchingLineIndices.value.length)

const scrollToMatch = (matchIdx: number) => {
  const lineIdx = matchingLineIndices.value[matchIdx]
  if (lineIdx === undefined) return
  bodyRef.value?.scrollLineIntoView(lineIdx)
}

const findNext = () => {
  if (totalMatches.value === 0) return
  activeMatchIndex.value = (activeMatchIndex.value + 1) % totalMatches.value
  scrollToMatch(activeMatchIndex.value)
}

const findPrev = () => {
  if (totalMatches.value === 0) return
  activeMatchIndex.value = (activeMatchIndex.value - 1 + totalMatches.value) % totalMatches.value
  scrollToMatch(activeMatchIndex.value)
}

watch(matchingLineIndices, (indices) => {
  if (indices.length === 0) {
    activeMatchIndex.value = 0
  } else {
    if (activeMatchIndex.value >= indices.length) {
      activeMatchIndex.value = 0
    }
    scrollToMatch(activeMatchIndex.value)
  }
})

const contextMeta = computed(() => {
  const filePath = props.preview.target.value?.filePath
  if (!filePath) return ''
  // A directory has no line count or size; show how many entries it holds.
  // Count only the VISIBLE entries — the same filter DirPreviewBody renders
  // with — so the number always matches the grid below it (and the docked
  // pane, which also counts `shown`).
  if (isDirView.value) {
    const shown = props.preview.dirEntries.value.filter(e => props.preview.dirEntryVisible(e))
    return t('file.dirPreview.count', { n: shown.length })
  }
  const total = props.preview.slicedCode.value?.totalLines
  const size = props.preview.fileContent.value?.size
  // File type/language label is omitted: the file-name extension already
  // conveys it. Keep line count + size, which the name does not show.
  const parts: string[] = []
  if (total) {
    parts.push(t('file.codePreview.linesCount', { n: total }))
  }
  if (size !== undefined && size > 0) {
    parts.push(formatFileSize(size))
  }
  // Media targets and raw-URL documents have no fetched content (no line count
  // / size), so surface the file type label instead of leaving the meta row
  // blank.
  if (parts.length === 0 && (isMediaView.value || isOfficeView.value || isArchiveView.value || isExcalidrawView.value || isDrawioView.value)) {
    const label = getFileType(filePath).label
    if (label) parts.push(label)
  }
  return parts.join(' · ')
})

const isPathCopied = ref(false)
let pathCopiedTimer: ReturnType<typeof setTimeout> | null = null

const handleCopyPath = () => {
  const target = props.preview.target.value
  if (!target?.filePath) return
  const pathText = target.filePath + (lineRangeSuffix.value || '')
  // No toast: the toolbar button this host drives now shows a check glyph
  // (shared CopyButton). `copyText` supplies the insecure-context fallback the
  // hand-rolled clipboard call had.
  copyText(pathText, () => {
    if (pathCopiedTimer) clearTimeout(pathCopiedTimer)
    isPathCopied.value = true
    pathCopiedTimer = setTimeout(() => {
      isPathCopied.value = false
      pathCopiedTimer = null
    }, 1500)
  })
}

const handleQuoteToChat = () => {
  const target = props.preview.target.value
  const sliced = props.preview.slicedCode.value
  if (!target?.filePath) return
  const code = sliced?.code || props.preview.fileContent.value?.content || ''
  const ft = getFileType(target.filePath)
  const startLine = sliced?.startLine ?? target.lineStart ?? 1
  const endLine = sliced?.endLine ?? target.lineEnd ?? (startLine + Math.max(0, code.split('\n').length - 1))

  // Same interaction as every other quote entry point (file header, issue, task,
  // mail, meeting): the shared quote bar opens so the user can add a note, and
  // the commit lands in the conversation they are working in — no destination
  // picker (issue #560).
  //
  // Shared builder (also used by the file/issue/task entry points), so this
  // surface cannot drift on which fields a quote carries.
  const quote = quoteItemFromTarget({
    filePath: target.filePath,
    language: ft.lang || '',
    text: code,
    startLine,
    endLine,
  })
  quoteQuestion.openComposer({ quote, label: quote.filePath })
  props.preview.close()
}

const handleRevealInTree = async () => {
  const filePath = props.preview.target.value?.filePath
  if (!filePath) return
  // A directory card reveals the directory ITSELF (navigate into it), which is
  // what "open directory" means for a directory. navToFileInManager would
  // instead reveal its parent, which is wrong here.
  if (props.preview.isDirTarget?.value) {
    props.preview.openDirChild('')
    return
  }
  props.preview.close()
  // Shared "reveal in file manager" behavior (same as file-search results):
  // navigates to the containing directory and highlights the file there.
  // No toast — the resulting file-manager navigation is self-evident.
  await navToFileInManager(filePath)
}

/**
 * Open an image target in the shared full-screen Lightbox (zoom / pan), the
 * same surface the file viewer's header button uses. The Lightbox derives its
 * sibling navigation from the store's *opened* file, which a preview-only click
 * does not set, so from here it behaves as a single-image viewer.
 *
 * The preview card is deliberately NOT closed: the Lightbox is an overlay on
 * top of it, so dismissing the Lightbox returns to the preview exactly as it
 * was. Closing here would also collapse the file manager's docked pane (via
 * the `closed` emit), which is not what "zoom in" should do.
 */
const handleViewLightbox = () => {
  const filePath = props.preview.target.value?.filePath
  if (!filePath || typeof openLightbox !== 'function') return
  openLightbox(buildLocalFileUrl(filePath), '', filePath)
}

const toggleWordWrap = () => {
  isWordWrap.value = !isWordWrap.value
  try {
    localStorage.setItem(STORAGE_KEY_WRAP, String(isWordWrap.value))
  } catch {
    // ignore
  }
  scrollToTargetLine()
}

const handleTogglePin = () => {
  props.preview.togglePin()
}

const onCardPointerLeave = () => {
  props.preview.onCardPointerLeave()
}

// Drag, resize and the inline box come from the shared anchored-card
// composable — the commit-detail card is the other consumer, and the two must
// behave identically (not just look alike). See useAnchoredCard.
const {
  dragX,
  dragY,
  cardW,
  cardH,
  isDraggingCard,
  isResizingCard,
  cardStyle,
  onDragPointerDown,
  onResizePointerDown,
  resetCard,
  syncPlacementWithCard,
  clampCurrentPosition,
  bindAnchor,
} = useAnchoredCard({
  cardRef,
  enabled: () => !props.docked,
  placement: props.preview.placement,
  updatePlacement: (anchor, width, height) => props.preview.updatePlacement(anchor, width, height),
  pin: () => props.preview.pin(),
  growsToAvailableHeight: () => growsToAvailableHeight.value,
})
bindAnchor(() => props.preview.target.value?.anchorEl)

/** Observes the card box so a content-driven size change re-clamps placement. */
let resizeObserver: ResizeObserver | null = null

const targetFilePath = computed(() => props.preview.target.value?.filePath || '')

// ── File-level actions in the shared tool row ──────────────────────────────
// The row promotes the same file actions the full-screen viewer's header
// exposes (download / favorite / share link / mail / details). Low-frequency
// ones (file history / export HTML / open as text / set as background) stay
// in the "more" menu — the same split FileHeader uses.
const isFavorited = computed(() => !!targetFilePath.value && isPathFavorited(targetFilePath.value))
const isShared = computed(() => !!targetFilePath.value && isFileShared(targetFilePath.value))

const isArchiveEntry = computed(() => isInsideArchive(targetFilePath.value))

/**
 * The fetched content only when it is the WHOLE file: a windowed fetch carries
 * `windowStart`, and its line count / byte length / Markdown body would all be
 * partial. Anything that needs the whole document (details counts, HTML export)
 * must read this instead of `fileContent.content`.
 */
const wholeContent = computed(() => {
  const fc = props.preview.fileContent.value
  return fc && fc.windowStart === undefined ? fc.content : null
})

/** Same gates FileHeader uses for its "more" menu entries. */
const showFileHistory = computed(() => !!targetFilePath.value && !isArchiveEntry.value)
const showExportHtml = computed(() =>
  !isDirView.value && isRenderedView.value && isMarkdownView.value
)
const showOpenAsText = computed(() => props.preview.errorCode.value === 'binary')
const showSetAsBackground = computed(() => {
  const name = fileBaseName.value
  const ext = name.split('.').pop()?.toLowerCase() ?? ''
  return ['png', 'jpg', 'jpeg', 'gif', 'webp', 'svg'].includes(ext)
})

// Dialogs/drawers owned by this card (all teleported; mounted only while open).
const detailsOpen = ref(false)
const shareDialogOpen = ref(false)
const historyOpen = ref(false)
const shareDialogFile = computed(() => ({ name: fileBaseName.value, path: targetFilePath.value }))
const detailsFile = computed(() => ({
  name: fileBaseName.value,
  path: targetFilePath.value,
  content: wholeContent.value,
  size: props.preview.fileContent.value?.size,
  encoding: props.preview.fileContent.value?.encoding,
}))

// Query the server when the target changes so the share highlight reflects the
// persisted state (same as FileHeader does for the open file).
watch(targetFilePath, (path) => {
  if (path) void refreshFileShare(path)
})

function handleToggleFavorite() {
  const path = targetFilePath.value
  if (!path) return
  refreshFavorites()
  if (isPathFavorited(path)) removeFavorite(path)
  else addFavorite(path, isDirView.value ? 'dir' : 'file')
}

function handleShareLink() {
  if (!shareAllowed.value) { notifyFeatureDisabled(); return }
  if (!targetFilePath.value) return
  shareDialogOpen.value = true
}

async function handleSendByMail() {
  if (!mailEnabled.value) { notifyFeatureDisabled(); return }
  const path = targetFilePath.value
  if (!path) return
  const name = isDirView.value ? fileBaseName.value + '.zip' : fileBaseName.value
  const res = await sendPathsByMail([path], name)
  if (res.outcome === 'no-mailbox') {
    toast.show(t('file.toast.mailNotConfigured'), { icon: 'warning', type: 'error', duration: 3000 })
  } else if (res.outcome === 'failed') {
    toast.show(res.error || t('file.toast.mailSendFailed'), { icon: 'error', type: 'error', duration: 3000 })
  }
}

function handleFileHistory() {
  if (historyTabHidden.value) { notifyFeatureDisabled(); return }
  if (!targetFilePath.value) return
  historyOpen.value = true
}

/** From the history drawer: open that file in the full viewer. */
function onHistoryOpenFile(path: string) {
  historyOpen.value = false
  void openFilePath(path)
}

/**
 * Export the previewed Markdown as a standalone HTML file — the same flow the
 * full-screen viewer's header menu runs (shared pipeline, same toasts).
 */
async function handleExportHtml() {
  const filePath = targetFilePath.value
  if (!filePath) return
  toast.show(t('file.header.exportingHtml'), { icon: 'file', type: 'info', duration: 0 })
  try {
    // Export renders the WHOLE document; the card usually holds only a line
    // window, so fetch the full text when the window is partial.
    let content = wholeContent.value
    if (content == null) {
      const resp = await apiGet<{ content?: string }>(
        buildPreviewUrl(filePath, null, props.preview.effectiveEncoding?.value ?? 'auto'),
      )
      content = resp.content ?? null
    }
    if (content == null) throw new Error('no content')
    const { exportMarkdownToHtml, imageIssueReasonKey } = await import('@/utils/exportMarkdownHtml.ts')
    const result = await exportMarkdownToHtml({
      content,
      path: filePath,
      projectRoot: store.state.projectRoot,
      homeDir: store.state.homeDir,
      fileName: fileBaseName.value,
      locale: locale.value,
    })
    const htmlName = fileBaseName.value.replace(/\.md$/i, '.html')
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

/** Re-read the target as text (binary / too large files), in the full viewer. */
async function handleOpenAsText() {
  const filePath = targetFilePath.value
  if (!filePath) return
  props.preview.close()
  await store.selectFile(filePath, false, false, false, true)
  window.dispatchEvent(new CustomEvent('open-file-overlay', { detail: { path: filePath } }))
}

async function handleSetAsBackground() {
  const filePath = targetFilePath.value
  if (!filePath) return
  try {
    await setWallpaperFromPath(filePath, setLocalConfig)
    toast.show(t('settings.items.wallpaperSetOk'), { icon: 'image', type: 'success', duration: 2500 })
  } catch {
    toast.show(t('settings.items.wallpaperUploadFailed'), { icon: 'warning', type: 'error', duration: 4000 })
  }
}

const fileBaseName = computed(() => {
  const p = targetFilePath.value
  if (!p) return t('file.codePreview.title')
  const idx = p.lastIndexOf('/')
  return idx >= 0 ? p.slice(idx + 1) : p
})

const fileDirPath = computed(() => {
  const p = targetFilePath.value
  const idx = p.lastIndexOf('/')
  return idx >= 0 ? p.slice(0, idx) : ''
})

/** OfficePreview loads the document itself from this path — only name (it
 *  picks the docx/xlsx/pptx renderer from the extension) and path matter. */
const officeFile = computed(() => ({ name: fileBaseName.value, path: targetFilePath.value }))

/** The diagram editors receive the fetched document (scene JSON / mxfile XML). */
const diagramFile = computed(() => props.preview.fileContent.value)

/** TablePreviewBody parses this content into rows (whole file, see the
 *  composable's whole-file fetch rule). */
const tableFile = computed(() => ({
  name: fileBaseName.value,
  path: targetFilePath.value,
  content: props.preview.fileContent.value?.content ?? '',
  truncated: props.preview.fileContent.value?.truncated === true,
}))

/** Swagger UI reads `specJson` (YAML already converted by the backend) or the
 *  raw spec document. */
const specFile = computed(() => props.preview.fileContent.value)

/** Canonical `:90-91,309,938-943` suffix (empty when no line target). */
const lineRangeSuffix = computed(() => {
  const target = props.preview.target.value
  if (target?.lineRanges) return `:${target.lineRanges}`
  const start = target?.lineStart
  if (!start) return ''
  const end = target?.lineEnd
  return end && end !== start ? `:${start}-${end}` : `:${start}`
})

const lineRangeText = computed(() => lineRangeSuffix.value)

const sheetTitle = computed(() => {
  const p = targetFilePath.value
  const range = lineRangeText.value
  return p ? `${p}${range}` : t('file.codePreview.title')
})

const fullPathTooltipText = computed(() => {
  const p = targetFilePath.value
  const range = lineRangeText.value
  return p ? `${p}${range}` : `${fileBaseName.value}${range}`
})

// ── Custom Fast Tooltip System ──

const errorMessageText = computed(() => {
  const code = props.preview.errorCode.value
  if (code === 'binary') return t('file.codePreview.binaryNotSupported')
  if (code === 'too-large') return t('file.codePreview.fileTooLarge')
  if (code === 'not-file') return t('file.codePreview.dirNotSupported')
  if (code === 'not-found') return t('file.codePreview.notFound')
  if (code === 'access-denied') return t('file.codePreview.accessDenied')
  return props.preview.errorMessage.value || t('file.codePreview.loadError')
})

/**
 * The file exceeded the preview size cap. The open control still opens the file
 * the same way, but its tooltip says "View details / Download" so the user knows
 * that path is also where the download lives.
 */
const tooLarge = computed(() => props.preview.errorCode.value === 'too-large')

/** Reason shown in the placeholder, matching the full-screen viewer's wording. */
const unsupportedDescription = computed(() =>
  props.preview.errorCode.value === 'too-large'
    ? t('file.viewer.fileTooLarge')
    : t('file.viewer.binaryFile')
)

/** Size for the placeholder's parenthetical. A windowed fetch reports the real
 *  file size even when it answered with isBinary (no content), so this is the
 *  file's size, not the response's. */
const unsupportedSize = computed(() => props.preview.fileContent.value?.size ?? null)

/** Download the previewed file through the shared in-product progress path. */
const handleDownload = () => {
  const filePath = props.preview.target.value?.filePath
  if (!filePath) return
  downloadFileByPath(filePath, fileBaseName.value)
}

const isTargetLine = (lineNum: number): boolean => {
  const sliced = props.preview.slicedCode.value
  if (!sliced) return false
  // Multi-range annotations carry the authoritative per-line ranges (already
  // clamped to the rendered window); fall back to the single min/max span.
  if (sliced.highlightRanges && sliced.highlightRanges.length > 0) {
    return sliced.highlightRanges.some(r => lineNum >= r.start && lineNum <= r.end)
  }
  if (!sliced.highlightStart) return false
  const start = sliced.highlightStart
  const end = sliced.highlightEnd ?? start
  return lineNum >= start && lineNum <= end
}

export interface FormattedCodeLine {
  lineNum: number
  html: string
  isTarget: boolean
}

const codeLines = computed<FormattedCodeLine[]>(() => {
  const sliced = props.preview.slicedCode.value
  if (!sliced?.code) return []
  // Re-run when a lazily-loaded grammar lands: the first pass rendered plain
  // text (the chunk was still in flight) and would otherwise stay uncoloured.
  void languageVersion.value
  const filePath = props.preview.target.value?.filePath || ''
  const lang = getFileType(filePath).lang || 'plaintext'
  const fullHtml = highlightCode(sliced.code, lang)
  const lineHtmls = splitHighlightedHtml(fullHtml)

  const result: FormattedCodeLine[] = []
  const start = sliced.startLine
  for (let i = 0; i < lineHtmls.length; i++) {
    const lineNum = start + i
    result.push({
      lineNum,
      html: lineHtmls[i],
      isTarget: isTargetLine(lineNum),
    })
  }
  return result
})

const remainingAbove = computed(() => {
  const sliced = props.preview.slicedCode.value
  if (!sliced) return 0
  return Math.max(0, sliced.startLine - 1)
})

const remainingBelow = computed(() => {
  const sliced = props.preview.slicedCode.value
  if (!sliced) return 0
  return Math.max(0, sliced.totalLines - sliced.endLine)
})

/**
 * Whether asking for more lines can still help. A byte ceiling (an oversized
 * line, or the 512 KiB budget) caps the slice at a fixed point, so the bodies
 * must stop auto-loading — otherwise every scroll event would fire a fetch
 * that cannot change anything. The "N lines remaining" hints stay visible.
 */
const loadMoreBlocked = computed(() => props.preview.loadMoreBlocked.value)

/** Which side is loading, so only the matching bar shows a spinner. */
const loadingDirection = ref<'above' | 'below' | null>(null)

let isDirectionalExpanding = false

/**
 * Pull in the next chunk below the slice. Passed to the body as
 * `load-more-below`; the body anchors its own scroll position around the
 * insertion. The isDirectionalExpanding flag suppresses the codeLines watcher
 * below so a load does not trigger a target-line recenter that would fight the
 * body's scroll anchoring.
 */
const loadMoreBelow = async () => {
  isDirectionalExpanding = true
  loadingDirection.value = 'below'
  try {
    await props.preview.expandBelow(SCROLL_LOAD_STEP)
    await nextTick()
  } finally {
    loadingDirection.value = null
    nextTick(() => {
      isDirectionalExpanding = false
    })
  }
}

/**
 * Pull in the next chunk above the slice. Only reached by scrolling to the very
 * top of a slice that has content above it — i.e. a line-annotated open, where
 * the window starts at the annotation rather than at line 1.
 */
const loadMoreAbove = async () => {
  isDirectionalExpanding = true
  loadingDirection.value = 'above'
  try {
    await props.preview.expandAbove(SCROLL_LOAD_STEP)
    await nextTick()
  } finally {
    loadingDirection.value = null
    nextTick(() => {
      isDirectionalExpanding = false
    })
  }
}

const scrollToTargetLine = () => {
  // The body component may not be mounted yet when this runs (e.g. a cache-hit
  // open flips visible/status/codeLines within the same flush, so the parent's
  // watchers fire before CodePreviewBody has mounted). Defer one tick so the
  // exposed scroll helper exists when invoked.
  nextTick(() => {
    // Guard with typeof: a media body has no target line, and a <script setup>
    // component without defineExpose still resolves to a truthy empty proxy.
    if (typeof bodyRef.value?.scrollToTargetLine === 'function') {
      bodyRef.value.scrollToTargetLine()
    }
  })
}

// Max-height for the card. Code slices are capped at 65vh/480px so the card
// stays compact; a target whose CONTENT is the page — media (the file itself)
// or a rendered HTML document (a full page, not a snippet) — is allowed to grow
// to the full placement box, which already accounts for the viewport.
const growsToAvailableHeight = computed(
  () => isMediaView.value || (isRenderedView.value && isHtmlView.value),
)
const handleCopy = () => {
  const code = props.preview.slicedCode.value?.code
  if (!code) return
  copyText(code, () => {
    copied.value = true
    setTimeout(() => {
      copied.value = false
    }, 1500)
  })
}

// Media bodies (image/video/audio/PDF) size themselves from the file's own
// intrinsic dimensions. Once loaded, re-measure the card so the placement clamp
// and drag bounds use the real height instead of the pre-load estimate.
const onMediaLoaded = () => {
  nextTick(() => clampCurrentPosition())
}

const handleEscape = () => {
  if (isSearchOpen.value) {
    closeSearch()
    return
  }
  const anchor = props.preview.target.value?.anchorEl
  props.preview.close()
  if (anchor && typeof anchor.focus === 'function' && document.body.contains(anchor)) {
    anchor.focus()
  }
}

// Outside-click dismissal for the desktop floating card. A click that lands
// anywhere outside the card closes it — but only while it is unpinned
// (transient). Pinned cards are explicitly dismissed (Esc / × / pin toggle),
// and the touch BottomSheet never uses this path (its own scrim handles
// dismissal). pointerdown is used so a drag that starts on the titlebar/meta
// row never races this check (the down target is already inside the card).
const onDocumentPointerDown = (e: PointerEvent) => {
  // A docked pane is a layout pane, not a dismissible popover: it must not
  // close on an outside click. Beyond being the wrong interaction, closing on
  // pointerdown here would unmount the pane mid-gesture — e.g. grabbing the
  // split divider would remove the divider from the DOM, and the browser would
  // then start a native drag on the file row revealed underneath.
  if (props.docked) return
  if (!props.preview.visible.value) return
  if (props.preview.mode.value === 'sheet') return
  if (props.preview.isPinned.value) return
  const card = cardRef.value
  if (!card) return
  const target = e.target as Node | null
  if (target && card.contains(target)) return
  // Caller-declared elements (e.g. file-manager rows) retarget the card in
  // place on click instead of dismissing it — leave them alone.
  const ignore = props.preview.outsideClickIgnoreSelector
  if (ignore && target instanceof Element && target.closest(ignore)) return
  props.preview.close()
}

// Reset custom dragged position when closing
watch(
  () => props.preview.visible.value,
  (vis) => {
    if (!vis) {
      // The dragged position resets on close, so the user-chosen size does too:
      // a preview of a different file should open at its natural size, not
      // inherit a box chosen for the previous one.
      resetCard()
    } else {
      if (props.preview.status.value === 'ready') {
        scrollToTargetLine()
      }
      nextTick(() => {
        syncPlacementWithCard()
      })
    }
  }
)

// When target changes, clear drag position if not pinned and re-sync placement
watch(
  () => props.preview.target.value,
  () => {
    if (props.preview.mode.value !== 'pinned') {
      dragX.value = null
      dragY.value = null
    }
    nextTick(() => {
      syncPlacementWithCard()
    })
  }
)

// Re-sync placement when code loads or context changes (card height changes)
watch(
  () => props.preview.status.value,
  (st) => {
    if (st === 'ready') {
      scrollToTargetLine()
      nextTick(() => {
        syncPlacementWithCard(true)
      })
    } else {
      nextTick(() => {
        syncPlacementWithCard()
      })
    }
  }
)

watch(
  codeLines,
  () => {
    if (isDirectionalExpanding) return
    if (props.preview.visible.value && props.preview.status.value === 'ready') {
      scrollToTargetLine()
    }
  }
)

watch(
  () => props.preview.contextExpansion.value,
  () => {
    nextTick(() => {
      syncPlacementWithCard()
    })
  }
)

// Dynamically observe cardRef with ResizeObserver whenever it mounts/unmounts
watch(
  () => cardRef.value,
  (newEl, oldEl) => {
    if (oldEl && resizeObserver) {
      resizeObserver.unobserve(oldEl)
    }
    if (newEl && resizeObserver) {
      resizeObserver.observe(newEl)
      nextTick(() => {
        syncPlacementWithCard()
      })
    }
  }
)

// Watch uiScale and window resize to maintain clamped position
watch(
  () => localConfig.uiScale,
  () => {
    nextTick(() => clampCurrentPosition())
  }
)

// Auto-close preview when switching global tab away from current document, or when active file changes
if (activeTab) {
  watch(
    () => activeTab.value,
    (newTab, oldTab) => {
      if (newTab !== oldTab && props.preview.visible.value) {
        if (props.preview.mode.value === 'sheet' || !props.preview.isPinned.value) {
          props.preview.close()
        }
      }
    }
  )
}

watch(
  () => store.state.currentFile?.path,
  (newPath, oldPath) => {
    if (newPath !== oldPath && props.preview.visible.value) {
      props.preview.close()
    }
  }
)

const onWindowResize = () => {
  clampCurrentPosition()
}

// Focus handling for F2 and Ctrl+F search shortcut
const onKeyDown = (e: KeyboardEvent) => {
  if (!props.preview.visible.value) return
  if (e.key === 'F2') {
    e.preventDefault()
    // The first action button now lives in the shared toolbar child; ask it to
    // focus rather than holding a ref into its template.
    floatingToolbarRef.value?.focusFirstAction?.()
  } else if ((e.ctrlKey || e.metaKey) && (e.key === 'f' || e.key === 'F')) {
    // App's handler runs on `document`, which bubbles before this `window`
    // listener, so it has already routed the key to the active pane's search
    // UI and called preventDefault. Acting again here opened BOTH the card's
    // inline bar and that drawer on one press — and because openSearch is now
    // idempotent, that doubled state no longer clears on a second press.
    if (e.defaultPrevented) return
    e.preventDefault()
    openSearch()
  }
}

onMounted(() => {
  window.addEventListener('resize', onWindowResize)
  window.addEventListener('keydown', onKeyDown)
  document.addEventListener('pointerdown', onDocumentPointerDown, true)

  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => {
      clampCurrentPosition()
    })
    if (cardRef.value) {
      resizeObserver.observe(cardRef.value)
    }
  }

  // Re-measure the sheet title when the header row or the title itself
  // changes size (resize, different file, etc.).
  if (typeof ResizeObserver !== 'undefined') {
    titleResizeObserver = new ResizeObserver(() => measureSheetTitle())
    nextTick(() => {
      const header = sheetTitleRef.value?.parentElement
      if (header) titleResizeObserver?.observe(header)
      measureSheetTitle()
    })
  }
})

onBeforeUnmount(() => {
  resetCard()
  if (pathCopiedTimer) {
    clearTimeout(pathCopiedTimer)
    pathCopiedTimer = null
  }
  window.removeEventListener('resize', onWindowResize)
  window.removeEventListener('keydown', onKeyDown)
  document.removeEventListener('pointerdown', onDocumentPointerDown, true)
  if (resizeObserver) {
    resizeObserver.disconnect()
    resizeObserver = null
  }
  if (titleResizeObserver) {
    titleResizeObserver.disconnect()
    titleResizeObserver = null
  }
})
</script>

<style scoped>
.code-preview-sheet-body {
  display: flex;
  flex-direction: column;
  height: 100%;
  max-height: 82dvh;
  overflow: hidden;
}

/* Sheet header keeps a touch-friendlier height than the compact default so the
   copy-path / search / wrap buttons in .bs-header-actions stay easy to hit. */
:deep(.code-preview-sheet .bs-header) {
  min-height: calc(44 * var(--dp));
}
</style>
