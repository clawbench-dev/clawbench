<template>
  <div
    class="chat-attachment-tags"
    :class="{ 'is-readonly': readonly, 'is-not-clickable': notClickable }"
    @wheel="onHorizontalWheel"
  >
    <!-- Whole-batch terminate, shown while the picker's sequential upload is
         still running.
         Two entry points share one implementation: the drawer's banner (while
         the sheet stays open for the pick) and this pill (the only one left
         once the sheet is dismissed mid-upload). Per-card "×" is NOT a
         substitute — it aborts one file and the loop moves on to the next. -->
    <button v-if="hasUploadingPending"
      class="chat-attachment-terminate"
      type="button"
      :title="t('chat.attach.terminateUpload')"
      :aria-label="t('chat.attach.terminateUpload')"
      @click.stop="handleTerminateUpload">
      <Square :size="12" />
      <span class="attachment-terminate-label">{{ t('chat.attach.terminateUpload') }}</span>
    </button>

    <!-- Uploading pending file cards (instant local Blob thumbnail & upload progress) -->
    <template v-for="(pf, idx) in pendingFiles" :key="'pending-' + idx">
      <span v-if="pf.uploading"
        class="chat-file-attachment attachment-pending"
        :class="{ 'attachment-image-only': pf.isImage && pf.previewUrl }">
        <img v-if="pf.isImage && pf.previewUrl"
          class="attachment-thumb-img attachment-uploading-img"
          :src="pf.previewUrl" />
        <FileIcon v-else :path="pf.path || 'file'" :size="22" class="attachment-file-icon" />
        <div class="attachment-upload-overlay">
          <LoadingIndicator class="attachment-spinner" size="sm" inline />
          <span class="attachment-progress-text">{{ pf.progress }}%</span>
        </div>
        <button v-if="!readonly" class="attachment-close-btn" @click.stop="$emit('remove-pending', idx)" :title="t('common.remove')">×</button>
      </span>
    </template>

    <!-- Items dragged out of a hosted app: ONE card carrying the item's title
         (and its picture, when it has one) — the text and the pictures are the
         same piece of content, so they must not split into a picture card plus
         a text card. Only the FIRST picture is shown: the card is one row tall.
         Not clickable: there is no file behind it to open. -->
    <span v-for="(item, idx) in itemEntries" :key="'item-' + idx"
      class="chat-file-attachment attachment-ref attachment-item"
      :class="{ 'attachment-item-linked': isItemLinkable(item) }"
      :title="itemTitle(item)"
      @click="onItemCardClick(item)">
      <img v-if="item.images?.length"
        class="attachment-thumb-img attachment-item-thumb"
        :src="thumbUrl(item.images[0])" loading="lazy"
        @error="onThumbError(item.images[0])" />
      <ListChecks v-else :size="20" class="attachment-file-icon attachment-item-icon" />
      <span class="attachment-item-text">
        <span class="attachment-item-title">{{ item.title || item.text }}</span>
        <span v-if="item.subtitle" class="attachment-item-sub">{{ item.subtitle }}</span>
      </span>
      <button v-if="!readonly" class="attachment-close-btn" @click.stop="$emit('remove', item)" :title="t('common.remove')">×</button>
    </span>

    <!-- External URL attachment (e.g. a GitHub issue / PR reference). Rendered
         as a link chip; clicking opens the address instead of a file preview. -->
    <a v-for="fileEntry in urlEntries"
      :key="'url-' + fileEntry.url"
      class="chat-file-attachment attachment-ref attachment-url"
      :class="{ 'attachment-url-inert': !isSafeExternalUrl(fileEntry.url) }"
      :href="isSafeExternalUrl(fileEntry.url) ? fileEntry.url : undefined"
      target="_blank"
      rel="noopener noreferrer"
      :title="fileEntry.url">
      <LinkIcon :size="16" class="attachment-file-icon" />
      <span class="attachment-filename">{{ fileEntry.path || fileEntry.url }}</span>
      <button v-if="!readonly" class="attachment-close-btn" @click.stop.prevent="$emit('remove', fileEntry)" :title="t('common.remove')">×</button>
    </a>

    <!-- Attached file reference cards -->
    <span v-for="fileEntry in fileEntries" :key="'att-' + entryKey(fileEntry)"
      class="chat-file-attachment attachment-ref"
      :class="{ 'attachment-image-only': showsThumb(fileEntry) }"
      @click="onFileCardClick(fileEntry)"
      @mouseenter="onPreviewEnter(fileEntry, $event)"
      @mouseleave="hidePreview"
      :title="cardTitle(fileEntry)">
      <img v-if="showsThumb(fileEntry)"
        class="attachment-thumb-img"
        :src="thumbUrlFor(fileEntry)" loading="lazy" @error="onThumbError(fileEntry.path)" />
      <!-- Icon + filename fallback: non-images AND images the backend cannot
           thumbnail (SVG/WebP/BMP/… or a failed thumb request) render as a
           file card, never a blank pill. -->
      <FileIcon v-if="!showsThumb(fileEntry)" :path="fileEntry.path" :is-dir="fileEntry.isDir" :size="22" class="attachment-file-icon" />
      <span v-if="!showsThumb(fileEntry)" class="attachment-filename">
        {{ getFileName(fileEntry.path) }}<template v-if="fileEntry.startLine !== undefined"><span class="attachment-range">{{ lineRangeLabel(fileEntry) }}</span></template>
      </span>
      <button v-if="!readonly" class="attachment-close-btn" @click.stop="$emit('remove', fileEntry)" :title="t('common.remove')">×</button>
    </span>

    <!-- Hover preview of an image card (composer only, desktop pointers only).
         Teleported: the strip scrolls horizontally, so a popup drawn inside it
         would be clipped by `overflow-x: auto`. Purely visual — it takes no
         pointer events, so it can never keep itself open. -->
    <Teleport to="body">
      <div v-if="preview.visible"
        ref="previewEl"
        class="attachment-hover-preview"
        :style="previewStyle"
        aria-hidden="true">
        <img :src="preview.src" alt="" @load="placePreview" @error="hidePreview" />
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { buildPathThumbUrl } from '@/utils/fileIcon'
import FileIcon from '@/components/common/FileIcon.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { isThumbableExt } from '@/utils/fileManager'
import { isImageFile, isUrlEntry, isQuoteEntry, isItemEntry, isSafeExternalUrl, type FileEntry } from '@/utils/fileAttachmentUtils'
import { Link as LinkIcon, ListChecks, Square } from 'lucide-vue-next'
import { baseName } from '@/utils/path'
import { onHorizontalWheel } from '@/utils/horizontalWheelScroll'
import { useFileUpload, type PendingFile } from '@/composables/useFileUpload'

