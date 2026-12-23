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

// The picker is exercised by its own test; here it only has to report a choice.
vi.mock('@/components/settings/HelperModelPicker.vue', () => ({
  default: {
    name: 'HelperModelPicker',
    props: ['open', 'scene', 'sceneLabel'],
    emits: ['update:open', 'picked'],
    template: '<div class="picker-stub" />',
  },
}))

import HelperModelSetting from '@/components/settings/HelperModelSetting.vue'
import {
  isHelperModelReminderDismissed,
  resetHelperModelReminder,
  shouldRemindHelperModelUnconfigured,
} from '@/utils/helperModelReminder'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          helperModelDesc: '说明',
          helperModelGeneral: '通用辅助模型',
          helperModelGeneralDesc: '兜底',
          helperModelNotPicked: '还没选模型',
          helperModelPickScene: '用哪个模型',
          helperModelFollowGeneral: '跟随通用辅助模型',
          helperModelOwnCount: '已单独配 {own} / {total}',
          helperModelClearAll: '全部用同一个',
          helperModelBannerText: '还没有配置通用辅助模型，相关功能用不了',
          helperModelBannerDismiss: '不再提醒',
          helperModelBannerGo: '去配置',
          helperSceneTtsSummary: '语音朗读摘要',
          helperSceneTtsSummaryDesc: '朗读用',
          helperSceneNextStep: '下一步建议',
          helperSceneNextStepDesc: '建议',
          helperSceneAutoRename: '自动命名',
          helperSceneAutoRenameDesc: '自动命名',
          helperSceneAppAsk: '顺便问问',
          helperSceneAppAskDesc: '提问',
          helperSceneMeetingMinutes: '会议纪要',
          helperSceneMeetingMinutesDesc: '纪要',
          helperSceneSmsSummary: '短信摘要',
          helperSceneSmsSummaryDesc: '短信',
          helperSceneSttEnhance: '语音识别增强',
          helperSceneSttEnhanceDesc: '增强',
          helperSceneTranslate: '翻译',
          helperSceneTranslateDesc: '翻译',
          helperSceneSelfImprove: '自我提升模型',
          helperSceneSelfImproveDesc: '整理',
          helperSceneSmsSummary: '短信摘要',
          helperSceneSmsSummaryDesc: '短信',
        },
      },
    },
  },
})

function mountPage() {
  return mount(HelperModelSetting, { global: { plugins: [i18n] } })
}

describe('HelperModelSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockServerConfig.value = { helper_model: { provider_id: 1, model: 'gpt-4o-mini' } }
    mockPatch.mockResolvedValue({})
  })

  it('lists all 9 scenes, each with its own row', () => {
    const wrapper = mountPage()
    const rows = wrapper.findAll('[data-scene]')
    expect(rows.length).toBe(9)
    expect(rows.map((r) => r.attributes('data-scene'))).toEqual([
      'tts_summary', 'next_step', 'auto_rename', 'app_ask',
      'meeting_minutes', 'stt_enhance', 'translate', 'self_improve', 'sms_summary',
    ])
  })

  it('says a scene follows the general model until it has its own', () => {
    const wrapper = mountPage()
    expect(wrapper.find('[data-scene="next_step"]').text()).toContain('跟随通用辅助模型')
  })

  it('shows the count of scenes that have their own model', () => {
    mockServerConfig.value = {
      helper_model: {
        provider_id: 1,
        model: 'general',
        tasks: { auto_rename: { provider_id: 9, model: 'm' } },
      },
    }
    const wrapper = mountPage()
    expect(wrapper.text()).toContain('已单独配 1 / 9')
  })

  it('writes a scene choice under helper_model.tasks.<scene>', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-scene="next_step"] .helper-pick').trigger('click')
    wrapper.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', {
      providerId: 5,
      model: 'gpt-4o',
    })
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks: { next_step: { provider_id: 5, model: 'gpt-4o' } } },
    })
    expect(mockLoadConfig).toHaveBeenCalled()
  })

  it('clears a scene when it is told to follow the general model', async () => {
    const wrapper = mountPage()
    await wrapper.find('[data-scene="next_step"] .helper-pick').trigger('click')
    wrapper.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', {
      providerId: null,
      model: '',
    })
    await flushPromises()

    // null (not an empty object): the scene's own entry is dropped, so it falls
    // back to the general model instead of pinning an empty provider id.
    expect(mockPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks: { next_step: null } },
    })
  })

  it('writes provider_id: null when the general model is cleared', async () => {
    const wrapper = mountPage()
    await wrapper.find('.helper-pick').trigger('click')
    wrapper.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', {
      providerId: null,
      model: '',
    })
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { provider_id: null, model: '' },
    })
  })

  // 「全部用同一个」= 清掉每个场景自己的配置 —— 所以它发的是一条 clear 指令，
  // 不是给每个场景各发一条赋值（那会让每行都显示成"单独配了"）。
  it('clears every scene with one request when 全部用同一个 is pressed', async () => {
    mockServerConfig.value = {
      helper_model: {
        provider_id: 1,
        model: 'general',
        tasks: { next_step: { provider_id: 9, model: 'm1' }, session_title: { provider_id: 9, model: 'm2' } },
      },
    }
    const wrapper = mountPage()
    await wrapper.find('[data-action="clear-all"]').trigger('click')
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks_cleared: true },
    })
  })

  it('disables 全部用同一个 when no scene has its own model', () => {
    const wrapper = mountPage()
    expect(wrapper.find('[data-action="clear-all"]').attributes('disabled')).toBeDefined()
  })

  it('warns on the page while no general model is configured', () => {
    mockServerConfig.value = { helper_model: {} }
    const wrapper = mountPage()
    expect(wrapper.find('[data-role="unconfigured-banner"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('还没有配置通用辅助模型')
  })

  it('drops the warning once the general model is set', () => {
    const wrapper = mountPage()
    expect(wrapper.find('[data-role="unconfigured-banner"]').exists()).toBe(false)
  })

  // 「不再提醒」：用户点了就不再弹对话框，但这条常驻提示还在（提示是状态，
  // 不是打扰）。
  it('offers 不再提醒 and remembers the choice', async () => {
    resetHelperModelReminder()
    mockServerConfig.value = { helper_model: {} }
    const wrapper = mountPage()
    expect(wrapper.find('[data-action="dismiss-reminder"]').exists()).toBe(true)

    await wrapper.find('[data-action="dismiss-reminder"]').trigger('click')

    expect(isHelperModelReminderDismissed()).toBe(true)
    // 常驻提示仍在：用户说了"别再打断我"，不是"别告诉我还有件事没做"。
    expect(wrapper.find('[data-role="unconfigured-banner"]').exists()).toBe(true)
    // 弹窗不再出现。
    expect(shouldRemindHelperModelUnconfigured({ helper_model: {} })).toBe(false)
  })
})
