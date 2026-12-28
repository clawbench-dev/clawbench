<template>
  <ModalDialog :open="open" @close="handleClose">
    <template #header>
      <Server :size="16" class="modal-header-icon" />
      <span class="modal-title">{{ isEdit ? t('proxy.formEditTitle') : t('proxy.formAddTitle') }}</span>
    </template>

    <div ref="formRoot" class="map-form">
      <div v-if="error" class="map-form-error" role="alert" data-role="form-error">{{ error }}</div>

      <!-- 0. Name (first: naming comes first) -->
      <div class="map-field">
        <label class="map-label" for="map-name">{{ t('proxy.formName') }}</label>
        <input
          id="map-name"
          v-model="form.name"
          type="text"
          class="map-input"
          data-role="name"
          :placeholder="t('proxy.formNamePlaceholder')"
        />
      </div>

      <!-- 1. Direction -->
      <div class="map-field">
        <div class="map-label-row">
          <label class="map-label" for="map-direction">{{ t('proxy.formDirection') }}</label>
          <button
            type="button"
            class="map-examples-link"
            data-action="proxy-direction-examples"
            @click="examplesOpen = true"
          >{{ t('proxy.formDirectionExamples') }}</button>
        </div>
        <select id="map-direction" v-model="form.direction" class="map-select" data-role="direction" :disabled="isEdit">
          <option value="forward">{{ t('proxy.formDirectionForward') }}</option>
          <option value="reverse">{{ t('proxy.formDirectionReverse') }}</option>
        </select>
        <div class="map-info-banner" data-role="direction-banner" role="note">
          <Info :size="14" class="map-info-banner-icon" aria-hidden="true" />
          <span>{{ form.direction === 'reverse' ? t('proxy.formDirectionReverseTip') : t('proxy.formDirectionForwardTip') }}</span>
        </div>
      </div>

      <!-- 2. Device: this client, or another client / bridge (one picker, both directions) -->
      <div class="map-field">
        <label class="map-label" for="map-device">{{ t('proxy.formDevice') }}</label>
        <div data-role="device" class="map-device-select">
          <MenuSelect
            ref="deviceSelectRef"
            :model-value="form.deviceId"
            :options="deviceSelectOptions"
            block
            :match-trigger-width="true"
            :menu-width="320"
            @update:model-value="(v) => pickDevice(String(v))"
          >
            <template #trigger="{ open }">
              <span class="map-device-face">
                <span class="map-device-dot" :class="{ on: selectedDevice.online }" aria-hidden="true"></span>
                <span class="menu-select-label">{{ selectedDevice.name }}</span>
                <span v-for="tag in selectedDevice.tags" :key="tag" class="map-device-tag">{{ tag }}</span>
                <ChevronDown class="menu-select-caret" :class="{ 'is-open': open }" :size="14" />
              </span>
            </template>
            <template #options>
              <button
                v-for="d in deviceOptions"
                :key="d.value"
                type="button"
                class="menu-select-item map-device-option"
                :class="{ active: form.deviceId === d.value }"
                :data-device-id="d.value"
                :title="d.name"
                @click="pickDevice(d.value)"
              >
                <span class="map-device-option-face">
                  <span class="map-device-dot" :class="{ on: d.online }" aria-hidden="true"></span>
                  <span class="menu-select-item-label">{{ d.name }}</span>
                  <span v-for="tag in d.tags" :key="tag" class="map-device-tag">{{ tag }}</span>
                </span>
                <Check v-if="form.deviceId === d.value" class="menu-select-item-check" :size="14" />
              </button>
            </template>
          </MenuSelect>
        </div>
        <div class="map-info-banner" data-role="peer-banner" role="note">
          <Info :size="14" class="map-info-banner-icon" aria-hidden="true" />
          <span>{{ t('proxy.formDeviceHint') }}</span>
        </div>
        <div v-if="selectedDeviceOffline" class="map-hint" data-role="device-offline">{{ t('proxy.formDeviceOfflineHint') }}</div>
      </div>

      <!-- 3. Target picker (a device mapping can reuse a known target) -->
      <div v-if="useBridge && !isEdit && targetOptions.length > 0" class="map-field">
        <label class="map-label" for="map-target">{{ t('proxy.formTargetPick') }}</label>
        <select id="map-target" v-model="form.targetPick" class="map-select" data-role="target">
          <option value="__manual">{{ t('proxy.formTargetManual') }}</option>
          <option v-for="opt in targetOptions" :key="opt.key" :value="opt.key">{{ opt.label }}</option>
        </select>
        <div class="map-hint">{{ t('proxy.formTargetPickHint') }}</div>
      </div>

      <!-- 4. Protocol -->
      <div class="map-field">
        <label class="map-label" for="map-protocol">{{ t('proxy.formProtocol') }}</label>
        <select id="map-protocol" v-model="form.protocol" class="map-select" data-role="protocol">
          <option value="tcp">TCP — {{ t('proxy.formProtoTcpHint') }}</option>
          <option value="serial" :disabled="!serialAllowed">serial — {{ t('proxy.formProtoSerialHint') }}</option>
        </select>
      </div>

      <!-- Target host / port: one field per row, explanation in a banner -->
      <template v-if="!isSerial && showHostPort">
        <div class="map-field">
          <label class="map-label" for="map-host">{{ t('proxy.formTargetHost') }}</label>
          <input id="map-host" v-model="form.host" type="text" class="map-input" data-role="host" placeholder="127.0.0.1" />
          <div class="map-info-banner" data-role="host-banner" role="note">
            <Info :size="14" class="map-info-banner-icon" aria-hidden="true" />
            <span>{{ form.direction === 'reverse' ? t('proxy.formTargetHostHint') : t('proxy.formTargetHostHintForward') }}</span>
          </div>
        </div>
        <div class="map-field">
          <label class="map-label" for="map-port">{{ t('proxy.formTargetPort') }}</label>
          <input id="map-port" v-model="form.port" type="number" min="1" max="65535" class="map-input" data-role="port" placeholder="1–65535" />
          <div class="map-info-banner" data-role="port-banner" role="note">
            <Info :size="14" class="map-info-banner-icon" aria-hidden="true" />
            <span>{{ form.direction === 'reverse' ? t('proxy.formTargetPortHint') : t('proxy.formTargetPortHintForward') }}</span>
          </div>
        </div>
      </template>

      <!-- Serial spec fields -->
      <div v-if="isSerial" class="map-serial" data-role="serial-fields">
        <div class="map-grid-2">
          <div class="map-field">
            <label class="map-label" for="map-serial-port">{{ t('proxy.formSerialPort') }} *</label>
            <input
              id="map-serial-port"
              v-model="form.serialPort"
              type="text"
              class="map-input"
              data-role="serial-port"
              :placeholder="t('proxy.formSerialPortPlaceholder')"
            />
          </div>
          <div class="map-field">
            <label class="map-label" for="map-baud">{{ t('proxy.formBaud') }}</label>
            <input id="map-baud" v-model="form.baud" type="number" class="map-input" data-role="baud" />
          </div>
        </div>
        <div class="map-grid-3">
          <div class="map-field">
            <label class="map-label" for="map-databits">{{ t('proxy.formDataBits') }}</label>
            <select id="map-databits" v-model="form.dataBits" class="map-select" data-role="data-bits">
              <option value="8">8</option>
              <option value="7">7</option>
              <option value="6">6</option>
              <option value="5">5</option>
            </select>
          </div>
          <div class="map-field">
            <label class="map-label" for="map-parity">{{ t('proxy.formParity') }}</label>
            <select id="map-parity" v-model="form.parity" class="map-select" data-role="parity">
              <option value="none">none</option>
              <option value="even">even</option>
              <option value="odd">odd</option>
            </select>
          </div>
          <div class="map-field">
            <label class="map-label" for="map-stopbits">{{ t('proxy.formStopBits') }}</label>
            <select id="map-stopbits" v-model="form.stopBits" class="map-select" data-role="stop-bits">
              <option value="1">1</option>
              <option value="2">2</option>
            </select>
          </div>
        </div>
        <div class="map-grid-2">
          <div class="map-field">
            <label class="map-label" for="map-flow">{{ t('proxy.formFlow') }}</label>
            <select id="map-flow" v-model="form.flow" class="map-select" data-role="flow">
              <option value="none">none</option>
              <option value="rtscts">rtscts</option>
              <option value="xonxoff">xonxoff</option>
            </select>
          </div>
          <div class="map-field">
            <label class="map-label" for="map-keep">{{ t('proxy.formKeepSecs') }}</label>
            <input id="map-keep" v-model="form.keepSecs" type="number" min="0" class="map-input" data-role="keep-secs" />
          </div>
        </div>
        <div class="map-serial-warn">
          <AlertTriangle :size="14" class="map-serial-warn-icon" />
          <div class="map-serial-warn-body">
            <span class="map-serial-warn-title">{{ t('proxy.formSerialWarnTitle') }}</span>
            <span class="map-hint">{{ t('proxy.formSerialWarnBody') }}</span>
          </div>
        </div>
      </div>

      <!-- 6. Listening port: the server binds it for reverse, the device binds it for forward+device -->
      <div v-if="form.direction === 'reverse' || useBridge" class="map-field">
        <label class="map-label" for="map-local-port">{{ t('proxy.formLocalPort') }}</label>
        <input
          id="map-local-port"
          v-model="form.localPort"
          type="number"
          min="1"
          max="65535"
          class="map-input"
          data-role="local-port"
          :disabled="isEdit"
          :placeholder="t('proxy.formLocalPortPlaceholder')"
        />
        <div v-if="!isEdit" class="map-info-banner" data-role="local-port-banner" role="note">
          <Info :size="14" class="map-info-banner-icon" aria-hidden="true" />
          <span>{{ t('proxy.formLocalPortHint') }}</span>
        </div>
      </div>

      <div v-if="isEdit" class="map-hint" data-role="edit-locked">{{ t('proxy.formEditLocked', { port: localPort }) }}</div>
    </div>

    <template #footer>
      <button type="button" class="fbtn" :disabled="saving" @click="handleClose">{{ t('common.cancel') }}</button>
      <button
        type="button"
        class="fbtn fbtn-primary"
        data-action="proxy-save"
        :disabled="saving || !canSubmit"
        @click="submit"
      >{{ saving ? '…' : t('common.confirm') }}</button>
    </template>
  </ModalDialog>

  <ProxyDirectionExamplesModal :open="examplesOpen" @close="examplesOpen = false" />
