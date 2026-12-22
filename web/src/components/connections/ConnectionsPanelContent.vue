<template>
  <div class="connections-panel">
    <ActionBar class="connections-header" mode="menu" size="header" v-tip>
      <div class="connections-header-leading">
        <span class="panel-header-icon" aria-hidden="true"><Network :size="16" /></span>
        <span class="connections-header-title">{{ t('nav.connections') }}</span>
      </div>
      <RefreshButton
        class="header-btn"
        data-action="connections-refresh"
        :size="14"
        :loading="loading"
        :disabled="loading"
        :title="t('common.refresh')"
        @click="loadAll"
      />
      <button class="header-btn" data-action="connections-add-network" :title="t('connections.addNetwork')" @click="showNetworkForm = !showNetworkForm">
        <Plus :size="14" />
      </button>
    </ActionBar>

    <div class="connections-body">
      <div v-if="error" class="connections-error">{{ error }}</div>
      <div v-if="notice" class="connections-notice">{{ notice }}</div>

      <form v-if="showNetworkForm" class="connections-form" @submit.prevent="createNetwork">
        <input v-model="newNetworkName" class="connections-input" :placeholder="t('connections.networkNamePlaceholder')" maxlength="100" />
        <button type="submit" class="connections-primary" :disabled="!newNetworkName.trim() || saving">
          {{ t('connections.createNetwork') }}
        </button>
      </form>

      <div v-if="!loading && networks.length === 0" class="connections-empty">
        {{ t('connections.emptyNetworks') }}
      </div>

      <section v-for="net in networks" :key="net.id" class="connections-network">
        <header class="connections-network-head">
          <span class="connections-network-name">{{ net.name }}</span>
          <span class="connections-count">{{ devicesOf(net.id).length }}</span>
          <span class="connections-spacer" />
          <button class="connections-link" :title="t('connections.addDevice')" @click="openDeviceForm(net.id)">
            <Plus :size="14" />
          </button>
        </header>

        <div v-if="devicesOf(net.id).length === 0" class="connections-hint">
          {{ t('connections.noDevices') }}
        </div>

        <article v-for="dev in devicesOf(net.id)" :key="dev.id" class="connections-device">
          <header class="connections-device-head">
            <span class="connections-device-name">{{ dev.name }}</span>
            <span class="connections-kind">{{ dev.kind === 'connector' ? t('connections.kindConnector') : t('connections.kindNative') }}</span>
            <span class="connections-status" :class="dev.online ? 'online' : 'offline'">
              {{ dev.online ? t('connections.online') : t('connections.offline') }}
            </span>
          </header>

          <div class="connections-services">
            <div v-for="svc in servicesOf(dev.id)" :key="svc.id" class="connections-service">
              <span class="connections-service-name">{{ svc.name }}</span>
              <span class="connections-service-target">{{ svc.target || (svc.host + ':' + svc.port) }}</span>
              <span class="connections-service-proto">{{ svc.protocol }}</span>
              <button class="connections-link" :title="t('connections.testService')" :disabled="testingId === svc.id" @click="testService(dev.id, svc)">
                {{ testingId === svc.id ? '…' : t('connections.test') }}
              </button>
              <button class="connections-link danger" :title="t('connections.deleteService')" @click="removeService(svc.id)">
                <Trash2 :size="14" />
              </button>
            </div>

            <form class="connections-service-form" @submit.prevent="addService(dev.id)">
              <input v-model="draftFor(dev.id).name" class="connections-input" :placeholder="t('connections.serviceNamePlaceholder')" />
              <!-- Protocol: ssh (address + port) or serial (a UART on the device). -->
              <select v-model="draftFor(dev.id).protocol" class="connections-input connections-proto-select">
                <option value="ssh">ssh</option>
                <option v-if="dev.capabilities?.includes('serial')" value="serial">serial</option>
              </select>
              <template v-if="draftFor(dev.id).protocol === 'serial'">
                <input v-model="draftFor(dev.id).serialPort" class="connections-input" :placeholder="t('connections.serialPortPlaceholder')" />
                <input v-model.number="draftFor(dev.id).baud" class="connections-input short" type="number" :placeholder="t('connections.baudPlaceholder')" />
              </template>
              <template v-else>
                <input v-model="draftFor(dev.id).host" class="connections-input" :placeholder="t('connections.hostPlaceholder')" />
                <input v-model.number="draftFor(dev.id).port" class="connections-input short" type="number" min="1" max="65535" :placeholder="t('connections.portPlaceholder')" />
              </template>
              <button type="submit" class="connections-link" :title="t('connections.addService')" :disabled="!draftValid(dev.id)">
                <Plus :size="14" />
              </button>
            </form>
          </div>

          <div class="connections-device-actions">
            <button v-if="dev.online && dev.capabilities?.includes('lan_scan')" class="connections-link" @click="scanDevice(dev.id)">
              {{ t('connections.scanNetwork') }}
            </button>
            <button class="connections-link danger" @click="revokeDevice(dev.id)">
              {{ t('connections.revokeDevice') }}
            </button>
          </div>

          <div v-if="scanResult && scanResult.deviceId === dev.id" class="connections-scan">
            <div v-if="!scanResult.ok" class="connections-error">{{ scanResult.error }}</div>
            <template v-else>
              <div class="connections-hint">{{ t('connections.scanCandidates') }}</div>
              <div v-for="d in scanDevices(scanResult)" :key="d.ip" class="connections-scan-device">
                <strong>{{ d.ip }}</strong>
                <label v-for="p in d.ports" :key="p.port" class="connections-scan-candidate">
                  <input
                    type="checkbox"
                    :checked="isCandidateSelected(dev.id, d.ip, p.port)"
                    :aria-label="`${d.ip}:${p.port}`"
                    :disabled="!isSshCandidate(p.port)"
                    :title="isSshCandidate(p.port) ? '' : t('connections.notSshPort')"
                    @change="toggleCandidate(dev.id, d.ip, p.port)"
                  />
                  <span>{{ p.port }} ({{ p.protocol }})</span>
                  <button
                    class="connections-link"
                    :title="t('connections.addAsService')"
                    @click="prefillService(dev.id, d.ip, p.port)"
                  >
                    {{ t('connections.addCandidate') }}
                  </button>
                </label>
              </div>
              <div v-if="selectedCount(dev.id) > 0" class="connections-scan-bulk">
                <button class="connections-primary" :disabled="saving" @click="addSelectedServices(dev.id)">
                  {{ t('connections.addSelectedServices', { count: selectedCount(dev.id) }) }}
                </button>
              </div>
            </template>
          </div>
        </article>

        <form v-if="deviceFormNetwork === net.id" class="connections-form" @submit.prevent="createDevice(net.id)">
          <input v-model="deviceDraft.name" class="connections-input" :placeholder="t('connections.deviceNamePlaceholder')" maxlength="100" />
          <select v-model="deviceDraft.kind" class="connections-input">
            <option value="native">{{ t('connections.kindNative') }}</option>
            <option value="connector">{{ t('connections.kindConnector') }}</option>
          </select>
          <button type="submit" class="connections-primary" :disabled="!deviceDraft.name.trim() || saving">
            {{ t('connections.createDevice') }}
          </button>
        </form>
      </section>

      <section v-if="createdCredential" class="connections-network connections-credential">
        <header class="connections-network-head">
          <span class="connections-network-name">{{ t('connections.credentialTitle') }}</span>
        </header>
        <div class="connections-hint">{{ createdCredential.warning || t('connections.credentialShownOnce') }}</div>
        <div class="connections-code-line">
          <span class="connections-hint">{{ createdCredential.deviceName }}</span>
          <code class="connections-code">{{ createdCredential.credential }}</code>
        </div>
        <div class="connections-connector-links">
          <button class="connections-link" @click="dismissCredential">{{ t('connections.credentialDismiss') }}</button>
        </div>
      </section>

      <section class="connections-network connections-connector">
        <header class="connections-network-head">
          <span class="connections-network-name">{{ t('connections.connectorTitle') }}</span>
        </header>
        <div class="connections-hint">{{ t('connections.connectorHelp') }}</div>
        <form class="connections-form" @submit.prevent="createConnectorCode">
          <select v-model="connectorNetworkId" class="connections-input">
            <option value="" disabled>{{ t('connections.connectorPickNetwork') }}</option>
            <option v-for="net in networks" :key="net.id" :value="net.id">{{ net.name }}</option>
          </select>
          <input v-model="connectorName" class="connections-input" :placeholder="t('connections.deviceNamePlaceholder')" maxlength="100" />
          <button type="submit" class="connections-primary" :disabled="!connectorNetworkId || saving">
            {{ t('connections.createConnectorCode') }}
          </button>
        </form>
        <div v-if="connectorCode" class="connections-connector-code">
          <div class="connections-hint">{{ t('connections.connectorCodeHelp') }}</div>
          <div class="connections-code-line">
            <span class="connections-code">{{ connectorCode.code }}</span>
            <span v-if="connectorCode.expiresAt" class="connections-hint">
              {{ t('connections.connectorCodeExpires', { time: formatTime(connectorCode.expiresAt) }) }}
            </span>
          </div>
          <pre class="connections-cmd">{{ connectorPairCommand }}</pre>
        </div>
        <div class="connections-connector-links">
          <a class="connections-link" :href="connectorPageHref" target="_blank" rel="noopener">
            {{ t('connections.openConnectorPage') }}
          </a>
        </div>
      </section>

      <section class="connections-network connections-this-device">
        <header class="connections-network-head">
          <span class="connections-network-name">{{ t('connections.thisDeviceTitle') }}</span>
        </header>
        <div v-if="!canPairThisDevice" class="connections-hint">{{ t('connections.thisDeviceUnsupported') }}</div>
        <template v-else>
          <div v-if="thisDevice" class="connections-hint">
            {{ t('connections.thisDevicePaired', { id: thisDevice.deviceId }) }}
            · {{ thisDevice.connected ? t('connections.online') : t('connections.offline') }}
            <button v-if="!thisDevice.connected" class="connections-link" :title="t('connections.reconnectChannel')" @click="reconnectThisDevice">
              {{ t('connections.reconnectChannel') }}
            </button>
            <button class="connections-link" @click="unpairThisDevice">{{ t('connections.unpairThisDevice') }}</button>
          </div>
          <form v-else class="connections-form" @submit.prevent="pairThisDevice">
            <select v-model="pairNetworkId" class="connections-input">
              <option value="" disabled>{{ t('connections.connectorPickNetwork') }}</option>
              <option v-for="net in networks" :key="net.id" :value="net.id">{{ net.name }}</option>
            </select>
            <input v-model="pairName" class="connections-input" :placeholder="t('connections.deviceNamePlaceholder')" maxlength="100" />
            <button type="submit" class="connections-primary" :disabled="!pairNetworkId || pairing">
              {{ t('connections.pairThisDevice') }}
            </button>
          </form>
          <div class="connections-hint">{{ t('connections.pairCodeHelp') }}</div>
        </template>
      </section>

      <section class="connections-network connections-audit">
        <header class="connections-network-head">
          <span class="connections-network-name">{{ t('connections.auditTitle') }}</span>
          <select v-model="auditDeviceId" class="connections-input connections-audit-filter" :title="t('connections.auditFilterDevice')" @change="loadEvents">
            <option value="">{{ t('connections.auditAllDevices') }}</option>
            <option v-for="dev in devices" :key="dev.id" :value="dev.id">{{ dev.name }}</option>
          </select>
          <span class="connections-spacer" />
          <button class="connections-link" :title="t('connections.auditRefresh')" @click="loadEvents">
            <RefreshCw :size="14" />
          </button>
        </header>
        <div v-if="events.length === 0" class="connections-hint">{{ t('connections.auditEmpty') }}</div>
        <div v-for="ev in events" :key="ev.id" class="connections-event">
          <span class="connections-event-time">{{ formatAuditTime(ev.created_at) }}</span>
          <span class="connections-event-action">{{ actionLabel(ev.action) }}</span>
          <span class="connections-event-device">{{ deviceName(ev.device_id) }}</span>
          <span class="connections-event-result" :class="ev.ok ? 'ok' : 'failed'">
            {{ ev.ok ? t('connections.auditOk') : t('connections.auditFailed') }}
          </span>
          <span class="connections-event-actor">{{ ev.actor }}</span>
          <span v-if="ev.detail" class="connections-event-detail">{{ ev.detail }}</span>
        </div>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Network, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { apiGet, apiPost, apiDelete } from '@/utils/api'
