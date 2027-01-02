import { describe, expect, it, vi, beforeEach, afterEach, beforeAll } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref, reactive, nextTick, defineComponent, type Component } from 'vue'
import { categoryItems, type ItemSpec } from '@/components/settings/settingsFieldMap'

// Imported lazily (in beforeAll) rather than statically: the settings module
// graph now reaches modules that call `useSettingsConfig()` at MODULE level
// (the dock plugin runtime reads the feature switches that way). A static
// import evaluates that graph before this file's `localConfig` / `serverConfig`
// fixtures exist, and the vi.mock factory below then hits their TDZ. Importing
// after the fixtures are initialised keeps the mock factory happy without
// making the fixtures hoisted refs.
let SettingsCategory: Component
import { rememberProviderNames } from '@/utils/providerNames'

// Mock composables
const mockSetLocalConfig = vi.fn()
const mockSetServerValue = vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [] })
const mockGetServerValueWithDefault = vi.fn()
const mockPatchAgentPref = vi.fn().mockResolvedValue(undefined)
const mockGetAgentModelPref = vi.fn().mockReturnValue(null)
const mockGetAgentThinkingPref = vi.fn().mockReturnValue(null)
const mockLoadAgents = vi.fn()
const mockUpdateAgentField = vi.fn()
const mockDownloadByUrl = vi.hoisted(() => vi.fn())

vi.mock('@/utils/download', async importOriginal => ({
  ...await importOriginal<Record<string, unknown>>(),
  downloadByUrl: mockDownloadByUrl,
}))

const localConfig = reactive<Record<string, any>>({
  theme: 'auto',
  locale: 'zh',
  autoSpeech: false,
  preventScreenLock: false,
  swipeSession: false,
  showHidden: false,
  wordWrap: true,
  lineNumbers: true,
  stickyScroll: false,
  fileView: 'list',
  sortField: null,
  sortDir: 'asc',
  recentFilesCount: 10,
  terminalFontSize: 12,
  androidLogCapture: false,
  uiScale: 1,
  chatFontSize: 1,
  fileFontSize: 1,
  notificationSound: true,
  headerShortcutTips: true,
  // Per-device wallpaper choice (localStorage-backed). Scaffolded to an
  // enabled wave so the panel renders its active state; the real factory
  // default (off) is asserted in useSettingsConfig.test.ts.
  wallpaperEnabled: true,
  wallpaperMode: 'wave',
  wallpaperLocalSelected: '',
})

const serverConfig = ref<Record<string, any>>({
  version: 'dev',
  default_agent: '',
  chat: { initial_messages: 20, page_size: 20, system_prompt_interval: 0, recommend_enabled: false, recommend_context_messages: 5 },
  session: { max_count: 10, deleted_retention_enabled: true, deleted_retention_days: 7 },
  recent_projects: { max_count: 10 },
  file_search: { display_limit: 50 },
  upload: { max_size_mb: 100, max_files: 20 },
  terminal: { enabled: true, idle_timeout: '10m', max_sessions: 10, buffer_lines: 2000 },
  tts: { engine: 'edge', voice: '', speed: 1.0, max_cache_files: 100, format: '' },
  rag: { enabled: false, base_url: 'http://localhost:11434', model: 'bge-m3', api_key: '', chunk_size: 512, search_limit: 5 },
  port_forward: { enabled: true, port: 0 },
  summarize: { backend: 'simple', model: '' },
  tls: { cert_dir: '' },
})

const mockAgents = [
  { id: 'codebuddy', name: 'CodeBuddy', backend: 'codebuddy', models: [{ id: 'glm-5.1', name: 'GLM 5.1', default: true }, { id: 'glm-4', name: 'GLM 4', default: false }], thinkingEffortLevels: ['low', 'medium', 'high'], thinkingEffort: 'medium', preferredModel: '' },
  { id: 'claude', name: 'Claude', backend: 'claude', models: [{ id: 'claude-sonnet', name: 'Sonnet', default: true }], thinkingEffortLevels: [], thinkingEffort: '', preferredModel: '' },
]

vi.mock('@/composables/useSettingsConfig', () => ({
  getEffectiveUIScale: () => mockEffectiveUIScale.value,
  autoFitUIScale: mockAutoFitUIScale,
  useSettingsConfig: () => ({
    localConfig,
    serverConfig,
    setLocalConfig: mockSetLocalConfig,
    getServerValueWithDefault: mockGetServerValueWithDefault,
    setServerValue: mockSetServerValue,
    patchAgentPref: mockPatchAgentPref,
    getAgentModelPref: mockGetAgentModelPref,
    getAgentThinkingPref: mockGetAgentThinkingPref,
  }),
}))

vi.mock('@/composables/useAgents', () => ({
  // useSessionIdentity (reached transitively via usePortForward) calls this at
  // module-evaluation time, so the mock must provide it or the import throws.
  registerIdentityUpdaters: vi.fn(),
  useAgents: () => ({
    agents: ref(mockAgents),
    loadAgents: mockLoadAgents,
    updateAgentField: mockUpdateAgentField,
    getAgentModels: (agentId: string) => {
      const a = mockAgents.find(a => a.id === agentId)
      return a?.models || []
    },
    getAgentThinkingEffortLevels: (agentId: string) => {
      const a = mockAgents.find(a => a.id === agentId)
      return a?.thinkingEffortLevels || []
    },
    hasThinkingEffortLevels: (agentId: string) => {
      const a = mockAgents.find(a => a.id === agentId)
      return (a?.thinkingEffortLevels?.length || 0) > 0
    },
    getDefaultModelId: (agentId: string) => {
      const a = mockAgents.find(a => a.id === agentId)
      if (a?.preferredModel) return a.preferredModel
      if (!a?.models?.length) return ''
      const def = a.models.find((m: any) => m.default)
      return def ? def.id : a.models[0].id
    },
    getAgent: (agentId: string) => {
      return mockAgents.find(a => a.id === agentId) || null
    },
    getAgentAvailableModes: () => [],
      getAgentAvailableConfigOptions: () => [],
  }),
}))

// Hoisted (and deliberately a plain object, not a ref) because the vi.mock
// factory below runs before module imports — a `ref()` here would hit the TDZ
// on the hoisted vue import. Cases set `.value` before mounting, so the render
// reads the intended value without needing reactivity.
const mockIsAppMode = vi.hoisted(() => ({ value: false }))
// Mutable so a case can flip the desktop-shell flag. BOTH native hosts report
// isAppMode === true, so "Android app only" rows can only be distinguished by
// consulting isDesktopApp.
const mockIsDesktopApp = vi.hoisted(() => ({ value: false }))
const mockIsHarmonyApp = vi.hoisted(() => ({ value: false }))
vi.mock('@/composables/useAppMode', () => ({
  useAppMode: () => ({ isAppMode: mockIsAppMode, isDesktopApp: mockIsDesktopApp }),
}))

// The component reads the host axis through usePlatformDetect, NOT useAppMode.
// The real composable copies useAppMode into module-level refs behind a
// `platformInitialized` guard, so it would snapshot whatever the FIRST test in
// this file set and ignore every later change — which is exactly the
// order-dependent failure this mock prevents. Deriving the axes per call from
// the explicit host flags keeps each test's platform setup meaningful.
vi.mock('@/composables/usePlatformDetect', () => ({
  usePlatformDetect: () => ({
    isElectron: { value: mockIsDesktopApp.value },
    isAndroidApp: { value: mockIsAppMode.value && !mockIsDesktopApp.value && !mockIsHarmonyApp.value },
    isHarmonyApp: { value: mockIsHarmonyApp.value },
    isWebApp: { value: !mockIsAppMode.value },
    isNativeApp: { value: mockIsAppMode.value },
    isTouchPrimary: { value: false },
  }),
}))

// The scale slider displays the factor actually in effect. Stubbed as a plain
// holder so cases can control it without depending on the real screen height.
const mockEffectiveUIScale = vi.hoisted(() => ({ value: 1 }))

// The auto-fit button. The REAL computation (screen height → factor → stored
// value) is covered in useSettingsConfig.test.ts against the unmocked module;
// here we only pin that clicking the row reaches this path at all.
const mockAutoFitUIScale = vi.hoisted(() => vi.fn(() => 1.5))

const mockCanInstallPwa = ref(false)
const mockIsIOS = ref(false)
const mockInstallPwa = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/usePwaInstall', () => ({
  usePwaInstall: () => ({
    canInstallPwa: mockCanInstallPwa,
    isIOS: mockIsIOS,
    showPwaInstall: ref(true),
    showApkDownload: ref(false),
    installPwa: mockInstallPwa,
  }),
}))

// Mutable so individual tests can simulate "a download exists for this
// platform" — the row's visibility depends on it.
const mockDesktopDownload = {
  latest: ref(null),
  loading: ref(false),
  isDesktop: false,
  loadLatest: vi.fn(),
  currentDownloadUrl: () => '',
  downloadDesktop: vi.fn(),
}

vi.mock('@/composables/useDesktopDownload', () => ({
  useDesktopDownload: () => mockDesktopDownload,
}))

