<template>
  <div class="archive-info-body" data-role="archive-info">
    <div class="archive-info-card">
      <FileIcon :path="path || displayName" :size="56" class="archive-info-icon" />
      <div class="archive-info-name" :title="path || name">{{ name }}</div>
      <div v-if="metaParts.length" class="archive-info-meta">{{ metaParts.join(' · ') }}</div>
      <div v-if="entryCount != null" class="archive-info-count">
        {{ t('file.archiveInfo.entryCount', { n: entryCount }) }}
      </div>
      <div class="archive-info-actions">
        <button
          type="button"
          class="archive-info-btn archive-info-btn--primary"
          data-action="open-contents"
          @click="openContents"
        >
          <FolderOpen :size="14" />
          {{ t('file.archiveInfo.openContents') }}
        </button>
        <button type="button" class="archive-info-btn" data-action="download" @click="download">
          <Download :size="14" />
          {{ t('common.download') }}
        </button>
        <button type="button" class="archive-info-btn" data-action="extract" :disabled="extracting" @click="extract">
          <FolderOutput :size="14" />
          {{ extracting ? t('file.archivePreview.extracting') : t('file.context.extractArchive') }}
        </button>
      </div>
      <div v-if="errorKey" class="archive-info-error">{{ t(errorKey) }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Download, FolderOpen, FolderOutput } from 'lucide-vue-next'
import FileIcon from '@/components/common/FileIcon.vue'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { baseName } from '@/utils/path'
import { getFileType, formatFileSize } from '@/utils/fileType'
import { downloadFileByPath } from '@/utils/download'
import { useToast } from '@/composables/useToast'
import { buildArchiveListUrl, type ArchiveListingResponse } from '@/utils/archivePreview'

const props = defineProps<{
  /** Archive path (project-relative or absolute). */
  path: string
  /** Display name; defaults to the path's base name. */
  name?: string
  /** Archive file size in bytes, when the caller already knows it. */
  size?: number | null
  /** Archive file modified time (ISO/RFC3339), when the caller already knows it. */
  modified?: string | null
}>()

const { t } = useI18n()
const toast = useToast()

const errorKey = ref('')
const extracting = ref(false)
/** Metadata filled from the archive listing when the caller did not supply it. */
const listingSize = ref<number | null>(null)
const listingModified = ref('')
const entryCount = ref<number | null>(null)

const displayName = computed(() => props.name || baseName(props.path || ''))

const size = computed(() => props.size ?? listingSize.value)
const modified = computed(() => props.modified || listingModified.value)

const metaParts = computed(() => {
  const parts: string[] = []
  const label = getFileType(props.path || displayName.value).label
  if (label) parts.push(label)
  if (size.value != null) parts.push(formatFileSize(size.value))
  if (modified.value) {
    const d = new Date(modified.value)
    if (!Number.isNaN(d.getTime())) parts.push(d.toLocaleString())
  }
  return parts
})

function archiveErrorKey(err: unknown, fallback = 'file.archivePreview.loadFailed'): string {
  const msgKey = (err as { msgKey?: string } | null)?.msgKey
  switch (msgKey) {
    case 'ArchiveEncrypted':
      return 'file.archivePreview.encrypted'
    case 'ArchiveUnsupported':
      return 'file.archivePreview.unsupported'
    case 'ArchiveInvalid':
      return 'file.archivePreview.invalid'
    default:
      return fallback
  }
}

/** Fill size/modified/count from the listing when the caller had no metadata. */
async function loadMeta(path: string) {
  errorKey.value = ''
  listingSize.value = null
  listingModified.value = ''
  entryCount.value = null
  if (props.size != null && props.modified) return
  try {
    const data = await apiGet<ArchiveListingResponse>(buildArchiveListUrl(path), { timeoutMs: 15_000 })
    listingSize.value = typeof data.size === 'number' ? data.size : null
    listingModified.value = data.modified || ''
    entryCount.value = Array.isArray(data.entries) ? data.entries.length : null
  } catch (err) {
    appLog.w('ArchiveInfoBody', 'Failed to load archive info', { path, error: err })
    errorKey.value = archiveErrorKey(err)
  }
}

watch(() => props.path, (path) => {
  if (path) void loadMeta(path)
}, { immediate: true })

/** Enter the archive: the file manager lists it as a browsable directory. */
function openContents() {
  if (!props.path) return
  window.dispatchEvent(new CustomEvent('open-directory-from-context', { detail: { path: props.path } }))
}

function download() {
  if (!props.path) return
  downloadFileByPath(props.path, displayName.value)
}

async function extract() {
  if (extracting.value || !props.path) return
  extracting.value = true
  errorKey.value = ''
  try {
    const data = await apiPost<{ dest?: string; name?: string }>(
      '/api/file/archive/extract',
      { path: props.path },
      { timeoutMs: 120_000 },
    )
    toast.show(t('file.archivePreview.extractDone', { name: data?.name || data?.dest || '' }), {
      icon: 'folder',
      type: 'success',
      duration: 4000,
      onClick: data?.dest
        ? () => { window.dispatchEvent(new CustomEvent('open-directory-from-context', { detail: { path: data.dest } })) }
        : undefined,
    })
  } catch (err) {
    appLog.w('ArchiveInfoBody', 'Failed to extract archive', { path: props.path, error: err })
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    let key = 'file.archivePreview.extractFailed'
    if (msgKey === 'ArchiveExtractLimit') key = 'file.archivePreview.extractLimit'
    else if (msgKey === 'ArchiveUnsafeEntry') key = 'file.archivePreview.extractUnsafe'
    else if (msgKey === 'ArchiveEncrypted') key = 'file.archivePreview.encrypted'
    else if (msgKey === 'ArchiveUnsupported') key = 'file.archivePreview.unsupported'
    errorKey.value = key
    toast.show(t(key), { icon: 'error', type: 'error', duration: 3000 })
  } finally {
    extracting.value = false
  }
}
</script>

<style scoped>
.archive-info-body {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: auto;
  background: var(--bg-primary, #ffffff);
}

.archive-info-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: calc(8 * var(--dp));
  flex: 1;
  padding: calc(48 * var(--dp)) calc(24 * var(--dp));
  text-align: center;
}

.archive-info-icon {
  margin-bottom: var(--space-2);
}

.archive-info-name {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  word-break: break-all;
}

.archive-info-meta {
  font-size: var(--font-size-md);
  color: var(--text-secondary);
}

.archive-info-count {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.archive-info-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  margin-top: var(--space-4);
}

.archive-info-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  padding: calc(6 * var(--dp)) var(--space-6);
  background: transparent;
  color: var(--text-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  cursor: pointer;
  transition: border-color var(--duration-base), color var(--duration-base), filter var(--duration-base);
}

.archive-info-btn svg {
  flex-shrink: 0;
}

.archive-info-btn:hover:not(:disabled) {
  border-color: var(--accent-color);
  color: var(--accent-color);
}

.archive-info-btn--primary {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}

.archive-info-btn--primary:hover:not(:disabled) {
  color: #fff;
  filter: brightness(1.15);
}

.archive-info-btn:disabled {
  opacity: var(--opacity-disabled, 0.5);
  cursor: default;
}

.archive-info-error {
  font-size: var(--font-size-sm);
  color: var(--color-red);
}
</style>