import { formatDateTime, formatDateTimeWithYear } from '@/utils/format'
import { appLog } from '@/utils/appLog'
import { supportsDevicePairing, pairNativeDevice, nativeDeviceStatus, unpairNativeDevice, reconnectNativeDevice } from '@/utils/clawbenchNative'

const TAG = 'Connections'
const props = defineProps<{ active?: boolean }>()
const { t } = useI18n()

// Server timestamps are RFC3339 UTC; show them in the user's locale instead of
// the raw string. The audit keeps a year of rows, so the year matters there.
function formatTime(value: string): string {
  return value ? formatDateTime(value) : ''
}
function formatAuditTime(value: string): string {
  return value ? formatDateTimeWithYear(value) : ''
}

interface NetworkItem { id: string; name: string }
interface DeviceItem {
  id: string; network_id: string; name: string; kind: string; platform?: string
  capabilities: string[]; online: boolean; revoked: boolean; generation: number
}
interface ServiceItem {
  id: string; device_id: string; name: string; host?: string; port?: number
  protocol: string; enabled: boolean; target?: string
}

const networks = ref<NetworkItem[]>([])
const devices = ref<DeviceItem[]>([])
const services = ref<Record<string, ServiceItem[]>>({})
const loading = ref(false)
const saving = ref(false)
const error = ref('')
// Positive outcome text (a reachable probe result): shown as a notice, not in
// the red error bar.
const notice = ref('')

