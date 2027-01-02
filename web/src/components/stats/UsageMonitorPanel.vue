<template>
  <div class="usage-monitor-panel" v-show="active">
    <!-- Empty state: no monitors yet -->
    <div v-if="loaded && monitors.length === 0" class="um-empty">
      <div class="um-empty-icon"><Gauge :size="22" /></div>
      <div class="um-empty-title">{{ t('usageMonitor.emptyTitle') }}</div>
      <div class="um-empty-hint">{{ t('usageMonitor.emptyHint') }}</div>
      <button type="button" class="um-primary-btn" data-action="add-usage-monitor" @click="openSettings">
        {{ t('usageMonitor.addMonitor') }}
      </button>
    </div>

    <template v-else>
      <div class="um-head">
        <div class="um-title">
          <Gauge :size="16" />
          <span>{{ t('usageMonitor.title') }}</span>
        </div>
        <div class="um-head-right">
          <span v-if="selected?.snapshot?.fetchedAt" class="um-updated">{{ updatedText }}</span>
          <button
            type="button"
            class="um-icon-btn"
            :title="t('usageMonitor.refresh')"
            :aria-label="t('usageMonitor.refresh')"
            :disabled="refreshing"
            data-action="refresh-usage-monitor"
            @click="refreshSelected"
          >
            <RefreshCw :size="14" :class="{ spinning: refreshing }" />
          </button>
        </div>
      </div>

      <!-- Monitor switcher -->
      <div v-if="enabledMonitors.length" class="um-switcher" role="tablist">
        <button
          v-for="m in enabledMonitors"
          :key="m.id"
          type="button"
          role="tab"
          class="um-source-tab"
          :class="{ active: m.id === selected?.id }"
          :aria-selected="m.id === selected?.id"
          :data-monitor-id="m.id"
          @click="select(m.id)"
        >
          <span class="um-glyph" :style="{ background: providerGlyph(m.provider).color }">{{ providerGlyph(m.provider).text }}</span>
          <span class="um-source-tab-name">{{ m.name }}</span>
          <span class="um-dot" :class="`is-${worstStatus(m.snapshot)}`"></span>
        </button>
      </div>

      <template v-if="selected">
        <div class="um-source-head">
          <span class="um-glyph um-glyph--big" :style="{ background: providerGlyph(selected.provider).color }">{{ providerGlyph(selected.provider).text }}</span>
          <div class="um-source-info">
            <div class="um-source-name-line">
              <span class="um-source-name">{{ selected.name }}</span>
              <span v-if="selected.snapshot?.plan" class="um-chip">{{ selected.snapshot.plan }}</span>
              <span class="um-chip" :class="sourceChipClass">{{ sourceStatusText }}</span>
            </div>
            <div class="um-source-meta">
              <template v-if="selected.snapshot?.account">{{ selected.snapshot.account }} · </template>
              {{ providerName(selected) }}
            </div>
          </div>
          <button type="button" class="um-ghost-btn" data-action="manage-usage-monitors" @click="openSettings">
            <Settings :size="13" />
            {{ t('usageMonitor.manage') }}
          </button>
        </div>

        <div v-if="selected.snapshot?.error" class="um-banner" :class="{ 'is-stale': selected.snapshot?.stale }">
          <AlertTriangle :size="14" />
          <span>{{ selected.snapshot.stale ? `${t('usageMonitor.stale')}: ` : '' }}{{ selected.snapshot.error }}</span>
        </div>

        <div v-if="!selected.snapshot" class="um-loading">{{ t('usageMonitor.loading') }}</div>

        <div v-else class="um-window-grid">
          <div
            v-for="kind in WINDOW_KINDS"
            :key="kind"
            class="um-window-card"
            :class="{ 'is-missing': !windowOf(kind) }"
            :data-window="kind"
          >
            <div class="um-window-top">
              <span class="um-window-label">{{ windowLabel(kind) }}</span>
              <span class="um-chip" :class="windowChipClass(kind)">{{ windowStatusText(kind) }}</span>
            </div>
            <div class="um-window-main">
              <div
                class="um-ring"
                :class="{ 'is-missing': !windowOf(kind) }"
                :style="ringStyle(windowOf(kind))"
              >
                <div class="um-ring-inner">{{ ringText(windowOf(kind)) }}</div>
              </div>
              <div class="um-window-info">
                <div class="um-window-used">{{ windowPrimaryText(kind) }}</div>
                <div class="um-window-reset">{{ windowResetText(kind) }}</div>
              </div>
            </div>
            <div class="um-window-note">{{ windowNote(kind) }}</div>
          </div>
        </div>

        <div v-if="(selected.snapshot?.extras?.length ?? 0) > 0" class="um-extra-section">
          <div class="um-extra-title">{{ t('usageMonitor.otherQuota') }}</div>
          <div
            v-for="(extra, idx) in selected.snapshot?.extras ?? []"
            :key="`${extra.label}-${idx}`"
            class="um-extra-row"
            :class="{ 'is-warn': windowStatus(extra) === 'warning' || windowStatus(extra) === 'exhausted' }"
          >
            <span class="um-extra-name">{{ extra.label || t('usageMonitor.otherQuota') }}</span>
            <span class="um-extra-bar"><i :style="{ width: barWidth(extra) }"></i></span>
            <span class="um-extra-pct">{{ formatPercent(extra.usedPercent) }}</span>
            <span class="um-extra-reset">{{ resetText(extra.resetsAt, t) }}</span>
          </div>
        </div>

        <div v-if="(selected.snapshot?.balances?.length ?? 0) > 0" class="um-extra-section">
          <div class="um-extra-title">{{ t('usageMonitor.otherQuota') }}</div>
          <div v-for="(bal, idx) in selected.snapshot?.balances ?? []" :key="`${bal.label}-${idx}`" class="um-extra-row">
            <span class="um-extra-name">{{ bal.label || t('usageMonitor.otherQuota') }}</span>
            <span class="um-balance-value">{{ balanceText(bal) }}</span>
          </div>
        </div>

        <div class="um-foot">
          <span>{{ t('usageMonitor.sourceFooter', { source: sourceLabel }) }}</span>
          <span class="um-foot-dot"></span>
          <span>{{ t('usageMonitor.refreshInterval', { n: selected.intervalSeconds }) }}</span>
          <a href="#" data-action="view-all-monitors" @click.prevent="openSettings">{{ t('usageMonitor.viewAll') }}</a>
        </div>
      </template>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Gauge, RefreshCw, Settings } from 'lucide-vue-next'
