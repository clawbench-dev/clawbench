<template>
  <!-- The shared directory. A picker row instead of a text box: a typo in a
       path is the one way to publish a directory nobody meant to publish, so
       the path can only come from the same dialog the project settings use
       (ProjectDialog in `mode="pick"`, which only reports the path and never
       switches the active project). -->
  <div class="webdav-root-setting">
    <div class="webdav-hint">{{ t('settings.items.webdavRootDesc') }}</div>

    <div class="webdav-root-row">
      <span class="webdav-root-path" :class="{ empty: !sharedRoot }">
        {{ sharedRoot || t('settings.items.webdavRootUnset') }}
      </span>
      <button class="fbtn" :disabled="saving" @click="pickerOpen = true">
        <FolderOpen :size="13" />
        {{ t('settings.items.webdavRootPick') }}
      </button>
      <button v-if="sharedRoot" class="fbtn" :disabled="saving" @click="clearRoot">
        {{ t('settings.items.webdavRootClear') }}
      </button>
    </div>

    <!-- What the mount URL is, spelled out: the path alone does not tell anyone
         what to type into Finder. -->
    <div class="webdav-hint">
      {{ t('settings.items.webdavMountHint', { url: mountUrl }) }}
    </div>

    <div v-if="savingError" class="webdav-error">
      <AlertCircle :size="13" />
      <span>{{ savingError }}</span>
    </div>

    <ProjectDialog
      :open="pickerOpen"
      mode="pick"
      :initial-path="sharedRoot"
      title-key="settings.items.webdavRootPickTitle"
      @close="pickerOpen = false"
      @pick="onPicked"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, FolderOpen } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import ProjectDialog from '@/components/ProjectDialog.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { appLog } from '@/utils/appLog'

const TAG = 'WebDAVRootSetting'

const { t } = useI18n()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()

const pickerOpen = ref(false)
const saving = ref(false)
const savingError = ref('')

/**
 * The root as the SERVER resolved it (from /api/webdav/status), not from the
 * config form: an empty or relative value is rejected by the server, and the
 * form would happily echo "some/relative/path" back as if it were in effect.
 */
const sharedRoot = ref('')

// Built from the address the page was loaded from: that is the address the user
// is actually reaching this server on, which is exactly what they will type into
// the mount dialog.
const mountUrl = computed(() => `${window.location.origin.replace(/\/$/, '')}/dav/`)

async function loadStatus() {
  try {
    const resp = await fetch('/api/webdav/status')
    if (!resp.ok) return
    const data = await resp.json()
    sharedRoot.value = typeof data.root === 'string' ? data.root : ''
  } catch (err) {
    appLog.w(TAG, 'failed to load status', err)
  }
}

async function saveRoot(next: string) {
  saving.value = true
  savingError.value = ''
  try {
    await setServerValue('webdav.root', next)
    await loadStatus()
  } catch (err) {
    savingError.value = err instanceof Error ? err.message : String(err)
  } finally {
    saving.value = false
  }
}

function onPicked(path: string) {
  pickerOpen.value = false
  if (path && path !== sharedRoot.value) void saveRoot(path)
}

function clearRoot() {
  void saveRoot('')
}

// The settings form can change other fields; re-read the resolved root when the
// server value moves so the row never shows a stale directory.
watch(() => getServerValueWithDefault('webdav.root'), () => { void loadStatus() })

onMounted(loadStatus)
</script>

<style scoped>
.webdav-root-setting {
  /* The card body provides the row inset; match SettingsItem's 16px padding. */
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.webdav-hint {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
  word-break: break-all;
}
.webdav-root-row {
  display: flex;
  gap: var(--space-4);
  align-items: center;
  flex-wrap: wrap;
}
.webdav-root-path {
  flex: 1;
  min-width: calc(150 * var(--dp));
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  word-break: break-all;
}
.webdav-root-path.empty {
  color: var(--text-muted);
  font-style: italic;
}
.webdav-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
</style>
