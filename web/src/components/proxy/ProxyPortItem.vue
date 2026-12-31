<template>
  <div class="proxy-port-item" :class="[{ disabled: !enabled }, { offline: peerOffline }]">
    <!-- Header: icon + state dot + name + toggle. Same order as the server /
         bridge cards; the state is a dot only, its words live in the title. -->
    <div class="port-head">
      <span class="port-icon" aria-hidden="true"><Cable :size="20" /></span>
      <span
        class="port-status"
        :class="statusClass"
        role="img"
        :title="statusText"
        :aria-label="statusText"
      ></span>
      <span class="port-name" :class="{ 'is-placeholder': !name }">{{ name || t('proxy.unnamedMapping') }}</span>
      <span
        v-if="isAuto"
        class="port-source"
        :title="t('proxy.autoCreatedHint')"
      >{{ t('proxy.autoCreated') }}</span>
      <SwitchControl
        class="toggle-switch"
        :model-value="enabled"
        :disabled="toggling"
        :title="enabled ? t('proxy.disable') : t('proxy.enable')"
        @update:model-value="(v) => $emit('toggleEnabled', localPort, v)"
      />
    </div>

    <!-- Who listens → where it leads -->
    <div class="port-flow">
      <div class="port-endpoint port-entry">
        <span class="port-ep-cap">{{ entryCap }}</span>
        <div class="port-ep-body">
          <span class="port-ep-icon" aria-hidden="true">
            <component :is="entryIcon" :size="17" />
          </span>
          <div class="port-ep-text">
            <span class="port-ep-device">{{ entryDevice }}</span>
            <span class="port-ep-addr">{{ entryHost }}<b class="port-number">:{{ localPort }}</b></span>
          </div>
        </div>
      </div>

      <div class="port-link" :class="{ 'is-reverse': isReverse }">
        <span class="port-link-arrow" aria-hidden="true"><ArrowRight :size="18" /></span>
        <span class="port-protocol" :class="protocolClass">{{ protocolLabel }}</span>
      </div>

      <div class="port-endpoint port-target">
        <span class="port-ep-cap">{{ t('proxy.endpointTarget') }}</span>
        <div class="port-ep-body port-target-line">
          <span class="port-ep-icon" aria-hidden="true">
            <component :is="targetIcon" :size="17" />
          </span>
          <div class="port-ep-text">
            <span class="port-ep-device" :class="{ 'is-offline': peerOffline }">
              <i v-if="targetIsBridge" class="peer-dot" :title="bridgeStateText" :aria-label="bridgeStateText"></i>
              <span class="port-peer-text">{{ targetDevice }}</span>
            </span>
            <span v-if="isSerial" class="port-ep-addr port-target-text">{{ serialPath }}</span>
            <span v-else class="port-ep-addr port-target-text">{{ targetHost }}<b>:{{ port }}</b></span>
          </div>
        </div>
      </div>
    </div>

    <!-- Tunnel failure reason: the page used to show this in a top banner;
         it now rides on each affected mapping so the row explains itself. -->
    <div v-if="showTunnelReason" class="port-alert" role="status">
      <CircleAlert :size="14" />
      <span>{{ tunnelReason }}</span>
    </div>

    <!-- Serial line spec + keep-open note -->
    <div v-if="isSerial" class="port-tags">
      <span class="port-tag mono">{{ serialSpecText }}</span>
      <span v-if="enabled" class="port-tag">{{ t('proxy.serialExclusive', { secs: serialKeepSecs }) }}</span>
    </div>

    <!-- Actions row -->
    <div class="port-actions">
      <!-- Reverse mappings bind the SERVER's loopback: there is nothing to open
           on this device (the browser runs where the user is), so the useful
           action is copying the server-side address. Serial mappings have no
           URL either — they open a terminal tab instead. -->
      <button
        v-if="enabled && (isSerial || (!isReverse && !isSshTarget))"
        class="port-action-text primary"
        data-action="proxy-item-open"
        @click.stop="$emit('open', localPort)"
      >{{ isSerial ? t('proxy.openTerminal') : t('proxy.openMapping') }}</button>
      <CopyButton
        v-if="isReverse && !isSerial"
        :text="serverAddress"
        title-key="proxy.copyServerAddress"
        class="port-action-btn copy-address"
        @click.stop
      />
      <RefreshButton
        v-if="enabled"
        icon="RotateCcw"
        class="port-action-btn reconnect"
        data-action="proxy-item-reconnect"
        :loading="reconnecting"
        :disabled="reconnecting"
        :title="t('proxy.reconnectPort')"
        @click.stop="$emit('reconnect', localPort)"
      />
      <span class="port-actions-spacer" />
      <!-- Only mappings the server can probe have a Test action: a bridge TCP
           target (probed by that bridge) or a local forward target (dialed from
           the server). Serial targets and local reverse targets would always 400. -->
      <button
        v-if="canTest"
        class="port-action-btn test"
        data-action="proxy-item-test"
        :disabled="testing"
        :title="t('proxy.testMapping')"
        :aria-label="t('proxy.testMapping')"
        @click.stop="$emit('test', localPort)"
      >
        <span v-if="testing" class="port-test-spin" aria-hidden="true" />
        <PlugZap v-else :size="14" />
      </button>
      <button class="port-action-btn edit" data-action="proxy-item-edit" @click.stop="$emit('edit', localPort)" :title="t('common.edit')">
        <Pencil :size="14" />
      </button>
      <button class="port-action-btn delete" data-action="proxy-item-delete" @click.stop="$emit('remove', localPort)" :title="t('common.delete')">
        <Trash2 :size="14" />
      </button>
    </div>
  </div>