vi.mock('@/utils/api', () => ({
  apiPost: vi.fn().mockResolvedValue({ needs_restart: true }),
  apiGet: vi.fn().mockResolvedValue({ dir: '', fonts: [] }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// The clipboard utility reaches for navigator.clipboard, which jsdom does not
// implement; the row's whole behaviour is "hand the command over", so the mock
// is what the assertion looks at.
const mockCopyText = vi.fn((_text: string, onSuccess?: () => void) => { onSuccess?.() })
vi.mock('@/utils/clipboard', () => ({
  copyText: (text: string, onSuccess?: () => void, onError?: () => void) => mockCopyText(text, onSuccess, onError),
}))


const mockDialogConfirm = vi.fn().mockResolvedValue(false)
vi.mock('@/composables/useDialog.ts', () => ({
  useDialog: () => ({ confirm: mockDialogConfirm }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { ok: '确定' },
      settings: {
        needsRestart: '需重启',
        categories: { chat: '聊天', agents: '专家', appearance: '外观', tts: '语音', portForward: '端口映射', push: '推送', terminal: '终端', rag: 'RAG', project: '项目', files: '文件', about: '关于', android: 'Android', security: '安全', basic: '其他' },
        // Only the interpolation key: the banner's title is asserted as a raw
        // key below (this fixture carries no copy), but the query itself must
        // render, so its wrapper has to resolve.
        search: { filteredQuery: '「{query}」' },
        items: {
          defaultAgent: '默认专家',
          preventScreenLock: '输出期间不锁屏',
          preventScreenLockDesc: 'AI 输出期间抑制屏幕休眠',
          swipeSession: '滑动切换会话',
          swipeSessionDesc: '聊天区域左右滑动切换会话',
          chatInitialMessages: '初始消息数',
          chatInitialMessagesDesc: '打开会话时加载的消息数量',
          chatPageSize: '每页消息数',
          chatPageSizeDesc: '每页消息数',
          chatSystemPromptInterval: '系统提示间隔',
          chatSystemPromptIntervalDesc: '每隔多少条消息插入一次系统提示',
          chatRecommendEnabled: '推荐回复',
          chatRecommendEnabledDesc: '推荐回复',
          chatRecommendContextMessages: '推荐上下文消息数',
          chatRecommendContextMessagesDesc: '推荐上下文消息数',
          sessionMaxCount: '最大会话数',
          sessionMaxCountDesc: '最大会话数',
          sessionSortRecent: '会话按最近活动排序',
          sessionSortRecentDesc: '会话按最近活动排序',
          deletedRetentionEnabled: '自动清理已删除会话',
          deletedRetentionEnabledDesc: '已删除会话到期后自动物理删除',
          deletedRetentionDays: '保留天数',
          deletedRetentionDaysDesc: '已删除会话保留天数',
          recentProjectsMaxCount: '最近项目数量',
          recentProjectsMaxCountDesc: '最近项目数量',
          fileSearchDisplayLimit: '搜索结果数量上限',
          fileSearchDisplayLimitDesc: '搜索结果数量上限',
          theme: '主题',
          themeDesc: '主题',
          locale: '语言',
          localeDesc: '语言',
          uiScale: '界面缩放',
          uiScaleDesc: '界面缩放',
          chatFontSize: '聊天字号',
          chatFontSizeDesc: '聊天字号说明',
          fileFontSize: '文件字号',
          fileFontSizeDesc: '文件字号说明',
          uiScaleAutoFit: '自动适配',
          uiScaleAutoFitDesc: '自动适配',
          uiScaleAutoFitDone: '已按当前屏幕适配为 {pct}%',
          headerShortcutTips: '顶栏快捷键提示',
          headerShortcutTipsDesc: '顶栏快捷键提示',
          ttsEngine: 'TTS引擎',
          ttsEngineDesc: 'TTS引擎',
          ttsEngineEdge: 'Edge',
          ttsEngineSection: 'TTS 引擎',
          voiceSummarySection: '语音摘要',
          summarizeTtsSection: '语音摘要',
          summarizeTtsBackendDesc: '对 AI 输出的消息进行摘要，便于语音朗读',
          summarizeAutoJunkRatio: '自动判定杂质比例阈值',
          summarizeAutoJunkRatioDesc: '自动模式下按杂质比例决定是否走大模型摘要',
          ttsVoice: '语音',
          ttsSpeed: '语速',
          summarizeBackend: '摘要方式',
          summarizeSimple: '简单',
          summarizeApi: 'API',
          summarizeModel: '通用辅助模型',
          apiHeader: 'API',
          apiBaseUrl: 'API地址',
          apiKey: 'API密钥',
          ttsMaxCacheFiles: '缓存上限',
          ragSearchPoolSize: '搜索池大小',
          ragBaseUrl: '嵌入接口地址',
          ragModel: '嵌入模型',
          portForwardEnabled: '启用端口映射',
          portForwardPort: 'SSH 隧道端口',
          portForwardPortAuto: '自动',
          portForwardHeader: '端口映射',
          ttsCacheHeader: '缓存',
          terminalEnabled: '启用终端',
          terminalIdleTimeout: '空闲超时',
          terminalMaxSessions: '最大会话',
          terminalBufferLines: '缓冲行数',
          terminalFontSize: '终端字号',
          showHidden: '显示隐藏文件',
          showHiddenDesc: '显示隐藏文件',
          wordWrap: '自动换行',
          wordWrapDesc: '自动换行',
          lineNumbers: '行号',
          lineNumbersDesc: '行号',
          stickyScroll: '粘性滚动',
          stickyScrollDesc: '粘性滚动',
          fileView: '视图模式',
          fileViewDesc: '视图模式',
          fileViewTree: '树状',
          fileViewList: '列表',
          fileViewGrid: '网格',
          recentFilesCount: '最近文件数量',
          recentFilesCountDesc: '最近文件数量',
          sortField: '默认排序',
          sortFieldDesc: '默认排序',
          sortFieldDefault: '默认',
          sortFieldName: '按名称',
          sortFieldTime: '按时间',
          sortFieldType: '按类型',
          sortFieldSize: '按大小',
          sortDir: '排序方向',
          sortDirHint: '排序方向',
          sortDirAsc: '升序',
          sortDirDesc: '降序',
          inAppNotifySection: '应用内通知',
          inAppNotification: '应用内完成通知',
          inAppNotificationDesc: '会话或任务完成时弹出结果卡片',
          desktopNotifySection: '桌面端通知',
          desktopNotification: '桌面端系统通知',
          desktopNotificationDesc: '页面最小化时用系统通知提醒',
          desktopSystemSection: '桌面与系统',
          screenshotHotkeyEnabled: '启用截图快捷键',
          screenshotHotkeyEnabledDesc: '关闭后释放全局快捷键，需要时再打开',
          screenshotHotkey: '截图快捷键',
          screenshotHotkeyDesc: '在任意界面按下即可框选截图',
          mobileNotifySection: '移动端通知',
          notificationSound: '任务完成提示音',
          notificationSoundDesc: '任务完成或需要审批时播放提示音和振动',
          uploadMaxSize: '上传大小上限',
          uploadMaxSizeDesc: '上传大小上限',
          uploadMaxFiles: '上传文件上限',
          uploadMaxFilesDesc: '上传文件上限',
          ragChunkSize: '分块大小',
          ragSearchLimit: '搜索结果数',
          ragBatchSize: '索引器批次大小',
          aboutServerVersion: '服务器版本',
          aboutServerVersionDesc: '服务器版本',
          aboutBrandSlogan: '多端一体的 AI 工作台',
          aboutHomepage: '项目主页',
          aboutHomepageDesc: '在浏览器中打开项目主页',
          aboutGithub: 'GitHub 主页',
          aboutGithubDesc: '在浏览器中打开 GitHub 仓库',
          aboutFeedback: '问题反馈',
          aboutFeedbackDesc: '前往 GitHub 提交问题或建议',
          aboutAppVersion: 'APP版本',
          aboutAppVersionDesc: 'APP版本',
          serverRestart: '重启服务器',
          logCapture: '日志抓取',
          reconfigureServer: '重新配置服务器',
          forgeEnabledSection: '启用',
          forgeSection: '凭据',
          forgeEnabled: '启用代码托管集成',
          featureStatusSection: '功能状态',
          featureStatusEnabled: '已启用',
          featureStatusDisabled: '已停用',
          featureStatusGoManage: '去功能编排',
          featureStatusForge: '代码托管集成',
          forgePlatformsDesc: '支持 GitHub、GitLab（自建实例也可以）和 Gitea / Forgejo。',
          featureStatusMail: '邮件功能',
          featureStatusTerminal: '终端',
          featureStatusTasks: '任务调度',
          featureStatusShare: '分享中心',
          forgeEnabledDesc: '关闭后会停止同步',
          mailEnabledDesc: '关闭后不再后台收信',
          terminalStatusDesc: '开关在「功能编排」里。',
          tasksStatusDesc: '开关在「功能编排」里。',
          shareStatusDesc: '开关在「功能编排」里。',
          forgeEnabledDesc: '关闭后会停止同步，并解除所有项目已关联的仓库。',
          forgeDisableConfirmTitle: '关闭代码托管集成',
          forgeDisableConfirm: '关闭后将解除所有项目已关联的仓库。',
          forgeDisableConfirmAction: '关闭集成',
          forgeCredentials: '访问令牌',
          forgeCredentialsDesc: '访问令牌',
          agentModel: '首选模型',
          agentThinking: '思考强度',
          themeAuto: '自动',
          themeLight: '浅色',
          themeDark: '深色',
          localeZh: '中文',
          localeEn: 'English',
          changePassword: '修改密码',
          changePasswordDesc: '更改登录密码',
          trustedCerts: '已信任的证书',
          trustedCertsDesc: '清除为自签名服务器记住的证书',
          trustedCertsCleared: '已清除，下次连接会重新确认证书',
          trustedCertsConfirm: '清除所有已信任的自签名证书？',
          addToHomeScreen: '添加到主屏幕',
          downloadDesktopApp: '下载桌面版',
          downloadDesktopAppDesc: '下载桌面版',
          downloadAndroidApp: '下载APK',
          showWelcome: '打开欢迎界面',
          showWelcomeDesc: '打开欢迎界面',
          checkUpgrade: '检查更新',
          checkUpgradeDesc: '检查更新',
          registerService: '注册为系统服务',
          registerServiceDesc: '在终端运行 clawbench service install',
          registerServiceCopied: '命令已复制：clawbench service install',
          saveFailed: '保存失败',
          passwordChanged: '密码修改成功',
          passwordDiscarded: '密码已丢弃',
          restartServer: '重启服务器',
          restartServerDesc: '重启服务器',
          restartServerConfirm: '确定重启？',
          tlsCertDir: 'TLS证书目录',
          tlsCertDirDesc: 'TLS证书目录',
          // Section headers
          chatInteractionSection: '交互',
          chatMessageSection: '消息与历史',
          deletedRetentionSectionHeader: '删除留存',
          recommendSectionHeader: '推荐回复',
          appearanceDisplaySection: '显示',
          appearanceHeaderSection: '顶栏',
          wallpaperSection: '背景图',
          wallpaper: '背景图',
          wallpaperDesc: '上传背景图',
          wallpaperUpload: '上传背景图',
          wallpaperReplace: '更换',
          wallpaperRemove: '移除',
          wallpaperSetOk: '已设置',
          wallpaperRemoved: '已移除',
          wallpaperUploadFailed: '上传失败',
          wallpaperRemoveFailed: '移除失败',
          wallpaperSaveFailed: '保存失败',
          wallpaperLoading: '加载中…',
          wallpaperPreview: '预览',
          wallpaperPanelOpacity: '面板不透明度',
          wallpaperPanelOpacityDesc: '描述',
          projectSectionHeader: '项目',
          searchSectionHeader: '搜索',
          fileDisplaySection: '文件显示',
          uploadSection: '上传',
          aboutVersionSection: '版本',
          aboutProjectSection: '项目',
          aboutActionsSection: '操作',
          securitySection: '安全',
          debugSection: '调试',
          summaryModelRow: '通用辅助模型',
          helperSceneNextStep: '下一步建议',
          helperSceneNextStepDesc: '回复完成后给出下一步可以做什么',
          helperSceneAutoRename: '会话标题',
          helperSceneAutoRenameDesc: '自动改名和手动「生成标题」共用',
          helperSceneTtsSummary: '语音朗读摘要',
          helperSceneTtsSummaryDesc: '把回复压成适合朗读的短文本',
          helperModelFollowGeneral: '跟随通用辅助模型',
          summaryModelConfigured: '已配置',
          summaryModelNotConfigured: '未配置',
        },
        dialog: {
          changePasswordTitle: '修改密码',
          currentPassword: '当前密码',
          newPassword: '新密码',
          confirmPassword: '确认密码',
          currentPasswordPlaceholder: '输入当前密码',
          newPasswordPlaceholder: '输入新密码',
          confirmPasswordPlaceholder: '再次输入新密码',
          changePasswordBtn: '修改',
          changingPassword: '修改中...',
          passwordChanged: '密码修改成功',
          wrongCurrentPassword: '当前密码错误',
          passwordTooShort: '密码太短',
          passwordMismatch: '密码不一致',
          passwordSameAsOld: '新密码与旧密码相同',
          currentPasswordRequired: '请输入当前密码',
          passwordTooManyAttempts: '尝试次数过多',
          passwordChangeFailed: '密码修改失败',
        },
      },
    },
  },
})

// The settings module graph is imported only once the fixtures above exist
// (see the note at the import site). `mountCategory` runs inside cases, so a
// file-level beforeAll is early enough for every one of them. The generous
// timeout covers transforming that graph on a cold cache.
beforeAll(async () => {
  SettingsCategory = (await import('@/components/settings/SettingsCategory.vue')).default
}, 120_000)

/**
 * Stubs for the card bodies that used to be static imports here.
 *
 * Card bodies are now lazy `cardBody` declarations owned by the field tables
 * (and, for plugins, by the plugin directory). These names used to be stubs in
 * every mount, which ALSO kept the async component from running its loader;
 * with the component no longer imported by SettingsCategory, an unstubbed body
 * would mount for real — and mounting, say, MailSetting re-supplies its own
 * global stubs and pulls a full settings page into a unit test.
 *
 * `true` renders the stub WITHOUT invoking the loader, so the pages that are
 * not under test stay inert. A test that asserts on a body removes its stub.
 */
const DrawerStub = defineComponent({
  name: 'BottomSheet',
  props: ['open', 'title', 'size', 'auto', 'maximized'],
  emits: ['close'],
  template: '<div v-if="open" class="drawer-stub" :data-title="title"><slot /></div>',
})

// Models the real BottomSheet's kept-alive slot after the first open, so a
// closed drawer still exposes its content unless the caller guarded it.
const PersistentDrawerStub = defineComponent({
  name: 'BottomSheet',
  props: ['open', 'title', 'size', 'auto', 'maximized'],
  emits: ['close'],
  template: '<div class="drawer-stub" :data-title="title"><slot /></div>',
})

const CARD_BODY_STUBS = {
  SettingsGroupPanel: true,
  IosInstallDrawer: true,
  UpgradeDialog: true,
  BottomSheet: DrawerStub,
  ProviderIcon: true,
  PasswordChangeDialog: true,
  ProjectsSetting: true,
  ProjectDetailSetting: true,
  TlsCertPanel: true,
  MCPSetting: true,
  ProviderSetting: true,
  SkillsDirsSetting: true,
  SkillsReposSetting: true,
  SkillsDiscoveredSetting: true,
  ForgeCredentialsRow: true,
  MailSetting: true,
} as const

function mountCategory(categoryId: string, { deep = false, attach = false, stubs = {} }: { deep?: boolean; attach?: boolean; stubs?: Record<string, unknown> } = {}) {
  return mount(SettingsCategory, {
    props: { categoryId },
    attachTo: attach ? document.body : undefined,
    global: {
      plugins: [i18n],
      // A per-test entry overrides the default stub (e.g. `false` mounts the
      // real card body instead of the inert stub).
      stubs: deep ? {} : { ...CARD_BODY_STUBS, ...stubs },
    },
  })
}

afterEach(() => {
  document.body.querySelectorAll('.bs-overlay').forEach((el) => el.remove())
})

/**
 * Look up the lazy `cardBody` a page declares for one of its cards (test
 * helper).
 *
 * The body is asserted by mounting it directly: under jsdom an async component
 * whose loader dynamic-imports a module does not settle while it sits in a card
 * slot of a mounted subtree, so "mount the page, assert the body" would hang
 * rather than fail.
 */
function declaredCardBody(categoryId: string, key: string): ItemSpec {
  const entry = categoryItems[categoryId]?.find(e => e.type === 'item' && e.spec.key === key)
  expect(entry, `${categoryId}/${key} must exist`).toBeDefined()
  const spec = (entry as { type: 'item'; spec: ItemSpec }).spec
  expect(typeof spec.cardBody?.load, `${categoryId}/${key} must declare a cardBody`).toBe('function')
  return spec
}

describe('SettingsCategory', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // Reset app mode: individual cases flip it to cover the app-only rows.
    mockIsAppMode.value = false
    mockIsDesktopApp.value = false
    mockIsHarmonyApp.value = false
    // Reset the scale-related state: cases override the effective factor.
    localConfig.uiScale = 1
    mockEffectiveUIScale.value = 1
    mockAutoFitUIScale.mockReset()
    mockAutoFitUIScale.mockReturnValue(1.5)
    mockDialogConfirm.mockResolvedValue(false)
    // Scaffold the wallpaper as enabled; the off-by-default case flips it and
    // must not leak into later cases (the fixture is module-level reactive).
    localConfig.wallpaperEnabled = true
    localConfig.wallpaperMode = 'wave'
    mockGetServerValueWithDefault.mockImplementation((key: string) => {
      // Simple flat-dot-path resolver against serverConfig
      const parts = key.split('.')
      let current: any = serverConfig.value
      for (const p of parts) {
        if (current == null || typeof current !== 'object') return undefined
        current = current[p]
      }
      return current
    })
  })

  // ─── Chat category ──────────────────────────────
  describe('chat category', () => {
    // 自动朗读是输入栏上的临时状态（本轮想不想听），不是配置 —— 面板里不该有
    // 这个开关。它的位置在聊天输入栏那个喇叭按钮上。
    it('does not render the transient auto-speech toggle in the panel', () => {
      const wrapper = mountCategory('chat')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const autoSpeechItem = allItems.find(i => i.props().settingKey === 'autoSpeech')
      expect(autoSpeechItem).toBeFalsy()
    })

    it('renders the read-aloud timing select and saves it locally', async () => {
      const wrapper = mountCategory('chat')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const modeItem = allItems.find(i => i.props().settingKey === 'speechMode')
      expect(modeItem, '朗读时机 row must be present').toBeTruthy()
      expect(modeItem!.props().type).toBe('select')
      expect(modeItem!.props().disabled, '面板里没有可依赖的开关，这一行不能被灰掉').toBe(false)

      await modeItem!.vm.$emit('update:modelValue', 'during')
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('speechMode', 'during')
    })

    it('PATCHes chat.initial_messages when number changed', async () => {
      const wrapper = mountCategory('chat')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '初始消息数')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', 30)
      await wrapper.vm.$nextTick()

      expect(mockSetServerValue).toHaveBeenCalledWith('chat.initial_messages', 30)
    })

    // The session list and the session lifecycle moved to 会话管理. Keeping a
    // copy here is what the split was meant to end, so pin the absence.
    it('no longer owns the session-list rows', () => {
      const wrapper = mountCategory('chat')
      const labels = wrapper.findAllComponents({ name: 'SettingsItem' }).map(i => i.props().label)
      expect(labels).not.toContain('滑动切换会话')
      expect(labels).not.toContain('最大会话数')
      expect(labels).not.toContain('会话按最近活动排序')
    })
  })

  // ─── Sessions category ──────────────────────────
  describe('sessions category', () => {
    it('renders swipeSession as switch item', () => {
      const wrapper = mountCategory('sessions')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const swipeSessionItem = allItems.find(i => i.props().label === '滑动切换会话')
      expect(swipeSessionItem).toBeTruthy()
      expect(swipeSessionItem!.props().type).toBe('switch')
    })

    it('saves swipeSession locally when toggled', async () => {
      const wrapper = mountCategory('sessions')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const swipeSessionItem = allItems.find(i => i.props().label === '滑动切换会话')
      expect(swipeSessionItem).toBeTruthy()

      await swipeSessionItem!.vm.$emit('update:modelValue', true)
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('swipeSession', true)
    })

    it('PATCHes session.max_count when number changed', async () => {
      const wrapper = mountCategory('sessions')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '最大会话数')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', 20)
      await wrapper.vm.$nextTick()

      expect(mockSetServerValue).toHaveBeenCalledWith('session.max_count', 20)
    })

    it('session.max_count should NOT be marked as needsRestart (hot-reload field)', async () => {
      const wrapper = mountCategory('sessions')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '最大会话数')
      expect(item).toBeTruthy()
      // session.max_count is hot-reloadable via applyHotReloadGlobals, no restart needed
      expect(item!.props().needsRestart).toBe(false)
    })

    it('PATCHes chat.session_sort_recent and bumps sessionListVersion', async () => {
      const { store } = await import('@/stores/app')
      const before = store.state.sessionListVersion
      const wrapper = mountCategory('sessions')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '会话按最近活动排序')
      expect(item).toBeTruthy()
      expect(item!.props().type).toBe('switch')

      await item!.vm.$emit('update:modelValue', true)
      await wrapper.vm.$nextTick()

      expect(mockSetServerValue).toHaveBeenCalledWith('chat.session_sort_recent', true)
      // The list order is computed server-side; without this bump the sidebar
      // behind the settings overlay would keep the old order until some other
      // event reloaded it.
      expect(store.state.sessionListVersion).toBe(before + 1)
    })

    it('keeps the session-search knobs here, not on the RAG page', () => {
      const wrapper = mountCategory('sessions')
      const labels = wrapper.findAllComponents({ name: 'SettingsItem' }).map(i => i.props().label)
      expect(labels).toContain('保留天数')
      expect(labels).toContain('搜索结果数')
      expect(labels).toContain('搜索池大小')
      expect(labels).toContain('索引器批次大小')
    })
  })

  describe('tts category', () => {
    // Cards are grouped by CONSECUTIVE sectionHeader, so a summary row without
    // one is flushed into the trailing "其他" card. That split the voice
    // summary settings across two cards (the ratio row ended up alone under
    // "其他"). All three summary rows must share the 语音摘要 card.
    it('keeps every voice-summary row in a single 语音摘要 card', () => {
      serverConfig.value.summarize = { tts_backend: 'auto', auto_junk_ratio: 0.5 }
      const wrapper = mountCategory('tts')
      const titles = wrapper.findAllComponents({ name: 'SettingsCard' }).map(c => c.props().title)

      expect(titles).toEqual(['TTS 引擎', '语音摘要'])
      expect(titles).not.toContain('其他')

      const summaryCard = wrapper
        .findAllComponents({ name: 'SettingsCard' })
        .find(c => c.props().title === '语音摘要')!
      const keys = summaryCard.findAll('[data-settings-key]').map(el => el.attributes('data-settings-key'))
      expect(keys).toEqual(['summarize.tts_backend', 'helperTask:tts_summary', 'summarize.auto_junk_ratio'])
    })
  })

  // ─── 视频会议 category ──────────────────────────────
  describe('meeting category', () => {
    // The relay endpoint/credential is installation-wide, so it lives here
    // instead of the per-meeting create form. The card body is a dedicated
    // component, and a section header with no matching render branch would
    // leave an empty card — the exact failure this pins.
    it('renders the relay form in its own card', async () => {
      // The meeting page's field table (plugins/live/settings.ts) declares
      // MeetingRelaySetting as this card's body; its content is covered by
      // MeetingRelaySetting.test.ts. Here only the declaration matters.
      const spec = declaredCardBody('meeting', 'meetingRelay')
      expect(spec.sectionHeader).toBe('settings.items.meetingRelaySection')
    })
  })

  // ─── Shared AI-summary-model status ─────────────────────
  describe('AI summary model status', () => {
    /** 场景行：每个场景一个 label（不再是三行共用一个「通用辅助模型」）。*/
    const SCENE_LABELS = ['下一步建议', '会话标题', '语音朗读摘要']

    function jumpRows(wrapper: ReturnType<typeof mountCategory>) {
      return wrapper
        .findAllComponents({ name: 'SettingsItem' })
        .filter(i => SCENE_LABELS.includes(String(i.props().label)))
    }

    afterEach(() => {
      delete (serverConfig.value as Record<string, unknown>).helper_model
    })

    it('marks the model rows unconfigured when no provider is bound', () => {
      delete (serverConfig.value as Record<string, unknown>).helper_model
      const rows = jumpRows(mountCategory('chat'))
      expect(rows.length).toBeGreaterThan(0)
      for (const row of rows) {
        expect(row.props().summaryModelStatus).toBe('unconfigured')
      }
    })

    // 场景自己配了模型，那一行要显示"已配置" —— 只看通用辅助模型的话，
    // 「场景单配好了、通用那个没配」的行会显示未配置，明明能用却说没配。
    it('marks a scene row configured when the scene has its own model', () => {
      ;(serverConfig.value as Record<string, unknown>).helper_model = {
        tasks: { next_step: { provider_id: 9, model: 'gpt-4o-mini' } },
      }
      const wrapper = mountCategory('chat')
      const rows = jumpRows(wrapper)
      const nextStep = rows.find((r) => r.props().settingKey === 'helperTask:next_step')
      expect(nextStep, 'the 下一步建议 row must be present').toBeDefined()
      expect(nextStep!.props().summaryModelStatus).toBe('configured')
    })

    it('marks the model rows configured once a provider is bound', () => {
      ;(serverConfig.value as Record<string, unknown>).helper_model = { provider_id: 7 }
      const rows = jumpRows(mountCategory('chat'))
      expect(rows.length).toBeGreaterThan(0)
      for (const row of rows) {
        expect(row.props().summaryModelStatus).toBe('configured')
      }
    })

    it('labels a scene row as "provider · model" when it has its own model', async () => {
      // 场景自己配了模型：显示 "提供商 · 模型"（两个提供商可以服务同一个模型
      // id，只显示 id 会让切提供商看起来像什么都没变）。
      ;(serverConfig.value as Record<string, unknown>).helper_model = {
        provider_id: 1,
        model: 'general',
        tasks: { next_step: { provider_id: 4242, model: 'gpt-4o' } },
      }
      const wrapper = mountCategory('chat')
      const row = () => jumpRows(wrapper)[0]
      await flushPromises()
      // 提供商名字还没加载时，退回只显示模型 id。
      expect(row().props().modelValue).toBe('gpt-4o')

      // 名字后到（提供商页 / 选择器会把它记下来），这一行要跟着变，不能重挂载。
      rememberProviderNames([{ id: 4242, name: 'MiniMax' }])
      await nextTick()
      expect(row().props().modelValue).toBe('MiniMax · gpt-4o')
    })

    it('says a scene follows the general model when it has none of its own', () => {
      ;(serverConfig.value as Record<string, unknown>).helper_model = { provider_id: 7, model: 'general' }
      const wrapper = mountCategory('chat')
      expect(jumpRows(wrapper)[0].props().modelValue).toBe('跟随通用辅助模型')
    })

    it('leaves rows without the opt-in flag without a status', () => {
      ;(serverConfig.value as Record<string, unknown>).helper_model = { provider_id: 7 }
      const wrapper = mountCategory('sessions')
      const plain = wrapper
        .findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '最大会话数')
      expect(plain!.props().summaryModelStatus).toBeUndefined()
    })
  })

  // ─── ProjectFiles category ──────────────────────────────
  describe('files category', () => {
    it('saves showHidden locally when toggled', async () => {
      const wrapper = mountCategory('files')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '显示隐藏文件')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', true)
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('showHidden', true)
    })

    it('PATCHes upload.max_size_mb when changed', async () => {
      const wrapper = mountCategory('files')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '上传大小上限')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', 200)
      await wrapper.vm.$nextTick()

      expect(mockSetServerValue).toHaveBeenCalledWith('upload.max_size_mb', 200)
    })

    it('PATCHes upload.max_files when changed', async () => {
      const wrapper = mountCategory('files')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '上传文件上限')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', 50)
      await wrapper.vm.$nextTick()

      expect(mockSetServerValue).toHaveBeenCalledWith('upload.max_files', 50)
    })
  })

  // ─── Appearance category ──────────────────────────────
  describe('appearance category', () => {
    it('saves theme locally when selected', async () => {
      const wrapper = mountCategory('appearance')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '主题')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', 'dark')
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('theme', 'dark')
    })

    it('saves locale locally when selected', async () => {
      const wrapper = mountCategory('appearance')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '语言')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', 'en')
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('locale', 'en')
    })

    it('declares the wallpaper component as the card body', () => {
      // The body is no longer imported by SettingsCategory: the appearance
      // page's field table names it on the item that opens the card. The
      // component's own behaviour is covered by WallpaperSetting.test.ts.
      const spec = declaredCardBody('appearance', 'panelOpacity')
      expect(spec.sectionHeader).toBe('settings.items.wallpaperSection')
    })

    it('renders the auto-fit row as an action, not a switch', () => {
      const wrapper = mountCategory('appearance')
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '自动适配')
      expect(item).toBeTruthy()
      // A switch would re-derive the factor on every applier call (the jumping
      // this replaced); an action only runs when clicked.
      expect(item!.props().type).toBe('action')
    })

    it('clicking auto-fit runs the one-shot fit', async () => {
      mockAutoFitUIScale.mockReturnValue(1.5)
      const wrapper = mountCategory('appearance')
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '自动适配')
      expect(item).toBeTruthy()

      await item!.vm.$emit('click')
      await wrapper.vm.$nextTick()

      expect(mockAutoFitUIScale).toHaveBeenCalled()
      // The row must not write the setting itself — autoFitUIScale owns the
      // compute + persist so there is a single source of truth.
      expect(mockSetLocalConfig).not.toHaveBeenCalledWith('uiScaleAutoFit', expect.anything())
    })

    it('keeps the scale slider enabled', () => {
      // It used to be disabled while the auto switch was on. Now the auto-fit
      // button writes INTO this slider, so it must always be usable.
      const wrapper = mountCategory('appearance')
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '界面缩放')
      expect(item).toBeTruthy()
      expect(item!.props().disabled).toBe(false)
    })

    it('shows the effective factor on the slider', () => {
      localConfig.uiScale = 1
      mockEffectiveUIScale.value = 2
      const wrapper = mountCategory('appearance')
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '界面缩放')
      expect(item!.props().modelValue).toBe(2)
    })

    it('widens the slider max when the stored factor exceeds the slider ceiling', () => {
      // Auto fit caps at 200% while the slider track ends at 150%; without the
      // widening the thumb would pin to the edge and disagree with the
      // displayed value.
      mockEffectiveUIScale.value = 2
      const wrapper = mountCategory('appearance')
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '界面缩放')
      expect(item!.props().max).toBe(2)
    })

    it('hides the auto-fit row inside the Android app', () => {
      mockIsAppMode.value = true
      const wrapper = mountCategory('appearance')
      const labels = wrapper.findAllComponents({ name: 'SettingsItem' }).map(i => i.props().label)
      expect(labels).not.toContain('自动适配')
      // The manual slider stays available — Android keeps its existing behaviour.
      expect(labels).toContain('界面缩放')
    })
  })

  // ─── About category ──────────────────────────────
  describe('about category', () => {
    it('renders server version as info type', () => {
      const wrapper = mountCategory('about')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '服务器版本')
      expect(item).toBeTruthy()
      expect(item!.props().type).toBe('info')
    })

    it('hides appVersion row when not in App mode', () => {
      const wrapper = mountCategory('about')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const appVersionItem = allItems.find(i => i.props().label === 'APP版本')
      expect(appVersionItem).toBeFalsy()
    })

    it('renders the brand header above the version card', () => {
      const wrapper = mountCategory('about')
      expect(wrapper.findComponent({ name: 'SettingsAboutBrand' }).exists()).toBe(true)
      // The brand block must come first — it is the page's entry point, not a
      // footer after the settings rows.
      expect(wrapper.find('.settings-category').element.firstElementChild?.className)
        .toContain('about-brand')
    })

    it('does not render the brand header on other categories', () => {
      // SettingsAboutBrand is keyed off the category id; a missing guard would
      // put the logo on every settings page.
      expect(mountCategory('chat').findComponent({ name: 'SettingsAboutBrand' }).exists()).toBe(false)
    })

    it('renders the homepage, GitHub and feedback entries in their own card', () => {
      const wrapper = mountCategory('about')
      const labels = wrapper.findAllComponents({ name: 'SettingsItem' })
        .map(i => i.props().label)
      expect(labels).toContain('项目主页')
      expect(labels).toContain('GitHub 主页')
      expect(labels).toContain('问题反馈')

      const card = wrapper.findAllComponents({ name: 'SettingsCard' })
        .find(c => c.props().title === '项目')
      expect(card, 'the project links need their own card, not the actions card').toBeTruthy()
      const cardLabels = card!.findAllComponents({ name: 'SettingsItem' }).map(i => i.props().label)
      expect(cardLabels).toEqual(['项目主页', 'GitHub 主页', '问题反馈'])
    })

    it('opens the project homepage (not the repository) on click', async () => {
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'openProjectHomepage' })
      await nextTick()

      // The web fallback is an anchor click; jsdom records the element only
      // while it is still attached (it is removed after 1s).
      const anchors = document.body.querySelectorAll('a[href]')
      const hrefs = Array.from(anchors).map(a => a.getAttribute('href'))
      expect(hrefs).toContain('https://clawbench.pages.dev')
      anchors.forEach(a => a.remove())
    })

    it('shows the full project homepage address and copies it on click', async () => {
      mockCopyText.mockClear()
      const wrapper = mountCategory('about')
      const row = wrapper.find('[data-settings-key="openProjectHomepage"]')
      expect(row.exists(), 'the homepage row must render').toBe(true)
      expect(row.text()).toContain('https://clawbench.pages.dev')
      const copy = row.find('.settings-item__copy-btn')
      expect(copy.exists(), 'the homepage row must carry a copy button').toBe(true)

      await copy.trigger('click')
      expect(mockCopyText).toHaveBeenCalledTimes(1)
      expect(mockCopyText.mock.calls[0][0]).toBe('https://clawbench.pages.dev')
      expect(document.body.querySelectorAll('a[href="https://clawbench.pages.dev"]').length).toBe(0)
    })

    it('opens the GitHub repository (not the homepage) on click', async () => {
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'openProjectGithub' })
      await nextTick()

      const anchors = Array.from(document.body.querySelectorAll('a[href]'))
      const hrefs = anchors.map(a => a.getAttribute('href'))
      expect(hrefs).toContain('https://github.com/xulongzhe/clawbench')
      expect(hrefs).not.toContain('https://clawbench.pages.dev')
      anchors.forEach(a => a.remove())
    })

    it('shows the full GitHub repository address and copies it on click', async () => {
      mockCopyText.mockClear()
      const wrapper = mountCategory('about')
      const row = wrapper.find('[data-settings-key="openProjectGithub"]')
      expect(row.exists(), 'the GitHub row must render').toBe(true)
      // The full address is visible on the row itself, not only in the click
      // destination: that is what lets users read, select, or copy it.
      expect(row.text()).toContain('https://github.com/xulongzhe/clawbench')
      const copy = row.find('.settings-item__copy-btn')
      expect(copy.exists(), 'the GitHub row must carry a copy button').toBe(true)

      await copy.trigger('click')
      expect(mockCopyText).toHaveBeenCalledTimes(1)
      expect(mockCopyText.mock.calls[0][0]).toBe('https://github.com/xulongzhe/clawbench')
      // Copying must not also fire the row's open-in-browser action.
      expect(document.body.querySelectorAll('a[href^="https://github.com"]').length).toBe(0)
    })

    it('opens the issue template chooser for feedback, not the bare issue list', async () => {
      // The repository ships bug/feature/question issue templates; the chooser
      // page is what lets a reporter pick one. Pointing at /issues would drop
      // them on a list with no obvious way to file.
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'openProjectFeedback' })
      await nextTick()

      const anchors = Array.from(document.body.querySelectorAll('a[href]'))
      const hrefs = anchors.map(a => a.getAttribute('href'))
      expect(hrefs).toContain('https://github.com/xulongzhe/clawbench/issues/new/choose')
      anchors.forEach(a => a.remove())
    })

    it('hands the URL to the native bridge when one is present', async () => {
      // window.open(url, '_blank') is silently swallowed by the Android
      // WebView (no multi-window support), so app mode must go through the
      // bridge instead of the anchor fallback.
      const mockOpenExternalUrl = vi.fn().mockResolvedValue(undefined)
      ;(window as any).ClawBenchNative = { openExternalUrl: mockOpenExternalUrl }
      try {
        const wrapper = mountCategory('about')
        const vm = wrapper.vm as any
        vm.$.setupState.handleClick({ key: 'openProjectFeedback' })
        await nextTick()

        expect(mockOpenExternalUrl).toHaveBeenCalledWith(
          'https://github.com/xulongzhe/clawbench/issues/new/choose',
        )
        // No anchor fallback may fire alongside the bridge call.
        expect(document.body.querySelectorAll('a[href^="https://github.com"]').length).toBe(0)
      } finally {
        delete (window as any).ClawBenchNative
      }
    })
  })

  // ─── Security category ──────────────────────────────
  // 安全页现在是自定义页（SecuritySetting.vue）：一行一个下钻入口，抽屉里才是
  // 原面板。本文件只钉「分类路由到那一页」这一件事；页内每一行的行为在
  // SecuritySetting.test.ts。
  describe('security category', () => {
    it('routes to the security page component', () => {
      const wrapper = mountCategory('security')
      expect(wrapper.findComponent({ name: 'SecuritySetting' }).exists()).toBe(true)
    })

    it('forwards the search filter and the restart event to the page', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'security', searchKeys: ['changePassword'], searchQuery: '密码' },
        global: { plugins: [i18n], stubs: { ...CARD_BODY_STUBS } },
      })
      const page = wrapper.findComponent({ name: 'SecuritySetting' })
      expect(page.exists()).toBe(true)
      expect(page.props('searchKeys')).toEqual(['changePassword'])
      expect(page.props('searchQuery')).toBe('密码')

      page.vm.$emit('restartNeeded', ['tls.cert_dir'])
      page.vm.$emit('clearSearch')
      await nextTick()
      expect(wrapper.emitted('restartNeeded')![0]).toEqual([['tls.cert_dir']])
      expect(wrapper.emitted('clearSearch')).toBeTruthy()
    })
  })

  // ─── handleEditToggle / handleDiscard ──────────
  describe('toggle and discard handlers', () => {
    it('handleEditToggle sets activeKey on open', async () => {
      const wrapper = mountCategory('chat')
      const vm = wrapper.vm as any
      vm.$.setupState.handleEditToggle('speechMode', true)
      expect(vm.$.setupState.activeKey).toBe('speechMode')
    })

    it('handleEditToggle clears activeKey on close when key matches', async () => {
      const wrapper = mountCategory('chat')
      const vm = wrapper.vm as any
      vm.$.setupState.activeKey = 'speechMode'
      vm.$.setupState.handleEditToggle('speechMode', false)
      expect(vm.$.setupState.activeKey).toBeNull()
    })

    it('handleEditToggle does not clear activeKey when key does not match', async () => {
      const wrapper = mountCategory('chat')
      const vm = wrapper.vm as any
      vm.$.setupState.activeKey = 'speechMode'
      vm.$.setupState.handleEditToggle('other', false)
      expect(vm.$.setupState.activeKey).toBe('speechMode')
    })

    it('handleDiscard shows info toast', async () => {
      const wrapper = mountCategory('chat')
      const vm = wrapper.vm as any
      vm.$.setupState.handleDiscard()
      expect(mockToastShow).toHaveBeenCalled()
    })
  })

  // ─── handleClick ──────────────────────────────
  describe('handleClick', () => {
    it('opens the in-app server dialog when reconfigureServer is clicked', async () => {
      // 服务器配置走应用内弹窗（ServerSwitchDialog），不再跳原生登录页。
      const mockShowServerDialog = vi.fn()
      ;(window as any).ClawBenchNative = { showServerDialog: mockShowServerDialog }
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'reconfigureServer' })
      expect(vm.$.setupState.serverConfigOpen).toBe(true)
      expect(mockShowServerDialog).not.toHaveBeenCalled()
      delete (window as any).ClawBenchNative
    })
  })

  // ─── handleUpdate edge cases ──────────────────
  describe('handleUpdate edge cases', () => {
    it('skips password update when value is empty', async () => {
      const wrapper = mountCategory('chat')
      const vm = wrapper.vm as any
      await vm.$.setupState.handleUpdate({ key: 'password', type: 'password', source: 'server' }, '')
      expect(mockSetServerValue).not.toHaveBeenCalled()
    })

    it('allows password update with real value', async () => {
      const wrapper = mountCategory('chat')
      const vm = wrapper.vm as any
      await vm.$.setupState.handleUpdate({ key: 'password', type: 'password', source: 'server' }, 'my-real-password')
      expect(mockSetServerValue).toHaveBeenCalled()
    })

    it('shows toast on server save failure', async () => {
      mockSetServerValue.mockRejectedValueOnce(new Error('fail'))
      const wrapper = mountCategory('chat')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '初始消息数')
      if (item) {
        await item.vm.$emit('update:modelValue', 99)
        await wrapper.vm.$nextTick()
        await vi.waitFor(() => {
          expect(mockToastShow).toHaveBeenCalled()
        })
      }
    })
  })

  // ─── Agents category routing ──────────────────
  describe('agents category routing', () => {
    it('renders SettingsAgentsIndex when categoryId is agents', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agents' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsAgentsIndex: true,
            SettingsAgentDetail: true,
          },
        },
      })
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent({ name: 'SettingsAgentsIndex' }).exists()).toBe(true)
    })

    it('renders SettingsAgentDetail as a drill-down page for agents:', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agents:test-agent' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsAgentsIndex: true,
            SettingsAgentDetail: true,
          },
        },
      })
      await wrapper.vm.$nextTick()
      expect(wrapper.findComponent({ name: 'SettingsAgentDetail' }).exists()).toBe(true)
      // 下钻页，不是抽屉：列表页不再垫在下面。
      expect(wrapper.findComponent({ name: 'SettingsAgentsIndex' }).exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'BottomSheet' }).exists()).toBe(false)
    })

    it('emits deleted agents when SettingsAgentDetail emits deleted', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agents:test-agent' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsAgentsIndex: true,
            SettingsAgentDetail: { template: '<div data-test="agent-detail" @click="$emit(\'deleted\')"></div>' },
          },
        },
      })
      await wrapper.vm.$nextTick()
      const detail = wrapper.find('[data-test="agent-detail"]')
      if (detail.exists()) {
        await detail.trigger('click')
        // `deleted` (not `navigate`): returning to the list is a stack POP.
        expect(wrapper.emitted('deleted')).toBeTruthy()
        expect(wrapper.emitted('deleted')![0]).toEqual(['agents'])
      }
    })

    it('forwards navigate-replace from SettingsAgentDetail (copy → new agent)', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agents:test-agent' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsAgentDetail: { template: '<div data-test="agent-detail" @click="$emit(\'navigateReplace\', \'agents:copy\')"></div>' },
          },
        },
      })
      await wrapper.vm.$nextTick()
      await wrapper.find('[data-test="agent-detail"]').trigger('click')

      expect(wrapper.emitted('navigateReplace')).toBeTruthy()
      expect(wrapper.emitted('navigateReplace')![0]).toEqual(['agents:copy'])
    })

    it('forwards back from SettingsAgentDetail (stale-reference fallback)', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agents:test-agent' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsAgentDetail: { template: '<div data-test="agent-detail" @click="$emit(\'back\')"></div>' },
          },
        },
      })
      await wrapper.vm.$nextTick()
      await wrapper.find('[data-test="agent-detail"]').trigger('click')

      // A POP to the agent list, not a push of another page.
      expect(wrapper.emitted('back')).toBeTruthy()
      expect(wrapper.emitted('back')![0]).toEqual(['agents'])
    })

    it('renders SettingsAgentSessions as a drill-down page', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agentSessions:codebuddy' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsAgentsIndex: true,
            SettingsAgentSessions: { props: ['agentId'], template: '<div data-test="agent-sessions" />' },
          },
        },
      })
      await flushPromises()
      expect(wrapper.find('[data-test="agent-sessions"]').exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'BottomSheet' }).exists()).toBe(false)
    })

    it('renders HarnessDetailPage as a drill-down page for harnesses:', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'harnesses:claude' },
        global: {
          plugins: [i18n],
          stubs: {
            SettingsHarnessesIndex: true,
            HarnessDetailPage: { props: ['harnessId'], template: '<div data-test="harness-detail" />' },
          },
        },
      })
      await flushPromises()
      expect(wrapper.find('[data-test="harness-detail"]').exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'SettingsHarnessesIndex' }).exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'BottomSheet' }).exists()).toBe(false)
    })

    it('wraps project detail in a drawer over the project list', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'project:42' },
        global: {
          plugins: [i18n],
          stubs: {
            BottomSheet: DrawerStub,
            ProjectsSetting: { template: '<div data-test="projects-list" />' },
            ProjectDetailSetting: { props: ['projectId'], template: '<div data-test="project-detail" />' },
          },
        },
      })
      await flushPromises()
      const drawer = wrapper.findComponent({ name: 'BottomSheet' })
      expect(wrapper.find('.settings-category').exists()).toBe(true)
      expect(wrapper.find('[data-test="projects-list"]').exists()).toBe(true)
      expect(wrapper.find('[data-test="project-detail"]').exists()).toBe(true)
      expect(drawer.props('open')).toBe(true)
      expect(drawer.props('auto')).toBe(true)
      expect(drawer.props('title')).toBe('settings.items.projectDetailTitle')
      await drawer.vm.$emit('close')
      expect(wrapper.emitted('dismiss')).toBeTruthy()
    })

    it('wraps app detail in a wide drawer over the app list', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'appcenter:todo' },
        global: {
          plugins: [i18n],
          stubs: {
            BottomSheet: DrawerStub,
            AppCenterSetting: { template: '<div data-test="apps-list" />' },
            AppDetailSetting: { props: ['appId'], template: '<div data-test="app-detail" />' },
          },
        },
      })
      await flushPromises()
      const drawer = wrapper.findComponent({ name: 'BottomSheet' })
      expect(wrapper.find('[data-test="apps-list"]').exists()).toBe(true)
      expect(wrapper.find('[data-test="app-detail"]').exists()).toBe(true)
      expect(wrapper.find('.settings-category').exists()).toBe(false)
      expect(drawer.props('open')).toBe(true)
      expect(drawer.props('size')).toBe('wide')
      expect(drawer.props('auto')).toBe(true)
      expect(drawer.props('maximized')).toBe(true)
      await drawer.vm.$emit('close')
      expect(wrapper.emitted('dismiss')).toBeTruthy()
    })

    it('hands a back press to the create-agent wizard instead of closing the drawer', async () => {
      // The wizard has steps of its own: a back press must step back, not
      // close the drawer (closing it deletes the agent row created on the last
      // step — the user only meant to go back one step).
      const BackStub = defineComponent({
        name: 'BottomSheet',
        props: ['open', 'title', 'size', 'auto', 'maximized', 'backEvent'],
        emits: ['close', 'back'],
        template: '<div v-if="open" class="drawer-stub"><slot /></div>',
      })
      const WizardStub = defineComponent({
        name: 'CreateAgentWizard',
        props: ['harnessId'],
        emits: ['created', 'cancel'],
        setup() {
          const step = ref(0)
          return {
            step,
            backStep: async () => { if (step.value > 0) step.value -= 1 },
            currentStep: () => step.value,
          }
        },
        template: '<div data-test="wizard-stub" />',
      })
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'agents:create' },
        global: {
          plugins: [i18n],
          stubs: {
            BottomSheet: BackStub,
            SettingsAgentsIndex: { template: '<div data-test="agents-list" />' },
            CreateAgentWizard: WizardStub,
          },
        },
      })
      await flushPromises()

      const drawer = wrapper.findComponent({ name: 'BottomSheet' })
      // The wizard branch is the only one that asks the shell to forward back.
      expect(drawer.props('backEvent')).toBe('back')

      // Step 0: nothing to step back to, so the drawer closes.
      await drawer.vm.$emit('back')
      await flushPromises()
      expect(wrapper.emitted('dismiss')).toBeTruthy()

      // Step 1: the wizard steps back and the drawer stays open.
      const wizard = wrapper.findComponent({ name: 'CreateAgentWizard' })
      ;(wizard.vm as unknown as { step: number }).step = 1
      wrapper.vm.$forceUpdate()
      await nextTick()
      const dismissesBefore = wrapper.emitted('dismiss')!.length
      await drawer.vm.$emit('back')
      await flushPromises()
      expect(wrapper.emitted('dismiss')!.length).toBe(dismissesBefore)
      expect((wizard.vm as unknown as { step: number }).step).toBe(0)
    })
  })

  describe('tts engine drawer', () => {
    it('opens the tts engine panel in a drawer from its row', async () => {
      const wrapper = mount(SettingsCategory, {
        props: { categoryId: 'tts' },
        global: {
          plugins: [i18n],
          stubs: {
            BottomSheet: PersistentDrawerStub,
            SettingsGroupPanel: {
              name: 'SettingsGroupPanel',
              props: ['config', 'showTitle'],
              emits: ['restart-needed'],
              template: '<div class="tts-panel-stub" />',
            },
          },
        },
      })
      await flushPromises()
      expect(wrapper.find('.tts-panel-stub').exists()).toBe(false)
      const row = wrapper.findAllComponents({ name: 'SettingsItem' }).find(i => i.props('label') === 'TTS引擎')
      expect(row).toBeTruthy()
      row!.vm.$emit('click')
      await nextTick()
      const drawer = wrapper.findAllComponents({ name: 'BottomSheet' }).find(d => d.props('title') === 'TTS引擎')!
      expect(drawer).toBeTruthy()
      expect(drawer.props('open')).toBe(true)
      expect(drawer.props('title')).toBe('TTS引擎')
      expect(wrapper.find('.tts-panel-stub').exists()).toBe(true)
      expect(wrapper.emitted('navigate')).toBeFalsy()

      wrapper.findComponent({ name: 'SettingsGroupPanel' }).vm.$emit('restart-needed', ['tts.engine'])
      expect(wrapper.emitted('restartNeeded')![0]).toEqual([['tts.engine']])

      drawer.vm.$emit('close')
      await nextTick()
      expect(wrapper.find('.tts-panel-stub').exists()).toBe(false)
    })
  })

  // ─── handleRestartServer ──────────────────
  describe('handleRestartServer', () => {
    it('clicks restartServer action and confirms', async () => {
      mockDialogConfirm.mockResolvedValue(true)
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'restartServer' })
      await wrapper.vm.$nextTick()
      expect(mockDialogConfirm).toHaveBeenCalled()
      await vi.waitFor(() => {
        expect(wrapper.emitted('restartRequested')).toBeTruthy()
      })
    })

    it('clicks restartServer action and cancels', async () => {
      mockDialogConfirm.mockResolvedValue(false)
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'restartServer' })
      await wrapper.vm.$nextTick()
      expect(mockDialogConfirm).toHaveBeenCalled()
      await wrapper.vm.$nextTick()
      expect(wrapper.emitted('restartRequested')).toBeFalsy()
    })
  })

  // ─── registerService ──────────────────
  // The row must hand over the exact command and confirm it, not attempt the
  // install: registering a unit needs sudo or the user's own systemctl --user,
  // neither of which this process can drive.
  describe('registerService', () => {
    it('copies the install command and confirms', async () => {
      mockCopyText.mockClear()
      mockToastShow.mockClear()
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'registerService' })
      await wrapper.vm.$nextTick()
      expect(mockCopyText).toHaveBeenCalledTimes(1)
      expect(mockCopyText.mock.calls[0][0]).toBe('clawbench service install')
      expect(mockToastShow).toHaveBeenCalled()
    })

    it('reports a failure instead of silently doing nothing', async () => {
      mockCopyText.mockClear()
      mockToastShow.mockClear()
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      // Swap in a copy that fails, to check the error branch is wired.
      mockCopyText.mockImplementationOnce((_t: string, _ok?: () => void, onError?: () => void) => { onError?.() })
      vm.$.setupState.handleClick({ key: 'registerService' })
      await wrapper.vm.$nextTick()
      expect(mockToastShow).toHaveBeenCalled()
    })
  })

  // ─── isLastInSection ──────────────────
  // Note: isLastInSection was removed from SettingsCategory when config groups
  // were introduced. Section dividers are now handled by sectionHeader on each item.

  // ─── handleAddToHomeScreen / downloadAndroidApp ──────────
  describe('handleAddToHomeScreen and downloadAndroidApp', () => {
    it('calls installPwa when canInstallPwa is true', async () => {
      mockCanInstallPwa.value = true
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      await vm.$.setupState.handleAddToHomeScreen()
      expect(mockInstallPwa).toHaveBeenCalled()
      mockCanInstallPwa.value = false
    })

    it('shows iOS sheet when canInstallPwa is false and isIOS is true', async () => {
      mockCanInstallPwa.value = false
      mockIsIOS.value = true
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      await vm.$.setupState.handleAddToHomeScreen()
      expect(vm.$.setupState.showIosSheet).toBe(true)
      mockIsIOS.value = false
    })

    it('does nothing when canInstallPwa is false and isIOS is false', async () => {
      mockCanInstallPwa.value = false
      mockIsIOS.value = false
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      await vm.$.setupState.handleAddToHomeScreen()
      expect(mockInstallPwa).not.toHaveBeenCalled()
      expect(vm.$.setupState.showIosSheet).toBe(false)
    })

    it('handleClick with downloadAndroidApp navigates to APK download', async () => {
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'downloadAndroidApp' })
      expect(mockDownloadByUrl).toHaveBeenCalledExactlyOnceWith('/api/apk', 'clawbench-android.apk', { viaNativeApp: true })
    })

    // The "download desktop app" row must only appear when there is actually
    // something to download for this platform. Rendering it unconditionally
    // gives the user a row that silently does nothing, and it would also show
    // on Android/iOS where no desktop build applies.
    it('hides the downloadDesktopApp row when no platform download exists', () => {
      const wrapper = mountCategory('about')
      expect(wrapper.text()).not.toContain('下载桌面版')
    })

    it('shows the downloadDesktopApp row when a platform download exists', async () => {
      mockDesktopDownload.isDesktop = true
      mockDesktopDownload.currentDownloadUrl = () => 'https://example.com/desktop.tgz'
      const wrapper = mountCategory('about')
      await nextTick()
      expect(wrapper.text()).toContain('下载桌面版')
    })

    it('clicking downloadDesktopApp triggers the download', async () => {
      mockDesktopDownload.isDesktop = true
      mockDesktopDownload.currentDownloadUrl = () => 'https://example.com/desktop.tgz'
      const wrapper = mountCategory('about')
      const vm = wrapper.vm as any
      vm.$.setupState.handleClick({ key: 'downloadDesktopApp' })
      expect(mockDesktopDownload.downloadDesktop).toHaveBeenCalled()
    })
  })

  // ─── Notification category ──────────────────────────────
  describe('notification category', () => {
    it('renders notificationSound as switch item', () => {
      const wrapper = mountCategory('notification')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '任务完成提示音')
      expect(item).toBeTruthy()
      expect(item!.props().type).toBe('switch')
    })

    it('saves notificationSound locally when toggled off', async () => {
      const wrapper = mountCategory('notification')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '任务完成提示音')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', false)
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('notificationSound', false)
    })

    it('saves notificationSound locally when toggled on', async () => {
      localConfig.notificationSound = false
      const wrapper = mountCategory('notification')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '任务完成提示音')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', true)
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('notificationSound', true)
    })

    it('renders inAppNotification as switch item', () => {
      const wrapper = mountCategory('notification')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '应用内完成通知')
      expect(item).toBeTruthy()
      expect(item!.props().type).toBe('switch')
    })

    it('saves inAppNotification locally when toggled off', async () => {
      const wrapper = mountCategory('notification')
      const allItems = wrapper.findAllComponents({ name: 'SettingsItem' })
      const item = allItems.find(i => i.props().label === '应用内完成通知')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', false)
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('inAppNotification', false)
    })

    it('renders the desktop notification switch in its own card, in BOTH modes', () => {
      // Deliberately NOT appOnly: the 客户端 page is app-only and disappears
      // in browser mode, which is exactly where this switch matters. If it ever
      // gets folded into that page, browser users lose the control.
      for (const appMode of [false, true]) {
        mockIsAppMode.value = appMode
        const wrapper = mountCategory('notification')
        const titles = wrapper.findAllComponents({ name: 'SettingsCard' }).map(c => c.props().title)
        expect(titles, `app mode = ${appMode}`).toContain('桌面端通知')

        const item = wrapper.findAllComponents({ name: 'SettingsItem' })
          .find(i => i.props().label === '桌面端系统通知')
        expect(item, `app mode = ${appMode}`).toBeTruthy()
        expect(item!.props().type).toBe('switch')
      }
    })

    it('saves desktopNotification locally when toggled off', async () => {
      const wrapper = mountCategory('notification')
      const item = wrapper.findAllComponents({ name: 'SettingsItem' })
        .find(i => i.props().label === '桌面端系统通知')
      expect(item).toBeTruthy()

      await item!.vm.$emit('update:modelValue', false)
      await wrapper.vm.$nextTick()

      expect(mockSetLocalConfig).toHaveBeenCalledWith('desktopNotification', false)
    })

    it('groups the notification items into 应用内通知 and 桌面端通知 cards in app mode', () => {
      mockIsAppMode.value = true
      const wrapper = mountCategory('notification')
      const titles = wrapper.findAllComponents({ name: 'SettingsCard' })
        .map(c => c.props().title)

      // The client surfaces (floating window, close action, screenshots) moved
      // to their own 客户端 page; message push must not carry them any more.
      expect(titles).toEqual(['应用内通知', '桌面端通知'])
    })

    it('keeps the floating-window row in the Electron desktop shell, drops the Android-only chip', () => {
      // The rows in the 客户端 page are NOT the same platform.
      //
      // 桌面悬浮状态窗 is implemented by BOTH hosts — Android draws a bubble over
      // the launcher, the Electron shell draws an always-on-top capsule plus a
      // tray icon (`desktop/src/main/floating.ts`). Marking it `androidOnly`
      // left the desktop feature with no way to switch it on at all, and the
      // tray's own "turn off" then had no way back.
      //
      // 灵动岛 is genuinely Android-only: `setLiveUpdateEnabled` /
      // `canPostPromotedNotifications` exist only on the Android bridge and the
      // copy names Android 16 permissions.
      mockIsAppMode.value = true
      mockIsDesktopApp.value = true
      const wrapper = mountCategory('client')
      const titles = wrapper.findAllComponents({ name: 'SettingsCard' })
        .map(c => c.props().title)

      expect(titles).toEqual(['桌面与系统'])
      const rowLabels = wrapper.findAll('[data-settings-key]')
        .map(el => el.attributes('data-settings-key'))
      expect(rowLabels).toContain('floatingStatusWindow')
      expect(rowLabels).not.toContain('liveUpdate')
    })

    it('shows the close-behaviour row only where the shell owns the close button', () => {
      mockIsAppMode.value = true
      mockIsDesktopApp.value = true

      // The row describes the frameless header's own close button, so the
      // capability decides rather than a platform flag: macOS keeps a native
      // frame (its red button already closes the window without quitting) and
      // the Android/Harmony shells have no such dialog at all.
      const without = mountCategory('client')
      expect(without.findAll('[data-settings-key]').map(el => el.attributes('data-settings-key')))
        .not.toContain('closeAction')

      const native = {
        isNativeApp: () => true,
        isDesktopApp: () => true,
        getHostPlatform: () => 'electron',
        hasCustomWindowControls: () => true,
      }
      ;(window as unknown as Record<string, unknown>).ClawBenchNative = native
      try {
        const wrapper = mountCategory('client')
        expect(wrapper.findAll('[data-settings-key]').map(el => el.attributes('data-settings-key')))
          .toContain('closeAction')
      } finally {
        delete (window as unknown as Record<string, unknown>).ClawBenchNative
      }
    })

    it('leaves the client surfaces off the message-push page in every mode', () => {
      const wrapper = mountCategory('notification')
      const titles = wrapper.findAllComponents({ name: 'SettingsCard' })
        .map(c => c.props().title)

      // These rows now live on their own 客户端 page. The push page keeps only
      // notification channels (in-app + desktop) plus the push panel.
      expect(titles).not.toContain('桌面与系统')
      expect(titles).toEqual(['应用内通知', '桌面端通知'])
    })

    it('drops the client page entirely in browser mode (every row is app-only)', () => {
      const wrapper = mountCategory('client')
      const titles = wrapper.findAllComponents({ name: 'SettingsCard' })
        .map(c => c.props().title)

      // No native host means none of the rows can render; the page must not
      // show an empty headed card.
      expect(titles).toEqual([])
    })
  })

})


  // ─── New configuration pages ───────────────────────────
  // These four pages are data-driven (rows come from settingsFieldMap), so the
  // render check is about the rows actually reaching the DOM under the right
  // category id — the structure itself is pinned in settingsFieldMap.test.ts.
  describe('new configuration pages', () => {
    const hasKey = (category: string, key: string) =>
      mountCategory(category).find(`[data-settings-key="${key}"]`).exists()

    it('Git 历史 renders the list length and the display choices', () => {
      expect(hasKey('gitHistory', 'git_history.page_size')).toBe(true)
      expect(hasKey('gitHistory', 'gitHistoryHideMerges')).toBe(true)
      expect(hasKey('gitHistory', 'gitHistoryShowGraph')).toBe(true)
      expect(hasKey('gitHistory', 'gitHistoryTimeFormat')).toBe(true)
    })

    it('任务 renders the scheduler state row and its settings', () => {
      const wrapper = mountCategory('tasks')
      expect(wrapper.findComponent({ name: 'FeatureStatusRow' }).props().enableKey).toBe('tasks.enabled')
      for (const key of ['tasks.retention_enabled', 'tasks.retention_days', 'tasks.notify_on_success', 'tasks.notify_on_failure', 'tasks.timezone', 'tasksDefaultFilter']) {
        expect(wrapper.find(`[data-settings-key="${key}"]`).exists(), key).toBe(true)
      }
    })

    it('统计 renders its three local defaults', () => {
      expect(hasKey('stats', 'statsDefaultTab')).toBe(true)
      expect(hasKey('stats', 'statsDefaultRange')).toBe(true)
      expect(hasKey('stats', 'statsRememberLast')).toBe(true)
    })

    it('分享中心 renders the status row and the sharing rules', () => {
      const wrapper = mountCategory('share')
      expect(wrapper.findComponent({ name: 'FeatureStatusRow' }).props().enableKey).toBe('share.enabled')
      for (const key of ['share.allow_files', 'share.allow_sessions', 'share.allow_meetings', 'share.allow_download', 'share.link_ttl_days', 'share.show_project_name']) {
        expect(wrapper.find(`[data-settings-key="${key}"]`).exists(), key).toBe(true)
      }
    })

    it('知识库 renders the status card plus the kb.* rows, and no master switch', async () => {
      const wrapper = mountCategory('kb')
      for (const key of ['kb.max_file_mb', 'kb.max_text_mb', 'kb.poll_interval', 'kb.embed_batch_size']) {
        expect(wrapper.find(`[data-settings-key="${key}"]`).exists(), key).toBe(true)
      }
      // The switch itself stays in the feature manager; this page only reports
      // it, so there is no checkbox for kb.enabled.
      const statusRow = wrapper.findComponent({ name: 'FeatureStatusRow' })
      expect(statusRow.exists()).toBe(true)
      expect(statusRow.props().enableKey).toBe('kb.enabled')
      expect(statusRow.find('input[type="checkbox"]').exists()).toBe(false)

      // The status card's body is declared in plugins/kb/settings.ts (the page
      // no longer imports it).
      expect(declaredCardBody('kb', 'kbStatus').sectionHeader).toBe('settings.items.kbStatusSection')
    })

    it('RAG 检索 renders one panel and nothing from 会话管理', () => {
      // The RAG page is a single group panel; its fields are pinned in
      // settingsFieldMap.test.ts (the panel renders its own row markup, which
      // has no per-key hook). What matters here is that the page still routes
      // to that panel and that no flat session row leaked onto it.
      const wrapper = mountCategory('rag')
      expect(wrapper.findComponent({ name: 'SettingsGroupPanel' }).exists()).toBe(true)
      const labels = wrapper.findAllComponents({ name: 'SettingsItem' }).map(i => i.props().label)
      expect(labels).not.toContain('搜索结果数')
      expect(labels).not.toContain('索引器批次大小')
    })
  })

