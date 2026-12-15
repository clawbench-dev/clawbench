<template>
  <div class="archive-preview-body">
    <div class="archive-preview-split">
      <!-- Entry list -->
      <div class="archive-preview-list">
        <div class="archive-preview-toolbar">
          <button
            type="button"
            class="archive-extract-btn"
            :disabled="extracting || loading || !!errorKey || !entries.length"
            :title="t('file.archivePreview.extractHint')"
            @click="extractAll"
          >
            <FolderOutput :size="13" />
            <span>{{ extracting ? t('file.archivePreview.extracting') : t('file.archivePreview.extract') }}</span>
          </button>
        </div>
        <div class="archive-preview-list-scroll">
          <div v-if="loading" class="archive-preview-skeleton">
            <PanelSkeleton variant="list" :rows="8" :meta="false" :label="t('common.loading')" />
          </div>
          <EmptyState
            v-else-if="errorKey"
            :icon="AlertTriangle"
            :title="t(errorKey)"
            :fill="true"
          />
          <EmptyState
            v-else-if="!entries.length"
            :icon="Archive"
            :title="t('file.archivePreview.empty')"
            :fill="true"
          />
          <template v-else>
            <div v-if="truncated" class="archive-preview-notice">
              {{ t('file.archivePreview.truncatedList', { n: entries.length }) }}
            </div>
            <button
              v-for="entry in entries"
              :key="entry.index"
              type="button"
              class="archive-entry-row"
              :class="{ 'is-active': selectedEntry?.index === entry.index }"
              :title="entry.name"
              @click="selectEntry(entry)"
            >
              <FileIcon :path="entry.name" :size="16" class="archive-entry-icon" />
              <span class="archive-entry-name">{{ entry.name }}</span>
              <span class="archive-entry-size">{{ formatFileSize(entry.size) }}</span>
            </button>
          </template>
        </div>
      </div>

      <!-- Entry preview -->
      <div class="archive-preview-viewer">
        <EmptyState
          v-if="!selectedEntry"
          :icon="Archive"
          :title="t('file.archivePreview.selectHint')"
          :fill="true"
        />
        <template v-else>
          <div class="archive-entry-bar">
            <FileIcon :path="selectedEntry.name" :size="14" />
            <span class="archive-entry-bar-name" :title="selectedEntry.name">{{ selectedEntry.name }}</span>
            <span class="archive-entry-bar-size">{{ formatFileSize(selectedEntry.size) }}</span>
            <a
              class="archive-entry-download"
              :href="downloadUrl"
              :download="baseName(selectedEntry.name)"
              :title="t('common.download')"
              :aria-label="t('common.download')"
            >
              <Download :size="13" />
            </a>
          </div>
          <div class="archive-entry-content">
            <div v-if="entryLoading" class="archive-entry-loading">
              <PanelSkeleton variant="text" :rows="8" :label="t('common.loading')" />
            </div>
            <div v-else-if="entryErrorKey" class="archive-entry-state is-error">
              {{ t(entryErrorKey) }}
            </div>
            <template v-else-if="entryPreviewKind === 'image'">
              <img
                v-if="!imageFailed"
                class="archive-entry-image"
                :src="rawUrl"
                :alt="selectedEntry.name"
                @error="imageFailed = true"
              />
              <div v-else class="archive-entry-state">{{ t('file.archivePreview.previewFailed') }}</div>
            </template>
            <audio v-else-if="entryPreviewKind === 'audio'" :src="rawUrl" controls />
            <video v-else-if="entryPreviewKind === 'video'" :src="rawUrl" controls />
            <template v-else>
              <div v-if="entryData?.isBinary" class="archive-entry-state">
                {{ t('file.archivePreview.binary') }}
              </div>
              <template v-else>
                <div v-if="entryData?.truncated" class="archive-preview-notice">
                  {{ t('file.archivePreview.truncatedEntry') }}
                </div>
                <pre class="archive-entry-text">{{ entryData?.content }}</pre>
              </template>
            </template>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Archive, Download, FolderOutput } from 'lucide-vue-next'
import FileIcon from '@/components/common/FileIcon.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { baseName } from '@/utils/path'
import { formatFileSize } from '@/utils/fileType'
import { useToast } from '@/composables/useToast'
import {
  archiveEntryPreviewKind,
  buildArchiveEntryUrl,
  buildArchiveListUrl,
  type ArchiveEntry,
  type ArchiveEntryContentResponse,
  type ArchiveEntryPreviewKind,
  type ArchiveExtractResponse,
  type ArchiveListingResponse,
} from '@/utils/archivePreview'

