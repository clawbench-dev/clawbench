/**
 * Centralized settings item definitions — the single source of truth.
 *
 * Used by:
 * - SettingsCategory.vue (renders the UI)
 * - useSettingsNavigation.ts (translates changed_cold_fields via serverFieldToLabelKey)
 *
 * Adding a new setting? Add it here.
 * Both the category page and the restart dialog will pick it up automatically.
 */

import type { Component } from 'vue'
import { getNative } from '@/utils/clawbenchNative'
import { UI_SCALE_STEP, UI_SCALE_MANUAL_MIN, UI_SCALE_MANUAL_MAX } from '@/utils/uiScale'
import { buildFontStack, DEFAULT_MONO_STACK, DEFAULT_UI_STACK, MONO_FONT_CHOICES, UI_FONT_CHOICES, MONO_FALLBACK_CHOICES, type FontChoice } from '@/utils/fontConfig'

/** Raw (untranslated) font option descriptor used by the settings pickers. */
export interface FontOptionRaw {
  labelKey: string
  value: string
  groupKey: string
  badgeKey?: string
  previewFont?: string
}

/** Shared core: map a candidate list to raw options with groups/badges/previews. */
function toFontOptions(candidates: FontChoice[], defaultStack: string): FontOptionRaw[] {
  return candidates.map(f => {
    const opt: FontOptionRaw = {
      labelKey: `settings.items.fonts.${f.id}`,
      value: f.id,
      groupKey: `settings.items.fontsGroup.${f.kind}`,
      previewFont: f.id === 'default' ? undefined : buildFontStack(f.id, defaultStack),
    }
    return f.kind === 'bundled' ? { ...opt, badgeKey: 'settings.items.fontsBadge.bundled' } : opt
  })
}

/**
 * Build the raw select options for the primary mono/ui font picker, carrying
 * group + bundled badge + a previewFont CSS stack so the option label renders
 * in its own font. 'default' has no previewFont (uses the ambient UI font).
 */
export function buildFontFamilyOptions(isMono: boolean): FontOptionRaw[] {
  const candidates = isMono ? MONO_FONT_CHOICES : UI_FONT_CHOICES
  const stack = isMono ? DEFAULT_MONO_STACK : DEFAULT_UI_STACK
  return toFontOptions(candidates, stack)
}

/** Build options for the CODE-FONT fallback picker (adds CJK system fonts so
 *  Chinese comments remain readable when the primary code font is Latin-only). */
export function buildMonoFallbackOptions(): FontOptionRaw[] {
  return toFontOptions(MONO_FALLBACK_CHOICES, DEFAULT_MONO_STACK)
}

export interface DependsOn {
  key: string
  value?: unknown
  values?: unknown[]
}

/** Check a single DependsOn condition against a value resolver */
export function isSingleDependsOnMet(
  dep: DependsOn,
  getValue: (key: string) => unknown,
): boolean {
  const currentValue = getValue(dep.key)
  if ('value' in dep) return currentValue === dep.value
  return dep.values!.includes(currentValue as unknown)
}

/** Check dependsOn (single or array, OR logic) against a value resolver */
export function isDependsOnMet(
  dependsOn: DependsOn | DependsOn[] | undefined,
  getValue: (key: string) => unknown,
): boolean {
  if (!dependsOn) return true
  if (Array.isArray(dependsOn)) return dependsOn.some(d => isSingleDependsOnMet(d, getValue))
  return isSingleDependsOnMet(dependsOn, getValue)
}

/**
 * Render a stored usage-meter anchor for display.
 *
 * The canonical value is "YYYY-MM-DD" or "YYYY-MM-DDTHH:MM:SS". The raw form
 * leaks the ISO "T" separator into a settings row, which reads as machine
 * output; a space reads as a timestamp. Midnight is already stored date-only,
 * so no special case is needed here.
 */
export function formatAnchorForDisplay(value: unknown): string {
  const raw = String(value ?? '').trim()
  if (!raw) return ''
  const sep = raw.indexOf('T')
  if (sep < 0) return raw
  return `${raw.slice(0, sep)} ${raw.slice(sep + 1)}`
}

/** Sentinel option value for "type it yourself" in a model select. */
export const CUSTOM_OPTION_VALUE = '__custom__'

/**
 * A dedicated component that fills a card instead of a row.
 *
 * Declared on the item that opens the card: the item still supplies the card's
 * title (`sectionHeader`) and is NOT rendered as a row. Used where the body is
 * not a list of settings rows — a token table, an account list, a status card.
 *
 * `load` is a dynamic import on purpose: this table is eager-imported by the
 * settings index, the restart dialog and the plugin field tables, so a static
 * component import here would drag every card body (and its dependencies) into
 * those chunks. The renderer wraps the loader once, so the component identity
 * stays stable across renders.
 *
 * `descriptionKey` is translated by the renderer and passed to the component as
 * `description`. `emits` lists events forwarded back to the settings page.
 */
export interface CardBody {
  load: () => Promise<Component>
  descriptionKey?: string
  /** Events the body may emit; each is re-emitted by the settings page. */
  emits?: CardBodyEmit[]
}

/** Card-body events the settings page knows how to forward. */
export type CardBodyEmit = 'navigate'

export interface ItemSpec {
  labelKey: string
  descriptionKey?: string
  key: string
  type: 'switch' | 'select' | 'multi-select' | 'number' | 'text' | 'shortcut' | 'date' | 'datetime' | 'slider' | 'action' | 'info' | 'header' | 'password' | 'textarea' | 'helperTask'
  source: 'server' | 'local'
  needsRestart?: boolean
  options?: { labelKey: string; value: unknown; modelName?: string; groupKey?: string; badgeKey?: string }[]
  /** multi-select only: a "select all" row at the top of the picker, also used
   *  as the row's value when nothing is selected. Required when an empty
   *  selection is a meaningful value (e.g. "every agent") rather than "none". */
  allOptionKey?: string
  min?: number
  max?: number
  step?: number
  /** Hide this field when the condition is NOT met. */
  dependsOn?: DependsOn | DependsOn[]
  /** Gray out (disable) this field when the condition is NOT met, but keep it visible. */
  disableUnless?: DependsOn | DependsOn[]
  sectionHeader?: string
  /** Hard input limit for text/textarea editors (mirrors the server-side cap). */
  maxLength?: number
  /** Transform raw value for display (e.g., 0 → 'auto' for port_forward.port) */
  displayTransform?: (value: unknown) => unknown
  defaultValue?: unknown
  displayFormat?: 'percent' | 'raw'
  /** Only show this item when running inside the Android app */
  appOnly?: boolean
  /**
   * Hide this item everywhere EXCEPT the Android WebView shell (i.e. show it
   * only on Android).
   *
   * Distinct from `appOnly`, which cannot express this: `appOnly` is filtered
   * as `!isAppMode`, and BOTH native hosts report isAppMode() === true, so an
   * `appOnly` row renders in the Electron desktop shell too. Use `androidOnly`
   * for rows whose feature is genuinely Android-only (its native bridge method
   * exists solely on Android, or its copy names Android-only permissions) —
   * otherwise desktop users get a switch that silently does nothing.
   */
  androidOnly?: boolean
  /**
   * Hide this item inside the Android WebView shell (but keep it in the plain
   * browser and the Electron desktop shell).
   *
   * Distinct from `appOnly`, which cannot express this: BOTH native hosts
   * report isAppMode() === true, so "app only" would hide the row on desktop
   * too. Used by features whose semantics do not apply to the mobile layout.
   */
  hideInAndroidApp?: boolean
  /** For action items: navigate to this category sub-route ID on click */
  navigateTo?: string
  /**
   * Show the shared AI-summary-model config status pill on this row
   * (已配置 / 未配置). Used by the summary-model rows, so
   * the user can tell at a glance whether the model those features call is
   * actually configured — the backend silently skips when it is not.
   */
  showSummaryModelStatus?: boolean
  /** Progress bar for info-type items: { value, max }. `active: false` shows the
   *  bar without the moving stripes (backlog that cannot progress right now,
   *  e.g. the embedder is unreachable). */
  progress?: { value: number; max: number; active?: boolean }
  /**
   * Render this row as a read-only feature status (已启用 / 已停用) with a
   * 「去功能编排」 link, instead of a control. The value is the server enable
   * key (e.g. `forge.enabled`) — the switch itself lives in the Dock feature
   * manager, because one toggle there has to control BOTH the tab and the
   * background feature. A second switch here would be a second source of truth
   * for the same flag.
   */
  statusFeature?: string
  /**
   * Fill this item's card with a dedicated component. The item becomes a
   * placeholder: it opens the card and names it, but renders no row.
   */
  cardBody?: CardBody
  /**
   * Render a dedicated component in place of the normal row control, inside
   * the panel's field list. Used where a single-line/textarea control cannot
   * express the value — the Webhook request template needs highlighting and a
   * live preview.
   */
  custom?: 'webhookTemplate'
}

// ── Group panel config types ─────────────────────────────

export interface GroupPanelConfig {
  /** Unique panel ID within the category (e.g., 'terminal', 'dingtalk') */
  panelId: string
  /** i18n key for the panel title (shown as separator). Skipped for single-panel categories with no flat items. */
  titleKey?: string
  enableKey?: string
  enableLabelKey?: string
  entrySelector?: ItemSpec
  commonFields: ItemSpec[]
  optionSubFields?: { when: unknown; fields: ItemSpec[] }[]
  requiredFields?: string[]
  /** Whether this panel has a connectivity test button. Can be a static boolean or a function that checks current values. */
  hasConnectivityTest?: boolean | ((values: Record<string, unknown>) => boolean)
  /** Function to map panel values to backend test categories.
   *  Receives current localValues, returns array of { category, values }.
   *  If hasConnectivityTest is true but this is undefined, defaults to
   *  [{ category: panelId, values }]. */
  getTestCategories?: (values: Record<string, unknown>) => Array<{ category: string; values: Record<string, unknown> }>
  /** Side effect: called after successful save with changed keys and current panel values */
  afterSave?: (changedKeys: string[], values?: Record<string, unknown>) => void
  /** Side effect: called on panel mount */
  onInit?: () => void
}

/** A category entry is either a flat item or a group panel. */
export type CategoryEntry =
  | { type: 'item'; spec: ItemSpec }
  | { type: 'panel'; config: GroupPanelConfig }

// ── Category items (unified: flat items + panels) ────────────

/**
 * Complete category → entries mapping.
 * Each entry is either a flat instant-save item or a group panel with batch save.
 */
