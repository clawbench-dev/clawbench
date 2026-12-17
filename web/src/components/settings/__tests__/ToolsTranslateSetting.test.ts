import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'

const mockPatch = vi.fn()
const mockLoadConfig = vi.fn()
const mockToastShow = vi.fn()
const mockServerConfig = ref<Record<string, unknown>>({})

vi.mock('@/utils/api', () => ({
  apiPatch: (...args: unknown[]) => mockPatch(...args),
  apiGet: vi.fn(),
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ serverConfig: mockServerConfig, loadConfig: mockLoadConfig }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The picker is exercised by its own test; here it only reports a choice.
vi.mock('@/components/settings/HelperModelPicker.vue', () => ({
  default: {
    name: 'HelperModelPicker',
    props: ['open', 'scene', 'sceneLabel'],
    emits: ['update:open', 'picked'],
    template: '<div class="picker-stub" />',
  },
}))

import ToolsTranslateSetting from '@/components/settings/ToolsTranslateSetting.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          helperModelFollowGeneral: '跟随通用辅助模型',
          helperSceneTranslate: '翻译',
          helperSceneTranslateDesc: '议题、合并请求、表格、网页预览、邮件正文和 PDF 的翻译',
        },
      },
    },
  },
})

function mountPage() {
  return mount(ToolsTranslateSetting, { global: { plugins: [i18n] } })
}

// 翻译只有一个场景、一个模型：文本（议题 / 合并请求 / 表格 / 网页预览）、邮件
// 正文、PDF 译文都用它。曾经拆成「文本翻译」「邮件翻译」两个 —— 那会让用户配
// 两遍，还可能配成两个不一样的，而它们要的是同一件事。
describe('ToolsTranslateSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockServerConfig.value = { helper_model: { provider_id: 1, model: 'gpt-4o-mini' } }
    mockPatch.mockResolvedValue({})
  })

  it('shows exactly one row, for the single translate scene', () => {
    const wrapper = mountPage()
    const rows = wrapper.findAll('[data-scene]')
    expect(rows.length).toBe(1)
    expect(rows[0].attributes('data-scene')).toBe('translate')
  })

  it('says it follows the general model until it has its own', () => {
    const wrapper = mountPage()
    expect(wrapper.find('[data-scene="translate"]').text()).toContain('跟随通用辅助模型')
  })

  it('writes the choice under helper_model.tasks.translate', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-action="pick-translate"]').trigger('click')
    wrapper.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', {
      providerId: 5,
      model: 'gpt-4o',
    })
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks: { translate: { provider_id: 5, model: 'gpt-4o' } } },
    })
    expect(mockLoadConfig).toHaveBeenCalled()
  })

  it('clears the scene when told to follow the general model', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-action="pick-translate"]').trigger('click')
    wrapper.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', {
      providerId: null,
      model: '',
    })
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks: { translate: null } },
    })
  })

  // 老的两个场景键不该再出现在这一页上（配置里若还留着，也不影响 —— 场景表里
  // 已经没有它们了）。
  it('does not offer the retired text/mail translate scenes', () => {
    const wrapper = mountPage()
    expect(wrapper.find('[data-scene="text_translate"]').exists()).toBe(false)
    expect(wrapper.find('[data-scene="mail_translate"]').exists()).toBe(false)
  })
})
