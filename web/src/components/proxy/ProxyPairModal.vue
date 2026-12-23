<template>
  <ModalDialog :open="open" @close="handleClose">
    <template #header>
      <Link2 :size="16" class="modal-header-icon" />
      <span class="modal-title">{{ t('proxy.pairTitle') }}</span>
    </template>

    <div class="pair-content">
      <div class="pair-field">
        <label class="pair-label" for="pair-name">{{ t('proxy.pairNameLabel') }}</label>
        <input
          id="pair-name"
          v-model="name"
          type="text"
          class="pair-input"
          :placeholder="t('proxy.pairNamePlaceholder')"
          maxlength="100"
        />
        <div class="pair-hint">{{ t('proxy.pairNameHint') }}</div>
      </div>

      <div v-if="error" class="pair-error" role="alert" data-role="pair-error">{{ error }}</div>

      <div v-if="code" class="pair-box" data-role="pair-box">
        <div class="pair-box-head">
          <span class="pair-box-title">{{ t('proxy.pairCodeLabel') }}</span>
          <span v-if="expiresAt" class="pair-expires">{{ t('proxy.pairExpires', { time: formatTime(expiresAt) }) }}</span>
          <button type="button" class="pair-link" data-action="pair-regenerate" :disabled="busy" @click="generate">
            {{ t('proxy.pairRegenerate') }}
          </button>
        </div>
        <div class="pair-code-row">
          <code class="pair-code" data-role="pair-code">{{ code }}</code>
          <CopyButton :text="code" :size="13" :label="t('proxy.pairCopyCode')" class="pair-copy" />
        </div>
        <div class="pair-hint">{{ t('proxy.pairRunHint') }}</div>
        <div class="pair-cmd-row">
          <code class="pair-cmd" data-role="pair-cmd">{{ pairCommand }}</code>
          <CopyButton :text="pairCommand" :size="13" :label="t('proxy.pairCopyCmd')" class="pair-copy" />
        </div>
        <div v-if="fingerprint" class="pair-hint" data-role="pair-fingerprint-hint">{{ t('proxy.pairFingerprintHint') }}</div>
        <div class="pair-hint">{{ t('proxy.pairOnceHint') }}</div>
      </div>
    </div>

    <template #footer>
      <button type="button" class="fbtn" @click="handleClose">{{ t('proxy.pairClose') }}</button>
      <button type="button" class="fbtn fbtn-primary" data-action="pair-generate" :disabled="busy" @click="generate">
        {{ busy ? '…' : t('proxy.pairGenerate') }}
      </button>
    </template>
  </ModalDialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import { Link2 } from 'lucide-vue-next'
import { apiPost } from '@/utils/api'
import { formatDateTime, formatDateTimeWithYear } from '@/utils/format'
import { appLog } from '@/utils/appLog'
import { useToast } from '@/composables/useToast.ts'

const { t } = useI18n()
const toast = useToast()

const props = defineProps({
  open: { type: Boolean, default: false },
})
const emit = defineEmits(['close', 'paired'])

const name = ref('')
const code = ref('')
const expiresAt = ref('')
const fingerprint = ref('')
const busy = ref(false)
const error = ref('')

// Always the origin the user is talking to: the bridge must dial this server.
// When the server pins its self-signed certificate, the fingerprint is passed
// along so the bridge verifies the certificate itself instead of asking the
// user to compare it by hand.
const pairCommand = computed(() => {
  const origin = typeof window !== 'undefined' ? window.location.origin : ''
  const base = `clawbench-bridge pair --server ${origin} --code ${code.value}`
  return fingerprint.value ? `${base} --fingerprint "${fingerprint.value}"` : base
})

function formatTime(value) {
  if (!value) return ''
  try {
    return formatDateTimeWithYear(value) || formatDateTime(value)
  } catch {
    return value
  }
}

watch(() => props.open, (isOpen) => {
  if (!isOpen) return
  name.value = ''
  code.value = ''
  expiresAt.value = ''
  fingerprint.value = ''
  error.value = ''
  busy.value = false
})

async function generate() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await apiPost('/api/connections/pairing-codes', {})
    if (!res?.code) throw new Error(t('proxy.pairFailed'))
    code.value = res.code
    expiresAt.value = res.expires_at || ''
    fingerprint.value = res.fingerprint || ''
    emit('paired')
    toast.show(t('proxy.pairGenerated'), { icon: 'success', type: 'success' })
  } catch (e) {
    appLog.w('ProxyPanel', 'creating pairing code failed', e)
    error.value = e instanceof Error && e.message ? e.message : t('proxy.pairFailed')
  } finally {
    busy.value = false
  }
}

function handleClose() {
  if (busy.value) return
  emit('close')
}
</script>

<style scoped>
.pair-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-5);
}

.pair-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.pair-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
}

.pair-input {
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-md);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  font-family: inherit;
  box-sizing: border-box;
}

.pair-input:focus {
  outline: none;
  border-color: var(--accent-color, #0066cc);
}

.pair-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.45;
}

.pair-error {
  font-size: var(--font-size-sm);
  color: var(--color-red, #dc2626);
  background: rgba(239, 68, 68, 0.08);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-xs);
}

.pair-box {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  border-radius: var(--radius-md);
  border: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #f8f9fa);
}

.pair-box-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.pair-box-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
}

.pair-expires {
  font-size: var(--font-size-2xs);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: rgba(245, 158, 11, 0.14);
  color: var(--color-orange, #b45309);
}

.pair-link {
  margin-left: auto;
  border: none;
  background: none;
  padding: 0;
  color: var(--accent-color, #0066cc);
  font-size: var(--font-size-xs);
  cursor: pointer;
  font-family: inherit;
}

.pair-link:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.pair-code-row,
.pair-cmd-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  border: 1px solid var(--border-color, #e5e5e5);
}

.pair-code {
  flex: 1;
  font-family: var(--font-mono);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  letter-spacing: calc(1 * var(--dp));
  color: var(--text-primary, #1a1a1a);
  word-break: break-all;
}

.pair-cmd {
  flex: 1;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-primary, #1a1a1a);
  word-break: break-all;
}

.pair-copy {
  flex-shrink: 0;
}
</style>
