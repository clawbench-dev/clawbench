<template>
  <div v-if="files.length > 0" class="chat-files">
    <!-- Quoted-snippet cards (shared component — same card as the input chip).
         Clicking emits the same file-tag-click the parent already routes; the
         parent branches on kind==='quote' to open the detail drawer instead of
         a file. -->
    <QuoteCard
      v-for="(raw, idx) in quoteFiles"
      :key="'quote-' + idx"
      :quote="fromFileEntry(normalizeFileEntry(raw))"
      @click="$emit('file-tag-click', normalizeFileEntry(raw))"
    />

    <!-- External URL attachment (a forge issue/PR reference from "Analyze with
         AI"). Rendered as a real link so it stays clickable after a reload;
         the label comes from path (owner/repo#123), the target from url. -->
    <a v-for="(raw, idx) in urlFiles" :key="'url-' + idx"
      class="chat-file-attachment attachment-ref attachment-url"
      :href="safeHref(raw)"
      :class="{ 'attachment-url-inert': !isSafeExternalUrl(normalizeFileEntry(raw).url) }"
      target="_blank"
      rel="noopener noreferrer"
      :title="urlLabel(raw)">
      <LinkIcon :size="14" :stroke-width="1.5" class="attachment-quote-icon" />
      <span class="attachment-filename">{{ urlLabel(raw) }}</span>
    </a>

    <!-- Item dragged out of a hosted app: ONE card with its picture (first only)
         beside its title. Clicking it opens nothing — the item lives in the app,
         not on disk, so the card is a record of what was sent, not a link. -->
    <span v-for="(item, idx) in itemFiles" :key="'item-' + idx"
      class="chat-file-attachment attachment-ref attachment-item"
      :class="{ 'attachment-item-linked': !!item.appId }"
      :title="item.text || item.title || ''"
      @click="onItemClick(item)">
      <img v-if="item.images?.length"
        class="attachment-thumb-img attachment-item-thumb"
        :src="thumbUrl(item.images[0])" loading="lazy"
        @error="onThumbError(item.images[0])" />
      <ListChecks v-else :size="20" class="attachment-file-icon attachment-item-icon" />
      <span class="attachment-item-text">
        <span class="attachment-item-title">{{ item.title || item.text }}</span>
        <span v-if="item.subtitle" class="attachment-item-sub">{{ item.subtitle }}</span>
      </span>
    </span>

    <span v-for="(raw, idx) in fileFiles" :key="idx"
      class="chat-file-attachment"
      :class="[isUploadPath(normalizeFileEntry(raw).path) ? 'attachment-upload' : 'attachment-ref', { 'attachment-image-only': showsThumb(raw) }]"
      @click="$emit('file-tag-click', normalizeFileEntry(raw))"
      :title="t('chat.attach.openFile')">
      <template v-if="normalizeFileEntry(raw).startLine !== undefined">
        <MessageSquare :size="14" :stroke-width="1.5" class="attachment-quote-icon" />
        <span class="attachment-filename">{{ getFileName(normalizeFileEntry(raw).path) }}<span class="attachment-range">{{ rangeLabel(normalizeFileEntry(raw)) }}</span></span>
      </template>
      <template v-else>
        <img v-if="showsThumb(raw)"
          class="attachment-thumb-img"
          :src="thumbUrl(normalizeFileEntry(raw).path)" loading="lazy"
          @error="onThumbError(normalizeFileEntry(raw).path)" />
        <!-- Icon + filename fallback: non-images AND images the backend cannot
             thumbnail (SVG/WebP/BMP/… or a failed thumb request) render as a
             file card, never a blank square. -->
        <FileIcon v-if="!showsThumb(raw)" :path="normalizeFileEntry(raw).path" :is-dir="normalizeFileEntry(raw).isDir" :size="22" class="attachment-file-icon" />
        <span v-if="!showsThumb(raw)" class="attachment-filename">{{ getFileName(normalizeFileEntry(raw).path) }}</span>
      </template>
    </span>
  </div>
</template>

<script setup>
import { ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { baseName } from '@/utils/path.ts'
import { normalizeFileEntry, isUploadPath, isImageFile, isUrlEntry, isQuoteEntry, isItemEntry, isSafeExternalUrl } from '@/utils/fileAttachmentUtils.ts'
import { fromFileEntry } from '@/utils/quoteItem.ts'
import { isThumbableExt } from '@/utils/fileManager.ts'
import { buildPathThumbUrl } from '@/utils/fileIcon.ts'
import FileIcon from '@/components/common/FileIcon.vue'
import QuoteCard from '@/components/chat/QuoteCard.vue'
import { ListChecks, MessageSquare, Link as LinkIcon } from 'lucide-vue-next'

const { t } = useI18n()

const props = defineProps({
  files: { type: Array, required: true },
})
// Bound to a name because the item card's click handler emits from SCRIPT, not
// from the template. It used to be a bare call, so `emit` was undefined inside
// `onItemClick` and clicking a sent item card threw instead of opening the app.
const emit = defineEmits(['file-tag-click'])

// URL entries must not go through the file-card branch: their path is a label,
// not a filesystem path, so a thumbnail/preview click would be meaningless.
// Quotes are likewise not files, and render through the shared QuoteCard.
const urlFiles = computed(() => (props.files ?? []).filter(f => isUrlEntry(normalizeFileEntry(f))))
const quoteFiles = computed(() => (props.files ?? []).filter(f => isQuoteEntry(normalizeFileEntry(f))))
// Items have no path, so the file-card branch below would render an empty pill
// and a click would try to open "".
const itemFiles = computed(() => (props.files ?? []).map(f => normalizeFileEntry(f)).filter(f => isItemEntry(f)))

/**
 * Clicking a sent item card reopens the app it came from.
 *
 * Routed through the same `file-tag-click` the other cards emit so the parent
 * keeps one handler; the parent branches on kind. No appId (an item persisted
 * before that field existed) means no link — the card stays plain content.
 */
function onItemClick(item) {
  if (!item || !item.appId) return
  emit('file-tag-click', item)
}
const fileFiles = computed(() => (props.files ?? []).filter(f => {
  const e = normalizeFileEntry(f)
  return !isUrlEntry(e) && !isQuoteEntry(e) && !isItemEntry(e)
}))

/** Chip text: the stored label, falling back to the address itself. */
function urlLabel(raw) {
  const e = normalizeFileEntry(raw)
  return e.path || e.url || ''
}

/** href for a URL entry, or undefined when the scheme is not http(s). */
function safeHref(raw) {
  const url = normalizeFileEntry(raw).url
  return isSafeExternalUrl(url) ? url : undefined
}

function getFileName(path) {
  return baseName(path)
}

function rangeLabel(f) {
  if (f.endLine === undefined || f.endLine === f.startLine) return `:${f.startLine}`
  return `:${f.startLine}-${f.endLine}`
}

/**
 * A card shows the square thumbnail only when the backend can serve one and it
 * has not failed to load. Everything else (non-images, image formats without a
 * backend thumbnail like SVG/WebP/BMP, and failed thumb loads) falls back to the
 * icon + filename file card.
 */
function showsThumb(raw) {
  const path = normalizeFileEntry(raw).path
  return isImageFile(path) && isThumbableExt(path) && !thumbErrors.value.has(path)
}

const thumbUrl = buildPathThumbUrl

// Track thumbnail load errors — must replace Set to trigger Vue reactivity
const thumbErrors = ref(new Set())
function onThumbError(path) {
  const next = new Set(thumbErrors.value)
  next.add(path)
  thumbErrors.value = next
}

// Clear thumb errors when files are removed
watch(() => props.files.length, (len) => {
  if (len === 0 && thumbErrors.value.size > 0) {
    thumbErrors.value = new Set()
  }
})
</script>

<style scoped>
.chat-files {
  display: flex;
  flex-wrap: nowrap;
  overflow-x: auto;
  gap: var(--space-3);
  margin: var(--space-2) 0;
  scrollbar-width: none;
  -webkit-overflow-scrolling: touch;
}

.chat-files::-webkit-scrollbar {
  display: none;
}

/* `.chat-file-attachment` / `.attachment-file-icon` / `.attachment-filename` /
   `.attachment-image-only` / `.attachment-thumb-img` are the shared attachment
   card primitive — their single declaration lives in the GLOBAL stylesheet
   (`css/components.css`, loaded by index.html). A scoped copy would compile to
   `.cls[data-v-x]` and out-rank the global one, which is how the three chat
   surfaces drifted apart in the first place (this one had drifted to
   `--space-5` with no right gutter). Only this strip's own modifiers stay. */

/* Sent bubble: nothing here ever draws a "×", so the right gutter the shared
   base reserves for it is dropped — otherwise it reads as an unexplained gap
   at the card's right (same correction the composer strip's read-only mode
   makes). Image-only tiles are excluded: they are a fixed 40dp square whose
   thumbnail must fill it edge to edge. Item cards keep their own padding. */
.chat-files .chat-file-attachment:not(.attachment-image-only):not(.attachment-item) {
  padding-right: var(--space-4);
}

/* Item card: picture slot + two text lines. Carries `attachment-ref` like the
   other cards, so it gets the same translucent chip surface on a bubble and
   reads as an attachment rather than as a new kind of bubble content. */
.chat-file-attachment.attachment-item {
  height: calc(44 * var(--dp));
  padding: 0 var(--space-3);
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
  flex-shrink: 0;
  opacity: 0.9;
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
  opacity: 0.8;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* `.chat-file-attachment` / `.attachment-file-icon` / `.attachment-filename` /
   `.attachment-image-only` / `.attachment-thumb-img` are the shared attachment
   card primitive — their single declaration is in the GLOBAL sheet
   (`css/components.css`). A scoped copy would compile to `.cls[data-v-x]` and
   out-rank it, which is how the three chat surfaces drifted apart (this one
   had drifted to `--space-5`). Only the bubble-side modifiers stay. */

.attachment-upload,
.attachment-ref {
  background: rgba(255, 255, 255, 0.15);
  border: 1px solid rgba(255, 255, 255, 0.35);
}

/* External URL chip: reads as a link (accent text + underline on hover). */
.attachment-url {
  color: var(--accent-color, #0066cc);
}
.attachment-url .attachment-filename {
  text-decoration: none;
}
@media (hover: hover) {
  .attachment-url:hover .attachment-filename {
    text-decoration: underline;
  }
}
/* A URL with a non-http(s) scheme renders inert rather than as a live link. */
.attachment-url-inert {
  color: var(--text-muted, #8b8b8b);
  cursor: default;
}
</style>