</template>

<script setup>
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import MenuSelect from '@/components/common/MenuSelect.vue'
import ProxyDirectionExamplesModal from './ProxyDirectionExamplesModal.vue'
import { AlertTriangle, Check, ChevronDown, Info, Server } from 'lucide-vue-next'
import { nativeDeviceStatus } from '@/utils/clawbenchNative'

const { t } = useI18n()

const props = defineProps({
  open: { type: Boolean, default: false },
  /** [{ id, name, online }] — the bridges offered for reverse mappings. */
  bridges: { type: Array, default: () => [] },
  /** Every mapping, used to offer targets already mapped through the bridge. */
  mappings: { type: Array, default: () => [] },
  /** Per-bridge scan results ({ status, result: { devices } }). */
  bridgeScans: { type: Object, default: () => ({}) },
  /** The mapping being edited (null = add). */
  editing: { type: Object, default: null },
  /** Prefill for a new mapping from a scan candidate. */
  prefill: { type: Object, default: null },
  saving: { type: Boolean, default: false },
  error: { type: String, default: '' },
})
const emit = defineEmits(['close', 'submit'])

const formRoot = ref(null)

const form = reactive({
  direction: 'forward',
  // '' = this client (targetKind local); any other value = that device's id
  deviceId: '',
  targetPick: '__manual',
  protocol: 'tcp',
  host: '',
  port: '',
  localPort: '',
  name: '',
  serialPort: '',
  baud: 115200,
  dataBits: '8',
  parity: 'none',
  stopBits: '1',
  flow: 'none',
  keepSecs: 60,
})

