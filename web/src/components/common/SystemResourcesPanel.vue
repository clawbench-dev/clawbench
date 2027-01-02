<template>
  <div class="system-resources-panel">
    <!-- Server info header -->
    <div class="server-info-header">
      <Server :size="13" class="server-info-icon" />
      <span class="server-info-address">{{ serverAddress }}</span>
    </div>
    <div class="header-divider"></div>
    <!-- Connection error / reconnecting state -->
    <div v-if="wsDisconnected" class="connection-status">
      <LoadingIndicator v-if="wsStatus === 'reconnecting'" size="md" inline class="connection-status-icon status-reconnecting" />
      <WifiOff v-else :size="28" class="connection-status-icon status-disconnected" />
      <span class="connection-status-text">{{ wsStatus === 'reconnecting' ? t('systemResources.reconnecting') : t('systemResources.disconnected') }}</span>
    </div>
    <!-- Resource rows (only when connected) -->
    <template v-else>
      <!-- Load Average -->
      <div class="resource-row">
        <div class="resource-header">
          <Activity :size="13" class="resource-icon" />
          <span class="resource-label">{{ t('systemResources.loadAvg') }}</span>
          <span class="resource-value">{{ resources.load.load1.toFixed(2) }}</span>
        </div>
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: loadBarPercent + '%' }" :class="getBarClass(loadBarPercent)"></div>
        </div>
      </div>
      <!-- CPU -->
      <div class="resource-row">
        <div class="resource-header">
          <Cpu :size="13" class="resource-icon" />
          <span class="resource-label">{{ t('systemResources.cpu') }}</span>
          <span class="resource-value">{{ cpuPercent }}%</span>
        </div>
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: cpuBarWidth + '%' }" :class="getBarClass(resources.cpu.percent)"></div>
        </div>
      </div>
      <!-- Memory -->
      <div class="resource-row">
        <div class="resource-header">
          <MemoryStick :size="13" class="resource-icon" />
          <span class="resource-label">{{ t('systemResources.memory') }}</span>
          <span class="resource-value">{{ formatBytes(resources.memory.used) }} / {{ formatBytes(resources.memory.total) }}</span>
        </div>
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: resources.memory.percent.toFixed(1) + '%' }" :class="getBarClass(resources.memory.percent)"></div>
        </div>
      </div>
      <!-- Disk -->
      <div class="resource-row">
        <div class="resource-header">
          <Database :size="13" class="resource-icon" />
          <span class="resource-label">{{ t('systemResources.disk') }}</span>
          <span class="resource-value">{{ formatBytes(resources.disk.used) }} / {{ formatBytes(resources.disk.total) }}</span>
        </div>
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: resources.disk.percent.toFixed(1) + '%' }" :class="getBarClass(resources.disk.percent)"></div>
        </div>
      </div>
      <!-- Disk Read -->
      <div class="resource-row">
        <div class="resource-header">
          <HardDriveDownload :size="13" class="resource-icon disk-read" />
          <span class="resource-label">{{ t('systemResources.diskRead') }}</span>
          <span class="resource-value">{{ formatRate(resources.disk_io.read_rate) }}</span>
        </div>
      </div>
      <!-- Disk Write -->
      <div class="resource-row">
        <div class="resource-header">
          <HardDriveUpload :size="13" class="resource-icon disk-write" />
          <span class="resource-label">{{ t('systemResources.diskWrite') }}</span>
          <span class="resource-value">{{ formatRate(resources.disk_io.write_rate) }}</span>
        </div>
      </div>
      <!-- Network Up -->
      <div class="resource-row">
        <div class="resource-header">
          <CloudUpload :size="13" class="resource-icon net-up" />
          <span class="resource-label">{{ t('systemResources.upload') }}</span>
          <span class="resource-value">{{ formatRate(resources.network.upload_rate) }}</span>
        </div>
      </div>
      <!-- Network Down -->
      <div class="resource-row">
        <div class="resource-header">
          <CloudDownload :size="13" class="resource-icon net-down" />
          <span class="resource-label">{{ t('systemResources.download') }}</span>
          <span class="resource-value">{{ formatRate(resources.network.download_rate) }}</span>
        </div>
      </div>
      <!-- Usage monitor entry, last. The header capsule is a desktop surface;
           on a phone this panel is the only place the same numbers appear.
           Like the capsule, it rotates through the enabled monitors. -->
      <button
        v-if="showUsageMonitor"
        type="button"
        class="resource-row usage-row"
        :class="{ 'usage-row--placeholder': !shownMonitor }"
        :aria-label="shownMonitor ? t('usageMonitor.manage') : t('usageMonitor.setupHint')"
        :title="shownMonitor ? t('usageMonitor.manage') : t('usageMonitor.setupHint')"
        data-action="usage-settings"
        @click="$emit('open-usage-settings')"
      >
        <span class="resource-header">
          <Gauge :size="13" class="resource-icon usage-icon" :class="`is-${monitorState}`" />
          <Transition name="usage-flip" mode="out-in">
            <span :key="shownMonitor?.id ?? 'none'" class="usage-face">
              <template v-if="shownMonitor">
                <span class="resource-label">{{ shownMonitor.name }}</span>
                <span v-if="shownMonitor.snapshot" class="usage-badge" :class="`is-${monitorState}`">{{ monitorStatusText }}</span>
              </template>
              <span v-else class="resource-label">{{ t('usageMonitor.setupHint') }}</span>
            </span>
          </Transition>
          <ChevronRight :size="12" class="usage-chevron" />
        </span>
        <Transition name="usage-flip" mode="out-in">
          <span v-if="shownMonitor && shownMonitor.snapshot" :key="shownMonitor.id" class="usage-windows">
            <span
              v-for="w in monitorWindows"
              :key="w.kind"
              class="usage-window-row"
            >
              <span class="usage-window-label">{{ w.label }}</span>
              <span class="progress-bar usage-bar">
                <span class="usage-fill" :class="`is-${w.state}`" :style="{ width: w.percent + '%' }"></span>
              </span>
              <span class="usage-window-val" :class="`is-${w.state}`">{{ w.text }}</span>
            </span>
          </span>
        </Transition>
      </button>
    </template>

    <!-- Switch server sits at the tail: it is a session-level action, not a
         machine-health reading, so it should not interrupt the resource list. -->
    <template v-if="showServerSwitch">
      <div class="header-divider"></div>
      <button class="switch-server-btn" @click="$emit('switch-server')">
        <ArrowLeftRight :size="13" />
        <span class="switch-server-label">{{ t('login.switchServer') }}</span>
      </button>
    </template>
  </div>
