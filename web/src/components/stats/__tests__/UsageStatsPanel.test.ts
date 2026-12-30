import { afterEach, describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

// --- Mocks ---
const mockApiGet = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
}))
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))
// The agent filter reads the shared agent list. Mock it so the panel does not
// fire a second request (which would also make "last apiGet call" assertions
// race between /api/agents and /api/usage/stats).
const mockAgents = vi.hoisted(() => ({
  value: [
    { id: 'agent-a', name: '专家 A', backend: 'claude' },
    { id: 'agent-b', name: '专家 B', backend: 'codebuddy' },
  ],
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ agents: mockAgents, loadAgents: vi.fn() }),
}))
vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => ({
    setOption: vi.fn(),
    resize: vi.fn(),
    dispose: vi.fn(),
  })),
}))
vi.mock('echarts/charts', () => ({ BarChart: {}, PieChart: {}, LineChart: {} }))
vi.mock('echarts/components', () => ({ GridComponent: {}, TooltipComponent: {}, LegendComponent: {}, TitleComponent: {}, DataZoomComponent: {}, GraphicComponent: {} }))
vi.mock('echarts/renderers', () => ({ CanvasRenderer: {} }))

import UsageStatsPanel from '@/components/stats/UsageStatsPanel.vue'
import { useUsageStats } from '@/composables/useUsageStats'
import { formatSpanDuration } from '@/utils/format'
import { applyUIScale, UI_SCALE_EVENT } from '@/utils/uiScale'

const zhMessages = {
  nav: { stats: '数据统计', refresh: '刷新' },
  stats: {
    range24h: '近 24 小时',
    range7d: '近 7 天',
    range30d: '近 30 天',
    custom: '自定义',
    rangeTitle: '时间范围',
    filterTitle: '统计条件',
    summaryTitle: '用量总览',
    summaryInOut: '输入 vs 输出',
    summaryInputCache: '输入构成 — 缓存命中 / 未命中',
    back: '返回',
    onlyOneSide: '仅单侧有用量',
    cacheHitShort: '缓存命中',
    cacheMissShort: '缓存未命中',
    detailTitle: '维度明细',
    scopeTitle: '统计范围',
    scopeProject: '当前项目',
    scopeAll: '所有项目',
    agentTitle: '专家',
    agentAll: '全部专家',
    agentSearchPlaceholder: '搜索专家名称…',
    agentSearchNoMatch: '没有匹配的专家',
    dimTitle: '分组方式',
    dimModel: '模型',
    dimBackend: 'AI 后端',
    dimAgent: '专家',
    dimProject: '项目',
    metricTitle: '数值列',
    colInput: '输入 Tokens',
    colOutput: '输出 Tokens',
    colTotal: '总 Tokens',
    colCacheHit: '缓存命中 Tokens',
    colHitRate: '缓存命中率',
    colCredit: 'Credit',
    colCost: '费用 (USD)',
    colDuration: 'AI 工作时长',
    chartTitle: '图表类型',
    chartBar: '直方图',
    chartPie: '饼图',
    chartTrend: '时间趋势',
    emptyLabel: '未标注',
    unknown: '未知',
    noData: '所选时间段内暂无用量数据',
    noDataDesc: '换个时间段或筛选条件试试。',
    loadFailed: '统计加载失败',
  },
  common: { loading: '加载中' },
}

function makeI18n() {
  return createI18n({
    legacy: false,
    locale: 'zh',
    messages: { zh: zhMessages },
  })
}

function mockResponse(partial: Record<string, unknown>) {
  return {
    totals: { input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: 0, messageCnt: 0 },
    rows: [],
    ...partial,
  }
}

// Records every option prop pushed to a UsageChart stub so tests can assert a
// chart rebuild (e.g. on theme change) happened without needing echarts DOM.
const chartOptions: unknown[] = []
let currentChartProps: Record<string, unknown> | null = null