const isEdit = computed(() => !!props.editing)
const localPort = computed(() => props.editing?.localPort ?? null)
const examplesOpen = ref(false)
const deviceSelectRef = ref(null)
/** A device (client or bridge) is picked; empty means this client. */
const useBridge = computed(() => !!form.deviceId)
const isSerial = computed(() => form.protocol === 'serial')
/** Serial mappings are reverse + a bridge device (contract §7.4). */
const serialAllowed = computed(() => form.direction === 'reverse' && useBridge.value)

/**
 * This machine's own device row, when the host reports one: a native client
 * registers itself as a device, so it is already in the list. Matched on the
 * per-install local id the native shell reports (the server row carries it as
 * `local_id`). Empty in a plain browser — then the list has no row for this
 * machine and a synthetic one is added below.
 */
const localDeviceId = ref('')

async function refreshLocalDeviceId() {
  try {
    const status = await nativeDeviceStatus()
    localDeviceId.value = status?.deviceId || ''
  } catch {
    localDeviceId.value = ''
  }
}

function isLocalDevice(d) {
  const local = localDeviceId.value
  return !!local && (d?.local_id === local || d?.localId === local)
}

/**
 * Every pickable far end. The row for THIS machine carries value '' (which
 * means targetKind=local — the local client target) and an extra 本机 tag, so
 * there is no separate duplicate "客户端 · 本机" entry. When the list has no
 * row for this machine (plain browser), a synthetic one is prepended so the
 * local target stays reachable.
 */
