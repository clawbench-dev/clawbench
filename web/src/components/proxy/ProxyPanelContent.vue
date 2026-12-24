<template>
  <div class="proxy-panel-content">
    <!-- Compact header. The action row is an ActionBar so the port panel folds
         its buttons exactly like every other panel header (the same rule as
         tasks / notifications / forge): labels when they fit, then icons, then
         a More menu. -->
    <ActionBar class="proxy-header" mode="menu" size="header" v-tip>
      <div class="proxy-header-leading">
        <span class="panel-header-icon" aria-hidden="true"><PortForwardIcon :size="16" /></span>
        <span class="proxy-header-title">{{ t('nav.portForward') }}</span>
        <!-- Current transport. Server-configured (`port_forward.transport`).
             Tunnel-dependent, so it hides when neither wire can carry forwards.
             A small pill after the title so it reads as a status tag, not part
             of the title. -->
        <span v-if="transportLabel && !tunnelUnavailable" class="proxy-transport-tag tunnel-transport" :title="t('proxy.transportLabel')">{{ transportLabel }}</span>
      </div>
      <RefreshButton
        class="header-btn"
        data-action="proxy-refresh"
        :size="14"
        :loading="refreshing"
        :disabled="refreshing"
        :title="t('common.refresh')"
        @click="handleRefresh"
      >
      </RefreshButton>
      <!-- Jump to the port-mapping settings panel. Dispatches an event rather
           than switching tabs directly so App.vue can record the proxy panel as
           the return origin — Back (Android hardware / edge swipe) then lands
           here instead of on whatever tab preceded the jump. -->
      <button class="header-btn" data-action="proxy-open-settings" :title="t('proxy.openSettings')" @click="handleOpenSettings">
        <SettingsIcon :size="14" />
      </button>
    </ActionBar>

    <div class="proxy-panel">
      <!-- Page tabs — the shared PanelTabBar every panel with sub-tabs uses
           (rectangular tabs, tinted active + bottom accent line). Pinned under
           the header: only the pane below scrolls, like the stats panel. -->
      <PanelTabBar
        class="proxy-tabs"
        :model-value="activeTab"
        :tabs="tabItems"
        @select="activeTab = $event"
      ></PanelTabBar>

      <div class="proxy-scroll">
        <!-- App mode: tunnel status banners -->
        <template v-if="isNativeApp && !tunnelUnavailable">
          <div v-if="tunnelStatus === 'disconnected' && hasEnabledPorts" class="tunnel-banner error">
            <XCircle :size="16" />
            <div class="tunnel-banner-content">
              <span class="tunnel-banner-title">{{ t('proxy.tunnelDisconnected', { transport: transportSuffix }) }}</span>
              <span class="tunnel-banner-detail">{{ tunnelErrorDetail }}</span>
            </div>
            <RefreshButton icon="RotateCcw" class="tunnel-retry-btn" :loading="tunnelChecking" :disabled="tunnelChecking" :title="t('proxy.retryCheck')" @click="handleRetryTunnel" />
          </div>
          <div v-else-if="tunnelStatus === 'degraded' && hasEnabledPorts" class="tunnel-banner warning">
            <AlertTriangle :size="16" />
            <div class="tunnel-banner-content">
              <span class="tunnel-banner-title">{{ t('proxy.portsNoResponse') }}</span>
              <span class="tunnel-banner-detail">{{ t('proxy.tunnelConnectedButNoResponse', { transport: transportSuffix }) }}</span>
            </div>
            <RefreshButton icon="RotateCcw" class="tunnel-retry-btn" :loading="tunnelChecking" :disabled="tunnelChecking" :title="t('proxy.retryCheck')" @click="handleRetryTunnel" />
          </div>

          <!-- Android WebView: background service tip. Deliberately NOT shown in
               the Electron shell, which also reports isAppMode: a desktop window
               keeps running while minimized, so the tip does not apply. -->
          <div v-if="isAndroidApp && tunnelStatus === 'ok'" class="tunnel-banner tip">
            <Info :size="16" />
            <div class="tunnel-banner-content">
              <span class="tunnel-banner-detail">{{ t('proxy.backgroundTip', { transport: transportSuffix }) }}</span>
            </div>
          </div>
        </template>

        <!-- Web mode: app recommendation banner -->
        <div v-if="isWebApp" class="tunnel-banner tip">
          <Smartphone :size="16" />
          <div class="tunnel-banner-content">
            <span class="tunnel-banner-detail">{{ t('proxy.appRecommendation') }}</span>
          </div>
        </div>

        <!-- Web mode: manual SSH tunnel guide -->
        <div v-if="isWebApp && sshInfo && sshInfo.enabled" class="tunnel-guide">
          <div class="tunnel-guide-header" @click="tunnelGuideExpanded = !tunnelGuideExpanded">
            <Lock :size="14" />
            <span>{{ t('proxy.tunnelGuide') }}</span>
            <ChevronDown :size="14" class="tunnel-guide-chevron" :class="{ expanded: tunnelGuideExpanded }" />
          </div>
          <div v-if="tunnelGuideExpanded" class="tunnel-guide-body">
            <template v-if="sshInfo.command">
              <div class="tunnel-guide-intro">{{ t('proxy.tunnelGuideIntro') }}</div>
              <div class="tunnel-guide-steps">
                <div class="tunnel-guide-step">{{ t('proxy.tunnelGuideStep1') }}</div>
                <div class="tunnel-guide-step">{{ t('proxy.tunnelGuideStep2') }}</div>
                <div class="tunnel-guide-step">{{ t('proxy.tunnelGuideStep3') }}</div>
              </div>
              <div v-if="installContext" class="tunnel-guide-install">
                <span class="tunnel-guide-install-hint">{{ t('proxy.tunnelNeedSshHint') }}</span>
                <a
                  v-if="installContext.kind === 'windows'"
                  class="tunnel-guide-install-link"
                  :href="installContext.url"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {{ t('proxy.tunnelInstallWin') }}
                </a>
                <span v-else-if="installContext.kind === 'mac'" class="tunnel-guide-install-note">
                  {{ t('proxy.tunnelInstallMac') }}
                </span>
                <template v-else-if="installContext.kind === 'linux'">
                  <span class="tunnel-guide-install-note">{{ t('proxy.tunnelInstallLinux') }}</span>
                  <span class="tunnel-guide-install-code">{{ installContext.command }}</span>
                  <CopyButton
                    :text="installContext.command"
                    :size="12"
                    :label="t('proxy.copyCommand')"
                    title-key="proxy.copyCommand"
                    class="tunnel-guide-copy"
                  />
                </template>
              </div>
              <div class="tunnel-guide-command">
                <code>{{ sshInfo.command }}</code>
                <CopyButton
                  :text="sshInfo.command"
                  :size="12"
                  :label="t('proxy.copyCommand')"
                  title-key="proxy.copyCommand"
                  class="tunnel-guide-copy"
                />
              </div>
              <div v-if="sshInfo.fingerprint" class="tunnel-guide-fingerprint">
                <span class="fingerprint-label">{{ t('proxy.fingerprintLabel') }}</span>
                <span class="fingerprint-value">{{ sshInfo.fingerprint }}</span>
              </div>
            </template>
            <div v-else class="tunnel-guide-intro">{{ t('proxy.tunnelNoCommand') }}</div>
          </div>
        </div>

        <!-- Four independent tabs: mappings (default) / server / clients
             (auto-registered native clients) / bridges (standalone bridges
             paired with a code) -->

        <!-- ═══ Tab 1: mappings ═══ -->
        <div v-if="activeTab === 'maps'" class="proxy-pane" data-pane="maps">
          <div class="proxy-hint">{{ t('proxy.mapsHint') }}</div>

          <div v-if="loading" class="proxy-skeleton">
            <PanelSkeleton variant="list" :rows="5" :meta="true" :label="t('common.loading')" />
          </div>
          <div v-else-if="ports.length > 0" class="proxy-list">
            <ProxyPortItem
              v-for="p in ports"
              :key="p.localPort"
              :port="p.port"
              :local-port="p.localPort"
              :host="p.host || ''"
              :name="p.name"
              :protocol="p.protocol"
              :detected-protocol="p.detectedProtocol || ''"
              :direction="p.direction || 'forward'"
              :target-kind="p.targetKind || 'local'"
              :device-id="p.deviceId || ''"
              :bridge-name="bridgeName(p.deviceId)"
              :bridge-online="bridgeOnline(p.deviceId)"
              :serial="p.serial || null"
              :active="p.active"
              :enabled="p.enabled"
              :tunnel-disconnected="tunnelStatus === 'disconnected'"
              :tunnel-ready="localReachable.get(p.localPort) ?? null"
              :testing="testingPorts.has(p.localPort)"
              :reconnecting="reconnectingPorts.has(p.localPort)"
              :toggling="togglingPorts.has(p.localPort)"
              @open="handleOpenMapping"
              @reconnect="handleReconnect"
              @edit="handleEdit"
              @remove="handleRemove"
              @toggle-enabled="handleToggleEnabled"
              @test="handleTestMapping"
            />
          </div>
          <EmptyState
            v-else
            :icon="PortForwardIcon"
            :title="t('proxy.noPorts')"
            :desc="t('proxy.emptyHint')"
          />
        </div>

        <!-- ═══ Tab 2: server ═══ -->
        <div v-else-if="activeTab === 'server'" class="proxy-pane" data-pane="server">
          <ProxyServerCard
            :ports-scan="serverPortsScan"
            :lan-scan="serverLanScan"
            :mappings="ports"
            @scan-ports="scanServerPorts"
            @scan-lan="scanServerLan"
            @view-ports="openServerPortsResult"
            @view-lan="openServerLanResult"
          />
        </div>

        <!-- ═══ Tab 3: clients (native, auto-registered) ═══ -->
        <div v-else-if="activeTab === 'clients'" class="proxy-pane" data-pane="clients">
          <div v-if="bridgesLoading && clients.length === 0" class="proxy-skeleton">
            <PanelSkeleton variant="list" :rows="3" :meta="true" :label="t('common.loading')" />
          </div>
          <div v-else-if="clients.length > 0" class="proxy-bridge-list">
            <ProxyBridgeCard
              v-for="b in clients"
              :key="b.id"
              :bridge="b"
              :expanded="!collapsedBridges.has(b.id)"
              :scan="bridgeScans[b.id] || null"
              :ports-scan="bridgePortScans[b.id] || null"
              :mappings="ports"
              @toggle="toggleBridge"
              @scan="scanBridge"
              @scan-ports="scanBridgePorts"
              @view-result="openBridgeResult"
              @view-ports-result="openBridgePortsResult"
              @reconnect="handleReconnectBridge"
              @revoke="handleRevokeBridge"
              @rename="handleRenameBridge"
            />
          </div>
          <EmptyState
            v-else
            :icon="PortForwardIcon"
            :title="t('proxy.clientsEmpty')"
            :desc="t('proxy.clientsAutoHint')"
          />
        </div>

        <!-- ═══ Tab 4: bridges (standalone, paired) ═══ -->
        <div v-else class="proxy-pane" data-pane="bridges">
          <!-- No intro paragraphs above the list: the bridge card, the add
               button and the empty state already say what they do. -->
          <div v-if="bridgesLoading && connectors.length === 0" class="proxy-skeleton">
            <PanelSkeleton variant="list" :rows="3" :meta="true" :label="t('common.loading')" />
          </div>
          <div v-else-if="connectors.length > 0" class="proxy-bridge-list">
            <ProxyBridgeCard
              v-for="b in connectors"
              :key="b.id"
              :bridge="b"
              :expanded="!collapsedBridges.has(b.id)"
              :scan="bridgeScans[b.id] || null"
              :ports-scan="bridgePortScans[b.id] || null"
              :mappings="ports"
              @toggle="toggleBridge"
              @scan="scanBridge"
              @scan-ports="scanBridgePorts"
              @view-result="openBridgeResult"
              @view-ports-result="openBridgePortsResult"
              @reconnect="handleReconnectBridge"
              @revoke="handleRevokeBridge"
              @rename="handleRenameBridge"
            />
          </div>
          <EmptyState
            v-else
            :icon="PortForwardIcon"
            :title="t('proxy.bridgeEmpty')"
            :desc="t('proxy.bridgesAutoHint')"
          >
            <template #action>
              <button class="fbtn fbtn-primary" data-action="bridge-empty-add" @click="openPairModal">
                <Plus :size="14" />
                <span>{{ t('proxy.addBridge') }}</span>
              </button>
            </template>
          </EmptyState>
        </div>
      </div>

      <!-- Fixed bottom action bar, the same recipe the task pages use
           (.form-footer): one row of pills pinned under the scroll area.
           Mappings tab: clear all + add mapping; bridges tab: download page +
           add bridge (clients are auto-registered, so that tab has no bar).
           Same slots, so the primary action sits bottom-right on both. -->
      <div v-if="activeTab === 'maps'" class="proxy-footer">
        <button
          type="button"
          class="fbtn fbtn-danger"
          data-action="maps-clear-all"
          :disabled="clearingAll || ports.length === 0"
          @click="handleClearAll"
        >{{ t('proxy.clearAll') }}</button>
        <button type="button" class="fbtn fbtn-primary" data-action="maps-add" @click="openAddForm">
          {{ t('proxy.addMapping') }}
        </button>
      </div>
      <div v-else-if="activeTab === 'bridges'" class="proxy-footer">
        <button type="button" class="fbtn" data-action="bridge-download" @click="openBridgeDownloadPage">
          {{ t('proxy.bridgeDownloadPage') }}
        </button>
        <button type="button" class="fbtn fbtn-primary" data-action="bridge-add" @click="openPairModal">
          {{ t('proxy.addBridge') }}
        </button>
      </div>

      <!-- Scan drawer: server host / this host's subnet / a bridge's scan result -->
      <ProxyScanDrawer
        :open="scanDrawer.effectiveOpen.value"
        :mode="scanMode"
        :mappings="ports"
        :bridge-id="scanBridgeId"
        :bridge-name="bridgeName(scanBridgeId)"
        :bridge-scan="scanBridgeId ? (bridgeScans[scanBridgeId] || null) : null"
        :bridge-ports-scan="scanBridgeId ? (bridgePortScans[scanBridgeId] || null) : null"
        :detected-ports="detectedPorts"
        :scanning="scanning"
        :scan-error="scanError"
        :lan-scanning="serverLanScan.status === 'busy'"
        :lan-scan-error="serverLanScan.status === 'error' ? (serverLanScan.error || '') : ''"
        :lan-devices="serverLanResult?.devices || []"
        :lan-scan-truncated="serverLanResult?.truncated === true"
        @close="scanDrawer.close()"
        @rescan="handleRescan"
        @pick="handleScanPick"
      />

      <!-- Add / edit mapping modal -->
      <ProxyMapFormModal
        :open="showForm"
        :bridges="bridges"
        :mappings="ports"
        :bridge-scans="bridgeScans"
        :editing="editingMapping"
        :prefill="formPrefill"
        :saving="formSaving"
        :error="formError"
        @close="closeForm"
        @submit="handleSaveForm"
      />

      <!-- Add bridge: pairing code modal -->
      <ProxyPairModal :open="showPairModal" @close="showPairModal = false" @paired="handlePaired" />

      <!-- Pick which interface to scan (before any probe is sent) -->
      <ProxyInterfacePickerModal
        :open="ifacePicker.open"
        :title="ifacePicker.title"
        :interfaces="ifacePicker.interfaces"
        :loading="ifacePicker.loading"
        :error="ifacePicker.error"
        @close="closeIfacePicker"
        @pick="pickInterface"
      />
    </div>
  </div>
