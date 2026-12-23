import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
import en from '@/i18n/locales/en'
import DataTable from '../DataTable.vue'
import { getBlockLandscapeTable } from '@/composables/dataTableLandscape'
import { _resetBlockWrapCache, blockWrapVersion, setBlockWrapCache } from '@/utils/blockWrapRead'

const { mockCopyText, mockToastShow } = vi.hoisted(() => ({
  mockCopyText: vi.fn(),
  mockToastShow: vi.fn(),
}))

const { mockCopyElementAsImage } = vi.hoisted(() => ({ mockCopyElementAsImage: vi.fn() }))

vi.mock('@/utils/clipboard', () => ({ copyText: mockCopyText }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))
// 「复制为图片」是动态引入的（见 DataTable.vue 的 copyImage）——这个 mock 让
// 测试能断言它收到了整张表的根元素。
vi.mock('@/utils/blockImageCopy', () => ({ copyElementAsImage: mockCopyElementAsImage }))

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

afterEach(() => {
  _resetBlockWrapCache()
})

const NUMERIC_HEADERS = ['region', 'q1', 'q2']
const NUMERIC_ROWS = [
  ['East', '10', '20'],
  ['West', '5', '7'],
  ['North', '3', '9'],
  ['South', '7', '11'],
]

const TEXT_HEADERS = ['name', 'city']
const TEXT_ROWS = [
  ['ann', 'paris'],
  ['bob', 'berlin'],
]

function mountTable(
  headers: string[],
  rows: string[][],
  props: Record<string, unknown> = {},
) {
  return mount(DataTable, {
    props: { headers, rows, ...props },
    global: {
      plugins: [i18n],
      // 浮层用 Teleport 挂到 body；测试里原地渲染才能用 wrapper.find 找到。
      stubs: { teleport: true },
    },
    attachTo: document.body,
  })
}

type TableWrapper = ReturnType<typeof mountTable>

function firstColumn(wrapper: TableWrapper): string[] {
  return wrapper.findAll('.dt-grid tbody tr').map(row => row.findAll('td')[0].text())
}

function menuItem(wrapper: TableWrapper, label: string) {
  const item = wrapper.findAll('.dt-pop-item').find(node => node.text().includes(label))
  if (!item) throw new Error(`menu item not found: ${label}`)
  return item
}

/** 表头那个按钮只显示当前类型，切换要多一步：点开菜单再选一项。 */
async function pickMode(wrapper: TableWrapper, label: string) {
  await wrapper.find('.dt-mode-btn').trigger('click')
  await menuItem(wrapper, label).trigger('click')
}

/** 工具条默认收起：先点表头的开关把它展开。 */
async function openToolbar(wrapper: TableWrapper) {
  const btn = wrapper.find('.dt-bar-toggle')
  expect(btn.exists()).toBe(true)
  await btn.trigger('click')
}