import { useUsageMonitors, type UsageMonitor, type UsageWindow } from '@/composables/useUsageMonitors'
import { setPendingSettingsCategory } from '@/composables/useSettingsNavigation'
import {
  WINDOW_KINDS,
  formatPercent,
  formatQuantity,
  formatRemaining,
  missingReason,
  providerGlyph,
  resetText,
  windowStatus,
  worstStatus,
  type WindowKind,
} from '@/utils/usageMonitor'

const props = defineProps<{ active: boolean }>()

const { t } = useI18n()
const {
  monitors, enabledMonitors, selected, loaded, load, select, refreshMonitor,
} = useUsageMonitors()
const switchTab = inject<(tab: string) => void>('switchTab')
const refreshing = ref(false)

function openSettings() {
  setPendingSettingsCategory('usageMeter')
  switchTab?.('settings')
}

onMounted(() => {
  if (props.active) void load()
})
watch(() => props.active, (on) => {
  if (on) void load()
})

function providerName(m: UsageMonitor): string {
  const key = `usageMonitor.providers.${m.provider}`
  const translated = t(key)
  return translated && translated !== key ? translated : m.name
}

function windowOf(kind: WindowKind): UsageWindow | null {
  return selected.value?.snapshot?.windows?.[kind] ?? null
}

function windowLabel(kind: WindowKind): string {
  return t(`usageMonitor.window${kind === '5h' ? '5h' : kind === 'week' ? 'Week' : 'Month'}`)
}

function windowStatusText(kind: WindowKind): string {
  const w = windowOf(kind)
  if (!w) return t('usageMonitor.notProvided')
  switch (windowStatus(w)) {
    case 'exhausted': return t('usageMonitor.statusExhausted')
    case 'warning': return t('usageMonitor.statusWarning')
    case 'unlimited': return t('usageMonitor.statusUnlimited')
    default: return t('usageMonitor.statusOk')
  }
}

function windowChipClass(kind: WindowKind): string {
  const w = windowOf(kind)
  if (!w) return ''
  const st = windowStatus(w)
  if (st === 'exhausted') return 'is-bad'
  if (st === 'warning') return 'is-warn'
  if (st === 'ok') return 'is-ok'
  return ''
}