const props = withDefaults(defineProps<{
  files?: FileEntry[]
  pendingFiles?: PendingFile[]
  /**
   * Render the cards without their remove buttons and without the space
   * reserved for one. Used by surfaces that only DISPLAY attachments (the
   * queued-message row); removal there is a separate action on the row.
   */
  readonly?: boolean
  /**
   * Whether a file card opens the file (`file-click`). Default true.
   *
   * Distinct from `readonly`, which removes the "×" as well: the queued-message
   * edit sheet keeps removal (its own action) but has nothing to open — a card
   * there emitted `file-click` into the void while still showing the hand
   * cursor and the "open file" tooltip, i.e. it read as a broken control.
   * Passing false here drops the handler, the tooltip's promise and the pointer
   * affordance, and leaves the card otherwise identical.
   */
  clickable?: boolean
  /**
   * Show a small image preview above a card while the pointer rests on it.
   *
   * Opted into by the composer only. The display-only strips (queued row,
   * picker footer) leave it off: there the card is a summary, not a place the
   * user is about to send from. Desktop pointers only — see `hoverCapable`.
   */
  previewOnHover?: boolean
}>(), {
  files: () => [],
  pendingFiles: () => [],
  readonly: false,
  clickable: true,
  previewOnHover: false,
})

const emit = defineEmits<{
  'file-click': [entry: FileEntry]
  'remove': [entry: FileEntry]
  'remove-pending': [index: number]
}>()

const { t } = useI18n()
const thumbUrl = buildPathThumbUrl
const { terminateChatUploadBatch, pendingFiles: uploadPendingFiles } = useFileUpload()