const deviceOptions = computed(() => {
  const rows = (props.bridges || []).map(b => {
    const local = isLocalDevice(b)
    const tags = [b.kind === 'connector' ? t('proxy.formDeviceTagBridge') : t('proxy.formDeviceTagClient')]
    if (local) tags.push(t('proxy.formDeviceTagLocal'))
    return {
      value: local ? '' : b.id,
      name: b.name || b.id,
      tags,
      online: !!b.online,
    }
  })
  if (!rows.some(r => r.value === '')) {
    // Plain browser: this machine has no registered device row. Keep the local
    // target reachable with a single synthetic row, tagged 本机 only — the
    // client/bridge rows below already carry their own kind tag.
    rows.unshift({
      value: '',
      name: t('proxy.formDeviceLocal'),
      tags: [t('proxy.formDeviceTagLocal')],
      online: true,
    })
  }
  return rows
})

/** What MenuSelect needs (value + label); the custom rows render the rest. */
const deviceSelectOptions = computed(() =>
  deviceOptions.value.map(d => ({ value: d.value, label: d.name })))

const selectedDevice = computed(() =>
  deviceOptions.value.find(d => d.value === form.deviceId) || deviceOptions.value[0])

const selectedDeviceOffline = computed(() => !selectedDevice.value.online)

function pickDevice(value) {
  // Custom #options rows do not close the menu themselves (MenuSelect's own
  // rows do); close it here, tolerating a stub without close().
  const sel = deviceSelectRef.value
  if (sel && typeof sel.close === 'function') sel.close()
  form.deviceId = value
}

const showHostPort = computed(() => !useBridge.value || isEdit.value || form.targetPick === '__manual')

/** Existing bridge mappings + this bridge's scan candidates, as target choices. */
const targetOptions = computed(() => {
  if (!useBridge.value || !form.deviceId) return []
  const out = []
  const seen = new Set()
  const add = (key, label, data) => {
    if (seen.has(key)) return
    seen.add(key)
    out.push({ key, label, ...data })
  }
  for (const m of props.mappings || []) {
    if (m.targetKind !== 'bridge' || m.deviceId !== form.deviceId) continue
    if (m.protocol === 'serial') {
      const sp = m.serial?.port || ''
      if (!sp) continue
      const s = m.serial || {}
      add(`serial|${sp}|${s.baud || 115200}`, `${m.name || sp} (${sp})`, {
        protocol: 'serial',
        serial: s,
      })
      continue
    }
    const host = m.host || '127.0.0.1'
    const port = m.port
    if (!port) continue
    add(`tcp|${host}|${port}`, `${m.name || host + ':' + port} (${host}:${port})`, {
      protocol: 'tcp',
      host,
      port,
    })
  }
  const scan = props.bridgeScans?.[form.deviceId]
  const devices = scan?.status === 'done' ? (scan.result?.devices || []) : []
  for (const d of devices) {
    for (const p of d.ports || []) {
      // What the scanned port speaks is not stored on the mapping: a scan
      // candidate is just a TCP target (the server probes it for display).
      add(`tcp|${d.ip}|${p.port}`, t('proxy.formTargetScanCandidate', { target: `${d.ip}:${p.port}` }), {
        protocol: 'tcp',
        host: d.ip,
        port: p.port,
      })
    }
  }
  return out
})

