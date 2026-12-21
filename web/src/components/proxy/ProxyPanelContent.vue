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
      </div>
      <RefreshButton
        class="header-btn"
        data-action="proxy-refresh"
        :size="14"
        :loading="refreshing"
        :disabled="refreshing"
        :title="t('common.refresh')"
        @click="refreshPortForward"
      >
      </RefreshButton>
      <button class="header-btn" data-action="proxy-scan" @click="handleOpenScan" :title="t('proxy.scanTitle')">
        <Search :size="14" />
      </button>
      <!-- Jump to the port-mapping settings panel. Dispatches an event rather
           than switching tabs directly so App.vue can record the proxy panel as
           the return origin — Back (Android hardware / edge swipe) then lands
           here instead of on whatever tab preceded the jump. -->
      <button class="header-btn" data-action="proxy-open-settings" :title="t('proxy.openSettings')" @click="handleOpenSettings">
        <SettingsIcon :size="14" />
      </button>
      <!-- Bulk delete. Hidden when there is nothing to delete (the empty state
           already offers "add"), disabled while the pass runs so a second click
           cannot delete a mapping added in the meantime. -->
      <button
        v-if="ports.length > 0"
        class="header-btn"
        data-action="proxy-clear-all"
        :disabled="clearingAll"
        :title="t('proxy.clearAll')"
        @click="handleClearAll"
      >
        <Trash2 :size="14" />
      </button>
      <button class="create-btn is-primary" data-action="proxy-add" @click="openAddForm" :title="t('proxy.addPort')">
        <Plus :size="16" />
      </button>
    </ActionBar>

    <div class="proxy-panel">
      <!-- Current transport. Server-configured (`port_forward.transport`), so it
           is shown in web mode too: the server decides and every client
           follows. Hidden while the value is still unknown rather than
           guessing. -->
      <div v-if="transportLabel" class="tunnel-transport">
        <span class="tunnel-transport-key">{{ t('proxy.transportLabel') }}</span>
        <span class="tunnel-transport-value">{{ transportLabel }}</span>
      </div>

      <!-- App mode: tunnel status banners -->
      <template v-if="isNativeApp">
        <!-- Tunnel problem banners. Gated on there being an enabled mapping to
             carry: with none, the native service is stopped on purpose (see
             syncToNative — it would otherwise burn battery for no work), so a
             "disconnected" verdict describes a deliberate idle state, not a
             failure. Showing the red error there misleads ("check network or
             reload") when the empty state right below already says there is
             nothing to forward. Once a mapping exists the banners are honest
             and must appear. -->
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
             keeps running while minimized, so "grant background permission or
             the tunnel gets killed" does not apply to it. -->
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

      <!-- Registered ports list -->
      <div class="proxy-zones">
        <div class="proxy-zone-registered">
          <!-- Loading -->
          <div v-if="loading" class="proxy-skeleton">
            <PanelSkeleton variant="list" :rows="5" :meta="true" :label="t('common.loading')" />
          </div>

          <!-- Port list -->
          <div v-else-if="ports.length > 0" class="proxy-list">
            <ProxyPortItem
              v-for="p in ports"
              :key="p.localPort"
              :port="p.port"
              :local-port="p.localPort"
              :host="p.host || ''"
              :name="p.name"
              :protocol="p.protocol"
              :direction="p.direction || 'forward'"
              :active="p.active"
              :enabled="p.enabled"
              :tunnel-disconnected="tunnelStatus === 'disconnected'"
              :tunnel-ready="localReachable.get(p.localPort) ?? null"
              :reconnecting="reconnectingPorts.has(p.localPort)"
              :connecting="connectingPorts.has(p.localPort)"
              :toggling="togglingPorts.has(p.localPort)"
              @open="openPortWithCheck"
              @open-external="openInExternalBrowser"
              @reconnect="handleReconnect"
              @edit="handleEdit"
              @remove="handleRemove"
              @toggle-enabled="handleToggleEnabled"
            />
          </div>

          <!-- Empty state -->
          <EmptyState
            v-else
            :icon="PortForwardIcon"
            :title="t('proxy.noPorts')"
            :desc="t('proxy.emptyHint')"
          >
            <template #action>
              <button class="fbtn fbtn-primary" data-action="proxy-empty-add" @click="openAddForm">
                <Plus :size="14" />
                <span>{{ t('proxy.addPort') }}</span>
              </button>
            </template>
          </EmptyState>
        </div>
      </div>

      <!-- Port scan drawer (bound to proxy tab: auto-hides on tab switch) -->
      <BottomSheet :open="scanDrawer.effectiveOpen.value" auto @close="scanDrawer.close()">
        <template #header>
          <Search :size="16" class="bs-header-icon" />
          <span class="bs-header-title">{{ t('proxy.scanTitle') }}</span>
          <span class="port-scan-header-spacer"></span>
          <RefreshButton
            :size="16"
            class="port-scan-rescan-icon"
            :loading="scanning || lanScanning"
            :disabled="scanning || lanScanning"
            :title="scanSegment === 'lan' ? t('proxy.lanScanRescan') : t('proxy.rescan')"
            @click.stop="rescanActive"
          />
        </template>
        <div class="port-scan-content">
          <!-- 两个分段：服务器本机（老的那条：/api/proxy/detect）与局域网设备
               （扫用户手上这台设备所在网段，由原生层做，网页端做不了）。 -->
          <div class="port-scan-segments">
            <button
              class="port-scan-segment"
              :class="{ active: scanSegment === 'server' }"
              data-action="scan-segment-server"
              @click="switchScanSegment('server')"
            >{{ t('proxy.scanTabServer') }}</button>
            <button
              class="port-scan-segment"
              :class="{ active: scanSegment === 'lan' }"
              :disabled="!lanScanSupported"
              :title="lanScanSupported ? '' : t('proxy.lanScanUnsupported')"
              data-action="scan-segment-lan"
              @click="switchScanSegment('lan')"
            >{{ t('proxy.scanTabLan') }}</button>
          </div>

          <!-- ── 服务器本机（老的一段） ── -->
          <template v-if="scanSegment === 'server'">
          <!-- First scan of the drawer: preview the result rows rather than a
               lone ring. The in-progress label stays as the live region. -->
          <div v-if="scanning" class="port-scan-loading port-scan-loading--skeleton">
            <PanelSkeleton variant="list" :rows="6" :meta="true" :label="t('proxy.scanInProgress')" />
          </div>

          <template v-else>
            <div v-if="detectedPortsNotRegistered.length > 0" class="port-scan-results">
              <div class="port-scan-count">{{ t('proxy.scanCount', { count: detectedPortsNotRegistered.length }) }}</div>
              <button
                v-for="p in detectedPortsNotRegistered"
                :key="p.port"
                class="port-scan-item"
                :class="p.protocol"
                @click="handleQuickAdd(p.port, p.protocol, p.processName)"
              >
                <span class="port-scan-item-port">{{ p.port }}</span>
                <span class="port-scan-item-proto">{{ p.protocol }}</span>
                <span v-if="p.processName" class="port-scan-item-process">
                  {{ p.processName }}<span v-if="p.processArgs"> {{ p.processArgs }}</span>
                </span>
                <Plus :size="14" class="port-scan-item-add" />
              </button>
            </div>

            <div v-else-if="scanError" class="port-scan-empty port-scan-error">
              <!-- Same glyph class as the "nothing found" branch below: both are
                   states of this one box, so they must not differ in size. The
                   error semantics (red, full opacity) are restored in the style
                   block, which is the only thing that should differ. -->
              <CircleAlert class="empty-state__icon" />
              <span>{{ t('proxy.scanFailed') }}</span>
              <button class="port-scan-retry" :disabled="scanning" @click="rescanPorts">
                {{ t('proxy.rescan') }}
              </button>
            </div>

            <div v-else class="port-scan-empty">
              <Search class="empty-state__icon" />
              <span>{{ t('proxy.scanNoResults') }}</span>
            </div>
          </template>
          </template>

          <!-- ── 局域网设备 ── -->
          <template v-else>
            <div v-if="!lanScanSupported" class="port-scan-empty port-scan-hint">
              <Info class="empty-state__icon" />
              <span>{{ t('proxy.lanScanUnsupported') }}</span>
            </div>

            <template v-else>
              <div class="lan-scan-bar">
                <label class="lan-scan-label">{{ t('proxy.lanInterfaceLabel') }}</label>
                <select
                  class="port-add-select lan-scan-select"
                  :value="lanSubnet"
                  @change="onLanSubnetChange"
                >
                  <option v-for="i in lanInterfaces" :key="i.cidr" :value="i.cidr">
                    {{ i.name }} — {{ i.ip }} ({{ i.cidr }})
                  </option>
                </select>
              </div>

              <div v-if="lanScanning" class="port-scan-loading port-scan-loading--skeleton">
                <PanelSkeleton variant="list" :rows="6" :meta="true" :label="t('proxy.lanScanScanning')" />
              </div>

              <template v-else>
                <div v-if="lanDevices.length > 0" class="port-scan-results">
                  <div class="port-scan-count">{{ t('proxy.lanScanDeviceCount', { count: lanDevices.length }) }}</div>
                  <div v-if="lanScanTruncated" class="lan-scan-truncated">{{ t('proxy.lanScanTruncated') }}</div>
                  <div v-for="dev in lanDevices" :key="dev.ip" class="lan-device">
                    <div class="lan-device-ip">{{ dev.ip }}</div>
                    <button
                      v-for="p in dev.ports"
                      :key="p.port"
                      class="port-scan-item"
                      :class="p.protocol"
                      @click="openLanQuickAdd(dev.ip, p.port, p.protocol)"
                    >
                      <span class="port-scan-item-port">{{ p.port }}</span>
                      <span class="port-scan-item-proto">{{ p.protocol }}</span>
                      <span v-if="isLanPortMapped(dev.ip, p.port)" class="lan-mapped-tag">{{ t('proxy.lanMapped') }}</span>
                      <Plus :size="14" class="port-scan-item-add" />
                    </button>
                  </div>
                </div>

                <div v-else-if="lanScanError" class="port-scan-empty port-scan-error">
                  <CircleAlert class="empty-state__icon" />
                  <span>{{ lanScanError }}</span>
                  <button class="port-scan-retry" :disabled="lanScanning" @click="scanLan">{{ t('proxy.rescan') }}</button>
                </div>

                <div v-else-if="lanInterfaces.length === 0" class="port-scan-empty port-scan-hint">
                  <Info class="empty-state__icon" />
                  <span>{{ t('proxy.lanScanNoInterfaces') }}</span>
                </div>

                <div v-else class="port-scan-empty">
                  <Search class="empty-state__icon" />
                  <span>{{ t('proxy.lanScanNoDevices') }}</span>
                </div>
              </template>
            </template>
          </template>
        </div>
      </BottomSheet>

      <!-- Add/Edit Modal (shared) -->
      <ModalDialog :open="showForm" @close="showForm = false">
        <template #header>
          <Server :size="16" class="modal-header-icon" />
          <span class="modal-title">{{ isEditMode ? t('proxy.editPort') : t('proxy.addPort') }}</span>
        </template>
        <div class="port-add-content">
          <div v-if="formError" class="port-add-error">{{ formError }}</div>
          <div class="port-add-row">
            <label class="port-add-label">{{ t('proxy.directionLabel') }}</label>
            <!-- Direction is fixed once registered: it determines which side
                 owns the listening port, so flipping it is a different mapping. -->
            <select v-model="formDirection" class="port-add-select" :disabled="isEditMode">
              <option value="forward">{{ t('proxy.directionForward') }}</option>
              <option value="reverse">{{ t('proxy.directionReverse') }}</option>
            </select>
          </div>
          <div class="port-add-hint">
            {{ formDirection === 'reverse' ? t('proxy.directionReverseHint') : t('proxy.directionForwardHint') }}
          </div>
          <div v-if="formDirection === 'reverse' && formHost" class="port-add-hint" data-hint="reverse-host">
            {{ t('proxy.reverseHostHint') }}
          </div>
          <div class="port-add-row">
            <label class="port-add-label">{{ t('proxy.protocolLabel') }}</label>
            <select v-model="formProtocol" class="port-add-select">
              <option value="http">HTTP</option>
              <option value="https">HTTPS</option>
            </select>
          </div>
          <div class="port-add-row">
            <label class="port-add-label">{{ formPortLabel }} *</label>
            <input
              ref="portInputRef"
              v-model="formPort"
              type="number"
              class="port-add-input"
              :placeholder="formPortLabel"
              min="1"
              max="65535"
              :readonly="isEditMode"
              @keydown.enter="handleSave"
            />
          </div>
          <div class="port-add-row">
            <label class="port-add-label">{{ formHostLabel }}</label>
            <input
              v-model="formHost"
              type="text"
              class="port-add-input"
              :placeholder="formHostLabel"
              @keydown.enter="handleSave"
            />
          </div>
          <div class="port-add-row">
            <label class="port-add-label">{{ t('proxy.namePlaceholder') }}</label>
            <input
              v-model="formName"
              type="text"
              class="port-add-input"
              :placeholder="t('proxy.namePlaceholder')"
              @keydown.enter="handleSave"
            />
          </div>
        </div>
        <template #footer>
          <button class="fbtn" @click="showForm = false">{{ t('common.cancel') }}</button>
          <button class="fbtn fbtn-primary" data-action="proxy-save" @click="handleSave" :disabled="!isValidPort || saving">{{ saving ? '...' : t('common.confirm') }}</button>
        </template>
      </ModalDialog>

    </div>
  </div>
</template>

<script setup>
import { XCircle, AlertTriangle, Info, Plus, Search, Lock, Smartphone, ChevronDown, Cable as PortForwardIcon, Server, CircleAlert, Settings as SettingsIcon, Trash2 } from 'lucide-vue-next'
import { ref, computed, nextTick, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ProxyPortItem from './ProxyPortItem.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { useDialog } from '@/composables/useDialog'
import { usePortForward } from '@/composables/usePortForward.ts'
import { useTabDrawer } from '@/composables/useTabDrawer.ts'
import { useToast } from '@/composables/useToast.ts'
import { usePlatformDetect, isWindowsUA, isMacDesktopUA, isLinuxDesktopUA } from '@/composables/usePlatformDetect.ts'
import { sshInstallHint } from '@/utils/portForwardUtils.ts'

const { t } = useI18n()

// Whether this panel is the visible one. App.vue keeps panels alive with
// v-show, so mounting alone is not "opened" — the panel must also be the
// active tab. Used to auto-refresh the port list + tunnel verdict on open.
// Runtime declaration (not `defineProps<…>()`): this SFC's script block is
// plain JS, where TS type syntax fails to parse.
const props = defineProps({
  active: { type: Boolean, default: false },
})

// Form state (shared for add & edit)
const showForm = ref(false)
const editingLocalPort = ref(null) // null = add mode, number = edit mode
const formPort = ref('')
const formName = ref('')
const formHost = ref('')
const formProtocol = ref('http')
const formDirection = ref('forward')
const portInputRef = ref(null)
const formError = ref('')
const saving = ref(false)

// Direction-dependent field labels: `port` and `host` mean different things on
// each side of the tunnel, so the form must say which end it is asking about.
const formPortLabel = computed(() =>
  formDirection.value === 'reverse' ? t('proxy.portLabelReverse') : t('proxy.portLabelForward'))
const formHostLabel = computed(() =>
  formDirection.value === 'reverse' ? t('proxy.hostLabelReverse') : t('proxy.hostLabelForward'))

const tunnelGuideExpanded = ref(false)
const togglingPorts = ref(new Set())

const isEditMode = computed(() => editingLocalPort.value !== null)

// 打开表单时要预填的值（局域网扫描点进来的那条）。用对象而不是直接写
// formPort/formHost：showForm 的 watcher 会重置表单，预填必须在它里面做。
const pendingPrefill = ref(null)

// Reset form and auto-focus port input when modal opens
watch(showForm, (val) => {
  if (!val) return
  const prefill = pendingPrefill.value
  if (prefill) {
    pendingPrefill.value = null
    formPort.value = String(prefill.port)
    formHost.value = prefill.host
    formProtocol.value = prefill.protocol === 'https' ? 'https' : 'http'
    formDirection.value = prefill.direction
    formName.value = ''
    formError.value = ''
    saving.value = false
    nextTick(() => portInputRef.value?.focus())
    return
  }
  if (!isEditMode.value) {
    formPort.value = ''
    formName.value = ''
    formHost.value = ''
    formProtocol.value = 'http'
    formDirection.value = 'forward'
    formError.value = ''
    saving.value = false
    nextTick(() => portInputRef.value?.focus())
  }
})

const {
  ports, detectedPorts, loading, refreshing, sshInfo, tunnelStatus, tunnelChecking, tunnelError, tunnelErrorType,
  activeTransport, connectingPorts, localReachable, scanning, hasScanned, scanError,
  registerPort, updatePort, unregisterPort, unregisterAllPorts, setPortEnabled, detectPorts, rescanPorts,
  checkTunnelHealth, refreshPortForward, transportAnnotation, openPortWithCheck, openInExternalBrowser, reconnectPort,
  lanInterfaces, lanSubnet, lanDevices, lanScanning, lanScanError, lanScanTruncated, lanScanSupported,
  loadLanInterfaces, setLanSubnet, scanLan,
} = usePortForward()
// Host axis (see usePlatformDetect). `isNativeApp` is true for BOTH native
// hosts; `isAndroidApp` excludes the Electron desktop shell.
const { isNativeApp, isAndroidApp, isWebApp } = usePlatformDetect()
// `isAppMode` is true for BOTH native hosts (it is just isNativeApp()), so any
// banner whose copy is Android-specific must additionally exclude the Electron
// desktop shell. Same predicate as SettingsCategory.vue / FileManagerContent.vue.
const toast = useToast()

// Human label for the transport the server is configured to use. '' when the
// value is not known yet, so the row is hidden instead of showing a made-up
// value. Only the two concrete wires exist — there is no automatic mode.
const transportLabel = computed(() => {
  switch (activeTransport.value) {
    case 'ssh': return t('proxy.transportSsh')
    case 'h2': return t('proxy.transportH2')
    default: return ''
  }
})

// Parenthesized annotation appended to the status banners/toasts once a single
// wire is known (e.g. `隧道未连接（SSH）`). '' when unknown, so the wording stays
// neutral rather than guessing. Wrapped in a computed so the locale is tracked
// reactively — the composable's function reads the global translator and would
// not re-run on a language switch.
const transportSuffix = computed(() => transportAnnotation())

/**
 * Whether any enabled mapping exists — the same predicate `syncToNative` uses
 * to decide whether the native service should run at all. With none, the
 * service is stopped deliberately and a "disconnected" verdict is an idle
 * state, not a failure, so the problem banners stay hidden.
 */
const hasEnabledPorts = computed(() => ports.value.some(p => p.enabled))

// Scan drawer is bound to the proxy tab: it auto-hides when switching tabs.
const scanDrawer = useTabDrawer('proxy')

// 扫描抽屉的两个分段：'server'（服务端本机）/ 'lan'（局域网设备）。
const scanSegment = ref('server')

// 切到局域网段：第一次进入时读一遍网卡（网段下拉）并自动扫一次。
function switchScanSegment(segment) {
  if (segment === 'lan' && !lanScanSupported.value) return
  scanSegment.value = segment
  if (segment === 'lan') {
    void startLanScan({ first: true })
  }
}

/** 抽屉头部的重扫按钮：按当前分段分派。 */
function rescanActive() {
  if (scanSegment.value === 'lan') {
    void startLanScan({ first: false })
    return
  }
  void rescanPorts()
}

/** 开扫局域网：第一次要先读到网卡（网段下拉的选项）。 */
async function startLanScan({ first }) {
  if (lanScanning.value) return
  if (first || lanInterfaces.value.length === 0) {
    await loadLanInterfaces()
  }
  if (lanInterfaces.value.length === 0) return
  await scanLan()
}

function onLanSubnetChange(event) {
  setLanSubnet(event.target.value)
}

/** 这条「设备 IP + 端口」是不是已经在映射表里了（反向、同 host 同 port）。 */
function isLanPortMapped(ip, port) {
  return ports.value.some(p => (p.direction || 'forward') === 'reverse' && p.port === port && (p.host || '') === ip)
}

/**
 * 点局域网里扫到的一条 → 预填**反向**映射。
 *
 * 只能预填反向：正向映射的 host 是服务端去拨号，客户端内网的设备填进去会
 * 注册成功、永远不通，而界面还会说「添加成功」。
 */
function openLanQuickAdd(ip, port, protocol) {
  editingLocalPort.value = null
  pendingPrefill.value = { direction: 'reverse', host: ip, port, protocol }
  formError.value = ''
  saving.value = false
  showForm.value = true
}

// Open the drawer; auto-run a scan the first time it is opened.
function handleOpenScan() {
  scanDrawer.open()
  if (!hasScanned.value && !scanning.value) {
    detectPorts()
  }
}

/**
 * Jump to the port-mapping settings panel.
 *
 * Dispatches the same `open-port-forward-settings` event the app already
 * understands for cross-surface jumps (App.vue records the proxy panel as the
 * return origin, then switches tabs). Going through the event rather than
 * calling switchTab directly keeps this component from needing to know how App
 * wires navigation — and is what makes Back return here.
 */
function handleOpenSettings() {
  window.dispatchEvent(new CustomEvent('open-port-forward-settings'))
}

// Auto-refresh when the panel becomes the visible one (and on mount if it is
// already active — `immediate` covers the remembered-panel restore, where the
// proxy tab is active before this component is ever mounted). `active` is a
// prop, not a TabPanel-internal `everOpened`: the panel is kept alive by
// v-show, so mounting is not the same as being opened, and a transition-only
// watch would miss the initial active mount.
watch(() => props.active, (isActive) => {
  if (isActive) refreshPortForward()
}, { immediate: true })

// Tunnel guide: per-OS hint for getting a local ssh client when the manual
// tunnel command is meant to run on this machine (web mode only).
const installContext = computed(() => sshInstallHint({
  windows: isWindowsUA,
  macDesktop: isMacDesktopUA,
  linuxDesktop: isLinuxDesktopUA,
}))

// Track which ports are currently reconnecting (for spinning button state)
const reconnectingPorts = ref(new Set())

// Compute contextual error detail based on error type from native bridge
const tunnelErrorDetail = computed(() => {
  if (!tunnelError.value && !tunnelErrorType.value) {
    return t('proxy.tunnelDisconnectedDetail')
  }
  const type = tunnelErrorType.value
  if (type === 'auth') return t('proxy.tunnelErrorAuth')
  if (type === 'network') return t('proxy.tunnelErrorNetwork')
  if (type === 'hostkey') return t('proxy.tunnelErrorHostKey')
  // Fallback: show the raw error message from native layer
  if (tunnelError.value) return tunnelError.value
  return t('proxy.tunnelDisconnectedDetail')
})

const isValidPort = computed(() => {
  const p = parseInt(formPort.value)
  return p > 0 && p <= 65535
})

const detectedPortsNotRegistered = computed(() => {
  // Only forward mappings expose a server-side port, so only they can "already
  // cover" a scanned listening port. Counting reverse entries here would hide
  // scan results whose client-side port happens to collide.
  const registered = new Set(ports.value.filter(p => p.direction !== 'reverse').map(p => p.port))
  return detectedPorts.value
    .filter(p => !registered.has(p.port))
    .sort((a, b) => a.port - b.port)
})

function openAddForm() {
  editingLocalPort.value = null
  showForm.value = true
}

function handleEdit(localPort) {
  const port = ports.value.find(p => p.localPort === localPort)
  if (!port) return
  editingLocalPort.value = localPort
  formPort.value = String(port.port)
  formName.value = port.name || ''
  formHost.value = port.host || ''
  formProtocol.value = port.protocol || 'http'
  formDirection.value = port.direction || 'forward'
  formError.value = ''
  saving.value = false
  showForm.value = true
}

async function handleSave() {
  if (!isValidPort.value) return
  saving.value = true
  formError.value = ''
  try {
    if (isEditMode.value) {
      await updatePort(editingLocalPort.value, parseInt(formPort.value), formHost.value || '', formName.value || '', formProtocol.value, formDirection.value)
    } else {
      await registerPort(parseInt(formPort.value), formName.value || undefined, formProtocol.value, formHost.value || undefined, formDirection.value)
    }
    showForm.value = false
    editingLocalPort.value = null
  } catch (e) {
    formError.value = e?.message || t('proxy.addPort') + ' failed'
  } finally {
    saving.value = false
  }
}

/** Copy a reverse mapping's server-side address (there is no browser to open). */
async function handleQuickAdd(port, protocol, processName) {
  try {
    await registerPort(port, processName || t('proxy.autoDetect'), protocol || 'http')
  } catch (e) {
    toast.show(e?.message || t('proxy.addPort') + ' failed', { type: 'error', icon: 'error' })
  }
}

async function handleRemove(localPort) {
  await unregisterPort(localPort)
}

// Bulk delete. Destructive and irreversible (the mappings carry the user's
// names/hosts/directions), so it asks first, the same way every other delete
// in the app does.
const clearingAll = ref(false)
const dialog = useDialog()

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

async function handleToggleEnabled(localPort, enabled) {
  if (togglingPorts.value.has(localPort)) return
  togglingPorts.value.add(localPort)
  togglingPorts.value = new Set(togglingPorts.value)
  try {
    await setPortEnabled(localPort, enabled)
  } catch (e) {
    toast.show(e?.message || t('proxy.addPort') + ' failed', { type: 'error', icon: 'error' })
  } finally {
    togglingPorts.value.delete(localPort)
    togglingPorts.value = new Set(togglingPorts.value)
  }
}

async function handleReconnect(localPort) {
  if (reconnectingPorts.value.has(localPort)) return
  reconnectingPorts.value.add(localPort)
  // Trigger reactivity by replacing the Set
  reconnectingPorts.value = new Set(reconnectingPorts.value)
  try {
    await reconnectPort(localPort)
  } finally {
    reconnectingPorts.value.delete(localPort)
    reconnectingPorts.value = new Set(reconnectingPorts.value)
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
</script>

<style scoped>
.proxy-panel-content {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  /* Shared page surface so the bg-secondary cards stand out, matching the
     scheduled-task list page look. */
  background: var(--panel-page-bg);
}

.proxy-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-3);
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

/* Compact header — flush to panel edges, matches settings/stats header style */
/* The bar itself is an ActionBar (size="header"), which brings the height,
   padding, gap and folding behaviour shared with every other panel header.
   Only the leading title group is this panel's own. */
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
  flex: 1;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}


/* Size, radius, colour and hover come from the shared ActionBar row rules
   (size="header"); only what is genuinely theirs lives here. */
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

/* Current-transport row (app mode) */
.tunnel-transport {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  font-size: var(--font-size-xs);
}

.tunnel-transport-key {
  color: var(--text-muted, #999);
}

.tunnel-transport-value {
  color: var(--text-secondary, #666);
  font-weight: var(--font-weight-semibold);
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

.tunnel-retry-btn:active:not(:disabled) {
  background: rgba(255, 255, 255, 0.25);
}

.tunnel-retry-btn:disabled {
  cursor: not-allowed;
  opacity: var(--opacity-muted);
}

.proxy-skeleton {
  /* 14dp is `.proxy-port-item`'s inset. */
  --panel-skeleton-inset: calc(14 * var(--dp));
  padding: var(--space-2) 0;
}

.proxy-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

/* Two-zone layout: registered ports (top, 50–100%) + detected ports (bottom, 0–50%, pinned to bottom) */
.proxy-zones {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

/* Zone 1: registered ports — takes all space when no detected ports, at least 50% when detected ports exist */
.proxy-zone-registered {
  flex: 1 1 50%;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  /* Column flex so the shared empty state can take the zone height and centre
     itself; the port list does not grow, so it still starts at the top. */
  display: flex;
  flex-direction: column;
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

@media (hover: hover) {
  .tunnel-guide-header:hover {
    background: var(--bg-tertiary, #f5f5f5);
  }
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

/* Tunnel guide: per-OS ssh install hint (web mode) */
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

@media (hover: hover) {
  .tunnel-guide-install-link:hover {
    text-decoration: underline;
  }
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

@media (hover: hover) {
  .tunnel-guide-copy:hover {
    border-color: var(--accent-color, #0066cc);
    color: var(--accent-color, #0066cc);
  }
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
</style>

<style>
/* Port scan drawer */
.port-scan-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-5);
  min-height: 0;
}

.port-scan-loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-6);
  padding: calc(40 * var(--dp)) var(--space-6);
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

.port-scan-loading--skeleton {
  align-items: stretch;
  justify-content: flex-start;
  /* The modifier's `padding` replaces the base rule's horizontal 12dp, so the
     inset is restated here: `.port-scan-results` (2dp) + `.port-scan-item`
     (12dp), the two levels the real rows sit behind. */
  --panel-skeleton-inset: calc(14 * var(--dp));
  padding: var(--space-2) 0;
}


/* Rescan icon in drawer header */
.port-scan-header-spacer {
  flex: 1;
}

.port-scan-rescan-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  background: none;
  color: var(--text-muted, #999);
  cursor: pointer;
  border-radius: 0;
  transition: all var(--duration-base);
}

@media (hover: hover) {
  .port-scan-rescan-icon:hover:not(:disabled) {
    color: var(--accent-color, #0066cc);
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.port-scan-rescan-icon:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.port-scan-count {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
  flex-shrink: 0;
}

.port-scan-results {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  padding: var(--space-1);
}

.port-scan-item {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  text-align: left;
  gap: var(--space-4);
  padding: var(--space-5) var(--space-6);
  border: 1px solid var(--border-color, #e5e5e5);
  border-left: 3px solid #3b82f6;
  border-radius: var(--radius-md);
  background: var(--bg-secondary, #f8f9fa);
  color: var(--text-primary, #1a1a1a);
  cursor: pointer;
  transition: all var(--duration-base);
  min-width: 0;
}

@media (hover: hover) {
  .port-scan-item:hover {
    border-color: var(--accent-color, #0066cc);
    box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.04);
    transform: translateY(-1px);
  }
}

.port-scan-item.https {
  border-left-color: #8b5cf6;
}

.port-scan-item-port {
  font-family: var(--font-mono);
  font-weight: var(--font-weight-bold);
  font-size: var(--font-size-xl);
  flex-shrink: 0;
}

.port-scan-item-proto {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
  padding: var(--space-1) var(--space-3);
  border-radius: 0;
  background: rgba(59, 130, 246, 0.12);
  color: #3b82f6;
  flex-shrink: 0;
}

.port-scan-item.https .port-scan-item-proto {
  background: rgba(139, 92, 246, 0.12);
  color: #8b5cf6;
}

.port-scan-item-process {
  font-size: var(--font-size-xs);
  font-family: var(--font-mono);
  color: var(--text-muted, #999);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  flex: 1;
}

.port-scan-item-add {
  color: var(--text-muted, #999);
  flex-shrink: 0;
  margin-left: auto;
}

@media (hover: hover) {
  .port-scan-item:hover .port-scan-item-add {
    color: var(--accent-color, #0066cc);
  }
}

.port-scan-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  padding: calc(40 * var(--dp)) var(--space-6);
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
  opacity: var(--opacity-hover);
}

/* Scan failed — distinct from the "nothing found" state so a request error is
   never mistaken for an empty port table. Full opacity: this is an error, not
   a subdued empty placeholder. */
.port-scan-error {
  color: var(--color-red);
  opacity: 1;
}

/* Both branches of this box draw an `.empty-state__icon`, so they share one
   size (the token is the app-wide empty-glyph size). That shared rule also
   paints the glyph `--text-muted` at `--opacity-muted`, which is exactly the
   "subdued placeholder" look the error state must not have — restore the error
   semantics here, at higher specificity, instead of shrinking one branch back
   to a local size (two sizes in one box is what looked broken). */
.port-scan-error .empty-state__icon {
  color: var(--color-red);
  opacity: 1;
}

.port-scan-retry {
  padding: var(--space-1) var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.port-scan-retry:hover:not(:disabled) {
  background: var(--bg-hover);
}

.port-scan-retry:disabled {
  cursor: default;
  opacity: var(--opacity-hover);
}

/* 扫描抽屉的两个分段（服务器本机 / 局域网设备） */
.port-scan-segments {
  display: flex;
  gap: var(--space-2);
  flex-shrink: 0;
}

.port-scan-segment {
  flex: 1;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary, #f8f9fa);
  color: var(--text-secondary, #666);
  font-size: var(--font-size-sm);
  font-family: inherit;
  cursor: pointer;
  transition: all var(--duration-base);
}

.port-scan-segment.active {
  border-color: var(--accent-color, #0066cc);
  color: var(--accent-color, #0066cc);
  font-weight: var(--font-weight-semibold);
}

.port-scan-segment:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* 局域网段：网段下拉 */
.lan-scan-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-shrink: 0;
}

.lan-scan-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
  flex-shrink: 0;
}

.lan-scan-select {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
}

/* 局域网段：按设备分组的端口 */
.lan-device {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.lan-device-ip {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
}

.lan-mapped-tag {
  font-size: var(--font-size-2xs);
  padding: var(--space-1) var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(34, 197, 94, 0.14);
  color: #15803d;
  flex-shrink: 0;
}

.lan-scan-truncated {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  line-height: 1.4;
}

/* 说明性的空态（不是错误，也不是「没找到」） */
.port-scan-hint {
  opacity: 1;
  text-align: center;
}

.port-add-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-5);
}

.port-add-row {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.port-add-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
}

/* Direction hint sits under the selector, explaining which end owns the port. */
.port-add-hint {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  line-height: 1.4;
  margin-top: calc(-1 * var(--space-2));
}

.port-add-input {
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-lg);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  font-family: inherit;
  box-sizing: border-box;
}

.port-add-input:focus {
  outline: none;
  border-color: var(--accent-color, #0066cc);
}

.port-add-input[readonly] {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
  background: var(--bg-tertiary, #f5f5f5);
}

.port-add-select {
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-lg);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  font-family: inherit;
  cursor: pointer;
  box-sizing: border-box;
}

.port-add-select:focus {
  outline: none;
  border-color: var(--accent-color, #0066cc);
}

.port-add-error {
  font-size: var(--font-size-sm);
  color: #dc2626;
  background: rgba(239, 68, 68, 0.08);
  padding: var(--space-3) var(--space-5);
  border-radius: var(--radius-xs);
}
</style>