async function mountPanel() {
  chartOptions.length = 0
  currentChartProps = null
  // Full mount (not shallow): the filter rows are real MenuSelect dropdowns and
  // the tests drive them the way a user does — open the menu, click a row.
  // Teleport is stubbed so the popup renders in place and stays queryable.
  const wrapper = mount(UsageStatsPanel, {
    props: { active: true },
    global: {
      plugins: [makeI18n()],
      stubs: {
        Teleport: { template: '<div><slot /></div>' },
        RefreshButton: { template: '<button class="refresh-btn" @click="$emit(\'click\')" />' },
        StatsSkeleton: {
          name: 'StatsSkeleton',
          template: '<div class="skeleton-stub" />',
          props: ['cards', 'tableRows', 'chart', 'label'],
        },
        UsageChart: {
          name: 'UsageChart',
          template: '<div class="usage-chart-stub" />',
          props: ['option'],
          emits: ['chart-click'],
          watch: {
            option: {
              handler(v: unknown) { chartOptions.push(v) },
              immediate: true,
            },
          },
          setup(props: Record<string, unknown>) { currentChartProps = props },
        },
      },
    },
  })
  await nextTick()
  await flushPromises()
  await nextTick()
  return wrapper
}

/** Poll until `cond` holds (reactive updates may need a couple of ticks). */
async function waitFor(cond: () => boolean, timeoutMs = 3000): Promise<void> {
  await vi.waitFor(() => {
    expect(cond(), 'waitFor timed out').toBe(true)
  }, { timeout: timeoutMs })
}

