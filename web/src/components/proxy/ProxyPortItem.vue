<template>
  <div class="proxy-port-item" :class="[{ disabled: !enabled }, { offline: peerOffline }]">
    <!-- Header row: identity + toggle -->
    <div class="port-row-top">
      <div class="port-badges">
        <span class="port-number">{{ localPort }}</span>
        <span class="port-protocol" :class="protocol">{{ protocolLabel }}</span>
        <span
          class="port-direction"
          :class="direction === 'reverse' ? 'reverse' : 'forward'"
          :title="direction === 'reverse' ? t('proxy.directionReverseHint') : t('proxy.directionForwardHint')"
        >{{ direction === 'reverse' ? '↓' : '↑' }}</span>
        <span class="port-status" :class="statusClass" :title="statusText"></span>
        <span class="port-state-text" :class="statusClass">{{ statusText }}</span>
      </div>
      <div class="port-toggle">
        <button
          class="toggle-switch"
          :class="{ on: enabled }"
          :disabled="toggling"
          :title="enabled ? t('proxy.disable') : t('proxy.enable')"
          @click.stop="$emit('toggleEnabled', localPort, !enabled)"
        >
          <span class="toggle-thumb" />
        </button>
      </div>
    </div>

    <!-- Info row: name + direction/peer/target -->
    <div class="port-info">
      <span v-if="name" class="port-name">{{ name }}</span>
      <div class="port-target-line">
        <span class="port-dir-text">{{ direction === 'forward' ? t('proxy.directionForwardText') : t('proxy.directionReverseText') }}</span>
        <span v-if="peerText" class="port-peer-text">· {{ peerText }}</span>
        <span v-if="peerOffline" class="port-offline-text">· {{ t('proxy.bridgeOffline') }}</span>
        <span class="port-target-text">· {{ targetText }}</span>
      </div>
    </div>

    <!-- Only the serial keep-open note lives here: the bridge and the state are
         already on the target line / next to the status dot. -->
    <div v-if="isSerial && enabled" class="port-tags">
      <span class="port-tag mono">{{ t('proxy.serialExclusive', { secs: serialKeepSecs }) }}</span>
    </div>

    <!-- Actions row -->
    <div class="port-actions">
      <!-- Reverse mappings bind the SERVER's loopback: there is nothing to open
           on this device (the browser runs where the user is), so the useful
           action is copying the server-side address. Serial mappings have no
           URL either — they open a terminal tab instead. -->
      <button
        v-if="enabled && (!isReverse || isSerial)"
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
        class="port-action-text"
        data-action="proxy-item-test"
        :disabled="testing"
        @click.stop="$emit('test', localPort)"
      >{{ testing ? '…' : t('proxy.testMapping') }}</button>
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
import { Pencil, Trash2 } from 'lucide-vue-next'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import CopyButton from '@/components/common/CopyButton.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { buildServerAddress } from '@/utils/portForwardUtils.ts'

const { t } = useI18n()

