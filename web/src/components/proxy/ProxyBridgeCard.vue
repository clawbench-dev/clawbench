<template>
  <div class="bridge-card" :class="{ open: expanded, offline: !bridge.online }" :data-bridge-id="bridge.id">
    <button type="button" class="bridge-head" data-action="bridge-toggle" @click="$emit('toggle', bridge.id)">
      <span class="bridge-icon" :class="{ on: bridge.online }" :data-kind="kindClass" aria-hidden="true">
        <component :is="kindIcon" :size="14" />
      </span>
      <span class="bridge-name">{{ bridge.name }}</span>
      <span class="bridge-pill kind">{{ bridge.kind === 'connector' ? t('proxy.bridgeKindConnector') : t('proxy.bridgeKindNative') }}</span>
      <span class="bridge-pill state" :class="{ ok: bridge.online }">{{ bridge.online ? t('proxy.bridgeOnline') : t('proxy.bridgeOffline') }}</span>
      <span class="bridge-id" :title="bridge.id">{{ shortId }}</span>
      <ChevronDown :size="14" class="bridge-chev" :class="{ open: expanded }" />
    </button>

    <div v-if="expanded" class="bridge-body">
      <!-- 1. Capabilities -->
      <div class="bridge-row">
        <span class="bridge-label">{{ t('proxy.bridgeCapabilities') }}</span>
        <span v-for="c in bridge.capabilities || []" :key="c" class="bridge-pill mono" :title="c">{{ capabilityLabel(c) }}</span>
        <span v-if="!(bridge.capabilities || []).length" class="bridge-hint">{{ t('proxy.bridgeNoCapabilities') }}</span>
      </div>

      <!-- 2. LAN scan of this bridge's own segment -->
      <div class="bridge-scanbox">
        <div class="bridge-scanbox-text">
          <div class="bridge-scanbox-title">{{ t('proxy.bridgeScanTitle') }}</div>
          <div class="bridge-hint">{{ scanHint }}</div>
        </div>
        <button
          type="button"
          class="fbtn"
          data-action="bridge-scan"
          :disabled="!canScan || scanning"
          @click="$emit('scan', bridge.id)"
        >
          <span v-if="scanning" class="bridge-spin" aria-hidden="true" />
          <span>{{ scanning ? t('proxy.bridgeScanBusy') : (scanResult ? t('proxy.bridgeScanAgain') : t('proxy.bridgeScanButton')) }}</span>
        </button>
      </div>

      <!-- 3. Scan summary (the port list lives in the drawer, never inline) -->
      <div v-if="scan && scan.status === 'error'" class="bridge-error">
        {{ t('proxy.bridgeScanFailed') }}{{ scan.error ? ' — ' + scan.error : '' }}
      </div>
      <template v-else-if="scanResult">
        <div v-if="(scanResult.devices || []).length > 0" class="bridge-summary">
          <span>{{ scanSummaryText }}</span>
          <button type="button" class="fbtn" data-action="bridge-view-result" @click="$emit('viewResult', bridge.id)">
            {{ t('proxy.viewResult') }}
          </button>
        </div>
        <div v-else class="bridge-hint">{{ t('proxy.bridgeScanNoDevices') }}</div>
      </template>

      <!-- 4. Mappings already pointing at this bridge: the whole row hides when
           there are none (an empty "已有映射：还没有" is just noise). -->
      <div v-if="usedMappings.length" class="bridge-row bridge-used">
        <span class="bridge-label">{{ t('proxy.bridgeUsedMappings') }}</span>
        <span v-for="m in usedMappings.slice(0, 3)" :key="m.localPort" class="bridge-used-item">
          <span class="bridge-pill mono">{{ m.localPort }}</span>
          <span class="bridge-hint">{{ m.name || t('proxy.unnamedMapping') }}</span>
        </span>
        <span v-if="usedMappings.length > 3" class="bridge-hint">{{ t('proxy.bridgeMoreMappings', { count: usedMappings.length - 3 }) }}</span>
      </div>

      <!-- 5. Actions: reconnect only for an online bridge (an offline one has no
           channel to drop — it dials back on its own); only standalone bridges
           can be revoked (native entries re-register from their login session). -->
      <div v-if="bridge.online || bridge.kind === 'connector'" class="bridge-actions">
        <button
          v-if="bridge.online"
          type="button"
          class="fbtn"
          data-action="bridge-reconnect"
          :title="t('proxy.bridgeReconnectHint')"
          @click="$emit('reconnect', bridge)"
        >{{ t('proxy.bridgeReconnect') }}</button>
        <button
          v-if="bridge.kind === 'connector'"
          type="button"
          class="fbtn fbtn-danger"
          data-action="bridge-revoke"
          @click="$emit('revoke', bridge)"
        >{{ t('proxy.bridgeRevoke') }}</button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, Router, Monitor, Smartphone } from 'lucide-vue-next'