function ringStyle(w: UsageWindow | null): Record<string, string> {
  if (!w || w.usedPercent == null) return { '--p': '0', '--c': 'var(--text-muted)' }
  const st = windowStatus(w)
  const color = st === 'exhausted' ? 'var(--color-bad, #dc2626)' : st === 'warning' ? 'var(--color-warn, #d9730d)' : 'var(--accent-color)'
  return { '--p': String(Math.max(0, Math.min(100, w.usedPercent))), '--c': color }
}

function ringText(w: UsageWindow | null): string {
  if (!w) return '—'
  if (w.status === 'unlimited') return '∞'
  if (w.usedPercent == null) return '—'
  return formatPercent(w.usedPercent)
}

function windowPrimaryText(kind: WindowKind): string {
  const w = windowOf(kind)
  if (!w) return t('usageMonitor.noData')
  if (w.status === 'unlimited') return t('usageMonitor.statusUnlimited')
  const qty = formatQuantity(w)
  return qty || t('usageMonitor.usedLabel', { value: formatPercent(w.usedPercent) })
}

function windowResetText(kind: WindowKind): string {
  const w = windowOf(kind)
  if (!w) return t('usageMonitor.notProvidedNoFake')
  return resetText(w.resetsAt, t)
}

function windowNote(kind: WindowKind): string {
  const w = windowOf(kind)
  if (!w) return missingReason(selected.value?.provider ?? '', kind, t)
  const parts: string[] = []
  const remain = formatRemaining(w)
  if (remain) parts.push(t('usageMonitor.remainingLabel', { value: remain }))
  return parts.join(' · ')
}

function barWidth(w: UsageWindow): string {
  const p = Math.max(0, Math.min(100, w.usedPercent ?? 0))
  return `${p}%`
}

function balanceText(w: UsageWindow): string {
  const qty = formatQuantity(w)
  if (qty) return qty
  const remain = formatRemaining(w)
  return remain ? t('usageMonitor.remainingLabel', { value: remain }) : t('usageMonitor.noData')
}

const sourceStatus = computed(() => worstStatus(selected.value?.snapshot))
const sourceChipClass = computed(() => {
  if (sourceStatus.value === 'exhausted') return 'is-bad'
  if (sourceStatus.value === 'warning') return 'is-warn'
  if (sourceStatus.value === 'ok') return 'is-ok'
  return ''
})
const sourceStatusText = computed(() => {
  if (sourceStatus.value === 'exhausted') return t('usageMonitor.sourceExhausted')
  if (sourceStatus.value === 'warning') return t('usageMonitor.sourceWarning')
  if (sourceStatus.value === 'ok') return t('usageMonitor.sourceNormal')
  return t('usageMonitor.statusUnknown')
})

const sourceLabel = computed(() => {
  const m = selected.value
  if (!m) return ''
  if (m.provider === 'command') return t('usageMonitor.providers.command')
  return providerName(m)
})

const updatedText = computed(() => {
  const ts = selected.value?.snapshot?.fetchedAt
  if (!ts) return ''
  const d = Date.parse(ts)
  if (!Number.isFinite(d)) return ''
  const secs = Math.max(0, Math.floor((Date.now() - d) / 1000))
  if (secs < 60) return t('usageMonitor.updatedAt', { time: `${secs}s` })
  const mins = Math.floor(secs / 60)
  if (mins < 60) return t('usageMonitor.updatedAt', { time: `${mins}m` })
  const hours = Math.floor(mins / 60)
  return t('usageMonitor.updatedAt', { time: `${hours}h` })
})

async function refreshSelected() {
  if (!selected.value || refreshing.value) return
  refreshing.value = true
  try {
    await refreshMonitor(selected.value.id)
  } catch {
    // error is carried by the snapshot or the next load
  } finally {
    refreshing.value = false
  }
}
</script>

<style scoped>
.usage-monitor-panel {
  display: flex;
  flex-direction: column;
  min-height: 100%;
  background: var(--panel-page-bg, var(--bg-secondary));
  padding: var(--panel-body-pad, 10px);
  gap: 10px;
}
.um-head { display: flex; align-items: center; gap: 10px; padding: 4px 4px 0; }
.um-title { display: flex; align-items: center; gap: 8px; font-size: var(--font-size-xl); font-weight: 600; color: var(--text-primary); }
.um-title svg { color: var(--accent-color); }
.um-head-right { margin-left: auto; display: flex; align-items: center; gap: 6px; }
.um-updated { font-size: var(--font-size-xs); color: var(--text-muted); }
.um-icon-btn {
  border: 1px solid transparent; background: transparent; color: var(--text-muted);
  width: 28px; height: 28px; border-radius: var(--radius-sm); cursor: pointer;
  display: inline-flex; align-items: center; justify-content: center;
}
.um-icon-btn:hover { background: var(--bg-hover, color-mix(in srgb, var(--text-primary) 8%, transparent)); color: var(--text-primary); }
.um-icon-btn:disabled { opacity: .5; cursor: default; }
.spinning { animation: um-spin 1s linear infinite; }
@keyframes um-spin { to { transform: rotate(360deg); } }