// The harness pages read the agents store: the detail drawer lists the agents
// running on a harness and disables Delete while any exist. Nothing else on
// those pages loads the roster, so the category watcher has to.
describe('harnesses category loads the agent roster', () => {
  it('loads agents when the harnesses page or a harness detail opens', async () => {
    mockLoadAgents.mockClear()
    mockLoadAgents.mockResolvedValue(undefined)

    mountCategory('harnesses')
    await flushPromises()
    expect(mockLoadAgents).toHaveBeenCalled()

    mockLoadAgents.mockClear()
    mountCategory('harnesses:claude')
    await flushPromises()
    expect(mockLoadAgents).toHaveBeenCalled()
  })
})

// The forge master switch moved to the Dock feature manager (功能编排): one
// toggle there has to control BOTH the dock tab and the background feature, so
// a second switch on this page would be a second source of truth. What remains
// here is a read-only status row that links to the manager — including the
// destructive-disable confirmation, which now lives where the switch is.
describe('feature status rows', () => {
  it('reports the forge integration as enabled and offers a link to the manager', async () => {
    ;(serverConfig.value as Record<string, unknown>).forge = { enabled: true }
    const wrapper = mountCategory('forgeIntegration')

    const row = wrapper.findComponent({ name: 'FeatureStatusRow' })
    expect(row.exists()).toBe(true)
    expect(row.props().enableKey).toBe('forge.enabled')
    expect(row.text()).toContain('已启用')
    expect(row.text()).toContain('去功能编排')

    // The page no longer renders a switch for it — that is the whole point.
    const labels = wrapper.findAllComponents({ name: 'SettingsItem' }).map(i => i.props().label)
    expect(labels).not.toContain('启用代码托管集成')
  })

  it('reports a disabled feature as 已停用', () => {
    ;(serverConfig.value as Record<string, unknown>).forge = { enabled: false }
    const wrapper = mountCategory('forgeIntegration')

    const row = wrapper.findComponent({ name: 'FeatureStatusRow' })
    expect(row.text()).toContain('已停用')
  })

  it('clicking 去功能编排 navigates to the feature manager', async () => {
    ;(serverConfig.value as Record<string, unknown>).forge = { enabled: true }
    const wrapper = mountCategory('forgeIntegration')

    await wrapper.find('[data-action="feature-status-manage"]').trigger('click')
    expect(wrapper.emitted('navigate')).toBeTruthy()
    expect(wrapper.emitted('navigate')![0]).toEqual(['dockPlugins'])
  })

  it('never PATCHes the enable key from this page', async () => {
    // Every module page that owns a master switch shows a status row instead:
    // mail, forge, terminal, tasks and share.
    for (const category of ['mail', 'forgeIntegration', 'terminal', 'tasks', 'share']) {
      const wrapper = mountCategory(category)
      const row = wrapper.findComponent({ name: 'FeatureStatusRow' })
      expect(row.exists(), `${category} must show a status row`).toBe(true)
      expect(row.find('input[type="checkbox"]').exists()).toBe(false)
    }
    expect(mockSetServerValue).not.toHaveBeenCalled()
  })
})