</template>

<script setup>
import { Cpu, Activity, MemoryStick, Database, HardDriveDownload, HardDriveUpload, CloudDownload, CloudUpload, Server, ArrowLeftRight, WifiOff, Gauge, ChevronRight } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSystemResources } from '@/composables/useSystemResources'
import { useMonitorRotation, useUsageMonitors } from '@/composables/useUsageMonitors'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { formatPercent, presentWindows, windowStatus, worstStatus } from '@/utils/usageMonitor'

const { t } = useI18n()
const { resources, startPolling, stopPolling } = useSystemResources()
const {
    enabledMonitors, selected: monitorSelected, loaded: monitorsLoaded, load: loadMonitors,
} = useUsageMonitors()
const { hasHeaderUsageSpace } = useWideScreenLayout()

// Rotate through every enabled monitor, same 5 s cadence as the header capsule.
// There is no hover to pause on a touch panel; the rotation just runs.
const { current: rotatingMonitor } = useMonitorRotation(enabledMonitors)
const shownMonitor = computed(() => rotatingMonitor.value ?? monitorSelected.value)

onMounted(() => {
    void loadMonitors()
})

const props = defineProps({
    showServerSwitch: { type: Boolean, default: false },
    wsStatus: { type: String, default: 'connected' },
})

// When the header has room for the standalone usage capsule, repeating the
// monitor here would show the same numbers twice. Only the narrow layout (where
// the header cannot fit it) keeps the monitor in this panel.
const showUsageMonitor = computed(
    () => !hasHeaderUsageSpace.value && monitorsLoaded.value,
)

const monitorState = computed(() => {
    const st = worstStatus(shownMonitor.value?.snapshot)
    return st === 'exhausted' ? 'full' : st === 'warning' ? 'over' : st === 'ok' ? 'ok' : 'off'
})
const monitorWindows = computed(() => {
    return presentWindows(shownMonitor.value?.snapshot).map(({ kind, win }) => {
        const st = windowStatus(win)
        const state = st === 'exhausted' ? 'full' : st === 'warning' ? 'over' : (st === 'ok' || st === 'unlimited') ? 'ok' : 'off'
        const label = kind === '5h' ? t('usageMonitor.window5h') : kind === 'week' ? t('usageMonitor.windowWeek') : t('usageMonitor.windowMonth')
        const text = win.status === 'unlimited' ? '∞' : formatPercent(win.usedPercent)
        return {
            kind,
            label,
            percent: Math.min(100, Math.max(0, win.usedPercent ?? 0)),
            state,
            text,
        }
    })
})
const monitorStatusText = computed(() => {
    if (monitorState.value === 'full') return t('usageMonitor.statusExhausted')
    if (monitorState.value === 'over') return t('usageMonitor.statusWarning')
    if (monitorState.value === 'off') return t('usageMonitor.statusUnknown')
    return t('usageMonitor.statusOk')
})