const props = defineProps<{
  /** Archive path (project-relative or absolute). */
  path: string
}>()

const { t } = useI18n()
const toast = useToast()

const loading = ref(false)
const errorKey = ref('')
const entries = ref<ArchiveEntry[]>([])
const truncated = ref(false)

const selectedEntry = ref<ArchiveEntry | null>(null)
const entryPreviewKind = ref<ArchiveEntryPreviewKind>('text')
const entryLoading = ref(false)
const entryErrorKey = ref('')
const entryData = ref<ArchiveEntryContentResponse | null>(null)
const imageFailed = ref(false)
const extracting = ref(false)

let listSeq = 0
let entrySeq = 0
let listAbort: AbortController | null = null
let entryAbort: AbortController | null = null

function archiveErrorKey(err: unknown, fallback = 'file.archivePreview.loadFailed'): string {
  const msgKey = (err as { msgKey?: string } | null)?.msgKey
  switch (msgKey) {
    case 'ArchiveEncrypted':
      return 'file.archivePreview.encrypted'
    case 'ArchiveUnsupported':
      return 'file.archivePreview.unsupported'
    case 'ArchiveEntryNotFound':
      return 'file.archivePreview.entryNotFound'
    case 'ArchiveInvalid':
      return 'file.archivePreview.invalid'
    case 'ArchiveExtractLimit':
      return 'file.archivePreview.extractLimit'
    case 'ArchiveUnsafeEntry':
      return 'file.archivePreview.extractUnsafe'
    case 'ArchiveExtractFailed':
      return 'file.archivePreview.extractFailed'
    default:
      return fallback
  }
}

async function extractAll() {
  if (extracting.value || !props.path) return
  extracting.value = true
  try {
    const data = await apiPost<ArchiveExtractResponse>(
      '/api/file/archive/extract',
      { path: props.path },
      { timeoutMs: 120_000 },
    )
    const dest = data?.dest || ''
    toast.show(t('file.archivePreview.extractDone', { name: data?.name || dest }), {
      icon: 'folder',
      type: 'success',
      duration: 4000,
      onClick: dest ? () => {
        window.dispatchEvent(new CustomEvent('open-directory-from-context', { detail: { path: dest } }))
      } : undefined,
    })
  } catch (err) {
    appLog.w('ArchivePreviewBody', 'Failed to extract archive', { path: props.path, error: err })
    toast.show(t(archiveErrorKey(err, 'file.archivePreview.extractFailed')), { icon: 'error', type: 'error', duration: 3000 })
  } finally {
    extracting.value = false
  }
}

async function loadListing(path: string) {
  const seq = ++listSeq
  listAbort?.abort()
  listAbort = new AbortController()
  loading.value = true
  errorKey.value = ''
  entries.value = []
  truncated.value = false
  selectedEntry.value = null
  entryData.value = null
  entryErrorKey.value = ''
  try {
    const data = await apiGet<ArchiveListingResponse>(buildArchiveListUrl(path), {
      signal: listAbort.signal,
      timeoutMs: 15_000,
    })
    if (seq !== listSeq) return
    entries.value = data.entries || []
    truncated.value = data.truncated === true
  } catch (err) {
    if (seq !== listSeq) return
    if ((err as { name?: string })?.name === 'AbortError') return
    appLog.w('ArchivePreviewBody', 'Failed to list archive entries', { path, error: err })
    errorKey.value = archiveErrorKey(err)
  } finally {
    if (seq === listSeq) loading.value = false
  }
}

function selectEntry(entry: ArchiveEntry) {
  selectedEntry.value = entry
  entryData.value = null
  entryErrorKey.value = ''
  imageFailed.value = false
  entryPreviewKind.value = archiveEntryPreviewKind(entry.name)
  if (entryPreviewKind.value !== 'text') {
    entryLoading.value = false
    entryAbort?.abort()
    entrySeq++
    return
  }
  void loadEntry(entry)
}

