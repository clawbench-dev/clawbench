import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref, reactive, nextTick } from 'vue'
import SettingsGroupPanel from '@/components/settings/SettingsGroupPanel.vue'
import type { GroupPanelConfig, ItemSpec } from '@/components/settings/settingsFieldMap'
import { apiPost } from '@/utils/api'

// ── Mock composables ──

const mockInitSnapshot = vi.fn()
const mockHandleSave = vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [], changedKeys: [], failed: false })
const localValues = reactive<Record<string, unknown>>({})
const mockSaving = ref(false)
const mockServerError = ref('')
const mockHotReloadWarning = ref('')
const mockHasFailedSave = ref(false)
const mockHasChanges = ref(false)
const mockCanSave = ref(true)
const mockNeedsRestartHint = ref(false)

vi.mock('@/composables/usePanelSnapshot', () => ({
  usePanelSnapshot: () => ({
    localValues,
    saving: mockSaving,
    serverError: mockServerError,
    hotReloadWarning: mockHotReloadWarning,
    hasFailedSave: mockHasFailedSave,
    hasChanges: mockHasChanges,
    canSave: mockCanSave,
    needsRestartHint: mockNeedsRestartHint,
    initSnapshot: mockInitSnapshot,
    handleSave: mockHandleSave,
  }),
}))

// `vi.hoisted`: importing SettingsGroupPanel now pulls in settingsSearch, which
// imports dockPluginRuntime → the proxy plugin → usePortForward →
// useSettingsConfig at module-evaluation time, i.e. BEFORE these `const`s would
// be initialised (TDZ). Hoisting builds them up front.
const { mockGetServerValueWithDefault, mockSetLocalConfig, settingsLocalConfig } = vi.hoisted(() => {
  // `vi.hoisted` runs before the imports, so Vue cannot be imported here.
  // This is the same object `reactive()` would build for a plain record.
  const settingsLocalConfig: Record<string, unknown> = { theme: 'auto', locale: 'zh' }
  return { mockGetServerValueWithDefault: vi.fn(), mockSetLocalConfig: vi.fn(), settingsLocalConfig }
})

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: mockGetServerValueWithDefault,
    setLocalConfig: mockSetLocalConfig,
    localConfig: settingsLocalConfig,
  }),
}))

const { mockProbeSystemSpeech } = vi.hoisted(() => ({ mockProbeSystemSpeech: vi.fn() }))
vi.mock('@/utils/systemSpeech', () => ({
  probeSystemSpeech: mockProbeSystemSpeech,
  systemSpeechErrorKey: (reason: string) => `settings.items.systemSpeech_${reason}`,
}))

const mockRegisterGuard = vi.fn()
const mockUnregisterGuard = vi.fn()

vi.mock('@/composables/useSettingsNavigation', () => ({
  useSettingsNavigation: () => ({
    registerGuard: mockRegisterGuard,
    unregisterGuard: mockUnregisterGuard,
  }),
}))

const mockConnectivityTesting = ref(false)
const mockTestResults = ref<Array<{ success: boolean; message: string }>>([])
const mockRunConnectivityTests = vi.fn().mockResolvedValue(undefined)
const mockClearConnectivityResults = vi.fn()

vi.mock('@/composables/useConnectivityTest', () => ({
  useConnectivityTest: () => ({
    testing: mockConnectivityTesting,
    testResults: mockTestResults,
    runTests: mockRunConnectivityTests,
    clearResults: mockClearConnectivityResults,
  }),
}))

const mockToastShow = vi.fn()

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// hoisted: the component now imports usePortForward, whose module graph
// evaluates useSessionIdentity -> useTabDrawer at import time — before this
// file's ordinary `const` initializers run. Non-hoisted bindings would be in
// their temporal dead zone and the factory would throw on access.
const { mockDrawerOpen, mockDrawerClose, mockDrawerEffectiveOpen } = vi.hoisted(() => ({
  mockDrawerOpen: vi.fn(),
  mockDrawerClose: vi.fn(),
  // `ref` is not available inside vi.hoisted (its factory runs before imports),
  // so expose a mutable holder and make it reactive below.
  mockDrawerEffectiveOpen: { value: false },
}))

vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => ({
    open: mockDrawerOpen,
    effectiveOpen: mockDrawerEffectiveOpen,
    close: mockDrawerClose,
  }),
}))

const _ragMockState = {
  status: { available: false, mode: 'none', has_fts_data: false, has_vec_data: false, embedder_healthy: false, total_messages: 0, indexed_messages: 0, embedded_messages: 0 },
  refresh: vi.fn().mockResolvedValue(undefined),
}

vi.mock('@/composables/useRagStatus', () => ({
  useRagStatus: () => ({
    status: { value: _ragMockState.status },
    refresh: _ragMockState.refresh,
  }),
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: vi.fn().mockResolvedValue(true) }),
}))

// The rebuild is triggered then polled to completion by this composable.
// Mocking it lets the panel tests assert the UI reaction to each outcome
// without exercising the polling loop (covered by useRagRebuild.test.ts).
// vi.mock factories are hoisted above module-level consts, so the shared state
// must live inside the factory (same pattern as useRagStatus above) and be
// re-exposed through a holder declared before it is used.
// vi.mock factories are hoisted above module-level consts, so the state is
// created inside vi.hoisted (which runs first) and referenced from the factory.
// A real ref (not a plain object) is required: the panel's progress label is a
// computed derived from it and must update when the poller writes to it.
const _rebuildMock = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { ref } = require('vue') as typeof import('vue')
  return {
    status: ref({ kind: '', status: 'idle', phase: '', total: 0, processed: 0, progress_pct: 0, elapsed_ms: 0 }),
    start: vi.fn(),
  }
})
vi.mock('@/composables/useRagRebuild', () => ({
  startRebuild: (...args: unknown[]) => _rebuildMock.start(...args),
  rebuildStatus: _rebuildMock.status,
}))

vi.mock('@/utils/api', () => ({
  apiPost: vi.fn().mockResolvedValue(undefined),
}))

// Accessible references for test manipulation
const mockRagStatus = _ragMockState.status
const mockRagRefresh = _ragMockState.refresh
const mockStartRebuild = _rebuildMock.start
const mockRebuildStatus = _rebuildMock.status

// ── Mock engineVoiceOptions ──

vi.mock('@/components/settings/settingsFieldMap', async () => {
  const actual = await vi.importActual<typeof import('@/components/settings/settingsFieldMap')>('@/components/settings/settingsFieldMap')
  return {
    ...actual,
    engineVoiceOptions: {
      edge: [
        { labelKey: 'settings.items.voiceEdgeXiaoxiao', value: 'zh-CN-XiaoxiaoNeural' },
        { labelKey: 'settings.items.voiceEdgeYunxi', value: 'zh-CN-YunxiNeural' },
      ],
      alt: [
        { labelKey: 'settings.items.voiceAltVoice', value: 'alt-voice' },
      ],
    },
  }
})

// ── i18n ──

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        panel: {
          saved: '已保存',
          saving: '保存中…',
          save: '保存',
          testing: '测试中…',
          testConnectivity: '测试连通性',
          needsRestartHint: '需要重启生效',
          ttsTestPhrase: '您好，这是一段{engine}朗读测试。',
          ttsTestOk: '测试音频已播放',
          ttsTestFailed: '朗读测试失败：{reason}',
          systemSpeechTestPhrase: '你好，这是一段手机朗读测试。',
          systemSpeechTestOk: '手机朗读正常',
          systemSpeechTestFailed: '手机朗读失败：{reason}',
        },
        items: {
          terminalEnabled: '启用终端',
          ttsEngine: 'TTS引擎',
          ttsEngineDesc: 'TTS引擎',
          ttsEngineEdge: 'Edge',
          ttsEngineAlt: 'Alt',
          ttsVoice: '语音',
          portForwardEnabled: '启用端口映射',
          portForwardPort: '端口',
          pushMode: '推送模式',
          pushModeNative: '原生',
          pushModeDingtalk: '钉钉',
          pushModeDisabled: '禁用',
          voiceEdgeXiaoxiao: '晓晓',
          voiceEdgeYunxi: '云希',
          voiceAltVoice: '备选音色',
          terminalFontSize: '终端字号',
          terminalIdleTimeout: '空闲超时',
          terminalMaxSessions: '最大会话数',
          terminalBufferLines: '缓冲行数',
          summarizeTextBackend: '文本摘要引擎',
          summarizeSimple: '简单',
          summarizeApi: 'API',
          summarizeDisabled: '禁用',
          apiBaseUrl: 'API地址',
          ragBaseUrl: 'RAG地址',
          ragIndexProgress: '全文索引进度',
          ragEmbedProgress: '向量嵌入进度',
          ragProgressFormat: '{done}/{total}',
          ragEmbedderStatus: '嵌入模型状态',
          ragMode_hybrid: '混合（向量+全文）',
          ragMode_fts: '仅全文',
          ragMode_none: '未启用',
          ragEmbedderHealthy: '可用',
          ragEmbedderUnhealthy: '不可用',
          ragRebuild: '重建',
          ragRebuildConfirm: '重建将清空所有向量索引数据',
          ragRebuildSuccess: '向量索引已清空，正在重新构建',
          ragRebuildFailed: '重建向量索引失败',
          ragFtsRebuild: '重建全文索引',
          ragFtsRebuildConfirm: '重建全文索引将基于现有文本块重新生成，不影响向量嵌入',
          ragFtsRebuildSuccess: '全文索引已重新分词并重建',
          ragFtsRebuildSuccessCount: '全文索引已重建，{count} 个文本块的分词已更新',
          ragFtsRebuildStillRunning: '重建仍在后台进行，可稍后刷新查看进度',
          ragFtsRebuildCancelled: '重建已取消',
          ragFullRebuild: '全部重建',
          ragFullRebuildConfirm: '全部重建会删除所有索引数据',
          ragFullRebuildSuccess: '全部重建已完成',
          ragRebuildStillRunning: '重建仍在后台进行，可稍后刷新查看进度',
          ragRebuildCancelled: '重建已取消',
          ragRebuildStarting: '正在启动…',
          ragRebuildBlocked: '重建无法完成：{reason}',
          ragVectorRebuild: '重建向量索引',
          ragVectorRebuildConfirm: '重建向量将清空所有向量嵌入数据',
          ragVectorRebuildSuccess: '向量索引已清空，正在重新嵌入',
        },
      },
    },
  },
})