const canSubmit = computed(() => {
  if (isSerial.value) return !!String(form.serialPort).trim() && serialAllowed.value
  const p = parseInt(form.port, 10)
  return Number.isFinite(p) && p >= 1 && p <= 65535
})

function resetFrom(source) {
  const m = source || {}
  const serial = m.serial || {}
  const isReverse = (m.direction || 'forward') === 'reverse'
  const targetKind = m.targetKind === 'bridge' ? 'bridge' : 'local'
  // A bridge mapping that points at THIS machine is the local target row.
  const ownDevice = targetKind === 'bridge' && (props.bridges || []).some(b => b.id === m.deviceId && isLocalDevice(b))
  Object.assign(form, {
    direction: isReverse ? 'reverse' : 'forward',
    deviceId: targetKind === 'bridge' && !ownDevice ? (m.deviceId || '') : '',
    targetPick: '__manual',
    protocol: m.protocol === 'serial' ? 'serial' : 'tcp',
    host: m.host || '',
    port: m.port !== undefined && m.port !== null && m.port !== 0 ? String(m.port) : '',
    localPort: m.localPort ? String(m.localPort) : '',
    name: m.name || '',
    serialPort: serial.port || '',
    baud: serial.baud ?? 115200,
    dataBits: String(serial.dataBits ?? 8),
    parity: serial.parity || 'none',
    stopBits: String(serial.stopBits ?? 1),
    flow: serial.flow || 'none',
    keepSecs: serial.keepSecs ?? 60,
  })
  // A serial mapping is always reverse + a device: make the form match an
  // imported/inherited prefilled state even if it arrives half-filled.
  if (form.protocol === 'serial') {
    form.direction = 'reverse'
  }
}

watch(() => props.open, (isOpen) => {
  if (!isOpen) return
  void refreshLocalDeviceId().then(() => {
    // A mapping that points at this machine's own device row must land on the
    // local row (value ''), which can only be decided once the local id is known.
    if (isEdit.value && props.editing?.targetKind === 'bridge' && isLocalDevice(props.bridges?.find(b => b.id === props.editing.deviceId))) {
      form.deviceId = ''
    }
  })
  resetFrom(props.editing || props.prefill || null)
  // ModalDialog reuses the same .modal-body across opens; without this a
  // reopened form starts halfway down (the last scroll position wins).
  nextTick(() => {
    const body = formRoot.value?.closest('.modal-body')
    if (body) body.scrollTop = 0
    // A prefilled candidate (e.g. from a scan) may already be one of the
    // offered targets; select it so the form and the picker agree.
    if (!isEdit.value && useBridge.value && form.targetPick === '__manual') {
      const match = targetOptions.value.find(o =>
        o.protocol === form.protocol && (o.protocol === 'serial'
          ? o.serial?.port === form.serialPort && (o.serial?.baud ?? 115200) === form.baud
          : o.host === form.host && String(o.port) === String(form.port)))
      if (match) form.targetPick = match.key
    }
  })
}, { immediate: true })

watch(() => form.deviceId, (id, oldId) => {
  if (id === oldId || isEdit.value) return
  form.targetPick = '__manual'
})

watch(() => form.targetPick, (key) => {
  if (key === '__manual') return
  const opt = targetOptions.value.find(o => o.key === key)
  if (!opt) {
    form.targetPick = '__manual'
    return
  }
  form.protocol = opt.protocol
  if (opt.protocol === 'serial') {
    const s = opt.serial || {}
    form.serialPort = s.port || ''
    form.baud = s.baud ?? 115200
    form.dataBits = String(s.dataBits ?? 8)
    form.parity = s.parity || 'none'
    form.stopBits = String(s.stopBits ?? 1)
    form.flow = s.flow || 'none'
    form.keepSecs = s.keepSecs ?? 60
  } else {
    form.host = opt.host || ''
    form.port = opt.port ? String(opt.port) : ''
  }
})