/**
 * Local blob previews for the files this session just uploaded.
 *
 * A finished upload keeps its pending entry (the drawer's watcher retains it
 * while the path is attached, which is what makes the input strip able to drop
 * the row later) together with the local Blob it was previewed from. The
 * committed card would otherwise switch to a server thumbnail that still has to
 * be fetched — leaving an empty tile in exactly the spot where a picture was a
 * frame earlier, which reads as "the image vanished", i.e. the reported #629
 * symptom. Reusing the blob makes the hand-off seamless; it is revoked together
 * with the entry, so the two lifetimes stay aligned.
 */
const localPreviews = computed(() => {
  const map = new Map<string, string>()
  for (const f of uploadPendingFiles.value) {
    if (f.path && f.previewUrl && !f.uploading) map.set(f.path, f.previewUrl)
  }
  return map
})

/** Thumbnail source for a committed card: the local blob while we still hold one. */
function thumbUrlFor(entry: FileEntry): string {
  return localPreviews.value.get(entry.path) ?? thumbUrl(entry.path)
}

/** True while the picker's sequential upload still has a file in flight. */
const hasUploadingPending = computed(() => (props.pendingFiles ?? []).some(f => f.uploading))

/**
 * Abort the WHOLE upload batch.
 *
 * Handled here rather than in the parent: `terminateChatUploadBatch` is the one
 * implementation of "stop the batch, abort the transfer, detach the files that
 * already finished", and it also removes the cards this component renders. The
 * same call backs the drawer's banner button, so the two entry points cannot
 * drift on whether finished files are detached.
 *
 * The per-card "×" next to each file is deliberately a different action: it
 * aborts only that file and the sequential loop continues with the next one.
 */
function handleTerminateUpload() {
  terminateChatUploadBatch()
}

// URL attachments render as links; local entries render as file cards. Keeping
// them in separate lists avoids branching inside the file-card markup.
// Quotes are excluded entirely: they carry no path, so a file card would render
// as an empty pill. They have their own card (QuoteCard).
const urlEntries = computed(() => (props.files ?? []).filter(f => isUrlEntry(f)))
// Items get their own card: their path is empty, so the file-card branch would
// render an empty pill (and a click would try to open "").
const itemEntries = computed(() => (props.files ?? []).filter(f => isItemEntry(f)))
const fileEntries = computed(() => (props.files ?? []).filter(f => !isUrlEntry(f) && !isQuoteEntry(f) && !isItemEntry(f)))

/** Tooltip for an item card: the item's full text, falling back to its title. */
function itemTitle(item: FileEntry): string {
  return item.text || item.title || ''
}

/**
 * Whether clicking this item card opens anything.
 *
 * Only items that name their source app are links. The id is stamped by the
 * platform, so an item staged before that field existed (or one the platform
 * could not attribute) renders as plain content instead of a link that would
 * do nothing — a card that looks clickable and is not reads as broken.
 */
function isItemLinkable(item: FileEntry): boolean {
  return !notClickable.value && !!item.appId
}

/**
 * Open the app the item came from.
 *
 * Emits the same `file-click` the other cards use, so the composer keeps ONE
 * click path; the parent branches on kind. An item is not a file — there is
 * nothing on disk to open — so this is the only meaningful action for it.
 */
function onItemCardClick(item: FileEntry): void {
  if (!isItemLinkable(item)) return
  emit('file-click', item)
}

/** Composite key so distinct line-range references of one file stay separate. */
function entryKey(entry: FileEntry): string {
  return `${entry.path}|${entry.startLine ?? 0}|${entry.endLine ?? 0}`
}

/**
 * Whether a card can open anything.
 *
 * `readonly` implies it: a display-only strip (the queued ROW) has nothing to
 * open either, so it must not keep a click handler that emits into the void
 * just because it did not also pass `clickable: false`.
 */
const notClickable = computed(() => !props.clickable || props.readonly)

/**
 * Open the file behind a card — only when this surface can actually open one.
 *
 * A `clickable: false` surface (the queued-message edit sheet) has no viewer to
 * route to, so the click must be a no-op rather than an event nobody listens
 * for. The cursor/tooltip are suppressed in the template + CSS for the same
 * reason: the card must not advertise an action it cannot perform.
 */
function onFileCardClick(entry: FileEntry): void {
  if (notClickable.value) return
  emit('file-click', entry)
}

/**
 * Tooltip for a file card. While clickable it names the ACTION; otherwise it
 * falls back to the file name, which is the only information an image-only
 * card would otherwise hide (it renders no filename label).
 */
