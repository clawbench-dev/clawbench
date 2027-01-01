import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const mockGet = vi.fn()
const mockPost = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockGet(...args),
  apiPost: (...args: unknown[]) => mockPost(...args),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import ProviderModelsPicker from '@/components/settings/ProviderModelsPicker.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          providerModelsTitle: '选择可用模型',
          providerModelsSearch: '搜索模型',
          providerModelsLoading: '正在获取模型…',
          providerModelsFromLive: '来自端点实测',
          providerModelsFromCatalog: '来自权威目录',
          providerModelsEmpty: '未能获取模型列表',
          providerModelsSelected: '已选 {count} 个',
          providerModelsNoMatch: '没有匹配的模型',
          providerModelsCustom: '自定义',
          providerModelsAdd: '添加',
          providerModelsAll: '全选',
          providerModelsClear: '清空',
          providerModelsStar: '设为默认模型',
          providerModelsUnstar: '取消默认',
          providerModelTestHint: '测试该模型',
          providerModelTestOk: '{model} · {ms} 毫秒',
          providerModelTestFail: '{model}：{reason}',
          providerTestFailed: '连接失败',
          providerModelContextWindow: '上下文窗口',
          providerModelContextWindowHint: '提示',
          providerModelContextWindowReported: '端点上报：{value}',
          providerModelContextWindowCatalog: '模型目录其他提供商最常见值：{value}',
          providerModelContextWindowPlaceholder: 'token，如 128000',
          providerModelContextWindowUnknown: '暂无最大上下文信息，可留空或手填',
          providerModelSubHint: '勾选后可设置上下文窗口与视觉',
          providerModelVision: '视觉',
          providerModelVisionHint: '提示',
          providerModelVisionManual: '当前：手动指定',
          providerModelVisionCatalogYes: '当前：模型目录判定支持',
          providerModelVisionCatalogNo: '当前：模型目录判定不支持',
          providerModelVisionCatalogUnknown: '当前：模型目录不认识这个模型，按不支持处理',
        },
      },
    },
  },
})

const probe = { protocol: 'openai', baseUrl: 'https://x/v1', apiKey: 'sk-draft', authMode: 'bearer', wireApi: 'chat' }

function mountPicker(props: Record<string, unknown> = {}) {
  return mount(ProviderModelsPicker, {
    props: {
      active: true,
      providerId: 1,
      selected: [],
      defaultModel: '',
      probe,
      ...props,
    },
    global: {
      plugins: [i18n],
    },
  })
}