watch(() => form.protocol, (proto) => {
  if (form.targetPick === '__manual') return
  const opt = targetOptions.value.find(o => o.key === form.targetPick)
  if (!opt || opt.protocol !== proto) form.targetPick = '__manual'
})

// Switching away from reverse+bridge makes `serial` illegal: fall back to tcp
// rather than submitting a mapping the server will reject.
watch(serialAllowed, (allowed) => {
  if (!allowed && form.protocol === 'serial') form.protocol = 'tcp'
})

function buildPayload() {
  const serial = isSerial.value ? {
    port: String(form.serialPort).trim(),
    baud: parseInt(form.baud, 10) || 115200,
    dataBits: parseInt(form.dataBits, 10) || 8,
    parity: form.parity || 'none',
    stopBits: parseInt(form.stopBits, 10) || 1,
    flow: form.flow || 'none',
    keepSecs: Number.isFinite(parseInt(form.keepSecs, 10)) ? parseInt(form.keepSecs, 10) : 60,
  } : undefined
  const targetKind = useBridge.value ? 'bridge' : 'local'
  const localPort = parseInt(form.localPort, 10)
  return {
    port: isSerial.value ? 0 : parseInt(form.port, 10),
    host: isSerial.value ? '' : String(form.host || '').trim(),
    name: String(form.name || '').trim(),
    protocol: form.protocol,
    direction: form.direction,
    targetKind,
    deviceId: targetKind === 'bridge' ? form.deviceId : '',
    ...(localPort > 0 && !isEdit.value ? { localPort } : {}),
    ...(serial ? { serial } : {}),
  }
}

function submit() {
  if (!canSubmit.value || props.saving) return
  emit('submit', { payload: buildPayload(), localPort: isEdit.value ? props.editing.localPort : null })
}

function handleClose() {
  if (props.saving) return
  emit('close')
}
</script>

<style scoped>
.map-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-5);
}

.map-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

.map-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
}

/* 「方向」标签与「看例子」入口同一行 */
.map-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.map-examples-link {
  border: 0;
  background: none;
  padding: 0;
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  cursor: pointer;
  text-decoration: underline;
  text-underline-offset: 2px;
}

.map-examples-link:hover {
  opacity: 0.8;
}

.map-input,
.map-select {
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

.map-input:focus,
.map-select:focus {
  outline: none;
  border-color: var(--accent-color, #0066cc);
}

.map-input:disabled,
.map-select:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
  background: var(--bg-tertiary, #f5f5f5);
}

.map-hint {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  line-height: 1.45;
}

/* Device picker: MenuSelect trigger face = state dot + name + kind tag. */
.map-device-select {
  width: 100%;
}

.map-device-face,
.map-device-option-face {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex: 1;
  text-align: left;
}

.map-device-face .menu-select-label,
.map-device-option-face .menu-select-item-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.map-device-dot {
  flex-shrink: 0;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--color-red, #ef4444);
}

.map-device-dot.on {
  background: var(--color-green, #22c55e);
}

.map-device-tag {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-secondary, #666) 12%, transparent);
  color: var(--text-secondary, #666);
  line-height: 1;
}

.map-device-option {
  width: 100%;
}

/* Neutral information banner under a select: says what the chosen option
   means. Same icon + text shape as the serial warning right below it, in a
   calm tint so it reads as explanation rather than a problem. */
.map-info-banner {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary, #f5f5f5);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  line-height: 1.5;
}

.map-info-banner-icon {
  flex-shrink: 0;
  margin-top: 2px;
  color: var(--accent-color, #0066cc);
}

.map-form-error {
  font-size: var(--font-size-sm);
  color: var(--color-red, #dc2626);
  background: rgba(239, 68, 68, 0.08);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-xs);
}

.map-grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
}

.map-grid-3 {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: var(--space-3);
}

.map-serial {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.map-serial-warn {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: rgba(245, 158, 11, 0.08);
  color: var(--color-orange, #b45309);
}

.map-serial-warn-icon {
  flex-shrink: 0;
  margin-top: 1px;
}

.map-serial-warn-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.map-serial-warn-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--color-orange, #b45309);
}
</style>
