<template>
  <!-- v-show="active": only visible while this panel is the active stats tab.
       The active prop also drives the on-activation data fetch. -->
  <div ref="panelEl" class="usage-stats-panel" v-show="active">
    <div class="stats-body">
      <!-- Range card -->
      <section class="stats-card-panel">
        <div class="stats-card-title">
          <Clock :size="13" class="stats-card-title-icon" />
          <span>{{ t('stats.rangeTitle') }}</span>
        </div>
        <div class="stats-chip-scroll">
          <button
            v-for="r in rangePresets"
            :key="r.key"
            class="stats-chip"
            :class="{ active: filter.range.rangeKey === r.key }"
            @click="selectRangePreset(r.key)"
          >
            {{ t(r.labelKey) }}
          </button>
          <button class="stats-chip" :class="{ active: filter.range.rangeKey === 'custom' }" @click="selectRangePreset('custom')">
            {{ t('stats.custom') }}
          </button>
          <template v-if="filter.range.rangeKey === 'custom'">
            <span class="stats-date-sep">·</span>
            <DateTimeField v-model="customStart" type="date" :label="t('picker.start')" class="stats-date-input" @change="applyCustomRange" />
            <span class="stats-date-sep">→</span>
            <DateTimeField v-model="customEnd" type="date" :label="t('picker.end')" class="stats-date-input" @change="applyCustomRange" />
          </template>
        </div>
      </section>

      <!-- Totals overview: reflects the time-range totals only — independent of
           the dimension filter below, so it sits above the filter card.
           While a query is in flight the cards are replaced by their skeleton:
           keeping the previous range's numbers on screen is what made a range
           switch look frozen — the controls had already changed, the numbers
           had not, and nothing said "still loading". -->
      <StatsSkeleton
        v-if="showSkeleton"
        :cards="visibleTotals.length || 4"
        :table-rows="0"
        :chart="false"
        :label="t('common.loading')"
      />
      <section v-else-if="totalsPresent" class="stats-card-panel">
        <div class="stats-card-title">
          <Gauge :size="13" class="stats-card-title-icon" />
          <span>{{ t('stats.summaryTitle') }}</span>
        </div>
        <div class="stats-summary" :class="{ 'is-stacked': summaryStacked }" ref="summaryEl">
          <div class="stats-donut-col">
            <div class="stats-donut-title" v-if="!overviewDrill">{{ t('stats.summaryInOut') }}</div>
            <div class="stats-donut-title" v-else>
              {{ t('stats.summaryInputCache') }}
              <button class="stats-donut-back" @click="overviewDrill = null">{{ t('stats.back') }}</button>
            </div>
            <UsageChart
              :option="overviewDrill === 'input' ? cacheDonutOption : overviewDonutOption"
              class="stats-donut"
              @chart-click="onOverviewSliceClick"
            />
          </div>
          <div class="stats-totals">
            <div v-for="card in visibleTotals" :key="card.metric" class="stats-total">
              <span class="stats-total-label">
                <component :is="metricIcon(card.metric)" :size="14" class="stats-total-icon" aria-hidden="true" />
                <span class="stats-total-label-text">{{ t(metricLabelKey(card.metric)) }}</span>
              </span>
              <span class="stats-total-value">{{ formatMetricCardValue(card.metric, card.value) }}</span>
            </div>
            <!-- Cache hit rate is an overview-only derived metric (it is not an
                 additive column) — shown here whenever the range has cache data. -->
            <div v-if="overviewCachePresent" class="stats-total">
              <span class="stats-total-label">
                <Percent :size="14" class="stats-total-icon" aria-hidden="true" />
                <span class="stats-total-label-text">{{ t('stats.colHitRate') }}</span>
              </span>
              <span class="stats-total-value">{{ overviewHitRateText }}</span>
            </div>
          </div>
        </div>
      </section>

      <!-- Filters card -->
      <section class="stats-card-panel">
        <div class="stats-card-title">
          <SlidersHorizontal :size="13" class="stats-card-title-icon" />
          <span>{{ t('stats.filterTitle') }}</span>
        </div>
        <div class="stats-filter-group">
          <!-- The caption moved into the pill (FilterSelect prints it), so the
               separate label span is gone for every dropdown in this card. -->
          <FilterSelect
            :model-value="filter.scope"
            :options="scopeOptions"
            :caption="t('stats.scopeTitle')"
            :all-label="t('stats.scopeAll')"
            all-value="all"
            :menu-width="240"
            @update:model-value="onScopeChange"
          />
        </div>
        <div class="stats-filter-group">
          <FilterSelect
            multiple
            :min-selected="1"
            :model-value="agentSelection"
            :options="agentOptions"
            :caption="t('stats.agentTitle')"
            :all-label="t('stats.agentAll')"
            :menu-width="240"
            searchable
            :search-placeholder="t('stats.agentSearchPlaceholder')"
            :no-match-label="t('stats.agentSearchNoMatch')"
            @change="onAgentsChange"
          />
        </div>
        <div class="stats-filter-group">
          <FilterSelect
            multiple
            :min-selected="1"
            :model-value="filter.dims"
            :options="dimOptions"
            :caption="t('stats.dimTitle')"
            :all-label="t('stats.dimAll')"
            :menu-width="240"
            @change="onDimsChange"
          />
        </div>
        <div class="stats-filter-group">
          <FilterSelect
            multiple
            :min-selected="1"
            :model-value="filter.metrics"
            :options="metricOptions"
            :caption="t('stats.metricTitle')"
            :all-label="t('stats.metricAll')"
            :menu-width="240"
            @change="onMetricsChange"
          />
        </div>
        <div class="stats-filter-group">
          <FilterSelect
            :model-value="filter.chartType"
            :options="chartTypeOptions"
            :caption="t('stats.chartTitle')"
            :all-label="t('stats.chartBar')"
            all-value="bar"
            :menu-width="240"
            @update:model-value="onChartTypeChange"
          />
        </div>
      </section>

      <!-- Error banner -->
      <div v-if="error" class="stats-error">{{ errorText }}</div>

      <!-- Loading: the range/filter cards above stay interactive (that is what
           the user just changed), everything below them becomes a skeleton of
           the table + chart so the panel never shows stale numbers under new
           controls. -->
      <StatsSkeleton
        v-if="showSkeleton"
        :cards="0"
        :table-rows="filter.chartType === 'trend' ? 0 : 5"
        :chart="true"
        :label="t('common.loading')"
      />

      <template v-else>
        <!-- Empty state -->
        <EmptyState
          v-if="!hasContent && !error"
          :icon="BarChart3"
          :title="t('stats.noData')"
          :desc="t('stats.noDataDesc')"
        />

        <template v-else-if="hasContent">
          <!-- Detail table (only in non-trend grouping; trend responses carry no rows) -->
          <section v-if="filteredRows.length > 0" class="stats-card-panel">
            <div class="stats-card-title">
              <Table :size="13" class="stats-card-title-icon" />
              <span>{{ t('stats.detailTitle') }}</span>
              <span class="stats-count-chip count-badge">{{ filteredRows.length }}</span>
            </div>
            <div class="stats-table-wrap">
              <table class="stats-table">
                <thead>
                  <tr>
                    <th v-for="d in filter.dims" :key="d" class="stats-th-dim">
                      {{ t(dimLabelKey(d)) }}
                    </th>
                    <th
                      v-for="m in filter.metrics"
                      :key="m"
                      class="stats-th-num"
                      :class="{ 'sorted': filter.sortBy === m }"
                      @click="sortByMetric(m)"
                    >
                      <span class="stats-th-inner">
                        {{ t(metricLabelKey(m)) }}
                        <span v-if="filter.sortBy === m" class="stats-sort-arrow">{{ filter.sortDesc ? '↓' : '↑' }}</span>
                      </span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(row, i) in filteredRows" :key="i">
                    <td v-for="d in filter.dims" :key="d" class="stats-td-dim">
                      {{ row.key[d] === EMPTY_GROUP_LABEL ? t('stats.emptyLabel') : (row.key[d] || t('stats.emptyLabel')) }}
                    </td>
                    <td v-for="m in filter.metrics" :key="m" class="stats-td-num">
                      {{ formatMetricCellValue(m, row) }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </section>

          <!-- Charts: one card per selected metric (bar/pie from rows, trend from trend) -->
          <section v-for="m in filter.metrics" :key="m" class="stats-card-panel stats-chart-panel">
            <div class="stats-card-title">
              <ChartPie :size="13" class="stats-card-title-icon" />
              <span>{{ t(metricLabelKey(m)) }}</span>
            </div>
            <UsageChart :option="chartOptionFor(m)" class="stats-chart" />
          </section>
        </template>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import DateTimeField from '@/components/common/DateTimeField.vue'
import { ref, computed, watch, onMounted, onBeforeUnmount, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { BarChart3, Clock, SlidersHorizontal, Gauge, Table, ChartPie, Sigma, ArrowDownToLine, ArrowUpFromLine, Database, Coins, CircleDollarSign, Percent, Timer } from 'lucide-vue-next'
import StatsSkeleton from '@/components/stats/StatsSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import type { MenuSelectOption, MenuSelectValue } from '@/components/common/MenuSelect.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import { useDelayedFlag } from '@/composables/useDelayedFlag'
import UsageChart from '@/components/stats/UsageChart.vue'
import {
  useUsageStats,
  USAGE_METRIC_IDS,
  dimsForScope,
  type UsageDimId,
  type UsageMetricId,
  type UsageChartType,
  type UsageRangeKey,
  type UsageScope,
} from '@/composables/useUsageStats'
import { store } from '@/stores/app'
import { useAgents } from '@/composables/useAgents'
import { designToCss, UI_SCALE_EVENT } from '@/utils/uiScale'
import {
  buildBarOption,
  buildPieOption,
  buildTrendOption,
  buildOverviewDonut,
  buildCacheDonut,
  formatMetricValue,
  rowValueOf,
  EMPTY_GROUP_LABEL,
} from '@/components/stats/statsChart'

const props = defineProps<{
  active: boolean
}>()

const { t } = useI18n()
const stats = useUsageStats()
const filter = stats.filter
const { visibleTotals, tableRows, loading, error } = stats

// Skeleton gate. A range/filter query is a local SQLite aggregate that often
// answers in tens of milliseconds; swapping the whole panel for grey blocks on
// every chip click would flash. Waiting one beat means only a genuinely slow
// load shows the skeleton — which is exactly the case the user was staring at
// before (controls changed, numbers stale, nothing saying "loading").
const showSkeleton = useDelayedFlag(loading)

const rangePresets: { key: UsageRangeKey; labelKey: string }[] = [
  { key: '24h', labelKey: 'stats.range24h' },
  { key: '7d', labelKey: 'stats.range7d' },
  { key: '30d', labelKey: 'stats.range30d' },
]

// Filter dropdowns. Option labels go through `t()` inside a computed so a
// language switch re-renders them (a plain array would freeze the labels).
const scopeOptions = computed<MenuSelectOption[]>(() => [
  { value: 'project', label: t('stats.scopeProject') },
  { value: 'all', label: t('stats.scopeAll') },
])

// Dims depend on the scope: `project` only makes sense when aggregating every
// project (in a single-project query it is a constant column).
const dimOptions = computed<MenuSelectOption[]>(() =>
  dimsForScope(filter.value.scope).map(id => ({ value: id, label: t(dimLabelKey(id)) })),
)
const metricOptions = computed<MenuSelectOption[]>(() =>
  USAGE_METRIC_IDS.map(id => ({ value: id, label: t(metricLabelKey(id)) })),
)
const chartTypeOptions = computed<MenuSelectOption[]>(() => [
  { value: 'bar', label: t('stats.chartBar') },
  { value: 'pie', label: t('stats.chartPie') },
  { value: 'trend', label: t('stats.chartTrend') },
])

const customStart = ref<string>('')
const customEnd = ref<string>('')

// --- Agent filter ---
// Empty `filter.agents` means every agent; the dropdown represents that as a
// sentinel row so the control always has a checked option (MenuSelect cannot
// render an empty multi-selection, and `min-selected=1` then only locks the
// last checked row instead of letting a click be silently ignored). Agent ids
// are never empty strings, so the sentinel cannot collide with a real agent.
const ALL_AGENTS = ''
const { agents, loadAgents } = useAgents()

const agentOptions = computed<MenuSelectOption[]>(() => [
  { value: ALL_AGENTS, label: t('stats.agentAll') },
  ...agents.value.map(a => ({ value: a.id, label: a.name || a.id })),
])

const agentSelection = computed<string[]>(() =>
  filter.value.agents.length > 0 ? filter.value.agents : [ALL_AGENTS],
)

/**
 * Map the dropdown's raw selection onto the filter.
 *
 * Two transitions are not a plain copy of the checked rows:
 * - ticking a concrete agent while 全部 is checked means "only that agent" —
 *   the sentinel is dropped, otherwise the filter would still read as "all";
 * - ticking 全部 from a concrete selection clears the filter (empty = all),
 *   which the sentinel row alone cannot express.
 */
function onAgentsChange(value: MenuSelectValue) {
  const next = (Array.isArray(value) ? value : [value]).map(String)
  const hadAll = filter.value.agents.length === 0
  if (next.includes(ALL_AGENTS) && !hadAll) {
    stats.setAgents([])
    return
  }
  stats.setAgents(next.filter(v => v !== ALL_AGENTS))
}

// Theme tick — bumped on every clawbench-theme-change so the chart options
// (built from CSS variables via resolveStatsPalette) are recomputed and pushed
// to UsageChart as a fresh `option` prop. Without this the palette captured at
// build time would stay on the previous theme until a filter/data change.
const themeTick = ref(0)

// Viewport tick — bumped on window resize so options are rebuilt when crossing
// the narrow/mobile boundary (value-axis tick text is hidden on mobile).
const viewportTick = ref(0)

// Stacked overview layout: when the panel is too narrow to fit the donut
// beside the value cards, switch to a vertical (top-to-bottom) arrangement.
// The panel root always exists (unlike the v-if summary section), so it is the
// observed element; its content width is the summary's max width minus padding.
const panelEl = ref<HTMLElement | null>(null)
const summaryStacked = ref(false)
let panelResizeObserver: ResizeObserver | null = null

/**
 * Width below which the overview stacks, in DESIGN px.
 *
 * `clientWidth` is CSS px, so the threshold has to be converted at the current
 * scale: at 200% this is 920 CSS px, not 460. Comparing against the raw 460
 * kept the donut beside the value cards long after they no longer fit, and the
 * row overflowed its card.
 */
const SUMMARY_STACK_MIN_DESIGN_WIDTH = 460

function updateSummaryStacked() {
  summaryStacked.value =
    !!panelEl.value && panelEl.value.clientWidth < designToCss(SUMMARY_STACK_MIN_DESIGN_WIDTH)
}

function onThemeChange() {
  themeTick.value++
}
function onWindowResize() {
  viewportTick.value++
  updateSummaryStacked()
}
/**
 * Re-evaluate on a scale change.
 *
 * Not covered by `resize` or the ResizeObserver: rem scaling grows every box
 * but leaves the viewport alone, and this panel's width is a percentage of that
 * unchanged viewport — so its `clientWidth` in CSS px stays the same while the
 * design-px room shrinks. Only the explicit event catches it.
 */
function onUiScaleChange() {
  updateSummaryStacked()
}

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  window.addEventListener('resize', onWindowResize)
  window.addEventListener(UI_SCALE_EVENT, onUiScaleChange)
  if (panelEl.value && typeof ResizeObserver !== 'undefined') {
    panelResizeObserver = new ResizeObserver(() => updateSummaryStacked())
    panelResizeObserver.observe(panelEl.value)
  }
  updateSummaryStacked()
})