function cardTitle(entry: FileEntry): string | undefined {
  if (!notClickable.value) return t('chat.attach.openFile')
  return getFileName(entry.path) || undefined
}

/** "N" for a single line or "N-M" for a range. */
function lineRangeLabel(entry: FileEntry): string {
  if (entry.startLine === undefined) return ''
  if (entry.endLine === undefined || entry.endLine === entry.startLine) return `:${entry.startLine}`
  return `:${entry.startLine}-${entry.endLine}`
}

const thumbErrors = ref(new Set<string>())
function onThumbError(path: string) {
  const next = new Set(thumbErrors.value)
  next.add(path)
  thumbErrors.value = next
}

function getFileName(path: string) {
  return path ? baseName(path) : ''
}

/**
 * A card shows the square thumbnail only when the backend can serve one and it
 * has not failed to load. Everything else (non-images, image formats without a
 * backend thumbnail like SVG/WebP/BMP, and failed thumb loads) falls back to the
 * icon + filename file card.
 */
function showsThumb(entry: FileEntry): boolean {
  return isImageFile(entry.path) && isThumbableExt(entry.path) && !thumbErrors.value.has(entry.path)
}

// ── Hover preview ───────────────────────────────────────────────────────────
/**
 * A glance at the image behind a card, shown while the pointer rests on it.
 *
 * Deliberately not the shared Lightbox: that is a full-screen viewer with
 * zoom/navigation/download, while this only answers "which picture is this?".
 * It takes no pointer events and closes the moment the pointer leaves, so it
 * can never become a surface the user has to dismiss.
 *
 * Composer-only (`previewOnHover`) and desktop-pointer-only (`hoverCapable`).
 */
const PREVIEW_THUMB_WIDTH = 800 // 2× the widest CSS box, for hi-DPI screens
const PREVIEW_DELAY = 120
const PREVIEW_GAP = 8

const previewEl = ref<HTMLElement | null>(null)
const preview = ref<{ visible: boolean; src: string }>({ visible: false, src: '' })
const previewStyle = ref<Record<string, string>>({})

/** Card geometry captured on entry; placement re-runs once the image measures. */
let anchorX = 0
let anchorTop = 0
let previewTimer: ReturnType<typeof setTimeout> | null = null

/**
 * Desktop pointer only. `(hover: hover)` alone is not enough — touch devices
 * report it as well, and the popup would then flash on every tap.
 */
const hoverCapable = typeof window !== 'undefined'
  && typeof window.matchMedia === 'function'
  && window.matchMedia('(hover: hover) and (pointer: fine)').matches

function clearPreviewTimer() {
  if (previewTimer) { clearTimeout(previewTimer); previewTimer = null }
}

/**
 * Place the popup above the card, centred on it and clamped to the viewport.
 * Runs after render, so the clamp uses the measured width of the image that
 * just loaded rather than an assumed maximum.
 */
function placePreview() {
  const el = previewEl.value
  if (!el) return
  const half = el.offsetWidth / 2
  const minLeft = half + PREVIEW_GAP
  const maxLeft = Math.max(minLeft, window.innerWidth - half - PREVIEW_GAP)
  previewStyle.value = {
    left: `${Math.round(Math.min(Math.max(anchorX, minLeft), maxLeft))}px`,
    bottom: `${Math.round(window.innerHeight - anchorTop + PREVIEW_GAP)}px`,
  }
}

function onPreviewEnter(entry: FileEntry, event: MouseEvent) {
  if (!props.previewOnHover || !hoverCapable || !showsThumb(entry)) return
  const card = event.currentTarget as HTMLElement | null
  if (!card) return
  clearPreviewTimer()
  const rect = card.getBoundingClientRect()
  anchorX = rect.left + rect.width / 2
  anchorTop = rect.top
  // The local blob is the picture the user just picked — use it before the
  // server thumbnail round-trip (same hand-off as the card's own tile).
  const src = localPreviews.value.get(entry.path) ?? buildPathThumbUrl(entry.path, PREVIEW_THUMB_WIDTH)
  previewTimer = setTimeout(() => {
    previewTimer = null
    preview.value = { visible: true, src }
    // Any scroll (the strip itself or the page) moves the card out from under
    // the popup; closing is cheaper and calmer than chasing it.
    document.addEventListener('scroll', hidePreview, true)
    void nextTick(placePreview)
  }, PREVIEW_DELAY)
}

