<template>
  <!--
    Root dispatcher for the public share SPA (/share/{token}).

    A token addresses either a shared FILE or a shared CONVERSATION. The URL
    cannot tell them apart, so the kind is resolved from /api/share/{token}/meta
    before mounting the matching view. Keeping the two views as separate
    components (rather than branching inside one) means the file view stays
    exactly as it was and the session view is free to own the chat render chain.
  -->
  <div class="share-root">
    <div v-if="loading" class="share-root-hint share-root-hint--skeleton">
      <PanelSkeleton variant="text" :rows="8" :label="t('common.loading')" />
    </div>

    <div v-else-if="error" class="share-root-error">
      <FileX2 :size="40" />
      <div class="share-root-error-title">{{ t('share.invalidTitle') }}</div>
      <div class="share-root-error-desc">{{ error }}</div>
    </div>

    <SharePasswordGate v-else-if="locked" @unlocked="onUnlocked" />

    <LiveShareView v-else-if="kind === 'live'" :meta="meta" />
    <SessionShareView v-else-if="kind === 'session'" :project-name="projectName" />
    <DirShareView
      v-else-if="kind === 'dir'"
      :allow-download="allowDownload"
      :project-name="projectName"
    />
    <ShareView
      v-else-if="kind === 'file'"
      :allow-download="allowDownload"
      :project-name="projectName"
    />

    <!-- Download progress. Floats under the share topbar (44px, taller than the
         app's --header-height, hence the offset override) and is out of flow.
         The share SPA builds its own token-scoped download URLs, so it mounts
         the bar itself rather than relying on App.vue, which this entry does
         not use. -->
    <!-- Confirmation dialogs. The share SPA does not use App.vue, so it must
         mount this host itself — `useDialog()` is a module-level store with no
         renderer of its own. Without it, `confirm()` sets `visible` and returns
         a promise nothing ever resolves: the tap produces no dialog, no
         navigation, and a permanently pending promise. External links in a
         shared document go through that path (externalLinkClick.ts), so this
         host is what makes them tappable at all. -->
    <DialogOverlay />

    <DownloadProgressBar
      :visible="downloadVisible"
      :file-name="downloadFileName"
      :received="downloadReceived"
      :total="downloadTotal"
      :speed="downloadSpeed"
      :style="{ '--transfer-progress-top': 'calc(44px + var(--space-2, 4px))' }"
      @cancel="cancelDownload"
    />

    <!-- Full-screen table view. The share SPA does not use App.vue, so it must
         mount this host itself — `useBlockLandscape()` is module-level state
         with no renderer of its own. -->
    <BlockLandscape />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileX2 } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import DownloadProgressBar from '@/components/common/DownloadProgressBar.vue'
import DialogOverlay from '@/components/common/DialogOverlay.vue'
import BlockLandscape from '@/components/common/BlockLandscape.vue'
import ShareView from './ShareView.vue'
import DirShareView from './DirShareView.vue'
import LiveShareView from './LiveShareView.vue'
import SessionShareView from './SessionShareView.vue'
import SharePasswordGate from './SharePasswordGate.vue'
import { setShareToken, shareApiUrl } from './shareMode'
import { useDownloadProgress } from '@/composables/useDownloadProgress'

const { t } = useI18n()

const { downloadVisible, downloadFileName, downloadReceived, downloadTotal, downloadSpeed, cancelDownload } = useDownloadProgress()

const loading = ref(true)
const error = ref('')
const locked = ref(false)
const kind = ref<'file' | 'dir' | 'session' | 'live' | ''>('')
/**
 * The meta payload for the mounted view.
 *
 * Live shares need two extra facts from it: whether the room is already gone
 * (`ended` — the page then opens the permanent meeting record instead of the
 * join gate) and the title, so the record header is named before its first
 * fetch returns.
 */
const meta = ref<{
  ended?: boolean
  title?: string
  /** Whether the share rules allow downloading (`share.allow_download`). */
  allowDownload?: boolean
  /** Source project name, absent when `share.show_project_name` is off. */
  projectName?: string
} | null>(null)

/**
 * Download is allowed unless the server says otherwise. `!== false` (rather than
 * `=== true`) keeps an older server — whose meta has no such field — behaving
 * exactly as before.
 */
const allowDownload = computed(() => meta.value?.allowDownload !== false)
const projectName = computed(() => meta.value?.projectName ?? '')

/** Extract the capability token from /share/{token}. */
function parseTokenFromPath(): string {
  const m = location.pathname.match(/^\/share\/([^/]+)\/?$/)
  return m ? decodeURIComponent(m[1]) : ''
}

async function loadMeta(): Promise<void> {
  try {
    const resp = await fetch(shareApiUrl('meta'), { credentials: 'same-origin' })
    if (!resp.ok) {
      error.value = t('share.notFound')
      return
    }
    const data = await resp.json()
    if (data.passwordRequired === true) {
      locked.value = true
      return
    }
    meta.value = {
      ended: data.ended === true,
      title: typeof data.title === 'string' ? data.title : '',
      // Both are optional: an older server sends neither, and the page then
      // behaves exactly as before (downloads allowed, no project chip).
      allowDownload: data.allowDownload !== false,
      projectName: typeof data.projectName === 'string' ? data.projectName : '',
    }
    // Four kinds now. Anything unrecognized falls back to 'file' — the
    // pre-existing behaviour — so an older server cannot break this page.
    kind.value =
      data.kind === 'session'
        ? 'session'
        : data.kind === 'live'
          ? 'live'
          : data.kind === 'dir'
            ? 'dir'
            : 'file'
  } catch {
    error.value = t('share.notFound')
  } finally {
    loading.value = false
  }
}

async function onUnlocked(): Promise<void> {
  locked.value = false
  loading.value = true
  error.value = ''
  await loadMeta()
}

onMounted(async () => {
  const token = parseTokenFromPath()
  if (!token) {
    error.value = t('share.invalidUrl')
    loading.value = false
    return
  }
  // The child views build token-scoped URLs, so the token must be installed
  // before they mount.
  setShareToken(token)
  await loadMeta()
})
</script>

<style scoped>
.share-root {
  height: 100%;
}

.share-root-hint,
.share-root-error {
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

.share-root-error-title {
  font-size: var(--font-size-lg, 16px);
  font-weight: 600;
  color: var(--text-primary, #1f2328);
}

/* The placeholder fills the width and left-aligns; the error state stays
   centred. */
.share-root-hint--skeleton {
  align-items: stretch;
  justify-content: flex-start;
  text-align: left;
}
</style>