onBeforeUnmount(() => {
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  window.removeEventListener('resize', onWindowResize)
  window.removeEventListener(UI_SCALE_EVENT, onUiScaleChange)
  if (panelResizeObserver) {
    panelResizeObserver.disconnect()
    panelResizeObserver = null
  }
})

function dimLabelKey(d: UsageDimId): string {
  switch (d) {
    case 'model': return 'stats.dimModel'
    case 'backend': return 'stats.dimBackend'
    case 'agent': return 'stats.dimAgent'
    case 'project': return 'stats.dimProject'
  }
}
function metricLabelKey(m: UsageMetricId): string {
  switch (m) {
    case 'input': return 'stats.colInput'
    case 'output': return 'stats.colOutput'
    case 'total': return 'stats.colTotal'
    case 'cacheHit': return 'stats.colCacheHit'
    case 'credit': return 'stats.colCredit'
    case 'cost': return 'stats.colCost'
    case 'duration': return 'stats.colDuration'
  }
}

// Overview-card icons: each metric gets a shape that reads on its own (total =
// aggregate, input/output = direction of the token flow, cache = stored data,
// credit = coin, cost = currency, duration = clock). Shape over hue, since
// several themes share the same accent colour.
const METRIC_ICONS: Record<UsageMetricId, Component> = {
  total: Sigma,
  input: ArrowDownToLine,
  output: ArrowUpFromLine,
  cacheHit: Database,
  credit: Coins,
  cost: CircleDollarSign,
  duration: Timer,
}
function metricIcon(m: UsageMetricId): Component {
  return METRIC_ICONS[m]
}