</template>

<script setup>
import { ArrowRight, Cable, CircleAlert, Monitor, Pencil, PlugZap, Router, Server, Trash2 } from 'lucide-vue-next'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import CopyButton from '@/components/common/CopyButton.vue'
import SwitchControl from '@/components/common/SwitchControl.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { buildServerAddress, isAutoPort } from '@/utils/portForwardUtils.ts'

const { t } = useI18n()

const props = defineProps({
  port: { type: Number, required: true },
  localPort: { type: Number, required: true },
  host: { type: String, default: '' },
  name: { type: String, default: '' },
  /** 'tcp' or 'serial' — what kind of target this mapping points at. */
  protocol: { type: String, default: 'tcp' },
  /** Probed service of the target: 'http' / 'https' / 'ssh' / '' (unknown). */
  detectedProtocol: { type: String, default: '' },
  /** 'forward' (ssh -L) or 'reverse' (server listens, dials the peer). */
  direction: { type: String, default: 'forward' },
  /** 'manual' (stays until deleted) or 'auto' (reclaimed after 30 min idle). */
  source: { type: String, default: 'manual' },
  /** 'local' (this client / server loopback) or 'bridge' (a registered bridge). */
  targetKind: { type: String, default: 'local' },
  deviceId: { type: String, default: '' },
  bridgeName: { type: String, default: '' },
  bridgeOnline: { type: Boolean, default: true },
  serial: { type: Object, default: null },
  active: { type: Boolean, default: false },
  enabled: { type: Boolean, default: true },
  tunnelDisconnected: { type: Boolean, default: false },
  /** Why the tunnel is unhealthy (auth failure, unreachable, no response…). */
  tunnelReason: { type: String, default: '' },
  testing: { type: Boolean, default: false },
  reconnecting: { type: Boolean, default: false },
  toggling: { type: Boolean, default: false },
  /**
   * Whether THIS device's local listener for the port is accepting connections.
   * null = not probed (or web mode) → fall back to `active`/`tunnelDisconnected`.
   */
  tunnelReady: { type: null, default: null },
})

defineEmits(['open', 'reconnect', 'edit', 'remove', 'toggleEnabled', 'test'])

const isSerial = computed(() => props.protocol === 'serial')
const isReverse = computed(() => props.direction === 'reverse')
// Shared predicate so the badge and any future consumer agree on what "auto"
// means (an absent source is manual — the side that is never reclaimed).
const isAuto = computed(() => isAutoPort({ source: props.source }))
/**
 * What the target speaks: 'http' / 'https' / 'ssh', or empty when never probed
 * / unrecognized — then it is shown as a plain TCP port. `detectedProtocol`
 * (the server's probe result) wins; mappings stored before probing existed
 * still carry the service in `protocol`.
 */