describe('ProviderModelsPicker', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGet.mockResolvedValue({ models: ['m-a', 'm-b'], source: 'live' })
    mockPost.mockResolvedValue({ ok: true, status: 200, latencyMs: 320 })
  })

  it('loads the endpoint list and reports its source', async () => {
    const wrapper = mountPicker()
    await flushPromises()
    expect(mockGet).toHaveBeenCalledWith('/api/providers/1/models')
    expect(wrapper.text()).toContain('来自端点实测')
    expect(wrapper.findAll('.models-row')).toHaveLength(2)
  })

  it('toggles a model on and off', async () => {
    const wrapper = mountPicker()
    await flushPromises()

    await wrapper.find('.models-check').trigger('click')
    expect(wrapper.emitted('update:selected')?.[0]).toEqual([['m-a']])

    await wrapper.setProps({ selected: ['m-a'] })
    await wrapper.findAll('.models-check')[0].trigger('click')
    expect(wrapper.emitted('update:selected')?.[1]).toEqual([[]])
  })

  it('keeps a saved id that the endpoint no longer lists', async () => {
    const wrapper = mountPicker({ selected: ['legacy-model'] })
    await flushPromises()
    const ids = wrapper.findAll('.models-id').map(n => n.text())
    expect(ids).toContain('legacy-model')
  })

  it('renders a price tag for ids the catalog knows (issue #643)', async () => {
    mockGet.mockResolvedValue({
      models: ['glm-5.2', 'unknown-model'],
      prices: { 'glm-5.2': { input: 1.4, output: 4.4 } },
      source: 'live',
    })
    const wrapper = mountPicker()
    await flushPromises()

    const tags = wrapper.findAll('.models-price')
    expect(tags).toHaveLength(1)
    expect(tags[0].text()).toBe('$1.4 / $4.4')
  })

  it('marks a reseller consensus price with a tilde', async () => {
    mockGet.mockResolvedValue({
      models: ['qmodel'],
      prices: { qmodel: { input: 0.4, output: 1.6, approx: true } },
      source: 'live',
    })
    const wrapper = mountPicker()
    await flushPromises()

    expect(wrapper.find('.models-price').text()).toBe('~$0.4 / $1.6')
  })

  it('shows no tag when the response carries no prices', async () => {
    const wrapper = mountPicker()
    await flushPromises()
    expect(wrapper.findAll('.models-price')).toHaveLength(0)
  })

  it('adds a typed model id', async () => {
    const wrapper = mountPicker()
    await flushPromises()

    await wrapper.find('.models-custom-input').setValue('custom-model')
    await wrapper.find('.models-custom .fbtn').trigger('click')
    expect(wrapper.emitted('update:selected')?.[0]).toEqual([['custom-model']])
  })

  it('filters the list', async () => {
    const wrapper = mountPicker()
    await flushPromises()
    await wrapper.find('.models-search .search-pill input').setValue('m-b')
    expect(wrapper.findAll('.models-row')).toHaveLength(1)
    expect(wrapper.find('.models-id').text()).toBe('m-b')
  })

  it('selects everything visible and clears the whole set', async () => {
    const wrapper = mountPicker({ selected: ['m-a'] })
    await flushPromises()

    const bulk = wrapper.findAll('.models-bulk')
    await bulk[0].trigger('click')
    expect(wrapper.emitted('update:selected')?.[0]).toEqual([['m-a', 'm-b']])

    await bulk[1].trigger('click')
    expect(wrapper.emitted('update:selected')?.[1]).toEqual([[]])
  })

  it('sets the default model from the row, and unsets it on a second tap', async () => {
    const wrapper = mountPicker({ selected: ['m-a', 'm-b'], defaultModel: 'm-a' })
    await flushPromises()

    const stars = wrapper.findAll('.models-star')
    await stars[1].trigger('click')
    expect(wrapper.emitted('update:defaultModel')?.[0]).toEqual(['m-b'])

    await wrapper.setProps({ defaultModel: 'm-b' })
    await stars[1].trigger('click')
    expect(wrapper.emitted('update:defaultModel')?.[1]).toEqual([''])
  })

  it('only lets a picked model be the default', async () => {
    const wrapper = mountPicker()
    await flushPromises()
    expect(wrapper.findAll('.models-star').every((b) => b.attributes('disabled') !== undefined)).toBe(true)
  })

  it('probes one model with the values on screen and reports the latency', async () => {
    const wrapper = mountPicker()
    await flushPromises()

    await wrapper.find('[data-model-test="m-a"]').trigger('click')
    await flushPromises()

    // The unsaved draft rides along: the endpoint/key being tested is the one
    // on screen, not necessarily the one already stored.
    expect(mockPost).toHaveBeenCalledWith(
      '/api/providers/test',
      expect.objectContaining({
        id: 1,
        model: 'm-a',
        protocol: 'openai',
        baseUrl: 'https://x/v1',
        apiKey: 'sk-draft',
        authMode: 'bearer',
        wireApi: 'chat',
      }),
      expect.objectContaining({ timeoutMs: 45_000 }),
    )
    expect(wrapper.find('.models-result--ok').text()).toContain('320')
  })

  it('shows the upstream reason when a probe fails', async () => {
    mockPost.mockResolvedValue({ ok: false, status: 404, error: 'HTTP 404: model not found' })
    const wrapper = mountPicker()
    await flushPromises()

    await wrapper.find('[data-model-test="m-b"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('.models-result--fail').text()).toContain('model not found')
  })

  it('drops a verdict when its model is deselected', async () => {
    const wrapper = mountPicker({ selected: ['m-a'] })
    await flushPromises()

    await wrapper.find('[data-model-test="m-a"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.models-result').exists()).toBe(true)

    await wrapper.setProps({ selected: [] })
    await flushPromises()
    expect(wrapper.find('.models-result').exists()).toBe(false)
  })

  it('clears verdicts on re-entry (a stale result cannot describe a new draft)', async () => {
    const wrapper = mountPicker()
    await flushPromises()

    await wrapper.find('[data-model-test="m-a"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.models-result').exists()).toBe(true)

    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    await flushPromises()

    expect(wrapper.find('.models-result').exists()).toBe(false)
  })

  it('discards a probe that answers after the view was re-entered', async () => {
    const first = deferred<{ ok: boolean; latencyMs: number }>()
    mockPost.mockReturnValueOnce(first.promise)

    const wrapper = mountPicker()
    await flushPromises()
    await wrapper.find('[data-model-test="m-a"]').trigger('click')

    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    await flushPromises()

    first.resolve({ ok: true, latencyMs: 999 })
    await flushPromises()

    expect(wrapper.find('.models-result').exists()).toBe(false)
    // And the panel is not left believing a probe is still running.
    expect(wrapper.find('[data-model-test="m-a"]').attributes('disabled')).toBeUndefined()
  })

  it('keeps the context window and vision toggle on a second line under the id', async () => {
    const wrapper = mountPicker({ selected: ['m-a'] })
    await flushPromises()

    const row = wrapper.find('.models-row')
    const sub = row.find('.models-row-sub')
    expect(sub.exists()).toBe(true)
    expect(sub.find('[data-model-window="m-a"]').exists()).toBe(true)
    expect(sub.find('[data-model-vision="m-a"]').text()).toBe('视觉')
    // The id row itself no longer carries them.
    expect(row.find('.models-id').exists()).toBe(true)
  })

  it('labels the context-window input so the box is self-explanatory', async () => {
    const wrapper = mountPicker({ selected: ['m-a'] })
    await flushPromises()

    const label = wrapper.find('.models-sub-label')
    expect(label.text()).toBe('上下文窗口')
    expect(label.attributes('for')).toBe('model-window-m-a')
    expect(wrapper.find('[data-model-window="m-a"]').attributes('id')).toBe('model-window-m-a')
  })

  it('gives every row the same two-line shape, selected or not', async () => {
    const wrapper = mountPicker({ selected: ['m-a'] })
    await flushPromises()

    const rows = wrapper.findAll('.models-row')
    expect(rows).toHaveLength(2)
    expect(rows.every((r) => r.find('.models-row-sub').exists())).toBe(true)
    // The unselected row keeps the second line with a hint instead of collapsing.
    expect(rows[1].find('.models-row-sub').text()).toBe('勾选后可设置上下文窗口与视觉')
    expect(rows[1].find('[data-model-window]').exists()).toBe(false)
  })

  it('says so when no context window is known for a selected model', async () => {
    const wrapper = mountPicker({ selected: ['m-a'] })
    await flushPromises()
    expect(wrapper.find('.models-sub-hint').text()).toBe('暂无最大上下文信息，可留空或手填')

    mockGet.mockResolvedValue({ models: ['m-a'], modelWindows: { 'm-a': 1000000 }, source: 'live' })
    const known = mountPicker({ selected: ['m-a'] })
    await flushPromises()
    expect(known.find('.models-sub-hint').exists()).toBe(false)
  })

  it('shows a vision toggle on selected rows, defaulting to the catalog and emitting overrides', async () => {
    mockGet.mockResolvedValue({
      models: ['m-a', 'm-b'],
      catalogVision: { 'm-a': true, 'm-b': false },
      source: 'live',
    })
    const wrapper = mountPicker({ selected: ['m-a', 'm-b'] })
    await flushPromises()

    const buttons = wrapper.findAll('[data-model-vision]')
    expect(buttons).toHaveLength(2)
    expect(buttons[0].classes()).toContain('models-vision--on')
    expect(buttons[1].classes()).not.toContain('models-vision--on')

    // Clicking stores the opposite of what is shown as an explicit override.
    await buttons[0].trigger('click')
    expect(wrapper.emitted('update:visionOverrides')?.[0]).toEqual([{ 'm-a': false }])
    await buttons[1].trigger('click')
    expect(wrapper.emitted('update:visionOverrides')?.[1]).toEqual([{ 'm-b': true }])
  })

  it('lets a manual override outrank the catalog default on the vision toggle', async () => {
    mockGet.mockResolvedValue({
      models: ['m-a'],
      catalogVision: { 'm-a': false },
      source: 'live',
    })
    const wrapper = mountPicker({ selected: ['m-a'], visionOverrides: { 'm-a': true } })
    await flushPromises()

    const button = wrapper.find('[data-model-vision]')
    expect(button.classes()).toContain('models-vision--on')
    expect(button.attributes('title')).toContain('当前：手动指定')
  })

  it('treats a model the catalog does not know as vision-less by default', async () => {
    mockGet.mockResolvedValue({ models: ['unknown'], catalogVision: {}, source: 'live' })
    const wrapper = mountPicker({ selected: ['unknown'] })
    await flushPromises()

    const button = wrapper.find('[data-model-vision]')
    expect(button.classes()).not.toContain('models-vision--on')
    expect(button.attributes('title')).toContain('模型目录不认识这个模型')
  })

  it('shows a context-window input on selected rows and emits the edited map', async () => {
    const wrapper = mountPicker({ selected: ['m-a'], contextWindows: { 'm-a': 128000 } })
    await flushPromises()

    const inputs = wrapper.findAll('[data-model-window]')
    expect(inputs).toHaveLength(1)
    expect((inputs[0].element as HTMLInputElement).value).toBe('128000')

    await inputs[0].setValue('256000')
    expect(wrapper.emitted('update:contextWindows')?.at(-1)).toEqual([{ 'm-a': 256000 }])

    // Clearing the field removes the configured value (falls back to the
    // endpoint report / catalog) instead of saving a zero.
    await inputs[0].setValue('')
    expect(wrapper.emitted('update:contextWindows')?.at(-1)).toEqual([{}])
  })

  it('shows the endpoint-reported window as the placeholder when none is configured', async () => {
    mockGet.mockResolvedValue({
      models: ['m-a'],
      modelWindows: { 'm-a': 1000000 },
      source: 'live',
    })
    const wrapper = mountPicker({ selected: ['m-a'], contextWindows: {} })
    await flushPromises()

    const input = wrapper.find('[data-model-window]')
    expect((input.element as HTMLInputElement).value).toBe('')
    expect(input.attributes('placeholder')).toBe('1000000')
  })

  it('shows the catalog consensus as the placeholder when neither configured nor reported', async () => {
    mockGet.mockResolvedValue({
      models: ['m-a'],
      catalogWindows: { 'm-a': 200000 },
      source: 'live',
    })
    const wrapper = mountPicker({ selected: ['m-a'], contextWindows: {} })
    await flushPromises()

    const input = wrapper.find('[data-model-window]')
    expect((input.element as HTMLInputElement).value).toBe('')
    expect(input.attributes('placeholder')).toBe('200000')
    expect(input.attributes('title')).toContain('模型目录其他提供商最常见值：200000')
  })

  it('prefers the endpoint-reported window over the catalog consensus in the placeholder', async () => {
    mockGet.mockResolvedValue({
      models: ['m-a'],
      modelWindows: { 'm-a': 1000000 },
      catalogWindows: { 'm-a': 200000 },
      source: 'live',
    })
    const wrapper = mountPicker({ selected: ['m-a'], contextWindows: {} })
    await flushPromises()

    const input = wrapper.find('[data-model-window]')
    expect(input.attributes('placeholder')).toBe('1000000')
    expect(input.attributes('title')).toContain('端点上报：1000000')
  })

  it('hides the probe when the form has nothing to probe with (create mode)', async () => {
    // Rows still render from the endpoint list; only the probe is unavailable,
    // so the assertion must have rows to be about.
    const wrapper = mountPicker({ probe: null })
    await flushPromises()
    expect(wrapper.findAll('.models-row')).toHaveLength(2)
    expect(wrapper.findAll('[data-model-test]').every((b) => b.attributes('disabled') !== undefined)).toBe(true)
  })
})

/** A promise plus its resolver, for holding one probe open across a re-entry. */
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => {
    resolve = r
  })
  return { promise, resolve }
}
