<template>
  <!-- No monitor yet: a single tappable hint that leads to settings. -->
  <button
    v-if="loaded && monitors.length === 0"
    type="button"
    class="um-capsule is-off"
    :title="t('usageMonitor.setupHint')"
    :aria-label="t('usageMonitor.setupHint')"
    data-action="usage-monitor-setup"
    @click.stop="openSettings"
  >
    <Gauge :size="13" class="um-capsule-icon" aria-hidden="true" />
    <span>{{ t('usageMonitor.setupHint') }}</span>
  </button>

  <div v-else-if="selected" class="um-capsule-wrap">
    <button
      ref="btnRef"
      type="button"
      class="um-capsule"
      :class="`is-${capsuleState}`"
      :title="t('usageMonitor.title')"
      :aria-label="t('usageMonitor.title')"
      :aria-expanded="menuOpen"
      data-action="usage-monitor"
      @click.stop="toggle"
      @mouseenter="hovered = true"
      @mouseleave="hovered = false"
      @focus="hovered = true"
      @blur="hovered = false"
    >
      <Gauge :size="13" class="um-capsule-icon" aria-hidden="true" />
      <Transition name="um-flip" mode="out-in">
        <span :key="shown.id" class="um-capsule-face">
          <span class="um-capsule-name">{{ shown.name }}</span>
          <span v-if="shownWorst" class="um-capsule-bar" aria-hidden="true">
            <i :style="{ width: `${Math.min(100, Math.max(0, shownWorst.win.usedPercent ?? 0))}%` }"></i>
          </span>
          <span class="um-capsule-val">{{ shownValue }}</span>
        </span>
      </Transition>
    </button>

    <PopupMenu
      v-model:show="menuOpen"
      :target-element="btnRef"
      :max-width="356"
      :max-height="480"
      :menu-items-count="14"
      anchor="right"
    >
      <div class="um-pop">
        <div class="um-pop-head">
          <span class="um-pop-title">{{ t('usageMonitor.title') }}</span>
          <button
            type="button"
            class="um-icon-btn"
            :title="t('usageMonitor.manage')"
            :aria-label="t('usageMonitor.manage')"
            data-action="usage-monitor-settings"
            @click="openSettings"
          >
            <Settings :size="14" aria-hidden="true" />
          </button>
        </div>

        <div class="um-pop-chips">
          <button
            v-for="m in enabledMonitors"
            :key="m.id"
            type="button"
            class="um-pop-chip"
            :class="{ active: m.id === selected.id }"
            :data-monitor-id="m.id"
            @click="pick(m.id)"
          >
            <UsageProviderIcon :provider="m.provider" :name="m.name" :size="16" />
            <span>{{ m.name }}</span>
            <span class="um-dot" :class="`is-${worstStatus(m.snapshot)}`"></span>
          </button>
        </div>

        <div class="um-pop-source">
          <div class="um-pop-source-name">
            <UsageProviderIcon :provider="selected.provider" :name="selected.name" :size="16" />
            <span>{{ selected.name }}</span>
          </div>
          <div class="um-pop-source-meta">
            <template v-if="selected.snapshot?.account">{{ selected.snapshot.account }} · </template>
            {{ selected.snapshot?.plan || providerName(selected) }}
          </div>
        </div>

        <div v-if="selected.snapshot?.error" class="um-pop-warn">
          <AlertTriangle :size="13" />
          <span>{{ selected.snapshot.stale ? `${t('usageMonitor.stale')}: ` : '' }}{{ selected.snapshot.error }}</span>
        </div>

        <div v-for="w in shownWindows" :key="w.kind" class="um-pop-win" :class="{ warn: isWarnWindow(w.kind) }">
          <span class="um-pop-win-label">{{ windowLabel(w.kind) }}</span>
          <span class="um-pop-win-mid">
            <span class="um-pop-bar"><i :style="{ width: `${Math.min(100, Math.max(0, w.win.usedPercent ?? 0))}%` }"></i></span>
            <span class="um-pop-reset">{{ popoverSubText(w.kind) }}</span>
          </span>
          <span class="um-pop-win-val">{{ formatPercent(w.win.usedPercent) }}</span>
        </div>

        <div v-if="warnExtra" class="um-pop-warn">
          <AlertTriangle :size="13" />
          <span>{{ warnExtra.label }} · {{ t('usageMonitor.usedLabel', { value: formatPercent(warnExtra.usedPercent) }) }}</span>
        </div>

        <div class="um-pop-foot">
          <span v-if="selected.snapshot?.fetchedAt">{{ updatedText }}</span>
          <span v-else>{{ t('usageMonitor.loading') }}</span>
          <a href="#" @click.prevent="openSettings">{{ t('usageMonitor.manage') }} →</a>
        </div>
      </div>
    </PopupMenu>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Gauge, Settings } from 'lucide-vue-next'