/** Close immediately: pointer leave, scroll, removal, unmount. */
function hidePreview() {
  clearPreviewTimer()
  document.removeEventListener('scroll', hidePreview, true)
  if (!preview.value.visible) return
  preview.value = { visible: false, src: '' }
  previewStyle.value = {}
}

onBeforeUnmount(() => {
  clearPreviewTimer()
  document.removeEventListener('scroll', hidePreview, true)
})

// Clear thumb errors when files list empties
watch(() => props.files, (files) => {
  hidePreview()
  if (files.length === 0 && thumbErrors.value.size > 0) {
    thumbErrors.value = new Set()
  }
})
</script>

<style>
.chat-attachment-tags {
  display: flex;
  flex-wrap: nowrap;
  overflow-x: auto;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-3);
  scrollbar-width: none;
  -webkit-overflow-scrolling: touch;
}

.chat-attachment-tags::-webkit-scrollbar {
  display: none;
}

/* `.chat-file-attachment` / `.attachment-file-icon` / `.attachment-filename` /
   `.attachment-image-only` / `.attachment-thumb-img` are the shared attachment
   card primitive — their single declaration lives in the GLOBAL stylesheet
   (`css/components.css`, loaded by index.html). Declaring them here as a scoped
   rule would compile to `.cls[data-v-x]` and out-rank the global one, which is
   how the three chat surfaces drifted apart in the first place. Only the
   modifiers and pieces unique to this strip stay below. */

/* Item card (dragged out of a hosted app): picture slot + title/subtitle.
   Taller than a file pill because it carries TWO lines of text: the title is
   what the user recognises, the subtitle says where it came from. Only the
   first picture is rendered (a card is one row); the rest still travel with the
   entry, which is what makes "several pictures" honest rather than a lie. */
.chat-file-attachment.attachment-item {
  height: calc(44 * var(--dp));
  /* Right gutter matches the file pills: the "×" is absolutely positioned in
     it, so without the reservation it would sit on top of the title. */
  padding: 0 calc(24 * var(--dp)) 0 var(--space-3);
  gap: var(--space-3);
  max-width: calc(220 * var(--dp));
}

/* Two classes on purpose: the shared `.attachment-thumb-img` rule (now in the
   global sheet, `css/components.css`) is `width/height: 100%` and comes LATER
   in the cascade (global sheet before scoped styles), so a single-class selector
   here would lose the tie and the picture would fill the whole card. Higher
   specificity wins regardless of order. */
.attachment-thumb-img.attachment-item-thumb {
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
  border-radius: var(--radius-sm);
  object-fit: cover;
  flex-shrink: 0;
}

.attachment-item-linked {
  cursor: pointer;
}
@media (hover: hover) {
  .attachment-item-linked:hover {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 18%, transparent);
  }
}

