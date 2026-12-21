import { DOCK_SETTINGS_PAGES } from '@/composables/dockPluginRuntime'

/**
 * Category → group layout for the settings home page, in display order.
 *
 * Grouping is purely presentational: the category IDs are unchanged, so deep
 * links and the navigation stack keep working (only the display labels are
 * translated).
 *
 * Lives in its own module (not inside SettingsIndex.vue) so the generated
 * settings reference (`scripts/gen-settings-index.mjs`) reads the SAME list —
 * a second hand-written order in the generator would drift the moment a
 * category is added or moved.
 *
 * Every category defined in `categoryItems` (settingsFieldMap.ts) must appear
 * here exactly once; `SettingsIndex.test.ts` enforces both directions, because
 * a category with no row is unreachable and a row with no category is a blank
 * page.
 */
export interface SettingsGroupLayout {
  id: string
  /** Category ids in display order. */
  categoryIds: string[]
}

/**
 * The 功能 group: the manager first (it is where the feature switches live),
 * then the right-pane chat's own three pages, then one page per plugin in DOCK
 * order — DERIVED from the plugin manifests, so a new plugin's settings page
 * appears here without touching this file — then the pages that configure a
 * feature without owning a dock entry (message push, usage meter).
 *
 * These pages stay listed even when their plugin is hidden or switched off:
 * the user needs them to configure the feature back on.
 */
const DOCK_MODULE_CATEGORY_IDS = [
  'dockPlugins',
  'chat',
  'sessions',
  'rag',
  ...DOCK_SETTINGS_PAGES.filter((page) => page.group === 'dockModules').map((page) => page.categoryId),
  // SSH 连接：紧跟在各插件设置页之后（终端插件在派生列表里），是终端配置的
  // 配套一页 —— 不把它做成插件页是因为它不是独立功能（没有 dock 页签）。
  'sshConnections',
  'notification',
  'usageMeter',
]

export const SETTINGS_GROUPS: readonly SettingsGroupLayout[] = [
  {
    id: 'projectAppearance',
    categoryIds: ['project', 'appearance'],
  },
  {
    // 智能体 is the SECOND group, ahead of 模型: configuring an agent (which
    // backend it runs, its model, its prompt) is the first thing a new user
    // does, and the model group is where those choices are looked up rather
    // than where the work starts.
    id: 'aiChat',
    // 身份 first: the nickname and self-description are the context every agent
    // sees, and they are not specific to chat or group chat.
    // Harness comes BEFORE agents: you look at which AIs are on this machine
    // first, then pick which one an agent runs on.
    categoryIds: ['identity', 'harnesses', 'agents', 'skills', 'mcp'],
  },
  {
    // Model capability is its own top-level group: every agent setting depends
    // on a model/engine being configured (provider credentials, the shared
    // embedding service, speech synthesis and recognition).
    id: 'modelCapability',
    categoryIds: [
      'providers',
      // 辅助模型排在模型提供商下面（独立一页）：这一页选的是「用哪个模型」，
      // 和提供商是同一件事的两步 —— 先有服务商，再挑模型。
      'helperModel',
      // The embedding service sits next to the providers because it IS one:
      // one endpoint, one model, one key. Both 会话索引 and 知识库 call it, so it
      // owns its own page instead of living inside either consumer.
      'embedding',
      'tts',
      'stt',
      'voiceprint',
    ],
  },
  {
    id: 'dockModules',
    categoryIds: DOCK_MODULE_CATEGORY_IDS,
  },
  {
    // 客户端 first: it is the page a user opens to change how the app itself
    // behaves on this device (floating capsule, close button, screenshots,
    // Android Live Updates), which is more everyday than the debug/security
    // pages next to it.
    id: 'system',
    categoryIds: [
      'client',
      // 工具：截图 + 翻译。截图从「客户端」搬来了（客户端管的是这个应用自身
      // 的行为，截图是工具）；翻译本来就没有自己的页面。
      'tools',
      'debug',
      'security',
      'about',
    ],
  },
]
