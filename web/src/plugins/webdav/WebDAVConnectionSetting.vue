<template>
  <!-- Everything needed to mount the share, in one card: the address, the fixed
       username and the password. Each value has its own copy button because the
       only thing anyone does with this card is paste the three values into
       Finder / Explorer / a phone file app.

       The password lives here and ONLY here. It used to be echoed inside the
       root card (when auto-generated) and edited in a separate "credentials"
       section (when user-set), so the same secret had two homes with different
       rules. Now one row covers both: a source chip says where it came from,
       the eye reveals it, copy copies it, and 修改 is the single edit path. -->
  <div class="webdav-conn">
    <div class="webdav-conn-intro">{{ t('settings.items.webdavConnectionDesc') }}</div>

    <!-- Mount address -->
    <div class="webdav-field">
      <span class="webdav-field-label">{{ t('settings.items.webdavConnAddress') }}</span>
      <code class="webdav-field-value" data-webdav-address>{{ mountUrl }}</code>
      <div class="webdav-field-actions">
        <!-- Opens the share in a browser: /dav/ now renders a clickable file
             list, so this is the quickest way to check what is actually
             published. Disabled while no directory is shared — the endpoint
             answers 403 and the click would look broken. -->
        <button
          class="webdav-icon-btn"
          type="button"
          data-webdav-open
          :disabled="!sharedRoot"
          :title="sharedRoot ? t('settings.items.webdavOpenInBrowser') : t('settings.items.webdavOpenNeedsRoot')"
          :aria-label="sharedRoot ? t('settings.items.webdavOpenInBrowser') : t('settings.items.webdavOpenNeedsRoot')"
          @click="openMountUrl"
        >
          <ExternalLink :size="14" />
        </button>
        <button
          class="webdav-icon-btn"
          type="button"
          :title="t('common.copy')"
          :aria-label="t('settings.items.webdavCopyAddress')"
          @click="copyValue(mountUrl)"
        >
          <Copy :size="14" />
        </button>
      </div>
    </div>

    <!-- Username: fixed, shown for copying only -->
    <div class="webdav-field">
      <span class="webdav-field-label">{{ t('settings.items.webdavConnUsername') }}</span>
      <code class="webdav-field-value" data-webdav-username>{{ username }}</code>
      <span class="webdav-chip webdav-chip--dashed">{{ t('settings.items.webdavFixed') }}</span>
      <div class="webdav-field-actions">
        <button
          class="webdav-icon-btn"
          type="button"
          :title="t('common.copy')"
          :aria-label="t('settings.items.webdavCopyUsername')"
          @click="copyValue(username)"
        >
          <Copy :size="14" />
        </button>
      </div>
    </div>

    <!-- Password: the single home for both generated and user-set values -->
    <div class="webdav-field">
      <span class="webdav-field-label">{{ t('settings.items.webdavConnPassword') }}</span>
      <code
        v-if="hasPassword"
        class="webdav-field-value"
        :class="{ 'webdav-field-value--masked': !revealed }"
        data-webdav-password
      >{{ passwordDisplay }}</code>
      <span v-else class="webdav-field-value webdav-field-value--empty" data-webdav-password-empty>
        {{ t('settings.items.webdavPasswordEmpty') }}
      </span>
      <span
        v-if="hasPassword"
        class="webdav-chip"
        :class="{ 'webdav-chip--auto': passwordAuto }"
        data-webdav-password-source
      >{{ passwordAuto ? t('settings.items.webdavPasswordAuto') : t('settings.items.webdavPasswordCustom') }}</span>
      <div class="webdav-field-actions">
        <button
          v-if="hasPassword"
          class="webdav-icon-btn"
          type="button"
          :title="revealed ? t('settings.items.webdavHidePassword') : t('settings.items.webdavRevealPassword')"
          :aria-label="revealed ? t('settings.items.webdavHidePassword') : t('settings.items.webdavRevealPassword')"
          data-webdav-reveal
          @click="revealed = !revealed"
        >
          <EyeOff v-if="revealed" :size="14" />
          <Eye v-else :size="14" />
        </button>
        <button
          v-if="hasPassword"
          class="webdav-icon-btn"
          type="button"
          :title="t('common.copy')"
          :aria-label="t('settings.items.webdavCopyPassword')"
          data-webdav-copy-password
          @click="copyValue(password)"
        >
          <Copy :size="14" />
        </button>
        <button
          class="webdav-icon-btn"
          type="button"
          data-webdav-edit
          :title="t('settings.items.webdavEditPassword')"
          :aria-label="t('settings.items.webdavEditPassword')"
          @click="openEditor"
        >
          <Pencil :size="14" />
        </button>
      </div>
    </div>
    <div v-if="hasPassword" class="webdav-field-meta">
      {{ passwordAuto ? t('settings.items.webdavPasswordMetaAuto') : t('settings.items.webdavPasswordMetaCustom') }}
    </div>

    <!-- One editor for both cases: type your own, or ask for a random one.
         Saving an empty field means "generate one for me" (the server does it). -->
    <div v-if="editing" class="webdav-editor" data-webdav-editor>
      <div class="webdav-editor-row">
        <input
          ref="draftInput"
          v-model="draft"
          class="webdav-editor-input"
          type="text"
          autocomplete="off"
          spellcheck="false"
          :aria-label="t('settings.items.webdavConnPassword')"
          @keydown.enter.prevent="savePassword"
        />
        <button class="fbtn" type="button" data-webdav-regenerate @click="fillRandom">
          <RefreshCw :size="13" />
          {{ t('settings.items.webdavRegenerate') }}
        </button>
      </div>
      <div class="webdav-editor-hint">{{ t('settings.items.webdavPasswordEditorHint') }}</div>
      <div class="webdav-editor-actions">
        <button class="fbtn" type="button" :disabled="saving" @click="closeEditor">
          {{ t('common.cancel') }}
        </button>
        <button class="fbtn fbtn-primary" type="button" :disabled="saving" data-webdav-save @click="savePassword">
          {{ t('common.save') }}
        </button>
      </div>
    </div>

    <div v-if="savingError" class="webdav-error">
      <AlertCircle :size="13" />
      <span>{{ savingError }}</span>
    </div>

    <div class="webdav-mount-howto">{{ t('settings.items.webdavMountHowTo') }}</div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, Copy, ExternalLink, Eye, EyeOff, Pencil, RefreshCw } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { copyText } from '@/utils/clipboard'
