<template>
  <BottomSheet :open="open" auto @close="$emit('close')">
    <template #header>
      <Search :size="16" class="bs-header-icon" />
      <span class="bs-header-title" data-role="scan-title">{{ drawerTitle }}</span>
      <span class="port-scan-header-spacer"></span>
      <RefreshButton
        :size="16"
        class="port-scan-rescan-icon"
        :loading="rescanning"
        :disabled="rescanning"
        :title="rescanTitleKey ? t(rescanTitleKey) : t('proxy.rescan')"
        @click.stop="$emit('rescan')"
      />
    </template>

    <div class="port-scan-content">
      <!-- Mode 1/2: server host / this host's subnet -->
      <div v-if="mode !== 'bridge'" class="port-scan-segments">
        <button
          type="button"
          class="port-scan-segment"
          :class="{ active: mode === 'server' }"
          data-action="scan-segment-server"
          @click="$emit('switch-mode', 'server')"
        >{{ t('proxy.scanTabServer') }}</button>
        <button
          type="button"
          class="port-scan-segment"
          :class="{ active: mode === 'lan' }"
          :disabled="!lanSupported"
          :title="lanSupported ? '' : t('proxy.lanScanUnsupported')"
          data-action="scan-segment-lan"
          @click="$emit('switch-mode', 'lan')"
        >{{ t('proxy.scanTabLan') }}</button>
      </div>

      <div class="scan-hint" data-role="scan-hint">{{ modeHint }}</div>

      <!-- LAN network selector (LAN mode only) -->
      <div v-if="mode === 'lan' && lanSupported" class="lan-scan-bar">
        <label class="lan-scan-label">{{ t('proxy.lanInterfaceLabel') }}</label>
        <select class="port-add-select lan-scan-select" :value="lanSubnet" @change="onSubnetChange">
          <option v-for="i in lanInterfaces" :key="i.cidr" :value="i.cidr">
            {{ i.name }} — {{ i.ip }} ({{ i.cidr }})
          </option>
        </select>
      </div>

      <!-- Scanning skeleton -->
      <div v-if="busy" class="port-scan-loading port-scan-loading--skeleton">
        <PanelSkeleton variant="list" :rows="6" :meta="true" :label="busyLabel" />
      </div>

      <!-- LAN unsupported / no interfaces -->
      <div v-else-if="mode === 'lan' && !lanSupported" class="port-scan-empty port-scan-hint">
        <Info class="empty-state__icon" />
        <span>{{ t('proxy.lanScanUnsupported') }}</span>
      </div>
      <div v-else-if="mode === 'lan' && lanInterfaces.length === 0" class="port-scan-empty port-scan-hint">
        <Info class="empty-state__icon" />
        <span>{{ t('proxy.lanScanNoInterfaces') }}</span>
      </div>

      <!-- Error -->
      <div v-else-if="scanFailed" class="port-scan-empty port-scan-error">
        <CircleAlert class="empty-state__icon" />
        <span>{{ errorText }}</span>
        <button type="button" class="port-scan-retry" :disabled="rescanning" @click="$emit('rescan')">
          {{ t('proxy.rescan') }}
        </button>
      </div>

      <!-- Bridge mode with a scan result -->
      <template v-else-if="groups.length > 0">
        <div class="scan-tools">
          <input
            v-model="query"
            type="text"
            class="scan-search"
            data-role="scan-search"
            :placeholder="t('proxy.scanSearchPlaceholder')"
          />
          <label class="scan-unmapped">
            <input v-model="onlyUnmapped" type="checkbox" class="settings-item__choice" data-role="only-unmapped" />
            <span>{{ t('proxy.scanOnlyUnmapped') }}</span>
          </label>
        </div>

        <div v-if="filtered.length > 0" class="scan-list" data-role="scan-list">
          <div class="scan-count" data-role="scan-count">{{ statsText }}</div>
          <div v-if="truncated" class="lan-scan-truncated">{{ t('proxy.lanScanTruncated') }}</div>

          <div v-for="g in visibleGroups" :key="g.key" class="scan-group" :class="{ open: openGroups.has(g.key) }">
            <button type="button" class="scan-group-head" data-action="scan-group-toggle" @click="toggleGroup(g.key)">
              <span class="scan-group-ip">{{ g.label }}</span>
              <span class="scan-pill">{{ groupCountText(g.ports.length) }}</span>
              <span v-if="g.mappedCount > 0" class="scan-pill ok">{{ t('proxy.scanGroupMappedCount', { count: g.mappedCount }) }}</span>
              <ChevronDown :size="14" class="scan-group-chev" :class="{ open: openGroups.has(g.key) }" />
            </button>
            <div v-if="openGroups.has(g.key)" class="scan-group-body">
              <div class="scan-chips">
                <button
                  v-for="p in shownPorts(g)"
                  :key="p.port + ':' + p.protocol"
                  type="button"
                  class="scan-chip"
                  :class="{ mapped: isMapped(g, p.port) }"
                  :disabled="isMapped(g, p.port)"
                  :title="chipTitle(g, p)"
                  data-action="scan-chip"
                  @click="pick(g, p)"
                >
                  <b>{{ p.port }}</b>
                  <span class="scan-chip-proto">{{ p.protocol }}</span>
                  <span v-if="isMapped(g, p.port)" class="scan-chip-tag">{{ t('proxy.scanMappedTag') }}</span>
                </button>
              </div>
              <button
                v-if="g.ports.length > PORT_CHUNK"
                type="button"
                class="scan-more"
                data-action="scan-more-ports"
                @click="toggleShowAllPorts(g.key)"
              >{{ showAllPorts.has(g.key)
                ? t('proxy.scanCollapsePorts')
                : morePortsText(g.ports.length - PORT_CHUNK) }}</button>
            </div>
          </div>

          <div v-if="filtered.length > visibleGroups.length" class="scan-more-devs">
            <button type="button" class="port-scan-retry" data-action="scan-more-devices" @click="devShown += DEV_CHUNK">
              {{ t('proxy.scanMoreDevices', { count: filtered.length - visibleGroups.length }) }}
            </button>
            <button type="button" class="port-scan-retry" data-action="scan-all-devices" @click="devShown = filtered.length">
              {{ t('proxy.scanAllDevices', { count: filtered.length }) }}
            </button>
          </div>
        </div>

        <div v-else class="port-scan-empty">
          <Search class="empty-state__icon" />
          <span>{{ noMatchText }}</span>
        </div>
      </template>

      <!-- Nothing found yet -->
      <div v-else class="port-scan-empty">
        <Search class="empty-state__icon" />
        <span>{{ emptyText }}</span>
      </div>
    </div>
  </BottomSheet>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { ChevronDown, CircleAlert, Info, Search } from 'lucide-vue-next'

