import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'

const mockGet = vi.fn()
const mockPatch = vi.fn()
const mockLoadConfig = vi.fn()
const mockToastShow = vi.fn()
const mockServerConfig = ref<Record<string, unknown>>({})

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockGet(...args),
  apiPatch: (...args: unknown[]) => mockPatch(...args),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ serverConfig: mockServerConfig, loadConfig: mockLoadConfig }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

import SummaryModelPicker from '@/components/settings/HelperModelPicker.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          summaryModelTitle: '选择通用辅助模型',
          summaryModelSearch: '搜索模型…',
          summaryModelNoProviders: '还没有可用的提供商，请先在「模型提供商」里添加。',
          summaryModelNoCompatibleProviders: '已配置的提供商都不是 openai / anthropic 协议，无法用于摘要。',
          summaryModelManualHint: '该提供商未提供模型清单，可直接输入模型 ID。',
          summaryModelProviderNoEndpoint: '该提供商没有 API 端点（仅注入密钥），不能用于摘要。',
          summaryModelProbeFailed: '未能获取模型清单（{reason}），可直接输入模型 ID。',
          summaryModelUse: '使用',
          helperModelFollowGeneral: '跟随通用辅助模型',
          helperModelClearGeneral: '不配置（清空）',
          helperModelPickScene: '用哪个模型',
          providerModelsLoading: '正在获取模型…',
          providerModelsNoMatch: '没有匹配的模型',
          providerModelsCustom: '输入模型 id 后回车添加',
        },
      },
    },
  },
})

/** Route GETs by URL so one mount can serve both the provider list and the
 *  per-provider model resolution. */
function routeGet(routes: Record<string, unknown>) {
  mockGet.mockImplementation((url: string) => {
    if (!(url in routes)) return Promise.reject(new Error(`unexpected GET ${url}`))
    return Promise.resolve(routes[url])
  })
}

function mountPicker() {
  return mount(SummaryModelPicker, {
    props: { open: true },
    global: {
      plugins: [i18n],
      stubs: {
        BottomSheet: {
          props: ['open'],
          template: '<div v-if="open"><slot name="header" /><slot /></div>',
        },
      },
    },
  })
}