import { openExternalUrl } from '@/utils/externalLink'
import { appLog } from '@/utils/appLog'

const TAG = 'WebDAVConnectionSetting'

/** Same alphabet and length as the server generator (no 0/O, 1/l/I). */
const PASSWORD_ALPHABET = 'abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'
const PASSWORD_LENGTH = 24
/** Cap the mask: a long custom password must not push the row out of shape.
 *  Twelve dots is already "there is a password here"; a longer mask wraps the
 *  row onto a second line in a narrow settings panel, which makes the three
 *  rows different heights for no reason. */
const MAX_MASK = 12

const { t } = useI18n()
const { setServerValue } = useSettingsConfig()
const toast = useToast()

const username = ref('clawbench')
const password = ref('')
const passwordAuto = ref(false)
const hasPassword = ref(false)
const urlPath = ref('/dav/')
/** Resolved share root; empty means nothing is served (open button disabled). */
const sharedRoot = ref('')

const revealed = ref(false)
const editing = ref(false)
const draft = ref('')
const saving = ref(false)
const savingError = ref('')
const draftInput = ref<HTMLInputElement | null>(null)

// Built from the address the page was loaded from: that is the address the user
// is actually reaching this server on, which is exactly what they will type into
// the mount dialog.
const mountUrl = computed(() => `${window.location.origin.replace(/\/$/, '')}${urlPath.value}`)

const passwordDisplay = computed(() =>
  revealed.value ? password.value : '•'.repeat(Math.min(password.value.length, MAX_MASK)),
)

async function loadStatus() {
  try {
    const resp = await fetch('/api/webdav/status')
    if (!resp.ok) return
    const data = await resp.json()
    username.value = typeof data.username === 'string' && data.username ? data.username : 'clawbench'
    password.value = typeof data.password === 'string' ? data.password : ''
    passwordAuto.value = data.password_auto === true
    hasPassword.value = data.has_password === true
    urlPath.value = typeof data.url_path === 'string' && data.url_path ? data.url_path : '/dav/'
    sharedRoot.value = typeof data.root === 'string' ? data.root : ''
  } catch (err) {
    appLog.w(TAG, 'failed to load status', err)
  }
}

