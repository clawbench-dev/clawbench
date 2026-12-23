<template>
  <div class="srv-card" data-server-card>
    <div class="srv-head">
      <span class="srv-icon" aria-hidden="true"><Server :size="20" /></span>
      <span
        class="srv-state-dot"
        :title="t('proxy.bridgeOnline')"
        :aria-label="t('proxy.bridgeOnline')"
      ></span>
      <span class="srv-name">{{ t('proxy.serverCardTitle') }}</span>
      <span class="srv-pill kind">{{ t('proxy.serverCardKind') }}</span>
    </div>

    <div class="srv-body">
      <!-- 1. Fixed capabilities of the server host -->
      <div class="srv-row">
        <span class="srv-label">{{ t('proxy.bridgeCapabilities') }}</span>
        <span class="srv-pill">{{ t('proxy.serverCapPortScan') }}</span>
        <span class="srv-pill">{{ t('proxy.serverCapLanScan') }}</span>
      </div>

      <!-- 2. Two scans: ports listening on this host, and the host's own subnet -->
      <div class="srv-scanbox">
        <div class="srv-scanbox-text">
          <div class="srv-scanbox-title">{{ t('proxy.serverScanTitle') }}</div>
          <div class="srv-hint">{{ t('proxy.serverScanDesc') }}</div>
        </div>
        <div class="srv-scan-actions">
          <button
            type="button"
            class="fbtn"
            data-action="server-scan-ports"
            :disabled="portsBusy"
            @click="$emit('scanPorts')"
          >
            <span v-if="portsBusy" class="srv-spin" aria-hidden="true" />
            <span>{{ portsBusy ? t('proxy.bridgeScanBusy') : t('proxy.serverScanPortsButton') }}</span>
          </button>
          <button
            type="button"
            class="fbtn"
            data-action="server-scan-lan"
            :disabled="lanBusy"
            @click="$emit('scanLan')"
          >
            <span v-if="lanBusy" class="srv-spin" aria-hidden="true" />
            <span>{{ lanBusy ? t('proxy.bridgeScanBusy') : t('proxy.serverScanLanButton') }}</span>
          </button>
        </div>
      </div>

      <!-- 3a. Server port scan summary -->
      <div v-if="portsScan && portsScan.status === 'error'" class="srv-error">
        {{ t('proxy.bridgeScanFailed') }}{{ portsScan.error ? ' — ' + portsScan.error : '' }}
      </div>
      <template v-else-if="portsResult">
        <div v-if="portsResult.length > 0" class="srv-summary">
          <span>{{ portsSummaryText }}</span>
          <button type="button" class="fbtn" data-action="server-view-ports" @click="$emit('viewPorts')">
            {{ t('proxy.viewResult') }}
          </button>
        </div>
        <div v-else class="srv-hint">{{ t('proxy.serverScanNoPorts') }}</div>
      </template>

      <!-- 3b. Server subnet scan summary (the port list lives in the drawer) -->
      <div v-if="lanScan && lanScan.status === 'error'" class="srv-error">
        {{ t('proxy.bridgeScanFailed') }}{{ lanScan.error ? ' — ' + lanScan.error : '' }}
      </div>
      <template v-else-if="lanResult">
        <div v-if="(lanResult.devices || []).length > 0" class="srv-summary">
          <span>{{ lanSummaryText }}</span>
          <button type="button" class="fbtn" data-action="server-view-lan" @click="$emit('viewLan')">
            {{ t('proxy.viewResult') }}
          </button>
        </div>
        <div v-else class="srv-hint">{{ t('proxy.bridgeScanNoDevices') }}</div>
      </template>

      <!-- 4. Forward mappings: their target is on the server host -->
      <div v-if="forwardMappings.length" class="srv-row srv-used">
        <span class="srv-label">{{ t('proxy.bridgeUsedMappings') }}</span>
        <span v-for="m in forwardMappings.slice(0, 3)" :key="m.localPort" class="srv-used-item">
          <span class="srv-pill mono">{{ m.port }}</span>
          <span class="srv-hint">{{ m.name || t('proxy.unnamedMapping') }}</span>
        </span>
        <span v-if="forwardMappings.length > 3" class="srv-hint">
          {{ t('proxy.bridgeMoreMappings', { count: forwardMappings.length - 3 }) }}
        </span>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Server } from 'lucide-vue-next'

const { t } = useI18n()

const props = defineProps({
  /** { status: 'idle'|'busy'|'done'|'error', error?, ports?: [{port, protocol, processName}] } */
  portsScan: { type: Object, default: () => ({ status: 'idle' }) },
  /** { status: 'idle'|'busy'|'done'|'error', error?, result?: { devices: [{ip, ports:[{port,protocol}]}], truncated } } */
  lanScan: { type: Object, default: () => ({ status: 'idle' }) },
  /** Every mapping; forward ones target the server host. */
  mappings: { type: Array, default: () => [] },
})