/** Per-device port chips shown before the "show all" link. */
const PORT_CHUNK = 24
/** Devices shown before the "show the rest" buttons. */
const DEV_CHUNK = 12
/** Synthetic group key for the server-host port list. */
const SERVER_GROUP = '__server__'

const { t } = useI18n()

const props = defineProps({
  open: { type: Boolean, default: false },
  /** 'server' (server host) | 'lan' (this host's subnet) | 'bridge' (a bridge's scan result). */
  mode: { type: String, default: 'server' },
  mappings: { type: Array, default: () => [] },
  bridgeId: { type: String, default: '' },
  bridgeName: { type: String, default: '' },
  /** { status: 'busy'|'done'|'error', error?, result?: { devices, truncated } } */
  bridgeScan: { type: Object, default: null },
  detectedPorts: { type: Array, default: () => [] },
  scanning: { type: Boolean, default: false },
  scanError: { type: String, default: '' },
  lanSupported: { type: Boolean, default: false },
  lanScanning: { type: Boolean, default: false },
  lanScanError: { type: String, default: '' },
  lanInterfaces: { type: Array, default: () => [] },
  lanSubnet: { type: String, default: '' },
  lanDevices: { type: Array, default: () => [] },
  lanScanTruncated: { type: Boolean, default: false },
})
const emit = defineEmits(['close', 'rescan', 'switch-mode', 'pick', 'subnet-change'])