const props = defineProps({
  port: { type: Number, required: true },
  localPort: { type: Number, required: true },
  host: { type: String, default: '' },
  name: { type: String, default: '' },
  protocol: { type: String, default: 'http' },
  /** 'forward' (ssh -L) or 'reverse' (server listens, dials the peer). */
  direction: { type: String, default: 'forward' },
  /** 'local' (this client / server loopback) or 'bridge' (a registered bridge). */
  targetKind: { type: String, default: 'local' },
  deviceId: { type: String, default: '' },
  bridgeName: { type: String, default: '' },
  bridgeOnline: { type: Boolean, default: true },
  serial: { type: Object, default: null },
  active: { type: Boolean, default: false },
  enabled: { type: Boolean, default: true },
  tunnelDisconnected: { type: Boolean, default: false },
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
/** Whether /api/connections/test can probe this mapping's target at all. */
const canTest = computed(() => {
  if (!props.enabled) return false
  if (props.targetKind === 'bridge') return !isSerial.value
  return props.direction === 'forward'
})
const protocolLabel = computed(() => {
  switch (props.protocol) {
    case 'https': return 'HTTPS'
    case 'ssh': return 'SSH'
    case 'serial': return t('proxy.protocolSerial')
    default: return 'HTTP'
  }
})

const serverAddress = computed(() => buildServerAddress(props.localPort, props.protocol))

/** The bridge maps to bridge: offline bridge means every connection gets an error line. */
const peerOffline = computed(() => props.targetKind === 'bridge' && !props.bridgeOnline)

const bridgeLabel = computed(() => props.bridgeName || props.deviceId || t('proxy.bridgeKindConnector'))

const serialKeepSecs = computed(() => {
  const keep = Number(props.serial?.keepSecs)
  return Number.isFinite(keep) && keep > 0 ? keep : 60
})

/** Target description: `host:port`, or the serial line spec. */
const targetText = computed(() => {
  if (isSerial.value) {
    const s = props.serial || {}
    const path = s.port || (s.usb ? `usb:${s.usb.vid ?? '?'}:${s.usb.pid ?? '?'}` : '?')
    const parity = String(s.parity || 'none')[0].toUpperCase()
    const spec = `${s.baud ?? 115200} ${s.dataBits ?? 8}${parity}${s.stopBits ?? 1}`
    return `${path} · ${spec}`
  }
  const host = props.host || '127.0.0.1'
  return `${host}:${props.port}`
})

const peerText = computed(() => {
  if (props.targetKind === 'bridge') {
    return t('proxy.peerBridge', { name: bridgeLabel.value })
  }
  if (props.direction === 'reverse') return t('proxy.peerLocalClient')
  return ''
})

const statusClass = computed(() => {
  if (!props.enabled) return 'disabled'
  if (peerOffline.value) return 'offline'
  if (props.tunnelReady === false) return 'tunnel-down'
  if (props.active) return 'active'
  if (props.tunnelDisconnected && props.targetKind !== 'bridge') return 'tunnel-down'
  return 'inactive'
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
  gap: var(--space-3);
  padding: var(--space-5) calc(14 * var(--dp));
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

.proxy-port-item.offline {
  border-color: color-mix(in srgb, var(--color-red, #ef4444) 40%, var(--border-color, #e5e5e5));
}

/* Header row: badges left, toggle right */
.port-row-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
}

.port-badges {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  flex-wrap: wrap;
}

.port-number {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-bold);
  font-family: var(--font-mono);
  color: var(--text-primary, #1a1a1a);
  line-height: 1;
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

/* Direction badge: ↑ = server → this machine, ↓ = reverse (server listens). */
.port-direction {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-bold);
  line-height: 1;
  padding: var(--space-1) var(--space-2);
  border-radius: var(--radius-xs);
}

.port-direction.forward {
  background: color-mix(in srgb, var(--text-secondary, #666) 12%, transparent);
  color: var(--text-secondary, #666);
}

.port-direction.reverse {
  background: color-mix(in srgb, var(--color-purple, #8b5cf6) 14%, transparent);
  color: var(--color-purple, #8b5cf6);
}

.port-status {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  flex-shrink: 0;
}

.port-status.active {
  background: var(--color-green, #22c55e);
  box-shadow: 0 0 calc(4 * var(--dp)) color-mix(in srgb, var(--color-green, #22c55e) 40%, transparent);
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
  box-shadow: 0 0 calc(4 * var(--dp)) color-mix(in srgb, var(--color-red, #ef4444) 40%, transparent);
}

.port-state-text {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
}

.port-state-text.active { color: var(--color-green, #16a34a); }
.port-state-text.offline,
.port-state-text.tunnel-down { color: var(--color-red, #dc2626); }

/* Toggle switch */
.port-toggle {
  display: flex;
  align-items: center;
  flex-shrink: 0;
}

.toggle-switch {
  width: calc(38 * var(--dp));
  height: calc(20 * var(--dp));
  border-radius: var(--radius-md);
  border: none;
  background: var(--bg-tertiary, #e9ecef);
  position: relative;
  cursor: pointer;
  transition: background var(--duration-slow) ease;
  padding: 0;
  flex-shrink: 0;
}

.toggle-switch.on {
  background: var(--accent-color, #0066cc);
}

.toggle-switch:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.toggle-thumb {
  position: absolute;
  top: calc(2 * var(--dp));
  left: calc(2 * var(--dp));
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  border-radius: 50%;
  background: #fff;
  box-shadow: 0 1px calc(2 * var(--dp)) rgba(0, 0, 0, 0.25);
  transition: transform var(--duration-slow) ease;
}

.toggle-switch.on .toggle-thumb {
  transform: translateX(calc(18 * var(--dp)));
}

/* Info row */
.port-info {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  padding-left: var(--space-1);
}

.port-name {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.port-target-line {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
}

.port-target-text,
.port-peer-text {
  font-family: var(--font-mono);
  word-break: break-all;
}

.port-peer-text {
  color: var(--color-purple, #8b5cf6);
}

.port-offline-text {
  color: var(--color-red, #dc2626);
  font-weight: var(--font-weight-semibold);
}

/* Tags */
.port-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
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

/* Actions row */
.port-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  align-items: center;
  border-top: 1px solid var(--border-color, #e5e5e5);
  padding-top: var(--space-3);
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
  .port-action-btn.copy-address:hover:not(:disabled) { color: var(--color-purple, #8b5cf6); }
}
</style>