// --- Range ---
function selectRangePreset(key: UsageRangeKey) {
  if (key === 'custom') {
    filter.value.range.rangeKey = 'custom'
    // Initialize date inputs to sensible defaults if unset.
    if (!customStart.value || !customEnd.value) {
      const end = new Date()
      const start = new Date()
      start.setDate(start.getDate() - 6)
      customStart.value = toDateInput(start)
      customEnd.value = toDateInput(end)
    }
    stats.setRange({ rangeKey: 'custom', customStart: customStart.value, customEnd: customEnd.value })
  } else {
    stats.setRange({ rangeKey: key })
  }
}

function applyCustomRange() {
  if (!customStart.value || !customEnd.value) return
  if (customStart.value > customEnd.value) return
  stats.setRange({ rangeKey: 'custom', customStart: customStart.value, customEnd: customEnd.value })
}

function toDateInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// --- Filter dropdowns ---
// The handlers accept the dropdown's generic value and narrow it: every option
// in the corresponding list carries the matching literal id, so the cast cannot
// produce an out-of-domain value.
function onScopeChange(value: MenuSelectValue) {
  stats.setScope(value as UsageScope)
}

function onDimsChange(value: MenuSelectValue) {
  stats.setDims(value as UsageDimId[])
}

function onMetricsChange(value: MenuSelectValue) {
  stats.setMetrics(value as UsageMetricId[])
}