const query = ref('')
const onlyUnmapped = ref(false)
const openGroups = ref(new Set())
const showAllPorts = ref(new Set())
const devShown = ref(DEV_CHUNK)

const isBridgeMode = computed(() => props.mode === 'bridge')

const busy = computed(() => {
  if (isBridgeMode.value) return props.bridgeScan?.status === 'busy'
  return props.mode === 'lan' ? props.lanScanning : props.scanning
})

const rescanning = computed(() => busy.value)

const busyLabel = computed(() => {
  if (isBridgeMode.value) return t('proxy.bridgeScanBusy')
  return props.mode === 'lan' ? t('proxy.lanScanScanning') : t('proxy.scanInProgress')
})

const drawerTitle = computed(() => {
  if (isBridgeMode.value) return t('proxy.scanBridgeResultTitle', { name: props.bridgeName || props.bridgeId })
  return t('proxy.scanTitle')
})

const rescanTitleKey = computed(() => {
  if (props.mode === 'lan') return 'proxy.lanScanRescan'
  if (isBridgeMode.value) return 'proxy.bridgeScanAgain'
  return 'proxy.rescan'
})

const modeHint = computed(() => {
  if (props.mode === 'bridge') return t('proxy.scanHintBridge')
  if (props.mode === 'lan') return t('proxy.scanHintLan')
  return t('proxy.scanHintServer')
})

const errorText = computed(() => {
  if (isBridgeMode.value) {
    const err = props.bridgeScan?.error
    return err ? `${t('proxy.bridgeScanFailed')} — ${err}` : t('proxy.bridgeScanFailed')
  }
  if (props.mode === 'lan') return props.lanScanError || t('proxy.lanScanFailed')
  return t('proxy.scanFailed')
})

/** Error state: a failed scan with nothing to show. */
const scanFailed = computed(() => {
  if (isBridgeMode.value) return props.bridgeScan?.status === 'error'
  if (props.mode === 'lan') return !!props.lanScanError && props.lanDevices.length === 0
  return !!props.scanError && props.detectedPorts.length === 0
})

const truncated = computed(() => {
  if (isBridgeMode.value) return props.bridgeScan?.result?.truncated === true
  if (props.mode === 'lan') return props.lanScanTruncated
  return false
})

/** The uniform device-group shape for all three modes. */
const groups = computed(() => {
  if (props.mode === 'server') {
    if (props.detectedPorts.length === 0) return []
    return [{
      key: `server::${SERVER_GROUP}`,
      label: t('proxy.scanTabServer'),
      ip: SERVER_GROUP,
      ports: props.detectedPorts.map(p => ({ port: p.port, protocol: p.protocol, proc: p.processName })),
      mappedCount: props.detectedPorts.filter(p => isMappedPort(SERVER_GROUP, p.port)).length,
    }]
  }
  const devices = props.mode === 'lan'
    ? props.lanDevices
    : (props.bridgeScan?.result?.devices || [])
  return devices.map(d => ({
    key: `${props.mode}:${props.bridgeId}:${d.ip}`,
    label: d.ip,
    ip: d.ip,
    ports: (d.ports || []).map(p => ({ port: p.port, protocol: p.protocol })),
    mappedCount: (d.ports || []).filter(p => isMappedPort(d.ip, p.port)).length,
  }))
})

const totalPorts = computed(() => groups.value.reduce((n, g) => n + g.ports.length, 0))

