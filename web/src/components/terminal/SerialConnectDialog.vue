<template>
  <!-- Open a serial port on a device as a terminal tab (design §5 A: a serial
       port is shown raw in an ordinary terminal tab). The dialog lists the
       serial services the user registered, grouped by device; picking one posts
       to /api/terminal/serial/connect and opens a tab for the returned session. -->
  <ModalDialog :open="open" :title="t('terminal.serialDialogTitle')" @close="close">
    <template #header>
      <span class="modal-header-icon">
        <Cable :size="16" />
      </span>
      <span class="modal-title">{{ t('terminal.serialDialogTitle') }}</span>
    </template>

    <div class="ssh-connect-form">
      <div v-if="loading" class="ssh-hint">{{ t('terminal.serialLoading') }}</div>
      <div v-else-if="items.length === 0" class="ssh-hint">{{ t('terminal.serialNone') }}</div>
      <template v-else>
        <div class="form-group">
          <label class="form-label" for="serial-service">{{ t('terminal.serialPick') }}</label>
          <select id="serial-service" v-model="selected" class="form-input" data-role="serial-service">
            <option value="">{{ t('terminal.serialPickNone') }}</option>
            <option v-for="s in items" :key="s.serviceId" :value="s.serviceId">
              {{ s.deviceName }} — {{ s.name }}{{ s.target ? ' (' + s.target + ')' : '' }}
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
      deviceId: string
      serviceId: string
    }
  }]
}>()

const { t } = useI18n()

interface SerialServiceOption {
  deviceId: string
  deviceName: string
  serviceId: string
  name: string
  target?: string
}

interface DeviceItem {
  id: string
  name: string
  capabilities?: string[]
  online?: boolean
}
interface ServiceItem {
  id: string
  name: string
  protocol: string
  target?: string
  enabled?: boolean
}

const items = ref<SerialServiceOption[]>([])
const loading = ref(false)
const busy = ref(false)
const selected = ref('')
const errorText = ref('')

const SERIAL_ERROR_KEYS: Record<string, string> = {
  serial_device_offline: 'terminal.serialDeviceOffline',
  serial_unsupported: 'terminal.serialUnsupported',
  serial_refused: 'terminal.serialRefused',
}

async function load() {
  loading.value = true
  errorText.value = ''
  items.value = []
  try {
    const res = await apiGet<{ devices: DeviceItem[] }>('/api/connections/devices')
    const devices = (res.devices ?? []).filter((d) => (d.capabilities ?? []).includes('serial'))
    const out: SerialServiceOption[] = []
    for (const d of devices) {
      try {
        const svc = await apiGet<{ services: ServiceItem[] }>(
          `/api/connections/services?device_id=${encodeURIComponent(d.id)}`,
        )
        for (const s of svc.services ?? []) {
          if (s.protocol !== 'serial' || s.enabled === false) continue
          out.push({ deviceId: d.id, deviceName: d.name, serviceId: s.id, name: s.name, target: s.target })
        }
      } catch (e) {
        appLog.w('SerialConnectDialog', 'loading services failed', e)
      }
    }
    items.value = out
  } catch (e) {
    appLog.w('SerialConnectDialog', 'loading devices failed', e)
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
  if (busy.value || !selected.value) return
  const pick = items.value.find((i) => i.serviceId === selected.value)
  if (!pick) return
  busy.value = true
  errorText.value = ''
  try {
    const res = await apiPost<{ ok: boolean; sessionId?: string; errcode?: string; error?: string }>(
      '/api/terminal/serial/connect',
      { device_id: pick.deviceId, service_id: pick.serviceId },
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
        id: pick.deviceId + ':' + pick.serviceId,
        name: pick.name,
        target: pick.target ? `${pick.deviceName} · ${pick.target}` : pick.deviceName,
        deviceId: pick.deviceId,
        serviceId: pick.serviceId,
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