function onChartTypeChange(value: MenuSelectValue) {
  stats.setChartType(value as UsageChartType)
}

function sortByMetric(m: UsageMetricId) {
  stats.setSort(m)
}

// --- Cells / cards ---
function formatMetricCardValue(m: UsageMetricId, value: number): string {
  return formatMetricValue(m, value)
}

function formatMetricCellValue(m: UsageMetricId, row: UsageRowLike): string {
  return formatMetricValue(m, rowValueOf(row as never, m))
}

// --- Chart option building ---
type UsageRowLike = { key: Partial<Record<UsageDimId, string>>; input: number; output: number; total: number; cacheHit: number; cacheMiss: number; credit: number; costUsd: number; durationMs: number }

function chartOptionFor(m: UsageMetricId) {
  // Read themeTick (palette rebuild on theme change) and viewportTick (axis
  // label visibility when crossing the mobile/desktop boundary) so the option
  // is rebuilt when either changes.
  void themeTick.value
  void viewportTick.value
  const dims = filter.value.dims
  const rows = filteredRows.value
  const labelOf = (r: { key: Partial<Record<UsageDimId, string>> }): string =>
    dims.map(d => r.key[d] ?? '').filter(Boolean).join(' × ') || t('stats.emptyLabel')
  const categories = rows.map(r => labelOf(r))
  if (filter.value.chartType === 'pie') {
    const values = rows.map(r => rowValueOf(r, m))
    return buildPieOption(categories, values, m, t(metricLabelKey(m)))
  }
  if (filter.value.chartType === 'trend') {
    const trend = rawTrend.value
    if (!trend.length) {
      return buildTrendOption([], [], m)
    }
    const days = [...new Set(trend.map(r => r.day).filter(Boolean))] as string[]
    const labels = [...new Set(trend.map(r => labelOf(r)))]
    const series = labels.map(label => ({
      label,
      values: days.map(day => {
        const row = trend.find(r => r.day === day && labelOf(r) === label)
        return row ? rowValueOf(row, m) : 0
      }),
    }))
    return buildTrendOption(days, series, m)
  }
  // bar
  const values = rows.map(r => rowValueOf(r, m))
  return buildBarOption(categories, values, m)
}

