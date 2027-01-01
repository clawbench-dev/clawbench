<template>
  <ModalDialog :open="open" :title="t('shareDialog.title')" :z-index="2500" @close="$emit('close')">
    <div class="share-dialog-body">
      <template v-if="!file">
        <div class="share-dialog-hint">{{ t('shareDialog.noFile') }}</div>
      </template>

      <template v-else-if="busy">
        <PanelSkeleton class="share-dialog-skeleton" variant="text" :rows="4" :label="t('common.loading')" />
      </template>

      <template v-else-if="errorMsg && !linkUrl">
        <div class="share-dialog-error">{{ errorMsg }}</div>
      </template>

      <template v-else>
        <!-- File identity: prominent name over a muted full path -->
        <div class="share-dialog-file-block">
          <div class="share-dialog-file-name" :title="file.name">{{ file.name }}</div>
          <div class="share-dialog-file-path" :title="file.path">{{ file.path }}</div>
        </div>

        <!-- Info notice with an embedded, icon-less security warning -->
        <div class="share-notice share-notice-info">
          <Info :size="15" class="share-notice-icon" />
          <div class="share-notice-content">
            <span class="share-notice-text">{{ noticeText }}</span>
            <div class="share-notice-divider" />
            <span class="share-notice-warning">{{ t('shareDialog.securityHint') }}</span>
          </div>
        </div>

        <ShareSecurityFields
          v-if="!linkUrl"
          v-model:password="password"
          v-model:ttl-days="ttlDays"
          mode="create"
          :default-ttl-days="defaultTtlDays"
        />
        <div v-else-if="hasPassword || expiresAt" class="share-dialog-security-status">
          <Lock v-if="hasPassword" :size="12" />
          <span v-if="hasPassword">{{ t('shareSecurity.statusPasswordSet') }}</span>
          <span v-if="expiresAt">{{ t('shareSecurity.statusExpires', { time: formatExpiry(expiresAt) }) }}</span>
        </div>
      </template>

      <!-- Link bar -->
      <div v-if="linkUrl" class="share-dialog-link-bar">
        <!-- Every address the server is reachable on, primary first. A machine
             with Wi-Fi + Ethernet + Docker needs this: the address this browser
             used is not necessarily one a colleague can reach. -->
        <ShareAddressList :links="shareLinks">
          <template #trailing>
            <button
              class="share-dialog-link-btn"
              :title="t('shareDialog.regenerateTip')"
              :aria-label="t('shareDialog.regenerateTip')"
              :disabled="creating"
              @click="regenerateLink"
            >
              <LoadingIndicator v-if="creating" size="sm" inline class="share-dialog-spin" />
              <RefreshCw v-else :size="14" />
            </button>
          </template>
        </ShareAddressList>
        <div v-if="errorMsg" class="share-dialog-error">{{ errorMsg }}</div>
      </div>
    </div>

    <!-- Footer actions -->
    <template #footer>
      <template v-if="!file || busy || (errorMsg && !linkUrl)">
        <span />
      </template>
      <template v-else-if="!linkUrl">
        <button class="fbtn fbtn--lg fbtn-primary" :disabled="creating" @click="createLink">
          <Link2 :size="14" />
          {{ creating ? t('common.loading') : t('shareDialog.generate') }}
        </button>
      </template>
      <template v-else>
        <a
          class="fbtn"
          :href="linkUrl"
          target="_blank"
          rel="noopener noreferrer"
          :title="t('shareDialog.openPage')"
          @click.prevent="openExternalUrl(linkUrl)"
        >
          <ExternalLink :size="14" />
          {{ t('shareDialog.openPage') }}
        </a>
        <button class="fbtn fbtn--lg fbtn-danger" @click="revokeLink">
          <Trash2 :size="14" />
          {{ t('shareDialog.revoke') }}
        </button>
      </template>
    </template>
  </ModalDialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ExternalLink, Info, Link2, Lock, RefreshCw, Trash2 } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast.ts'
import { useFileShare } from '@/composables/useFileShare.ts'
import { emitShareChanged } from '@/composables/useShareEvents'
import { copyText } from '@/utils/clipboard.ts'
import { openExternalUrl } from '@/utils/externalLink'
// Shared notice + link-bar chrome. Imported (not global) so only the two share
// dialogs load it; see the file header for why it cannot be scoped.
import '@/assets/share-dialog.css'
import ShareAddressList from '@/components/common/ShareAddressList.vue'
import ShareSecurityFields from '@/components/share/ShareSecurityFields.vue'
import { buildShareLinks } from '@/composables/useShareLinks'
import { serverConfig } from '@/composables/useSettingsConfig'

const props = defineProps({
  open: Boolean,
  file: Object,
  /** The target is a folder: the wording switches from "this file" to
   *  "this folder" (a folder link opens a browsable listing, not a preview). */
  isDir: Boolean,
})

const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { markShared, markUnshared } = useFileShare()

