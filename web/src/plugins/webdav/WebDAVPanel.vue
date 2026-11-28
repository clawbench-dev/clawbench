<template>
  <!-- The panel exists so the dock tab has something to show: what to type into
       Finder / Explorer, and whether the share is actually live right now.
       Editing lives on the settings page — this is the read-only "how do I use
       it" surface. -->
  <div class="webdav-panel">
    <div v-if="loading" class="webdav-panel__hint">{{ t('common.loading') }}</div>

    <template v-else>
      <div v-if="!status.enabled" class="webdav-panel__notice">
        {{ t('webdav.panelDisabled') }}
      </div>
      <div v-else-if="!status.root" class="webdav-panel__notice">
        {{ t('webdav.panelNoRoot') }}
      </div>

      <div class="webdav-panel__field">
        <div class="webdav-panel__label">{{ t('webdav.panelAddress') }}</div>
        <div class="webdav-panel__row">
          <code class="webdav-panel__value">{{ mountUrl }}</code>
          <CopyButton :text="mountUrl" />
        </div>
      </div>

      <div class="webdav-panel__field">
        <div class="webdav-panel__label">{{ t('webdav.panelRoot') }}</div>
        <code class="webdav-panel__value">{{ status.root || t('webdav.panelRootUnset') }}</code>
      </div>

      <div class="webdav-panel__field">
        <div class="webdav-panel__label">{{ t('webdav.panelPermission') }}</div>
        <code class="webdav-panel__value">
          {{ status.read_only ? t('webdav.panelReadOnly') : t('webdav.panelWritable') }}
        </code>
      </div>

      <div class="webdav-panel__hint">{{ t('webdav.panelCredentialHint') }}</div>

      <button class="fbtn" @click="openSettings">
        {{ t('webdav.panelOpenSettings') }}
      </button>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import '@/assets/modal-footer-btn.css'
import CopyButton from '@/components/common/CopyButton.vue'
import { appLog } from '@/utils/appLog'

const TAG = 'WebDAVPanel'

const props = defineProps<{
  /** Provided by the host; used to open this plugin's settings page. */
  openSettingsCategory?: (id: string) => void
}>()

const { t } = useI18n()

interface Status {
  enabled: boolean
  root: string
  read_only: boolean
  url_path: string
}

const status = ref<Status>({ enabled: false, root: '', read_only: true, url_path: '/dav/' })
const loading = ref(true)

// Built from the origin the page was loaded from: that is the address this
// browser reaches the server on, which is what the user will type.
const mountUrl = computed(() => `${window.location.origin.replace(/\/$/, '')}${status.value.url_path}`)

async function load() {
  loading.value = true
  try {
    const resp = await fetch('/api/webdav/status')
    if (resp.ok) {
      const data = await resp.json()
      status.value = {
        enabled: Boolean(data.enabled),
        root: typeof data.root === 'string' ? data.root : '',
        read_only: data.read_only !== false,
        url_path: typeof data.url_path === 'string' ? data.url_path : '/dav/',
      }
    }
  } catch (err) {
    // The panel still renders its address row, so a failed poll is logged
    // rather than shown: there is nothing the user could act on here.
    appLog.w(TAG, 'failed to load status', err)
  } finally {
    loading.value = false
  }
}

function openSettings() {
  props.openSettingsCategory?.('webdav')
}

onMounted(load)
</script>

<style scoped>
.webdav-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-6);
}
.webdav-panel__notice {
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.webdav-panel__field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.webdav-panel__label {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.webdav-panel__row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}
.webdav-panel__value {
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  word-break: break-all;
  min-width: 0;
}
.webdav-panel__hint {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.webdav-panel .fbtn {
  align-self: flex-start;
}
</style>
