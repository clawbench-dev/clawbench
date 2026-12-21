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
      <div v-if="errorText" class="form-error" role="alert" data-role="error">{{ errorText }}</div>
    </div>

    <template #footer>
      <button class="fbtn" :disabled="busy" @click="close">{{ t('common.cancel') }}</button>
      <button class="fbtn fbtn-primary" data-action="ssh-connect" :disabled="busy" @click="submit">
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
import { apiPost } from '@/utils/api'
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
  connected: [payload: { sessionId: string; title: string }]
}>()

const { t } = useI18n()

const form = reactive({
  host: '',
  port: 22,
  user: '',
  auth: 'password' as 'password' | 'key',
  password: '',
  privateKey: '',
})

const busy = ref(false)
const errorText = ref('')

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
    errorText.value = ''
    busy.value = false
  }
})

function close() {
  if (busy.value) return
  emit('close')
}

async function submit() {
  if (busy.value) return
  const invalid = validate()
  if (invalid) {
    errorText.value = invalid
    return
  }
  errorText.value = ''
  busy.value = true
  try {
    const body: Record<string, unknown> = {
      host: form.host,
      port: Number(form.port),
      user: form.user,
      auth: form.auth,
      cols: props.cols && props.cols > 0 ? props.cols : undefined,
      rows: props.rows && props.rows > 0 ? props.rows : undefined,
    }
    if (form.auth === 'key') body.private_key = form.privateKey
    else body.password = form.password

    const res = await apiPost<{
      ok: boolean
      sessionId?: string
      errcode?: string
      error?: string
    }>('/api/terminal/ssh/connect', body)

    if (!res.ok || !res.sessionId) {
      errorText.value = messageForCode(res.errcode || '')
      return
    }
    const title = `${form.user}@${form.host}`
    emit('connected', { sessionId: res.sessionId, title })
  } catch (e) {
    // A 4xx/5xx (bad body, not logged in, terminal disabled) rejects here.
    // The request-level message is already localized by the server.
    appLog.w('SshConnectDialog', 'ssh connect request failed', e)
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
.ssh-auth-toggle {
  display: flex;
  gap: var(--space-2);
}
.ssh-auth-btn {
  flex: 1;
  height: var(--control-height, 34px);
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