describe('server warnings surfaced to the user', () => {
  // This block sits outside the main describe, so it does not inherit its
  // beforeEach. Without an explicit reset the previous case's toast call leaks
  // into the next assertion.
  beforeEach(() => {
    vi.clearAllMocks()
  })

  // The server's only channel for "saved, but a follow-up step failed". Ignoring
  // it made one case invisible: disabling the forge integration persists the
  // switch and then clears the bindings; a failed clear told the user nothing,
  // so they later re-enabled it and found the bindings still there.
  it('toasts every warning returned by a server save', async () => {
    mockSetServerValue.mockResolvedValueOnce({
      needsRestart: false,
      changedColdFields: [],
      warnings: ['forge disabled, but clearing repository bindings failed: boom'],
    })
    const wrapper = mountCategory('chat')
    const item = wrapper
      .findAllComponents({ name: 'SettingsItem' })
      .find(i => i.props().label === '初始消息数')

    await item!.vm.$emit('update:modelValue', 30)
    await flushPromises()

    expect(mockToastShow).toHaveBeenCalledWith(
      'forge disabled, but clearing repository bindings failed: boom',
      expect.objectContaining({ type: 'warning' }),
    )
  })

  it('does not toast when the save returns no warnings', async () => {
    // `warnings` is absent for most saves; a missing field must not produce an
    // empty toast.
    mockSetServerValue.mockResolvedValueOnce({
      needsRestart: false,
      changedColdFields: [],
    })
    const wrapper = mountCategory('chat')
    const item = wrapper
      .findAllComponents({ name: 'SettingsItem' })
      .find(i => i.props().label === '初始消息数')

    await item!.vm.$emit('update:modelValue', 30)
    await flushPromises()

    expect(mockToastShow).not.toHaveBeenCalled()
  })
})

