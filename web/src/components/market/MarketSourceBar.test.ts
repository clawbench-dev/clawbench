import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const mockApiGet = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
  apiPost: vi.fn(),
  apiPatch: vi.fn(),
  apiDelete: vi.fn(),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import MarketSourceBar from '@/components/market/MarketSourceBar.vue'
import i18n from '@/i18n'
import { resetMarketsCache, type MarketKind } from '@/composables/useMarkets'


const SOURCES = [
  { id: 'official', name: '官方 MCP 注册表', type: 'mcp-registry', url: 'https://registry.modelcontextprotocol.io', builtin: true, enabled: true, has_token: false },
  { id: 'off', name: '停用的源', type: 'mcp-registry', url: 'https://x.example', builtin: false, enabled: false, has_token: false },
]

function mountBar(kind: MarketKind = 'mcp') {
  return mount(MarketSourceBar, {
    props: { kind },
    global: { plugins: [i18n] },
  })
}

describe('MarketSourceBar', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetMarketsCache()
    mockApiGet.mockResolvedValue({ mcp: { sources: SOURCES }, skills: { sources: [] }, apps: { sources: [] } })
  })

  it('lists every source and dims disabled ones, with no manage or check buttons', async () => {
    const wrapper = mountBar()
    await flushPromises()

    const chips = wrapper.findAll('.market-src-chip')
    expect(chips.map((c) => c.text())).toEqual([
      '官方 MCP 注册表',
      `停用的源${i18n.global.t('settings.items.marketSourceOff')}`,
    ])
    expect(wrapper.find('[data-source-id="off"]').attributes('disabled')).toBeDefined()
    // 维护源在「从市场添加」弹层里，「检查更新」在设置页底栏：这一行不再有按钮。
    expect(wrapper.find('[data-market-add]').exists()).toBe(false)
    expect(wrapper.find('[data-market-check-updates]').exists()).toBe(false)
  })

  it('opens a source by emitting, leaving navigation to the page', async () => {
    const wrapper = mountBar()
    await flushPromises()

    await wrapper.find('[data-source-id="official"]').trigger('click')
    expect(wrapper.emitted('open')).toEqual([['official']])
  })

  it('survives an unreachable /api/markets by showing the empty hint', async () => {
    mockApiGet.mockRejectedValue(new Error('offline'))
    const wrapper = mountBar()
    await flushPromises()

    expect(wrapper.find('.market-source-bar__empty').exists()).toBe(true)
  })
})

// jsdom does not lay out, so the "no horizontal overflow at 390" requirement is
// pinned at the source: on a phone the bar wraps instead of scrolling, so no
// chip can be cut off to the right.
describe('MarketSourceBar narrow layout', () => {
  const css = Object.entries(
    import.meta.glob('@/components/market/MarketSourceBar.vue', {
      eager: true,
      query: '?raw',
      import: 'default',
    }) as Record<string, string>,
  )[0][1]

  it('wraps the bar on a phone width instead of scrolling it sideways', () => {
    const media = css.match(/@media\s*\(max-width:\s*640px\)\s*\{([\s\S]*?)\n  \}\n\}/)
    expect(media, 'the phone breakpoint must exist').toBeTruthy()
    expect(media![1]).toMatch(/flex-wrap:\s*wrap/)
    expect(media![1]).toMatch(/overflow-x:\s*visible/)
  })
})
