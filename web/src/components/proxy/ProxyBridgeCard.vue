<template>
  <div class="bridge-card" :class="{ offline: !bridge.online }" :data-bridge-id="bridge.id">
    <div class="bridge-head">
      <span class="bridge-icon" :data-kind="kindClass" aria-hidden="true">
        <component :is="kindIcon" :size="20" />
      </span>
      <span
        class="bridge-state-dot"
        :class="{ on: bridge.online }"
        :title="bridge.online ? t('proxy.bridgeOnline') : t('proxy.bridgeOffline')"
        :aria-label="bridge.online ? t('proxy.bridgeOnline') : t('proxy.bridgeOffline')"
      ></span>
      <span class="bridge-name">{{ bridge.name }}</span>
      <button
        type="button"
        class="bridge-rename"
        data-action="bridge-rename"
        :title="t('proxy.bridgeRenameHint')"
        :aria-label="t('proxy.bridgeRename')"
        @click.stop="$emit('rename', bridge)"
      >
        <Pencil :size="12" />
      </button>
      <span class="bridge-id" :title="bridge.id">{{ bridge.id }}</span>
    </div>

    <div class="bridge-body">
      <!-- 1. Capabilities -->
      <div class="bridge-row">
        <span class="bridge-label">{{ t('proxy.bridgeCapabilities') }}</span>
        <span v-for="c in bridge.capabilities || []" :key="c" class="bridge-pill mono" :title="c">{{ capabilityLabel(c) }}</span>
        <span v-if="!(bridge.capabilities || []).length" class="bridge-hint">{{ t('proxy.bridgeNoCapabilities') }}</span>
      </div>

      <!-- 2. Scan results (the two scan buttons sit in the card's bottom row) -->
      <!-- 2a. Own listening-port scan summary -->
      <div v-if="portsScan && portsScan.status === 'error'" class="bridge-error">
        {{ t('proxy.bridgeScanFailed') }}{{ portsScan.error ? ' — ' + portsScan.error : '' }}
      </div>
      <template v-else-if="portsResult">
        <div v-if="portsResult.length > 0" class="bridge-summary">
          <span>{{ portsSummaryText }}</span>
          <button type="button" class="fbtn" data-action="bridge-view-ports" @click="$emit('viewPortsResult', bridge.id)">
            {{ t('proxy.viewResult') }}
          </button>
        </div>
        <div v-else class="bridge-hint">{{ t('proxy.bridgePortsScanNoPorts') }}</div>
      </template>

      <!-- 2b. Scan summary (the port list lives in the drawer, never inline) -->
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

      <!-- 3. Mappings already pointing at this bridge: the whole row hides when
           there are none (an empty "已有映射：还没有" is just noise). -->
      <div v-if="usedMappings.length" class="bridge-row bridge-used">
        <span class="bridge-label">{{ t('proxy.bridgeUsedMappings') }}</span>
        <span v-for="m in usedMappings.slice(0, 3)" :key="m.localPort" class="bridge-used-item">
          <span class="bridge-pill mono">{{ m.localPort }}</span>
          <span class="bridge-hint">{{ m.name || t('proxy.unnamedMapping') }}</span>
        </span>
        <span v-if="usedMappings.length > 3" class="bridge-hint">{{ t('proxy.bridgeMoreMappings', { count: usedMappings.length - 3 }) }}</span>
      </div>

      <!-- 4. Bottom action row, all right-aligned: the two scan buttons, plus
           reconnect (online bridges only — an offline one has no channel to
           drop) and delete. -->
      <div class="bridge-actions">
        <span class="tip-anchor" v-tip="portScanTip">
          <button
            type="button"
            class="card-icon-btn"
            data-action="bridge-scan-ports"
            :disabled="!canPortScan || portsScanning || scanning"
            :aria-label="t('proxy.bridgePortsScanButton')"
            @click="$emit('scanPorts', bridge.id)"
          >
            <span v-if="portsScanning" class="bridge-spin" aria-hidden="true" />
            <ScanSearch v-else :size="14" />
          </button>
        </span>
        <span class="tip-anchor" v-tip="scanTip">
          <button
            type="button"
            class="card-icon-btn"
            data-action="bridge-scan"
            :disabled="!canScan || scanning || portsScanning"
            :aria-label="t('proxy.bridgeScanButton')"
            @click="$emit('scan', bridge.id)"
          >
            <span v-if="scanning" class="bridge-spin" aria-hidden="true" />
            <Radar v-else :size="14" />
          </button>
        </span>
        <button
          v-if="bridge.online"
          type="button"
          class="card-icon-btn"
          data-action="bridge-reconnect"
          :title="t('proxy.bridgeReconnectHint')"
          :aria-label="t('proxy.bridgeReconnectHint')"
          @click="$emit('reconnect', bridge)"
        >
          <RefreshCw :size="14" />
        </button>
        <button
          type="button"
          class="card-icon-btn danger"
          data-action="bridge-revoke"
          :title="t('proxy.bridgeRevoke')"
          :aria-label="t('proxy.bridgeRevoke')"
          @click="$emit('revoke', bridge)"
        >
          <Trash2 :size="14" />
        </button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Router, Monitor, Smartphone, Pencil, ScanSearch, Radar, RefreshCw, Trash2 } from 'lucide-vue-next'

const { t } = useI18n()