function copyValue(value: string) {
  if (!value) return
  copyText(
    value,
    () => toast.show(t('settings.items.webdavCopied'), { icon: 'success', type: 'success', duration: 2000 }),
    () => toast.show(t('settings.items.webdavCopyFailed'), { icon: 'warning', type: 'error', duration: 3000 }),
  )
}

/**
 * Open the share in a browser. Goes through the shared external-link helper:
 * a bare `window.open` is silently swallowed by the Android WebView.
 */
function openMountUrl() {
  if (!sharedRoot.value) return
  openExternalUrl(mountUrl.value)
}

function randomPassword(): string {
  const buf = new Uint32Array(PASSWORD_LENGTH)
  crypto.getRandomValues(buf)
  let out = ''
  for (const n of buf) out += PASSWORD_ALPHABET[n % PASSWORD_ALPHABET.length]
  return out
}

function fillRandom() {
  draft.value = randomPassword()
  void nextTick(() => draftInput.value?.focus())
}

async function openEditor() {
  draft.value = hasPassword.value ? password.value : ''
  savingError.value = ''
  editing.value = true
  revealed.value = true
  await nextTick()
  draftInput.value?.focus()
}

function closeEditor() {
  editing.value = false
  savingError.value = ''
}

/** Empty (or whitespace-only) means "generate one"; other spaces are kept. */
function normalizedDraft(): string {
  const value = draft.value
  return value.trim() === '' ? '' : value
}

async function savePassword() {
  if (saving.value) return
  const next = normalizedDraft()
  // Unchanged value: closing is a no-op on purpose. Re-saving an auto-generated
  // password would otherwise flip its source chip to "mine" for no reason.
  if (hasPassword.value && next === password.value) {
    closeEditor()
    return
  }
  saving.value = true
  savingError.value = ''
  try {
    await setServerValue('webdav.password', next)
    await loadStatus()
    revealed.value = false
    editing.value = false
    toast.show(t('settings.items.webdavPasswordSaved'), { icon: 'success', type: 'success', duration: 2500 })
  } catch (err) {
    savingError.value = err instanceof Error ? err.message : String(err)
  } finally {
    saving.value = false
  }
}

onMounted(loadStatus)
</script>

<style scoped>
.webdav-conn {
  /* Match SettingsItem's row inset: the card body itself has no padding. */
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.webdav-conn-intro {
  font-size: var(--font-size-sm);
  line-height: 1.5;
  color: var(--text-muted);
  margin-bottom: var(--space-2);
}

/* One value per row: label, monospace value, optional chip, actions. */
.webdav-field {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-wrap: wrap;
  min-height: calc(34 * var(--dp));
  padding: var(--space-2) var(--space-3) var(--space-2) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
}
.webdav-field-label {
  flex-shrink: 0;
  width: calc(64 * var(--dp));
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.webdav-field-value {
  flex: 1 1 auto;
  min-width: 0;
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  /* Select-all on click: a copy button exists, but selecting the text by hand
     must not require dragging across it. */
  user-select: all;
}
.webdav-field-value--masked {
  letter-spacing: calc(1 * var(--dp));
}
.webdav-field-value--empty {
  color: var(--text-muted);
  font-family: inherit;
  font-style: italic;
  white-space: normal;
}
.webdav-field-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  margin-left: auto;
}
.webdav-field-meta {
  padding-left: calc(64 * var(--dp) + var(--space-4));
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-hint);
}

/* Compact icon button used by 打开 and 修改: same footprint as the copy button
   so the three value rows stay the same height. */
.webdav-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  transition: background-color var(--duration-base), color var(--duration-base);
}
@media (hover: hover) {
  .webdav-icon-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    color: var(--text-primary);
  }
}
.webdav-icon-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}
.webdav-icon-btn:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.webdav-chip {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  height: calc(18 * var(--dp));
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: 1;
  white-space: nowrap;
}
.webdav-chip--dashed {
  background: transparent;
  border: 1px dashed var(--border-color);
  color: var(--text-muted);
}
.webdav-chip--auto {
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  color: var(--accent-color);
}

.webdav-editor {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin-top: var(--space-2);
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
}
.webdav-editor-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.webdav-editor-input {
  flex: 1 1 auto;
  min-width: 0;
  height: calc(30 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-md);
  outline: none;
}
.webdav-editor-input:focus {
  border-color: var(--accent-color);
}
.webdav-editor-hint {
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-muted);
}
.webdav-editor-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-3);
}

.webdav-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.webdav-mount-howto {
  margin-top: var(--space-2);
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-muted);
}
</style>