const service = computed(() => {
  if (isSerial.value) return ''
  if (props.detectedProtocol) return props.detectedProtocol
  return ['http', 'https', 'ssh'].includes(props.protocol) ? props.protocol : ''
})
const isSshTarget = computed(() => service.value === 'ssh')
/** Whether /api/connections/test can probe this mapping's target at all. */
const canTest = computed(() => {
  if (!props.enabled) return false
  if (props.targetKind === 'bridge') return !isSerial.value
  return props.direction === 'forward'
})
/**
 * The badge reads the detected service, not a value picked when the mapping was
 * created: only serial is a stored protocol kind, everything else is a TCP
 * target whose service is probed.
 */
const protocolLabel = computed(() => {
  if (isSerial.value) return t('proxy.protocolSerial')
  switch (service.value) {
    case 'http': return t('proxy.protocolHttp')
    case 'https': return t('proxy.protocolHttps')
    case 'ssh': return t('proxy.protocolSsh')
    default: return t('proxy.protocolTcp')
  }
})

const protocolClass = computed(() => {
  if (isSerial.value) return 'serial'
  return service.value || 'tcp'
})

const serverAddress = computed(() => buildServerAddress(props.localPort, service.value))

/** The bridge maps to bridge: offline bridge means every connection gets an error line. */
const peerOffline = computed(() => props.targetKind === 'bridge' && !props.bridgeOnline)
const targetIsBridge = computed(() => props.targetKind === 'bridge')
const bridgeLabel = computed(() => props.bridgeName || props.deviceId || t('proxy.bridgeKindConnector'))
const bridgeStateText = computed(() => (props.bridgeOnline ? t('proxy.bridgeOnline') : t('proxy.bridgeOffline')))

const serialKeepSecs = computed(() => {
  const keep = Number(props.serial?.keepSecs)
  return Number.isFinite(keep) && keep > 0 ? keep : 60
})

/** Serial device path: a real path or the Android `usb:vid:pid` triple. */
const serialPath = computed(() => {
  const s = props.serial || {}
  return s.port || (s.usb ? `usb:${s.usb.vid ?? '?'}:${s.usb.pid ?? '?'}` : '?')
})

/** Serial line spec, e.g. `115200 8N1`. */
const serialSpecText = computed(() => {
  const s = props.serial || {}
  const parity = String(s.parity || 'none')[0].toUpperCase()
  return `${s.baud ?? 115200} ${s.dataBits ?? 8}${parity}${s.stopBits ?? 1}`
})

/** Target TCP host; an empty host means loopback. */
const targetHost = computed(() => props.host || '127.0.0.1')

// ── The two endpoints of the flow ─────────────────────────────────────────
// Forward: this device's local listener → a target on the server.
// Reverse: the server's listener → a target on this device or on a bridge.
const entryCap = computed(() => (isReverse.value ? t('proxy.endpointOnServer') : t('proxy.endpointFromThisDevice')))
const entryDevice = computed(() => (isReverse.value ? t('proxy.endpointServer') : t('proxy.endpointThisDevice')))
const entryHost = computed(() => '127.0.0.1')
const entryIcon = computed(() => (isReverse.value ? Server : Monitor))

const targetDevice = computed(() => {
  if (isSerial.value || targetIsBridge.value) {
    const state = props.bridgeOnline ? t('proxy.bridgeOnline') : t('proxy.bridgeOffline')
    return t('proxy.peerBridgeState', { name: bridgeLabel.value, state })
  }
  if (isReverse.value) return t('proxy.endpointThisDevice')
  return t('proxy.endpointServer')
})
const targetIcon = computed(() => {
  if (isSerial.value) return Cable
  if (targetIsBridge.value) return Router
  return isReverse.value ? Monitor : Server
})

