<template>
  <!-- Open a serial mapping as a terminal tab (design §5 A: a serial port is
       shown raw in an ordinary terminal tab). The dialog lists the `serial`
       mappings from /api/proxy/ports; picking one posts `{ local_port }` to
       /api/terminal/serial/connect and opens a tab for the returned session. -->
  <ModalDialog :open="open" :title="t('terminal.serialDialogTitle')" @close="close">
    <template #header>
      <span class="modal-header-icon">
        <Cable :size="16" />
      </span>
      <span class="modal-title">{{ t('terminal.serialDialogTitle') }}</span>
    </template>

    <div class="ssh-connect-form">
      <div v-if="loading" class="ssh-hint">{{ t('terminal.serialLoading') }}</div>
      <div v-else-if="items.length === 0" class="ssh-hint" data-role="serial-none">{{ t('terminal.serialNone') }}</div>
      <template v-else>
        <div class="form-group">
          <label class="form-label" for="serial-mapping">{{ t('terminal.serialPick') }}</label>
          <select id="serial-mapping" v-model="selected" class="form-input" data-role="serial-mapping">
            <option value="">{{ t('terminal.serialPickNone') }}</option>
            <option v-for="m in items" :key="m.localPort" :value="m.localPort">
              {{ m.name }} (127.0.0.1:{{ m.localPort }}){{ m.target ? ' — ' + m.target : '' }}
            </option>
          </select>
        </div>
      </template>

      <div v-if="errorText" class="ssh-error" role="alert" data-role="error">{{ errorText }}</div>
    </div>

    <template #footer>
      <button class="fbtn" :disabled="busy" @click="close">{{ t('common.cancel') }}</button>
      <button class="fbtn fbtn-primary" data-action="serial-connect" :disabled="busy || !selected" @click="submit">
        <LoadingIndicator v-if="busy" size="sm" inline />
        <span v-else>{{ t('terminal.serialConnect') }}</span>
      </button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { Cable } from 'lucide-vue-next'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import '@/assets/item-edit-form.css'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{
  close: []
  connected: [payload: {
    sessionId: string
    title: string
    recent?: {
      kind: 'serial'
      id: string
      name: string
      target: string
      mappingLocalPort: number
    }
  }]
}>()

const { t } = useI18n()

interface SerialMappingOption {
  localPort: number
  name: string
  target?: string
}

interface ForwardedPortRow {
  localPort: number
  name?: string
  protocol?: string
  enabled?: boolean
  serial?: { port?: string; usb?: { vid?: number; pid?: number }; baud?: number; dataBits?: number; parity?: string; stopBits?: number }
}

const items = ref<SerialMappingOption[]>([])
const loading = ref(false)
const busy = ref(false)
const selected = ref<number | string>('')
const errorText = ref('')

const SERIAL_ERROR_KEYS: Record<string, string> = {
  serial_device_offline: 'terminal.serialDeviceOffline',
  device_offline: 'terminal.serialDeviceOffline',
  serial_unsupported: 'terminal.serialUnsupported',
  serial_refused: 'terminal.serialRefused',
  serial_busy: 'terminal.serialBusy',
}

function serialTarget(row: ForwardedPortRow): string | undefined {
  const s = row.serial
  if (!s) return undefined
  const path = s.port || (s.usb ? `usb:${s.usb.vid ?? '?'}:${s.usb.pid ?? '?'}` : '')
  if (!path) return undefined
  const parity = String(s.parity || 'none')[0].toUpperCase()
  return `${path} · ${s.baud ?? 115200} ${s.dataBits ?? 8}${parity}${s.stopBits ?? 1}`
}

async function load() {
  loading.value = true
  errorText.value = ''
  items.value = []
  try {
    const res = await apiGet<{ ports: ForwardedPortRow[] }>('/api/proxy/ports')
    items.value = (res.ports ?? [])
      .filter((p) => p.protocol === 'serial' && p.enabled !== false)
      .map((p) => ({ localPort: p.localPort, name: p.name || `#${p.localPort}`, target: serialTarget(p) }))
  } catch (e) {
    appLog.w('SerialConnectDialog', 'loading serial mappings failed', e)
  } finally {
    loading.value = false
  }
}

watch(
  () => props.open,
  (isOpen) => {
    if (isOpen) {
      selected.value = ''
      errorText.value = ''
      busy.value = false
      void load()
    }
  },
  { immediate: true },
)

function close() {
  if (busy.value) return
  emit('close')
}

async function submit() {
  if (busy.value || selected.value === '') return
  const localPort = Number(selected.value)
  const pick = items.value.find((i) => i.localPort === localPort)
  if (!pick) return
  busy.value = true
  errorText.value = ''
  try {
    const res = await apiPost<{ ok: boolean; sessionId?: string; errcode?: string; error?: string }>(
      '/api/terminal/serial/connect',
      { local_port: localPort },
    )
    if (!res.ok || !res.sessionId) {
      const key = SERIAL_ERROR_KEYS[res.errcode ?? ''] || 'terminal.serialRefused'
      errorText.value = t(key)
      return
    }
    emit('connected', {
      sessionId: res.sessionId,
      title: pick.name || t('terminal.serialDialogTitle'),
      recent: {
        kind: 'serial',
        id: String(pick.localPort),
        name: pick.name,
        target: pick.target ? `127.0.0.1:${pick.localPort} · ${pick.target}` : `127.0.0.1:${pick.localPort}`,
        mappingLocalPort: pick.localPort,
      },
    })
  } catch (e) {
    errorText.value = e instanceof Error && e.message ? e.message : t('terminal.serialRefused')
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
.ssh-hint {
  font-size: 0.85rem;
  color: var(--text-muted);
}
.ssh-error {
  color: #e53e3e;
  font-size: 0.85rem;
}
</style>