const rawTrend = computed(() => stats.raw.value?.trend ?? [])

// Rows whose every selected metric value is zero add no information and only
// waste space in the table/charts — drop them.
const filteredRows = computed(() => {
  const ms = filter.value.metrics
  return tableRows.value.filter(r => ms.some(m => rowValueOf(r, m) !== 0))
})

// The overview donut / cards render from the range totals regardless of row
// grouping; "has content" = any totals present OR rows OR trend data.
const totals = computed(() => stats.raw.value?.totals ?? null)
// credit is part of the presence check: a range whose only usage is
// credit-bearing CodeBuddy turns (no tokens recorded, e.g. a failed turn that
// still billed) would otherwise render the whole overview as "no data".
// durationMs joins it for the same reason — a range can carry recorded runtime
// with no tokens at all (a turn that was cancelled after the agent ran).
const totalsPresent = computed(() => {
  const t = totals.value
  if (!t) return false
  return t.input > 0 || t.output > 0 || t.total > 0 || t.cacheHit > 0 || t.cacheMiss > 0 || t.credit > 0 || t.costUsd > 0 || t.durationMs > 0
})
const hasContent = computed(() => totalsPresent.value || filteredRows.value.length > 0 || rawTrend.value.length > 0)

// Overview donut: input vs output share of the range totals. Clicking the
// input slice drills into that input's cache composition (hit vs miss).
const overviewDrill = ref<null | 'input'>(null)