describe('HelperModelPicker', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockServerConfig.value = { helper_model: { provider_id: 1, model: '' } }
    mockPatch.mockResolvedValue({})
  })

  it('offers a provider that curates no model list instead of hiding it', async () => {
    routeGet({
      '/api/providers': { providers: [{ id: 1, name: 'AI Summary', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: [] }] },
      '/api/providers/1/models': { models: [] },
    })

    const wrapper = mountPicker()
    await flushPromises()

    expect(wrapper.text()).not.toContain('还没有可用的提供商')
    expect(wrapper.text()).toContain('AI Summary')
    expect(wrapper.text()).toContain('该提供商未提供模型清单')
    expect(wrapper.find('.summary-manual-input').exists()).toBe(true)
  })

  it('lists the models resolved for an uncatalogued provider', async () => {
    routeGet({
      '/api/providers': { providers: [{ id: 1, name: 'AI Summary', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: [] }] },
      '/api/providers/1/models': { models: ['MiniMax-M2.7'], source: 'catalog' },
    })

    const wrapper = mountPicker()
    await flushPromises()

    const rows = wrapper.findAll('.summary-row:not(.summary-row--follow)').map((n) => n.text())
    expect(rows).toEqual(['MiniMax-M2.7'])
  })

  it('reports the provider/model pair when a row is picked', async () => {
    routeGet({
      '/api/providers': { providers: [{ id: 3, name: 'MiniMax', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: ['m1'] }] },
    })

    const wrapper = mountPicker()
    await flushPromises()

    await wrapper.find('.summary-row:not(.summary-row--follow)').trigger('click')
    await flushPromises()

    // The picker only reports the choice: the caller owns the PATCH, because the
    // general model and a scene's model are written to different config paths
    // (helper_model vs helper_model.tasks.<scene>).
    expect(wrapper.emitted('picked')?.[0]).toEqual([{ providerId: 3, model: 'm1' }])
    expect(wrapper.emitted('update:open')?.[0]).toEqual([false])
  })

  it('does not probe a provider that already curates its list', async () => {
    routeGet({
      '/api/providers': { providers: [{ id: 3, name: 'MiniMax', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: ['m1'] }] },
    })

    const wrapper = mountPicker()
    await flushPromises()

    expect(mockGet).toHaveBeenCalledTimes(1)
    expect(mockGet).toHaveBeenCalledWith('/api/providers')
    expect(wrapper.find('.summary-manual').exists()).toBe(false)
  })

  it('accepts a typed model id for a provider with no list', async () => {
    routeGet({
      '/api/providers': { providers: [{ id: 1, name: 'AI Summary', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: [] }] },
      '/api/providers/1/models': { models: [], error: '404 Not Found' },
    })

    const wrapper = mountPicker()
    await flushPromises()

    expect(wrapper.text()).toContain('404 Not Found')
    await wrapper.find('.summary-manual-input').setValue('MiniMax-M2.7')
    await wrapper.find('.summary-manual-use').trigger('click')
    await flushPromises()

    expect(wrapper.emitted('picked')?.[0]).toEqual([{ providerId: 1, model: 'MiniMax-M2.7' }])
  })

  it('keeps the saved model visible even when the provider no longer lists it', async () => {
    mockServerConfig.value = { helper_model: { provider_id: 1, model: 'legacy-model' } }
    routeGet({
      '/api/providers': { providers: [{ id: 1, name: 'AI Summary', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: [] }] },
      '/api/providers/1/models': { models: [] },
    })

    const wrapper = mountPicker()
    await flushPromises()

    const active = wrapper.find('.summary-row--active')
    expect(active.exists()).toBe(true)
    expect(active.text()).toContain('legacy-model')
  })

  // 场景模式：当前选中项取 helper_model.tasks.<scene>，并且第一行是「跟随通用
  // 辅助模型」——点它就会让这个场景回到跟随通用。
  it('offers to follow the general model, and reads the scene\'s own choice', async () => {
    mockServerConfig.value = {
      helper_model: {
        provider_id: 1,
        model: 'general',
        tasks: { session_title: { provider_id: 3, model: 'm1' } },
      },
    }
    routeGet({
      '/api/providers': { providers: [{ id: 3, name: 'MiniMax', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: ['m1'] }] },
    })

    const wrapper = mount(SummaryModelPicker, {
      props: { open: true, scene: 'session_title', sceneLabel: '会话标题' },
      global: {
        plugins: [i18n],
        stubs: { BottomSheet: { props: ['open'], template: '<div v-if="open"><slot name="header" /><slot /></div>' } },
      },
    })
    await flushPromises()

    expect(wrapper.text()).toContain('跟随通用辅助模型')
    // 场景自己的那一条是选中状态，不是通用的那一条。
    const active = wrapper.find('.summary-row--active')
    expect(active.text()).toContain('m1')

    await wrapper.find('[data-action="follow-general"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('picked')?.[0]).toEqual([{ providerId: null, model: '' }])
  })

  it('offers clearing the general model (no follow-general row in general mode)', async () => {
    mockServerConfig.value = { helper_model: { provider_id: 1, model: 'general' } }
    routeGet({
      '/api/providers': { providers: [{ id: 1, name: 'GW', protocol: 'openai', baseUrl: 'https://gw.example/v1', models: ['general'] }] },
    })
    const wrapper = mountPicker()
    await flushPromises()

    expect(wrapper.find('[data-action="follow-general"]').exists()).toBe(false)
    const clear = wrapper.find('[data-action="clear-general"]')
    expect(clear.exists()).toBe(true)
    expect(clear.text()).toContain('不配置（清空）')
    await clear.trigger('click')
    expect(wrapper.emitted('picked')?.[0]).toEqual([{ providerId: null, model: '' }])
  })

  it('says so when no provider can back the summary at all', async () => {
    routeGet({
      '/api/providers': { providers: [{ id: 4, name: 'Gemini only', protocol: 'gemini', baseUrl: 'https://gem.example', models: ['g1'] }] },
    })

    const wrapper = mountPicker()
    await flushPromises()

    expect(wrapper.text()).toContain('都不是 openai / anthropic 协议')
    expect(wrapper.find('.summary-row').exists()).toBe(false)
  })

  // A provider with no base_url only injects a key into an agent's environment
  // (docs/spec/features/model-providers.md). It has no endpoint to summarize
  // against, and the server rejects binding it — so it stays visible with an
  // explanation but must not be selectable.
  it('shows a provider without an endpoint but does not let it be picked', async () => {
    routeGet({
      '/api/providers': {
        providers: [
          { id: 5, name: 'Key only', protocol: 'openai', baseUrl: '', models: ['gpt-4o-mini'] },
          { id: 6, name: 'With endpoint', protocol: 'openai', baseUrl: 'https://api.example/v1', models: ['gpt-4o-mini'] },
        ],
      },
    })

    const wrapper = mountPicker()
    await flushPromises()

    expect(wrapper.text()).toContain('该提供商没有 API 端点')
    const rows = wrapper.findAll('.summary-row:not(.summary-row--follow)')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('gpt-4o-mini')
    expect(wrapper.findAll('.summary-manual')).toHaveLength(0)

    await rows[0].trigger('click')
    await flushPromises()
    expect(wrapper.emitted('picked')?.[0]).toEqual([{ providerId: 6, model: 'gpt-4o-mini' }])
  })

  it('reuses a resolved list instead of probing the endpoint again on every open', async () => {
    // Each probe is a real outbound request with a 10s budget, and this sheet is
    // reopened constantly; without the cache a gateway with a rate limit starts
    // answering 429 and the sheet looks broken.
    routeGet({
      '/api/providers': { providers: [{ id: 1, name: 'AI Summary', protocol: 'anthropic', baseUrl: 'https://gw.example/v1', models: [] }] },
      '/api/providers/1/models': { models: ['m1'] },
    })

    const wrapper = mountPicker()
    await flushPromises()
    expect(mockGet).toHaveBeenCalledWith('/api/providers/1/models')

    mockGet.mockClear()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flushPromises()

    // The provider list is re-read (it may have changed), the models are not.
    expect(mockGet).toHaveBeenCalledWith('/api/providers')
    expect(mockGet).not.toHaveBeenCalledWith('/api/providers/1/models')
    expect(wrapper.findAll('.summary-row:not(.summary-row--follow)').map((n) => n.text())).toEqual(['m1'])
  })

  it('probes at most three providers at a time', async () => {
    // A burst of every uncatalogued provider at once trips rate limits on the
    // gateways that publish no /models, and the failures read as "broken".
    const providers = Array.from({ length: 6 }, (_, i) => ({
      id: i + 1,
      name: `P${i + 1}`,
      protocol: 'anthropic',
      baseUrl: `https://gw${i + 1}.example/v1`,
      models: [] as string[],
    }))

    let inFlight = 0
    let peak = 0
    const releases: (() => void)[] = []
    mockGet.mockImplementation((url: string) => {
      if (url === '/api/providers') return Promise.resolve({ providers })
      inFlight++
      peak = Math.max(peak, inFlight)
      return new Promise((resolve) => {
        releases.push(() => {
          inFlight--
          resolve({ models: ['m'] })
        })
      })
    })

    mountPicker()
    await flushPromises()

    // Three started, the rest wait for a slot.
    expect(peak).toBe(3)
    expect(releases).toHaveLength(3)

    // Draining one slot admits exactly one more.
    releases.shift()!()
    await flushPromises()
    expect(releases).toHaveLength(3)
    expect(peak).toBe(3)
  })
})