const statusClass = computed(() => {
  if (!props.enabled) return 'disabled'
  if (peerOffline.value) return 'offline'
  if (props.tunnelReady === false) return 'tunnel-down'
  if (props.active) return 'active'
  if (props.tunnelDisconnected && props.targetKind !== 'bridge') return 'tunnel-down'
  return 'inactive'
})

/**
 * Whether to show the tunnel failure reason on this row. Only rows the tunnel
 * actually affects: disabled ones are not expected to work, bridge rows are
 * bound by the server, and a row that is up (active) has nothing to explain.
 */
const showTunnelReason = computed(() => {
  if (!props.tunnelReason) return false
  if (!props.enabled) return false
  if (peerOffline.value) return false
  if (props.targetKind === 'bridge') return false
  if (statusClass.value === 'active') return false
  return true
})

const statusText = computed(() => {
  if (!props.enabled) return t('proxy.stateDisabled')
  if (peerOffline.value) return t('proxy.statePeerOffline')
  if (props.tunnelReady === false) return t('proxy.stateNotConnected')
  if (props.active) return t('proxy.stateAvailable')
  if (props.tunnelDisconnected && props.targetKind !== 'bridge') return t('proxy.stateNotConnected')
  if (props.direction === 'reverse') return t('proxy.reverseInactiveHint')
  return t('proxy.stateNotConnected')
})
</script>

<style scoped>
.proxy-port-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-6) calc(16 * var(--dp));
  border-radius: var(--radius-md);
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  transition: border-color var(--duration-slow) ease, box-shadow var(--duration-slow) ease;
  position: relative;
  overflow: hidden;
}

@media (hover: hover) {
  .proxy-port-item:hover {
    border-color: var(--accent-color, #0066cc);
    box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.04);
  }
}

/* Header: icon + name + state + toggle */
.port-head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}

/* Port-mapping icon at the far left, the same slot / size / accent colour as
   the server and bridge card headers. */
.port-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--accent-color, #0066cc);
}

.port-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.port-name.is-placeholder {
  color: var(--text-muted, #999);
  font-weight: 400;
}

/* Auto-created mappings are reclaimed after 30 minutes idle — the badge says so
   so a row disappearing later is not a mystery. */
.port-source {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) var(--space-3);
  border-radius: 0;
  background: rgba(245, 158, 11, 0.14);
  color: #b45309;
  line-height: 1;
}

.port-status {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  flex-shrink: 0;
  display: inline-block;
}