// Cache hit rate, shown as an overview-only derived card (it is not an
// additive metric column). Present whenever the range totals carry cache data.
const overviewCachePresent = computed(() => {
  const t0 = totals.value
  return !!t0 && t0.cacheHit + t0.cacheMiss > 0
})
// Denominator = the FULL prompt (input), matching the agent's own accounting
// (`cacheReadInputTokens / inputTokens`). `input` already includes both the
// cached and the cache-write portions, so dividing by (hit + miss) alone would
// omit the write side and report a systematically higher rate. Fall back to
// hit+miss when a range's input does not cover its split (older rows).
const overviewHitRateText = computed(() => {
  const t0 = totals.value
  if (!t0) return '—'
  const split = t0.cacheHit + t0.cacheMiss
  if (split <= 0) return '—'
  const denominator = t0.input >= split ? t0.input : split
  return `${((t0.cacheHit / denominator) * 100).toFixed(1)}%`
})

const overviewDonutOption = computed(() => {
  void themeTick.value
  const tt = totals.value
  return buildOverviewDonut(
    tt?.input ?? 0,
    tt?.output ?? 0,
    t('stats.colInput'),
    t('stats.colOutput'),
  )
})
const cacheDonutOption = computed(() => {
  void themeTick.value
  const tt = totals.value
  return buildCacheDonut(
    tt?.cacheHit ?? 0,
    tt?.cacheMiss ?? 0,
    t('stats.cacheHitShort'),
    t('stats.cacheMissShort'),
    // The center must read the same input total as the overview card, not the
    // hit+miss sum (which drifts when a row has input but no cache split).
    tt?.input ?? 0,
  )
})
function onOverviewSliceClick(params: Record<string, unknown>) {
  // ECharts pie click params: name is the slice's legend label. Only drill when
  // a series slice (not the legend) is clicked.
  if (overviewDrill.value !== null) return // already drilled
  if (params.componentType && params.componentType !== 'series') return
  if (params.name === t('stats.colInput')) {
    overviewDrill.value = 'input'
  }
}