</template>

<script setup>
import { XCircle, AlertTriangle, Info, Plus, Lock, Smartphone, ChevronDown, Cable as PortForwardIcon, Settings as SettingsIcon, Server as ServerIcon, Network as NetworkIcon, Link as LinkIcon } from 'lucide-vue-next'
import { ref, computed, reactive, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import ProxyPortItem from './ProxyPortItem.vue'
import ProxyServerCard from './ProxyServerCard.vue'
import ProxyBridgeCard from './ProxyBridgeCard.vue'
import ProxyScanDrawer from './ProxyScanDrawer.vue'
import ProxyMapFormModal from './ProxyMapFormModal.vue'
import ProxyPairModal from './ProxyPairModal.vue'
import ProxyInterfacePickerModal from './ProxyInterfacePickerModal.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import PanelTabBar from '@/components/common/PanelTabBar.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { useDialog } from '@/composables/useDialog'
import { usePortForward } from '@/composables/usePortForward.ts'
import { useTabDrawer } from '@/composables/useTabDrawer.ts'
import { useToast } from '@/composables/useToast.ts'
import { usePlatformDetect, isWindowsUA, isMacDesktopUA, isLinuxDesktopUA } from '@/composables/usePlatformDetect.ts'
import '@/assets/modal-footer-btn.css'
import { portForwardUnavailable, sshInstallHint } from '@/utils/portForwardUtils.ts'
import { getNative } from '@/utils/clawbenchNative'
import { apiDelete, apiGet, apiPost, apiPut } from '@/utils/api'
import { openExternalUrl } from '@/utils/externalLink'
import { appLog } from '@/utils/appLog'

const TAG = 'ProxyPanel'
const { t } = useI18n()

// Runtime declaration (not `defineProps<…>()`): this SFC's script block is
// plain JS. Whether this panel is the visible one — App.vue keeps panels alive
// with v-show, so mounting alone is not "opened".
const props = defineProps({
  active: { type: Boolean, default: false },
})

const {
  ports, detectedPorts, loading, refreshing, sshInfo, sshInfoResolved, tunnelStatus, tunnelChecking, tunnelError, tunnelErrorType,
  activeTransport, transportAllowsH2, localReachable, scanning, scanError,
  registerPort, updatePort, unregisterPort, unregisterAllPorts, setPortEnabled, detectPorts,
  checkTunnelHealth, refreshPortForward, transportAnnotation, openPortWithCheck, reconnectPort,
} = usePortForward()

const { isNativeApp, isAndroidApp, isWebApp } = usePlatformDetect()
const toast = useToast()
const dialog = useDialog()

// ── Tunnel-dependent visibility ───────────────────────────────────────────
// The tab itself is always shown (bridges and bridge mappings do not need a
// tunnel); the transport row and the tunnel banners hide when neither wire can
// carry forwards.
const tunnelUnavailable = computed(() => portForwardUnavailable(
  sshInfo.value?.enabled,
  transportAllowsH2.value,
  getNative()?.getCapabilities?.().tunnel !== false,
  sshInfoResolved.value,
))

const transportLabel = computed(() => {
  switch (activeTransport.value) {
    case 'ssh': return t('proxy.transportSsh')
    case 'h2': return t('proxy.transportH2')
    default: return ''
  }
})

const transportSuffix = computed(() => transportAnnotation())

/**
 * Whether any enabled mapping rides the tunnel (bridge mappings are bound by
 * the server and must not drive the tunnel banners).
 */
const hasEnabledPorts = computed(() => ports.value.some(p => p.enabled && p.targetKind !== 'bridge'))

const tunnelErrorDetail = computed(() => {
  if (!tunnelError.value && !tunnelErrorType.value) {
    return t('proxy.tunnelDisconnectedDetail')
  }
  const type = tunnelErrorType.value
  if (type === 'auth') return t('proxy.tunnelErrorAuth')
  if (type === 'network') return t('proxy.tunnelErrorNetwork')
  if (type === 'hostkey') return t('proxy.tunnelErrorHostKey')
  if (tunnelError.value) return tunnelError.value
  return t('proxy.tunnelDisconnectedDetail')
})

const tunnelGuideExpanded = ref(false)
const installContext = computed(() => sshInstallHint({
  windows: isWindowsUA,
  macDesktop: isMacDesktopUA,
  linuxDesktop: isLinuxDesktopUA,
}))

// ── Tabs ──────────────────────────────────────────────────────────────────
const activeTab = ref('maps')
const tabItems = computed(() => [
  { key: 'maps', label: t('proxy.tabMaps'), icon: LinkIcon, count: ports.value.length },
  { key: 'server', label: t('proxy.tabServer'), icon: ServerIcon },
  { key: 'clients', label: t('proxy.tabClients'), icon: Smartphone, count: clients.value.length },
  { key: 'bridges', label: t('proxy.tabBridges'), icon: NetworkIcon, count: connectors.value.length },
])

// ── Bridges (GET /api/connections/devices) ────────────────────────────────
const bridges = ref([])
const bridgesLoading = ref(false)

// Native clients register themselves from their login session; standalone
// bridges are paired with a one-time code. Same wire shape, two tabs: split on
// `kind` so each list only shows the devices the user acts on there.
const clients = computed(() => bridges.value.filter(b => b.kind !== 'connector'))
const connectors = computed(() => bridges.value.filter(b => b.kind === 'connector'))

// Cards are expanded by default (they are short); only the ones the user
// folded away are remembered, so a fresh list shows everything.
const COLLAPSED_STORAGE_KEY = 'clawbench-proxy-bridges-collapsed'
function loadCollapsedBridges() {
  try {
    const raw = localStorage.getItem(COLLAPSED_STORAGE_KEY)
    const parsed = raw ? JSON.parse(raw) : []
    return new Set(Array.isArray(parsed) ? parsed.filter(x => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}
const collapsedBridges = ref(loadCollapsedBridges())

function toggleBridge(id) {
  const next = new Set(collapsedBridges.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  collapsedBridges.value = next
  try {
    localStorage.setItem(COLLAPSED_STORAGE_KEY, JSON.stringify([...next]))
  } catch {
    // Storage unavailable — the in-memory collapse state still works this session.
  }
}

function bridgeOf(id) {
  return bridges.value.find(b => b.id === id) || null
}
function bridgeName(id) {
  return bridgeOf(id)?.name || ''
}
/** Unknown (device list not loaded / failed) reads as online so status falls back to the mapping's own flag. */
function bridgeOnline(id) {
  const b = bridgeOf(id)
  return b ? !!b.online : true
}

async function loadBridges() {
  bridgesLoading.value = true
  try {
    const res = await apiGet('/api/connections/devices')
    const list = Array.isArray(res?.devices) ? res.devices : []
    bridges.value = list.filter(d => !d.revoked)
  } catch (e) {
    appLog.w(TAG, 'loading bridges failed', e)
  } finally {
    bridgesLoading.value = false
  }
}

/** Per-bridge LAN scan state: { status: 'busy'|'done'|'error', error?, result? }. */
const bridgeScans = reactive({})
/** Per-bridge own-listening-port scan state: { status: 'busy'|'done'|'error', error?, ports? }. */
const bridgePortScans = reactive({})

async function scanBridgePorts(id) {
  const prev = bridgePortScans[id]
  bridgePortScans[id] = { status: 'busy', ports: prev?.ports || [] }
  try {
    const res = await apiPost('/api/connections/devices/listen-ports', { device_id: id }, { timeoutMs: 30_000 })
    if (!res?.ok) {
      bridgePortScans[id] = { status: 'error', error: res?.error || '' }
      toast.show(t('proxy.bridgeScanFailed'), { type: 'error', icon: 'error' })
      return
    }
    bridgePortScans[id] = { status: 'done', ports: Array.isArray(res.ports) ? res.ports : [] }
  } catch (e) {
    appLog.w(TAG, 'bridge listen-ports failed', e)
    bridgePortScans[id] = { status: 'error', error: e instanceof Error ? e.message : String(e) }
    toast.show(t('proxy.bridgeScanFailed'), { type: 'error', icon: 'error' })
  }
}

async function scanBridge(id, cidr) {
  if (cidr === undefined) {
    void openBridgeLanPicker(id)
    return
  }
  const prev = bridgeScans[id]
  bridgeScans[id] = { status: 'busy', result: prev?.result }
  try {
    const res = await apiPost('/api/connections/scan', { device_id: id, cidr })
    if (!res?.ok) {
      bridgeScans[id] = { status: 'error', error: res?.error || '' }
      toast.show(t('proxy.bridgeScanFailed'), { type: 'error', icon: 'error' })
      return
    }
    bridgeScans[id] = { status: 'done', result: res.result || { devices: [] } }
  } catch (e) {
    appLog.w(TAG, 'bridge scan failed', e)
    bridgeScans[id] = { status: 'error', error: e instanceof Error ? e.message : String(e) }
    toast.show(t('proxy.bridgeScanFailed'), { type: 'error', icon: 'error' })
  }
}

async function handleRevokeBridge(bridge) {
  const ok = await dialog.confirm(t('proxy.bridgeRevokeConfirm', { name: bridge.name || bridge.id }), {
    title: t('proxy.bridgeRevokeTitle'),
    confirmText: t('proxy.bridgeRevoke'),
    cancelText: t('common.cancel'),
    dangerous: true,
  })
  if (!ok) return
  try {
    await apiDelete(`/api/connections/devices?device_id=${encodeURIComponent(bridge.id)}`)
    delete bridgeScans[bridge.id]
    toast.show(t('proxy.bridgeRevoked', { name: bridge.name || bridge.id }), { icon: 'success', type: 'success' })
    await loadBridges()
    await loadPortsSafe()
  } catch (e) {
    toast.show(e instanceof Error ? e.message : String(e), { type: 'error', icon: 'error' })
  }
}

// ── Bridge download page ──────────────────────────────────────────────────
// Opened through the native bridge, not a `target="_blank"` anchor: the
// Electron window denies popups and the Android WebView never enables
// multiple windows, so a same-origin link in a new tab silently did nothing
// in the clients. Absolute URL — both native handlers reject relative ones.
function openBridgeDownloadPage() {
  openExternalUrl(`${window.location.origin}/bridge/`)
}

// ── Add bridge (pairing code) ─────────────────────────────────────────────
const showPairModal = ref(false)
function openPairModal() {
  showPairModal.value = true
}
function handlePaired() {
  // The bridge shows up once it pairs; refresh the list opportunistically.
  void loadBridges()
}

// ── Reconnect a bridge: drop its live channel so the client dials again ────
async function handleReconnectBridge(bridge) {
  try {
    await apiPost('/api/connections/devices/reconnect', { device_id: bridge.id })
    toast.show(t('proxy.bridgeReconnected', { name: bridge.name || bridge.id }), { icon: 'link', type: 'success' })
    await loadBridges()
    await loadPortsSafe()
  } catch (e) {
    toast.show(e instanceof Error && e.message ? e.message : t('proxy.bridgeReconnectFailed'), { type: 'error', icon: 'error' })
  }
}

// ── Rename a bridge: only the display name changes (ID / mappings / channel
// untouched). A user-chosen name wins over the name the device reports on
// reconnect.
async function handleRenameBridge(bridge) {
  const next = await dialog.prompt(t('proxy.bridgeRenamePrompt'), {
    title: t('proxy.bridgeRename'),
    value: bridge.name || '',
    placeholder: t('proxy.bridgeRenamePlaceholder'),
    confirmText: t('common.save'),
    cancelText: t('common.cancel'),
    singleLine: true,
  })
  if (typeof next !== 'string') return
  const name = next.trim()
  if (!name || name === bridge.name) return
  try {
    await apiPut('/api/connections/devices', { device_id: bridge.id, name })
    toast.show(t('proxy.bridgeRenamed', { name }), { icon: 'success', type: 'success' })
    await loadBridges()
  } catch (e) {
    toast.show(e instanceof Error && e.message ? e.message : t('proxy.bridgeRenameFailed'), { type: 'error', icon: 'error' })
  }
}

async function loadPortsSafe() {
  try {
    await refreshPortForward()
  } catch {
    // Refresh failures are reported by the composable / list state.
  }
}

// ── Server card (the single "server host" entry) ──────────────────────────
/** { status: 'idle'|'busy'|'done'|'error', error?, ports? } */
const serverPortsScan = reactive({ status: 'idle', error: '', ports: [] })
/** { status: 'idle'|'busy'|'done'|'error', error?, result? } */
const serverLanScan = reactive({ status: 'idle', error: '', result: null })
const serverLanResult = computed(() =>
  serverLanScan.status === 'done' ? serverLanScan.result : null)

async function scanServerPorts() {
  if (serverPortsScan.status === 'busy') return
  serverPortsScan.status = 'busy'
  serverPortsScan.error = ''
  try {
    await detectPorts()
    if (scanError.value) {
      serverPortsScan.status = 'error'
      serverPortsScan.error = scanError.value
      serverPortsScan.ports = []
      return
    }
    serverPortsScan.ports = [...detectedPorts.value]
    serverPortsScan.status = 'done'
  } catch (e) {
    serverPortsScan.status = 'error'
    serverPortsScan.error = e instanceof Error ? e.message : String(e)
  }
}

async function scanServerLan(cidr) {
  if (serverLanScan.status === 'busy') return
  // No cidr = the card button was pressed: ask which interface first.
  if (cidr === undefined) {
    void openServerLanPicker()
    return
  }
  serverLanScan.status = 'busy'
  serverLanScan.error = ''
  try {
    const res = await apiPost('/api/proxy/lan-scan', { where: 'server', cidr }, { timeoutMs: 60_000 })
    serverLanScan.result = res || { devices: [] }
    serverLanScan.status = 'done'
  } catch (e) {
    serverLanScan.status = 'error'
    serverLanScan.error = e instanceof Error ? e.message : String(e)
  }
}

// ── Scan drawer ───────────────────────────────────────────────────────────
const scanDrawer = useTabDrawer('proxy')
const scanMode = ref('server')
const scanBridgeId = ref('')

function openServerPortsResult() {
  if (serverPortsScan.status !== 'done') return
  // Render the card's own result, not the composable's global `detectedPorts`
  // (a background refresh must not silently change what the drawer shows).
  detectedPorts.value = [...serverPortsScan.ports]
  scanMode.value = 'server'
  scanBridgeId.value = ''
  scanDrawer.open()
}

function openServerLanResult() {
  if (serverLanScan.status !== 'done') return
  scanMode.value = 'lan'
  scanBridgeId.value = ''
  scanDrawer.open()
}

function openBridgeResult(id) {
  scanMode.value = 'bridge'
  scanBridgeId.value = id
  scanDrawer.open()
}

function openBridgePortsResult(id) {
  scanMode.value = 'bridgePorts'
  scanBridgeId.value = id
  scanDrawer.open()
}

// ── Interface picker: every scan first asks WHICH NIC to probe ───────────
// A LAN scan is a read of someone's internal network; pointing it at the
// whole machine by accident (docker0, VPN, a foreign subnet) is both slow and
// looks like a scanner. So the button only opens this picker; the actual scan
// request leaves when the user picks a row (or 「all interfaces」).
/**
 * { open, target: 'server' | 'bridge', bridgeId, title, interfaces, loading, error }
 */
const ifacePicker = reactive({
  open: false,
  target: 'server',
  bridgeId: '',
  title: '',
  interfaces: [],
  loading: false,
  error: '',
})

/** Last pick per target, so the drawer's 重新扫描 repeats it instead of re-asking. */
const lastScanCidr = reactive({ server: null, bridge: {} })

function closeIfacePicker() {
  ifacePicker.open = false
  ifacePicker.loading = false
  ifacePicker.error = ''
}

async function openServerLanPicker() {
  ifacePicker.target = 'server'
  ifacePicker.bridgeId = ''
  ifacePicker.title = t('proxy.ifacePickTitleServer')
  ifacePicker.interfaces = []
  ifacePicker.error = ''
  ifacePicker.loading = true
  ifacePicker.open = true
  try {
    const res = await apiGet('/api/proxy/lan-interfaces')
    ifacePicker.interfaces = Array.isArray(res?.interfaces) ? res.interfaces : []
  } catch (e) {
    ifacePicker.error = e instanceof Error ? e.message : String(e)
  } finally {
    ifacePicker.loading = false
  }
}

async function openBridgeLanPicker(id) {
  const bridge = bridgeOf(id)
  ifacePicker.target = 'bridge'
  ifacePicker.bridgeId = id
  ifacePicker.title = t('proxy.ifacePickTitleBridge', { name: bridge?.name || bridge?.id || id })
  ifacePicker.interfaces = []
  ifacePicker.error = ''
  ifacePicker.loading = true
  ifacePicker.open = true
  try {
    const res = await apiPost('/api/connections/devices/interfaces', { device_id: id })
    if (res?.ok === false) {
      ifacePicker.error = res?.error || t('proxy.ifacePickFailed')
    } else {
      ifacePicker.interfaces = Array.isArray(res?.interfaces) ? res.interfaces : []
    }
  } catch (e) {
    ifacePicker.error = e instanceof Error ? e.message : String(e)
  } finally {
    ifacePicker.loading = false
  }
}

function pickInterface(cidr) {
  const target = ifacePicker.target
  const bridgeId = ifacePicker.bridgeId
  closeIfacePicker()
  if (target === 'bridge') {
    lastScanCidr.bridge[bridgeId] = cidr
    void scanBridge(bridgeId, cidr)
    return
  }
  lastScanCidr.server = cidr
  void scanServerLan(cidr)
}

function handleRescan() {
  if (scanMode.value === 'bridgePorts') {
    const id = scanBridgeId.value
    if (!id) return
    void scanBridgePorts(id)
    return
  }
  if (scanMode.value === 'bridge') {
    // Repeat the last chosen subnet for this bridge; nobody to ask again.
    const id = scanBridgeId.value
    if (!id) return
    const again = lastScanCidr.bridge[id]
    if (again === undefined) {
      void scanBridge(id)
      return
    }
    void scanBridge(id, again)
    return
  }
  if (scanMode.value === 'lan') {
    // Same subnet as last time (drawer 重新扫描 never re-asks); if there was no
    // last pick, ask now instead of silently scanning everything.
    if (lastScanCidr.server === null) {
      void openServerLanPicker()
      return
    }
    void scanServerLan(lastScanCidr.server)
    return
  }
  void scanServerPorts()
}

/** A scanned candidate was clicked: prefill the add-mapping form. */
function handleScanPick(candidate) {
  scanDrawer.close()
  // What a scanned port speaks is not stored on the mapping: every scan
  // candidate becomes an ordinary TCP target (the server probes the service).
  const protocol = 'tcp'
  let prefill
  if (candidate.kind === 'server') {
    prefill = { direction: 'forward', targetKind: 'local', protocol, host: '', port: candidate.port }
  } else if (candidate.kind === 'lan') {
    prefill = { direction: 'reverse', targetKind: 'local', protocol, host: candidate.ip, port: candidate.port }
  } else if (candidate.kind === 'bridgePorts') {
    // The bridge's own listening port: a reverse bridge mapping aimed at the
    // bridge's loopback (the device itself dials 127.0.0.1:<port>).
    prefill = {
      direction: 'reverse',
      targetKind: 'bridge',
      deviceId: candidate.bridgeId,
      protocol,
      host: '127.0.0.1',
      port: candidate.port,
    }
  } else {
    prefill = {
      direction: 'reverse',
      targetKind: 'bridge',
      deviceId: candidate.bridgeId,
      protocol,
      host: candidate.ip,
      port: candidate.port,
    }
  }
  openAddFromScan(prefill)
}

// ── Mapping list actions ──────────────────────────────────────────────────
const togglingPorts = ref(new Set())
const testingPorts = ref(new Set())
const reconnectingPorts = ref(new Set())

async function handleReconnect(localPort) {
  if (reconnectingPorts.value.has(localPort)) return
  reconnectingPorts.value.add(localPort)
  reconnectingPorts.value = new Set(reconnectingPorts.value)
  try {
    await reconnectPort(localPort)
  } finally {
    reconnectingPorts.value.delete(localPort)
    reconnectingPorts.value = new Set(reconnectingPorts.value)
  }
}

async function handleOpenMapping(localPort) {
  const p = ports.value.find(x => x.localPort === localPort)
  if (!p) return
  if (p.protocol === 'serial') {
    // Serial mappings have no URL: open a terminal tab attached to the mapping
    // (App switches to the terminal tab and hands the mapping local port over).
    window.dispatchEvent(new CustomEvent('clawbench-open-terminal-serial', {
      detail: { localPort: p.localPort, name: p.name || '' },
    }))
    return
  }
  openPortWithCheck(localPort, p.detectedProtocol || '', p.host || '')
}

async function handleTestMapping(localPort) {
  if (testingPorts.value.has(localPort)) return
  testingPorts.value.add(localPort)
  testingPorts.value = new Set(testingPorts.value)
  try {
    const res = await apiPost('/api/connections/test', { local_port: localPort })
    if (res?.reachable) {
      toast.show(t('proxy.testOk'), { icon: 'success', type: 'success' })
    } else {
      toast.show(`${t('proxy.testFailed')}${res?.error ? ' — ' + res.error : ''}`, { icon: 'blocked', type: 'error' })
    }
  } catch (e) {
    toast.show(e instanceof Error && e.message ? e.message : t('proxy.testFailed'), { icon: 'blocked', type: 'error' })
  } finally {
    testingPorts.value.delete(localPort)
    testingPorts.value = new Set(testingPorts.value)
  }
}

async function handleRemove(localPort) {
  const p = ports.value.find(x => x.localPort === localPort)
  const ok = await dialog.confirm(
    t('proxy.removeMappingConfirm', { name: p?.name || String(localPort) }),
    { title: t('proxy.removeMappingTitle'), confirmText: t('common.delete'), cancelText: t('common.cancel'), dangerous: true },
  )
  if (!ok) return
  try {
    await unregisterPort(localPort)
  } catch (e) {
    toast.show(e instanceof Error && e.message ? e.message : t('proxy.deleteMappingFailed'), { type: 'error', icon: 'error' })
  }
}

async function handleToggleEnabled(localPort, enabled) {
  if (togglingPorts.value.has(localPort)) return
  togglingPorts.value.add(localPort)
  togglingPorts.value = new Set(togglingPorts.value)
  try {
    await setPortEnabled(localPort, enabled)
  } catch (e) {
    toast.show(e?.message || t('proxy.toggleFailed'), { type: 'error', icon: 'error' })
  } finally {
    togglingPorts.value.delete(localPort)
    togglingPorts.value = new Set(togglingPorts.value)
  }
}

// ── Add / edit mapping ────────────────────────────────────────────────────
const showForm = ref(false)
const editingMapping = ref(null)
const formPrefill = ref(null)
const formError = ref('')
const formSaving = ref(false)

function openAddForm() {
  editingMapping.value = null
  formPrefill.value = null
  formError.value = ''
  showForm.value = true
}

function openAddFromScan(prefill) {
  editingMapping.value = null
  formPrefill.value = prefill
  formError.value = ''
  showForm.value = true
}

function handleEdit(localPort) {
  const m = ports.value.find(p => p.localPort === localPort)
  if (!m) return
  editingMapping.value = m
  formPrefill.value = null
  formError.value = ''
  showForm.value = true
}

function closeForm() {
  if (formSaving.value) return
  showForm.value = false
}

async function handleSaveForm({ payload, localPort }) {
  if (formSaving.value) return
  formSaving.value = true
  formError.value = ''
  const extra = {
    targetKind: payload.targetKind,
    deviceId: payload.deviceId,
    serial: payload.serial || null,
  }
  try {
    if (localPort !== null) {
      await updatePort(localPort, payload.port, payload.host, payload.name, payload.protocol, payload.direction, extra)
    } else {
      await registerPort(payload.port, payload.name, payload.protocol, payload.host, payload.direction,
        payload.localPort ? { ...extra, localPort: payload.localPort } : extra)
    }
    showForm.value = false
    editingMapping.value = null
  } catch (e) {
    formError.value = e instanceof Error && e.message ? e.message : t('proxy.formSaveFailed')
  } finally {
    formSaving.value = false
  }
}

// ── Header actions ────────────────────────────────────────────────────────
async function handleRefresh() {
  await Promise.all([refreshPortForward().catch(() => {}), loadBridges()])
}

function handleOpenSettings() {
  window.dispatchEvent(new CustomEvent('open-port-forward-settings'))
}

const clearingAll = ref(false)
async function handleClearAll() {
  if (clearingAll.value || ports.value.length === 0) return
  const ok = await dialog.confirm(t('proxy.clearAllConfirm', { count: ports.value.length }), {
    title: t('proxy.clearAll'),
    dangerous: true,
  })
  if (!ok) return
  clearingAll.value = true
  try {
    await unregisterAllPorts()
  } catch {
    toast.show(t('proxy.clearAllFailed'), { type: 'error', icon: 'error' })
  } finally {
    clearingAll.value = false
  }
}

async function handleRetryTunnel() {
  const prevStatus = tunnelStatus.value
  try {
    await checkTunnelHealth()
  } catch {
    toast.show(t('proxy.toast.checkFailed'), { icon: 'blocked', type: 'error' })
    return
  }
  if (tunnelStatus.value === 'ok') {
    toast.show(t('proxy.toast.tunnelRecovered', { transport: transportSuffix.value }), { icon: 'link', type: 'success' })
  } else if (tunnelStatus.value === 'degraded' && prevStatus === 'disconnected') {
    toast.show(t('proxy.toast.tunnelConnectedNoResponse', { transport: transportSuffix.value }), { icon: 'info', type: 'info' })
  } else if (tunnelStatus.value === 'disconnected') {
    toast.show(t('proxy.toast.tunnelStillDisconnected', { transport: transportSuffix.value }), { icon: 'blocked', type: 'error' })
  } else if (tunnelStatus.value === 'degraded') {
    toast.show(t('proxy.toast.portsStillNoResponse'), { icon: 'blocked', type: 'error' })
  }
}

// Refresh whenever the panel becomes the visible one, and load the bridge list.
watch(() => props.active, (isActive) => {
  if (isActive) {
    refreshPortForward().catch(() => {})
    void loadBridges()
  }
}, { immediate: true })

onMounted(() => {
  // The bridge list drives the type labels and bridge cards even before the
  // first active watcher tick in tests/stubs.
  if (bridges.value.length === 0) void loadBridges()
})
</script>

<style scoped>
.proxy-panel-content {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  background: var(--panel-page-bg);
}

.proxy-panel {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.proxy-scroll {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-3);
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
}

/* Compact header — flush to panel edges, matches settings/stats header style */
.proxy-header {
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  gap: var(--space-3);
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
}

.proxy-header-leading {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
}

.proxy-header-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  flex: 0 1 auto;
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Current-transport pill beside the header title: lighter than the title so
   the two read as status vs. heading, not one run of text. */
.proxy-transport-tag {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  padding: 0 var(--space-2);
  height: calc(18 * var(--dp, 1px));
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-full, 999px);
  background: color-mix(in srgb, var(--text-primary) 8%, var(--bg-secondary));
  color: var(--text-secondary, #666);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  white-space: nowrap;
}

.create-btn,
.header-btn {
  border: none;
  background: transparent;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
  position: relative;
}

.header-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* Tunnel status banner */
.tunnel-banner {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-md);
  border-left: 3px solid;
  flex-shrink: 0;
}

.tunnel-banner.error {
  background: rgba(239, 68, 68, 0.08);
  border-left-color: #ef4444;
  color: #dc2626;
}

.tunnel-banner.warning {
  background: rgba(245, 158, 11, 0.08);
  border-left-color: #f59e0b;
  color: #d97706;
}

.tunnel-banner.tip {
  background: rgba(59, 130, 246, 0.06);
  border-left: none;
  color: var(--text-secondary, #666);
}

.tunnel-banner.tip .tunnel-banner-detail {
  opacity: 1;
}

.tunnel-banner svg {
  flex-shrink: 0;
  margin-top: 1px;
}

.tunnel-banner-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.tunnel-banner-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.tunnel-banner-detail {
  font-size: var(--font-size-xs);
  opacity: var(--opacity-hover);
}

.tunnel-retry-btn {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: 50%;
  background: rgba(255, 255, 255, 0.15);
  cursor: pointer;
  transition: background var(--duration-base);
  margin-left: auto;
  align-self: center;
}

.tunnel-retry-btn:disabled {
  cursor: not-allowed;
  opacity: var(--opacity-muted);
}

/* Tunnel guide (web mode) */
.tunnel-guide {
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-md);
  overflow: hidden;
  flex-shrink: 0;
}

.tunnel-guide-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
  cursor: pointer;
  transition: background var(--duration-base);
  user-select: none;
}

.tunnel-guide-header:active {
  background: var(--bg-secondary, #eee);
}

.tunnel-guide-chevron {
  margin-left: auto;
  transition: transform var(--duration-slow);
}

.tunnel-guide-chevron.expanded {
  transform: rotate(180deg);
}

.tunnel-guide-body {
  padding: 0 var(--space-5) var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.tunnel-guide-intro {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  line-height: var(--line-height-snug);
}

.tunnel-guide-steps {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.tunnel-guide-step {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  line-height: var(--line-height-snug);
}

.tunnel-guide-install {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  margin-top: var(--space-1);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-snug);
}

.tunnel-guide-install-hint {
  color: var(--text-muted, #999);
  font-weight: var(--font-weight-semibold);
}

.tunnel-guide-install-link {
  color: var(--accent-color, #0066cc);
  text-decoration: none;
}

.tunnel-guide-install-note {
  color: var(--text-secondary, #666);
}

.tunnel-guide-install-code {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs);
  color: var(--text-primary, #1a1a1a);
  word-break: break-all;
  line-height: var(--line-height-normal);
}

.tunnel-guide-command {
  background: var(--bg-tertiary, #f5f5f5);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-xs);
  padding: var(--space-3) var(--space-4);
  margin-top: var(--space-1);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.tunnel-guide-command code {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs);
  color: var(--text-primary, #1a1a1a);
  word-break: break-all;
  line-height: var(--line-height-normal);
  white-space: pre-wrap;
  display: block;
}

.tunnel-guide-copy {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  padding: var(--space-1) var(--space-3);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-xs);
  background: none;
  color: var(--text-secondary, #666);
  font-size: var(--font-size-2xs);
  cursor: pointer;
  transition: all var(--duration-base);
  align-self: flex-end;
}

.tunnel-guide-fingerprint {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
  font-size: var(--font-size-2xs);
  margin-top: var(--space-1);
}

.fingerprint-label {
  color: var(--text-muted, #999);
  flex-shrink: 0;
}

.fingerprint-value {
  font-family: var(--font-mono);
  color: var(--text-muted, #999);
  word-break: break-all;
}

.proxy-pane {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-height: 0;
}

.proxy-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.5;
}

/* Fixed bottom bar for the bridges + mappings tabs — same recipe as the task
   form footer: one nowrap row of pills that scrolls horizontally instead of
   wrapping. */
.proxy-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  justify-content: safe flex-end;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  background: var(--bg-primary, #ffffff);
  border-top: 1px solid var(--border-color, #e5e5e5);
  flex-shrink: 0;
  overflow-x: auto;
  overflow-y: hidden;
}

.proxy-bridge-list,
.proxy-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.proxy-skeleton {
  /* 16dp is `.proxy-port-item`'s inset. */
  --panel-skeleton-inset: calc(16 * var(--dp));
  padding: var(--space-2) 0;
}
</style>
