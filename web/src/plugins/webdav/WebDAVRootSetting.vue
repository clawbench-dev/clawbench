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

    <!-- Credentials, read from the server rather than the config form: a
         generated password never round-trips through an input the user could
         blank out, and "has_password" is the server's own answer to whether a
         mount can succeed at all. -->
    <div class="webdav-cred">
      <div class="webdav-cred-row">
        <span class="webdav-cred-label">{{ t('settings.items.webdavMountUsername') }}</span>
        <code class="webdav-cred-value">{{ credUsername || t('settings.items.webdavRootUnset') }}</code>
      </div>
      <div class="webdav-cred-row">
        <span class="webdav-cred-label">{{ t('settings.items.webdavMountPassword') }}</span>
        <template v-if="autoPassword">
          <code class="webdav-cred-value">{{ autoPassword }}</code>
          <button class="fbtn" @click="copyPassword">
            <Copy :size="13" />
            {{ t('settings.items.webdavCopyPassword') }}
          </button>
        </template>
        <span v-else-if="hasPassword" class="webdav-cred-value webdav-cred-muted">
          {{ t('settings.items.webdavPasswordCustom') }}
        </span>
        <span v-else class="webdav-cred-value webdav-cred-warn">
          {{ t('settings.items.webdavPasswordMissing') }}
        </span>
      </div>
      <div class="webdav-hint">{{ t('settings.items.webdavAutoPasswordHint') }}</div>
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
import { AlertCircle, Copy, FolderOpen } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import ProjectDialog from '@/components/ProjectDialog.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { copyText } from '@/utils/clipboard'
import { appLog } from '@/utils/appLog'

const TAG = 'WebDAVRootSetting'

const { t } = useI18n()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()
const toast = useToast()

const pickerOpen = ref(false)
const saving = ref(false)
const savingError = ref('')

/**
 * The root as the SERVER resolved it (from /api/webdav/status), not from the
 * config form: an empty or relative value is rejected by the server, and the
 * form would happily echo "some/relative/path" back as if it were in effect.
 */
const sharedRoot = ref('')

// Credentials come from the same status call, for the same reason: the form
// shows what was typed, the server shows what will actually be checked.
const credUsername = ref('')
const autoPassword = ref('')
const hasPassword = ref(false)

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
    credUsername.value = typeof data.username === 'string' ? data.username : ''
    autoPassword.value = typeof data.auto_password === 'string' ? data.auto_password : ''
    hasPassword.value = data.has_password === true
  } catch (err) {
    appLog.w(TAG, 'failed to load status', err)
  }
}

function copyPassword() {
  if (!autoPassword.value) return
  copyText(
    autoPassword.value,
    () => toast.show(t('settings.items.webdavPasswordCopied'), { icon: 'success', type: 'success', duration: 2500 }),
    () => toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 }),
  )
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
/* 凭据块：用户名与密码各占一行，标签在左、值在右。密码用等宽字体，抄写时
   形近字符（0/O、1/l）的差别更清楚。 */
.webdav-cred {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
}
.webdav-cred-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-wrap: wrap;
}
.webdav-cred-label {
  min-width: calc(56 * var(--dp));
  color: var(--text-muted);
  font-size: var(--font-size-md);
}
.webdav-cred-value {
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  word-break: break-all;
  user-select: all;
}
.webdav-cred-muted {
  color: var(--text-muted);
  font-family: inherit;
}
.webdav-cred-warn {
  color: var(--color-orange, var(--text-muted));
  font-family: inherit;
}
</style>