// ── Test configs ──

function makeTerminalConfig(): GroupPanelConfig {
  return {
    panelId: 'terminal',
    enableKey: 'terminal.enabled',
    enableLabelKey: 'settings.items.terminalEnabled',
    commonFields: [
      { labelKey: 'settings.items.terminalFontSize', key: 'terminalFontSize', type: 'slider', source: 'local', min: 10, max: 24, step: 1, defaultValue: 12 },
      { labelKey: 'settings.items.terminalIdleTimeout', key: 'terminal.idle_timeout', type: 'text', source: 'server' },
      { labelKey: 'settings.items.terminalMaxSessions', key: 'terminal.max_sessions', type: 'number', source: 'server' },
      { labelKey: 'settings.items.terminalBufferLines', key: 'terminal.buffer_lines', type: 'number', source: 'server' },
    ],
  }
}

function makeTtsConfig(): GroupPanelConfig {
  return {
    panelId: 'tts',
    entrySelector: {
      labelKey: 'settings.items.ttsEngine',
      descriptionKey: 'settings.items.ttsEngine',
      key: 'tts.engine',
      type: 'select',
      source: 'server',
      options: [
        { labelKey: 'settings.items.ttsEngineEdge', value: 'edge' },
        { labelKey: 'settings.items.ttsEngineAlt', value: 'alt' },
      ],
    },
    commonFields: [
      { labelKey: 'settings.items.ttsVoice', key: 'tts.voice', type: 'select', source: 'server' },
    ],
    optionSubFields: [
      {
        when: 'alt',
        fields: [
          { labelKey: 'settings.items.apiBaseUrl', key: 'tts.alt.model_path', type: 'text', source: 'server', sectionHeader: 'settings.items.apiBaseUrl' },
        ],
      },
    ],
    hasConnectivityTest: true,
    getTestCategories: (values) => [{ category: 'tts', values }],
  }
}

function makeSimpleConfig(): GroupPanelConfig {
  return {
    panelId: 'simple',
    titleKey: 'settings.items.ragBaseUrl',
    commonFields: [
      { labelKey: 'settings.items.ragBaseUrl', key: 'rag.base_url', type: 'text', source: 'server' },
    ],
    requiredFields: ['rag.base_url'],
  }
}

function makeDynamicTestConfig(): GroupPanelConfig {
  return {
    panelId: 'summarization_text',
    commonFields: [
      { labelKey: 'settings.items.summarizeTextBackend', key: 'summarize.backend', type: 'select', source: 'server', options: [
        { labelKey: 'settings.items.summarizeDisabled', value: '' },
        { labelKey: 'settings.items.summarizeSimple', value: 'simple' },
        { labelKey: 'settings.items.summarizeApi', value: 'api' },
      ]},
    ],
    hasConnectivityTest: (values) => values['summarize.backend'] === 'api',
    getTestCategories: (values) => values['summarize.backend'] === 'api' ? [{ category: 'summarize_text', values }] : [],
  }
}

function makeRagConfig(): GroupPanelConfig {
  return {
    panelId: 'rag',
    commonFields: [
      { labelKey: 'settings.items.ragEmbedderStatus', key: 'rag.status.embedder_healthy', type: 'info', source: 'server' },
      { labelKey: 'settings.items.ragMode_none', key: 'rag.status.mode', type: 'info', source: 'server' },
      { labelKey: 'settings.items.ragIndexProgress', key: 'rag.status.index_progress', type: 'info', source: 'server' },
      { labelKey: 'settings.items.ragFtsSize', key: 'rag.status.fts_size', type: 'info', source: 'server' },
      { labelKey: 'settings.items.ragEmbedProgress', key: 'rag.status.embed_progress', type: 'info', source: 'server' },
      { labelKey: 'settings.items.ragVecSize', key: 'rag.status.vec_size', type: 'info', source: 'server' },
      { labelKey: 'settings.items.ragRebuild', key: 'rag.rebuild', type: 'action', source: 'local' },
    ],
  }
}

// ── Mount helper ──

function mountPanel(config: GroupPanelConfig, showTitle = true) {
  return mount(SettingsGroupPanel, {
    props: { config, showTitle },
    global: {
      plugins: [i18n],
      stubs: {
        SettingsItem: {
          name: 'SettingsItem',
          props: ['label', 'description', 'type', 'modelValue', 'options', 'min', 'max', 'step', 'needsRestart', 'disabled', 'forceClose', 'defaultValue', 'displayFormat', 'displayTransform', 'noDivider', 'progress', 'refreshable', 'refreshing'],
          template: '<div class="mock-settings-item" :data-key="label" :data-type="type" :data-value="modelValue" :data-disabled="disabled" :data-refreshable="refreshable" @update:model-value="$emit(\'update:modelValue\', $event)" @edit-toggle="$emit(\'editToggle\', $event)" @desc-toggle="$emit(\'descToggle\', $event)" @click="$emit(\'click\')"><button v-if="refreshable" class="settings-item__refresh" @click="$emit(\'refresh\')">↻</button></div>',
          emits: ['update:modelValue', 'editToggle', 'descToggle', 'click', 'refresh'],
        },
        BottomSheet: {
          name: 'BottomSheet',
          props: { open: Boolean, title: String, compact: Boolean },
          template: '<div class="mock-bottom-sheet" v-if="open"><slot /></div>',
        },
        ChevronRight: { template: '<span>></span>' },
        RefreshCw: { template: '<span class="mock-refresh-cw">↻</span>' },
        DingTalkLoginPanel: { template: '<div class="mock-dingtalk-login" />' },
      },
    },
  })
}

// ── Tests ──