.port-status.active {
  background: var(--color-green, #22c55e);
}

.port-status.inactive,
.port-status.disabled {
  background: #9ca3af;
}

.port-status.disabled {
  opacity: var(--opacity-muted);
}

.port-status.offline,
.port-status.tunnel-down {
  background: var(--color-red, #ef4444);
}

/* Core: listener → target */
.port-flow {
  display: flex;
  align-items: stretch;
  gap: var(--space-5);
}

.port-endpoint {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5) var(--space-6);
  border-radius: var(--radius-sm, 8px);
  background: var(--bg-primary, #ffffff);
  border: 1px solid var(--border-color, #e5e5e5);
}

.port-ep-cap {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  line-height: 1;
}

.port-ep-body {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}

.port-ep-icon {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  flex-shrink: 0;
  border-radius: var(--radius-sm, 7px);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  color: var(--accent-color, #0066cc);
}

.port-ep-text {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}

.port-ep-device {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.port-ep-device .port-peer-text {
  overflow: hidden;
  text-overflow: ellipsis;
}

.peer-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--color-green, #22c55e);
  flex-shrink: 0;
}

.port-ep-device.is-offline {
  color: var(--color-red, #dc2626);
}

.port-ep-device.is-offline .peer-dot {
  background: var(--color-red, #dc2626);
}

.port-ep-addr {
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  line-height: 1.3;
  word-break: break-all;
}

.port-ep-addr b,
.port-number {
  font-weight: var(--font-weight-bold);
  font-size: var(--font-size-lg, 15px);
}

/* Arrow + protocol badge: the data flow between the two endpoints */
.port-link {
  display: inline-flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  flex-shrink: 0;
  width: calc(48 * var(--dp));
  color: var(--text-muted, #999);
}

.port-link-arrow {
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.port-link.is-reverse {
  color: var(--color-purple, #8b5cf6);
}

/* Tunnel failure reason line: the row-level replacement for the old page-top
   banner. Same orange as WarningBanner so "something is off" reads the same. */
.port-alert {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--color-orange, #d18616) 10%, transparent);
  color: var(--color-orange, #b45309);
  font-size: var(--font-size-xs);
  line-height: 1.45;
}

.port-alert svg {
  flex-shrink: 0;
  margin-top: 1px;
}

/* Serial spec tags (the protocol badge lives under the arrow) */
.port-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.port-protocol {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  text-transform: uppercase;
  line-height: 1;
}

.port-protocol.http {
  background: color-mix(in srgb, var(--color-green, #16a34a) 12%, transparent);
  color: var(--color-green, #16a34a);
}

.port-protocol.https {
  background: color-mix(in srgb, var(--color-info, #2563eb) 12%, transparent);
  color: var(--color-info, #2563eb);
}

.port-protocol.ssh {
  background: color-mix(in srgb, var(--color-purple, #8b5cf6) 12%, transparent);
  color: var(--color-purple, #8b5cf6);
}

.port-protocol.serial {
  background: color-mix(in srgb, var(--color-orange, #b45309) 14%, transparent);
  color: var(--color-orange, #b45309);
}

.port-protocol.tcp {
  background: color-mix(in srgb, var(--text-secondary, #666) 10%, transparent);
  color: var(--text-secondary, #666);
}

.port-tag {
  font-size: var(--font-size-2xs);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-secondary, #666) 10%, transparent);
  color: var(--text-secondary, #666);
  line-height: 1.3;
}

.port-tag.mono {
  font-family: var(--font-mono);
}

/* Disabled: dim the flow, keep the header readable */
.proxy-port-item.disabled .port-flow {
  opacity: 0.55;
}

/* Actions row */
.port-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  align-items: center;
  border-top: 1px solid var(--border-color, #e5e5e5);
  padding-top: var(--space-4);
}

.port-actions-spacer {
  flex: 1;
}

.port-action-text {
  border: none;
  background: none;
  color: var(--text-secondary, #666);
  font-size: var(--font-size-xs);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  cursor: pointer;
  transition: all var(--duration-base);
}

.port-action-text.primary {
  color: var(--accent-color, #0066cc);
  font-weight: var(--font-weight-semibold);
}

@media (hover: hover) {
  .port-action-text:hover:not(:disabled) {
    background: var(--bg-tertiary, #f0f0f0);
    color: var(--text-primary, #1a1a1a);
  }
  .port-action-text.primary:hover:not(:disabled) {
    color: var(--accent-color, #0066cc);
  }
}

.port-action-text:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.port-action-btn {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  background: none;
  color: var(--text-muted, #999);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-xs);
  transition: all var(--duration-base);
}

@media (hover: hover) {
  .port-action-btn:hover:not(:disabled) {
    color: var(--text-secondary, #666);
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.edit:hover:not(:disabled) { color: var(--color-orange, #f59e0b); }
  .port-action-btn.delete:hover:not(:disabled) { color: var(--color-red, #dc3545); }
  .port-action-btn.test:hover:not(:disabled) { color: var(--color-green, #16a34a); }
  .port-action-btn.copy-address:hover:not(:disabled) { color: var(--color-purple, #8b5cf6); }
}

.port-test-spin {
  width: calc(10 * var(--dp));
  height: calc(10 * var(--dp));
  border: calc(1.5 * var(--dp)) solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: port-test-spin 0.8s linear infinite;
}

@keyframes port-test-spin {
  to { transform: rotate(360deg); }
}

/* Narrow: stack the endpoints, turn the arrow downward */
@media (max-width: 560px) {
  .port-flow {
    flex-direction: column;
    gap: var(--space-3);
  }
  .port-link {
    flex-direction: row;
    width: auto;
    height: calc(20 * var(--dp));
  }
  .port-link :deep(svg) {
    transform: rotate(90deg);
  }
}
</style>
