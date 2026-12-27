<template>
  <div class="stats-tab-host">
    <!-- Tab bar: the shared PanelTabBar (the same page-tab shape every panel
         with sub-tabs uses). Each child panel is kept mounted and its visibility
         is driven by the same `active` prop it already uses to fetch on
         activation, so switching preserves scroll positions and only the
         visible pane ever covers the body area. -->
    <PanelTabBar :model-value="section" :tabs="tabItems" @select="section = $event as StatsSection">
      <template #icon><BarChart3 :size="16" /></template>
      <template #actions>
        <RefreshButton
          class="stats-tab-refresh"
          :loading="refreshing"
          :disabled="refreshing"
          :title="t('nav.refresh')"
          @click="onRefresh"
        />
      </template>
    </PanelTabBar>

    <div class="stats-tab-body">
      <UsageStatsPanel :active="active && section === 'usage'" class="stats-pane" />
      <ClocStatsPanel :active="active && section === 'cloc'" class="stats-pane" />
      <GitCodeStatsPanel :active="active && section === 'git'" class="stats-pane" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { defineAsyncComponent } from 'vue'
import { BarChart3, Coins, Files, GitCommitHorizontal } from 'lucide-vue-next'
import RefreshButton from '@/components/common/RefreshButton.vue'
import PanelTabBar from '@/components/common/PanelTabBar.vue'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent'
import { useUsageStats } from '@/composables/useUsageStats'
import { useDataRefresh } from '@/composables/useDataRevision'
import { useGitCodeStats } from '@/composables/useGitCodeStats'
import { localConfig } from '@/composables/useSettingsConfig'
import { readPanelState, writePanelState } from '@/utils/panelState'

const props = defineProps<{
  active: boolean
}>()

const { t } = useI18n()

// Lazy-load the child panels so the echarts bundle only arrives when the
// stats tab is first opened (keeps the App.vue initial-chunk behaviour that
// used to lazy-load UsageStatsPanel on its own).
//
// These MUST go through buildAsyncComponentOptions, not a bare
// defineAsyncComponent: the panels are the one place where a failed chunk
// fetch left a permanently spinning pane. Vue renders `loadingComponent`
// forever once the loader rejects and no `errorComponent` is supplied, so an
// app left open across a rebuild (its old hashed chunks now 404) could never
// open the stats tab again — restarting the app was the only way out.
const UsageStatsPanel = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/stats/UsageStatsPanel.vue') }),
)
const ClocStatsPanel = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/stats/ClocStatsPanel.vue') }),
)
const GitCodeStatsPanel = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/stats/GitCodeStatsPanel.vue') }),
)

type StatsSection = 'usage' | 'cloc' | 'git'
// Each tab carries its own glyph, following the forge tab bar. The icons name
// what the tab measures rather than reusing the panel-internal card icons:
// Coins = token spend, Files = code inventory on disk, GitCommitHorizontal =
// code arriving via commits.
const sections: { id: StatsSection; labelKey: string; icon: typeof Coins }[] = [
  { id: 'usage', labelKey: 'gitStats.tabUsage', icon: Coins },
  { id: 'cloc', labelKey: 'gitStats.tabCloc', icon: Files },
  { id: 'git', labelKey: 'gitStats.tabDelta', icon: GitCommitHorizontal },
]

/**
 * Which tab the panel opens on (设置 → 统计 → 默认页签). `cloc` is the "code
 * inventory" tab and `git` the "code arriving via commits" one; anything
 * unrecognised (an older/newer config) falls back to usage.
 */
function configuredSection(): StatsSection {
  const v = localConfig.statsDefaultTab
  return v === 'cloc' || v === 'git' ? v : 'usage'
}

/**
 * The tab a freshly loaded panel starts on.
 *
 * With 记住上次选择 ON this is the stored tab, which is what makes the switch
 * survive a page reload — the component instance is recreated on reload, so
 * "remember" has to come from storage, not from a ref.
 */
function initialSection(): StatsSection {
  if (localConfig.statsRememberLast === true) {
    const saved = readPanelState<string | null>('statsTab')
    if (saved === 'usage' || saved === 'cloc' || saved === 'git') return saved
  }
  return configuredSection()
}

const section = ref<StatsSection>(initialSection())

// Persist the user's tab while 记住上次选择 is on. Off means never write (and
// never read, see initialSection): the panel then always opens on the
// configured default.
watch(section, (next) => {
  if (localConfig.statsRememberLast !== true) return
  writePanelState('statsTab', next)
})

// Tab items handed to the shared PanelTabBar (modelValue / select keep the
// switching logic and persistence exactly as before).
const tabItems = computed(() =>
  sections.map((s) => ({ key: s.id, label: t(s.labelKey), icon: s.icon })),
)

// The shared refresh button drives whichever panel is active.
const usageStats = useUsageStats()
const gitStats = useGitCodeStats()

/**
 * Apply the configured defaults each time the stats tab is opened.
 *
 * 记住上次选择 (statsRememberLast) decides which half of this runs: off means
 * every visit starts from the two defaults in 设置 → 统计; on means the panel
 * keeps whatever the user last chose (the composables' singleton state already
 * survives, so doing nothing is the whole implementation).
 */
watch(
  () => props.active,
  (nowActive) => {
    if (!nowActive || localConfig.statsRememberLast === true) return
    section.value = configuredSection()
    usageStats.resetRangeToDefault()
    gitStats.resetRangeToDefault()
  },
  { immediate: true },
)
const refreshing = computed(() => {
  if (section.value === 'usage') return usageStats.loading.value
  if (section.value === 'cloc') return gitStats.clocLoading.value
  return gitStats.loading.value
})

function onRefresh() {
  if (section.value === 'usage') {
    void usageStats.loadStats()
  } else if (section.value === 'cloc') {
    void gitStats.loadCloc()
  } else {
    void gitStats.loadGitStats()
  }
}

// 页签开着时一轮 AI 结束可能改了用量/代码统计：重取当前可见的子页。
useDataRefresh(['project'], () => {
  if (!props.active) return
  onRefresh()
})
</script>

<style scoped>
.stats-tab-host {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--panel-page-bg);
}

/* Colour and hover come from the shared ActionBar language; the size stays 28
   because this bar is 36 tall and a 26 button would float inside it. */
.stats-tab-refresh {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
@media (hover: hover) {
  .stats-tab-refresh:hover {
    background: color-mix(in srgb, var(--text-primary) 12%, transparent);
    color: var(--text-primary);
  }
}

.stats-tab-body {
  flex: 1;
  min-height: 0;
  position: relative;
}
.stats-pane {
  position: absolute;
  inset: 0;
}
</style>