export const categoryItems: Record<string, CategoryEntry[]> = {
  // Custom page (DockPluginSetting.vue): presets + visibility + order. The
  // empty entry keeps the "every SettingsIndex category exists here" contract
  // without pretending it is a flat item list.
  dockPlugins: [],
  // 应用中心自己的一页（AppCenterSetting.vue）：哪些应用出现在左栏。同样是
  // 自定义页，用空表占位，满足"每个设置分类都在这张表里"的契约。
  appcenter: [],
  // The human user's identity. A first-class category rather than a row under
  // 群聊: the nickname is also the meeting display name, and the profile is
  // injected into every agent's system prompt — neither is group-chat-specific.
  identity: [
    { type: 'item', spec: { labelKey: 'settings.items.userNickname', descriptionKey: 'settings.items.userNicknameDesc', key: 'user.nickname', type: 'text', source: 'server', sectionHeader: 'settings.items.identitySection' } },
    { type: 'item', spec: { labelKey: 'settings.items.userProfile', descriptionKey: 'settings.items.userProfileDesc', key: 'user.profile', type: 'textarea', source: 'server', maxLength: 4000, sectionHeader: 'settings.items.identitySection' } },
  ],
  appearance: [
    { type: 'item', spec: { labelKey: 'settings.items.theme', descriptionKey: 'settings.items.themeDesc', key: 'theme', type: 'select', source: 'local', sectionHeader: 'settings.items.themeSection', options: [
      { labelKey: 'settings.items.themeAuto', value: 'auto' },
      // 按背景亮度从浅到深排列
      { labelKey: 'settings.items.themeOneLight', value: 'one-light' },
      { labelKey: 'settings.items.themeAyuLight', value: 'ayu-light' },
      { labelKey: 'settings.items.themeGithubLight', value: 'github-light' },
      { labelKey: 'settings.items.themeLightModern', value: 'light-modern' },
      { labelKey: 'settings.items.themeLightPlus', value: 'light-plus' },
      { labelKey: 'settings.items.themeQuietLight', value: 'quiet-light' },
      { labelKey: 'settings.items.themeVitesseLight', value: 'vitesse-light' },
      { labelKey: 'settings.items.themeBlulocoLight', value: 'bluloco-light' },
      { labelKey: 'settings.items.themeMaterialLighter', value: 'material-lighter' },
      { labelKey: 'settings.items.themeAlabaster', value: 'alabaster' },
      { labelKey: 'settings.items.themeEverforestLight', value: 'everforest-light' },
      { labelKey: 'settings.items.themeHighContrastLight', value: 'high-contrast-light' },
      { labelKey: 'settings.items.themeNordLight', value: 'nord-light' },
      { labelKey: 'settings.items.themeCatppuccinLatte', value: 'catppuccin-latte' },
      { labelKey: 'settings.items.themeSolarizedLight', value: 'solarized-light' },
      { labelKey: 'settings.items.themeGruvboxLight', value: 'gruvbox-light' },
      { labelKey: 'settings.items.themeSolarizedDark', value: 'solarized-dark' },
      { labelKey: 'settings.items.themeMonokai', value: 'monokai' },
      { labelKey: 'settings.items.themeMaterialDarker', value: 'material-darker' },
      { labelKey: 'settings.items.themeDarkPlus', value: 'dark-plus' },
      { labelKey: 'settings.items.themeBlulocoDark', value: 'bluloco-dark' },
      { labelKey: 'settings.items.themeNord', value: 'nord' },
      { labelKey: 'settings.items.themeEverforestDark', value: 'everforest-dark' },
      { labelKey: 'settings.items.themeOneDarkPro', value: 'one-dark-pro' },
      { labelKey: 'settings.items.themeDracula', value: 'dracula' },
      { labelKey: 'settings.items.themeRosePine', value: 'rose-pine' },
      { labelKey: 'settings.items.themeGruvboxDark', value: 'gruvbox-dark' },
      { labelKey: 'settings.items.themeSolarizedDeep', value: 'solarized-deep' },
      { labelKey: 'settings.items.themeGithubDark', value: 'github-dark' },
      { labelKey: 'settings.items.themeCatppuccinMocha', value: 'catppuccin-mocha' },
      { labelKey: 'settings.items.themeVitesseDark', value: 'vitesse-dark' },
      { labelKey: 'settings.items.themeTokyoNight', value: 'tokyo-night' },
      { labelKey: 'settings.items.themeKanagawa', value: 'kanagawa' },
      { labelKey: 'settings.items.themeAyuDark', value: 'ayu-dark' },
      { labelKey: 'settings.items.themeNightOwl', value: 'night-owl' },
      { labelKey: 'settings.items.themeHighContrastDark', value: 'high-contrast-dark' },
    ]}},
    { type: 'item', spec: { labelKey: 'settings.items.locale', descriptionKey: 'settings.items.localeDesc', key: 'locale', type: 'select', source: 'local', sectionHeader: 'settings.items.appearanceDisplaySection', options: [
      { labelKey: 'settings.items.localeZh', value: 'zh' },
      { labelKey: 'settings.items.localeEn', value: 'en' },
    ]}},
    // One-shot auto fit, deliberately NOT a switch: the scale is a stored value
    // now, and the button only computes it when clicked. An always-on switch
    // re-derived the factor on every applier call, which made the UI jump.
    // Hidden on Android, whose layout is already density-adapted by the WebView.
    { type: 'item', spec: { labelKey: 'settings.items.uiScaleAutoFit', descriptionKey: 'settings.items.uiScaleAutoFitDesc', key: 'uiScaleAutoFit', type: 'action', source: 'local', hideInAndroidApp: true, sectionHeader: 'settings.items.appearanceDisplaySection' } },
    { type: 'item', spec: { labelKey: 'settings.items.uiScale', descriptionKey: 'settings.items.uiScaleDesc', key: 'uiScale', type: 'slider', source: 'local', min: UI_SCALE_MANUAL_MIN, max: UI_SCALE_MANUAL_MAX, step: UI_SCALE_STEP, defaultValue: 1, displayFormat: 'percent', sectionHeader: 'settings.items.appearanceDisplaySection' } },
    { type: 'item', spec: { labelKey: 'settings.items.headerShortcutTips', descriptionKey: 'settings.items.headerShortcutTipsDesc', key: 'headerShortcutTips', type: 'switch', source: 'local', sectionHeader: 'settings.items.appearanceDisplaySection' } },
    // How panel geometry is remembered: one record for every project, or one
    // per project. Placed in Display rather than a new card because it is the
    // same kind of per-device preference as UI scale — and it must live next to
    // the things it governs, or nobody finds it.
    { type: 'item', spec: { labelKey: 'settings.items.layoutMemory', descriptionKey: 'settings.items.layoutMemoryDesc', key: 'layoutMemory', type: 'select', source: 'local', defaultValue: 'global', sectionHeader: 'settings.items.appearanceDisplaySection', options: [
      { labelKey: 'settings.items.layoutMemoryGlobal', value: 'global' },
      { labelKey: 'settings.items.layoutMemoryProject', value: 'project' },
    ]}},
    // Starting wrap mode for every Markdown table (chat, file preview, task
    // detail, row viewer). A display preference, so it lives next to the other
    // per-device display tweaks rather than under a content category.
    { type: 'item', spec: { labelKey: 'settings.items.tableWrapDefault', descriptionKey: 'settings.items.tableWrapDefaultDesc', key: 'tableWrap', type: 'switch', source: 'local', sectionHeader: 'settings.items.appearanceDisplaySection' } },
    { type: 'item', spec: { labelKey: 'settings.items.fontMono', descriptionKey: 'settings.items.fontMonoDesc', key: 'fontMono', type: 'select', source: 'local', defaultValue: 'default', sectionHeader: 'settings.items.fontSection', options: buildFontFamilyOptions(true) }},
    { type: 'item', spec: { labelKey: 'settings.items.fontMonoFallback', descriptionKey: 'settings.items.fontMonoFallbackDesc', key: 'fontMonoFallback', type: 'select', source: 'local', defaultValue: 'default', sectionHeader: 'settings.items.fontSection', options: buildMonoFallbackOptions() }},
    { type: 'item', spec: { labelKey: 'settings.items.fontUi', descriptionKey: 'settings.items.fontUiDesc', key: 'fontUi', type: 'select', source: 'local', defaultValue: 'default', sectionHeader: 'settings.items.fontSection', options: buildFontFamilyOptions(false) }},
    { type: 'item', spec: { labelKey: 'settings.items.fontUiFallback', descriptionKey: 'settings.items.fontUiFallbackDesc', key: 'fontUiFallback', type: 'select', source: 'local', defaultValue: 'default', sectionHeader: 'settings.items.fontSection', options: buildFontFamilyOptions(false) }},
    { type: 'item', spec: { labelKey: 'settings.items.fontDir', descriptionKey: 'settings.items.fontDirDesc', key: 'fonts.dir', type: 'text', source: 'server', sectionHeader: 'settings.items.fontSection' }},
    // Custom wallpaper: the whole card body is a dedicated component
    // (WallpaperSetting.vue) — the file control AND the panel-opacity slider
    // live inside it. The item below is a placeholder that only opens the card
    // and routes the value through the same local-config pipeline as the other
    // display tweaks. Panel opacity is a per-device preference (localStorage),
    // like blur / edge fade / wave speed.
    { type: 'item', spec: { labelKey: 'settings.items.wallpaperPanelOpacity', key: 'panelOpacity', type: 'slider', source: 'local', min: 0, max: 1, step: 0.01, defaultValue: 0.7, displayFormat: 'percent', sectionHeader: 'settings.items.wallpaperSection', cardBody: { load: () => import('./WallpaperSetting.vue'), descriptionKey: 'settings.items.wallpaperDesc' } }},
  ],
  // 智能体运行框架实例页（SettingsHarnessesIndex.vue）：同样是自定义页，用空表占位，
  // 满足「每个设置分类都在这张表里」的契约。
  // 已探测到的框架列表由 SettingsHarnessesIndex 渲染（自定义页），这里只有一条
  // 字段：它画在列表页最底部的一张卡片里，同时是搜索索引与重启字段标签的数据
  // 来源（`shell_env.inherit` 是服务端配置，重启弹窗要能说出它的中文名）。
  //
  // Opt-in: agent processes inherit what the user's shell startup files export.
  // Off by default because it runs those files and hands the agent their whole
  // environment (see issue #619). 全局一个开关，与具体哪个框架无关。
  harnesses: [
    { type: 'item', spec: { labelKey: 'settings.items.agentEnvInherit', descriptionKey: 'settings.items.agentEnvInheritDesc', key: 'shell_env.inherit', type: 'switch', source: 'server', sectionHeader: 'settings.items.agentEnvSection' } },
    // 内置专家的上下文压缩：只在 ClawBench Agent（builtin 框架）的详情页里显示，
    // 因为它调的是这个后端自己的引擎（外部 CLI 框架自己管压缩，这几项对它没有意义）。
    // 三个都落在 chat.compaction.*，后两行跟着开关置灰。
    { type: 'item', spec: { labelKey: 'settings.items.chatCompactionEnabled', descriptionKey: 'settings.items.chatCompactionEnabledDesc', key: 'chat.compaction.enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.harnessCompactionSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatCompactionReserveTokens', descriptionKey: 'settings.items.chatCompactionReserveTokensDesc', key: 'chat.compaction.reserve_tokens', type: 'number', source: 'server', min: -1, disableUnless: { key: 'chat.compaction.enabled', value: true }, sectionHeader: 'settings.items.harnessCompactionSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatCompactionKeepRecentTokens', descriptionKey: 'settings.items.chatCompactionKeepRecentTokensDesc', key: 'chat.compaction.keep_recent_tokens', type: 'number', source: 'server', min: -1, disableUnless: { key: 'chat.compaction.enabled', value: true }, sectionHeader: 'settings.items.harnessCompactionSection' } },
  ],
  agents: [],
  // 声纹 page: a custom component (VoiceprintSetting.vue) that owns its own
  // record/upload flow; the empty entry only keeps the category table complete.
  voiceprint: [],
  // 聊天 owns what a turn looks like and how it behaves: reading aloud, the
  // transcript, the context window, recommended replies and group discussion.
  // The session LIST and the session lifecycle moved to `sessions` — they are
  // about sessions as objects, not about the conversation itself, and mixing
  // the two made one page answer two unrelated questions.
  chat: [
    // 朗读时机二选一：等回复写完再读（先 AI 摘要），还是边输出边读（不摘要，
    // 只跳过代码块/表格/公式）。
    //
    // 「自动朗读」那个开关不在配置面板里：它是输入栏上的临时状态（本轮想不想听），
    // 不是配置。所以这一行不带 disableUnless —— 面板里已经没有可依赖的开关了。
    { type: 'item', spec: { labelKey: 'settings.items.speechMode', descriptionKey: 'settings.items.speechModeDesc', key: 'speechMode', type: 'select', source: 'local', defaultValue: 'after', sectionHeader: 'settings.items.chatInteractionSection', options: [
      { labelKey: 'settings.items.speechModeAfter', value: 'after' },
      { labelKey: 'settings.items.speechModeDuring', value: 'during' },
    ] }},
    { type: 'item', spec: { labelKey: 'settings.items.preventScreenLock', descriptionKey: 'settings.items.preventScreenLockDesc', key: 'preventScreenLock', type: 'switch', source: 'local', sectionHeader: 'settings.items.chatInteractionSection' } },
    // Fold a run of tool calls into one "ran N operations" row. On by default:
    // a long turn otherwise becomes a wall of full-width pills. The per-tool
    // detail is one click away (the row unfolds in place).
    { type: 'item', spec: { labelKey: 'settings.items.compactToolCalls', descriptionKey: 'settings.items.compactToolCallsDesc', key: 'compactToolCalls', type: 'switch', source: 'local', sectionHeader: 'settings.items.chatMessageSection' } },
    // Mobile / touch Enter key behavior: off by default so Enter inserts a
    // newline instead of hijacking send, matching other mobile AI agent apps.
    { type: 'item', spec: { labelKey: 'settings.items.mobileEnterToSend', descriptionKey: 'settings.items.mobileEnterToSendDesc', key: 'mobileEnterToSend', type: 'switch', source: 'local', sectionHeader: 'settings.items.chatMessageSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatInitialMessages', descriptionKey: 'settings.items.chatInitialMessagesDesc', key: 'chat.initial_messages', type: 'number', source: 'server', sectionHeader: 'settings.items.chatMessageSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatPageSize', descriptionKey: 'settings.items.chatPageSizeDesc', key: 'chat.page_size', type: 'number', source: 'server', sectionHeader: 'settings.items.chatMessageSection' } },
    // Its own card: how often the system prompt is re-injected and how much
    // history a fork/branch may carry are the two knobs that decide what the
    // model actually sees, which is a different subject from how the transcript
    // is drawn.
    { type: 'item', spec: { labelKey: 'settings.items.chatSystemPromptInterval', descriptionKey: 'settings.items.chatSystemPromptIntervalDesc', key: 'chat.system_prompt_interval', type: 'number', source: 'server', sectionHeader: 'settings.items.chatContextSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatForkContextBudget', descriptionKey: 'settings.items.chatForkContextBudgetDesc', key: 'chat.fork_context_budget', type: 'number', source: 'server', min: 1000, sectionHeader: 'settings.items.chatContextSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatRecommendEnabled', descriptionKey: 'settings.items.chatRecommendEnabledDesc', key: 'chat.recommend_enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.recommendSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatRecommendContextMessages', descriptionKey: 'settings.items.chatRecommendContextMessagesDesc', key: 'chat.recommend_context_messages', type: 'number', source: 'server', min: 0, max: 20, disableUnless: { key: 'chat.recommend_enabled', value: true }, sectionHeader: 'settings.items.recommendSectionHeader' } },
    // The AI-summary jump belongs to the 推荐回复 card. It must stay contiguous
    // with the rows above: the renderer groups cards by *runs* of the same
    // sectionHeader, so any row with a different header inserted here splits
    // this row into a second, one-row 推荐回复 card.
    { type: 'item', spec: { labelKey: 'settings.items.helperSceneNextStep', descriptionKey: 'settings.items.helperSceneNextStepDesc', key: 'helperTask:next_step', type: 'helperTask', source: 'local', disableUnless: { key: 'chat.recommend_enabled', value: true }, showSummaryModelStatus: true, sectionHeader: 'settings.items.recommendSectionHeader' } },
    // Group chat: the cap on how many times the agents may speak to each other
    // before the floor returns to the user. A global server setting (same value
    // on every device). The user nickname now lives in the 身份 category — it
    // is not group-chat-specific.
    { type: 'item', spec: { labelKey: 'settings.items.groupMaxSpeeches', descriptionKey: 'settings.items.groupMaxSpeechesDesc', key: 'chat.group_max_speeches', type: 'number', source: 'server', min: 1, sectionHeader: 'settings.items.groupChatSectionHeader' } },
  ],
  // 会话列表: the session list and the session lifecycle. Split out of 聊天会话 so
  // that "how many sessions, how they are ordered, when they are cleaned up"
  // is not interleaved with "how a message is drawn".
  sessions: [
    // ── 会话列表 ──
    { type: 'item', spec: { labelKey: 'settings.items.sessionMaxCount', descriptionKey: 'settings.items.sessionMaxCountDesc', key: 'session.max_count', type: 'number', source: 'server', sectionHeader: 'settings.items.sessionListSection' } },
    // Session list order. Off by default: ordering by activity reshuffles the
    // sidebar while the user reads it, which was disruptive enough to be made
    // opt-in. Manual drag order still wins in both modes.
    { type: 'item', spec: { labelKey: 'settings.items.sessionSortRecent', descriptionKey: 'settings.items.sessionSortRecentDesc', key: 'chat.session_sort_recent', type: 'switch', source: 'server', sectionHeader: 'settings.items.sessionListSection' } },
    // How the list is navigated on touch screens. Local: a desktop user who
    // swipes with a trackpad and a phone user may want different answers.
    { type: 'item', spec: { labelKey: 'settings.items.swipeSession', descriptionKey: 'settings.items.swipeSessionDesc', key: 'swipeSession', type: 'switch', source: 'local', sectionHeader: 'settings.items.sessionListSection' } },
    // 「其他项目卡片」自成一组：这两个值是同一件事的两个维度（几张卡、多久内算活跃），
    // 放在「会话列表」里会跟会话条数、排序混在一起。渲染器按 sectionHeader 的
    // **连续段**分组，所以这两行必须紧挨着，中间不能插别的 header。
    { type: 'item', spec: { labelKey: 'settings.items.recentProjectCardsMaxCount', descriptionKey: 'settings.items.recentProjectCardsMaxCountDesc', key: 'chat.recent_project_cards_max_count', type: 'number', source: 'server', min: 1, sectionHeader: 'settings.items.recentProjectCardsSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.recentProjectCardsWindowHours', descriptionKey: 'settings.items.recentProjectCardsWindowHoursDesc', key: 'chat.recent_project_cards_window_hours', type: 'number', source: 'server', min: 1, sectionHeader: 'settings.items.recentProjectCardsSectionHeader' } },
    // How those cards are laid out. Local (per device): the same person may
    // want the always-visible strip on a desktop and separate tabs on a phone.
    // Kept inside the same section as the two rows above — the renderer groups
    // by consecutive runs of the same sectionHeader.
    { type: 'item', spec: { labelKey: 'settings.items.sessionOtherProjectMode', descriptionKey: 'settings.items.sessionOtherProjectModeDesc', key: 'sessionOtherProjectMode', type: 'select', source: 'local', sectionHeader: 'settings.items.recentProjectCardsSectionHeader', options: [
      { labelKey: 'settings.items.sessionOtherProjectModeStrip', value: 'strip' },
      { labelKey: 'settings.items.sessionOtherProjectModeTabs', value: 'tabs' },
    ]}},
    // ── 会话生命周期 ──
    { type: 'item', spec: { labelKey: 'settings.items.chatAutoContinueEnabled', descriptionKey: 'settings.items.chatAutoContinueEnabledDesc', key: 'chat.auto_continue_enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.autoContinueSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatAutoContinueMaxRetries', descriptionKey: 'settings.items.chatAutoContinueMaxRetriesDesc', key: 'chat.auto_continue_max_retries', type: 'number', source: 'server', min: -1, disableUnless: { key: 'chat.auto_continue_enabled', value: true }, sectionHeader: 'settings.items.autoContinueSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatRestartResumeWindow', descriptionKey: 'settings.items.chatRestartResumeWindowDesc', key: 'chat.restart_resume_window_minutes', type: 'number', source: 'server', min: 0, disableUnless: { key: 'chat.auto_continue_enabled', value: true }, sectionHeader: 'settings.items.autoContinueSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.chatAutoRenameEnabled', descriptionKey: 'settings.items.chatAutoRenameEnabledDesc', key: 'chat.auto_rename_enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.autoRenameSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.helperSceneAutoRename', descriptionKey: 'settings.items.helperSceneAutoRenameDesc', key: 'helperTask:auto_rename', type: 'helperTask', source: 'local', disableUnless: { key: 'chat.auto_rename_enabled', value: true }, showSummaryModelStatus: true, sectionHeader: 'settings.items.autoRenameSectionHeader' } },
    // 删除会话：删除是软删除，到期后由后台物理清理。和「归档」分开——归档永久保留、
    // 删除会在保留期后消失，两件事不该挤在同一个标题下。
    { type: 'item', spec: { labelKey: 'settings.items.destroyAcpSession', descriptionKey: 'settings.items.destroyAcpSessionDesc', key: 'session.delete_acp_on_destroy', type: 'switch', source: 'server', sectionHeader: 'settings.items.destroySessionSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.deletedRetentionEnabled', descriptionKey: 'settings.items.deletedRetentionEnabledDesc', key: 'session.deleted_retention_enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.deletedRetentionSectionHeader' } },
    { type: 'item', spec: { labelKey: 'settings.items.deletedRetentionDays', descriptionKey: 'settings.items.deletedRetentionDaysDesc', key: 'session.deleted_retention_days', type: 'number', source: 'server', min: 0, disableUnless: { key: 'session.deleted_retention_enabled', value: true }, sectionHeader: 'settings.items.deletedRetentionSectionHeader' } },
    // ── 会话搜索与索引 ──
    // These three shape how sessions are indexed and how many hits a search
    // returns — session-retrieval behaviour, which is why they sit here rather
    // than on the RAG page. The embedding service they call is configured on
    // the RAG page and shared with the knowledge base.
    { type: 'item', spec: { labelKey: 'settings.items.ragSearchLimit', descriptionKey: 'settings.items.ragSearchLimitDesc', key: 'rag.search_limit', type: 'number', source: 'server', sectionHeader: 'settings.items.sessionSearchSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.ragSearchPoolSize', descriptionKey: 'settings.items.ragSearchPoolSizeDesc', key: 'rag.search_pool_size', type: 'number', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true }, sectionHeader: 'settings.items.sessionSearchSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.ragBatchSize', descriptionKey: 'settings.items.ragBatchSizeDesc', key: 'rag.batch_size', type: 'number', source: 'server', sectionHeader: 'settings.items.sessionSearchSection' } },
  ],
  // Task scheduler. The master switch (`tasks.enabled`) is a Dock feature switch
  // and lives in the feature manager — turning it off stops the scheduler and
  // cancels running/queued runs, so this page only reports its state. Everything
  // below shapes HOW the scheduler behaves once it is on.
  // Fields live in `plugins/tasks/settings.ts` — see PLUGIN_SETTINGS below.
  tasks: [],
  project: [
    { type: 'item', spec: { labelKey: 'settings.items.recentProjectsMaxCount', descriptionKey: 'settings.items.recentProjectsMaxCountDesc', key: 'recent_projects.max_count', type: 'number', source: 'server', min: 1, sectionHeader: 'settings.items.projectSectionHeader' } },
    // Opens the "all projects" card, which ProjectsSetting fills with the live
    // registry listing. The placeholder carries only the section header and the
    // body; it renders no row. `navigate` is forwarded to the settings page so
    // a row click can drill into project:<id>.
    { type: 'item', spec: { labelKey: 'settings.items.allProjectsSection', key: 'allProjectsList', type: 'info', source: 'local', sectionHeader: 'settings.items.allProjectsSection', cardBody: { load: () => import('./ProjectsSetting.vue'), emits: ['navigate'] } } },
  ],
  // Fields live in `plugins/browse/settings.ts` — see PLUGIN_SETTINGS below.
  files: [],
  // File preview is its own tab, so it gets its own settings page rather than
  // sharing the file manager's. The file manager keeps list/grid, sorting,
  // hidden files and upload; preview keeps the reading surface.
  // Fields live in `plugins/view/settings.ts` — see PLUGIN_SETTINGS below.
  fileView: [],
  // Git history (the 历史 dock tab). Before this page the list length was a
  // hardcoded 30 in the server, the time column was a fixed "relative under a
  // week, absolute after" mix, and merges/the graph could not be turned off.
  // Fields live in `plugins/history/settings.ts` — see PLUGIN_SETTINGS below.
  gitHistory: [],
  // Statistics panel defaults. All local: they only seed what the panel opens
  // with, and the same person may want a different default on a phone.
  // Fields live in `plugins/stats/settings.ts` — see PLUGIN_SETTINGS below.
  stats: [],
  // 原「调试」页已删除：环境变量继承搬到「智能体运行框架」列表页底部，
  // 调试日志捕获与服务器配置搬到「关于」。这一分类不再是任何行的归属。
  // 安全页是自定义页（SecuritySetting.vue）：每一行都是下钻行，右侧显示当前
  // 状态，点开是抽屉。这里的条目仍然不画成通用行，但它是搜索索引、重启字段
  // 标签与设置文档唯一的数据来源，所以字段必须如实列出（包括只在抽屉里改的
  // 那几项）。
  security: [
    // 修改密码：本地动作，点开改密弹窗。
    { type: 'item', spec: { labelKey: 'settings.items.changePassword', descriptionKey: 'settings.items.changePasswordDesc', key: 'changePassword', type: 'action', source: 'local', sectionHeader: 'settings.items.securitySection' } },
    // 企业登录（LDAP/AD 或公司 SSO）：抽屉里是 EnterpriseLoginSetting，
    // 保存走它自己的端点（响应里密钥会被打码，所以不走通用 config PATCH）。
    { type: 'item', spec: { labelKey: 'settings.items.enterpriseLogin', descriptionKey: 'settings.items.enterpriseLoginShortDesc', key: 'enterpriseLogin', type: 'info', source: 'server', sectionHeader: 'settings.items.securitySection' } },
    // 凭证（加密存储）：抽屉里是 SecretsSetting；值走 /api/secrets，不进配置。
    { type: 'item', spec: { labelKey: 'settings.items.secretsSection', descriptionKey: 'settings.items.secretsRowDesc', key: 'secrets', type: 'info', source: 'server', sectionHeader: 'settings.items.securitySection' } },
    // HTTPS 证书：抽屉里是 TlsCertPanel；目录那一项也在同一个抽屉里改。
    { type: 'item', spec: { labelKey: 'settings.items.tlsSection', descriptionKey: 'settings.items.tlsPanelDesc', key: 'tlsCert', type: 'info', source: 'server', sectionHeader: 'settings.items.securitySection' } },
    { type: 'item', spec: { labelKey: 'settings.items.tlsCertDir', descriptionKey: 'settings.items.tlsCertDirDesc', key: 'tls.cert_dir', type: 'text', source: 'server', needsRestart: true, sectionHeader: 'settings.items.securitySection' } },
    // 桌面壳才有的「已信任的证书」（按证书指纹记忆），清一遍让所有自签名
    // 服务器下次连接重新确认。
    { type: 'item', spec: { labelKey: 'settings.items.trustedCerts', descriptionKey: 'settings.items.trustedCertsDesc', key: 'trustedCerts', type: 'action', source: 'local', appOnly: true, hideInAndroidApp: true, sectionHeader: 'settings.items.securitySection' } },
  ],
  skills: [
    // Cross-agent skill discovery, split into one card per concern. Each entry
    // below carries no rendered row — it opens a section (and therefore a card)
    // whose body is the `cardBody` component named next to it.
    //   skillsDiscovered → the read-only result listing (SkillsDiscoveredSetting)
    //   skillsDirs       → local directories (SkillsDirsSetting)
    //   skillsRepos      → git repositories + sync (SkillsReposSetting)
    // 已发现的技能排最前：这一页大多数人来看的是「现在有哪些技能」，
    // 目录和仓库是配置来源用的，放最底部（跟其它页的「配置项」一样靠后）。
    { type: 'item', spec: { labelKey: 'settings.items.skillsDiscoveredSection', key: 'skillsDiscovered', type: 'info', source: 'server', sectionHeader: 'settings.items.skillsDiscoveredSection', cardBody: { load: () => import('./SkillsDiscoveredSetting.vue') } } },
    { type: 'item', spec: { labelKey: 'settings.items.skillsDirs', key: 'skillsDirs', type: 'info', source: 'server', sectionHeader: 'settings.items.skillsDirs', cardBody: { load: () => import('./SkillsDirsSetting.vue') } } },
    { type: 'item', spec: { labelKey: 'settings.items.skillsRepos', key: 'skillsRepos', type: 'info', source: 'server', sectionHeader: 'settings.items.skillsRepos', cardBody: { load: () => import('./SkillsReposSetting.vue') } } },
  ],
  mcp: [
    // Global MCP server list. The card body is MCPSetting; this entry only
    // opens the section.
    { type: 'item', spec: { labelKey: 'settings.items.mcpSection', key: 'mcpServers', type: 'info', source: 'server', sectionHeader: 'settings.items.mcpSection', cardBody: { load: () => import('./MCPSetting.vue') } } },
  ],
  // Fields live in `plugins/mail/settings.ts` — see PLUGIN_SETTINGS below.
  mail: [],
  providers: [
    // Model-provider list (endpoint + credential). Same shape as the MCP
    // section: the card body is ProviderSetting; this entry only opens it.
    { type: 'item', spec: { labelKey: 'settings.items.providerSection', descriptionKey: 'settings.items.providerDesc', key: 'providersCard', type: 'info', source: 'server', sectionHeader: 'settings.items.providerSection', cardBody: { load: () => import('./ProviderSetting.vue'), descriptionKey: 'settings.items.providerDesc', emits: ['navigate'] } } },
  ],
  // 辅助模型：通用辅助模型 + 每个场景各自的模型。整块是一个自定义卡片
  // （HelperModelSetting），因为每一行都要一个"选模型"的按钮，
  // 通用设置行渲染器表达不了。
  //
  // 它是独立的一页（设置 → 模型 → 辅助模型），排在模型提供商下面：先有服务商，
  // 再挑「小模型的活」用哪个模型。
  helperModel: [
    { type: 'item', spec: { labelKey: 'settings.items.helperModelSection', descriptionKey: 'settings.items.helperModelDesc', key: 'helperModelCard', type: 'info', source: 'server', sectionHeader: 'settings.items.helperModelSection', cardBody: { load: () => import('./HelperModelSetting.vue'), descriptionKey: 'settings.items.helperModelDesc' } } },
  ],
  // 工具：截图 + 翻译。都不属于「功能编排」里的某个开关，也不属于客户端
  // 自身的行为，所以自己一页。
  tools: [
    { type: 'item', spec: { labelKey: 'settings.items.toolsScreenshotSection', descriptionKey: 'settings.items.toolsScreenshotDesc', key: 'toolsScreenshot', type: 'info', source: 'local', sectionHeader: 'settings.items.toolsScreenshotSection', cardBody: { load: () => import('./ToolsScreenshotSetting.vue'), descriptionKey: 'settings.items.toolsScreenshotDesc' } } },
    { type: 'item', spec: { labelKey: 'settings.items.toolsTranslateSection', descriptionKey: 'settings.items.toolsTranslateDesc', key: 'toolsTranslate', type: 'info', source: 'local', sectionHeader: 'settings.items.toolsTranslateSection', cardBody: { load: () => import('./ToolsTranslateSetting.vue'), descriptionKey: 'settings.items.toolsTranslateDesc' } } },
  ],
  // Share center. The global switch (`share.enabled`) is a Dock feature switch:
  // turning it off revokes every link already handed out, which is far more
  // than a display preference, so it belongs in the feature manager. This page
  // holds the finer sharing RULES.
  // Fields live in `plugins/share/settings.ts` — see PLUGIN_SETTINGS below.
  share: [],
  // Fields live in `plugins/forge/settings.ts` — see PLUGIN_SETTINGS below.
  forgeIntegration: [],
  notification: [
    // In-app surfaces: the completion card and its alert sound. Both are local
    // settings and take effect immediately (no save button).
    { type: 'item', spec: { labelKey: 'settings.items.inAppNotification', descriptionKey: 'settings.items.inAppNotificationDesc', key: 'inAppNotification', type: 'switch', source: 'local', sectionHeader: 'settings.items.inAppNotifySection' } },
    { type: 'item', spec: { labelKey: 'settings.items.notificationSound', descriptionKey: 'settings.items.notificationSoundDesc', key: 'notificationSound', type: 'switch', source: 'local', sectionHeader: 'settings.items.inAppNotifySection' } },
    // System notifications. Deliberately NOT appOnly: the client page is
    // app-only and disappears in browser mode, which is precisely where this
    // switch matters most. It gates the Notification API path and is independent
    // of the server-side push_mode (that one selects the mobile/IM channel).
    { type: 'item', spec: { labelKey: 'settings.items.desktopNotification', descriptionKey: 'settings.items.desktopNotificationDesc', key: 'desktopNotification', type: 'switch', source: 'local', sectionHeader: 'settings.items.desktopNotifySection' } },
    { type: 'panel', config: {
      panelId: 'push',
      titleKey: 'settings.items.mobileNotifySection',
      entrySelector: {
        labelKey: 'settings.items.pushMode',
        descriptionKey: 'settings.items.pushModeDesc',
        key: 'push_mode',
        type: 'select',
        source: 'server',
        options: [
          { labelKey: 'settings.items.pushModeNative', value: 'native' },
          { labelKey: 'settings.items.pushModeDingtalk', value: 'dingtalk' },
          { labelKey: 'settings.items.pushModeFeishu', value: 'feishu' },
          // WeChat has no editable credentials: selecting it renders the QR
          // login block instead (see WeChatLoginPanel), so it has no
          // optionSubFields entry and is excluded from requiredFields.
          { labelKey: 'settings.items.pushModeWechat', value: 'wechat' },
          // Generic Webhook: one HTTP request per notification, for self-hosted
          // services (ntfy, Bark, ServerChan, a relay). Configured by hand.
          { labelKey: 'settings.items.pushModeWebhook', value: 'webhook' },
          { labelKey: 'settings.items.pushModeDisabled', value: 'disabled' },
        ],
        defaultValue: 'native',
      },
      commonFields: [],
      optionSubFields: [
        { when: 'dingtalk', fields: [
          { labelKey: 'settings.items.dingtalkAppKey', descriptionKey: 'settings.items.dingtalkAppKeyDesc', key: 'dingtalk.app_key', type: 'text', source: 'server' },
          { labelKey: 'settings.items.dingtalkAppSecret', descriptionKey: 'settings.items.dingtalkAppSecretDesc', key: 'dingtalk.app_secret', type: 'password', source: 'server' },
          { labelKey: 'settings.items.dingtalkAgentId', descriptionKey: 'settings.items.dingtalkAgentIdDesc', key: 'dingtalk.agent_id', type: 'number', source: 'server' },
        ]},
        { when: 'feishu', fields: [
          { labelKey: 'settings.items.feishuAppId', descriptionKey: 'settings.items.feishuAppIdDesc', key: 'feishu.app_id', type: 'text', source: 'server' },
          { labelKey: 'settings.items.feishuAppSecret', descriptionKey: 'settings.items.feishuAppSecretDesc', key: 'feishu.app_secret', type: 'password', source: 'server' },
        ]},
        { when: 'webhook', fields: [
          { labelKey: 'settings.items.webhookUrl', descriptionKey: 'settings.items.webhookUrlDesc', key: 'webhook.url', type: 'text', source: 'server' },
          { labelKey: 'settings.items.webhookMethod', descriptionKey: 'settings.items.webhookMethodDesc', key: 'webhook.method', type: 'select', source: 'server', defaultValue: 'POST', options: [
            { labelKey: 'settings.items.webhookMethodPost', value: 'POST' },
            { labelKey: 'settings.items.webhookMethodGet', value: 'GET' },
            { labelKey: 'settings.items.webhookMethodPut', value: 'PUT' },
          ] },
          { labelKey: 'settings.items.webhookFormat', descriptionKey: 'settings.items.webhookFormatDesc', key: 'webhook.format', type: 'select', source: 'server', defaultValue: 'json', options: [
            { labelKey: 'settings.items.webhookFormatJson', value: 'json' },
            { labelKey: 'settings.items.webhookFormatForm', value: 'form' },
            { labelKey: 'settings.items.webhookFormatText', value: 'text' },
          ] },
          // The template is edited in a dedicated component (highlighted editor
          // + rendered preview); it still lives here so search and the panel's
          // changed-key diff see it.
          { labelKey: 'settings.items.webhookBody', descriptionKey: 'settings.items.webhookBodyDesc', key: 'webhook.body', type: 'textarea', source: 'server', custom: 'webhookTemplate' },
          { labelKey: 'settings.items.webhookHeaders', descriptionKey: 'settings.items.webhookHeadersDesc', key: 'webhook.headers', type: 'textarea', source: 'server', maxLength: 2000 },
          { labelKey: 'settings.items.webhookTimeout', descriptionKey: 'settings.items.webhookTimeoutDesc', key: 'webhook.timeout_seconds', type: 'number', source: 'server', min: 1, max: 60 },
          { labelKey: 'settings.items.webhookRetry', descriptionKey: 'settings.items.webhookRetryDesc', key: 'webhook.retry_count', type: 'number', source: 'server', min: 0, max: 3 },
        ]},
      ],
      requiredFields: ['dingtalk.app_key', 'dingtalk.app_secret', 'dingtalk.agent_id', 'feishu.app_id', 'feishu.app_secret', 'webhook.url'],
      hasConnectivityTest: (values) => values.push_mode === 'dingtalk' || values.push_mode === 'feishu' || values.push_mode === 'webhook',
      getTestCategories: (values) => {
        if (values.push_mode === 'dingtalk') return [{ category: 'dingtalk', values }]
        if (values.push_mode === 'feishu') return [{ category: 'feishu', values }]
        if (values.push_mode === 'webhook') return [{ category: 'webhook', values }]
        return []
      },
      afterSave(changedKeys, values) {
        if (changedKeys.includes('push_mode')) {
          // Sync Android native push (backend derives dingtalk/feishu.enabled from push_mode automatically)
          try {
            getNative()?.setNativePushEnabled?.(values?.push_mode === 'native')
          } catch { /* not in app mode */ }
        }
      },
    }},
  ],
  // Client-specific surfaces: the desktop shell's capsule/close behaviour and
  // screenshot tool, plus the Android floating window and Live Updates chip.
  // These are properties of the app running on this device, not of message
  // push — they used to live under 消息推送, which made the section read as
  // another notification channel. The category is hidden in a plain browser
  // (every row is appOnly / androidOnly) by SettingsIndex.
  client: [
    // Out-of-app client surfaces.
    //
    // The Live Updates chip is `androidOnly` (NOT `appOnly`): `setLiveUpdateEnabled`
    // / `canPostPromotedNotifications` exist only on the Android bridge, and the
    // copy names Android-only permissions. `appOnly` is `!isAppMode`, which the
    // Electron shell also satisfies, so it would render there as a dead switch.
    //
    // The floating status window is `appOnly` for the same reason but the
    // opposite conclusion: BOTH hosts implement it — Android draws the bubble
    // over the launcher, the Electron shell draws an always-on-top capsule plus
    // a tray icon (`desktop/src/main/floating.ts`). Marking it `androidOnly`
    // left the desktop feature with no way to be switched on at all, and the
    // tray's "turn off" then had no way back.
    { type: 'item', spec: { labelKey: 'settings.items.floatingStatusWindow', descriptionKey: 'settings.items.floatingStatusWindowDesc', key: 'floatingStatusWindow', type: 'switch', source: 'local', appOnly: true, sectionHeader: 'settings.items.desktopSystemSection' } },
    // What the frameless shell's close button does. Desktop-only: the dialog,
    // the tray icon and the `getCloseAction`/`setCloseAction` bridge exist only
    // in the Electron shell. macOS is excluded at runtime (`windowChrome.ts`
    // gives it a native frame and its red button already means "close the
    // window, keep the app").
    { type: 'item', spec: { labelKey: 'settings.items.closeAction', descriptionKey: 'settings.items.closeActionDesc', key: 'closeAction', type: 'select', source: 'local', appOnly: true, hideInAndroidApp: true, sectionHeader: 'settings.items.desktopSystemSection', options: [
      { labelKey: 'settings.items.closeActionAsk', value: 'ask' },
      { labelKey: 'settings.items.closeActionTray', value: 'tray' },
      { labelKey: 'settings.items.closeActionExit', value: 'exit' },
    ] } },
    // Snipaste-style screenshot tool. The rows exist only in the Electron
    // shell: the picker, the pinned pictures and the global shortcut are all
    // main-process features, and `getScreenshotHotkey` is the bridge method the
    // settings page checks for.
    //
    // The switch releases the GLOBAL key only. The manual 立即截图 action stays
    // usable — turning it off is how a user stops the app from owning F1
    // without losing the screenshot tool.
    { type: 'item', spec: { labelKey: 'settings.items.liveUpdate', descriptionKey: 'settings.items.liveUpdateDesc', key: 'liveUpdate', type: 'switch', source: 'local', androidOnly: true, sectionHeader: 'settings.items.desktopSystemSection' } },
  ],
  // Usage meter: its own category, side by side with 推送通知 rather than
  // nested inside it. It is a notification FEATURE, but its configuration
  // (cycle, metric, budget) is a distinct subject — burying it as a card
  // under 推送通知 made it read as one more push channel.
  usageMeter: [
    // A single global rule. Every field is optional: the meter shows the largest
    // readout the configuration supports, from "total for all time" up to
    // "day N of M against a budget". The enable switch is the only on/off.
  { type: 'panel', config: {
    panelId: 'usageMeter',
    titleKey: 'settings.items.usageMeter',
    // The switch is its own row at the top of the panel rather than a field in
    // the list: it decides whether ANY of the rows below take effect. While it
    // is off the rows are disabled (not hidden), so the stored rule stays
    // visible — switching it back on does not require retyping anything.
    enableKey: 'usage_meter.enabled',
    enableLabelKey: 'settings.items.usageMeterEnabled',
    entrySelector: {
      // "Usage type", not "Usage": the row selects WHAT is counted (tokens /
      // credit / cost). Reusing the category title made it read as a repeat of
      // the page heading with no hint about what the value means.
      labelKey: 'settings.items.usageMeterMetric',
      // The metric row is where the unit changes, so the "switching clears
      // the quota" warning belongs here — it was previously written into
      // i18n but never referenced, so users lost their quota with no notice.
      descriptionKey: 'settings.items.usageMeterMetricDesc',
      key: 'usage_meter.metric',
      type: 'select',
      source: 'server',
      options: [
        { labelKey: 'settings.items.usageMeterMetricTokens', value: 'tokens' },
        { labelKey: 'settings.items.usageMeterMetricCredit', value: 'credit' },
        { labelKey: 'settings.items.usageMeterMetricCost', value: 'cost' },
      ],
      defaultValue: 'cost',
    },
    commonFields: [
      // Cycle type first: it decides whether the "period (days)" row below is
      // shown at all, so reading the two in the other order would present a
      // number whose meaning is not yet known.
      { labelKey: 'settings.items.usageMeterCycleMode', descriptionKey: 'settings.items.usageMeterCycleModeDesc', key: 'usage_meter.cycle_mode', type: 'select', source: 'server', options: [
        { labelKey: 'settings.items.usageMeterCycleModeMonthly', value: 'monthly' },
        { labelKey: 'settings.items.usageMeterCycleModeFixed', value: 'fixed' },
      ], defaultValue: 'fixed' },
      { labelKey: 'settings.items.usageMeterAnchor', descriptionKey: 'settings.items.usageMeterAnchorDesc', key: 'usage_meter.anchor_date', type: 'datetime', source: 'server', displayTransform: formatAnchorForDisplay },
      // Hidden in monthly mode: the cycle length comes from the calendar, so an
      // editable day count would be a value the user can change that has no
      // effect.
      //
      // 0 is meaningful ("no cycle: the total never resets"), so it is not
      // replaced with a default — inventing 30 would silently roll the user's
      // running total over every month.
      { labelKey: 'settings.items.usageMeterPeriod', descriptionKey: 'settings.items.usageMeterPeriodDesc', key: 'usage_meter.period_days', type: 'number', source: 'server', min: 0, max: 366, dependsOn: { key: 'usage_meter.cycle_mode', value: 'fixed' } },
      // 0 is meaningful here too ("no budget"), which is why the row is not
      // required and the panel never blocks a save on it.
      { labelKey: 'settings.items.usageMeterQuota', descriptionKey: 'settings.items.usageMeterQuotaDesc', key: 'usage_meter.quota', type: 'number', source: 'server', min: 0 },
      // What the quota is measured against. Empty = every agent, which is why
      // the row is not required: an empty selection IS the default.
      { labelKey: 'settings.items.usageMeterAgents', descriptionKey: 'settings.items.usageMeterAgentsDesc', key: 'usage_meter.agent_ids', type: 'multi-select', source: 'server', allOptionKey: 'settings.items.usageMeterAgentsAll' },
    ],
    requiredFields: [],
    // Switching the metric changes the unit, so a stored quota would silently
    // change meaning ($20 becoming 20 tokens). The SERVER clears it in the
    // same patch (see applyConfigPatch) — a second client-side request would
    // open a window where the new metric runs against the old number, and the
    // worker wakes within seconds of a PATCH. So no afterSave here.
  }},
  ],
  about: [
    { type: 'item', spec: { labelKey: 'settings.items.aboutServerVersion', descriptionKey: 'settings.items.aboutServerVersionDesc', key: 'serverVersion', type: 'info', source: 'server', sectionHeader: 'settings.items.aboutVersionSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.aboutAppVersion', descriptionKey: 'settings.items.aboutAppVersionDesc', key: 'appVersion', type: 'info', source: 'local', sectionHeader: 'settings.items.aboutVersionSection' } },
    // Project identity links — open the project site / GitHub repository in the
    // system browser. Rendered as their own section so they are not buried among
    // the maintenance actions below.
    { type: 'item', spec: { labelKey: 'settings.items.aboutHomepage', descriptionKey: 'settings.items.aboutHomepageDesc', key: 'openProjectHomepage', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutProjectSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.aboutGithub', descriptionKey: 'settings.items.aboutGithubDesc', key: 'openProjectGithub', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutProjectSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.aboutFeedback', descriptionKey: 'settings.items.aboutFeedbackDesc', key: 'openProjectFeedback', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutProjectSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.addToHomeScreen', descriptionKey: 'settings.items.addToHomeScreenDesc', key: 'addToHomeScreen', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    // NOT appOnly: that flag means "Android app only" and would hide this row
    // in the desktop browser, which is exactly where it is needed. Visibility is
    // gated in SettingsCategory.vue instead — the row renders only when a
    // download URL for the current platform actually exists.
    { type: 'item', spec: { labelKey: 'settings.items.downloadDesktopApp', descriptionKey: 'settings.items.downloadDesktopAppDesc', key: 'downloadDesktopApp', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.downloadAndroidApp', descriptionKey: 'settings.items.downloadAndroidAppDesc', key: 'downloadAndroidApp', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    // 诊断开关：把前端与 App 的日志回传到服务器，供排查问题用（默认关闭）。
    { type: 'item', spec: { labelKey: 'settings.items.logCapture', descriptionKey: 'settings.items.logCaptureDesc', key: 'logCapture', type: 'switch', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.showWelcome', descriptionKey: 'settings.items.showWelcomeDesc', key: 'showWelcome', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    // 服务器配置：打开应用内的服务器弹窗（选/加/改地址），不再跳原生登录页。
    // 仍只在 App 内出现：浏览器里没有原生桥，改服务器地址也带不上凭据。
    { type: 'item', spec: { labelKey: 'settings.items.reconfigureServer', descriptionKey: 'settings.items.reconfigureServerDesc', key: 'reconfigureServer', type: 'action', source: 'local', appOnly: true, sectionHeader: 'settings.items.aboutActionsSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.restartServer', descriptionKey: 'settings.items.restartServerDesc', key: 'restartServer', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.checkUpgrade', descriptionKey: 'settings.items.checkUpgradeDesc', key: 'checkUpgrade', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
    // Copy-only, deliberately: registering a systemd unit needs either sudo or
    // the user's own systemctl --user, neither of which this process can drive
    // on their behalf. The row hands over the command instead of pretending to
    // install. It renders on every platform: the panel has no server-OS field to
    // gate on, and the command itself only exists on Linux (the description says
    // systemd, so the row is self-explanatory where it does not apply).
    { type: 'item', spec: { labelKey: 'settings.items.registerService', descriptionKey: 'settings.items.registerServiceDesc', key: 'registerService', type: 'action', source: 'local', sectionHeader: 'settings.items.aboutActionsSection' } },
  ],

  // ── Panel-only categories (formerly drill-down) ────────────

  // Fields live in `plugins/terminal/settings.ts` — see PLUGIN_SETTINGS below.
  terminal: [],
  tts: [
    { type: 'item', spec: { labelKey: 'settings.items.ttsEngine', descriptionKey: 'settings.items.ttsEngineDesc', key: 'navigateTtsEngine', type: 'action', source: 'local', sectionHeader: 'settings.items.ttsEngineSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.summarizeTtsSection', descriptionKey: 'settings.items.summarizeTtsBackendDesc', key: 'summarize.tts_backend', type: 'select', source: 'server', sectionHeader: 'settings.items.voiceSummarySection', options: [
      { labelKey: 'settings.items.summarizeSimple', value: 'simple' },
      { labelKey: 'settings.items.summarizeApi', value: 'api' },
      { labelKey: 'settings.items.summarizeAuto', value: 'auto' },
    ]} },
    { type: 'item', spec: { labelKey: 'settings.items.helperSceneTtsSummary', descriptionKey: 'settings.items.helperSceneTtsSummaryDesc', key: 'helperTask:tts_summary', type: 'helperTask', source: 'local', showSummaryModelStatus: true, sectionHeader: 'settings.items.voiceSummarySection' } },
    // Same header as the two rows above: the cards are grouped by consecutive
    // sectionHeader, so leaving this one header-less would drop it into the
    // trailing "其他" card and split the summary settings in two.
    { type: 'item', spec: { labelKey: 'settings.items.summarizeAutoJunkRatio', descriptionKey: 'settings.items.summarizeAutoJunkRatioDesc', key: 'summarize.auto_junk_ratio', type: 'slider', source: 'server', min: 0.1, max: 0.9, step: 0.05, displayFormat: 'percent', dependsOn: { key: 'summarize.tts_backend', value: 'auto' }, sectionHeader: 'settings.items.voiceSummarySection' } },
  ],
  tts_engine: [
    { type: 'panel', config: {
      panelId: 'tts',
      entrySelector: { labelKey: 'settings.items.ttsEngine', descriptionKey: 'settings.items.ttsEngineDesc', key: 'tts.engine', type: 'select', source: 'server', options: [
        { labelKey: 'settings.items.ttsEngineEdge', value: 'edge' },
        { labelKey: 'settings.items.ttsEngineOpenAI', value: 'openai' },
        { labelKey: 'settings.items.ttsEngineAlibaba', value: 'alibaba' },
        { labelKey: 'settings.items.ttsEngineTencent', value: 'tencent' },
        { labelKey: 'settings.items.ttsEngineVolcano', value: 'volcano' },
        { labelKey: 'settings.items.ttsEngineMinimax', value: 'minimax' },
        // Per-device, but deliberately in the same list: to the user this is
        // just another voice. Selecting it stores a local flag and leaves
        // tts.engine (the server-wide choice) untouched — see
        // SettingsGroupPanel's effectiveEngine.
        { labelKey: 'settings.items.ttsEngineSystem', value: 'system' },
      ]},
      commonFields: [
        // tts.voice belongs to the Edge engine. It is hidden for "openai" (that
        // engine has its own tts.openai.voice row below) and is NOT reset when
        // the engine changes — resetting it overwrote the Edge voice the moment
        // the user tried the other engine.
        { labelKey: 'settings.items.ttsVoice', descriptionKey: 'settings.items.ttsVoiceDesc', key: 'tts.voice', type: 'select', source: 'server', dependsOn: { key: 'tts.engine', value: 'edge' } },
        { labelKey: 'settings.items.ttsSpeed', descriptionKey: 'settings.items.ttsSpeedDesc', key: 'tts.speed', type: 'slider', source: 'server', min: 0.5, max: 3, step: 0.1 },
        { labelKey: 'settings.items.ttsMaxCacheFiles', descriptionKey: 'settings.items.ttsMaxCacheFilesDesc', key: 'tts.max_cache_files', type: 'number', source: 'server' },
      ],
      optionSubFields: [
        {
          when: 'openai',
          fields: [
            { labelKey: 'settings.items.openaiTTSBaseUrl', descriptionKey: 'settings.items.openaiTTSBaseUrlDesc', key: 'tts.openai.base_url', type: 'text', source: 'server', sectionHeader: 'settings.items.ttsOpenAIHeader' },
            { labelKey: 'settings.items.openaiTTSApiKey', descriptionKey: 'settings.items.openaiTTSApiKeyDesc', key: 'tts.openai.api_key', type: 'password', source: 'server' },
            // Model and voice are free text on purpose: the set of models and
            // voices a compatible server accepts is not bounded by OpenAI's
            // documented list (custom voices are referenced by id).
            { labelKey: 'settings.items.openaiTTSModel', descriptionKey: 'settings.items.openaiTTSModelDesc', key: 'tts.openai.model', type: 'text', source: 'server' },
            { labelKey: 'settings.items.openaiTTSVoice', descriptionKey: 'settings.items.openaiTTSVoiceDesc', key: 'tts.openai.voice', type: 'text', source: 'server' },
            // Stream mode: "auto" follows the per-model default; "sse" / "audio"
            // force a transport for servers whose model name does not reveal
            // whether SSE is supported.
            { labelKey: 'settings.items.openaiTTSStreamMode', descriptionKey: 'settings.items.openaiTTSStreamModeDesc', key: 'tts.openai.stream_mode', type: 'select', source: 'server', options: [
              { labelKey: 'settings.items.openaiTTSStreamModeAuto', value: 'auto' },
              { labelKey: 'settings.items.openaiTTSStreamModeSSE', value: 'sse' },
              { labelKey: 'settings.items.openaiTTSStreamModeAudio', value: 'audio' },
            ]},
          ],
        },
        {
          // Alibaba Cloud Model Studio (百炼 / DashScope). The endpoint, model
          // and voice all have working defaults, so only the key is required.
          when: 'alibaba',
          fields: [
            { labelKey: 'settings.items.alibabaTTSApiKey', descriptionKey: 'settings.items.alibabaTTSApiKeyDesc', key: 'tts.alibaba.api_key', type: 'password', source: 'server', sectionHeader: 'settings.items.ttsAlibabaHeader' },
            { labelKey: 'settings.items.alibabaTTSBaseUrl', descriptionKey: 'settings.items.alibabaTTSBaseUrlDesc', key: 'tts.alibaba.base_url', type: 'text', source: 'server' },
            { labelKey: 'settings.items.alibabaTTSModel', descriptionKey: 'settings.items.alibabaTTSModelDesc', key: 'tts.alibaba.model', type: 'text', source: 'server' },
            { labelKey: 'settings.items.alibabaTTSVoice', descriptionKey: 'settings.items.alibabaTTSVoiceDesc', key: 'tts.alibaba.voice', type: 'text', source: 'server' },
          ],
        },
        {
          // Tencent Cloud. Auth is a signed request, so there is a SecretId /
          // SecretKey pair instead of a single token; the voice is a numeric
          // catalog id.
          when: 'tencent',
          fields: [
            { labelKey: 'settings.items.tencentTTSSecretId', descriptionKey: 'settings.items.tencentTTSSecretIdDesc', key: 'tts.tencent.secret_id', type: 'text', source: 'server', sectionHeader: 'settings.items.ttsTencentHeader' },
            { labelKey: 'settings.items.tencentTTSSecretKey', descriptionKey: 'settings.items.tencentTTSSecretKeyDesc', key: 'tts.tencent.secret_key', type: 'password', source: 'server' },
            { labelKey: 'settings.items.tencentTTSVoiceType', descriptionKey: 'settings.items.tencentTTSVoiceTypeDesc', key: 'tts.tencent.voice_type', type: 'number', source: 'server' },
          ],
        },
        {
          // Volcano Engine (火山引擎 / 豆包). One API key from the speech
          // console, plus the resource id that matches the voice type.
          when: 'volcano',
          fields: [
            { labelKey: 'settings.items.volcanoTTSApiKey', descriptionKey: 'settings.items.volcanoTTSApiKeyDesc', key: 'tts.volcano.api_key', type: 'password', source: 'server', sectionHeader: 'settings.items.ttsVolcanoHeader' },
            { labelKey: 'settings.items.volcanoTTSResourceId', descriptionKey: 'settings.items.volcanoTTSResourceIdDesc', key: 'tts.volcano.resource_id', type: 'text', source: 'server' },
            { labelKey: 'settings.items.volcanoTTSVoice', descriptionKey: 'settings.items.volcanoTTSVoiceDesc', key: 'tts.volcano.voice', type: 'text', source: 'server' },
          ],
        },
        {
          // MiniMax (T2A v2). GroupId is optional — only older accounts need
          // it — and the base URL selects the China / international site.
          when: 'minimax',
          fields: [
            { labelKey: 'settings.items.minimaxTTSApiKey', descriptionKey: 'settings.items.minimaxTTSApiKeyDesc', key: 'tts.minimax.api_key', type: 'password', source: 'server', sectionHeader: 'settings.items.ttsMinimaxHeader' },
            { labelKey: 'settings.items.minimaxTTSGroupId', descriptionKey: 'settings.items.minimaxTTSGroupIdDesc', key: 'tts.minimax.group_id', type: 'text', source: 'server' },
            { labelKey: 'settings.items.minimaxTTSBaseUrl', descriptionKey: 'settings.items.minimaxTTSBaseUrlDesc', key: 'tts.minimax.base_url', type: 'text', source: 'server' },
            { labelKey: 'settings.items.minimaxTTSModel', descriptionKey: 'settings.items.minimaxTTSModelDesc', key: 'tts.minimax.model', type: 'text', source: 'server' },
            { labelKey: 'settings.items.minimaxTTSVoice', descriptionKey: 'settings.items.minimaxTTSVoiceDesc', key: 'tts.minimax.voice', type: 'text', source: 'server' },
          ],
        },
      ],
      requiredFields: [
        'tts.openai.base_url',
        'tts.openai.model',
        'tts.openai.voice',
        'tts.alibaba.api_key',
        'tts.tencent.secret_id',
        'tts.tencent.secret_key',
        'tts.volcano.api_key',
        'tts.minimax.api_key',
      ],
      hasConnectivityTest: true,
      getTestCategories: (values) => [{ category: 'tts', values }],
    }},
  ],
  stt: [
    { type: 'panel', config: {
      panelId: 'stt_engine',
      commonFields: [
        { labelKey: 'settings.items.sttProvider', descriptionKey: 'settings.items.sttProviderDesc', key: 'stt.provider', type: 'select', source: 'server', sectionHeader: 'settings.items.sttHeader', options: [
          // The empty value is "not configured": no engine, no rows, and voice
          // input tells the user to come back here instead of failing an upload.
          { labelKey: 'settings.items.sttProviderNone', value: '' },
          { labelKey: 'settings.items.sttProviderVllm', value: 'vllm' },
          { labelKey: 'settings.items.sttProviderDoubao', value: 'doubao' },
          { labelKey: 'settings.items.sttProviderAlibaba', value: 'alibaba' },
          { labelKey: 'settings.items.sttProviderTencent', value: 'tencent' },
        ] },
        // Each engine's credentials and options live in its own section. They
        // are NOT shared: a single set of fields meant switching the engine
        // overwrote the previous one's key and endpoint, so the engine you were
        // not using lost its configuration.
        { labelKey: 'settings.items.sttBaseUrl', descriptionKey: 'settings.items.sttBaseUrlDesc', key: 'stt.vllm.base_url', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'vllm' } },
        { labelKey: 'settings.items.sttModel', descriptionKey: 'settings.items.sttModelDesc', key: 'stt.vllm.model', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'vllm' } },
        { labelKey: 'settings.items.sttApiKey', descriptionKey: 'settings.items.sttApiKeyDesc', key: 'stt.vllm.api_key', type: 'password', source: 'server', dependsOn: { key: 'stt.provider', value: 'vllm' } },
        { labelKey: 'settings.items.sttLanguage', descriptionKey: 'settings.items.sttLanguageDesc', key: 'stt.vllm.language', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'vllm' } },
        // No 流式识别 switch here: this engine cannot decode live PCM, so the
        // dictation path always uploads one finished recording. The row used to
        // be rendered anyway and toggled a value nothing read.
        { labelKey: 'settings.items.sttChunkMs', descriptionKey: 'settings.items.sttChunkMsDesc', key: 'stt.vllm.chunk_ms', type: 'number', source: 'server', min: 200, max: 10000, step: 100, dependsOn: { key: 'stt.provider', value: 'vllm' } },
        { labelKey: 'settings.items.sttFinalRecheck', descriptionKey: 'settings.items.sttFinalRecheckDesc', key: 'stt.vllm.final_recheck', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'vllm' } },

        { labelKey: 'settings.items.sttDoubaoApiKey', descriptionKey: 'settings.items.sttDoubaoApiKeyDesc', key: 'stt.doubao.api_key', type: 'password', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' } },
        { labelKey: 'settings.items.sttResourceId', descriptionKey: 'settings.items.sttResourceIdDesc', key: 'stt.doubao.resource_id', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' } },
        { labelKey: 'settings.items.sttStreaming', descriptionKey: 'settings.items.sttStreamingDesc', key: 'stt.doubao.streaming', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' } },
        { labelKey: 'settings.items.sttEnableItn', descriptionKey: 'settings.items.sttEnableItnDesc', key: 'stt.doubao.enable_itn', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' } },
        { labelKey: 'settings.items.sttEnablePunc', descriptionKey: 'settings.items.sttEnablePuncDesc', key: 'stt.doubao.enable_punc', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' } },
        { labelKey: 'settings.items.sttEnableDdc', descriptionKey: 'settings.items.sttEnableDdcDesc', key: 'stt.doubao.enable_ddc', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' } },
        { labelKey: 'settings.items.sttZhVariant', descriptionKey: 'settings.items.sttZhVariantDesc', key: 'stt.doubao.output_zh_variant', type: 'select', source: 'server', dependsOn: { key: 'stt.provider', value: 'doubao' }, options: [
          { labelKey: 'settings.items.sttZhVariantNone', value: '' },
          { labelKey: 'settings.items.sttZhVariantTraditional', value: 'traditional' },
          { labelKey: 'settings.items.sttZhVariantTw', value: 'tw' },
          { labelKey: 'settings.items.sttZhVariantHk', value: 'hk' },
        ] },
        { labelKey: 'settings.items.sttEndWindowSize', descriptionKey: 'settings.items.sttEndWindowSizeDesc', key: 'stt.doubao.end_window_size', type: 'number', source: 'server', min: 300, max: 5000, step: 100, dependsOn: { key: 'stt.provider', value: 'doubao' } },

        { labelKey: 'settings.items.sttAlibabaApiKey', descriptionKey: 'settings.items.sttAlibabaApiKeyDesc', key: 'stt.alibaba.api_key', type: 'password', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttAlibabaBaseUrl', descriptionKey: 'settings.items.sttAlibabaBaseUrlDesc', key: 'stt.alibaba.base_url', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttAlibabaModel', descriptionKey: 'settings.items.sttAlibabaModelDesc', key: 'stt.alibaba.model', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttAlibabaFileModel', descriptionKey: 'settings.items.sttAlibabaFileModelDesc', key: 'stt.alibaba.file_model', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttAlibabaLanguage', descriptionKey: 'settings.items.sttAlibabaLanguageDesc', key: 'stt.alibaba.language', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttStreaming', descriptionKey: 'settings.items.sttStreamingDesc', key: 'stt.alibaba.streaming', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttEnableItn', descriptionKey: 'settings.items.sttEnableItnDesc', key: 'stt.alibaba.enable_itn', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttEnablePunc', descriptionKey: 'settings.items.sttEnablePuncDesc', key: 'stt.alibaba.enable_punc', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttEnableDdc', descriptionKey: 'settings.items.sttEnableDdcDesc', key: 'stt.alibaba.enable_ddc', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttEndWindowSize', descriptionKey: 'settings.items.sttEndWindowSizeDesc', key: 'stt.alibaba.end_window_size', type: 'number', source: 'server', min: 300, max: 5000, step: 100, dependsOn: { key: 'stt.provider', value: 'alibaba' } },
        { labelKey: 'settings.items.sttHotwordTableId', descriptionKey: 'settings.items.sttAlibabaHotwordTableIdDesc', key: 'stt.alibaba.hotword_table_id', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'alibaba' } },

        // Tencent Cloud signs every request with a SecretId/SecretKey pair; the
        // realtime API additionally needs the numeric AppID in its URL path.
        // The engine model name carries the language (16k_zh, 16k_en, …), so
        // there is no separate language row.
        { labelKey: 'settings.items.sttTencentSecretId', descriptionKey: 'settings.items.sttTencentSecretIdDesc', key: 'stt.tencent.secret_id', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttTencentSecretKey', descriptionKey: 'settings.items.sttTencentSecretKeyDesc', key: 'stt.tencent.secret_key', type: 'password', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttTencentAppId', descriptionKey: 'settings.items.sttTencentAppIdDesc', key: 'stt.tencent.app_id', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttTencentModel', descriptionKey: 'settings.items.sttTencentModelDesc', key: 'stt.tencent.model', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttStreaming', descriptionKey: 'settings.items.sttTencentStreamingDesc', key: 'stt.tencent.streaming', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttEnableItn', descriptionKey: 'settings.items.sttEnableItnDesc', key: 'stt.tencent.enable_itn', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttEnableDdc', descriptionKey: 'settings.items.sttEnableDdcDesc', key: 'stt.tencent.enable_ddc', type: 'switch', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttTencentEndWindowSize', descriptionKey: 'settings.items.sttTencentEndWindowSizeDesc', key: 'stt.tencent.end_window_size', type: 'number', source: 'server', min: 500, max: 2000, step: 100, dependsOn: { key: 'stt.provider', value: 'tencent' } },
        { labelKey: 'settings.items.sttHotwordTableId', descriptionKey: 'settings.items.sttTencentHotwordTableIdDesc', key: 'stt.tencent.hotword_table_id', type: 'text', source: 'server', dependsOn: { key: 'stt.provider', value: 'tencent' } },

        // Recognition enhancement. One setting for every engine: an engine that
        // supports it receives the list/context, an engine that only takes a
        // console vocabulary ignores the list (it has its own row above).
        { labelKey: 'settings.items.sttHotwordMode', descriptionKey: 'settings.items.sttHotwordModeDesc', key: 'stt.hotword_mode', type: 'select', source: 'server', sectionHeader: 'settings.items.sttEnhanceHeader', options: [
          { labelKey: 'settings.items.sttEnhanceOff', value: 'off' },
          { labelKey: 'settings.items.sttEnhanceAuto', value: 'auto' },
          { labelKey: 'settings.items.sttEnhanceManual', value: 'manual' },
        ] },
        { labelKey: 'settings.items.sttHotwords', descriptionKey: 'settings.items.sttHotwordsDesc', key: 'stt.hotwords', type: 'textarea', source: 'server', maxLength: 4000, dependsOn: { key: 'stt.hotword_mode', value: 'manual' } },
        { labelKey: 'settings.items.sttContextMode', descriptionKey: 'settings.items.sttContextModeDesc', key: 'stt.context_mode', type: 'select', source: 'server', options: [
          { labelKey: 'settings.items.sttEnhanceOff', value: 'off' },
          { labelKey: 'settings.items.sttEnhanceAuto', value: 'auto' },
          { labelKey: 'settings.items.sttEnhanceManual', value: 'manual' },
        ] },
        { labelKey: 'settings.items.sttContextText', descriptionKey: 'settings.items.sttContextTextDesc', key: 'stt.context_text', type: 'textarea', source: 'server', maxLength: 4000, dependsOn: { key: 'stt.context_mode', value: 'manual' } },
        { labelKey: 'settings.items.sttEnhancePreview', descriptionKey: 'settings.items.sttEnhancePreviewDesc', key: 'sttEnhancePreview', type: 'action', source: 'local' },

        // Recorded, not typed: click the row and press the combination. The
        // stored value is still `Ctrl+M`-style text, so old configs keep working.
        { labelKey: 'settings.items.sttShortcutKey', descriptionKey: 'settings.items.sttShortcutKeyDesc', key: 'stt.shortcut_key', type: 'shortcut', source: 'server' },
        // 全局听写（桌面端，Windows）：同一个快捷键在别的应用里也能用。
        // A per-device switch (it depends on what THIS computer can do), which is
        // why it is local rather than server config: the tablet and the browser
        // have no way to type into another application's window.
        { labelKey: 'settings.items.crossAppVoice', descriptionKey: 'settings.items.crossAppVoiceDesc', key: 'crossAppVoice', type: 'switch', source: 'local' },

        // Microphone processing. Shared with meetings (the echo/noise/gain trio
        // is applied when the device is opened, so a meeting audience hears the
        // result too); the band filter only shapes what the recogniser gets.
        { labelKey: 'settings.items.sttMicEchoCancel', descriptionKey: 'settings.items.sttMicEchoCancelDesc', key: 'stt.mic_echo_cancel', type: 'switch', source: 'server', sectionHeader: 'settings.items.sttMicHeader' },
        { labelKey: 'settings.items.sttMicNoiseSuppress', descriptionKey: 'settings.items.sttMicNoiseSuppressDesc', key: 'stt.mic_noise_suppress', type: 'switch', source: 'server' },
        { labelKey: 'settings.items.sttMicAutoGain', descriptionKey: 'settings.items.sttMicAutoGainDesc', key: 'stt.mic_auto_gain', type: 'switch', source: 'server' },
        { labelKey: 'settings.items.sttMicBandFilter', descriptionKey: 'settings.items.sttMicBandFilterDesc', key: 'stt.mic_band_filter', type: 'switch', source: 'server' },

        // Voice gate. Shared with 听记, which uses the same threshold to decide
        // whether a segment has any speech worth uploading.
        { labelKey: 'settings.items.sttVoiceGate', descriptionKey: 'settings.items.sttVoiceGateDesc', key: 'stt.voice_gate', type: 'switch', source: 'server', sectionHeader: 'settings.items.sttVoiceGateHeader' },
        { labelKey: 'settings.items.sttVoiceGateSensitivity', descriptionKey: 'settings.items.sttVoiceGateSensitivityDesc', key: 'stt.voice_gate_sensitivity', type: 'select', source: 'server', options: [
          { labelKey: 'settings.items.sttVoiceGateConservative', value: 'conservative' },
          { labelKey: 'settings.items.sttVoiceGateStandard', value: 'standard' },
          { labelKey: 'settings.items.sttVoiceGateAggressive', value: 'aggressive' },
        ] },

        // Free-dialog mode. These only matter when the mode is switched on from
        // the chat action bar.
        { labelKey: 'settings.items.sttTriggerWords', descriptionKey: 'settings.items.sttTriggerWordsDesc', key: 'stt.trigger_words', type: 'text', source: 'server', sectionHeader: 'settings.items.sttFreeDialogHeader' },
        { labelKey: 'settings.items.sttSilenceSendSeconds', descriptionKey: 'settings.items.sttSilenceSendSecondsDesc', key: 'stt.silence_send_seconds', type: 'number', source: 'server', min: 0, max: 30, step: 1 },
        { labelKey: 'settings.items.sttIdleExitSeconds', descriptionKey: 'settings.items.sttIdleExitSecondsDesc', key: 'stt.idle_exit_seconds', type: 'number', source: 'server', min: 0, max: 600, step: 10 },
        { labelKey: 'settings.items.sttBargeIn', descriptionKey: 'settings.items.sttBargeInDesc', key: 'stt.barge_in', type: 'select', source: 'server', options: [
          { labelKey: 'settings.items.sttBargeInOff', value: 'off' },
          { labelKey: 'settings.items.sttBargeInAny', value: 'any' },
          { labelKey: 'settings.items.sttBargeInKeyword', value: 'keyword' },
        ] },
        { labelKey: 'settings.items.sttBargeInWords', descriptionKey: 'settings.items.sttBargeInWordsDesc', key: 'stt.barge_in_words', type: 'text', source: 'server', dependsOn: { key: 'stt.barge_in', value: 'keyword' } },
      ],
      requiredFields: ['stt.vllm.base_url', 'stt.vllm.model'],
      hasConnectivityTest: true,
      getTestCategories: (values) => [{ category: 'stt', values }],
      // The recording shortcut is also the OS-level dictation key, so a change
      // has to reach the desktop shell: it is the side that binds it globally.
      afterSave(changedKeys, values) {
        if (!changedKeys.includes('stt.shortcut_key')) return
        try {
          getNative()?.setCrossAppVoiceShortcut?.(String(values?.['stt.shortcut_key'] ?? ''))
        } catch { /* not in app mode */ }
      },
    }},
  ],
  // Fields live in `plugins/live/settings.ts` — see PLUGIN_SETTINGS below.
  meeting: [],
  // 文本嵌入: the shared embedding service, its own page.
  //
  // Deliberately NOT a block inside 会话索引. The knowledge base calls the same
  // endpoint, and a shared service buried inside one consumer's page reads as
  // that consumer's private setting — which is exactly how the old
  // 「向量嵌入（知识库共用）」section was being read. One page owns the
  // endpoint, model, key and chunking; both consumers point here.
  embedding: [
    { type: 'panel', config: {
      panelId: 'embedding',
      commonFields: [
        // ── Service ──
        { labelKey: 'settings.items.embeddingEnabled', descriptionKey: 'settings.items.embeddingEnabledDesc', key: 'rag.vector_enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.embeddingServiceSection' },
        { labelKey: 'settings.items.ragEmbedderStatus', descriptionKey: 'settings.items.ragEmbedderStatusDesc', key: 'rag.status.embedder_healthy', type: 'info', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
        { labelKey: 'settings.items.ragBaseUrl', descriptionKey: 'settings.items.ragBaseUrlDesc', key: 'rag.base_url', type: 'text', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
        { labelKey: 'settings.items.ragModel', descriptionKey: 'settings.items.ragModelDesc', key: 'rag.model', type: 'text', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
        { labelKey: 'settings.items.ragApiKey', descriptionKey: 'settings.items.ragApiKeyDesc', key: 'rag.api_key', type: 'password', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
        // ── Chunking ──
        // Chunk size and overlap decide what gets embedded, and the knowledge
        // base chunks with the same numbers, so they belong with the service
        // rather than with either consumer.
        { labelKey: 'settings.items.ragChunkSize', descriptionKey: 'settings.items.ragChunkSizeDesc', key: 'rag.chunk_size', type: 'number', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true }, sectionHeader: 'settings.items.embeddingChunkSection' },
        { labelKey: 'settings.items.ragChunkOverlap', descriptionKey: 'settings.items.ragChunkOverlapDesc', key: 'rag.chunk_overlap', type: 'number', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
      ],
      requiredFields: ['rag.base_url'],
      hasConnectivityTest: (v) => !!v['rag.base_url'] && !!v['rag.vector_enabled'],
      getTestCategories: (values) => [{ category: 'rag', values }],
    }},
  ],
  // 会话索引: what the CHAT index is doing right now.
  //
  // Only chat counters live here. The knowledge base has its own queue, its own
  // failures and its own progress (shown on the 知识库 page and in its panel),
  // and the embedding endpoint is configured on 文本嵌入. Keeping the three
  // apart is what stops this page from reading as "the whole RAG status".
  rag: [
    { type: 'panel', config: {
      panelId: 'rag',
      commonFields: [
        { labelKey: 'settings.items.ragSearchMode', descriptionKey: 'settings.items.ragSearchModeDesc', key: 'rag.status.mode', type: 'info', source: 'server', sectionHeader: 'settings.items.ragStatusSectionHeader' },
        { labelKey: 'settings.items.ragIndexProgress', descriptionKey: 'settings.items.ragIndexProgressDesc', key: 'rag.status.index_progress', type: 'info', source: 'server' },
        { labelKey: 'settings.items.ragFtsSize', descriptionKey: 'settings.items.ragFtsSizeDesc', key: 'rag.status.fts_size', type: 'info', source: 'server' },
        { labelKey: 'settings.items.ragEmbedProgress', descriptionKey: 'settings.items.ragEmbedProgressDesc', key: 'rag.status.embed_progress', type: 'info', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
        { labelKey: 'settings.items.ragVecSize', descriptionKey: 'settings.items.ragVecSizeDesc', key: 'rag.status.vec_size', type: 'info', source: 'server', disableUnless: { key: 'rag.vector_enabled', value: true } },
      ],
    }},
  ],
  // Knowledge base. `kb.enabled` is deliberately NOT here: it is a Dock feature
  // switch (it stops the indexer and closes the database), so it lives in the
  // feature manager and this page only reports its state. Everything else that
  // is `kb.*` belongs here — those rows used to have no UI at all.
  // Fields live in `plugins/kb/settings.ts` — see PLUGIN_SETTINGS below.
  kb: [],
  notifications: [],
  // Self-improvement renders a whole custom page (it owns an "advanced"
  // section and a save-whole-block flow), so there are no flat rows here —
  // the empty list only registers the category the plugin points at.
  selfimprove: [],
  // Fields live in `plugins/proxy/settings.ts` — see PLUGIN_SETTINGS below.
  portForward: [],
}

// ── Sub-page panel map (data-driven third-level navigation) ────────

/**
 * Maps colon-separated sub-route IDs to their panel config and title i18n key.
 * Used by SettingsCategory.vue and SettingsPage.vue for data-driven sub-page rendering.
 *
 * Convention: sub-route ID = `{parentCategory}:{panelId}`
 * - Parent category contains a navigation action item that emits `navigate` with this ID
 * - SettingsCategory detects the colon and renders a standalone panel (no title)
 * - SettingsPage uses the titleKey for the header bar
 */
export const subPagePanelMap: Record<string, { panelConfig: GroupPanelConfig; titleKey: string }> = {
  'tts:tts_engine': {
    panelConfig: getCategoryPanels('tts_engine')[0],
    titleKey: 'settings.items.ttsEngine',
  },
}

/** Check if a category ID is a sub-page route (present in subPagePanelMap) */
export function isSubPageRoute(categoryId: string): boolean {
  return categoryId in subPagePanelMap
}

/**
 * Field lists contributed by the plugins themselves.
 *
 * Each plugin ships `plugins/<id>/settings.ts` (a default export of
 * `CategoryEntry[]`), and the merge below puts it under that plugin's category.
 * Adding a setting to a feature therefore touches ONE directory.
 *
 * Why a glob here instead of a loader in the plugin runtime: this module is
 * imported by `SettingsCategory.vue`, `SettingsIndex.vue` and the restart dialog,
 * none of which otherwise care about plugins, and the plugin runtime would drag
 * the whole plugin graph (lucide + every panel) into them. `import.meta.glob` is
 * resolved at build time and only records module ids — the modules are the
 * plugins' own field tables, which import nothing but types.
 *
 * The category id defaults to the directory name. A plugin whose category is
 * named differently exports `category` from the same file (browse → files,
 * live → meeting, …) and `plugin.ts` imports that constant for its
 * `settingsCategory`, so the field table and the runtime cannot drift apart.
 *
 * A category listed in BOTH places is a mistake, not a merge: two sources would
 * silently concatenate and the row order would depend on it. The guard below
 * throws at module load so it fails in tests instead of in front of a user.
 */
const PLUGIN_SETTINGS_MODULES = import.meta.glob<{ default?: CategoryEntry[]; category?: string }>(
  '@/plugins/*/settings.ts',
  { eager: true },
)

/** Plugin directory a `settings.ts` path belongs to. */
function pluginSettingsCategoryId(path: string): string | null {
  return path.match(/\/plugins\/([^/]+)\/settings\.ts$/)?.[1] ?? null
}

for (const [path, mod] of Object.entries(PLUGIN_SETTINGS_MODULES)) {
  const pluginId = pluginSettingsCategoryId(path)
  const entries = mod.default
  if (!pluginId || !entries) continue
  const categoryId = mod.category ?? pluginId
  const existing = categoryItems[categoryId]
  if (existing && existing.length > 0) {
    throw new Error(
      `settingsFieldMap: category "${categoryId}" declares fields twice — once in this file and once in plugins/${pluginId}/settings.ts. Keep exactly one source.`,
    )
  }
  categoryItems[categoryId] = entries
}

/** Get sub-page panel config for a colon-separated sub-route ID */
export function getSubPagePanel(categoryId: string): GroupPanelConfig | undefined {
  return subPagePanelMap[categoryId]?.panelConfig
}

/** Get sub-page title i18n key for a colon-separated sub-route ID */
export function getSubPageTitleKey(categoryId: string): string | undefined {
  return subPagePanelMap[categoryId]?.titleKey
}

// ── Helpers ─────────────────────────────────────────────────

/** Build and return the mapping from server config dot-path keys to i18n label keys. */
export function getServerFieldToLabelKey(): Record<string, string> {
  const map: Record<string, string> = {}
  for (const entries of Object.values(categoryItems)) {
    for (const entry of entries) {
      if (entry.type === 'item') {
        if (entry.spec.source === 'server') map[entry.spec.key] = entry.spec.labelKey
      } else {
        const cfg = entry.config
        if (cfg.enableKey && cfg.enableLabelKey) map[cfg.enableKey] = cfg.enableLabelKey
        if (cfg.entrySelector?.source === 'server') map[cfg.entrySelector.key] = cfg.entrySelector.labelKey
        for (const f of cfg.commonFields) {
          if (f.source === 'server') map[f.key] = f.labelKey
        }
        for (const osf of cfg.optionSubFields ?? []) {
          for (const f of osf.fields) {
            if (f.source === 'server') map[f.key] = f.labelKey
          }
        }
      }
    }
  }
  // Switches that moved to the Dock feature manager are no longer settings rows,
  // but they are still server config keys: if one ever lands in a restart
  // dialog's changed_cold_fields, the dialog must name it instead of printing
  // the raw dot-path.
  map['terminal.enabled'] = 'settings.items.terminalEnabled'
  map['mail.enabled'] = 'settings.items.mailEnabled'
  map['forge.enabled'] = 'settings.items.forgeEnabled'
  return map
}

/** Pre-computed singleton — used by useSettingsNavigation to translate field paths. */
export const serverFieldToLabelKey: Record<string, string> = getServerFieldToLabelKey()

/** Check if a category has any panel entries. */
export function categoryHasPanels(categoryId: string): boolean {
  const entries = categoryItems[categoryId]
  return entries?.some(e => e.type === 'panel') ?? false
}

/** Check if a category consists entirely of panel entries (no flat items). */
export function isPanelOnlyCategory(categoryId: string): boolean {
  const entries = categoryItems[categoryId]
  if (!entries || entries.length === 0) return false
  return entries.every(e => e.type === 'panel')
}

/** Get all panel configs for a category. */
export function getCategoryPanels(categoryId: string): GroupPanelConfig[] {
  const entries = categoryItems[categoryId] ?? []
  return entries.filter((e): e is CategoryEntry & { type: 'panel' } => e.type === 'panel').map(e => e.config)
}

/**
 * Voice options per TTS engine.
 * Used by SettingsGroupPanel.vue to dynamically resolve tts.voice select options
 * based on the currently selected tts.engine value (local preview inside panel).
 *
 * Labels are i18n keys — resolved at render time for locale support.
 */
export const engineVoiceOptions: Record<string, { labelKey: string; value: string }[]> = {
  edge: [
    { labelKey: 'settings.items.voiceEdgeXiaoxiao', value: 'zh-CN-XiaoxiaoNeural' },
    { labelKey: 'settings.items.voiceEdgeYunxi', value: 'zh-CN-YunxiNeural' },
    { labelKey: 'settings.items.voiceEdgeYunjian', value: 'zh-CN-YunjianNeural' },
    { labelKey: 'settings.items.voiceEdgeXiaoyi', value: 'zh-CN-XiaoyiNeural' },
    { labelKey: 'settings.items.voiceEdgeXiaochen', value: 'zh-CN-XiaochenNeural' },
    { labelKey: 'settings.items.voiceEdgeXiaohan', value: 'zh-CN-XiaohanNeural' },
    { labelKey: 'settings.items.voiceEdgeXiaomo', value: 'zh-CN-XiaomoNeural' },
    { labelKey: 'settings.items.voiceEdgeXiaorui', value: 'zh-CN-XiaoruiNeural' },
    { labelKey: 'settings.items.voiceEdgeYunyang', value: 'zh-CN-YunyangNeural' },
    { labelKey: 'settings.items.voiceEdgeYunhao', value: 'zh-CN-YunhaoNeural' },
    { labelKey: 'settings.items.voiceEdgeJenny', value: 'en-US-JennyNeural' },
    { labelKey: 'settings.items.voiceEdgeGuy', value: 'en-US-GuyNeural' },
    { labelKey: 'settings.items.voiceEdgeAria', value: 'en-US-AriaNeural' },
    { labelKey: 'settings.items.voiceEdgeDavis', value: 'en-US-DavisNeural' },
  ],
}
