import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const mockApiGet = vi.fn()
const mockCheckUpdates = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
  apiPost: vi.fn(),
  apiPatch: vi.fn(),
  apiDelete: vi.fn(),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

vi.mock('@/composables/useMarkets', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useMarkets')>()
  return {
    ...actual,
    checkMarketUpdates: (...args: unknown[]) => mockCheckUpdates(...args),
  }
})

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
    mockCheckUpdates.mockResolvedValue([])
  })

  it('lists every source, dims disabled ones, and always offers the add entry', async () => {
    const wrapper = mountBar()
    await flushPromises()

    const chips = wrapper.findAll('.market-src-chip')
    // The add label and the disabled marker come from the shared locale.
    expect(chips.map((c) => c.text())).toEqual([
      '官方 MCP 注册表',
      `停用的源${i18n.global.t('settings.items.marketSourceOff')}`,
      i18n.global.t('settings.items.marketAddSource'),
    ])
    expect(wrapper.find('[data-source-id="off"]').attributes('disabled')).toBeDefined()
  })

  it('uses the app-market wording for the add chip on the apps kind', async () => {
    const wrapper = mountBar('apps')
    await flushPromises()
    expect(wrapper.find('[data-market-add]').text()).toContain(i18n.global.t('settings.items.marketAddAppSource'))
    expect(i18n.global.t('settings.items.marketAddAppSource')).not.toBe(i18n.global.t('settings.items.marketAddSource'))
  })

  it('opens a source and the manager by emitting, leaving navigation to the page', async () => {
    const wrapper = mountBar()
    await flushPromises()

    await wrapper.find('[data-source-id="official"]').trigger('click')
    await wrapper.find('[data-market-add]').trigger('click')
    expect(wrapper.emitted('open')).toEqual([['official']])
    expect(wrapper.emitted('manage')).toHaveLength(1)
  })

  it('reports the update count for this kind and forwards the full list', async () => {
    mockCheckUpdates.mockResolvedValue([
      { kind: 'mcp', local_key: 'github', name: 'github', source_id: 'official', item_id: 'x', current_version: '1', latest_version: '2' },
      { kind: 'apps', local_key: 'todo', name: 'todo', source_id: 's', item_id: 'y', current_version: '1', latest_version: '2' },
    ])
    const wrapper = mountBar('mcp')
    await flushPromises()

    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-market-update-count]').text()).toContain('1')
    expect(wrapper.emitted('updates')?.[0][0]).toHaveLength(2)
  })

  it('drops one entry after a successful update so the counter matches the rows', async () => {
    mockCheckUpdates.mockResolvedValue([
      { kind: 'mcp', local_key: 'github', name: 'github', source_id: 'official', item_id: 'x', current_version: '1', latest_version: '2' },
    ])
    const wrapper = mountBar('mcp')
    await flushPromises()
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-market-update-count]').text()).toContain('1')

    ;(wrapper.vm as unknown as { markUpdated: (k: string) => void }).markUpdated('GitHub')
    await flushPromises()

    expect(wrapper.find('[data-market-update-count]').exists()).toBe(false)
    expect(wrapper.emitted('updates')?.at(-1)?.[0]).toHaveLength(0)
  })

  it('says "all up to date" only after a successful check, and shows the error otherwise', async () => {
    const wrapper = mountBar('mcp')
    await flushPromises()
    expect(wrapper.find('[data-market-up-to-date]').exists()).toBe(false)

    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-market-up-to-date]').exists()).toBe(true)

    mockCheckUpdates.mockRejectedValueOnce(new Error('source timeout'))
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.market-source-bar__error').attributes('title')).toBe('source timeout')
  })

  it('survives an unreachable /api/markets by showing the empty add entry', async () => {
    mockApiGet.mockRejectedValue(new Error('offline'))
    const wrapper = mountBar()
    await flushPromises()

    expect(wrapper.find('.market-source-bar__empty').exists()).toBe(true)
    expect(wrapper.find('[data-market-add]').exists()).toBe(true)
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