const wsDisconnected = computed(() => props.wsStatus === 'disconnected' || props.wsStatus === 'reconnecting')

defineEmits(['switch-server', 'open-usage-settings'])

const serverAddress = window.location.host // e.g. "192.168.1.5:20000"

const cpuPercent = computed(() => {
  const p = resources.value.cpu.percent
  return p < 0 ? '—' : p.toFixed(1)
})

const cpuBarWidth = computed(() => {
  const p = resources.value.cpu.percent
  return p < 0 ? 0 : p
})

// Load average as percentage of CPU capacity (load1 / coreCount * 100)
const loadBarPercent = computed(() => {
  const cores = resources.value.cpu.core_count
  if (cores <= 0) return 0
  const pct = (resources.value.load.load1 / cores) * 100
  return Math.min(pct, 100)
})

function getBarClass(percent) {
  if (percent >= 90) return 'bar-critical'
  if (percent >= 70) return 'bar-warning'
  return 'bar-normal'
}

function formatBytes(bytes) {
  if (bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.max(0, Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1))
  return (bytes / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1) + ' ' + units[i]
}

function formatRate(bytesPerSec) {
  if (bytesPerSec <= 0) return '0 B/s'
  const units = ['B/s', 'KB/s', 'MB/s', 'GB/s']
  const i = Math.max(0, Math.min(Math.floor(Math.log(bytesPerSec) / Math.log(1024)), units.length - 1))
  return (bytesPerSec / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1) + ' ' + units[i]
}

defineExpose({ startPolling, stopPolling })
</script>

<style scoped>
.system-resources-panel {
  padding: var(--space-4) var(--space-6);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.server-info-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}

.server-info-icon {
  flex-shrink: 0;
  color: var(--accent-color);
}

.server-info-address {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.switch-server-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  width: 100%;
  padding: calc(7 * var(--dp)) 0;
  border: 1px solid color-mix(in srgb, var(--accent-color) 24%, transparent);
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
  cursor: pointer;
  border-radius: var(--radius-sm, 4px);
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  transition: background var(--duration-base), color var(--duration-base);
  flex-shrink: 0;
}

.switch-server-label {
  line-height: 1;
}

@media (hover: hover) {
  .switch-server-btn:hover {
    background: color-mix(in srgb, var(--accent-color) 14%, transparent);
    border-color: color-mix(in srgb, var(--accent-color) 44%, transparent);
  }
}

.header-divider {
  height: 1px;
  background: var(--border-color);
}

.resource-row {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
}

.resource-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-tight);
}