.attachment-item-icon {
  color: var(--accent-color, #0066cc);
}

.attachment-item-text {
  display: flex;
  flex-direction: column;
  gap: calc(1 * var(--dp));
  min-width: 0;
}

.attachment-item-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.attachment-item-sub {
  font-size: var(--font-size-2xs);
  opacity: 0.72;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Display-only surfaces reserve no space for a "×" they do not draw. This
   selector is one class deeper than the general `is-readonly` rule above so the
   item card keeps its own symmetric padding. */
.chat-attachment-tags.is-readonly .chat-file-attachment.attachment-item {
  padding-right: var(--space-3);
}

/* `.attachment-filename` / `.attachment-image-only` / `.attachment-thumb-img`
   are the shared card primitive — their single declaration is in the GLOBAL
   sheet (`css/components.css`). A scoped copy would compile to
   `.cls[data-v-x]` and out-rank it, which is how the three chat surfaces
   drifted apart in the first place. Only the strip-specific modifiers stay. */

.attachment-close-btn {
  position: absolute;
  top: calc(4 * var(--dp));
  right: calc(4 * var(--dp));
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  border-radius: 50%;
  border: none;
  background: rgba(0, 0, 0, 0.5);
  color: #fff;
  font-size: var(--font-size-2xs);
  line-height: 1;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base);
  z-index: 1;
}

@media (hover: hover) {
  .attachment-close-btn:hover {
    background: var(--color-red);
  }
}

.chat-attachment-tags .attachment-ref {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 20%, transparent);
  color: var(--accent-color, #0066cc);
}

/* Read-only surfaces (queued rows): no × means no need for the space reserved
   for it, which otherwise reads as an unexplained gap at the card's right.
   Image-only cards are EXCLUDED on purpose: they are a fixed 40dp square whose
   thumbnail must fill it edge to edge. This selector is three classes deep, so
   without the :not() it outranks `.chat-file-attachment.attachment-image-only`
   (two classes) and re-introduces a right padding — the thumbnail then renders
   narrower than its tile and looks off-centre. */
.chat-attachment-tags.is-readonly .chat-file-attachment:not(.attachment-image-only) {
  padding-right: var(--space-4);
}

/* Surfaces with no click handler behind the cards must not advertise
   interactivity: a hand cursor over a card that does nothing reads as a broken
   control. Two ways to get there — `is-readonly` (display only, no "×") and
   `is-not-clickable` (removable but nothing to open, the queued-message edit
   sheet). URL chips are EXCLUDED — those are real links and keep both the
   pointer and the hover. */
.chat-attachment-tags.is-readonly .chat-file-attachment:not(.attachment-url),
.chat-attachment-tags.is-not-clickable .chat-file-attachment:not(.attachment-url) {
  cursor: default;
}

.chat-attachment-tags .attachment-ref .attachment-filename {
  color: var(--accent-color, #0066cc);
}

@media (hover: hover) {
  /* Hover tint is a click affordance too, so it is gated on the card actually
     being clickable rather than overridden back to its resting colour. */
  .chat-attachment-tags:not(.is-readonly):not(.is-not-clickable) .attachment-ref:hover {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 18%, transparent);
  }
}

.chat-attachment-tags .attachment-pending {
  background: var(--bg-tertiary, #f3f4f6);
  border: 1px dashed var(--border-color, #d1d5db);
  color: var(--text-secondary, #4b5563);
}

.attachment-upload-overlay {
  position: absolute;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-1);
  border-radius: inherit;
  z-index: 1;
}

/* Upload spinner on the dark overlay → keep the arc white */
.attachment-upload-overlay .attachment-spinner {
  --li-color: #fff;
}

.attachment-progress-text {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: #ffffff;
  line-height: 1;
}

/* Whole-batch terminate pill. Sits first in the strip (the upload it aborts is
   what the following cards are), and uses the danger tint so it does not read
   as another attachment card. */
.chat-attachment-terminate {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  height: calc(40 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color, #d1d5db);
  border-radius: var(--radius-lg);
  background: var(--bg-tertiary, #f3f4f6);
  color: var(--color-red, #dc2626);
  font-size: var(--font-size-sm);
  cursor: pointer;
  box-sizing: border-box;
  transition: background var(--duration-base);
}

@media (hover: hover) {
  .chat-attachment-terminate:hover {
    background: color-mix(in srgb, var(--color-red, #dc2626) 10%, var(--bg-tertiary, #f3f4f6));
  }
}

/* Square thumbnails make the strip narrow; keep the label so the control is
   self-explanatory, but let it shrink first. */
.attachment-terminate-label {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* A URL whose scheme is not http(s) renders inert: the backend rejects these
   now, but a pre-existing row could still carry one. */
.attachment-url-inert {
  color: var(--text-muted, #8b8b8b);
  cursor: default;
}

/* Hover preview (desktop only, opted in by the composer). Rendered in <body>
   via Teleport: the strip scrolls horizontally, so anything drawn inside it
   would be clipped at the edges. No pointer events — the pointer must keep
   belonging to the card, otherwise the popup would hold itself open. */
.attachment-hover-preview {
  position: fixed;
  z-index: var(--z-popover, 9999);
  transform: translateX(-50%);
  box-sizing: border-box;
  max-width: min(calc(320 * var(--dp)), calc(100vw - calc(16 * var(--dp))));
  padding: calc(3 * var(--dp));
  background: var(--bg-primary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  box-shadow: 0 calc(4 * var(--dp)) calc(16 * var(--dp)) rgba(0, 0, 0, 0.18);
  pointer-events: none;
  overflow: hidden;
}

.attachment-hover-preview img {
  display: block;
  max-width: 100%;
  max-height: min(calc(240 * var(--dp)), 45vh);
  width: auto;
  height: auto;
  border-radius: calc(var(--radius-md) - calc(2 * var(--dp)));
}
</style>