describe('UsageStatsPanel', () => {
  beforeEach(async () => {
    vi.clearAllMocks()
    // Reset the shared composable state to defaults so stale raw/error from a
    // previous test never leaks into the next mount.
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const stats = useUsageStats()
    await stats.resetStatsFilter()
    await flushPromises()
    mockApiGet.mockReset()
  })

  it('fetches on mount when active', async () => {
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    await mountPanel()
    expect(mockApiGet).toHaveBeenCalled()
  })

  it('shows noData when rows are empty', async () => {
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const wrapper = await mountPanel()
    expect(wrapper.text()).toContain('所选时间段内暂无用量数据')
  })

  it('shows the overview when the only usage is credit', async () => {
    // A range whose CodeBuddy turns recorded credit but no tokens (a failed
    // turn that still billed) is not "no data": the credit card must render.
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 12.5, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 12.5, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    expect(wrapper.text()).not.toContain('所选时间段内暂无用量数据')
    expect(wrapper.text()).toContain('Credit')
  })

  it('rebuilds the chart option when the theme changes', async () => {
    // Charts read their palette from CSS variables at option-build time, so a
    // theme switch must recompute and re-push the option (themeTick bump).
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 5, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 5, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    await mountPanel()
    expect(chartOptions.length).toBeGreaterThan(0)
    const optionsBefore = chartOptions.length

    window.dispatchEvent(new CustomEvent('clawbench-theme-change', { detail: 'dark' }))
    await nextTick()

    // The option prop must be rebuilt (new object pushed to the chart) with the
    // new theme's palette.
    expect(chartOptions.length).toBeGreaterThan(optionsBefore)
  })

  it('renders overview cards: additive metrics + cache hit tokens + hit rate', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 100, output: 0, total: 100, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0.05, durationMs: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 100, output: 0, total: 100, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0.05, durationMs: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    const cards = wrapper.findAll('.stats-total')
    const labels = cards.map(c => c.find('.stats-total-label')?.text() ?? '')
    const cardText = cards.map(c => c.text()).join(' | ')
    // Cache hit tokens are an overview card; the hit-rate percentage is a
    // derived card; cacheMiss itself is not a standalone card.
    expect(labels).toContain('缓存命中 Tokens')
    expect(labels).toContain('缓存命中率')
    expect(labels).not.toContain('缓存未命中')
    expect(cardText).toContain('输入 Tokens')
    expect(cardText).toContain('总 Tokens')
    expect(cardText).toContain('费用 (USD)')
    // hit 80 / FULL prompt 100 — NOT hit/(hit+miss), which would also read
    // 80.0% here by coincidence; the denominator case below pins the difference.
    expect(cardText).toContain('80.0%') // cache hit rate
    expect(cardText).not.toContain('输出 Tokens') // zero → hidden
    expect(cardText).not.toContain('Credit') // zero → hidden
    expect(cardText).not.toContain('AI 工作时长') // zero → hidden
  })

  it('shows the AI work-time card in the accumulated-span format', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: 5_400_000, messageCnt: 12 },
      rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: 5_400_000, messageCnt: 12 }],
    }))
    const wrapper = await mountPanel()
    const cards = wrapper.findAll('.stats-total')
    const workTime = cards.find(c => (c.find('.stats-total-label')?.text() ?? '').includes('AI 工作时长'))
    expect(workTime, 'work time must have its own overview card').toBeTruthy()
    const shown = workTime!.find('.stats-total-value').text()
    // 5.4M ms = 1.5 hours, rendered by the span formatter (unit word + one
    // decimal). Asserting equality with the formatter pins the wiring; the
    // scale itself is pinned in format.test.ts with an explicit locale.
    expect(shown).toBe(formatSpanDuration(5_400_000))
    // Not the compact single-turn form ("1.5h") and not a token compaction
    // ("5.4M") — either would mean the card is using the wrong formatter.
    expect(shown).not.toBe('1.5h')
    expect(shown).not.toBe('5.4M')
  })

  it('rolls a multi-day work time up into days', async () => {
    const month = 30 * 24 * 3600 * 1000
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: month, messageCnt: 400 },
      rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: month, messageCnt: 400 }],
    }))
    const wrapper = await mountPanel()
    const card = wrapper.findAll('.stats-total')
      .find(c => (c.find('.stats-total-label')?.text() ?? '').includes('AI 工作时长'))
    const shown = card!.find('.stats-total-value').text()
    expect(shown).toBe(formatSpanDuration(month))
    // 720 hours must never render as "720.0 小时" — a day tier is the whole
    // point of the span formatter.
    expect(shown).not.toContain('720')
  })

  it('treats a range whose only data is work time as non-empty', async () => {
    // A cancelled turn can record runtime with no tokens at all; showing "no
    // data" while the work-time card has a number would contradict itself.
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: 90_000, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, durationMs: 90_000, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    expect(wrapper.text()).not.toContain('所选时间段内暂无用量数据')
    expect(wrapper.text()).toContain('AI 工作时长')
  })

  it('gives every overview card its own icon', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 100, output: 50, total: 150, cacheHit: 80, cacheMiss: 20, credit: 3, costUsd: 0.05, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 100, output: 50, total: 150, cacheHit: 80, cacheMiss: 20, credit: 3, costUsd: 0.05, messageCnt: 1 }],
    }))
    // Full mount (not shallow): the cards render `<component :is>` lucide
    // icons, which shallowMount replaces with indistinguishable stubs.
    const wrapper = mount(UsageStatsPanel, {
      props: { active: true },
      global: {
        plugins: [makeI18n()],
        stubs: { UsageChart: { template: '<div class="usage-chart-stub" />' }, LoadingIndicator: true },
      },
    })
    await nextTick()
    await flushPromises()
    await nextTick()

    const cards = wrapper.findAll('.stats-total')
    expect(cards.length).toBe(7) // total/input/output/cacheHit/credit/cost + hit rate
    const icons = cards.map(c => c.find('.stats-total-icon'))
    expect(icons.every(i => i.exists())).toBe(true)
    // Distinct glyph per card — no two metrics share the same icon.
    const glyphs = icons.map(i => i.classes().find(cls => cls.startsWith('lucide-') && cls.endsWith('-icon')))
    expect(glyphs.every(Boolean)).toBe(true)
    expect(new Set(glyphs).size).toBe(glyphs.length)
    // Decorative: the icon is aria-hidden and kept out of the label text.
    expect(icons[0].attributes('aria-hidden')).toBe('true')
    expect(cards[0].find('.stats-total-label-text').text()).toBe('总 Tokens')
    wrapper.unmount()
  })

  it('computes the overview hit rate over the full prompt, not hit+miss', async () => {
    // hit 800, miss 100, write 100 → prompt = 1000. The agent's own formula
    // (cacheRead / prompt) gives 80%; dividing by hit+miss alone would give
    // 88.9% and overstate every CodeBuddy range.
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 1000, output: 0, total: 1000, cacheHit: 800, cacheMiss: 100, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 1000, output: 0, total: 1000, cacheHit: 800, cacheMiss: 100, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    const cardText = wrapper.findAll('.stats-total').map(c => c.text()).join(' | ')
    expect(cardText).toContain('80.0%')
    expect(cardText).not.toContain('88.9%')
  })

  it('falls back to hit+miss when the range input does not cover the split', async () => {
    // Pre-migration rows: input only counts the uncached remainder.
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 100, output: 0, total: 100, cacheHit: 300, cacheMiss: 100, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 100, output: 0, total: 100, cacheHit: 300, cacheMiss: 100, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    const cardText = wrapper.findAll('.stats-total').map(c => c.text()).join(' | ')
    expect(cardText).toContain('75.0%') // 300 / (300 + 100)
  })

  it('renders a data table with dim columns and selected metric columns', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 5, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm-4.6', agent: 'CodeBuddy' }, input: 0, output: 0, total: 5, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    // Select both model + agent dims so both keys become table columns.
    const stats = useUsageStats()
    stats.setDims(['model', 'agent'])
    await flushPromises()
    const wrapper = await mountPanel()
    const text = wrapper.text()
    expect(text).toContain('glm-4.6')
    expect(text).toContain('CodeBuddy')
    expect(text).toContain('5')
    // Wait out the debounced reload scheduled by setDims so no timer leaks.
    await vi.waitFor(() => {
      expect(mockApiGet).toHaveBeenCalled()
    })
  })

  it('defaults to a single selected metric column (total)', () => {
    // Default filter asserted through the composable singleton state.
    const stats = useUsageStats()
    expect(stats.filter.value.metrics).toEqual(['total'])
    expect(stats.filter.value.dims).toEqual(['model'])
    expect(stats.filter.value.agents).toEqual([])
    expect(stats.filter.value.chartType).toBe('bar')
  })

  it('displays the server message when api fails', async () => {
    mockApiGet.mockRejectedValue({ message: '服务器开小差了', status: 500 })
    const wrapper = await mountPanel()
    expect(wrapper.text()).toContain('服务器开小差了')
  })

  it('renders charts (not the empty state) for a trend response', async () => {
    // Trend requests return rows:[] plus trend:[day×dim series].
    const stats = useUsageStats()
    stats.setChartType('trend')
    await flushPromises()
    mockApiGet.mockResolvedValue(mockResponse({
      rows: [],
      trend: [
        { day: '2026-09-01', key: { model: 'glm' }, input: 0, output: 0, total: 10, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
        { day: '2026-09-02', key: { model: 'glm' }, input: 0, output: 0, total: 20, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
      ],
    }))
    const wrapper = await mountPanel()
    // The chart type change schedules a debounced reload (300ms); wait for the
    // chart to actually render rather than sleeping past the debounce.
    await vi.waitFor(() => {
      expect(wrapper.findAll('.usage-chart-stub').length).toBeGreaterThan(0)
    })
    const text = wrapper.text()
    expect(text).not.toContain('所选时间段内暂无用量数据')
  })

  it('renders a scope selector and hides the project dim in project scope', async () => {
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const wrapper = await mountPanel()
    const groups = wrapper.findAll('.stats-filter-group')
    // Five filter rows, each a dropdown (no chip list any more):
    // scope / agent / dims / metrics / chart.
    expect(groups).toHaveLength(5)
    expect(wrapper.findAll('.stats-chip').map(c => c.text())).not.toContain('当前项目')

    // The scope trigger shows the current selection and opens both scopes.
    const scopeTrigger = groups[0].find('.menu-select')
    expect(scopeTrigger.text()).toContain('当前项目')
    await scopeTrigger.trigger('click')
    const scopeLabels = wrapper.findAll('.menu-select-item').map(i => i.text())
    expect(scopeLabels).toContain('当前项目')
    expect(scopeLabels).toContain('所有项目')

    // In project scope the `项目` dim must not be offered. Assert the exact
    // option label, not a substring — "所有项目" contains "项目".
    await groups[2].find('.menu-select').trigger('click')
    const dimLabels = wrapper.findAll('.menu-select-item').map(i => i.text())
    expect(dimLabels).toContain('模型')
    expect(dimLabels).not.toContain('项目')
  })

  it('filters by one or more agents and clears back to all agents', async () => {
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const wrapper = await mountPanel()
    mockApiGet.mockClear()

    const trigger = wrapper.findAll('.stats-filter-group')[1].find('.menu-select')
    // Default state is "all agents", shown as a checked sentinel row.
    expect(trigger.text()).toContain('全部专家')

    const lastURL = (): URLSearchParams => {
      const url = mockApiGet.mock.calls[mockApiGet.mock.calls.length - 1][0] as string
      return new URLSearchParams(url.split('?')[1])
    }

    await trigger.trigger('click')
    const rowLabels = wrapper.findAll('.menu-select-item').map(i => i.text())
    expect(rowLabels).toEqual(expect.arrayContaining(['全部专家', '专家 A', '专家 B']))

    // Picking a concrete agent replaces the "all" sentinel.
    await wrapper.findAll('.menu-select-item').find(i => i.text() === '专家 A')!.trigger('click')
    await flushPromises()
    expect(lastURL().getAll('agent')).toEqual(['agent-a'])

    // A second agent joins the filter.
    await wrapper.findAll('.menu-select-item').find(i => i.text() === '专家 B')!.trigger('click')
    await flushPromises()
    expect(lastURL().getAll('agent')).toEqual(['agent-a', 'agent-b'])

    // 全部专家 clears the filter entirely (no agent param = every agent).
    await wrapper.findAll('.menu-select-item').find(i => i.text() === '全部专家')!.trigger('click')
    await flushPromises()
    expect(lastURL().getAll('agent')).toEqual([])
  })

  it('narrows the agent filter rows with the search box', async () => {
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const wrapper = await mountPanel()
    const trigger = wrapper.findAll('.stats-filter-group')[1].find('.menu-select')
    await trigger.trigger('click')

    const search = wrapper.find('.menu-select-search input')
    expect(search.exists()).toBe(true)
    await search.setValue('专家 B')
    await wrapper.vm.$nextTick()
    const labels = wrapper.findAll('.menu-select-item-label').map(i => i.text())
    expect(labels).toEqual(['专家 B'])
  })

  it('switching to all projects reveals the project dim and requests scope=all', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      rows: [{ key: { project: '/a' }, input: 0, output: 0, total: 5, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    mockApiGet.mockClear()

    const groups = wrapper.findAll('.stats-filter-group')
    await groups[0].find('.menu-select').trigger('click')
    const allItem = wrapper.findAll('.menu-select-item').find(i => i.text() === '所有项目')
    expect(allItem).toBeTruthy()
    await allItem!.trigger('click')
    await flushPromises()

    expect(mockApiGet).toHaveBeenCalled()
    const parsed = new URLSearchParams(mockApiGet.mock.calls[mockApiGet.mock.calls.length - 1][0].split('?')[1])
    expect(parsed.get('scope')).toBe('all')
    // The project dim becomes selectable (exact option label).
    await nextTick()
    await wrapper.findAll('.stats-filter-group')[2].find('.menu-select').trigger('click')
    expect(wrapper.findAll('.menu-select-item').map(i => i.text())).toContain('项目')
  })

  it('collects several metric columns from one dropdown visit', async () => {
    // The chip list used to show all seven columns at once; the dropdown must
    // still allow multi-selection without reopening it per column.
    mockApiGet.mockResolvedValue(mockResponse({
      rows: [{ key: { model: 'glm' }, input: 10, output: 5, total: 15, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    mockApiGet.mockClear()

    const metricTrigger = wrapper.findAll('.stats-filter-group')[3].find('.menu-select')
    expect(metricTrigger.text()).toContain('总 Tokens')
    await metricTrigger.trigger('click')

    for (const label of ['输入 Tokens', '输出 Tokens']) {
      const row = wrapper.findAll('.menu-select-item').find(i => i.text() === label)
      expect(row, `${label} must be offered`).toBeTruthy()
      await row!.trigger('click')
      // Still open: the next column is one more click, not a reopen.
      expect(wrapper.find('.menu-select-list').exists()).toBe(true)
    }

    expect(metricTrigger.text()).toContain('总 Tokens +2')

    // Debounced reload (300ms): wait until a request carrying all three columns
    // has been issued.
    await vi.waitFor(() => {
      const urls = mockApiGet.mock.calls.map(c => String(c[0]))
      expect(urls.some(u => u.includes('metrics=total') && u.includes('metrics=input') && u.includes('metrics=output'))).toBe(true)
    })
    const url = mockApiGet.mock.calls[mockApiGet.mock.calls.length - 1][0] as string
    const parsed = new URLSearchParams(url.split('?')[1])
    expect(parsed.getAll('metrics')).toEqual(['total', 'input', 'output'])
  })

  it('keeps at least one column selected in the metric dropdown', async () => {
    // Deselecting the only column would leave the table and every chart empty;
    // the composable refuses it, and the dropdown must not offer it either.
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const wrapper = await mountPanel()

    await wrapper.findAll('.stats-filter-group')[3].find('.menu-select').trigger('click')
    const total = wrapper.findAll('.menu-select-item').find(i => i.text() === '总 Tokens')
    expect(total!.attributes('disabled')).toBeDefined()
  })

  it('drops zero-value rows from the table (no wasted rows)', async () => {
    // Two models: glm has usage, empty-model has all-zero for the selected
    // metric (total) → its row must be filtered out.
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 5, output: 0, total: 5, cacheHit: 3, cacheMiss: 2, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [
        { key: { model: 'glm' }, input: 5, output: 0, total: 5, cacheHit: 3, cacheMiss: 2, credit: 0, costUsd: 0, messageCnt: 1 },
        { key: { model: 'no-usage' }, input: 0, output: 0, total: 0, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
      ],
    }))
    const wrapper = await mountPanel()
    const text = wrapper.text()
    expect(text).toContain('glm')
    expect(text).not.toContain('no-usage') // zero row dropped
  })

  it('renders the input/output overview donut from totals', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 300, output: 100, total: 400, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 300, output: 100, total: 400, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    // The overview donut is the pie option pushed with the totals slices.
    expect(wrapper.text()).toContain('输入 vs 输出')
    const donutOption = chartOptions.find(
      o => (o as { series?: { type?: string }[] }).series?.[0]?.type === 'pie',
    ) as { series?: { type?: string; data?: { name: string; value: number }[] }[] } | undefined
    const series = donutOption?.series?.[0]
    expect(series?.type).toBe('pie')
    const values = series?.data?.map(d => d.value) ?? []
    expect(values).toEqual(expect.arrayContaining([300, 100]))
  })

  it('drilled cache donut centers on the input total, not hit+miss', async () => {
    // Deliberately inconsistent totals: input exceeds hit+miss (the real shape
    // for rows recorded before the cache columns existed). The drilled donut's
    // hole must still show INPUT, so it agrees with the "输入 Tokens" card.
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 1000, output: 100, total: 1100, cacheHit: 700, cacheMiss: 200, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 1000, output: 100, total: 1100, cacheHit: 700, cacheMiss: 200, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    // Click the input slice of the overview donut to drill in. The stub is
    // registered under the `UsageChart` key; find it by that component.
    const donuts = wrapper.findAllComponents({ name: 'UsageChart' })
    expect(donuts.length).toBeGreaterThan(0)
    donuts[0].vm.$emit('chart-click', { componentType: 'series', name: '输入 Tokens' })
    await nextTick()
    // Several UsageChart instances share `chartOptions`; pick the one whose
    // slices are the hit/miss pair rather than assuming it is the last push.
    const cacheOption = chartOptions
      .map(o => o as {
        series?: { type?: string; data?: { name: string; value: number }[] }[]
        graphic?: { style: { text: string } }[]
      })
      .find(o => {
        const vals = o.series?.[0]?.data?.map(d => d.value) ?? []
        return vals.includes(700) && vals.includes(200)
      })
    expect(cacheOption).toBeTruthy()
    const centerTexts = (cacheOption!.graphic ?? []).map(g => g.style.text)
    expect(centerTexts).toContain('1.0K') // input total 1000
    expect(centerTexts).not.toContain('900') // 700+200 is wrong here
  })

  it('places the totals overview above the dimension filter card', async () => {
    // The overview reflects time-range totals only and must not sit under the
    // dimension filter (which re-groups the table below).
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 300, output: 100, total: 400, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 300, output: 100, total: 400, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    const panels = wrapper.findAll('.stats-card-panel')
    const summaryIdx = panels.findIndex(p => p.text().includes('用量总览'))
    const filterIdx = panels.findIndex(p => p.text().includes('统计条件'))
    expect(summaryIdx).toBeGreaterThanOrEqual(0)
    expect(filterIdx).toBeGreaterThan(summaryIdx)
  })

  it('renders custom date inputs when the custom range chip is clicked', async () => {
    mockApiGet.mockResolvedValue(mockResponse({ rows: [] }))
    const wrapper = await mountPanel()
    const customBtn = wrapper.findAll('.stats-chip').find(b => b.text() === '自定义')
    expect(customBtn).toBeTruthy()
    await customBtn!.trigger('click')
    await nextTick()
    const dateInputs = wrapper.findAll('.stats-date-input')
    expect(dateInputs.length).toBe(2)
  })

  // --- Skeleton only on first load; a refresh keeps the old numbers ---

  it('keeps the previous range\'s numbers while switching and swaps them in place', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 0, output: 0, total: 987_654, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 987_654, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    const wrapper = await mountPanel()
    expect(wrapper.text()).toContain('987.7K')
    expect(wrapper.find('.skeleton-stub').exists()).toBe(false)

    // Second query hangs: an already-rendered panel must keep its content and
    // never swap to the skeleton while the new range loads.
    // Every call gets its own resolver — aborting a request does not reject the
    // mock's promise, so a single shared resolver would leave earlier ones
    // pending forever and leak into the next test.
    const pending: ((v: unknown) => void)[] = []
    mockApiGet.mockImplementation(() => new Promise(r => { pending.push(r as (v: unknown) => void) }))

    const stats = useUsageStats()
    stats.setRange({ rangeKey: '7d' })
    await nextTick()

    expect(wrapper.find('.skeleton-stub').exists()).toBe(false)
    expect(wrapper.text()).toContain('987.7K')

    // Let any reactive update settle: still no skeleton, old numbers stay
    // until the answer lands.
    await flushPromises()
    await nextTick()
    expect(wrapper.find('.skeleton-stub').exists()).toBe(false)
    expect(wrapper.text()).toContain('987.7K')

    expect(pending.length).toBeGreaterThan(0)
    for (const release of pending) {
      release(mockResponse({
        totals: { input: 0, output: 0, total: 1000, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
        rows: [{ key: { model: 'glm' }, input: 0, output: 0, total: 1000, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
      }))
    }
    await flushPromises()
    await nextTick()
    expect(wrapper.find('.skeleton-stub').exists()).toBe(false)
    expect(wrapper.text()).toContain('1.0K')
  })

  it('shows the skeleton on the first load (no data yet)', async () => {
    // Drop the data the shared composable kept from an earlier test: a panel
    // with nothing to show is the only case that gets the placeholder.
    const stats = useUsageStats()
    stats.resetUsageStats()
    const pending: ((v: unknown) => void)[] = []
    mockApiGet.mockImplementation(() => new Promise(r => { pending.push(r as (v: unknown) => void) }))
    stats.setChartType('trend')
    await nextTick()

    const wrapper = await mountPanel()
    await waitFor(() => wrapper.find('.skeleton-stub').exists())
    // Two skeletons render while loading (overview cards + body); the body one
    // is the one that must drop the table rows for a trend query.
    const skeletons = wrapper.findAllComponents({ name: 'StatsSkeleton' })
    const body = skeletons[skeletons.length - 1]
    expect(body.props('tableRows')).toBe(0)
    expect(body.props('chart')).toBe(true)

    for (const release of pending) release(mockResponse({ rows: [], trend: [] }))
    await flushPromises()
  })

  it('formats token values in M/K tiers on overview cards and table cells', async () => {
    mockApiGet.mockResolvedValue(mockResponse({
      totals: { input: 2_500_000, output: 800_000, total: 3_300_000, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 },
      rows: [{ key: { model: 'glm' }, input: 2_500_000, output: 800_000, total: 3_300_000, cacheHit: 0, cacheMiss: 0, credit: 0, costUsd: 0, messageCnt: 1 }],
    }))
    // Show the input/output/total columns so the table exercises every tier.
    const stats = useUsageStats()
    stats.setMetrics(['input', 'output', 'total'])
    await flushPromises()
    const wrapper = await mountPanel()
    const text = wrapper.text()
    // Overview cards: M for millions, K for hundreds of thousands.
    expect(text).toContain('2.5M')
    expect(text).toContain('800.0K')
    expect(text).toContain('3.3M')
    // Same tiers in the detail table cells.
    const cellTexts = wrapper.findAll('.stats-td-num').map(td => td.text())
    expect(cellTexts).toContain('2.5M')
    expect(cellTexts).toContain('800.0K')
    expect(cellTexts).toContain('3.3M')
    // Wait out the debounced reload scheduled by setMetrics so no timer leaks.
    await vi.waitFor(() => {
      expect(mockApiGet).toHaveBeenCalled()
    })
  })

  describe('the stacked-overview breakpoint follows the UI scale', () => {
    // The threshold is 460 DESIGN px but `clientWidth` is CSS px, so at 200% a
    // 600 CSS px panel only has 300 design px of room and must stack. Comparing
    // the raw numbers left the donut beside the value cards and the row
    // overflowed its card.
    const SUMMARY = { input: 300, output: 100, total: 400, cacheHit: 80, cacheMiss: 20, credit: 0, costUsd: 0, messageCnt: 1 }

    /** jsdom has no layout: pin the panel's `clientWidth`. */
    function stubPanelWidth(wrapper: Awaited<ReturnType<typeof mountPanel>>, width: number) {
      const panel = wrapper.find('.usage-stats-panel').element as HTMLElement
      Object.defineProperty(panel, 'clientWidth', { configurable: true, get: () => width })
    }

    afterEach(() => {
      applyUIScale(1)
    })

    it('stacks when the design-px width is under the threshold at 200%', async () => {
      mockApiGet.mockResolvedValue(mockResponse({ totals: SUMMARY, rows: [] }))
      applyUIScale(2)
      const wrapper = await mountPanel()
      stubPanelWidth(wrapper, 600)
      window.dispatchEvent(new CustomEvent(UI_SCALE_EVENT))
      await nextTick()
      // 600 CSS px / 2 = 300 design px < 460.
      expect(wrapper.find('.stats-summary').classes()).toContain('is-stacked')
      wrapper.unmount()
    })

    it('does not stack at 200% when the design-px width is ample', async () => {
      mockApiGet.mockResolvedValue(mockResponse({ totals: SUMMARY, rows: [] }))
      applyUIScale(2)
      const wrapper = await mountPanel()
      stubPanelWidth(wrapper, 1200)
      window.dispatchEvent(new CustomEvent(UI_SCALE_EVENT))
      await nextTick()
      // 1200 / 2 = 600 design px ≥ 460.
      expect(wrapper.find('.stats-summary').classes()).not.toContain('is-stacked')
      wrapper.unmount()
    })

    it('is unchanged at scale 1', async () => {
      // The conversion must be a no-op at 100%: 459 stacks, 460 does not.
      mockApiGet.mockResolvedValue(mockResponse({ totals: SUMMARY, rows: [] }))
      applyUIScale(1)
      const wrapper = await mountPanel()
      stubPanelWidth(wrapper, 459)
      window.dispatchEvent(new CustomEvent(UI_SCALE_EVENT))
      await nextTick()
      expect(wrapper.find('.stats-summary').classes()).toContain('is-stacked')
      wrapper.unmount()
    })
  })
})