.resource-icon {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.resource-icon.net-up {
  color: var(--color-green, #22c55e);
}

.resource-icon.net-down {
  color: var(--accent-color, #3b82f6);
}

.resource-icon.disk-read {
  color: var(--color-yellow, #eab308);
}

.resource-icon.disk-write {
  color: #f97316;
}

.resource-label {
  color: var(--text-secondary);
  flex-shrink: 0;
  min-width: calc(32 * var(--dp));
}

.resource-value {
  margin-left: auto;
  color: var(--text-primary);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.progress-bar {
  height: calc(4 * var(--dp));
  background: var(--bg-tertiary, #e5e7eb);
  border-radius: var(--radius-xs);
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  border-radius: var(--radius-xs);
  transition: width 0.3s ease;
}

.bar-normal {
  background: var(--color-green, #22c55e);
}

.bar-warning {
  background: var(--color-yellow, #eab308);
}

.bar-critical {
  background: var(--color-red, #ef4444);
}

/* ── Usage meter row (last) ───────────────────────────────────────────────── */
/* Same row rhythm as the machine metrics above; only the bar is different: it
   carries a baseline tick, which is the whole point of the meter (fill against
   "where a linear spend would be"). */
.usage-row {
  /* The row is a <button>: strip the UA chrome but keep the row's own layout.
     text-align must be reset too — a button centres its content, which would
     centre only the meta line while the header stayed flex-aligned. */
  width: 100%;
  padding: var(--space-4) 0 0;
  border: none;
  border-top: 1px solid var(--border-color);
  border-radius: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

@media (hover: hover) {
  .usage-row:hover .usage-chevron {
    color: var(--text-primary);
  }
}

.usage-row:focus-visible {
  outline: 2px solid var(--focus-ring);
  outline-offset: calc(2 * var(--dp));
}

.usage-chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: color var(--duration-base);
}

.usage-icon.is-ok { color: var(--color-green); }
.usage-icon.is-over { color: var(--color-orange); }
.usage-icon.is-full { color: var(--color-red); }

/* Placeholder: no rule configured. The label carries the whole message
   ("设置用量提醒"), so it uses the secondary text colour rather than the muted
   label colour — it is an invitation, not a disabled control. */
.usage-row--placeholder .resource-label {
  color: var(--text-secondary);
}

.usage-value.is-over { color: var(--color-orange); }
.usage-value.is-full { color: var(--color-red); }

.usage-quota {
  color: var(--text-muted);
  font-weight: normal;
}

.usage-bar {
  /* The row is a <button>, so every descendant must be a span (buttons may not
     contain block-level flow content in HTML terms). Spans are inline by
     default, which would collapse the 4px track. */
  display: block;
  position: relative;
  margin-top: calc(3 * var(--dp));
}

.usage-fill {
  display: block;
  height: 100%;
  border-radius: var(--radius-xs);
  transition: width 0.3s ease;
}

.usage-fill.is-ok { background: var(--color-green); }
.usage-fill.is-over { background: var(--color-orange); }
.usage-fill.is-full { background: var(--color-red); }
.usage-fill.is-off { background: var(--text-muted); opacity: .25; }

.usage-window-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: calc(4 * var(--dp));
  font-size: var(--font-size-2xs);
  color: var(--text-secondary);
}
.usage-window-label {
  flex: 0 0 auto;
  min-width: calc(46 * var(--dp));
  color: var(--text-muted);
}
.usage-window-row .usage-bar {
  flex: 1;
  margin-top: 0;
}
.usage-window-val {
  flex: 0 0 auto;
  min-width: calc(44 * var(--dp));
  text-align: right;
  font-variant-numeric: tabular-nums;
  color: var(--text-primary);
}
.usage-window-val.is-over { color: var(--color-orange); }
.usage-window-val.is-full { color: var(--color-red); }
.usage-window-val.is-off { color: var(--text-muted); }

.usage-face { display: inline-flex; align-items: center; gap: var(--space-3); }
.usage-windows { display: block; }

/* Same flip-board swap as the header capsule. */
.usage-flip-enter-active,
.usage-flip-leave-active {
  transition: transform var(--duration-slow) ease, opacity var(--duration-slow) ease;
  backface-visibility: hidden;
}
.usage-flip-enter-from { transform: rotateX(-90deg); opacity: 0; }
.usage-flip-leave-to { transform: rotateX(90deg); opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .usage-flip-enter-active,
  .usage-flip-leave-active { transition: none; }
}

/* Baseline tick: outlined in the popover surface (--bg-secondary, see
   PopupMenu) so it stays visible where it crosses the filled portion. */
.usage-mark {
  position: absolute;
  top: calc(-2 * var(--dp));
  bottom: calc(-2 * var(--dp));
  width: 1px;
  border-radius: 1px;
  background: var(--text-primary);
  box-shadow: 0 0 0 1px var(--bg-secondary);
}


.usage-badge {
  flex-shrink: 0;
  margin-left: auto;
  padding: 0 var(--space-2);
  border-radius: var(--radius-full);
  font-weight: var(--font-weight-medium);
  white-space: nowrap;
}

.usage-badge.is-ok {
  background: color-mix(in srgb, var(--color-green) 16%, transparent);
  color: var(--color-green);
}

.usage-badge.is-over {
  background: color-mix(in srgb, var(--color-orange) 16%, transparent);
  color: var(--color-orange);
}

.usage-badge.is-full {
  background: color-mix(in srgb, var(--color-red) 16%, transparent);
  color: var(--color-red);
}

.connection-status {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-8) 0 var(--space-4);
}

.connection-status-icon {
  flex-shrink: 0;
}

.connection-status-icon.status-disconnected {
  color: var(--color-red, #ef4444);
}

/* Reconnecting uses the shared LoadingIndicator. Only the arc keeps the warning
   yellow the icon carried; the track stays at the component default so this
   reads like every other spinner in the app. */
.connection-status-icon.status-reconnecting {
  --li-color: var(--color-yellow, #eab308);
}

.connection-status-text {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
}
</style>