/** Whether a scanned candidate is already covered by a registered mapping. */
function isMappedPort(ip, port) {
  if (props.mode === 'server') {
    return props.mappings.some(m => (m.direction || 'forward') !== 'reverse' && m.port === port)
  }
  if (props.mode === 'lan') {
    return props.mappings.some(m => (m.direction || 'forward') === 'reverse'
      && m.targetKind !== 'bridge' && (m.host || '') === ip && m.port === port)
  }
  return props.mappings.some(m => m.targetKind === 'bridge' && m.deviceId === props.bridgeId
    && (m.host || '') === ip && m.port === port)
}

function isMapped(group, port) {
  return isMappedPort(group.ip, port)
}

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  const out = []
  for (const g of groups.value) {
    const labelMatch = !q || g.label.toLowerCase().includes(q)
    const ports = g.ports.filter((p) => {
      if (!labelMatch && !String(p.port).includes(q) && !String(p.proc || '').toLowerCase().includes(q)) return false
      if (onlyUnmapped.value && isMappedPort(g.ip, p.port)) return false
      return true
    })
    if (!ports.length) continue
    out.push({ ...g, ports })
  }
  return out
})

const matchedPorts = computed(() => filtered.value.reduce((n, g) => n + g.ports.length, 0))
const matchedMapped = computed(() => filtered.value.reduce(
  (n, g) => n + g.ports.filter(p => isMappedPort(g.ip, p.port)).length, 0))

const visibleGroups = computed(() => filtered.value.slice(0, devShown.value))

const devicesLabel = computed(() => t('proxy.unitDevices', groups.value.length, { named: { count: groups.value.length } }))
const portsLabel = computed(() => t('proxy.unitPorts', totalPorts.value, { named: { count: totalPorts.value } }))
const statsText = computed(() => t('proxy.scanStats', {
  devices: devicesLabel.value,
  ports: portsLabel.value,
  matched: matchedPorts.value,
  mapped: matchedMapped.value,
}))
const noMatchText = computed(() => t('proxy.scanNoMatch', { devices: devicesLabel.value, ports: portsLabel.value }))

function groupCountText(count) {
  return t('proxy.scanGroupCount', count, { named: { count } })
}

function morePortsText(count) {
  return t('proxy.scanMorePorts', count, { named: { count } })
}

function shownPorts(group) {
  return showAllPorts.value.has(group.key) ? group.ports : group.ports.slice(0, PORT_CHUNK)
}