const showNetworkForm = ref(false)
const newNetworkName = ref('')
const deviceFormNetwork = ref('')
const deviceDraft = reactive({ name: '', kind: 'native' })
// One draft per device: a scan result for device A must not leak into the
// add-service form of device B.
const serviceDrafts = reactive<Record<string, {
  name: string
  host: string
  port: number
  protocol: 'ssh' | 'serial'
  serialPort: string
  baud: number
}>>({})
function draftFor(deviceId: string) {
  if (!serviceDrafts[deviceId]) {
    serviceDrafts[deviceId] = {
      name: '', host: '', port: 22, protocol: 'ssh', serialPort: '', baud: 115200,
    }
  }
  return serviceDrafts[deviceId]
}
function draftValid(deviceId: string) {
  const d = serviceDrafts[deviceId]
  if (!d || d.name.trim() === '') return false
  if (d.protocol === 'serial') return d.serialPort.trim() !== '' && d.baud > 0
  return d.host.trim() !== '' && d.port > 0
}
const testingId = ref('')
interface EventItem {
  id: number
  project_id: number
  device_id?: string
  service_id?: string
  action: string
  actor?: string
  ok: boolean
  detail?: string
  created_at: string
}
const events = ref<EventItem[]>([])
const scanResult = ref<{ deviceId: string; ok: boolean; error?: string; result?: unknown } | null>(null)

