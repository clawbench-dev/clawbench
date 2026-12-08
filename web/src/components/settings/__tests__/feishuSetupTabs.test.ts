import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { reactive } from 'vue'
import SettingsGroupPanel from '@/components/settings/SettingsGroupPanel.vue'
import type { GroupPanelConfig } from '@/components/settings/settingsFieldMap'

/**
 * Feishu setup is split into two tabs, mirroring DingTalk: the scan tab shows
 * only the QR panel, the manual tab only the credential fields.
 *
 * Why this exists as a test: with both on screen the App ID appears twice (once
 * typed, once written by the scan), and the user has no way to tell which value
 * is authoritative. The split is the fix, so the two halves must never both
 * render at once — and a search must still reach the hidden one.
 */

const localValues = reactive<Record<string, unknown>>({})

vi.mock('@/composables/usePanelSnapshot', () => ({
  usePanelSnapshot: () => ({
    localValues,
    saving: { value: false },
    serverError: { value: '' },
    hotReloadWarning: { value: '' },
    hasFailedSave: { value: false },
    hasChanges: { value: false },
    canSave: { value: true },
    needsRestartHint: { value: false },
    initSnapshot: vi.fn(),
    handleSave: vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [], changedKeys: [], failed: false }),
  }),
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: vi.fn().mockResolvedValue(true) }),
}))

vi.mock('@/utils/api', () => ({ apiPost: vi.fn().mockResolvedValue(undefined) }))

const i18n = createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } })

/** The push panel's shape: a mode selector plus per-mode credentials. */
function pushPanel(): GroupPanelConfig {
  return {
    panelId: 'push',
    entrySelector: { labelKey: 'settings.items.pushMode', key: 'push_mode', type: 'select', source: 'server', options: [] },
    commonFields: [],
    optionSubFields: [
      { when: 'dingtalk', fields: [{ labelKey: 'settings.items.dingtalkAppKey', key: 'dingtalk.app_key', type: 'text', source: 'server' }] },
      { when: 'feishu', fields: [{ labelKey: 'settings.items.feishuAppId', key: 'feishu.app_id', type: 'text', source: 'server' }] },
    ],
  }
}

function mountPanel(searchKeys?: string[]) {
  return mount(SettingsGroupPanel, {
    props: { config: pushPanel(), showTitle: false, ...(searchKeys ? { searchKeys } : {}) },
    global: {
      plugins: [i18n],
      stubs: {
        SettingsItem: {
          name: 'SettingsItem',
          props: ['label', 'settingKey'],
          inheritAttrs: false,
          template: '<div class="row" :data-key="settingKey ?? $attrs[\'data-settings-key\']"><slot /></div>',
        },
        BottomSheet: { template: '<div />' },
        ChevronRight: { template: '<span>></span>' },
        RefreshCw: { template: '<span />' },
        WeChatLoginPanel: { template: '<div />' },
        DingTalkLoginPanel: { template: '<div data-stub="dingtalk-scan" />' },
        FeishuLoginPanel: { template: '<div data-stub="feishu-scan" />' },
      },
    },
  })
}

const rowKeys = (wrapper: ReturnType<typeof mountPanel>) =>
  wrapper.findAll('.row').map((w) => w.attributes('data-key'))

describe('SettingsGroupPanel — Feishu scan/manual split', () => {
  beforeEach(() => {
    for (const k of Object.keys(localValues)) delete localValues[k]
    localValues.push_mode = 'feishu'
  })

  it('opens on the scan tab with only the QR panel', () => {
    const wrapper = mountPanel()
    expect(wrapper.find('[data-stub="feishu-scan"]').exists()).toBe(true)
    // The credentials the QR flow writes are not typed in by hand, so they must
    // not sit next to the QR: that is the "which App ID wins?" confusion.
    expect(rowKeys(wrapper)).not.toContain('feishu.app_id')
  })

  it('the manual tab swaps the QR panel for the credential rows', async () => {
    const wrapper = mountPanel()
    await wrapper.find('[data-tab="manual"]').trigger('click')

    expect(wrapper.find('[data-stub="feishu-scan"]').exists()).toBe(false)
    expect(rowKeys(wrapper)).toContain('feishu.app_id')
  })

  it('the QR panel comes back when the scan tab is chosen again', async () => {
    const wrapper = mountPanel()
    await wrapper.find('[data-tab="manual"]').trigger('click')
    await wrapper.find('[data-tab="scan"]').trigger('click')

    expect(wrapper.find('[data-stub="feishu-scan"]').exists()).toBe(true)
    expect(rowKeys(wrapper)).not.toContain('feishu.app_id')
  })

  it('a search bypasses the tab so the hidden credential is still findable', () => {
    // Searching for the App ID while the scan tab shows must land on the field,
    // otherwise the search result points at nothing.
    const wrapper = mountPanel(['feishu.app_id'])
    expect(rowKeys(wrapper)).toContain('feishu.app_id')
  })

  it('the Feishu tabs and panel only exist for the Feishu mode', () => {
    // DingTalk has tabs of its own under the same attribute, so the assertion
    // is about the Feishu panel and the credentials, not about `data-tab`.
    localValues.push_mode = 'dingtalk'
    const wrapper = mountPanel()
    expect(wrapper.find('[data-stub="feishu-scan"]').exists()).toBe(false)
    expect(rowKeys(wrapper)).not.toContain('feishu.app_id')
  })
})