import PopupMenu from '@/components/common/PopupMenu.vue'
import UsageProviderIcon from '@/components/common/UsageProviderIcon.vue'
import { setPendingSettingsCategory } from '@/composables/useSettingsNavigation'
import { useMonitorRotation, useUsageMonitors, type UsageMonitor } from '@/composables/useUsageMonitors'
import {
  formatPercent,
  formatQuantity,
  presentWindows,
  resetText,
  windowStatus,
  worstStatus,
  worstWindow,
  type WindowKind,
} from '@/utils/usageMonitor'

const { t } = useI18n()
const {
  monitors, enabledMonitors, selected, loaded, openRequest, load, select, refreshMonitor,
} = useUsageMonitors()
const switchTab = inject<(tab: string) => void>('switchTab')

const btnRef = ref<HTMLElement | null>(null)
const menuOpen = ref(false)
const hovered = ref(false)

// The capsule rotates through every enabled monitor; hovering or having the
// popup open holds the one currently shown.
const { current: rotating } = useMonitorRotation(enabledMonitors, () => menuOpen.value || hovered.value)

const shown = computed(() => rotating.value ?? selected.value)

onMounted(() => {
  void load()
})

watch(openRequest, (n, prev) => {
  if (n !== prev) {
    menuOpen.value = true
    void load()
    if (selected.value) void refreshMonitor(selected.value.id).catch(() => {})
  }
})

function toggle() {
  menuOpen.value = !menuOpen.value
  if (menuOpen.value) {
    // Open on whatever face the capsule is showing right now.
    if (shown.value) select(shown.value.id)
    void load()
    if (selected.value) void refreshMonitor(selected.value.id).catch(() => {})
  }
}

function openSettings() {
  menuOpen.value = false
  setPendingSettingsCategory('usageMeter')
  switchTab?.('settings')
}

function providerName(m: UsageMonitor): string {
  const key = `usageMonitor.providers.${m.provider}`
  const translated = t(key)
  return translated && translated !== key ? translated : m.name
}

const shownWorst = computed(() => worstWindow(shown.value?.snapshot))
const capsuleState = computed(() => worstStatus(shown.value?.snapshot))
const shownValue = computed(() => {
  if (!shownWorst.value) return t('usageMonitor.noData')
  const label = shownWorst.value.kind === '5h' ? '5h' : shownWorst.value.kind === 'week' ? t('usageMonitor.shortWeek') : shownWorst.value.kind === 'month' ? t('usageMonitor.shortMonth') : shownWorst.value.kind
  return `${label} ${formatPercent(shownWorst.value.win.usedPercent)}`
})

const shownWindows = computed(() => presentWindows(selected.value?.snapshot))

function pick(id: number) {
  select(id)
  menuOpen.value = false
}

function windowLabel(kind: WindowKind): string {
  return t(`usageMonitor.window${kind === '5h' ? '5h' : kind === 'week' ? 'Week' : 'Month'}`)
}

function isWarnWindow(kind: WindowKind): boolean {
  const st = windowStatus(selected.value?.snapshot?.windows?.[kind] ?? null)
  return st === 'warning' || st === 'exhausted'
}

function popoverSubText(kind: WindowKind): string {
  const w = selected.value?.snapshot?.windows?.[kind]
  if (!w) return ''
  const qty = formatQuantity(w)
  return [qty, resetText(w.resetsAt, t)].filter(Boolean).join(' · ')
}

const warnExtra = computed(() => {
  const extras = selected.value?.snapshot?.extras ?? []
  return extras.find((e) => {
    const st = windowStatus(e)
    return st === 'warning' || st === 'exhausted'
  }) ?? null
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
  return t('usageMonitor.updatedAt', { time: `${Math.floor(mins / 60)}h` })
})
</script>

