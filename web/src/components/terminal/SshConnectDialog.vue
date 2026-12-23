<template>
  <!-- Connect to an SSH host. P1: nothing is saved — the credentials live only
       for this one connection (see docs/plans/2026-12-21-ssh-terminal-anywhere-design.md
       §9 P1). The dialog posts them to /api/terminal/ssh/connect, gets back a
       session id, and the panel then opens an ordinary terminal tab for it. -->
  <ModalDialog :open="open" :title="t('terminal.sshDialogTitle')" @close="close">
    <template #header>
      <span class="modal-header-icon">
        <ArrowLeftRight :size="16" />
      </span>
      <span class="modal-title">{{ t('terminal.sshDialogTitle') }}</span>
    </template>

    <div class="ssh-connect-form">
      <!-- Saved connections: ALWAYS shown (an empty list is a real state with a
           hint, not a reason to hide the whole block). Pick one and the server
           reads its address + credential itself. -->
      <div class="form-group">
        <div class="ssh-saved-head">
          <span class="form-label">{{ t('terminal.sshSavedLabel') }}</span>
          <button
            type="button"
            class="ssh-saved-manage"
            data-action="ssh-manage"
            :disabled="busy"
            @click="emit('manage')"
          >{{ t('terminal.sshSavedManage') }}</button>
        </div>
        <div v-if="saved.length === 0" class="ssh-saved-empty" data-role="saved-empty">
          {{ t('terminal.sshSavedEmpty') }}
        </div>
        <ul v-else class="ssh-saved-list" data-role="saved">
          <li
            v-for="c in saved"
            :key="c.id"
            class="ssh-saved-row"
            :class="{ selected: selectedId === c.id }"
            :data-id="c.id"
          >
            <button
              type="button"
              class="ssh-saved-pick"
              :disabled="busy || !!hostKeyMismatch"
              @click="pickSaved(c.id)"
            >
              <span class="ssh-saved-name">{{ c.name }}</span>
              <span class="ssh-saved-meta">{{ c.username }}@{{ c.host }}:{{ c.port }}</span>
            </button>
            <button
              type="button"
              class="ssh-saved-del"
              data-action="ssh-saved-delete"
              :title="t('common.delete')"
              :aria-label="t('common.delete')"
              :disabled="busy || deletingId === c.id"
              @click.stop="removeSaved(c)"
            >×</button>
          </li>
        </ul>
      </div>

      <template v-if="!selectedId">
      <div class="ssh-row">
        <div class="form-group ssh-grow">
          <label class="form-label" for="ssh-host">{{ t('terminal.sshHost') }}</label>
          <input
            id="ssh-host"
            v-model.trim="form.host"
            type="text"
            class="form-input"
            data-role="host"
            :placeholder="t('terminal.sshHostPlaceholder')"
            autocomplete="off"
            :disabled="busy"
            @keyup.enter="submit"
          />
        </div>
        <div class="form-group ssh-port">
          <label class="form-label" for="ssh-port">{{ t('terminal.sshPort') }}</label>
          <input
            id="ssh-port"
            v-model="form.port"
            type="number"
            min="1"
            max="65535"
            class="form-input"
            data-role="port"
            :disabled="busy"
            @keyup.enter="submit"
          />
        </div>
      </div>

      <div class="form-group">
        <label class="form-label" for="ssh-user">{{ t('terminal.sshUser') }}</label>
        <input
          id="ssh-user"
          v-model.trim="form.user"
          type="text"
          class="form-input"
          data-role="user"
          autocomplete="off"
          :disabled="busy"
          @keyup.enter="submit"
        />
      </div>

      <div class="form-group">
        <span class="form-label">{{ t('terminal.sshAuth') }}</span>
        <div class="ssh-auth-toggle" role="radiogroup" :aria-label="t('terminal.sshAuth')">
          <button
            type="button"
            class="ssh-auth-btn"
            :class="{ active: form.auth === 'password' }"
            role="radio"
            :aria-checked="form.auth === 'password'"
            data-auth="password"
            :disabled="busy"
            @click="form.auth = 'password'"
          >
            {{ t('terminal.sshAuthPassword') }}
          </button>
          <button
            type="button"
            class="ssh-auth-btn"
            :class="{ active: form.auth === 'key' }"
            role="radio"
            :aria-checked="form.auth === 'key'"
            data-auth="key"
            :disabled="busy"
            @click="form.auth = 'key'"
          >
            {{ t('terminal.sshAuthKey') }}
          </button>
        </div>
      </div>

      <!-- Password -->
      <div v-if="form.auth === 'password'" class="form-group">
        <label class="form-label" for="ssh-secret">{{ t('terminal.sshPassword') }}</label>
        <input
          id="ssh-secret"
          v-model="form.password"
          type="password"
          class="form-input"
          data-role="password"
          autocomplete="off"
          :disabled="busy"
          @keyup.enter="submit"
        />
      </div>

      <!-- Private key: pasted as text; a passphrase-protected key is refused
           by the server (ssh_key_invalid) rather than asked for here. -->
      <div v-else class="form-group">
        <label class="form-label" for="ssh-key">{{ t('terminal.sshPrivateKey') }}</label>
        <textarea
          id="ssh-key"
          v-model="form.privateKey"
          class="form-input form-textarea ssh-key"
          data-role="private-key"
          rows="5"
          spellcheck="false"
          :placeholder="t('terminal.sshPrivateKeyPlaceholder')"
          :disabled="busy"
        />
      </div>

      <div class="ssh-hint">{{ t('terminal.sshCredentialsHint') }}</div>
      <!-- "Save as": leave empty to connect once and save nothing. -->
      <div class="form-group">
        <label class="form-label" for="ssh-save-name">{{ t('terminal.sshSaveAs') }}</label>
        <input
          id="ssh-save-name"
          v-model.trim="form.saveName"
          type="text"
          class="form-input"
          data-role="save-name"
          :placeholder="t('terminal.sshSaveAsPlaceholder')"
          :disabled="busy"
        />
      </div>
      </template>

      <div v-if="errorText" class="form-error" role="alert" data-role="error">{{ errorText }}</div>
      <div v-if="testOk" class="ssh-hint ssh-test-ok" data-role="test-ok">{{ testOk }}</div>
      <!-- Host-key mismatch: show both fingerprints and let the user decide.
           "Accept" re-sends the connect with the confirmed fingerprint. -->
      <div v-if="hostKeyMismatch" class="ssh-hint ssh-hostkey-warn" data-role="host-key-warn">
        <div>{{ t('terminal.sshHostKeyWarn') }}</div>
        <div class="ssh-hostkey-fp">{{ t('terminal.sshHostKeyRecorded') }}: <code>{{ hostKeyMismatch.recorded }}</code></div>
        <div class="ssh-hostkey-fp">{{ t('terminal.sshHostKeySeen') }}: <code>{{ hostKeyMismatch.seen }}</code></div>
      </div>
    </div>

    <template #footer>
      <button class="fbtn" :disabled="busy" @click="close">{{ t('common.cancel') }}</button>
      <button
        v-if="hostKeyMismatch"
        class="fbtn fbtn-danger"
        data-action="ssh-accept-host-key"
        :disabled="busy"
        @click="acceptNewHostKey"
      >
        {{ t('terminal.sshHostKeyAccept') }}
      </button>
      <button
        v-else-if="!selectedId"
        class="fbtn"
        data-action="ssh-test"
        :disabled="busy"
        @click="testConnection"
      >
        {{ t('terminal.sshTest') }}
      </button>
      <button v-if="!hostKeyMismatch" class="fbtn fbtn-primary" data-action="ssh-connect" :disabled="busy" @click="submit">
        <LoadingIndicator v-if="busy" size="sm" inline />
        <span v-else>{{ t('terminal.sshConnect') }}</span>
      </button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { ArrowLeftRight } from 'lucide-vue-next'