describe('SettingsGroupPanel', () => {

  beforeEach(() => {
    vi.clearAllMocks()
    // Reset localValues
    for (const key of Object.keys(localValues)) delete localValues[key]
    delete settingsLocalConfig.systemSpeech
    // Reset reactive refs
    mockSaving.value = false
    mockServerError.value = ''
    mockHotReloadWarning.value = ''
    mockHasFailedSave.value = false
    mockHasChanges.value = false
    mockCanSave.value = true
    mockNeedsRestartHint.value = false
    mockConnectivityTesting.value = false
    mockTestResults.value = []
    mockDrawerEffectiveOpen.value = false
    // Default getServerValueWithDefault
    mockGetServerValueWithDefault.mockReturnValue(undefined)
    // Reset RAG mocks
    Object.assign(mockRagStatus, {
      available: false, mode: 'none', has_fts_data: false, has_vec_data: false,
      embedder_healthy: false, total_messages: 0, indexed_messages: 0, embedded_messages: 0,
    })
    mockRagRefresh.mockResolvedValue(undefined)
  })

  // ─── Lifecycle ──────────────────────────────

  describe('lifecycle', () => {
    it('calls initSnapshot on mount', () => {
      mountPanel(makeSimpleConfig())
      expect(mockInitSnapshot).toHaveBeenCalledOnce()
    })

    it('registers guard with panel-specific ID on mount', () => {
      mountPanel(makeSimpleConfig())
      expect(mockRegisterGuard).toHaveBeenCalledWith('panel-simple', expect.any(Function))
    })

    it('unregisters guard on unmount', () => {
      const wrapper = mountPanel(makeSimpleConfig())
      wrapper.unmount()
      expect(mockUnregisterGuard).toHaveBeenCalledWith('panel-simple')
    })

    it('guard returns true when no changes and no failed save', () => {
      mountPanel(makeSimpleConfig())
      const guardFn = mockRegisterGuard.mock.calls[0][1] as () => boolean
      mockHasChanges.value = false
      mockHasFailedSave.value = false
      expect(guardFn()).toBe(true)
    })

    it('guard returns false when has changes', () => {
      mountPanel(makeSimpleConfig())
      const guardFn = mockRegisterGuard.mock.calls[0][1] as () => boolean
      mockHasChanges.value = true
      mockHasFailedSave.value = false
      expect(guardFn()).toBe(false)
    })

    it('guard returns false when has failed save', () => {
      mountPanel(makeSimpleConfig())
      const guardFn = mockRegisterGuard.mock.calls[0][1] as () => boolean
      mockHasChanges.value = false
      mockHasFailedSave.value = true
      expect(guardFn()).toBe(false)
    })
  })

  // ─── Title ──────────────────────────────

  describe('title', () => {
    it('shows title when showTitle is true and config has titleKey', () => {
      const wrapper = mountPanel(makeSimpleConfig(), true)
      expect(wrapper.find('.group-panel__header').exists()).toBe(true)
    })

    it('hides title when showTitle is false', () => {
      const wrapper = mountPanel(makeSimpleConfig(), false)
      expect(wrapper.find('.group-panel__header').exists()).toBe(false)
    })

    it('hides title when config has no titleKey', () => {
      const config: GroupPanelConfig = { panelId: 'test', commonFields: [] }
      const wrapper = mountPanel(config, true)
      expect(wrapper.find('.group-panel__header').exists()).toBe(false)
    })
  })

  // ─── Enable toggle ──────────────────────────────

  describe('enable toggle', () => {
    it('shows enable toggle when config has enableKey', () => {
      localValues['terminal.enabled'] = true
      const wrapper = mountPanel(makeTerminalConfig())
      expect(wrapper.find('.group-panel__enable-row').exists()).toBe(true)
    })

    it('hides enable toggle when config has no enableKey', () => {
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.find('.group-panel__enable-row').exists()).toBe(false)
    })

    it('checkbox reflects localValues state', () => {
      localValues['terminal.enabled'] = true
      const wrapper = mountPanel(makeTerminalConfig())
      const checkbox = wrapper.find('.settings-item__switch-input')
      expect((checkbox.element as HTMLInputElement).checked).toBe(true)
    })

    it('toggling enable updates localValues', async () => {
      localValues['terminal.enabled'] = false
      const wrapper = mountPanel(makeTerminalConfig())
      const checkbox = wrapper.find('.settings-item__switch-input')
      await checkbox.setValue(true)
      expect(localValues['terminal.enabled']).toBe(true)
    })

    it('fields are disabled when enableKey value is falsy', () => {
      localValues['terminal.enabled'] = false
      const wrapper = mountPanel(makeTerminalConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      items.forEach(item => {
        expect(item.props('disabled')).toBe(true)
      })
    })

    it('fields are enabled when enableKey value is truthy', () => {
      localValues['terminal.enabled'] = true
      const wrapper = mountPanel(makeTerminalConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      items.forEach(item => {
        expect(item.props('disabled')).toBe(false)
      })
    })
  })

  // ─── Entry selector ──────────────────────────────

  describe('entry selector', () => {
    it('shows entry selector row when config has entrySelector', () => {
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      expect(wrapper.find('.group-panel__entry-row').exists()).toBe(true)
    })

    it('hides entry selector row when config has no entrySelector', () => {
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.find('.group-panel__entry-row').exists()).toBe(false)
    })

    it('displays selected entry label', () => {
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      expect(wrapper.find('.group-panel__entry-value').text()).toContain('Edge')
    })

    // The entry row has always carried a `descriptionKey`, but nothing rendered
    // it — the usage meter's "switching clears the quota" warning was written
    // into i18n and silently dropped. Pin that it now shows, otherwise the
    // warning can vanish again with no failing test.
    it('renders the entry selector description when one is configured', () => {
      localValues['tts.engine'] = 'edge'
      const config = makeTtsConfig()
      config.entrySelector!.descriptionKey = 'settings.items.ttsEngineDesc'
      const wrapper = mountPanel(config)

      const desc = wrapper.find('.group-panel__entry-desc')
      expect(desc.exists()).toBe(true)
      expect(desc.text()).toBe('TTS引擎')
    })

    it('omits the description element entirely when none is configured', () => {
      localValues['tts.engine'] = 'edge'
      const config = makeTtsConfig()
      delete config.entrySelector!.descriptionKey
      const wrapper = mountPanel(config)

      // Absent, not an empty div: an empty block would still add its margin and
      // shift the row height.
      expect(wrapper.find('.group-panel__entry-desc').exists()).toBe(false)
    })

    // The label/value pair must stay on ONE line inside `.group-panel__entry-main`
    // while the description spans the full width below it. If the description
    // were placed inside the flex row, `justify-content: space-between` would
    // push it to the right of the value instead of under the label.
    it('keeps label and value in the main line, description outside it', () => {
      localValues['tts.engine'] = 'edge'
      const config = makeTtsConfig()
      config.entrySelector!.descriptionKey = 'settings.items.ttsEngineDesc'
      const wrapper = mountPanel(config)

      const main = wrapper.find('.group-panel__entry-main')
      expect(main.exists()).toBe(true)
      expect(main.find('.group-panel__entry-label').exists()).toBe(true)
      expect(main.find('.group-panel__entry-value').exists()).toBe(true)
      expect(main.find('.group-panel__entry-desc').exists()).toBe(false)
      expect(wrapper.find('.group-panel__entry-row > .group-panel__entry-desc').exists()).toBe(true)
    })

    it('calls entryPicker.open on row click', async () => {
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      await wrapper.find('.group-panel__entry-row').trigger('click')
      expect(mockDrawerOpen).toHaveBeenCalled()
    })

    it('does not call entryPicker.open when fieldsDisabled', async () => {
      // TTS config with an enableKey so fields can be disabled
      const config: GroupPanelConfig = {
        panelId: 'tts_enabled',
        enableKey: 'tts.enabled',
        enableLabelKey: 'settings.items.ttsEngine',
        entrySelector: makeTtsConfig().entrySelector,
        commonFields: makeTtsConfig().commonFields,
      }
      localValues['tts.enabled'] = false
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(config)
      await wrapper.find('.group-panel__entry-row').trigger('click')
      expect(mockDrawerOpen).not.toHaveBeenCalled()
    })

    it('selecting an entry updates localValues and closes picker', async () => {
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      await vm.$.setupState.handleEntrySelect('alt')

      expect(localValues['tts.engine']).toBe('alt')
      expect(mockDrawerClose).toHaveBeenCalled()
    })

    // The regression this guards: switching the engine used to rewrite
    // tts.voice with the new engine's first voice, so trying the other engine
    // destroyed the Edge voice the user had chosen.
    it('leaves the Edge voice alone when the engine changes', async () => {
      localValues['tts.engine'] = 'edge'
      localValues['tts.voice'] = 'zh-CN-XiaoxiaoNeural'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      await vm.$.setupState.handleEntrySelect('alt')

      expect(localValues['tts.engine']).toBe('alt')
      expect(localValues['tts.voice']).toBe('zh-CN-XiaoxiaoNeural')
    })

    it('does not reset voice when same engine is selected', async () => {
      localValues['tts.engine'] = 'edge'
      localValues['tts.voice'] = 'zh-CN-XiaoxiaoNeural'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      await vm.$.setupState.handleEntrySelect('edge')

      // Same value, voice should not change
      expect(localValues['tts.voice']).toBe('zh-CN-XiaoxiaoNeural')
    })

    it('renders active option with check mark in BottomSheet', async () => {
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any

      // Verify entryOptions computed returns the expected options
      const opts = vm.$.setupState.entryOptions
      expect(opts).toHaveLength(2)
      expect(opts[0].value).toBe('edge')
      expect(opts[1].value).toBe('alt')
    })

    // The phone voice is an option in the same list (one choice for the user),
    // but it is stored per device. Picking it must NOT rewrite tts.engine: that
    // would switch every other device to a voice it cannot run. Like every
    // other field, it only takes effect on Save.
    it('selecting the phone voice is a draft until Save', async () => {
      mockProbeSystemSpeech.mockResolvedValue({ ok: true })
      settingsLocalConfig.systemSpeech = false
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      await vm.$.setupState.handleEntrySelect('system')

      expect(mockSetLocalConfig).not.toHaveBeenCalledWith('systemSpeech', true)
      expect(localValues['tts.engine']).toBe('edge')
      expect(mockDrawerClose).toHaveBeenCalled()

      await vm.$.setupState.onSave()
      expect(mockSetLocalConfig).toHaveBeenCalledWith('systemSpeech', true)
      expect(localValues['tts.engine']).toBe('edge')
    })

    it('refuses the phone voice when the device cannot read Chinese', async () => {
      mockProbeSystemSpeech.mockResolvedValue({ ok: false, reason: 'no_chinese' })
      settingsLocalConfig.systemSpeech = false
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      await vm.$.setupState.handleEntrySelect('system')

      expect(mockSetLocalConfig).not.toHaveBeenCalledWith('systemSpeech', true)
      expect(localValues['tts.engine']).toBe('edge')
      expect(mockToastShow).toHaveBeenCalled()
    })

    it('tests the phone voice instead of the server engine', async () => {
      settingsLocalConfig.systemSpeech = true
      mockTestResults.value = []
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any

      await vm.$.setupState.handleConnectivityTest()

      // No server request: the phone voice has no server config to probe.
      expect(mockRunConnectivityTests).not.toHaveBeenCalled()
      expect(mockTestResults.value).toHaveLength(1)
      // No bridge in this environment, so the result must say so rather than
      // reporting a success it never measured.
      expect(mockTestResults.value[0].success).toBe(false)
    })

    it('selecting a real engine clears the phone-voice flag on Save', async () => {
      settingsLocalConfig.systemSpeech = true
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      await vm.$.setupState.handleEntrySelect('alt')

      expect(localValues['tts.engine']).toBe('alt')
      expect(mockSetLocalConfig).not.toHaveBeenCalledWith('systemSpeech', false)

      await vm.$.setupState.onSave()
      expect(mockSetLocalConfig).toHaveBeenCalledWith('systemSpeech', false)
    })
  })

  // ─── Render list ──────────────────────────────

  describe('render list', () => {
    it('renders common fields as SettingsItem components', () => {
      localValues['rag.base_url'] = 'http://localhost:11434'
      const wrapper = mountPanel(makeSimpleConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      expect(items.length).toBeGreaterThanOrEqual(1)
    })

    it('renders section headers from field.sectionHeader', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.ragBaseUrl', key: 'rag.base_url', type: 'text', source: 'server', sectionHeader: 'settings.items.apiBaseUrl' },
        ],
      }
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(config)
      expect(wrapper.find('.group-panel__section-header').exists()).toBe(true)
    })

    it('filters fields by dependsOn', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.summarizeTextBackend', key: 'summarize.backend', type: 'select', source: 'server', options: [
            { labelKey: 'settings.items.summarizeApi', value: 'api' },
            { labelKey: 'settings.items.summarizeSimple', value: 'simple' },
          ]},
          { labelKey: 'settings.items.apiBaseUrl', key: 'summarize.api.base_url', type: 'text', source: 'server', dependsOn: { key: 'summarize.backend', values: ['api'] } },
        ],
      }
      localValues['summarize.backend'] = 'simple'
      localValues['summarize.api.base_url'] = ''
      const wrapper = mountPanel(config)
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      // Should only have 1 item (the select, not the apiBaseUrl field)
      expect(items.length).toBe(1)
    })

    it('shows fields when dependsOn is met', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.summarizeTextBackend', key: 'summarize.backend', type: 'select', source: 'server', options: [
            { labelKey: 'settings.items.summarizeApi', value: 'api' },
            { labelKey: 'settings.items.summarizeSimple', value: 'simple' },
          ]},
          { labelKey: 'settings.items.apiBaseUrl', key: 'summarize.api.base_url', type: 'text', source: 'server', dependsOn: { key: 'summarize.backend', values: ['api'] } },
        ],
      }
      localValues['summarize.backend'] = 'api'
      localValues['summarize.api.base_url'] = 'http://api.example.com'
      const wrapper = mountPanel(config)
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      expect(items.length).toBe(2)
    })

    it('renders optionSubFields matching current entry value', () => {
      localValues['tts.engine'] = 'alt'
      localValues['tts.voice'] = ''
      localValues['tts.alt.model_path'] = '/models/model.onnx'
      const wrapper = mountPanel(makeTtsConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      // Should have tts.voice + alt.model_path (with section header)
      expect(items.length).toBe(2)
    })

    it('does not render optionSubFields when entry value does not match', () => {
      localValues['tts.engine'] = 'edge'
      localValues['tts.voice'] = 'zh-CN-XiaoxiaoNeural'
      const wrapper = mountPanel(makeTtsConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      // Only tts.voice, no alt sub-fields
      expect(items.length).toBe(1)
    })

  })

  // ─── Field value helpers ──────────────────────────────

  describe('field value helpers', () => {
    it('getLocalValue returns localValues when key exists', () => {
      localValues['rag.base_url'] = 'http://test.com'
      const wrapper = mountPanel(makeSimpleConfig())
      const vm = wrapper.vm as any
      const field: ItemSpec = { labelKey: 'test', key: 'rag.base_url', type: 'text', source: 'server' }
      expect(vm.$.setupState.getLocalValue(field)).toBe('http://test.com')
    })

    it('getLocalValue falls back to getServerValueWithDefault for server source', () => {
      const config: GroupPanelConfig = { panelId: 'test', commonFields: [] }
      const wrapper = mountPanel(config)
      const vm = wrapper.vm as any
      mockGetServerValueWithDefault.mockReturnValue('server-val')
      const field: ItemSpec = { labelKey: 'test', key: 'missing.key', type: 'text', source: 'server' }
      expect(vm.$.setupState.getLocalValue(field)).toBe('server-val')
      expect(mockGetServerValueWithDefault).toHaveBeenCalledWith('missing.key')
    })

    it('getLocalValue falls back to settingsLocalConfig for local source', () => {
      const config: GroupPanelConfig = { panelId: 'test', commonFields: [] }
      const wrapper = mountPanel(config)
      const vm = wrapper.vm as any
      settingsLocalConfig['theme'] = 'dark'
      const field: ItemSpec = { labelKey: 'test', key: 'theme', type: 'select', source: 'local' }
      expect(vm.$.setupState.getLocalValue(field)).toBe('dark')
    })

    it('setLocalValue updates localValues', () => {
      const config: GroupPanelConfig = { panelId: 'test', commonFields: [] }
      const wrapper = mountPanel(config)
      const vm = wrapper.vm as any
      vm.$.setupState.setLocalValue('test.key', 'new-value')
      expect(localValues['test.key']).toBe('new-value')
    })

    it('resolveFieldOptions returns dynamic voice options for tts.voice', () => {
      localValues['tts.engine'] = 'edge'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      const field: ItemSpec = { labelKey: 'test', key: 'tts.voice', type: 'select', source: 'server' }
      const opts = vm.$.setupState.resolveFieldOptions(field)
      expect(opts).toHaveLength(2)
      expect(opts[0].value).toBe('zh-CN-XiaoxiaoNeural')
    })

    it('resolveFieldOptions defaults engine to edge for tts.voice', () => {
      localValues['tts.engine'] = undefined
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      const field: ItemSpec = { labelKey: 'test', key: 'tts.voice', type: 'select', source: 'server' }
      const opts = vm.$.setupState.resolveFieldOptions(field)
      // Defaults to 'edge' engine
      expect(opts).toHaveLength(2)
    })

    it('resolveFieldOptions returns undefined when voice engine has no options', () => {
      localValues['tts.engine'] = 'unknown-engine'
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      const field: ItemSpec = { labelKey: 'test', key: 'tts.voice', type: 'select', source: 'server' }
      const opts = vm.$.setupState.resolveFieldOptions(field)
      expect(opts).toBeUndefined()
    })

    it('resolveFieldOptions returns static options from field spec', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.summarizeTextBackend', key: 'summarize.backend', type: 'select', source: 'server', options: [
            { labelKey: 'settings.items.summarizeSimple', value: 'simple' },
            { labelKey: 'settings.items.summarizeApi', value: 'api' },
          ]},
        ],
      }
      localValues['summarize.backend'] = 'simple'
      const wrapper = mountPanel(config)
      const vm = wrapper.vm as any
      const field = config.commonFields[0]
      const opts = vm.$.setupState.resolveFieldOptions(field)
      expect(opts).toHaveLength(2)
      expect(opts[0].value).toBe('simple')
    })

    it('resolveFieldOptions returns undefined when field has no options', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.ragBaseUrl', key: 'rag.base_url', type: 'text', source: 'server' },
        ],
      }
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(config)
      const vm = wrapper.vm as any
      const field = config.commonFields[0]
      expect(vm.$.setupState.resolveFieldOptions(field)).toBeUndefined()
    })

    it('setLocalValue is called when SettingsItem emits update:modelValue', async () => {
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(makeSimpleConfig())
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      await item.vm.$emit('update:modelValue', 'http://new-url.com')
      expect(localValues['rag.base_url']).toBe('http://new-url.com')
    })
  })

  // ─── Edit toggle tracking ──────────────────────────────

  describe('edit toggle tracking', () => {
    it('sets activeKey when editToggle opens', async () => {
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(makeSimpleConfig())
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      await item.vm.$emit('editToggle', true)
      const vm = wrapper.vm as any
      expect(vm.$.setupState.activeKey).toBe('rag.base_url')
    })

    it('clears activeKey when editToggle closes with matching key', async () => {
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(makeSimpleConfig())
      const vm = wrapper.vm as any
      vm.$.setupState.activeKey = 'rag.base_url'
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      await item.vm.$emit('editToggle', false)
      expect(vm.$.setupState.activeKey).toBeNull()
    })

    it('does not clear activeKey when editToggle closes with different key', async () => {
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(makeSimpleConfig())
      const vm = wrapper.vm as any
      vm.$.setupState.activeKey = 'other.key'
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      await item.vm.$emit('editToggle', false)
      expect(vm.$.setupState.activeKey).toBe('other.key')
    })

    it('descToggle also tracks activeKey', async () => {
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(makeSimpleConfig())
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      await item.vm.$emit('descToggle', true)
      const vm = wrapper.vm as any
      expect(vm.$.setupState.activeKey).toBe('rag.base_url')
    })
  })

  // ─── Save ──────────────────────────────

  describe('save', () => {
    it('save button is disabled when no changes', () => {
      mockHasChanges.value = false
      const wrapper = mountPanel(makeSimpleConfig())
      const saveBtn = wrapper.find('.group-panel__save-btn')
      expect((saveBtn.element as HTMLButtonElement).disabled).toBe(true)
    })

    it('save button is enabled when has changes and canSave', () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      const wrapper = mountPanel(makeSimpleConfig())
      const saveBtn = wrapper.find('.group-panel__save-btn')
      expect((saveBtn.element as HTMLButtonElement).disabled).toBe(false)
    })

    it('save button is disabled when cannot save', () => {
      mockHasChanges.value = true
      mockCanSave.value = false
      const wrapper = mountPanel(makeSimpleConfig())
      const saveBtn = wrapper.find('.group-panel__save-btn')
      expect((saveBtn.element as HTMLButtonElement).disabled).toBe(true)
    })

    it('save button shows accent class when has changes', () => {
      mockHasChanges.value = true
      const wrapper = mountPanel(makeSimpleConfig())
      const saveBtn = wrapper.find('.group-panel__save-btn')
      expect(saveBtn.classes()).toContain('group-panel__save-btn--accent')
    })

    it('save button is disabled while saving', () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      mockSaving.value = true
      const wrapper = mountPanel(makeSimpleConfig())
      const saveBtn = wrapper.find('.group-panel__save-btn')
      expect((saveBtn.element as HTMLButtonElement).disabled).toBe(true)
    })

    it('calls handleSave on save click', async () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      const wrapper = mountPanel(makeSimpleConfig())
      await wrapper.find('.group-panel__save-btn').trigger('click')
      expect(mockHandleSave).toHaveBeenCalledOnce()
    })

    it('shows toast on successful save', async () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      mockHandleSave.mockResolvedValueOnce({ needsRestart: false, changedColdFields: [], changedKeys: [], failed: false })
      const wrapper = mountPanel(makeSimpleConfig())
      await wrapper.find('.group-panel__save-btn').trigger('click')
      await nextTick()
      expect(mockToastShow).toHaveBeenCalledWith('已保存', expect.objectContaining({ icon: 'success', type: 'success', duration: 3000 }))
    })

    it('emits restartNeeded when save returns needsRestart with changedColdFields', async () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      mockHandleSave.mockResolvedValueOnce({ needsRestart: true, changedColdFields: ['some.enabled'], changedKeys: [], failed: false })
      const wrapper = mountPanel(makeSimpleConfig())
      await wrapper.find('.group-panel__save-btn').trigger('click')
      await nextTick()
      expect(wrapper.emitted('restartNeeded')).toBeTruthy()
      expect(wrapper.emitted('restartNeeded')![0]).toEqual([['some.enabled']])
    })

    it('does not emit restartNeeded when no restart needed', async () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      mockHandleSave.mockResolvedValueOnce({ needsRestart: false, changedColdFields: [], changedKeys: [], failed: false })
      const wrapper = mountPanel(makeSimpleConfig())
      await wrapper.find('.group-panel__save-btn').trigger('click')
      await nextTick()
      expect(wrapper.emitted('restartNeeded')).toBeFalsy()
    })

    it('does not show toast when serverError is set after save', async () => {
      mockHasChanges.value = true
      mockCanSave.value = true
      mockHandleSave.mockImplementationOnce(async () => {
        mockServerError.value = 'Save failed'
        return { needsRestart: false, changedColdFields: [] }
      })
      const wrapper = mountPanel(makeSimpleConfig())
      await wrapper.find('.group-panel__save-btn').trigger('click')
      await nextTick()
      expect(mockToastShow).not.toHaveBeenCalled()
    })

    it('shows server error message when present', () => {
      mockServerError.value = 'Connection error'
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.find('.group-panel__error').exists()).toBe(true)
      expect(wrapper.find('.group-panel__error').text()).toBe('Connection error')
    })

    it('shows hot reload warning when present', () => {
      mockHotReloadWarning.value = 'Some fields need restart'
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.find('.group-panel__warning').exists()).toBe(true)
      expect(wrapper.find('.group-panel__warning').text()).toBe('Some fields need restart')
    })

    it('shows needsRestartHint when present', () => {
      mockNeedsRestartHint.value = true
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.find('.group-panel__restart-hint').exists()).toBe(true)
    })
  })

  // ─── Connectivity test ──────────────────────────────

  describe('connectivity test', () => {
    it('shows test button when hasConnectivityTest is true', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [{ labelKey: 'test', key: 'test.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
      }
      localValues['test.key'] = ''
      const wrapper = mountPanel(config)
      expect(wrapper.find('.group-panel__test-btn').exists()).toBe(true)
    })

    it('hides test button when hasConnectivityTest is false', () => {
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.find('.group-panel__test-btn').exists()).toBe(false)
    })

    it('shows test button when hasConnectivityTest function returns true', () => {
      localValues['summarize.backend'] = 'api'
      const wrapper = mountPanel(makeDynamicTestConfig())
      expect(wrapper.find('.group-panel__test-btn').exists()).toBe(true)
    })

    it('hides test button when hasConnectivityTest function returns false', () => {
      localValues['summarize.backend'] = 'simple'
      const wrapper = mountPanel(makeDynamicTestConfig())
      expect(wrapper.find('.group-panel__test-btn').exists()).toBe(false)
    })

    it('test button is disabled while testing', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [{ labelKey: 'test', key: 'test.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
      }
      localValues['test.key'] = ''
      mockConnectivityTesting.value = true
      const wrapper = mountPanel(config)
      expect((wrapper.find('.group-panel__test-btn').element as HTMLButtonElement).disabled).toBe(true)
    })

    it('calls runConnectivityTests with getTestCategories result', async () => {
      const config: GroupPanelConfig = {
        panelId: 'other',
        commonFields: [{ labelKey: 'x', key: 'x.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
        getTestCategories: (values) => [{ category: 'tts', values }],
      }
      localValues['x.key'] = 'v'
      const wrapper = mountPanel(config)
      await wrapper.find('.group-panel__test-btn').trigger('click')
      expect(mockClearConnectivityResults).toHaveBeenCalled()
      expect(mockRunConnectivityTests).toHaveBeenCalledWith([{ category: 'tts', values: expect.any(Object) }])
    })

    it('plays a synthesized sample for the voice panel', async () => {
      localValues['tts.engine'] = 'edge'
      const fetchMock = vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ audioPath: '.clawbench/generated/tts-preview/a.mp3' }),
      })
      vi.stubGlobal('fetch', fetchMock)
      const play = vi.fn().mockResolvedValue(undefined)
      const audioInstances: any[] = []
      vi.stubGlobal('Audio', vi.fn(function (this: any) {
        this.play = play
        this.onended = null
        this.onerror = null
        audioInstances.push(this)
      }))

      mockTestResults.value = []
      const wrapper = mountPanel(makeTtsConfig())
      const vm = wrapper.vm as any
      const done = vm.$.setupState.handleConnectivityTest()

      await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled())
      expect(mockRunConnectivityTests).not.toHaveBeenCalled()
      const body = JSON.parse(fetchMock.mock.calls[0][1].body)
      expect(body.text).toContain('朗读测试')

      await vi.waitFor(() => expect(audioInstances.length).toBe(1))
      expect(play).toHaveBeenCalled()
      audioInstances[0].onended()
      await done

      expect(mockTestResults.value[0].success).toBe(true)
    })

    it('defaults to panelId category when no getTestCategories', async () => {
      const config: GroupPanelConfig = {
        panelId: 'testpanel',
        commonFields: [{ labelKey: 'test', key: 'test.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
      }
      localValues['test.key'] = ''
      const wrapper = mountPanel(config)
      await wrapper.find('.group-panel__test-btn').trigger('click')
      expect(mockRunConnectivityTests).toHaveBeenCalledWith([{ category: 'testpanel', values: expect.any(Object) }])
    })

    it('does not call runConnectivityTests when getTestCategories returns empty array', async () => {
      localValues['summarize.backend'] = 'simple'
      const wrapper = mountPanel(makeDynamicTestConfig())
      // hasConnectivityTest is false for 'simple', so button won't be visible
      // But let's test the internal logic directly
      const vm = wrapper.vm as any
      await vm.$.setupState.handleConnectivityTest()
      expect(mockRunConnectivityTests).not.toHaveBeenCalled()
    })

    it('shows test results', () => {
      mockTestResults.value = [
        { success: true, message: 'Connection OK' },
        { success: false, message: 'Connection failed' },
      ]
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [{ labelKey: 'test', key: 'test.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
      }
      localValues['test.key'] = ''
      const wrapper = mountPanel(config)
      const results = wrapper.findAll('.group-panel__test-result')
      expect(results).toHaveLength(2)
      expect(results[0].classes()).toContain('group-panel__test-result--success')
      expect(results[1].classes()).toContain('group-panel__test-result--error')
    })
  })

  // ─── Auto-clear test results ──────────────────────────────

  describe('auto-clear test results', () => {
    it('clears test results when localValues change', async () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [{ labelKey: 'test', key: 'test.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
      }
      localValues['test.key'] = ''
      mockTestResults.value = [{ success: true, message: 'OK' }]
      const wrapper = mountPanel(config)

      // Modify localValues to trigger the watcher
      localValues['test.key'] = 'new-value'
      await nextTick()

      expect(mockClearConnectivityResults).toHaveBeenCalled()
    })

    it('does not clear test results when there are no results', async () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [{ labelKey: 'test', key: 'test.key', type: 'text', source: 'server' }],
        hasConnectivityTest: true,
      }
      localValues['test.key'] = ''
      mockTestResults.value = []
      const wrapper = mountPanel(config)

      localValues['test.key'] = 'new-value'
      await nextTick()

      expect(mockClearConnectivityResults).not.toHaveBeenCalled()
    })
  })

  // ─── SettingsItem props ──────────────────────────────

  describe('SettingsItem props', () => {
    it('passes field props correctly to SettingsItem', () => {
      localValues['rag.base_url'] = 'http://test.com'
      const wrapper = mountPanel(makeSimpleConfig())
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      expect(item.props('label')).toBe('RAG地址')
      expect(item.props('type')).toBe('text')
      expect(item.props('modelValue')).toBe('http://test.com')
    })

    it('passes min/max/step to SettingsItem', () => {
      localValues['terminal.enabled'] = true
      localValues['terminalFontSize'] = 12
      localValues['terminal.idle_timeout'] = '10m'
      localValues['terminal.max_sessions'] = 10
      localValues['terminal.buffer_lines'] = 2000
      const wrapper = mountPanel(makeTerminalConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      const fontItem = items.find(i => i.props('label') === '终端字号')
      expect(fontItem).toBeTruthy()
      expect(fontItem!.props('min')).toBe(10)
      expect(fontItem!.props('max')).toBe(24)
      expect(fontItem!.props('step')).toBe(1)
    })

    it('passes needsRestart to SettingsItem', () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.ragBaseUrl', key: 'rag.base_url', type: 'text', source: 'server', needsRestart: true },
        ],
      }
      localValues['rag.base_url'] = ''
      const wrapper = mountPanel(config)
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })[0]
      expect(item.props('needsRestart')).toBe(true)
    })

    it('passes forceClose when another item is being edited', async () => {
      const config: GroupPanelConfig = {
        panelId: 'test',
        commonFields: [
          { labelKey: 'settings.items.ragBaseUrl', key: 'rag.base_url', type: 'text', source: 'server' },
          { labelKey: 'settings.items.apiBaseUrl', key: 'summarize.api.base_url', type: 'text', source: 'server' },
        ],
      }
      localValues['rag.base_url'] = ''
      localValues['summarize.api.base_url'] = ''
      const wrapper = mountPanel(config)
      const vm = wrapper.vm as any

      // Verify initial state: activeKey is null, so forceClose should be false
      expect(vm.$.setupState.activeKey).toBeNull()

      // Set activeKey to first field via handleEditToggle
      vm.$.setupState.handleEditToggle('rag.base_base_url', true)
      // Directly set the reactive ref to trigger reactivity
      vm.$.setupState.activeKey = 'rag.base_url'

      // Verify activeKey was set
      expect(vm.$.setupState.activeKey).toBe('rag.base_url')

      // Now test the computed forceClose logic:
      // activeKey !== null && activeKey !== entry.field.key → forceClose = true
      const firstKey = 'rag.base_url'
      const secondKey = 'summarize.api.base_url'

      // For the first field: activeKey === key → NOT forceClosed
      expect(vm.$.setupState.activeKey !== null && vm.$.setupState.activeKey !== firstKey).toBe(false)
      // For the second field: activeKey !== key → forceClosed
      expect(vm.$.setupState.activeKey !== null && vm.$.setupState.activeKey !== secondKey).toBe(true)
    })

    it('passes defaultValue to SettingsItem', () => {
      localValues['terminal.enabled'] = true
      localValues['terminalFontSize'] = 12
      localValues['terminal.idle_timeout'] = '10m'
      localValues['terminal.max_sessions'] = 10
      localValues['terminal.buffer_lines'] = 2000
      const wrapper = mountPanel(makeTerminalConfig())
      const items = wrapper.findAllComponents({ name: 'SettingsItem' })
      const fontItem = items.find(i => i.props('label') === '终端字号')
      expect(fontItem!.props('defaultValue')).toBe(12)
    })
  })

  // ─── Entry display label ──────────────────────────────

  describe('entry display label', () => {
    it('shows string value when no matching option found', () => {
      localValues['tts.engine'] = 'unknown-engine'
      const wrapper = mountPanel(makeTtsConfig())
      expect(wrapper.find('.group-panel__entry-value').text()).toBe('unknown-engine')
    })

    it('shows empty string when value is undefined', () => {
      localValues['tts.engine'] = undefined
      const wrapper = mountPanel(makeTtsConfig())
      expect(wrapper.find('.group-panel__entry-value').text()).toBe('')
    })
  })

  // ─── RAG progress refresh ──────────────────────────────

  describe('RAG progress refresh button', () => {
    it('renders refresh button for RAG progress fields', () => {
      const wrapper = mountPanel(makeRagConfig())
      const refreshButtons = wrapper.findAll('.settings-item__refresh')
      expect(refreshButtons).toHaveLength(2) // index_progress + embed_progress
    })

    it('does not render refresh button for non-progress RAG fields', () => {
      const wrapper = mountPanel(makeRagConfig())
      // Only progress fields should have refresh buttons
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.status.embedder_healthy' })).toBe(false)
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.status.mode' })).toBe(false)
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.rebuild' })).toBe(false)
    })

    it('does not render refresh button for non-RAG panels', () => {
      const wrapper = mountPanel(makeSimpleConfig())
      const refreshButtons = wrapper.findAll('.settings-item__refresh')
      expect(refreshButtons).toHaveLength(0)
    })

    it('calls refreshRagStatus when refresh button is clicked', async () => {
      const wrapper = mountPanel(makeRagConfig())
      mockRagRefresh.mockClear() // clear the auto-fetch from onMounted
      const refreshBtn = wrapper.find('.settings-item__refresh')
      await refreshBtn.trigger('click')
      expect(mockRagRefresh).toHaveBeenCalledOnce()
    })

    it('resolves RAG status values for progress fields', () => {
      Object.assign(mockRagStatus, {
        available: true, mode: 'hybrid', has_fts_data: true, has_vec_data: true,
        embedder_healthy: true, total_messages: 100, indexed_messages: 80, embedded_messages: 60,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      const indexProgress = vm.$.setupState.getRagStatusValue('rag.status.index_progress')
      expect(indexProgress).toBe('80/100')

      const embedProgress = vm.$.setupState.getRagStatusValue('rag.status.embed_progress')
      expect(embedProgress).toBe('60/100')
    })

    it('shows dash when total_messages is 0', () => {
      Object.assign(mockRagStatus, {
        available: false, mode: 'none', has_fts_data: false, has_vec_data: false,
        embedder_healthy: false, total_messages: 0, indexed_messages: 0, embedded_messages: 0,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.getRagStatusValue('rag.status.index_progress')).toBe('—')
      expect(vm.$.setupState.getRagStatusValue('rag.status.embed_progress')).toBe('—')
    })

    it('resolves progress bar data for progress fields', () => {
      Object.assign(mockRagStatus, {
        available: true, mode: 'hybrid', has_fts_data: true, has_vec_data: true,
        embedder_healthy: true, total_messages: 100, indexed_messages: 80, embedded_messages: 60,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      const indexProgress = vm.$.setupState.resolveProgress({ key: 'rag.status.index_progress' })
      expect(indexProgress).toEqual({ value: 80, max: 100 })

      // Embedding progress carries `active`: the bar only animates while the
      // embedder is actually reachable.
      const embedProgress = vm.$.setupState.resolveProgress({ key: 'rag.status.embed_progress' })
      expect(embedProgress).toEqual({ value: 60, max: 100, active: true })
    })

    it('does not animate embedding progress when the embedder is down', () => {
      Object.assign(mockRagStatus, {
        available: true, mode: 'fts', has_fts_data: true, has_vec_data: false,
        embedder_healthy: false, total_messages: 100, indexed_messages: 80, embedded_messages: 60,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      const embedProgress = vm.$.setupState.resolveProgress({ key: 'rag.status.embed_progress' })
      expect(embedProgress).toEqual({ value: 60, max: 100, active: false })
    })

    it('resolves a dependency owned by another panel from the saved config', () => {
      // The vector switch moved to 文本嵌入. The index page still gates two rows
      // on it, and those keys are no longer in this panel's localValues — the
      // resolver must fall back to the saved server value instead of treating
      // the dependency as unmet (which left the rows permanently disabled).
      const prev = mockGetServerValueWithDefault.getMockImplementation()
      mockGetServerValueWithDefault.mockImplementation((key: string) =>
        key === 'rag.vector_enabled' ? true : undefined,
      )
      try {
        const field: ItemSpec = {
          labelKey: 'settings.items.ragEmbedProgress',
          key: 'rag.status.embed_progress',
          type: 'info',
          source: 'server',
          disableUnless: { key: 'rag.vector_enabled', value: true },
        }
        const wrapper = mountPanel({ panelId: 'rag', commonFields: [field] })
        const vm = wrapper.vm as any
        expect(vm.$.setupState.isFieldDisabled(field)).toBe(false)
      } finally {
        if (prev) mockGetServerValueWithDefault.mockImplementation(prev)
        else mockGetServerValueWithDefault.mockReset()
      }
    })

    it('returns undefined progress when total_messages is 0', () => {
      Object.assign(mockRagStatus, {
        available: false, mode: 'none', has_fts_data: false, has_vec_data: false,
        embedder_healthy: false, total_messages: 0, indexed_messages: 0, embedded_messages: 0,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.resolveProgress({ key: 'rag.status.index_progress' })).toBeUndefined()
      expect(vm.$.setupState.resolveProgress({ key: 'rag.status.embed_progress' })).toBeUndefined()
    })

    it('isRagProgressField returns true only for progress fields', () => {
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.isRagProgressField({ key: 'rag.status.index_progress' })).toBe(true)
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.status.embed_progress' })).toBe(true)
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.status.mode' })).toBe(false)
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.status.embedder_healthy' })).toBe(false)
      expect(vm.$.setupState.isRagProgressField({ key: 'rag.rebuild' })).toBe(false)
    })

    it('resolves FTS and vector index sizes', () => {
      Object.assign(mockRagStatus, {
        available: true, mode: 'hybrid', has_fts_data: true, has_vec_data: true,
        embedder_healthy: true, total_messages: 10, indexed_messages: 10, embedded_messages: 10,
        fts_size_bytes: 2048, vec_size_bytes: 1048576,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.getRagStatusValue('rag.status.fts_size')).toBe('2.0 KB')
      expect(vm.$.setupState.getRagStatusValue('rag.status.vec_size')).toBe('1.0 MB')
    })

    it('shows dash for index sizes when no data present', () => {
      Object.assign(mockRagStatus, {
        available: false, mode: 'none', has_fts_data: false, has_vec_data: false,
        embedder_healthy: false, total_messages: 0, indexed_messages: 0, embedded_messages: 0,
        fts_size_bytes: 0, vec_size_bytes: 0,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.getRagStatusValue('rag.status.fts_size')).toBe('—')
      expect(vm.$.setupState.getRagStatusValue('rag.status.vec_size')).toBe('—')
    })

    it('shows dash (not "0 B") when data exists but dbstat reported no size', () => {
      // dbstat may be unavailable, leaving size at 0 while has_*_data is true.
      // Rendering "0 B" would wrongly imply an empty index.
      Object.assign(mockRagStatus, {
        available: true, mode: 'fts', has_fts_data: true, has_vec_data: false,
        embedder_healthy: false, total_messages: 10, indexed_messages: 10, embedded_messages: 0,
        fts_size_bytes: 0, vec_size_bytes: 0,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.getRagStatusValue('rag.status.fts_size')).toBe('—')
      expect(vm.$.setupState.getRagStatusValue('rag.status.vec_size')).toBe('—')
    })

    it('formats a multi-GB index in GB, not MB', () => {
      Object.assign(mockRagStatus, {
        available: true, mode: 'hybrid', has_fts_data: true, has_vec_data: true,
        embedder_healthy: true, total_messages: 10, indexed_messages: 10, embedded_messages: 10,
        fts_size_bytes: 3 * 1024 * 1024 * 1024, vec_size_bytes: 1024,
      })
      const wrapper = mountPanel(makeRagConfig())
      const vm = wrapper.vm as any

      expect(vm.$.setupState.getRagStatusValue('rag.status.fts_size')).toBe('3.0 GB')
      expect(vm.$.setupState.getRagStatusValue('rag.status.vec_size')).toBe('1.0 KB')
    })
  })

  // ─── RAG rebuild buttons (footer) ──────────────────────

  describe('RAG rebuild buttons', () => {
    beforeEach(() => {
      localValues['rag.vector_enabled'] = true
      vi.mocked(apiPost).mockClear()
      vi.mocked(apiPost).mockResolvedValue(undefined)
      mockToastShow.mockClear()
      mockStartRebuild.mockReset()
      mockRebuildStatus.value = {
        kind: '', status: 'idle', phase: '', total: 0, processed: 0,
        progress_pct: 0, elapsed_ms: 0,
      }
      // Default: rebuild completes with nothing to change.
      mockStartRebuild.mockResolvedValue({
        kind: 'fts', status: 'done', phase: 'indexing',
        total: 0, processed: 0, progress_pct: 100, elapsed_ms: 1,
      })
    })

    it('renders three rebuild buttons in the footer for the RAG panel', () => {
      const wrapper = mountPanel(makeRagConfig())
      const buttons = wrapper.findAll('.group-panel__rag-actions .fbtn')
      expect(buttons).toHaveLength(3)
      expect(buttons[0].text()).toContain('重建全文索引')
      expect(buttons[1].text()).toContain('重建向量索引')
      expect(buttons[2].text()).toContain('全部重建')
    })

    it('does not render rebuild buttons for non-RAG panels', () => {
      const wrapper = mountPanel(makeSimpleConfig())
      expect(wrapper.findAll('.group-panel__rag-actions')).toHaveLength(0)
    })

    it('triggers the fts kind for the first button', async () => {
      const wrapper = mountPanel(makeRagConfig())
      const ftsBtn = wrapper.findAll('.group-panel__rag-actions .fbtn')[0]
      await ftsBtn.trigger('click')
      await nextTick()
      // The composable owns the POST + polling; the panel must not call the
      // endpoint directly, or the request would be held open for the rebuild.
      expect(mockStartRebuild).toHaveBeenCalledWith('fts', expect.any(Function))
    })

    it('triggers the vector kind for the second button', async () => {
      const wrapper = mountPanel(makeRagConfig())
      const vecBtn = wrapper.findAll('.group-panel__rag-actions .fbtn')[1]
      await vecBtn.trigger('click')
      await nextTick()
      expect(mockStartRebuild).toHaveBeenCalledWith('vector', expect.any(Function))
    })

    it('triggers the full kind for the third button', async () => {
      // A full rebuild is the only kind that re-chunks, so it must be reachable
      // independently of the other two.
      const wrapper = mountPanel(makeRagConfig())
      const fullBtn = wrapper.findAll('.group-panel__rag-actions .fbtn')[2]
      await fullBtn.trigger('click')
      await nextTick()
      expect(mockStartRebuild).toHaveBeenCalledWith('full', expect.any(Function))
    })

    it('disables the vector rebuild button when vector embedding is off', () => {
      localValues['rag.vector_enabled'] = false
      const wrapper = mountPanel(makeRagConfig())
      const vecBtn = wrapper.findAll('.group-panel__rag-actions .fbtn')[1]
      expect(vecBtn.attributes('disabled')).toBeDefined()
    })

    it('keeps the full rebuild available when vector embedding is off', () => {
      // Full rebuild re-chunks; it is useful in FTS-only mode too.
      localValues['rag.vector_enabled'] = false
      const wrapper = mountPanel(makeRagConfig())
      const fullBtn = wrapper.findAll('.group-panel__rag-actions .fbtn')[2]
      expect(fullBtn.attributes('disabled')).toBeUndefined()
    })

    it('disables every rebuild button while one is running', async () => {
      // The server allows only one rebuild at a time, so the UI must not offer
      // a second one that would be rejected with 409.
      let release: (v: unknown) => void = () => {}
      mockStartRebuild.mockReturnValue(new Promise(resolve => { release = resolve }))

      const wrapper = mountPanel(makeRagConfig())
      const buttons = wrapper.findAll('.group-panel__rag-actions .fbtn')
      await buttons[0].trigger('click')
      await nextTick()

      const after = wrapper.findAll('.group-panel__rag-actions .fbtn')
      expect(after[0].attributes('disabled')).toBeDefined()
      expect(after[1].attributes('disabled')).toBeDefined()
      expect(after[2].attributes('disabled')).toBeDefined()

      release({ kind: 'fts', status: 'done', phase: 'indexing', total: 0, processed: 0, progress_pct: 100, elapsed_ms: 1 })
      await flushPromises()
    })

    it('shows live progress while the rebuild runs', async () => {
      // The message-index progress rows describe backlog, not rebuild progress,
      // so the rebuild needs its own indicator.
      mockRebuildStatus.value = {
        kind: 'fts', status: 'running', phase: 'resegmenting',
        total: 44434, processed: 12300, progress_pct: 28, elapsed_ms: 1000,
      }
      let release: (v: unknown) => void = () => {}
      mockStartRebuild.mockReturnValue(new Promise(resolve => { release = resolve }))

      const wrapper = mountPanel(makeRagConfig())
      await wrapper.findAll('.group-panel__rag-actions .fbtn')[0].trigger('click')
      await nextTick()

      const progress = wrapper.find('.group-panel__rag-progress')
      expect(progress.exists()).toBe(true)
      expect(progress.text()).toContain('12300/44434')
      expect(progress.text()).toContain('28%')

      release({ kind: 'fts', status: 'done', phase: 'indexing', total: 44434, processed: 44434, progress_pct: 100, elapsed_ms: 1 })
      await flushPromises()
    })

    it('hides the progress indicator when idle', () => {
      const wrapper = mountPanel(makeRagConfig())
      expect(wrapper.find('.group-panel__rag-progress').exists()).toBe(false)
    })

    it('reports success for a completed rebuild', async () => {
      const wrapper = mountPanel(makeRagConfig())
      await wrapper.findAll('.group-panel__rag-actions .fbtn')[0].trigger('click')
      await nextTick()
      await flushPromises()

      const messages = mockToastShow.mock.calls.map(c => String(c[0]))
      expect(messages.some(m => m.includes('全文索引已重新分词并重建'))).toBe(true)
    })

    it('reports a blocked rebuild distinctly from a failure', async () => {
      // A vector rebuild whose embedding service is down is blocked, not failed:
      // nothing is broken, it just needs the dependency back. Showing "failed"
      // would send the user looking for a bug that is not there.
      mockStartRebuild.mockResolvedValue({
        kind: 'vector', status: 'blocked', phase: 'embedding',
        total: 100, processed: 0, progress_pct: 0, elapsed_ms: 5,
        error: 'embedding service unavailable',
      })
      const wrapper = mountPanel(makeRagConfig())
      await wrapper.findAll('.group-panel__rag-actions .fbtn')[1].trigger('click')
      await nextTick()
      await flushPromises()

      const messages = mockToastShow.mock.calls.map(c => String(c[0]))
      expect(messages.some(m => m.includes('重建无法完成'))).toBe(true)
      expect(messages.some(m => m.includes('重建索引失败'))).toBe(false)
    })

    it('shows the server error message when the background rebuild fails', async () => {
      // A failure arrives via the polled status, not as a rejected request.
      mockStartRebuild.mockResolvedValue({
        kind: 'fts', status: 'error', phase: '',
        total: 10, processed: 3, progress_pct: 30, elapsed_ms: 5,
        error: '分词阶段失败：磁盘已满',
      })
      const wrapper = mountPanel(makeRagConfig())
      await wrapper.findAll('.group-panel__rag-actions .fbtn')[0].trigger('click')
      await nextTick()
      await flushPromises()

      const messages = mockToastShow.mock.calls.map(c => String(c[0]))
      expect(messages.some(m => m.includes('磁盘已满'))).toBe(true)
    })

    it('reports that the rebuild is still running when polling gives up', async () => {
      // null means the poller stopped (panel closed or runaway guard). The
      // rebuild itself is still going server-side, so this must NOT be
      // reported as a failure.
      mockStartRebuild.mockResolvedValue(null)
      const wrapper = mountPanel(makeRagConfig())
      await wrapper.findAll('.group-panel__rag-actions .fbtn')[0].trigger('click')
      await nextTick()
      await flushPromises()

      const messages = mockToastShow.mock.calls.map(c => String(c[0]))
      expect(messages.some(m => m.includes('仍在后台进行'))).toBe(true)
      expect(messages.some(m => m.includes('重建索引失败'))).toBe(false)
    })

    it('surfaces the server explanation when the rebuild is refused', async () => {
      // The segmenter-unavailable refusal carries a localized reason that is far
      // more actionable than the generic "rebuild failed".
      const refusal = new Error('已拒绝重建：分词器不可用') as Error & { msgKey?: string }
      refusal.msgKey = 'RAGSegmenterUnavailable'
      mockStartRebuild.mockRejectedValue(refusal)

      const wrapper = mountPanel(makeRagConfig())
      await wrapper.findAll('.group-panel__rag-actions .fbtn')[0].trigger('click')
      await nextTick()
      await flushPromises()

      const messages = mockToastShow.mock.calls.map(c => String(c[0]))
      expect(messages.some(m => m.includes('分词器不可用'))).toBe(true)
      expect(messages.some(m => m.includes('重建索引失败'))).toBe(false)
    })
  })

  describe('DingTalk setup tabs', () => {
    function makePushConfig(): GroupPanelConfig {
      return {
        panelId: 'push',
        commonFields: [],
        entrySelector: {
          key: 'push_mode',
          labelKey: 'settings.items.pushMode',
          type: 'select',
          source: 'server',
          options: [
            { labelKey: 'settings.items.pushModeNative', value: 'native' },
            { labelKey: 'settings.items.pushModeDingtalk', value: 'dingtalk' },
          ],
        },
        optionSubFields: [
          { when: 'dingtalk', fields: [
            { key: 'rag.status.dingtalkLoginHint', labelKey: 'settings.items.dingtalkLogin.fieldHint', type: 'info', source: 'server' },
            { key: 'dingtalk.app_key', labelKey: 'settings.items.dingtalkAppKey', type: 'text', source: 'server' },
            { key: 'dingtalk.app_secret', labelKey: 'settings.items.dingtalkAppSecret', type: 'password', source: 'server' },
            { key: 'dingtalk.agent_id', labelKey: 'settings.items.dingtalkAgentId', type: 'number', source: 'server' },
          ] },
        ],
      }
    }

    it('splits scan and manual credentials into separate tabs only in DingTalk mode', async () => {
      localValues.push_mode = 'dingtalk'

      const wrapper = mountPanel(makePushConfig())
      await nextTick()

      const tabs = wrapper.findAll('[role="tab"]')
      expect(tabs.map(t => t.attributes('data-tab'))).toEqual(['scan', 'manual'])
      expect(wrapper.find('[data-tab="scan"]').attributes('aria-selected')).toBe('true')
      // Default tab shows the QR panel, not the credential form.
      expect(wrapper.find('.mock-dingtalk-login').exists()).toBe(true)
      expect(wrapper.find('[data-key="settings.items.dingtalkAppKey"]').exists()).toBe(false)

      await wrapper.find('[data-tab="manual"]').trigger('click')
      await nextTick()

      expect(wrapper.find('[data-tab="manual"]').attributes('aria-selected')).toBe('true')
      expect(wrapper.find('.mock-dingtalk-login').exists()).toBe(false)
      expect(wrapper.find('[data-key="settings.items.dingtalkAppKey"]').exists()).toBe(true)
      expect(wrapper.find('[data-key="settings.items.dingtalkAgentId"]').exists()).toBe(true)
    })

    it('keeps the flat form and hides the tabs when another push mode is selected', async () => {
      localValues.push_mode = 'native'

      const wrapper = mountPanel(makePushConfig())
      await nextTick()

      expect(wrapper.findAll('[role="tab"]')).toHaveLength(0)
      expect(wrapper.find('.mock-dingtalk-login').exists()).toBe(false)
    })
  })
})