<style scoped>
.um-capsule-wrap { position: relative; perspective: 600px; }
.um-capsule {
  display: inline-flex; align-items: center; gap: 7px;
  border: 1px solid var(--border-color); background: var(--bg-secondary);
  border-radius: var(--radius-full); padding: 4px 10px 4px 8px;
  font: inherit; font-size: var(--font-size-xs); color: var(--text-secondary);
  cursor: pointer; max-width: 280px;
}
.um-capsule:hover { border-color: var(--accent-color); }
.um-capsule.is-warning { border-color: color-mix(in srgb, var(--color-warn, #d9730d) 45%, transparent); background: color-mix(in srgb, var(--color-warn, #d9730d) 13%, transparent); }
.um-capsule.is-exhausted { border-color: color-mix(in srgb, var(--color-bad, #dc2626) 45%, transparent); background: color-mix(in srgb, var(--color-bad, #dc2626) 12%, transparent); }
.um-capsule.is-off { color: var(--text-muted); border-style: dashed; }
.um-capsule-icon { color: var(--accent-color); flex: none; }
.um-capsule.is-warning .um-capsule-icon { color: var(--color-warn, #d9730d); }
.um-capsule.is-exhausted .um-capsule-icon { color: var(--color-bad, #dc2626); }
.um-capsule-name { max-width: 110px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.um-capsule-bar { width: 42px; height: 5px; border-radius: 99px; background: color-mix(in srgb, var(--text-primary) 10%, transparent); overflow: hidden; flex: none; }
.um-capsule-bar i { display: block; height: 100%; border-radius: 99px; background: var(--accent-color); }
.um-capsule.is-warning .um-capsule-bar i { background: var(--color-warn, #d9730d); }
.um-capsule.is-exhausted .um-capsule-bar i { background: var(--color-bad, #dc2626); }
.um-capsule-val { font-variant-numeric: tabular-nums; font-weight: 600; color: var(--text-primary); white-space: nowrap; }
.um-capsule-face { display: inline-flex; align-items: center; gap: 7px; transform-origin: center center; }

/* Flip-board swap: the old face tips up and away, the new one comes down from
   the top edge — same direction as RollingText, but a card flip. */
.um-flip-enter-active,
.um-flip-leave-active {
  transition: transform var(--duration-slow) ease, opacity var(--duration-slow) ease;
  backface-visibility: hidden;
}
.um-flip-enter-from { transform: rotateX(-90deg); opacity: 0; }
.um-flip-leave-to { transform: rotateX(90deg); opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .um-flip-enter-active,
  .um-flip-leave-active { transition: none; }
}

.um-pop { padding: 12px; min-width: 280px; }
.um-pop-head { display: flex; align-items: center; gap: 8px; margin-bottom: 9px; }
.um-pop-title { font-size: var(--font-size-md); font-weight: 600; color: var(--text-primary); }
.um-icon-btn {
  margin-left: auto; border: 1px solid transparent; background: transparent; color: var(--text-muted);
  width: 26px; height: 26px; border-radius: var(--radius-sm); cursor: pointer;
  display: inline-flex; align-items: center; justify-content: center;
}
.um-icon-btn:hover { background: var(--bg-hover, color-mix(in srgb, var(--text-primary) 8%, transparent)); color: var(--text-primary); }
.um-pop-chips { display: flex; flex-wrap: wrap; gap: 5px; padding-bottom: 9px; }
.um-pop-chip {
  flex: none; display: inline-flex; align-items: center; gap: 5px;
  font: inherit; font-size: var(--font-size-2xs); cursor: pointer;
  border: 1px solid var(--border-color); background: var(--bg-primary);
  color: var(--text-secondary); border-radius: var(--radius-full); padding: 3px 8px 3px 6px;
}
.um-pop-chip.active { border-color: var(--accent-color); background: color-mix(in srgb, var(--accent-color) 12%, transparent); color: var(--text-primary); font-weight: 600; }
.um-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--color-ok, #16a34a); flex: none; }
.um-dot.is-warning { background: var(--color-warn, #d9730d); }
.um-dot.is-exhausted { background: var(--color-bad, #dc2626); }
.um-dot.is-off { background: var(--text-muted); }
.um-pop-source { padding: 9px 10px; border-radius: var(--radius-sm); background: var(--bg-secondary); margin-bottom: 8px; }
.um-pop-source-name { display: flex; align-items: center; gap: 6px; font-size: var(--font-size-sm); font-weight: 600; color: var(--text-primary); }
.um-pop-source-meta { font-size: var(--font-size-2xs); color: var(--text-muted); margin-top: 2px; }
.um-pop-win { display: grid; grid-template-columns: 52px 1fr 42px; align-items: center; gap: 8px; padding: 7px 2px; }
.um-pop-win + .um-pop-win { border-top: 1px solid var(--border-color); }
.um-pop-win-label { font-size: var(--font-size-xs); color: var(--text-secondary); }
.um-pop-win-mid { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.um-pop-bar { height: 5px; border-radius: 99px; background: color-mix(in srgb, var(--text-primary) 10%, transparent); overflow: hidden; }
.um-pop-bar i { display: block; height: 100%; border-radius: 99px; background: var(--accent-color); }
.um-pop-win.warn .um-pop-bar i { background: var(--color-warn, #d9730d); }
.um-pop-reset { font-size: var(--font-size-2xs); color: var(--text-muted); line-height: 1.4; }
.um-pop-win-val { text-align: right; font-size: var(--font-size-sm); font-weight: 600; font-variant-numeric: tabular-nums; color: var(--text-primary); }
.um-pop-warn {
  display: flex; align-items: flex-start; gap: 6px; margin-top: 7px;
  font-size: var(--font-size-xs); color: var(--color-warn, #d9730d);
  background: color-mix(in srgb, var(--color-warn, #d9730d) 13%, transparent);
  border-radius: var(--radius-sm); padding: 6px 8px; line-height: 1.5;
}
.um-pop-foot { display: flex; align-items: center; justify-content: space-between; margin-top: 10px; padding-top: 9px; border-top: 1px solid var(--border-color); font-size: var(--font-size-xs); color: var(--text-muted); }
.um-pop-foot a { color: var(--accent-color); text-decoration: none; }
</style>