import { apiDelete, apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import '@/assets/item-edit-form.css'

const props = defineProps<{
  open: boolean
  /** Initial terminal size, so the remote PTY starts at the real size. */
  cols?: number
  rows?: number
}>()

const emit = defineEmits<{
  close: []
  connected: [payload: {
    sessionId: string
    title: string
    /** Set when a saved connection was used, so the caller can remember it. */
    recent?: { kind: 'ssh'; id: string; name: string; target: string }
  }]
  /** The user asked for the connection manager (list + create / edit / delete). */
  manage: []
}>()

const { t } = useI18n()

const form = reactive({
  host: '',
  port: 22,
  user: '',
  auth: 'password' as 'password' | 'key',
  password: '',
  privateKey: '',
  saveName: '',
})

/** The last "test connection" outcome (shown as a green line when ok). */
const testOk = ref('')

const busy = ref(false)
const errorText = ref('')
const deletingId = ref('')

interface SavedConnection {
  id: string
  name: string
  host: string
  port: number
  username: string
  auth: 'password' | 'key'
  has_secret: boolean
}

const saved = ref<SavedConnection[]>([])
/** When non-empty the server reads the address + credential from the record. */
const selectedId = ref('')
/** A ssh_host_key_changed answer: the two fingerprints to show and compare. */
const hostKeyMismatch = ref<{ seen: string; recorded: string } | null>(null)

async function loadSaved() {
  try {
    const res = await apiGet<{ items: SavedConnection[] }>('/api/ssh-connections')
    saved.value = res.items ?? []
  } catch (e) {
    // No saved connections is not an error for this dialog: the form still
    // works (the P1 ad-hoc path).
    appLog.w('SshConnectDialog', 'loading saved connections failed', e)
    saved.value = []
  }
}

/** Map a server errcode to its localized sentence. */
function messageForCode(code: string): string {
  switch (code) {
    case 'ssh_unreachable': return t('terminal.sshUnreachable')
    case 'ssh_auth_failed': return t('terminal.sshAuthFailed')
    case 'ssh_key_invalid': return t('terminal.sshKeyInvalid')
    case 'ssh_handshake_failed': return t('terminal.sshHandshakeFailed')
    case 'ssh_session_ended': return t('terminal.sshSessionEnded')
    case 'session_limit': return t('terminal.sshSessionLimit')
    default: return t('terminal.sshSessionFailed')
  }
}

/** Client-side validation; returns an error message or ''. */
function validate(): string {
  if (!form.host) return t('terminal.sshMissingHost')
  const port = Number(form.port)
  if (!Number.isFinite(port) || port < 1 || port > 65535) return t('terminal.sshBadPort')
  if (!form.user) return t('terminal.sshMissingUser')
  if (form.auth === 'key') {
    if (!form.privateKey.trim()) return t('terminal.sshMissingKey')
  } else if (!form.password) {
    return t('terminal.sshMissingPassword')
  }
  return ''
}

// A fresh dialog each time it opens: a previous host/password must not leak
// into the next connection.
watch(() => props.open, (isOpen) => {
  if (isOpen) {
    form.host = ''
    form.port = 22
    form.user = ''
    form.auth = 'password'
    form.password = ''
    form.privateKey = ''
    form.saveName = ''
    testOk.value = ''
    errorText.value = ''
    busy.value = false
    selectedId.value = ''
    hostKeyMismatch.value = null
    void loadSaved()
  }
}, { immediate: true })

// Picking another connection invalidates a pending fingerprint confirmation:
// the fingerprint that was shown belongs to the previous record, and the
// "accept" button would otherwise confirm it against the newly chosen one.
watch(selectedId, () => {
  hostKeyMismatch.value = null
})

/** Pick a saved connection: the server reads its address + credential itself. */
function pickSaved(id: string) {
  if (busy.value || hostKeyMismatch.value) return
  // Toggling the same row back to the manual form is the "connect another
  // machine" path.
  selectedId.value = selectedId.value === id ? '' : id
}

/** Delete one saved connection from the list (its credential goes with it). */
async function removeSaved(c: SavedConnection) {
  if (busy.value || deletingId.value) return
  deletingId.value = c.id
  try {
    await apiDelete(`/api/ssh-connections/${c.id}`)
    if (selectedId.value === c.id) selectedId.value = ''
    await loadSaved()
  } catch (e) {
    appLog.w('SshConnectDialog', 'delete saved connection failed', e)
    errorText.value = e instanceof Error && e.message ? e.message : t('terminal.sshSessionFailed')
  } finally {
    deletingId.value = ''
  }
}

function close() {
  if (busy.value) return
  emit('close')
}

interface ConnectResponse {
  ok: boolean
  sessionId?: string
  errcode?: string
  error?: string
  /** Set when an ad-hoc connect also saved the connection ("Save as"). */
  connection_id?: string
  /** Fingerprints reported on a host-key mismatch (or after a connect). */
  seen_host_key?: string
  recorded_host_key?: string
}

/** The tab title: the saved connection's name, or user@host for an ad-hoc one. */
function titleForSubmit(): string {
  if (selectedId.value) {
    const c = saved.value.find((x) => x.id === selectedId.value)
    if (c) return `${c.username}@${c.host}`
  }
  return `${form.user}@${form.host}`
}

/** The "recent connection" record for this connect, or undefined if nothing is saved. */
function recentForSubmit(savedId?: string): { kind: 'ssh'; id: string; name: string; target: string } | undefined {
  const id = selectedId.value || savedId || ''
  if (!id) return undefined
  const c = saved.value.find((x) => x.id === id)
  if (!c) {
    // Saved just now by "Save as": the list was loaded before the save.
    return { kind: 'ssh', id, name: form.saveName || `${form.user}@${form.host}`, target: `${form.user}@${form.host}:${Number(form.port) || 22}` }
  }
  return { kind: 'ssh', id: c.id, name: c.name, target: `${c.username}@${c.host}:${c.port}` }
}

/** "Test connection": handshake + auth only (no tab, no fingerprint recorded). */
async function testConnection() {
  if (busy.value) return
  const invalid = validate()
  if (invalid) {
    errorText.value = invalid
    return
  }
  errorText.value = ''
  testOk.value = ''
  busy.value = true
  try {
    const body: Record<string, unknown> = {
      host: form.host,
      port: Number(form.port),
      user: form.user,
      auth: form.auth,
      test: true,
    }
    if (form.auth === 'key') body.private_key = form.privateKey
    else body.password = form.password
    const res = await apiPost<ConnectResponse>('/api/terminal/ssh/connect', body)
    if (!res.ok) {
      errorText.value = messageForCode(res.errcode || '')
      return
    }
    testOk.value = t('terminal.sshTestOk')
  } catch (e) {
    appLog.w('SshConnectDialog', 'ssh test failed', e)
    errorText.value = e instanceof Error && e.message ? e.message : t('terminal.sshSessionFailed')
  } finally {
    busy.value = false
  }
}

async function submit() {
  if (busy.value) {
    return
  }
  // A saved connection needs no form fields.
  if (!selectedId.value) {
    const invalid = validate()
    if (invalid) {
      errorText.value = invalid
      return
    }
  }
  errorText.value = ''
  hostKeyMismatch.value = null
  busy.value = true
  try {
    let body: Record<string, unknown>
    if (selectedId.value) {
      body = { connection_id: selectedId.value }
    } else {
      body = {
        host: form.host,
        port: Number(form.port),
        user: form.user,
        auth: form.auth,
        cols: props.cols && props.cols > 0 ? props.cols : undefined,
        rows: props.rows && props.rows > 0 ? props.rows : undefined,
      }
      if (form.auth === 'key') body.private_key = form.privateKey
      else body.password = form.password
      if (form.saveName) body.save_name = form.saveName
    }

    const res = await apiPost<ConnectResponse>('/api/terminal/ssh/connect', body)

    if (!res.ok || !res.sessionId) {
      if (res.errcode === 'ssh_host_key_changed') {
        // Show both fingerprints so the user can decide; the footer swaps to
        // the "accept" button which re-sends with the confirmation.
        hostKeyMismatch.value = {
          seen: res.seen_host_key || '',
          recorded: res.recorded_host_key || '',
        }
        errorText.value = ''
        return
      }
      errorText.value = messageForCode(res.errcode || '')
      return
    }
    emit('connected', {
      sessionId: res.sessionId,
      title: titleForSubmit(),
      recent: recentForSubmit(res.connection_id),
    })
  } catch (e) {
    // A 4xx/5xx (bad body, not logged in, terminal disabled) rejects here.
    // The request-level message is already localized by the server.
    appLog.w('SshConnectDialog', 'ssh connect request failed', e)
    errorText.value = e instanceof Error && e.message ? e.message : t('terminal.sshSessionFailed')
  } finally {
    busy.value = false
  }
}

/** The user confirmed a changed host key: re-send naming the fingerprint. */
async function acceptNewHostKey() {
  if (busy.value || !hostKeyMismatch.value || !selectedId.value) return
  busy.value = true
  errorText.value = ''
  try {
    const res = await apiPost<ConnectResponse>('/api/terminal/ssh/connect', {
      connection_id: selectedId.value,
      accept_new_host_key: true,
      accept_host_key_fingerprint: hostKeyMismatch.value.seen,
    })
    if (!res.ok || !res.sessionId) {
      hostKeyMismatch.value = {
        seen: res.seen_host_key || hostKeyMismatch.value.seen,
        recorded: res.recorded_host_key || hostKeyMismatch.value.recorded,
      }
      // A failure here may NOT be a fingerprint problem at all (the host could
      // have gone away between the two attempts) — surface it, otherwise the
      // user sees the same panel again and thinks the button is broken.
      if (res.errcode && res.errcode !== 'ssh_host_key_changed') {
        errorText.value = messageForCode(res.errcode)
      }
      return
    }
    hostKeyMismatch.value = null
    emit('connected', {
      sessionId: res.sessionId,
      title: titleForSubmit(),
      recent: recentForSubmit(res.connection_id),
    })
  } catch (e) {
    appLog.w('SshConnectDialog', 'accept new host key failed', e)
    errorText.value = e instanceof Error && e.message ? e.message : t('terminal.sshSessionFailed')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.ssh-connect-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
}
.ssh-row {
  display: flex;
  gap: var(--space-3);
  align-items: flex-start;
}
.ssh-grow { flex: 1; min-width: 0; }
.ssh-port { width: 96px; flex: none; }
.ssh-connect-form .form-group { display: flex; flex-direction: column; gap: var(--space-1); }

/* Saved connections: an always-visible list (not a hidden <select>). */
.ssh-saved-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-2);
}
.ssh-saved-manage {
  border: 0;
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-xs);
  cursor: pointer;
  padding: 0;
}
.ssh-saved-manage:disabled { opacity: .5; cursor: not-allowed; }
.ssh-saved-empty {
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.6;
}
.ssh-saved-list {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}
.ssh-saved-row {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  border-bottom: 1px solid var(--border-color);
}
.ssh-saved-row:last-child { border-bottom: 0; }
.ssh-saved-row.selected { background: color-mix(in srgb, var(--accent-color) 10%, transparent); }
.ssh-saved-pick {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
  text-align: left;
  border: 0;
  background: transparent;
  padding: var(--space-2) var(--space-3);
  cursor: pointer;
  color: inherit;
}
.ssh-saved-pick:disabled { opacity: .5; cursor: not-allowed; }
.ssh-saved-name { font-size: var(--font-size-sm); font-weight: var(--font-weight-medium); color: var(--text-primary); }
.ssh-saved-meta { font-family: var(--font-mono); font-size: var(--font-size-2xs); color: var(--text-secondary); }
.ssh-saved-del {
  flex: none;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-2xl);
  line-height: 1;
  cursor: pointer;
}
.ssh-saved-del:hover { background: var(--bg-tertiary, rgba(0,0,0,.06)); color: #e53e3e; }
.ssh-saved-del:disabled { opacity: .4; cursor: not-allowed; }
.ssh-auth-toggle {
  display: flex;
  gap: var(--space-2);
}
.ssh-auth-btn {
  flex: 1;
  height: calc(34 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.ssh-auth-btn.active {
  border-color: var(--accent-color);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
.ssh-key {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  resize: vertical;
}
.ssh-hint {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}
</style>