describe('DataTable', () => {
  it('renders a numeric table as a data table with totals', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    expect(wrapper.find('.dt').classes()).toContain('is-data')
    expect(wrapper.findAll('.dt-grid thead th')).toHaveLength(3)
    expect(wrapper.findAll('.dt-grid tbody tr')).toHaveLength(4)
    await openToolbar(wrapper)
    expect(wrapper.find('.dt-count').text()).toContain('4 rows')
    // q1 = 10+5+3+7 = 25, q2 = 20+7+9+11 = 47
    expect(wrapper.find('.dt-grid tfoot').text()).toContain('25')
    expect(wrapper.find('.dt-grid tfoot').text()).toContain('47')
    // 有合计行时表格带 has-total：最后一条数据行据此不画下边线，避免与
    // 合计行的上边线叠成 2px。
    expect(wrapper.find('.dt-grid').classes()).toContain('has-total')
    wrapper.unmount()
  })

  it('表头栏的全屏按钮用的是最大化图标，不是旋转图标', () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    const btn = wrapper.find('.table-block-landscape-btn')
    expect(btn.exists()).toBe(true)
    // 图形来自 utils/blockHeaderIcons.ts（与注入式表头共用一份）
    expect(btn.html()).toContain('M8 3H5a2 2 0 0 0-2 2v3')
    expect(btn.html()).not.toContain('M21 12a9 9 0 1 1-9-9')
    wrapper.unmount()
  })

  it('keeps a table with text columns as a plain table', () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    expect(wrapper.find('.dt').classes()).not.toContain('is-data')
    expect(wrapper.find('.dt-funnel').exists()).toBe(false)
    expect(wrapper.find('.dt-search').exists()).toBe(false)
    expect(wrapper.find('.dt-grid tfoot').exists()).toBe(false)
    expect(wrapper.find('.dt-grid').classes()).not.toContain('has-total')
    wrapper.unmount()
  })

  it('步骤表的「步」列是编号，不把整张表抬成数据表', () => {
    // 真实回归：AI 写的「步 / 优先级 / 做什么 / 手感变化」清单被判成数据表，
    // 顶上多出搜索框与每列漏斗，用户第一反应是「这怎么也被识别成数据表了」。
    const wrapper = mountTable(
      ['步', '优先级', '做什么', '手感变化'],
      [
        ['1', 'P0', '项目技能默认不自动注入', '不再往系统提示塞内容'],
        ['2', 'P0', '用户目录提到项目之前', '#deploy 命中你自己写的那个'],
        ['3', 'P1', '注入表描述截到 200 字', '防止超长描述挤爆上下文'],
      ],
    )
    expect(wrapper.find('.dt').classes()).not.toContain('is-data')
    expect(wrapper.find('.dt-bar').exists()).toBe(false)
    expect(wrapper.find('.dt-bar-toggle').exists()).toBe(false)
    wrapper.unmount()
  })

  it('lets a text table switch to data mode too (toolbar, no totals)', async () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    expect(wrapper.find('.dt-bar').exists()).toBe(false)

    await pickMode(wrapper, 'Data table')
    // 工具条默认收起，只在表头留一个开关
    expect(wrapper.find('.dt-bar').exists()).toBe(false)
    await openToolbar(wrapper)
    expect(wrapper.find('.dt-bar').exists()).toBe(true)
    expect(wrapper.findAll('.dt-funnel')).toHaveLength(2)
    // 没有数字列，不画合计行
    expect(wrapper.find('.dt-grid tfoot').exists()).toBe(false)
    wrapper.unmount()
  })

  it('collapses the toolbar from the header button and flags active filters', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    const btn = wrapper.find('.dt-bar-toggle')
    expect(btn.attributes('aria-expanded')).toBe('false')

    await btn.trigger('click')
    expect(wrapper.find('.dt-bar').exists()).toBe(true)
    expect(wrapper.find('.dt-bar-toggle').attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('.dt-bar-toggle .dt-badge').exists()).toBe(false)

    await wrapper.find('.dt-search input').setValue('west')
    await wrapper.find('.dt-bar-toggle').trigger('click')
    // 收起后表仍然被筛着：按钮点亮并带角标，不能让人以为筛选没了
    expect(wrapper.find('.dt-bar').exists()).toBe(false)
    expect(wrapper.find('.dt-bar-toggle').classes()).toContain('has-active')
    expect(wrapper.find('.dt-bar-toggle .dt-badge').text()).toBe('1')
    expect(firstColumn(wrapper)).toEqual(['West'])
    wrapper.unmount()
  })

  it('closing the toolbar also closes the filter row', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await openToolbar(wrapper)
    await wrapper.findAll('.dt-tool')[0].trigger('click')
    expect(wrapper.findAll('.dt-filter-input')).toHaveLength(3)

    await wrapper.find('.dt-bar-toggle').trigger('click')
    expect(wrapper.findAll('.dt-filter-input')).toHaveLength(0)
    wrapper.unmount()
  })

  it('treats a percentage column as numbers and keeps the raw text', () => {
    const wrapper = mountTable(['渠道', '转化率'], [['a', '12.5%'], ['b', '8,4%']])
    expect(wrapper.find('.dt').classes()).toContain('is-data')
    const cells = wrapper.findAll('.dt-grid tbody tr').map(row => row.findAll('td')[1].text())
    expect(cells).toEqual(['12.5%', '8,4%'])
    // 12.5 + 8.4 = 20.9
    expect(wrapper.find('.dt-grid tfoot').text()).toContain('20.9')
    wrapper.unmount()
  })

  it('copies the table from the header menu', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await wrapper.find('.dt-copy-btn').trigger('click')
    const item = wrapper.findAll('.dt-pop-item').find(node => node.text().includes('Copy Markdown'))
    expect(item).toBeTruthy()
    await item!.trigger('click')

    expect(mockCopyText).toHaveBeenCalled()
    const text = String(mockCopyText.mock.calls.at(-1)?.[0])
    expect(text).toContain('| region | q1 | q2 |')
    expect(text).toContain('| East | 10 | 20 |')
    wrapper.unmount()
  })

  it('copies the table as an image from the header menu', async () => {
    mockCopyElementAsImage.mockClear()
    mockCopyText.mockClear()
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await wrapper.find('.dt-copy-btn').trigger('click')
    const item = wrapper.findAll('.dt-pop-item').find(node => node.text().includes('Copy as image'))
    expect(item).toBeTruthy()
    await item!.trigger('click')
    await flushPromises()

    expect(mockCopyElementAsImage).toHaveBeenCalledTimes(1)
    const [el, kind] = mockCopyElementAsImage.mock.calls[0]
    expect((el as HTMLElement).classList.contains('dt')).toBe(true)
    expect(kind).toBe('table')
    expect(mockCopyText).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('switches between plain and data mode from the header menu', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    const modeBtn = wrapper.find('.dt-mode-btn')
    // 按钮上只写当前类型，没有第二个标签和开关轨道。
    expect(modeBtn.text()).toContain('Data table')
    expect(modeBtn.find('.dt-mode-caret').exists()).toBe(true)
    expect(modeBtn.attributes('aria-expanded')).toBe('false')

    // 点一下只是打开菜单，不会立刻切走。
    await modeBtn.trigger('click')
    expect(wrapper.find('.dt').classes()).toContain('is-data')
    expect(modeBtn.attributes('aria-expanded')).toBe('true')
    expect(wrapper.findAll('.dt-pop-item')).toHaveLength(2)
    expect(wrapper.find('[data-mode-value="data"]').attributes('aria-checked')).toBe('true')

    await menuItem(wrapper, 'Simple').trigger('click')
    expect(wrapper.find('.dt').classes()).not.toContain('is-data')
    expect(wrapper.find('.dt-mode-btn').text()).toContain('Simple')
    expect(wrapper.find('.dt-pop').exists()).toBe(false)

    await pickMode(wrapper, 'Data table')
    expect(wrapper.find('.dt').classes()).toContain('is-data')
    expect(wrapper.find('.dt-mode-btn').text()).toContain('Data table')
    wrapper.unmount()
  })

  it('puts a type icon on the mode button and on both menu rows', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    // 简单表 = 光板（无内部竖线），数据表 = 带列分隔线：靠图形本身区分两种类型。
    const PLAIN = 'M3 9h18'
    const DATA_COLS = 'M9 3v18'
    // 一个图标里有多条 path，断言图形内容而不是「第一条 path」。
    const buttonIcon = () => wrapper.find('.dt-mode-btn .dt-mode-icon').html()

    expect(buttonIcon()).toContain(DATA_COLS)

    await wrapper.find('.dt-mode-btn').trigger('click')
    // 两行都有各自的图标——不是「选中打勾、未选中留空」。
    const plainIcon = wrapper.find('[data-mode-icon="normal"]')
    const dataIcon = wrapper.find('[data-mode-icon="data"]')
    expect(plainIcon.exists()).toBe(true)
    expect(dataIcon.exists()).toBe(true)
    expect(plainIcon.attributes('class')).toContain('dt-pop-icon')
    expect(plainIcon.html()).not.toContain(DATA_COLS)
    expect(dataIcon.html()).toContain(DATA_COLS)
    expect(plainIcon.html()).toContain(PLAIN)

    await menuItem(wrapper, 'Simple').trigger('click')
    expect(wrapper.find('.dt').classes()).not.toContain('is-data')
    expect(wrapper.find('.dt-mode-btn').attributes('data-mode')).toBe('normal')
    expect(buttonIcon()).toContain(PLAIN)
    expect(buttonIcon()).not.toContain(DATA_COLS)
    wrapper.unmount()
  })

  it('searches every column and reports the narrowed count', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await openToolbar(wrapper)
    await wrapper.find('.dt-search input').setValue('west')
    expect(firstColumn(wrapper)).toEqual(['West'])
    expect(wrapper.find('.dt-count').text()).toContain('1 / 4 rows')
    wrapper.unmount()
  })

  it('shows a no-match message when the search excludes everything', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await openToolbar(wrapper)
    await wrapper.find('.dt-search input').setValue('zzz')
    expect(wrapper.find('.dt-empty').text()).toBe('No matching rows')
    wrapper.unmount()
  })

  it('filters a single column from the filter row', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await openToolbar(wrapper)
    expect(wrapper.find('.dt-filter-input').exists()).toBe(false)

    await wrapper.findAll('.dt-tool')[0].trigger('click')
    const inputs = wrapper.findAll('.dt-filter-input')
    expect(inputs).toHaveLength(3)

    await inputs[1].setValue('1')
    expect(firstColumn(wrapper)).toEqual(['East'])
    expect(wrapper.find('.dt-tool .dt-badge').text()).toBe('1')
    wrapper.unmount()
  })

  it('filters a column from its funnel menu', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await wrapper.findAll('.dt-funnel')[1].trigger('click')
    await wrapper.find('.dt-pop-filter input').setValue('1')
    expect(firstColumn(wrapper)).toEqual(['East'])
    // 有筛选的列，漏斗点亮
    expect(wrapper.findAll('.dt-funnel')[1].classes()).toContain('is-on')
    wrapper.unmount()
  })

  it('cycles a column through ascending, descending and unsorted', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    const q1 = () => wrapper.findAll('.dt-grid thead th')[1]

    await q1().trigger('click')
    expect(firstColumn(wrapper)).toEqual(['North', 'West', 'South', 'East'])
    expect(q1().attributes('aria-sort')).toBe('ascending')

    await q1().trigger('click')
    expect(firstColumn(wrapper)).toEqual(['East', 'South', 'West', 'North'])
    expect(q1().attributes('aria-sort')).toBe('descending')

    await q1().trigger('click')
    expect(firstColumn(wrapper)).toEqual(['East', 'West', 'North', 'South'])
    expect(q1().attributes('aria-sort')).toBe('none')
    wrapper.unmount()
  })

  it('filters rows by picking values', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await wrapper.findAll('.dt-funnel')[0].trigger('click')
    await menuItem(wrapper, 'Filter by value').trigger('click')

    const checks = wrapper.findAll('.dt-pop-check input')
    expect(checks).toHaveLength(4)
    await checks[0].setValue(false) // 取消 East
    expect(firstColumn(wrapper)).toEqual(['West', 'North', 'South'])

    await wrapper.findAll('.dt-pop-btn')[0].trigger('click') // Show all
    expect(firstColumn(wrapper)).toHaveLength(4)
    wrapper.unmount()
  })

  it('shows column stats with sum, average, min and max', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await wrapper.findAll('.dt-funnel')[1].trigger('click')
    await menuItem(wrapper, 'Column stats').trigger('click')

    const text = wrapper.find('.dt-pop').text()
    expect(text).toContain('Rows')
    expect(text).toContain('Sum')
    expect(text).toContain('25')
    expect(text).toContain('6.25')
    expect(text).toContain('Min')
    expect(text).toContain('3')
    wrapper.unmount()
  })

  it('hides columns from the columns menu and restores them', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await openToolbar(wrapper)
    await wrapper.findAll('.dt-tool')[1].trigger('click')

    const boxes = wrapper.findAll('.dt-pop-check input')
    await boxes[2].setValue(false)
    expect(wrapper.findAll('.dt-grid thead th')).toHaveLength(2)
    expect(wrapper.find('.dt-tool .dt-badge').text()).toBe('1')

    await wrapper.find('.dt-pop-btn').trigger('click')
    expect(wrapper.findAll('.dt-grid thead th')).toHaveLength(3)
    wrapper.unmount()
  })

  it('freezes a column only when asked to (no default freeze)', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    expect(wrapper.findAll('.dt-grid thead th')[0].classes()).not.toContain('is-frozen')

    await wrapper.findAll('.dt-funnel')[1].trigger('click')
    await menuItem(wrapper, 'Freeze this column').trigger('click')

    const headers = wrapper.findAll('.dt-grid thead th')
    expect(headers[1].classes()).toContain('is-frozen')
    expect(headers[0].classes()).not.toContain('is-frozen')
    wrapper.unmount()
  })

  it('draws data bars by default and turns them off per column', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    expect(wrapper.findAll('.dt-cell-bar').length).toBeGreaterThan(0)

    await wrapper.findAll('.dt-funnel')[1].trigger('click')
    await menuItem(wrapper, 'Hide data bars').trigger('click')
    // q2 仍然有条，q1 关了
    expect(wrapper.findAll('.dt-cell-bar')).toHaveLength(4)
    wrapper.unmount()
  })

  it('skips data bars on a 序号 first column unless the user asks for them', async () => {
    const wrapper = mountTable(
      ['序号', 'q1', 'q2'],
      [['1', '10', '20'], ['2', '5', '7'], ['3', '3', '9']],
    )
    // 只有 q1 / q2 画条：3 行 × 2 列
    expect(wrapper.findAll('.dt-cell-bar')).toHaveLength(6)

    // 编号列的菜单里是「显示数据条」——默认关着，但可以手动打开
    await wrapper.findAll('.dt-funnel')[0].trigger('click')
    await menuItem(wrapper, 'Show data bars').trigger('click')
    expect(wrapper.findAll('.dt-cell-bar')).toHaveLength(9)
    wrapper.unmount()
  })

  it('skips data bars when the first column is a 1..N sequence without a header', () => {
    const wrapper = mountTable(
      ['', 'q1'],
      [['1', '10'], ['2', '20'], ['3', '30']],
    )
    expect(wrapper.findAll('.dt-cell-bar')).toHaveLength(3)
    wrapper.unmount()
  })

  it('copies a column in the current order', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS)
    await wrapper.findAll('.dt-funnel')[1].trigger('click')
    await menuItem(wrapper, 'Copy this column').trigger('click')

    expect(mockCopyText).toHaveBeenCalled()
    expect(mockCopyText.mock.calls.at(-1)?.[0]).toBe('10\n5\n3\n7')
    wrapper.unmount()
  })

  it('paginates when a page size is given', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS, { pageSize: 2 })
    expect(wrapper.findAll('.dt-grid tbody tr')).toHaveLength(2)
    expect(wrapper.find('.dt-pager').exists()).toBe(true)

    await wrapper.findAll('.dt-page-btn')[1].trigger('click')
    expect(wrapper.findAll('.dt-grid tbody tr')).toHaveLength(2)
    expect(wrapper.find('.dt-page-info').text()).toContain('2 / 2')
    wrapper.unmount()
  })

  it('focusSearch switches a plain table to data mode and focuses the box', async () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    expect(wrapper.find('.dt').classes()).not.toContain('is-data')

    ;(wrapper.vm as unknown as { focusSearch: () => void }).focusSearch()
    await nextTick()

    expect(wrapper.find('.dt').classes()).toContain('is-data')
    // 搜索意图明确，工具条要自己展开，不能聚焦一个看不见的输入框
    expect(wrapper.find('.dt-bar').exists()).toBe(true)
    expect(document.activeElement).toBe(wrapper.find('.dt-search input').element)
    wrapper.unmount()
  })

  it('treats decimal-comma values as numbers and keeps their text', () => {
    const wrapper = mountTable(['name', 'value'], [['a', '3450,75'], ['b', '12,5']])
    expect(wrapper.find('.dt').classes()).toContain('is-data')

    const cells = wrapper.findAll('.dt-grid tbody tr').map(row => row.findAll('td')[1].text())
    expect(cells).toEqual(['3450,75', '12,5'])
    expect(wrapper.findAll('.dt-grid thead th')[1].classes()).toContain('is-numeric')
    // 3450,75 + 12,5 = 3463.25
    expect(wrapper.find('.dt-grid tfoot').text()).toContain('3,463.25')
    wrapper.unmount()
  })

  it('不把第一列当标题列：数字照样右对齐、参与合计', () => {
    const wrapper = mountTable(
      ['q1', 'q2', 'region'],
      [['10', '20', 'East'], ['5', '7', 'West']],
    )
    expect(wrapper.find('.dt').classes()).toContain('is-data')
    expect(wrapper.findAll('.dt-grid thead th')[0].classes()).toContain('is-numeric')

    const foot = wrapper.findAll('.dt-grid tfoot td')
    expect(foot[0].text()).toBe('15')
    expect(foot[1].text()).toBe('27')
    // 「合计」字样落在第一个文字列，不占掉数字列的合计值
    expect(foot[2].text()).toBe('Total')
    wrapper.unmount()
  })

  it('整表都是数字时合计行只显示合计值，没有「合计」字样占列', () => {
    const wrapper = mountTable(['q1', 'q2'], [['10', '20'], ['5', '7']])
    expect(wrapper.findAll('.dt-grid tfoot td').map(cell => cell.text())).toEqual(['15', '27'])
    wrapper.unmount()
  })

  it('falls back to a positional label for an empty header', () => {
    const wrapper = mountTable(['name', ''], [['ann', '1'], ['bob', '2']])
    expect(wrapper.findAll('.dt-grid thead th')[1].text()).toContain('Column 2')
    wrapper.unmount()
  })

  // ── 全屏浮层（活组件）与全局换行偏好 ────────────────────────────────

  it('registers a live handle for the fullscreen overlay and drops it on unmount', () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    const handle = getBlockLandscapeTable(wrapper.element)
    expect(handle).not.toBeNull()
    expect(handle!.snapshot()).toEqual({
      headers: TEXT_HEADERS,
      rows: TEXT_ROWS,
      mode: 'normal',
      wrap: true,
      pageSize: 0,
    })

    wrapper.unmount()
    expect(getBlockLandscapeTable(wrapper.element)).toBeNull()
  })

  it('snapshots the mode the table is actually showing', async () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    await pickMode(wrapper, 'Data table')

    expect(wrapper.find('.dt').classes()).toContain('is-data')
    expect(getBlockLandscapeTable(wrapper.element)!.snapshot().mode).toBe('data')
    wrapper.unmount()
  })

  it('reports mode changes so the fullscreen copy can mirror them', async () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    await pickMode(wrapper, 'Data table')
    expect(wrapper.emitted('update:mode')).toEqual([['data']])
    wrapper.unmount()
  })

  it('reports the simple-table wrap toggle', async () => {
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    const btn = wrapper.find('.dt-wrap-btn')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('update:wrap')).toEqual([[false]])
    wrapper.unmount()
  })

  it('turns the maximize button into a close button when expanded', async () => {
    const wrapper = mountTable(NUMERIC_HEADERS, NUMERIC_ROWS, { expanded: true })
    const btn = wrapper.find('.table-block-landscape-btn')
    expect(btn.attributes('data-action')).toBe('landscape-close')
    expect(btn.attributes('title')).toBe('Close fullscreen view')

    await btn.trigger('click')
    expect(wrapper.emitted('collapse')).toHaveLength(1)
    wrapper.unmount()
  })

  it('follows the global wrap preference while mounted', async () => {
    setBlockWrapCache(true)
    const wrapper = mountTable(TEXT_HEADERS, TEXT_ROWS)
    expect(wrapper.find('.dt').classes()).not.toContain('no-wrap')

    setBlockWrapCache(false)
    blockWrapVersion.value += 1
    await nextTick()
    expect(wrapper.find('.dt').classes()).toContain('no-wrap')

    setBlockWrapCache(true)
    blockWrapVersion.value += 1
    await nextTick()
    expect(wrapper.find('.dt').classes()).not.toContain('no-wrap')
    wrapper.unmount()
  })
})
