import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

/**
 * The market strip three settings pages share (MCP / skills / apps).
 *
 * What it owns: the source bar, the "从市场添加" door, the sheet, and the
 * bookkeeping that connects a 检查更新 result to the rows the page draws. What
 * it deliberately does NOT own is how a row acts on an update — that differs per
 * page (toast vs. inline error, confirm dialog or not) — so the page asks for
 * the flagged entry and reports back when it resolved one.
 */

const mockCheckUpdates = vi.fn()

vi.mock('@/composables/useMarkets', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useMarkets')>()
  return {
    ...actual,
    useMarkets: () => ({
      sources: { value: [] },
      enabledSources: { value: [] },
      loaded: { value: true },
      load: vi.fn(),
    }),
    checkMarketUpdates: (...a: unknown[]) => mockCheckUpdates(...a),
  }
})

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: (...a: unknown[]) => mockToastShow(...a) }) }))

import MarketSection from '@/components/settings/MarketSection.vue'
import { resetMarketsCache } from '@/composables/useMarkets'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          marketCheckUpdates: '检查更新',
          marketCheckUpdatesHint: '检查更新',
          marketChecking: '检查中…',
          marketCheckFailed: '检查更新失败',
          marketUpdatesAvailable: '{count} 个可更新',
          marketUpToDate: '都是最新版本',
          marketOpen: '从市场添加',
        },
      },
    },
  },
})

function mountSection(kind: 'mcp' | 'skills' | 'apps' = 'mcp', installedNames: string[] = []) {
  return mount(MarketSection, {
    props: { kind, installedNames },
    global: {
      plugins: [i18n],
      stubs: {
        // The sheet teleports to body; a slot-rendering stub keeps the props
        // visible to assertions.
        MarketSheet: {
          props: ['open', 'initialSource', 'startView', 'kind', 'installedNames', 'updates'],
          emits: ['close', 'installed', 'sources-changed'],
          template: '<div class="sheet-stub" :data-open="open" :data-view="startView" :data-installed="installedNames.join(\',\')" />',
        },
      },
    },
  })
}

type Exposed = {
  findUpdate: (key: string) => { latest_version: string } | undefined
  markUpdated: (key: string) => void
}

describe('MarketSection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetMarketsCache()
    mockCheckUpdates.mockResolvedValue([])
  })

  it('offers the market door and opens the sheet on browse', async () => {
    const wrapper = mountSection()
    expect(wrapper.find('[data-market-open]').exists()).toBe(true)
    expect(wrapper.find('.sheet-stub').attributes('data-open')).toBe('false')

    await wrapper.find('[data-market-open]').trigger('click')
    expect(wrapper.find('.sheet-stub').attributes('data-open')).toBe('true')
  })

  it('puts the door and the update check in one footer row, with no source strip above', async () => {
    const wrapper = mountSection()
    expect(wrapper.find('[data-market-check-updates]').exists()).toBe(true)
    expect(wrapper.findAll('.market-section__actions [data-market-open]')).toHaveLength(1)
    expect(wrapper.find('[data-market-add]').exists()).toBe(false)
    // 市场源条已整体删除：源的管理在「从市场添加」弹层里。
    expect(wrapper.find('.market-source-bar').exists()).toBe(false)
    expect(wrapper.find('[data-market-check-updates]').element.closest('.market-section__actions')).toBeTruthy()
  })

  it('reports the update result as a toast, never inline beside the button', async () => {
    const wrapper = mountSection()

    mockCheckUpdates.mockResolvedValue([
      { kind: 'mcp', local_key: 'github', name: 'github', source_id: 's', item_id: 'a', current_version: '1', latest_version: '2' },
    ])
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()
    expect(mockToastShow).toHaveBeenLastCalledWith('1 个可更新', expect.objectContaining({ type: 'info' }))
    expect(wrapper.find('[data-market-update-count]').exists()).toBe(false)

    mockCheckUpdates.mockResolvedValue([])
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()
    expect(mockToastShow).toHaveBeenLastCalledWith('都是最新版本', expect.objectContaining({ type: 'success' }))

    mockCheckUpdates.mockRejectedValueOnce(new Error('source timeout'))
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()
    expect(mockToastShow).toHaveBeenLastCalledWith('检查更新失败', expect.objectContaining({ type: 'error' }))
    expect(wrapper.find('.market-section__error').exists()).toBe(false)
  })

  it('reports only the flagged entries of its own kind', async () => {
    mockCheckUpdates.mockResolvedValue([
      { kind: 'mcp', local_key: 'github', name: 'github', source_id: 's', item_id: 'a', current_version: '1', latest_version: '2' },
      { kind: 'skills', local_key: 'tidy', name: 'tidy', source_id: 's', item_id: 'b', current_version: '', latest_version: '' },
    ])
    const wrapper = mountSection('mcp')
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()

    const vm = wrapper.vm as unknown as Exposed
    expect(vm.findUpdate('GitHub')?.latest_version).toBe('2')
    expect(vm.findUpdate('tidy')).toBeUndefined()
  })

  it('drops the badge after the page resolves one entry', async () => {
    mockCheckUpdates.mockResolvedValue([
      { kind: 'skills', local_key: 'alpha', name: 'alpha', source_id: 's', item_id: 'a', current_version: '', latest_version: '' },
    ])
    const wrapper = mountSection('skills')
    await wrapper.find('[data-market-check-updates]').trigger('click')
    await flushPromises()

    const vm = wrapper.vm as unknown as Exposed
    expect(vm.findUpdate('alpha')).toBeDefined()
    vm.markUpdated('Alpha')
    expect(vm.findUpdate('alpha')).toBeUndefined()
  })

  it('hands the page the names it compares against', async () => {
    const wrapper = mountSection('mcp', ['alpha', 'beta'])
    expect(wrapper.find('.sheet-stub').attributes('data-installed')).toBe('alpha,beta')
  })
})