defineEmits(['scanPorts', 'scanLan', 'viewPorts', 'viewLan'])

const portsBusy = computed(() => props.portsScan?.status === 'busy')
const lanBusy = computed(() => props.lanScan?.status === 'busy')
const portsResult = computed(() =>
  props.portsScan?.status === 'done' ? (props.portsScan.ports || []) : null)
const lanResult = computed(() =>
  props.lanScan?.status === 'done' ? props.lanScan.result : null)

const forwardMappings = computed(() =>
  props.mappings.filter(m => (m.direction || 'forward') !== 'reverse'))

const mappedPorts = computed(() => {
  const ports = props.portsScan?.ports || []
  return ports.filter(p => forwardMappings.value.some(m => m.port === p.port)).length
})

const portsSummaryText = computed(() => t('proxy.serverScanPortsSummary', {
  ports: t('proxy.unitPorts', props.portsScan?.ports?.length || 0, { named: { count: props.portsScan?.ports?.length || 0 } }),
  mapped: mappedPorts.value,
}))

const totalLanPorts = computed(() =>
  (lanResult.value?.devices || []).reduce((n, d) => n + (d.ports?.length || 0), 0))

/** A subnet device's port counts as mapped when a reverse mapping on this client targets it. */
const mappedLanPorts = computed(() => {
  let n = 0
  for (const d of lanResult.value?.devices || []) {
    for (const p of d.ports || []) {
      if (props.mappings.some(m => (m.direction || 'forward') === 'reverse'
        && m.targetKind !== 'bridge' && (m.host || '') === d.ip && m.port === p.port)) n++
    }
  }
  return n
})

const lanSummaryText = computed(() => t('proxy.bridgeScanSummary', {
  devices: t('proxy.unitDevices', lanResult.value?.devices?.length || 0, { named: { count: lanResult.value?.devices?.length || 0 } }),
  ports: t('proxy.unitPorts', totalLanPorts.value, { named: { count: totalLanPorts.value } }),
  mapped: mappedLanPorts.value,
}))
</script>

<style scoped>
.srv-card {
  border-radius: var(--radius-md);
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  overflow: hidden;
  transition: border-color var(--duration-base) ease;
}

.srv-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  row-gap: var(--space-3);
  width: 100%;
  padding: var(--space-5);
  color: var(--text-primary, #1a1a1a);
  text-align: left;
  flex-wrap: wrap;
}

/* Server icon at the far left of the header, colored like an online bridge. */
.srv-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--accent-color, #0066cc);
}

/* The server host is always reachable from this panel; the green dot mirrors
   the online dot on a bridge card (no text label). */
.srv-state-dot {
  flex-shrink: 0;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--color-green, #22c55e);
}

.srv-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.srv-pill {
  font-size: var(--font-size-2xs);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-secondary, #666) 10%, transparent);
  color: var(--text-secondary, #666);
  line-height: 1.3;
  flex-shrink: 0;
}

.srv-pill.kind {
  background: color-mix(in srgb, var(--color-info, #2563eb) 12%, transparent);
  color: var(--color-info, #2563eb);
}

.srv-pill.mono {
  font-family: var(--font-mono);
}

.srv-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: 0 var(--space-5) var(--space-5);
  border-top: 1px solid var(--border-color, #e5e5e5);
  padding-top: var(--space-4);
}

.srv-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.srv-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary, #666);
}

.srv-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.45;
}

.srv-used-item {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

/* One mapping reads as a unit: the list gap between items must be wider than
   the pill→name gap or "1024 foo 1025 bar" runs together. */
.srv-used {
  gap: var(--space-4);
}

.srv-used-item .srv-hint {
  max-width: calc(160 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.srv-scanbox {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  border: 1px solid var(--border-color, #e5e5e5);
  flex-wrap: wrap;
}

.srv-scanbox-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}

.srv-scanbox-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
}

.srv-scan-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  flex-wrap: wrap;
}

.srv-summary {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  flex-wrap: wrap;
}

.srv-error {
  font-size: var(--font-size-xs);
  color: var(--color-red, #dc2626);
  background: color-mix(in srgb, var(--color-red, #ef4444) 8%, transparent);
  padding: var(--space-2) var(--space-4);
  border-radius: var(--radius-xs);
}

.srv-spin {
  width: calc(10 * var(--dp));
  height: calc(10 * var(--dp));
  border: calc(1.5 * var(--dp)) solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: srv-spin 0.8s linear infinite;
}

@keyframes srv-spin {
  to { transform: rotate(360deg); }
}
</style>