// ─── Settings search filter (issue #691) ──────────
//
// A search hit opens the category with `searchKeys`, and the page must render
// ONLY those rows — banner included — so the landing matches what the index
// promised. Run against the `mail` category because it mixes flat rows with
// placeholder cards (邮箱账号 → MailSetting).
describe('SettingsCategory search filter', () => {
  function mountFiltered(categoryId: string, searchKeys: string[], searchQuery: string) {
    return mount(SettingsCategory, {
      props: { categoryId, searchKeys, searchQuery },
      global: {
        plugins: [i18n],
        stubs: {
          SettingsGroupPanel: true,
          IosInstallDrawer: true,
          UpgradeDialog: true,
          BottomSheet: DrawerStub,
          ProviderIcon: true,
          PasswordChangeDialog: true,
          ProjectsSetting: true,
          ProjectDetailSetting: true,
          MailSetting: true,
        },
      },
    })
  }

  const itemKeys = (wrapper: ReturnType<typeof mountFiltered>) =>
    wrapper.findAllComponents({ name: 'SettingsItem' }).map(i => i.props('settingKey'))

  it('renders only the hit row and the banner', () => {
    const wrapper = mountFiltered('mail', ['mail.sync_interval_minutes'], '每多少分钟')

    // This suite's i18n only carries the keys the page uses, so the banner
    // renders raw keys; the copy itself is covered by the i18n parity test.
    const banner = wrapper.find('.settings-search-filter')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('settings.search.filteredTitle')
    expect(banner.text()).toContain('每多少分钟')
    expect(itemKeys(wrapper)).toEqual(['mail.sync_interval_minutes'])
    // The whole-page control is wired through to the parent.
    expect(wrapper.find('.settings-search-filter__clear').exists()).toBe(true)
  })

  it('shows the whole page when there is no filter', () => {
    const wrapper = mountCategory('mail')
    expect(itemKeys(wrapper).length).toBeGreaterThan(3)
    expect(wrapper.find('.settings-search-filter').exists()).toBe(false)
  })

  // 功能编排 is a custom page: its rows come from the plugin registry, so the
  // filter has to travel INTO it instead of being applied by the field table.
  it('passes the filter into the dock manager page and keeps the banner', () => {
    const wrapper = mount(SettingsCategory, {
      props: { categoryId: 'dockPlugins', searchKeys: ['webdav'], searchQuery: 'WebDAV' },
      global: {
        plugins: [i18n],
        stubs: {
          DockPluginSetting: {
            name: 'DockPluginSetting',
            props: ['searchKeys'],
            template: '<div data-dock-page />',
          },
        },
      },
    })

    expect(wrapper.find('.settings-search-filter').exists()).toBe(true)
    expect(wrapper.find('[data-dock-page]').exists()).toBe(true)
    expect(wrapper.findComponent({ name: 'DockPluginSetting' }).props('searchKeys')).toEqual(['webdav'])
  })

  it('emits clearSearch when the banner button is pressed', async () => {
    const wrapper = mountFiltered('mail', ['mail.notify'], '通知')
    await wrapper.find('.settings-search-filter__clear').trigger('click')
    expect(wrapper.emitted('clearSearch')).toBeTruthy()
  })

  it('drops the placeholder-only 邮箱账号 card while filtering', () => {
    const wrapper = mountFiltered('mail', ['mail.sync_interval_minutes'], '每多少分钟')
    const titles = wrapper.findAll('.settings-card__header').map(h => h.text())
    // 邮箱账号 renders MailSetting (a dedicated body, no settings row) and must
    // not survive as a card of unrelated content. 功能状态 is placeholder-driven
    // too, and 邮件阅读 / 新邮件提醒 lose their only row.
    expect(titles).toEqual(['settings.items.mailSyncSection'])
  })
})