const busy = ref(false)
const creating = ref(false)
const errorMsg = ref('')
const linkUrl = ref('')
/** Every address this share can be opened on; linkUrl is the primary. */
const shareLinks = ref([])
const password = ref('')
const ttlDays = ref('')
const hasPassword = ref(false)
const expiresAt = ref('')

const defaultTtlDays = computed(() => Number(serverConfig.value['share.link_ttl_days'] ?? 0) || 0)

function formatExpiry(iso) {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString()
}

/** The notice under the file identity: wording depends on whether this link
 *  opens a file preview or a browsable folder. */
const noticeText = computed(() =>
  linkUrl.value
    ? t(props.isDir ? 'shareDialog.activeDir' : 'shareDialog.active')
    : t(props.isDir ? 'shareDialog.explainDir' : 'shareDialog.explain'),
)

// Build the absolute link from the server-returned path.
/**
 * Resolve every address for a share path. `window.location.origin` only knows
 * the ONE address this browser used; on a multi-homed machine a colleague may
 * be on another subnet and unable to open it.
 */
async function setLinksForPath(path) {
  shareLinks.value = await buildShareLinks(path)
  linkUrl.value = shareLinks.value[0]?.url ?? ''
}

watch(() => props.open, async (isOpen) => {
  if (!isOpen || !props.file?.path) return
  await loadStatus()
}, { immediate: true })

async function loadStatus() {
  busy.value = true
  errorMsg.value = ''
  linkUrl.value = ''
  password.value = ''
  ttlDays.value = ''
  hasPassword.value = false
  expiresAt.value = ''
  try {
    const resp = await fetch(`/api/share?path=${encodeURIComponent(props.file.path)}`)
    if (!resp.ok) throw new Error(resp.statusText)
    const data = await resp.json()
    if (data.path) {
      hasPassword.value = data.hasPassword === true
      expiresAt.value = typeof data.expiresAt === 'string' ? data.expiresAt : ''
      await setLinksForPath(data.path)
      markShared(props.file.path)
    } else {
      markUnshared(props.file.path)
    }
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    busy.value = false
  }
}

async function createLink() {
  errorMsg.value = ''
  const ttlRaw = ttlDays.value.trim()
  if (ttlRaw !== '' && (!Number.isInteger(Number(ttlRaw)) || Number(ttlRaw) < 0)) {
    errorMsg.value = t('shareSecurity.ttlInvalid')
    return
  }
  const body = { path: props.file.path }
  if (password.value) body.password = password.value
  if (ttlRaw !== '') body.ttlDays = Number(ttlRaw)
  creating.value = true
  try {
    const resp = await fetch('/api/share', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    if (!resp.ok) {
      const err = await resp.json().catch(() => ({}))
      throw new Error(err.error || resp.statusText)
    }
    const data = await resp.json()
    hasPassword.value = data.hasPassword === true
    expiresAt.value = typeof data.expiresAt === 'string' ? data.expiresAt : ''
    await setLinksForPath(data.path)
    markShared(props.file.path)
    // Covers both "create" and "regenerate" (which calls this): either way the
    // 分享 tab's copy of the list is now wrong.
    emitShareChanged('file')
    // Auto-copy the freshly created link — the common next step is pasting it
    // somewhere. Silent on purpose: the link is already visible in the field
    // above, and this path has no button to flash a check on.
    if (linkUrl.value) copyText(linkUrl.value)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    creating.value = false
  }
}

async function regenerateLink() {
  // Rotating the token invalidates the old link — confirm before acting.
  const confirmed = await dialog.confirm(t('shareDialog.confirmRegenerate'), { dangerous: true })
  if (!confirmed) return
  await createLink()
}

async function revokeLink() {
  const confirmed = await dialog.confirm(t('shareDialog.confirmRevoke'), { dangerous: true })
  if (!confirmed) return
  errorMsg.value = ''
  try {
    const resp = await fetch(`/api/share?path=${encodeURIComponent(props.file.path)}`, { method: 'DELETE' })
    if (!resp.ok) throw new Error(resp.statusText)
    linkUrl.value = ''
    password.value = ''
    ttlDays.value = ''
    hasPassword.value = false
    expiresAt.value = ''
    markUnshared(props.file.path)
    emitShareChanged('file')
    toast.show(t('shareDialog.revoked'), { icon: 'link', type: 'success', duration: 2000 })
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  }
}
</script>

<style scoped>

/* ── File identity: prominent name over a muted full path ── */
.share-dialog-file-block {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  padding-bottom: var(--space-1);
}
.share-dialog-file-name {
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1f2328);
  line-height: var(--line-height-snug);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.share-dialog-file-path {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #8b949e);
  font-family: var(--font-mono);
  line-height: var(--line-height-normal);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* First load: preview the summary blocks instead of a one-line "loading". */
.share-dialog-skeleton {
  padding: var(--space-2) 0;
}

.share-dialog-security-status {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  flex-wrap: wrap;
  font-size: var(--font-size-xs, 12px);
  color: var(--text-secondary);
}

</style>