const errorText = computed(() => {
  if (!error.value) return ''
  // The server sends a localized message in Error.message plus a msgKey as a
  // discriminator. The msgKey only exists in the backend locale YAML, so
  // prefer the already-localized message text.
  if (error.value.message) return error.value.message
  return error.value.status ? `${t('stats.loadFailed')} (${error.value.status})` : t('stats.loadFailed')
})

// --- Load triggers ---
let projectRoot = store.state.projectRoot
watch(() => store.state.projectRoot, (p) => {
  if (p !== projectRoot && props.active) {
    projectRoot = p
    // A project switch clears the shared agent list (resetAgents), so the
    // filter options must be refetched along with the numbers.
    void loadAgents()
    void stats.loadStats()
  }
})

watch(() => props.active, (nowActive, was) => {
  if (nowActive && !was) {
    void loadAgents()
    void stats.loadStats()
  }
})

onMounted(() => {
  // TabPanel mounts this component the first time the stats tab is opened — at
  // that point props.active is already true, so the props.active watch never
  // fires. Fetch on mount so the very first open always loads data.
  if (props.active) {
    void loadAgents()
    void stats.loadStats()
  }
})
</script>

<style scoped>
.usage-stats-panel {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--bg-primary, #fff);
}

/* ── Body scrolls under the host's stats-tab bar ── */
.stats-body {
  flex: 1;
  overflow-y: auto;
  padding: var(--panel-body-pad, var(--space-5, 10px));
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

/* ── Outlined grouping card (aligns with overview-card) ── */
.stats-card-panel {
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-md);
  padding: var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.stats-card-title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  margin: 0;
}
.stats-card-title-icon {
  color: var(--text-secondary);
  flex-shrink: 0;
}
.stats-count-chip {
  margin-left: auto;
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
}

/* ── Chips / toggles ──
   The range card still uses chips; the filter card uses dropdowns (one per
   row) so seven numeric columns no longer stretch the row.
   One row per filter, each pill sized to its content: the caption now lives
   INSIDE the pill, so there is no separate label column to keep aligned and
   no fixed trigger width to stop the control from resizing. */