const props = defineProps({
  bridge: { type: Object, required: true },
  /** { status: 'busy' | 'done' | 'error', error?, result?: { devices: [{ip, ports:[{port,protocol}]}] } } */
  scan: { type: Object, default: null },
  /** Own-listening-port scan of this bridge: { status, error?, ports?: [{port, protocol, processName}] } */
  portsScan: { type: Object, default: null },
  /** Every mapping, used to filter the ones that point at this bridge. */
  mappings: { type: Array, default: () => [] },
})

defineEmits(['scan', 'scanPorts', 'viewResult', 'viewPortsResult', 'reconnect', 'revoke', 'rename'])

/** Capability bits shown to the user in their own language; unknown bits pass through. */
function capabilityLabel(c) {
  switch (c) {
    case 'tcp_probe': return t('proxy.bridgeCapTcpProbe')
    case 'lan_scan': return t('proxy.bridgeCapLanScan')
    case 'port_scan': return t('proxy.bridgeCapPortScan')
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

const hasPortScanCap = computed(() => (props.bridge.capabilities || []).includes('port_scan'))
const portsScanning = computed(() => props.portsScan?.status === 'busy')
const portsResult = computed(() => (props.portsScan?.status === 'done' ? (props.portsScan.ports || []) : null))
const canPortScan = computed(() => !!props.bridge.online && hasPortScanCap.value)

/** Tooltip when the own-ports button is disabled; empty when it is usable. */
const portScanHint = computed(() => {
  if (!hasPortScanCap.value) return t('proxy.bridgePortsScanNoCap')
  if (!props.bridge.online) return t('proxy.bridgeScanOffline')
  return ''
})

/** v-tip text: the reason while disabled, the button name while usable. */
const portScanTip = computed(() => portScanHint.value || t('proxy.bridgePortsScanButton'))

const canScan = computed(() => !!props.bridge.online && (props.bridge.capabilities || []).includes('lan_scan'))

/** Tooltip when the LAN-scan button is disabled; empty when it is usable. */
const scanHint = computed(() => {
  if (!(props.bridge.capabilities || []).includes('lan_scan')) return t('proxy.bridgeScanNoCap')
  if (!props.bridge.online) return t('proxy.bridgeScanOffline')
  return ''
})

/** v-tip text: the reason while disabled, the button name while usable. */
const scanTip = computed(() =>
  scanHint.value || (scanResult.value ? t('proxy.bridgeScanAgain') : t('proxy.bridgeScanButton')))

/** Own ports already covered by a bridge mapping for this bridge (127.0.0.1:port). */
const portsMappedCount = computed(() => {
  const ports = props.portsScan?.ports || []
  return ports.filter(p => props.mappings.some(m => m.targetKind === 'bridge' && m.deviceId === props.bridge.id
    && (m.host || '127.0.0.1') === '127.0.0.1' && m.port === p.port)).length
})

const portsSummaryText = computed(() => t('proxy.serverScanPortsSummary', {
  ports: t('proxy.unitPorts', props.portsScan?.ports?.length || 0, { named: { count: props.portsScan?.ports?.length || 0 } }),
  mapped: portsMappedCount.value,
}))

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
}

.bridge-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  row-gap: var(--space-3);
  width: 100%;
  padding: var(--space-5) var(--space-5);
  color: var(--text-primary, #1a1a1a);
  flex-wrap: wrap;
}

/* Type icon at the far left of the card header: the kind is told by the glyph
   (desktop / mobile / router), not by its colour — every card icon uses the
   same accent colour. */
.bridge-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--accent-color, #0066cc);
}

/* Online / offline is a plain dot (green = online, red = offline); the words
   stay in the title / aria-label instead of a text pill. */
.bridge-state-dot {
  flex-shrink: 0;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--color-red, #ef4444);
}

.bridge-state-dot.on {
  background: var(--color-green, #22c55e);
}

.bridge-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Rename pencil sits right after the name: the name is only a display label,
   so renaming it touches nothing else (ID / mappings / channel stay). */
.bridge-rename {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  padding: var(--space-1);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
}

.bridge-rename:hover {
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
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

.bridge-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: 0 var(--space-5) var(--space-5);
  border-top: 1px solid var(--border-color, #e5e5e5);
  padding-top: var(--space-4);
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

/* Bottom action row, everything right-aligned. Wraps on a narrow card. */
.bridge-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: var(--space-3);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color, #e5e5e5);
}

/* A disabled button swallows pointer events, so the v-tip anchor is a wrapper
   span around it: hovering the (disabled) button still shows the reason. */
.tip-anchor {
  display: inline-flex;
}

.tip-anchor:has(:disabled) {
  cursor: not-allowed;
}

.bridge-spin {
  width: calc(10 * var(--dp));
  height: calc(10 * var(--dp));
  border: calc(1.5 * var(--dp)) solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: bridge-spin 0.8s linear infinite;
}

/* Standalone icon button: the same shape as `.port-action-btn` on a mapping
   card (28dp square, no border / background, icon only). */
.card-icon-btn {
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
  .card-icon-btn:hover:not(:disabled) {
    color: var(--text-secondary, #666);
    background: var(--bg-tertiary, #f0f0f0);
  }
  .card-icon-btn.danger:hover:not(:disabled) { color: var(--color-red, #dc3545); }
}

.card-icon-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
  /* Let the hover reach the v-tip wrapper so the disabled reason can show. */
  pointer-events: none;
}

@keyframes bridge-spin {
  to { transform: rotate(360deg); }
}
</style>