.um-switcher { display: flex; gap: 8px; overflow-x: auto; padding: 2px 4px 4px; scrollbar-width: none; }
.um-switcher::-webkit-scrollbar { display: none; }
.um-source-tab {
  flex: none; display: inline-flex; align-items: center; gap: 8px;
  padding: 6px 12px 6px 8px; border-radius: var(--radius-full);
  border: 1px solid var(--border-color); background: var(--bg-primary);
  color: var(--text-secondary); cursor: pointer; font: inherit; font-size: var(--font-size-sm);
}
.um-source-tab:hover { background: var(--bg-hover, color-mix(in srgb, var(--text-primary) 8%, transparent)); }
.um-source-tab.active { border-color: var(--accent-color); background: color-mix(in srgb, var(--accent-color) 12%, transparent); color: var(--text-primary); font-weight: 600; }
.um-glyph {
  width: 20px; height: 20px; border-radius: 6px; flex: none;
  display: inline-flex; align-items: center; justify-content: center;
  color: #fff; font-size: var(--font-size-2xs); font-weight: 700;
}
.um-glyph--big { width: 34px; height: 34px; border-radius: 9px; font-size: var(--font-size-lg); }
.um-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--color-ok, #16a34a); flex: none; }
.um-dot.is-warning { background: var(--color-warn, #d9730d); }
.um-dot.is-exhausted { background: var(--color-bad, #dc2626); }
.um-dot.is-off { background: var(--text-muted); }

.um-source-head {
  display: flex; align-items: center; gap: 12px; flex-wrap: wrap;
  padding: 12px 14px; border: 1px solid var(--border-color); border-radius: var(--radius-md);
  background: var(--bg-primary);
}
.um-source-info { min-width: 0; flex: 1; }
.um-source-name-line { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.um-source-name { font-size: var(--font-size-lg); font-weight: 600; color: var(--text-primary); }
.um-source-meta { color: var(--text-muted); font-size: var(--font-size-xs); margin-top: 2px; }
.um-chip {
  display: inline-flex; align-items: center; font-size: var(--font-size-2xs);
  padding: 1px 7px; border-radius: var(--radius-full);
  border: 1px solid var(--border-color); color: var(--text-muted); background: var(--bg-primary);
}
.um-chip.is-ok { color: var(--color-ok, #16a34a); border-color: color-mix(in srgb, var(--color-ok, #16a34a) 35%, transparent); background: color-mix(in srgb, var(--color-ok, #16a34a) 12%, transparent); }
.um-chip.is-warn { color: var(--color-warn, #d9730d); border-color: color-mix(in srgb, var(--color-warn, #d9730d) 35%, transparent); background: color-mix(in srgb, var(--color-warn, #d9730d) 13%, transparent); }
.um-chip.is-bad { color: var(--color-bad, #dc2626); border-color: color-mix(in srgb, var(--color-bad, #dc2626) 35%, transparent); background: color-mix(in srgb, var(--color-bad, #dc2626) 12%, transparent); }
.um-ghost-btn {
  font: inherit; font-size: var(--font-size-sm); cursor: pointer;
  border: 1px solid var(--border-color); background: var(--bg-primary); color: var(--text-secondary);
  padding: 5px 10px; border-radius: var(--radius-sm);
  display: inline-flex; align-items: center; gap: 5px;
}
.um-ghost-btn:hover { border-color: var(--accent-color); color: var(--accent-color); }

.um-banner {
  display: flex; align-items: flex-start; gap: 7px;
  padding: 8px 10px; border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--color-warn, #d9730d) 13%, transparent);
  color: var(--color-warn, #d9730d); font-size: var(--font-size-xs); line-height: 1.6;
}
.um-banner.is-stale { background: color-mix(in srgb, var(--text-primary) 7%, transparent); color: var(--text-secondary); }
.um-loading { padding: 22px 4px; color: var(--text-muted); font-size: var(--font-size-sm); }

.um-window-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 12px; }
.um-window-card {
  border: 1px solid var(--border-color); border-radius: var(--radius-md);
  padding: 14px 14px 12px; background: var(--bg-primary);
  display: flex; flex-direction: column; gap: 10px; min-height: 170px;
}
.um-window-card.is-missing { background: var(--bg-secondary); border-style: dashed; color: var(--text-muted); }
.um-window-top { display: flex; align-items: center; gap: 8px; }
.um-window-label { font-size: var(--font-size-sm); color: var(--text-secondary); font-weight: 600; }
.um-window-top .um-chip { margin-left: auto; }
.um-window-main { display: flex; align-items: center; gap: 14px; }
.um-ring {
  --p: 0; --c: var(--accent-color);
  width: 78px; height: 78px; border-radius: 50%; flex: none;
  background: conic-gradient(var(--c) calc(var(--p) * 1%), color-mix(in srgb, var(--text-primary) 10%, transparent) 0);
  display: grid; place-items: center;
}
.um-ring.is-missing { background: color-mix(in srgb, var(--text-primary) 8%, transparent); }
.um-ring-inner {
  width: 60px; height: 60px; border-radius: 50%; background: var(--bg-primary);
  display: grid; place-items: center; font-size: calc(17 * var(--dp)); font-weight: 650;
  font-variant-numeric: tabular-nums; color: var(--text-primary);
}
.um-window-card.is-missing .um-ring-inner { background: var(--bg-secondary); color: var(--text-muted); font-size: var(--font-size-xl); font-weight: 500; }
.um-source-tab-name { max-width: 140px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.um-window-info { min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.um-window-used { font-size: var(--font-size-sm); color: var(--text-primary); font-variant-numeric: tabular-nums; }
.um-window-reset { font-size: var(--font-size-xs); color: var(--text-muted); line-height: 1.5; }
.um-window-note { font-size: var(--font-size-xs); color: var(--text-muted); line-height: 1.55; margin-top: auto; }

.um-extra-section { border: 1px solid var(--border-color); border-radius: var(--radius-md); background: var(--bg-primary); padding: 10px 12px 6px; }
.um-extra-title { font-size: var(--font-size-xs); color: var(--text-muted); margin-bottom: 6px; }
.um-extra-row { display: flex; align-items: center; gap: 10px; padding: 7px 4px; font-size: var(--font-size-sm); border-top: 1px solid var(--border-color); }
.um-extra-row:first-of-type { border-top: none; }
.um-extra-name { min-width: 120px; color: var(--text-secondary); }
.um-extra-bar { flex: 1; height: 6px; border-radius: 99px; background: color-mix(in srgb, var(--text-primary) 10%, transparent); overflow: hidden; }
.um-extra-bar i { display: block; height: 100%; border-radius: 99px; background: var(--accent-color); }
.um-extra-row.is-warn .um-extra-bar i { background: var(--color-warn, #d9730d); }
.um-extra-pct { width: 44px; text-align: right; font-variant-numeric: tabular-nums; }
.um-extra-reset { width: 140px; text-align: right; color: var(--text-muted); font-size: var(--font-size-xs); }
.um-balance-value { margin-left: auto; color: var(--text-primary); font-variant-numeric: tabular-nums; }

.um-foot {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 8px 10px; border-top: 1px solid var(--border-color);
  color: var(--text-muted); font-size: var(--font-size-xs);
}
.um-foot-dot { width: 3px; height: 3px; border-radius: 50%; background: var(--text-muted); opacity: .6; }
.um-foot a { color: var(--accent-color); text-decoration: none; margin-left: auto; }

.um-empty { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; padding: 48px 16px; text-align: center; }
.um-empty-icon { width: 44px; height: 44px; border-radius: 50%; background: color-mix(in srgb, var(--accent-color) 12%, transparent); color: var(--accent-color); display: grid; place-items: center; }
.um-empty-title { font-size: var(--font-size-lg); font-weight: 600; color: var(--text-primary); }
.um-empty-hint { font-size: var(--font-size-sm); color: var(--text-muted); max-width: 420px; line-height: 1.7; }
.um-primary-btn {
  font: inherit; font-size: var(--font-size-sm); font-weight: 600; cursor: pointer;
  border: none; border-radius: var(--radius-sm); padding: 7px 14px;
  background: var(--accent-color); color: #fff; margin-top: 4px;
}
@media (max-width: 720px) {
  .um-window-grid { grid-template-columns: 1fr; }
}
</style>