const { t } = useI18n()

const props = defineProps({
  bridge: { type: Object, required: true },
  expanded: { type: Boolean, default: false },
  /** { status: 'busy' | 'done' | 'error', error?, result?: { devices: [{ip, ports:[{port,protocol}]}] } } */
  scan: { type: Object, default: null },
  /** Every mapping, used to filter the ones that point at this bridge. */
  mappings: { type: Array, default: () => [] },
})

defineEmits(['toggle', 'scan', 'viewResult', 'reconnect', 'revoke'])

/** Short device id for the card header — the full hash lives in the title. */
const shortId = computed(() => {
  const id = String(props.bridge?.id || '')
  return id.length > 12 ? id.slice(0, 8) + '…' : id
})

/** Capability bits shown to the user in their own language; unknown bits pass through. */
function capabilityLabel(c) {
  switch (c) {
    case 'tcp_probe': return t('proxy.bridgeCapTcpProbe')
    case 'lan_scan': return t('proxy.bridgeCapLanScan')
    case 'tcp_stream': return t('proxy.bridgeCapTcpStream')
    case 'serial': return t('proxy.bridgeCapSerial')
    default: return String(c)
  }
}

/**
 * The card's type icon, sitting at the far left of the header in place of the
 * old dot + "Desktop/Mobile" text pills. A standalone connector is a bridge
 * (router); an auto-registered client has no connector platform, so its
 * reported platform decides desktop vs mobile.
 */
const kindIcon = computed(() => {
  if (props.bridge?.kind === 'connector') return Router
  const p = String(props.bridge?.platform || '').toLowerCase()
  if (p.startsWith('android') || p.startsWith('harmonyos') || p.startsWith('ios')) return Smartphone
  return Monitor
})

/** Icon flavour name for the `data-kind` attribute (tests / styling hooks). */
const kindClass = computed(() => {
  if (props.bridge?.kind === 'connector') return 'router'
  const p = String(props.bridge?.platform || '').toLowerCase()
  if (p.startsWith('android') || p.startsWith('harmonyos') || p.startsWith('ios')) return 'mobile'
  return 'desktop'
})

const scanning = computed(() => props.scan?.status === 'busy')
const scanResult = computed(() => (props.scan?.status === 'done' ? props.scan.result : null))

const canScan = computed(() => !!props.bridge.online && (props.bridge.capabilities || []).includes('lan_scan'))

const scanHint = computed(() => {
  if (!(props.bridge.capabilities || []).includes('lan_scan')) return t('proxy.bridgeScanNoCap')
  if (!props.bridge.online) return t('proxy.bridgeScanOffline')
  return t('proxy.bridgeScanDesc')
})

/** Mappings whose peer is this exact bridge. */
const usedMappings = computed(() =>
  props.mappings.filter(m => m.targetKind === 'bridge' && m.deviceId === props.bridge.id))

const totalPorts = computed(() =>
  (scanResult.value?.devices || []).reduce((n, d) => n + (d.ports?.length || 0), 0))