// "This device": only a native host (desktop/Android/Harmony) can be a device
// with a command channel. Web browsers cannot open raw sockets, so the section
// is hidden there.
const canPairThisDevice = computed(() => supportsDevicePairing())
const thisDevice = ref<{ deviceId: string; connected: boolean } | null>(null)
const pairNetworkId = ref('')
const pairName = ref('')

// Connector onboarding: the server issues a one-time code for a network and
// the page hands back a ready-to-run `pair` command plus the hosted download
// page. Nothing here pairs the browser — a browser cannot be a device.
const connectorNetworkId = ref('')
const connectorName = ref('')
const connectorCode = ref<{ code: string; expiresAt: string } | null>(null)
const connectorPageHref = '/connector/'
// Quote a value for a POSIX shell: wrap in single quotes and escape any
// single quote inside. The connector name is free text the user typed, and the
// command is copied into a shell — an unescaped `"` or `$(...)` in it would be
// executed on paste.
function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`
}

const connectorPairCommand = computed(() => {
  if (!connectorCode.value) return ''
  const host = typeof location !== 'undefined' ? location.origin : ''
  const name = connectorName.value.trim()
  const nameArg = name ? ` --name ${shellQuote(name)}` : ''
  return `./clawbench-connector pair --server ${shellQuote(host)} --code ${connectorCode.value.code}${nameArg}\n./clawbench-connector run`
})


function devicesOf(networkId: string) {
  return devices.value.filter(d => d.network_id === networkId && !d.revoked)
}
function servicesOf(deviceId: string) {
  return services.value[deviceId] || []
}
function deviceName(deviceId?: string) {
  if (!deviceId) return ''
  const dev = devices.value.find(d => d.id === deviceId)
  return dev ? dev.name : deviceId.slice(0, 8)
}

function actionLabel(action: string) {
  const key = `connections.auditAction.${action}`
  const label = t(key)
  return label === key ? action : label
}

/** "" = all devices; a device ID narrows the list to that device's own rows. */
const auditDeviceId = ref('')

async function loadEvents() {
  try {
    const query = auditDeviceId.value ? `&device_id=${encodeURIComponent(auditDeviceId.value)}` : ''
    const res = await apiGet<{ events: EventItem[] }>(`/api/connections/events?limit=20${query}`)
    events.value = res.events || []
  } catch (e) {
    appLog.w(TAG, 'load events failed', e)
  }
}

function scanDevices(res: { result?: unknown }) {
  const result = res.result as { devices?: Array<{ ip: string; ports: Array<{ port: number; protocol: string }> }> } | undefined
  return result?.devices || []
}

async function loadAll() {
  loading.value = true
  error.value = ''
  try {
    const [netRes, devRes] = await Promise.all([
      apiGet<{ networks: NetworkItem[] }>('/api/connections/networks'),
      apiGet<{ devices: DeviceItem[] }>('/api/connections/devices'),
    ])
    networks.value = netRes.networks || []
    devices.value = devRes.devices || []
    const map: Record<string, ServiceItem[]> = {}
    await Promise.all(devices.value.map(async (d) => {
      try {
        const res = await apiGet<{ services: ServiceItem[] }>(`/api/connections/services?device_id=${encodeURIComponent(d.id)}`)
        map[d.id] = res.services || []
      } catch {
        map[d.id] = []
      }
    }))
    services.value = map
    await loadEvents()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    appLog.w(TAG, 'load failed', e)
  } finally {
    loading.value = false
  }
}

async function createNetwork() {
  if (!newNetworkName.value.trim()) return
  saving.value = true
  try {
    await apiPost('/api/connections/networks', { name: newNetworkName.value.trim() })
    newNetworkName.value = ''
    showNetworkForm.value = false
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    saving.value = false
  }
}

function openDeviceForm(networkId: string) {
  deviceFormNetwork.value = networkId
  deviceDraft.name = ''
  deviceDraft.kind = 'native'
}

// The one-time credential returned when a device is registered by hand. The
// server stores only its hash, so this is the ONLY chance to copy it — dropping
// it (as the first version did) left a device nobody could ever connect.
const createdCredential = ref<{ deviceName: string; credential: string; warning?: string } | null>(null)

// Capability bits the server accepts, by device kind: a connector implements
// stream frames (tcp_stream), a native client does not (yet) — and both can
// scan and probe. Sending only ['tcp_probe'] left a hand-registered connector
// without tcp_stream, so its stream endpoint always answered 400.
function capabilitiesForKind(kind: string): string[] {
  return kind === 'connector' ? ['tcp_probe', 'lan_scan', 'tcp_stream'] : ['tcp_probe', 'lan_scan']
}

async function createDevice(networkId: string) {
  if (!deviceDraft.name.trim()) return
  saving.value = true
  try {
    const res = await apiPost<{ device: { id: string; name: string }; credential?: string; warning?: string }>(
      '/api/connections/devices',
      {
        network_id: networkId,
        name: deviceDraft.name.trim(),
        kind: deviceDraft.kind,
        capabilities: capabilitiesForKind(deviceDraft.kind),
      },
    )
    if (res.credential) {
      createdCredential.value = {
        deviceName: res.device?.name || deviceDraft.name.trim(),
        credential: res.credential,
        warning: res.warning,
      }
    }
    deviceFormNetwork.value = ''
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    saving.value = false
  }
}

function dismissCredential() {
  createdCredential.value = null
}

// Scan candidates can be ticked for a bulk add. The selection is keyed by
// `${deviceId}|${ip}:${port}` and cleared whenever a new scan lands — a
// different scan must never inherit the previous one's ticks. Ticking changes
// nothing by itself: addSelectedServices is the explicit save.
const selectedCandidates = reactive<Record<string, boolean>>({})

function candidateKey(deviceId: string, ip: string, port: number) {
  return `${deviceId}|${ip}:${port}`
}

function isCandidateSelected(deviceId: string, ip: string, port: number) {
  return !!selectedCandidates[candidateKey(deviceId, ip, port)]
}

function toggleCandidate(deviceId: string, ip: string, port: number) {
  const key = candidateKey(deviceId, ip, port)
  if (selectedCandidates[key]) delete selectedCandidates[key]
  else selectedCandidates[key] = true
}

function selectedCandidatesFor(deviceId: string) {
  const out: Array<{ ip: string; port: number }> = []
  const res = scanResult.value?.result as { devices?: Array<{ ip: string; ports: Array<{ port: number }> }> } | undefined
  for (const d of res?.devices || []) {
    for (const p of d.ports || []) {
      if (isCandidateSelected(deviceId, d.ip, p.port)) out.push({ ip: d.ip, port: p.port })
    }
  }
  return out
}

// The service table only stores SSH endpoints (protocol is always 'ssh').
// lanscan classifies a port as http / https / other, so "ssh" never appears and
// "other" covers MySQL/Postgres/Redis too — neither is a usable SSH filter.
// Only the ports that are actually SSH (22, and the common 2222) can be
// registered in bulk; a candidate on another port is left out (its row still
// offers the single "add" which prefills the form for the user to decide).
const SSH_PORTS = new Set([22, 2222])

function isSshCandidate(port: number): boolean {
  return SSH_PORTS.has(port)
}

// Only the SSH-looking ticks count: the button's number must equal what the
// bulk action will actually register.
// Only the SSH-port ticks count: the button's number must equal what the bulk
// action will actually register.
function selectedCount(deviceId: string) {
  return selectedCandidatesFor(deviceId).filter((p) => isSshCandidate(p.port)).length
}

async function addSelectedServices(deviceId: string) {
  const picks = selectedCandidatesFor(deviceId).filter((p) => isSshCandidate(p.port))
  if (picks.length === 0) return
  saving.value = true
  error.value = ''
  try {
    // One POST per candidate, same shape as the single add form. A failure on
    // one candidate must not silently drop the rest: stop at the first error
    // and say which one it was (the server's message names the cause).
    for (const pick of picks) {
      const name = `${pick.ip}:${pick.port}`
      await apiPost('/api/connections/services', {
        device_id: deviceId, name, host: pick.ip, port: pick.port, protocol: 'ssh',
      })
      delete selectedCandidates[candidateKey(deviceId, pick.ip, pick.port)]
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    saving.value = false
    // Even a mid-way failure has already created some services: refresh so the
    // list shows them.
    await loadAll()
  }
}

// A scan result only fills the form; the service is created by the explicit
// add action (nothing is saved from the scan itself).
function prefillService(deviceId: string, ip: string, port: number) {
  const d = draftFor(deviceId)
  d.host = ip
  d.port = port
  if (!d.name.trim()) d.name = `${ip}:${port}`
}

async function addService(deviceId: string) {
  const draft = draftFor(deviceId)
  if (!draftValid(deviceId)) return
  try {
    if (draft.protocol === 'serial') {
      await apiPost('/api/connections/services', {
        device_id: deviceId, name: draft.name.trim(), protocol: 'serial',
        spec: {
          port: draft.serialPort.trim(), baud: draft.baud,
          data_bits: 8, parity: 'none', stop_bits: 1, flow: 'none',
        },
      })
      draft.serialPort = ''
    } else {
      await apiPost('/api/connections/services', {
        device_id: deviceId, name: draft.name.trim(), host: draft.host.trim(),
        port: draft.port, protocol: 'ssh',
      })
      draft.host = ''
      draft.port = 22
    }
    draft.name = ''
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function removeService(serviceId: string) {
  try {
    await apiDelete(`/api/connections/services?service_id=${encodeURIComponent(serviceId)}`)
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function testService(deviceId: string, svc: ServiceItem) {
  testingId.value = svc.id
  notice.value = ''
  error.value = ''
  try {
    const res = await apiPost<{ reachable: boolean; error?: string; via?: string }>('/api/connections/test', {
      device_id: deviceId, service_id: svc.id,
    })
    // The probe always runs on the device (an offline device is a 409 from the
    // server, which lands in the catch below) — there is no server-side fallback
    // left, so the result only ever says "tested by that device".
    const who = t('connections.testedByDevice')
    if (res.reachable) {
      notice.value = `${svc.name}: ${t('connections.reachable')} · ${who}`
      error.value = ''
    } else {
      error.value = `${svc.name}: ${t('connections.unreachable')}${res.error ? ' — ' + res.error : ''} · ${who}`
    }
  } catch (e) {
    notice.value = ''
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    testingId.value = ''
    void loadEvents()
  }
}

async function revokeDevice(deviceId: string) {
  try {
    await apiDelete(`/api/connections/devices?device_id=${encodeURIComponent(deviceId)}`)
    // A revoked device's credential is dead: stop showing it.
    createdCredential.value = null
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function scanDevice(deviceId: string) {
  scanResult.value = null
  // A fresh scan invalidates the previous scan's ticks — the candidates are
  // different hosts, so a kept selection would register the wrong thing.
  for (const key of Object.keys(selectedCandidates)) delete selectedCandidates[key]
  try {
    const res = await apiPost<{ ok: boolean; error?: string; result?: unknown }>('/api/connections/scan', { device_id: deviceId })
    scanResult.value = { deviceId, ok: res.ok, error: res.error, result: res.result }
    void loadEvents()
  } catch (e) {
    scanResult.value = { deviceId, ok: false, error: e instanceof Error ? e.message : String(e) }
  }
}

async function refreshThisDevice() {
  if (!supportsDevicePairing()) return
  try {
    thisDevice.value = await nativeDeviceStatus()
  } catch {
    thisDevice.value = null
  }
}

async function createConnectorCode() {
  if (!connectorNetworkId.value) return
  saving.value = true
  error.value = ''
  try {
    const res = await apiPost<{ code?: string; expires_at?: string }>('/api/connections/pairing-codes', {
      network_id: connectorNetworkId.value,
    })
    if (!res.code) throw new Error(t('connections.noPairingCode'))
    connectorCode.value = { code: res.code, expiresAt: res.expires_at || '' }
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    saving.value = false
  }
}

// Pairing is two round trips (code + redeem) and can be clicked twice: without
// this guard a double click would issue two codes and register two devices.
const pairing = ref(false)

async function pairThisDevice() {
  if (!supportsDevicePairing() || !pairNetworkId.value || pairing.value) return
  pairing.value = true
  error.value = ''
  notice.value = ''
  try {
    // One action: the server issues a short-lived single-use code and this
    // device immediately redeems it, so no code is ever typed or shown.
    const res = await apiPost<{ code?: string }>('/api/connections/pairing-codes', { network_id: pairNetworkId.value })
    if (!res.code) throw new Error(t('connections.noPairingCode'))
    await pairNativeDevice(res.code, pairName.value.trim() || t('connections.defaultDeviceName'))
    await refreshThisDevice()
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    pairing.value = false
  }
}

// Reconnect the local device channel (only shown while it is down): the
// host's own reconnect bridge, then re-read the status.
async function reconnectThisDevice() {
  try {
    await reconnectNativeDevice()
    await refreshThisDevice()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function unpairThisDevice() {
  try {
    await unpairNativeDevice()
    await refreshThisDevice()
    await loadAll()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

// App.vue keeps panels alive with v-show, so mounting is not the same as being
// opened: without this watch a tab switch would show the values from the first
// mount forever (device online state, whether this machine's channel is up,
// the audit list). `immediate` covers both the first mount and the remembered
// active-panel restore, so no separate onMounted is needed.
watch(() => props.active, (isActive) => {
  if (!isActive) return
  void loadAll()
  void refreshThisDevice()
}, { immediate: true })
</script>

<style scoped>
.connections-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  background: var(--panel-page-bg);
}
.connections-header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--header-height);
  padding: 0 var(--panel-header-pad-x);
  border-bottom: 1px solid var(--border-color);
  background: var(--bg-secondary);
  flex-shrink: 0;
}
/* ActionBar header buttons: the shared `.header-btn` contract (flex, centred)
   is asserted by headerBtnIconLabelAlignment.css.test.ts. */
.header-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.connections-header-leading {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex: 1;
}
.connections-header-title {
  font-size: var(--font-size-lg);
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.connections-body {
  flex: 1;
  overflow-y: auto;
  padding: var(--panel-body-pad, var(--space-5, 10px));
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.connections-network {
  border: 1px solid var(--border-color);
  border-radius: calc(10 * var(--dp));
  background: var(--bg-secondary);
  padding: var(--space-3);
}
.connections-network-head,
.connections-device-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.connections-network-name {
  font-weight: 600;
}
.connections-count {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  border-radius: calc(20 * var(--dp));
  padding: 1px calc(7 * var(--dp));
  background: var(--bg-primary);
}
.connections-spacer { flex: 1; }
.connections-device {
  margin-top: var(--space-3);
  border-top: 1px solid var(--border-color);
  padding-top: var(--space-2);
}
.connections-device-name { font-weight: 500; }
.connections-kind {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}
.connections-status {
  font-size: var(--font-size-xs);
  font-weight: 600;
}
.connections-status.online { color: var(--color-green); }
.connections-status.offline { color: var(--text-secondary); }
.connections-services {
  margin-top: var(--space-2);
  display: flex;
  flex-direction: column;
  gap: calc(4 * var(--dp));
}
.connections-service,
.connections-service-form,
.connections-form {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}
.connections-service-name { font-size: var(--font-size-md); }
.connections-service-target,
.connections-service-proto {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  font-family: ui-monospace, monospace;
}
.connections-input {
  height: calc(30 * var(--dp));
  min-width: 0;
  flex: 1;
  border: 1px solid var(--border-color);
  border-radius: calc(7 * var(--dp));
  padding: 0 calc(8 * var(--dp));
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
}
.connections-input.short { flex: 0 0 calc(72 * var(--dp)); }
.connections-primary {
  height: calc(30 * var(--dp));
  border: 0;
  border-radius: calc(7 * var(--dp));
  padding: 0 calc(10 * var(--dp));
  background: var(--accent-color);
  color: #fff;
  font-size: var(--font-size-sm);
}
.connections-link {
  border: 0;
  background: transparent;
  color: var(--accent-color);
  padding: calc(4 * var(--dp));
  display: inline-flex;
  align-items: center;
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.connections-link.danger { color: var(--color-red); }
.connections-link:disabled { opacity: .5; cursor: default; }
.connections-device-actions {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-2);
}
.connections-error { color: var(--color-red); font-size: var(--font-size-sm); }
.connections-notice { color: var(--color-green); font-size: var(--font-size-sm); }
.connections-hint { color: var(--text-secondary); font-size: var(--font-size-sm); }
.connections-empty {
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  text-align: center;
  padding: var(--space-6) 0;
}
.connections-scan {
  margin-top: var(--space-2);
  padding: var(--space-2);
  border-radius: calc(8 * var(--dp));
  background: var(--bg-primary);
}
.connections-event {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  padding: calc(4 * var(--dp)) 0;
  border-top: 1px solid var(--border-color);
  font-size: var(--font-size-sm);
}
.connections-event-time,
.connections-event-actor,
.connections-event-detail {
  color: var(--text-secondary);
}
.connections-event-result.ok { color: var(--color-green); }
.connections-event-result.failed { color: var(--color-red); }
.connections-scan-device {
  display: flex;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  flex-wrap: wrap;
}
.connections-connector-code {
  margin-top: var(--space-2);
  padding: var(--space-2);
  border-radius: calc(8 * var(--dp));
  background: var(--bg-primary);
}
.connections-code-line {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}
.connections-code {
  font-family: ui-monospace, monospace;
  font-size: var(--font-size-xl);
  letter-spacing: calc(1 * var(--dp));
  font-weight: 600;
}
.connections-cmd {
  margin: var(--space-2) 0 0;
  padding: var(--space-2);
  border-radius: calc(7 * var(--dp));
  background: var(--bg-secondary);
  font-family: ui-monospace, monospace;
  font-size: var(--font-size-xs);
  white-space: pre-wrap;
  word-break: break-all;
}
.connections-connector-links {
  margin-top: var(--space-2);
}
.connections-audit-filter {
  flex: 0 1 calc(160 * var(--dp));
  min-width: calc(90 * var(--dp));
}
.connections-scan-candidate {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  margin-right: var(--space-2);
}
.connections-scan-candidate input { margin: 0; }
.connections-scan-bulk {
  margin-top: var(--space-2);
}
</style>