function toggleGroup(key) {
  const next = new Set(openGroups.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  openGroups.value = next
}

function toggleShowAllPorts(key) {
  const next = new Set(showAllPorts.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  showAllPorts.value = next
}

function chipTitle(group, p) {
  const base = `${group.ip}:${p.port} (${p.protocol})`
  const proc = p.proc ? ` · ${p.proc}` : ''
  const mapped = isMappedPort(group.ip, p.port) ? ` · ${t('proxy.scanMappedTag')}` : ''
  return `${base}${proc}${mapped}`
}

function pick(group, p) {
  if (isMapped(group, p.port)) return
  emit('pick', {
    kind: props.mode,
    ip: group.ip === SERVER_GROUP ? '' : group.ip,
    port: p.port,
    protocol: p.protocol,
    bridgeId: props.bridgeId,
  })
}

function onSubnetChange(event) {
  emit('subnet-change', event.target.value)
}

function resetView(keepOpenFirst = true) {
  query.value = ''
  onlyUnmapped.value = false
  showAllPorts.value = new Set()
  devShown.value = DEV_CHUNK
  // Only the first device group is expanded by default: a scan can hold
  // hundreds of ports across dozens of hosts.
  const first = groups.value[0]
  openGroups.value = new Set(first && keepOpenFirst ? [first.key] : [])
}

watch(() => props.open, (isOpen) => {
  if (isOpen) resetView()
}, { immediate: true })

// Switching segment or opening another bridge's result starts a fresh view.
watch(() => [props.mode, props.bridgeId], () => {
  if (props.open) resetView()
})

// The drawer opens immediately while a scan is still running (server / LAN
// modes), so the first group does not exist yet when resetView() runs. Expand
// it once results arrive; a rescan that replaces the first group does the same.
watch(() => groups.value[0]?.key || '', (firstKey, oldKey) => {
  if (!props.open || !firstKey || firstKey === oldKey) return
  if (openGroups.value.size === 0) openGroups.value = new Set([firstKey])
})

const emptyText = computed(() => {
  if (isBridgeMode.value) return t('proxy.bridgeScanNoDevices')
  if (props.mode === 'lan') return t('proxy.lanScanNoDevices')
  return t('proxy.scanNoResults')
})
</script>

<style scoped>
.scan-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.45;
}

.scan-tools {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.scan-search {
  flex: 1;
  min-width: calc(120 * var(--dp));
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  font-size: var(--font-size-sm);
  font-family: inherit;
}

.scan-search:focus {
  outline: none;
  border-color: var(--accent-color, #0066cc);
}

.scan-unmapped {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  cursor: pointer;
  white-space: nowrap;
}

.scan-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  overflow-y: auto;
  min-height: 0;
}

.scan-count {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
}

.scan-group {
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary, #f8f9fa);
  overflow: hidden;
}

.scan-group-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: none;
  background: transparent;
  color: var(--text-primary, #1a1a1a);
  cursor: pointer;
  font-family: inherit;
  text-align: left;
}

.scan-group-ip {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}

.scan-pill {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-secondary, #666) 10%, transparent);
  color: var(--text-secondary, #666);
}

.scan-pill.ok {
  background: color-mix(in srgb, var(--color-green, #16a34a) 12%, transparent);
  color: var(--color-green, #16a34a);
}

.scan-group-chev {
  margin-left: auto;
  color: var(--text-muted, #999);
  transition: transform var(--duration-base) ease;
  flex-shrink: 0;
}

.scan-group-chev.open {
  transform: rotate(180deg);
}

.scan-group-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: 0 var(--space-4) var(--space-3);
}

.scan-chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.scan-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  padding: var(--space-1) var(--space-3);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-xs);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  font-size: var(--font-size-xs);
  font-family: var(--font-mono);
  cursor: pointer;
  transition: border-color var(--duration-base) ease, color var(--duration-base) ease;
}

@media (hover: hover) {
  .scan-chip:hover:not(:disabled) {
    border-color: var(--accent-color, #0066cc);
    color: var(--accent-color, #0066cc);
  }
}

.scan-chip.mapped {
  border-style: dashed;
  opacity: 0.45;
  color: var(--text-muted, #999);
  cursor: not-allowed;
}

.scan-chip-proto {
  font-size: var(--font-size-2xs);
  text-transform: uppercase;
  color: var(--text-muted, #999);
}

.scan-chip-tag {
  font-family: inherit;
  font-size: var(--font-size-2xs);
  color: var(--color-green, #16a34a);
}

.scan-more {
  align-self: flex-start;
  border: none;
  background: none;
  padding: 0;
  color: var(--accent-color, #0066cc);
  font-size: var(--font-size-xs);
  cursor: pointer;
  font-family: inherit;
}

.scan-more-devs {
  display: flex;
  gap: var(--space-2);
  flex-wrap: wrap;
}
</style>

<style>
/* The scan drawer renders inside BottomSheet (teleported), so these shared
   drawer classes stay unscoped — same contract the panel used before the
   drawer was split out. */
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
  /* Mirrors the real rows: `.scan-group-head` is inset by `--space-4` (8dp). */
  --panel-skeleton-inset: calc(8 * var(--dp));
  padding: var(--space-2) 0;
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

/* 说明性的空态（不是错误，也不是「没找到」） */
.port-scan-hint {
  opacity: 1;
  text-align: center;
}

/* 扫描抽屉的两个分段（服务器本机 / 本机所在网段） */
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

.lan-scan-truncated {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  line-height: 1.4;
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
</style>