.stats-filter-group {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}
.stats-chip-scroll {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
  min-width: 0;
  flex: 1;
}
.stats-chip {
  flex-shrink: 0;
  border: 1px solid var(--border-color);
  background: var(--bg-elevated, var(--bg-primary));
  color: var(--text-secondary);
  border-radius: var(--radius-full);
  padding: calc(3 * var(--dp)) calc(11 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: calc(18 * var(--dp));
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base), border-color var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}
@media (hover: hover) {
  .stats-chip:hover {
    border-color: var(--accent-color);
    color: var(--text-primary);
  }
}
.stats-chip.active {
  background: var(--accent-color, #4f8cff);
  border-color: var(--accent-color, #4f8cff);
  color: #fff;
}
:deep(.stats-date-input) {
  flex-shrink: 0;
  background: var(--bg-elevated, var(--bg-primary));
  color: var(--text-primary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm, 6px);
  padding: var(--space-1) var(--space-3);
  font-size: var(--font-size-sm);
}
.stats-date-sep {
  flex-shrink: 0;
  color: var(--text-muted);
}

/* ── Totals overview ── */
.stats-summary {
  display: flex;
  align-items: stretch;
  gap: var(--space-6);
  min-width: 0;
}
/* Narrow container: stack vertically — donut on top (full width), value cards
   below. */
.stats-summary.is-stacked {
  flex-direction: column;
}
.stats-donut-col {
  flex: 0 0 calc(190 * var(--dp));
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}
.stats-summary.is-stacked .stats-donut-col {
  flex: none;
  width: 100%;
}
.stats-summary.is-stacked .stats-donut {
  height: calc(200 * var(--dp));
}
.stats-summary.is-stacked .stats-totals {
  flex: none;
  width: 100%;
}
.stats-donut-title {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  min-height: calc(20 * var(--dp));
}
.stats-donut-back {
  border: none;
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  border-radius: var(--radius-md);
  padding: 0 var(--space-4);
  font-size: var(--font-size-xs);
  line-height: calc(18 * var(--dp));
  cursor: pointer;
  flex-shrink: 0;
}
.stats-donut {
  width: 100%;
  height: calc(170 * var(--dp));
}
.stats-totals {
  flex: 1;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(110 * var(--dp)), 1fr));
  gap: var(--space-4);
  min-width: 0;
  align-content: start;
}
.stats-total {
  background: var(--bg-elevated, var(--bg-primary));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  padding: var(--space-4) var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}
.stats-total-label {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
}
.stats-total-label-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.stats-total-icon {
  flex-shrink: 0;
  color: var(--text-muted);
}
.stats-total-value {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  font-variant-numeric: tabular-nums;
  word-break: break-all;
}

/* ── Error / loading / empty ── */
.stats-error {
  padding: calc(9 * var(--dp)) var(--space-6);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--color-red, #ef4444) 30%, transparent);
  color: var(--color-red, #ef4444);
  font-size: var(--font-size-md);
}
/* ── Detail table ── */
.stats-table-wrap {
  overflow-x: auto;
  margin: 0 calc(-10 * var(--dp));
  padding: 0 var(--space-5);
}
.stats-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--font-size-sm);
}
.stats-table th,
.stats-table td {
  padding: calc(7 * var(--dp)) var(--space-4);
  border-bottom: 1px solid var(--border-color);
  text-align: right;
  white-space: nowrap;
}
.stats-table .stats-th-dim,
.stats-table .stats-td-dim {
  text-align: left;
}
.stats-table th {
  color: var(--text-secondary);
  font-weight: var(--font-weight-medium);
  background: var(--bg-secondary, var(--bg-primary));
  cursor: pointer;
  user-select: none;
}
.stats-table tbody tr:last-child td {
  border-bottom: none;
}
@media (hover: hover) {
  .stats-table tbody tr:hover td {
    background: color-mix(in srgb, var(--bg-tertiary) 55%, transparent);
  }
}
.stats-th-inner {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
}
.stats-sort-arrow {
  font-size: var(--font-size-xs);
}
.stats-th-num.sorted {
  color: var(--accent-color, #4f8cff);
}
.stats-td-num {
  color: var(--text-primary);
  font-variant-numeric: tabular-nums;
}

/* ── Charts ── */
.stats-chart-panel {
  background: var(--bg-primary);
}
.stats-chart {
  width: 100%;
  height: calc(260 * var(--dp));
}
</style>