async function loadEntry(entry: ArchiveEntry) {
  const seq = ++entrySeq
  entryAbort?.abort()
  entryAbort = new AbortController()
  entryLoading.value = true
  entryErrorKey.value = ''
  try {
    const data = await apiGet<ArchiveEntryContentResponse>(
      buildArchiveEntryUrl(props.path, entry.index),
      { signal: entryAbort.signal, timeoutMs: 15_000 },
    )
    if (seq !== entrySeq) return
    entryData.value = data
  } catch (err) {
    if (seq !== entrySeq) return
    if ((err as { name?: string })?.name === 'AbortError') return
    appLog.w('ArchivePreviewBody', 'Failed to read archive entry', { path: props.path, entry: entry.name, error: err })
    entryErrorKey.value = archiveErrorKey(err)
  } finally {
    if (seq === entrySeq) entryLoading.value = false
  }
}

const rawUrl = computed(() => {
  const entry = selectedEntry.value
  return entry ? buildArchiveEntryUrl(props.path, entry.index, { raw: true }) : ''
})

const downloadUrl = computed(() => {
  const entry = selectedEntry.value
  return entry ? buildArchiveEntryUrl(props.path, entry.index, { raw: true, download: true }) : ''
})

watch(() => props.path, (path) => {
  if (path) void loadListing(path)
}, { immediate: true })

onUnmounted(() => {
  listSeq++
  entrySeq++
  listAbort?.abort()
  entryAbort?.abort()
})
</script>

<style scoped>
.archive-preview-body {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
  background: var(--bg-primary, #ffffff);
}

.archive-preview-split {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
}

.archive-preview-list {
  flex: 0 0 calc(260 * var(--dp));
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border-right: 1px solid var(--border-color, #e0e0e0);
}

.archive-preview-toolbar {
  display: flex;
  align-items: center;
  flex-shrink: 0;
  padding: var(--space-2) var(--space-2) 0;
}

.archive-extract-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  height: calc(24 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color, #e0e0e0);
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-secondary, #5f6368);
  font-size: var(--font-size-xs);
  cursor: pointer;
  user-select: none;
  transition: background-color var(--duration-base), color var(--duration-base);
}

.archive-extract-btn:hover:not(:disabled) {
  background: var(--bg-hover, rgba(0, 0, 0, 0.05));
  color: var(--text-primary, #202124);
}

.archive-extract-btn:disabled {
  opacity: var(--opacity-disabled);
  cursor: default;
}

.archive-extract-btn:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: -1px;
}

.archive-preview-list-scroll {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: auto;
  padding: var(--space-2);
}

.archive-preview-skeleton {
  padding: var(--space-2) 0;
}

.archive-preview-notice {
  padding: var(--space-2) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted, #888);
}

.archive-entry-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  min-width: 0;
  padding: var(--space-2) var(--space-3);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-primary, #202124);
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
  user-select: none;
  transition: background-color var(--duration-base);
}

.archive-entry-row:hover {
  background: var(--bg-hover, rgba(0, 0, 0, 0.05));
}

.archive-entry-row.is-active {
  background: var(--bg-tertiary, rgba(0, 0, 0, 0.08));
}

.archive-entry-row:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: -1px;
}

.archive-entry-icon {
  flex-shrink: 0;
}

.archive-entry-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.archive-entry-size {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
}

.archive-preview-viewer {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.archive-entry-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-shrink: 0;
  height: var(--toolbar-row-height);
  padding: 0 var(--space-4);
  border-bottom: 1px solid var(--border-color, #e0e0e0);
  font-family: var(--font-ui);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #5f6368);
  user-select: none;
}

.archive-entry-bar-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: var(--font-weight-medium);
}

.archive-entry-bar-size {
  flex-shrink: 0;
  color: var(--text-muted, #999);
}

.archive-entry-download {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  flex-shrink: 0;
  border-radius: var(--radius-xs);
  color: var(--text-secondary, #5f6368);
  text-decoration: none;
}

.archive-entry-download:hover {
  background: var(--bg-hover, rgba(0, 0, 0, 0.05));
  color: var(--text-primary, #202124);
}

.archive-entry-content {
  flex: 1;
  min-height: 0;
  overflow: auto;
}

.archive-entry-loading {
  padding: var(--space-4);
}

.archive-entry-state {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 100%;
  min-height: calc(60 * var(--dp));
  padding: var(--space-6);
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #888);
  text-align: center;
}

.archive-entry-state.is-error {
  color: var(--color-red);
}

.archive-entry-image {
  display: block;
  max-width: 100%;
  max-height: 100%;
  margin: auto;
  object-fit: contain;
}

.archive-entry-text {
  margin: 0;
  padding: var(--space-4);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: 1.5;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-primary, #202124);
  user-select: text;
}
</style>
