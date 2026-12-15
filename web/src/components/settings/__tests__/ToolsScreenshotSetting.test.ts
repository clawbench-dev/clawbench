import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { reactive } from 'vue'

// `localConfig` is a module-level `reactive` object (not a ref) in the real
// composable — mocking it as a ref silently makes the component read
// `undefined` and fall back to the default binding.
const mockLocalConfig = reactive<Record<string, unknown>>({
  screenshotHotkeyEnabled: true,
  screenshotHotkey: 'Ctrl+Shift+A',
})
const mockSetLocalConfig = vi.fn()

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    localConfig: mockLocalConfig,
    setLocalConfig: mockSetLocalConfig,
  }),
}))

const mockNative: { value: Record<string, unknown> | undefined } = { value: undefined }

vi.mock('@/utils/clawbenchNative', () => ({
  getNative: () => mockNative.value,
}))

import ToolsScreenshotSetting from '@/components/settings/ToolsScreenshotSetting.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          screenshotHotkeyEnabled: '启用截图快捷键',
          screenshotHotkeyEnabledDesc: '关闭后释放全局快捷键',
          screenshotHotkey: '截图快捷键',
          screenshotHotkeyDesc: '在任意界面按下即可框选截图',
          toolsScreenshotDesktopOnly: '截图快捷键只在桌面客户端生效',
        },
      },
    },
  },
})

function mountPage() {
  return mount(ToolsScreenshotSetting, { global: { plugins: [i18n] } })
}

// 快捷键是这个工具唯一能调的设置，两行在**任何**环境下都显示。
// 曾经它们在浏览器里整块不渲染（`rows` 为空），用户看到的就是「工具页里怎么
// 没有截图快捷键」——功能看起来像被删掉了。浏览器里全局快捷键确实不可能生效
// （网页抢不到页面之外的按键），但那是「按不了」，不是「没有这项设置」，
// 所以改成：照常显示已保存的绑定，只把控件置灰，并说清只在客户端生效。
describe('ToolsScreenshotSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockLocalConfig.value = { screenshotHotkeyEnabled: true, screenshotHotkey: 'Ctrl+Shift+A' }
  })

  afterEach(() => {
    mockNative.value = undefined
  })

  describe('plain browser (no desktop shell bridge)', () => {
    it('still shows both rows instead of hiding the whole section', () => {
      mockNative.value = undefined
      const wrapper = mountPage()
      expect(wrapper.findAll('.tools-screenshot-row').length).toBe(2)
      expect(wrapper.text()).toContain('启用截图快捷键')
      expect(wrapper.text()).toContain('截图快捷键')
    })

    it('shows the saved binding, formatted for humans', () => {
      mockNative.value = undefined
      const wrapper = mountPage()
      const box = wrapper.find('[data-setting-key="screenshotHotkey"]')
      expect((box.element as HTMLInputElement).value).toBe('Ctrl+Shift+A')
    })

    it('disables both controls, so they do not look usable', () => {
      mockNative.value = undefined
      const wrapper = mountPage()
      const toggle = wrapper.find('[data-setting-key="screenshotHotkeyEnabled"]')
      const box = wrapper.find('[data-setting-key="screenshotHotkey"]')
      expect((toggle.element as HTMLInputElement).disabled).toBe(true)
      expect((box.element as HTMLInputElement).disabled).toBe(true)
    })

    it('says the shortcut only takes effect in the desktop client', () => {
      mockNative.value = undefined
      const wrapper = mountPage()
      expect(wrapper.find('.tools-screenshot-note').text()).toContain('桌面客户端')
    })
  })

  describe('desktop shell (bridge present)', () => {
    beforeEach(() => {
      mockNative.value = { getScreenshotHotkey: vi.fn() }
    })

    it('leaves both controls usable', () => {
      const wrapper = mountPage()
      const toggle = wrapper.find('[data-setting-key="screenshotHotkeyEnabled"]')
      const box = wrapper.find('[data-setting-key="screenshotHotkey"]')
      expect((toggle.element as HTMLInputElement).disabled).toBe(false)
      expect((box.element as HTMLInputElement).disabled).toBe(false)
    })

    it('does not show the desktop-only note', () => {
      const wrapper = mountPage()
      expect(wrapper.find('.tools-screenshot-note').exists()).toBe(false)
    })

    it('writes the toggle through setLocalConfig', async () => {
      const wrapper = mountPage()
      await wrapper.find('[data-setting-key="screenshotHotkeyEnabled"]').setValue(false)
      expect(mockSetLocalConfig).toHaveBeenCalledWith('screenshotHotkeyEnabled', false)
    })
  })
})