/** A scanned port is "already mapped" when a bridge mapping for this bridge targets it. */
const mappedCount = computed(() => {
  const devices = scanResult.value?.devices || []
  let n = 0
  for (const d of devices) {
    for (const p of d.ports || []) {
      if (props.mappings.some(m => m.targetKind === 'bridge' && m.deviceId === props.bridge.id
        && (m.host || '') === d.ip && m.port === p.port)) n++
    }
  }
  return n
})

const scanSummaryText = computed(() => t('proxy.bridgeScanSummary', {
  devices: t('proxy.unitDevices', scanResult.value?.devices?.length || 0, { named: { count: scanResult.value?.devices?.length || 0 } }),
  ports: t('proxy.unitPorts', totalPorts.value, { named: { count: totalPorts.value } }),
  mapped: mappedCount.value,
}))
</script>

<style scoped>
.bridge-card {
  border-radius: var(--radius-md);
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  overflow: hidden;
  transition: border-color var(--duration-base) ease;
}

.bridge-card.offline {
  border-color: color-mix(in srgb, var(--color-red, #ef4444) 30%, var(--border-color, #e5e5e5));
}

.bridge-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: none;
  background: transparent;
  color: var(--text-primary, #1a1a1a);
  text-align: left;
  cursor: pointer;
  flex-wrap: wrap;
  font-family: inherit;
}

/* Type icon at the far left of the card header: colored while online, muted
   while offline (the offline border already carries the warning). */
.bridge-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--text-muted, #999);
  transition: color var(--duration-base) ease;
}

.bridge-icon.on {
  color: var(--color-blue, #2563eb);
}

.bridge-icon[data-kind="router"].on {
  color: var(--color-purple, #7c3aed);
}

.bridge-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.bridge-pill {
  font-size: var(--font-size-2xs);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-secondary, #666) 10%, transparent);
  color: var(--text-secondary, #666);
  line-height: 1.3;
  flex-shrink: 0;
}

.bridge-pill.kind {
  background: color-mix(in srgb, var(--color-purple, #7c3aed) 12%, transparent);
  color: var(--color-purple, #7c3aed);
}

.bridge-pill.state.ok {
  background: color-mix(in srgb, var(--color-green, #16a34a) 12%, transparent);
  color: var(--color-green, #16a34a);
}

.bridge-pill.mono {
  font-family: var(--font-mono);
}

.bridge-id {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  flex: 1;
}

.bridge-chev {
  flex-shrink: 0;
  color: var(--text-muted, #999);
  transition: transform var(--duration-base) ease;
}

.bridge-chev.open {
  transform: rotate(180deg);
}

.bridge-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: 0 var(--space-5) var(--space-5);
  border-top: 1px solid var(--border-color, #e5e5e5);
  padding-top: var(--space-3);
}

.bridge-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.bridge-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
}

.bridge-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.45;
}

.bridge-used-item {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

/* One mapping reads as a unit: the list gap between items must be wider than
   the pill→name gap or "1024 foo 1025 bar" runs together. */
.bridge-used {
  gap: var(--space-4);
}

.bridge-used-item .bridge-hint {
  max-width: calc(160 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.bridge-scanbox {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  border: 1px solid var(--border-color, #e5e5e5);
}

.bridge-scanbox-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}

.bridge-scanbox-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
}

.bridge-summary {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  flex-wrap: wrap;
}

.bridge-error {
  font-size: var(--font-size-xs);
  color: var(--color-red, #dc2626);
  background: color-mix(in srgb, var(--color-red, #ef4444) 8%, transparent);
  padding: var(--space-2) var(--space-4);
  border-radius: var(--radius-xs);
}

.bridge-actions {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.bridge-spin {
  width: calc(10 * var(--dp));
  height: calc(10 * var(--dp));
  border: calc(1.5 * var(--dp)) solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: bridge-spin 0.8s linear infinite;
}

@keyframes bridge-spin {
  to { transform: rotate(360deg); }
}
</style>
