import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref, reactive } from 'vue'
import SettingsGroupPanel from '@/components/settings/SettingsGroupPanel.vue'
import type { GroupPanelConfig } from '@/components/settings/settingsFieldMap'

/**
 * 「在其他应用里也能语音输入」这一行只对桌面壳有意义（OS 级快捷键 + 往别的
 * 窗口模拟键入）。浏览器和手机端的原生桥里没有这个方法，以前这一行照样可点，
 * 点下去只是把本地开关翻过去、什么都不发生，看起来像功能没实现。现在没有这条
 * 桥时控件置灰，并且旧的点过的值也不当作打开。
 */

const localValues = reactive<Record<string, unknown>>({})
const mockHasChanges = vi.hoisted(() => ({ value: false }))

vi.mock('@/composables/usePanelSnapshot', () => ({
  usePanelSnapshot: () => ({
    localValues,
    saving: ref(false),
    serverError: ref(''),
    hotReloadWarning: ref(''),
    hasFailedSave: ref(false),
    hasChanges: mockHasChanges,
    canSave: ref(true),
    needsRestartHint: ref(false),
    initSnapshot: vi.fn(),
    handleSave: vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [], changedKeys: [], failed: false }),
  }),
}))

const localConfig = reactive<Record<string, unknown>>({})
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: vi.fn().mockReturnValue(undefined),
    localConfig,
    setLocalConfig: vi.fn(),
  }),
}))

vi.mock('@/composables/useSettingsNavigation', () => ({
  useSettingsNavigation: () => ({ registerGuard: vi.fn(), unregisterGuard: vi.fn() }),
}))

vi.mock('@/composables/useConnectivityTest', () => ({
  useConnectivityTest: () => ({ testing: ref(false), testResults: ref([]), runTests: vi.fn(), clearResults: vi.fn() }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: vi.fn() }),
}))

vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => ({ open: vi.fn(), effectiveOpen: ref(false), close: vi.fn() }),
}))

vi.mock('@/composables/useRagStatus', () => ({
  useRagStatus: () => ({
    status: ref({ available: false, mode: 'none', embedder_healthy: false, total_messages: 0, indexed_messages: 0, embedded_messages: 0 }),
    refresh: vi.fn(),
  }),
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: vi.fn().mockResolvedValue(true) }),
}))

vi.mock('@/composables/useRagRebuild', () => ({
  startRebuild: vi.fn(),
  rebuildStatus: ref({ kind: '', status: 'idle', phase: '', total: 0, processed: 0, progress_pct: 0, elapsed_ms: 0 }),
}))

vi.mock('@/utils/api', () => ({ apiPost: vi.fn().mockResolvedValue(undefined) }))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const mockAppMode = vi.hoisted(() => ({
  isAppMode: { value: false }, isDesktopApp: { value: false }, isHarmonyApp: { value: false },
}))
vi.mock('@/composables/useAppMode', () => ({
  useAppMode: () => ({ isAppMode: mockAppMode.isAppMode, isDesktopApp: mockAppMode.isDesktopApp }),
}))

vi.mock('@/composables/usePlatformDetect', () => ({
  usePlatformDetect: () => ({
    isElectron: { value: mockAppMode.isDesktopApp.value },
    isAndroidApp: { value: mockAppMode.isAppMode.value && !mockAppMode.isDesktopApp.value && !mockAppMode.isHarmonyApp.value },
    isHarmonyApp: mockAppMode.isHarmonyApp,
    isWebApp: { value: !mockAppMode.isAppMode.value },
    isNativeApp: { value: mockAppMode.isAppMode.value },
    isTouchPrimary: { value: false },
  }),
}))

vi.mock('@/composables/usePortForward', async () => {
  const { ref } = await import('vue')
  return {
    usePortForward: () => ({
      tunnelStatus: ref('unknown'), tunnelChecking: ref(false), tunnelMessage: ref(''),
      checkTunnelHealth: vi.fn(), sshInfo: ref(null), sshInfoResolved: { value: true },
      transportAllowsH2: ref(false), loadSSHInfo: vi.fn(), ports: ref([]),
      probingTunnel: ref(false), probeTunnelLink: vi.fn(), transportAnnotation: vi.fn(),
    }),
  }
})

// 桌面壳的原生桥：有 setCrossAppVoiceEnabled 才是能做的环境。
const nativeHolder = vi.hoisted(() => ({ current: undefined as Record<string, unknown> | undefined }))
vi.mock('@/utils/clawbenchNative', () => ({
  getNative: () => nativeHolder.current,
  reconnectTunnel: vi.fn(),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        panel: { saved: '配置已保存', saving: '保存中…', save: '保存', testing: '测试中…', testConnectivity: '测试连通性', needsRestartHint: '需要重启生效' },
        items: { crossAppVoice: '在其他应用里也能语音输入', crossAppVoiceDesc: '仅 Windows 桌面客户端生效' },
      },
    },
  },
})

function makeConfig(): GroupPanelConfig {
  return {
    panelId: 'stt',
    commonFields: [
      {
        labelKey: 'settings.items.crossAppVoice',
        descriptionKey: 'settings.items.crossAppVoiceDesc',
        key: 'crossAppVoice',
        type: 'switch',
        source: 'local',
      },
    ],
  }
}

let mounted: ReturnType<typeof mount>[] = []

function mountRow() {
  const wrapper = mount(SettingsGroupPanel, {
    props: { config: makeConfig(), showTitle: false },
    global: {
      plugins: [i18n],
      stubs: {
        SettingsItem: {
          name: 'SettingsItem',
          props: ['label', 'description', 'type', 'modelValue', 'disabled'],
          template: '<div class="mock-item" :data-key="label" />',
        },
        BottomSheet: { template: '<div><slot /></div>' },
        ChevronRight: { template: '<span>></span>' },
        RefreshCw: { template: '<span>↻</span>' },
      },
    },
  })
  mounted.push(wrapper)
  return wrapper
}

function rowOf(wrapper: ReturnType<typeof mount>) {
  return wrapper.findAllComponents({ name: 'SettingsItem' }).find(i => i.props('label') === '在其他应用里也能语音输入')
}

beforeEach(() => {
  for (const key of Object.keys(localConfig)) delete localConfig[key]
  nativeHolder.current = undefined
})

afterEach(() => {
  mounted.forEach(w => w.unmount())
  mounted = []
})

describe('crossAppVoice row', () => {
  it('is greyed out in a plain browser (no desktop shell), even if a value was stored', async () => {
    localConfig.crossAppVoice = true
    const wrapper = mountRow()
    await flushPromises()
    const row = rowOf(wrapper)
    expect(row).toBeTruthy()
    expect(row!.props('disabled')).toBe(true)
    // 以前在浏览器里点开的旧值不能显示成打开着。
    expect(row!.props('modelValue')).toBe(false)
  })

  it('stays clickable when the desktop shell can do it', async () => {
    nativeHolder.current = { setCrossAppVoiceEnabled: vi.fn().mockResolvedValue({ ok: true }) }
    localConfig.crossAppVoice = true
    const wrapper = mountRow()
    await flushPromises()
    const row = rowOf(wrapper)
    expect(row).toBeTruthy()
    expect(row!.props('disabled')).toBe(false)
    expect(row!.props('modelValue')).toBe(true)
  })
})
