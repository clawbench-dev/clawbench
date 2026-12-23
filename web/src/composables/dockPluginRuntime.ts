import type { Component } from 'vue'
import {
  installDockFeatures,
  installDockTabIds,
  isPermanentDockTab,
  mergeDockOrder,
  type DockFeature,
  type DockTabDescriptor,
  type DockTabId,
  type TabId,
} from './dockTabs'
import type {
  DockBadge,
  DockDeepLink,
  DockPanelHost,
  DockPanelHostExtras,
  DockPlugin,
  DockPluginRuntime,
  DockTabPluginManifest,
} from './dockPluginTypes'
import { appLog } from '@/utils/appLog'

const TAG = 'DockPlugins'

/**
 * The ONE place that knows which dock plugins exist.
 *
 * Every `web/src/plugins/<id>/plugin.ts` is pulled in here at build time by
 * `import.meta.glob`, so adding a plugin never touches this file. The glob is
 * eager (equivalent to the static imports it replaced — the same modules end up
 * in the main bundle), but each plugin's PANEL stays a dynamic `import()`, so
 * no panel code is loaded until its tab is opened.
 *
 * DEFAULT ORDER is not taken from the glob either: every plugin declares its
 * own `order`, and the assembled list is sorted by it (ties broken by id, so the
 * result never depends on the filesystem). That keeps the product decision
 * ("the file manager is first, settings is the exit at the end") inside the
 * plugin that owns the tab, instead of in a second hand-written list that the
 * next plugin has to be added to.
 *
 * The sorted id list is then published back into `dockTabs.ts` via
 * `installDockTabIds`, so every leaf module that only needs "which tabs exist,
 * in what order" keeps working without importing this file.
 */
/**
 * A left-dock plugin: its full manifest is present.
 *
 * Written as the positive shape rather than as `Extract<DockPlugin, …>`: both
 * union arms carry `id: string` (see `DockTabId`), so a discriminant-based
 * `Extract` matches both and narrows nothing. Stating the shape directly is
 * what lets the assembler read manifest fields without casts.
 */
type DockPluginWithManifest = { id: DockTabId } & DockTabPluginManifest & DockPluginRuntime

/** A plugin module as the bundler hands it over. */
export type PluginModuleMap = Record<string, { default?: DockPlugin }>

export interface AssembledPlugins {
  /** Plugin by id; a duplicate id keeps the FIRST module and drops the rest. */
  runtime: Partial<Record<TabId, DockPlugin>>
  /** One descriptor per left-dock id, in plugin-declared `order`. */
  tabs: (DockTabDescriptor & { icon: Component })[]
  /** Left-dock ids in default order — what `installDockTabIds` receives. */
  defaultOrder: readonly DockTabId[]
}

/**
 * Turn the globbed modules into the runtime map + the left-dock manifest.
 *
 * Exported (and pure) so the aggregation rules — duplicate ids, a missing
 * `plugin.ts`, `chat` not being a dock tab — can be tested by calling it with
 * a fake module map. The real call site is the only place that touches the
 * filesystem, so those rules would otherwise be unreachable from a test.
 */
export function assemblePluginModules(modules: PluginModuleMap): AssembledPlugins {
  const runtime: Partial<Record<TabId, DockPlugin>> = {}

  for (const [path, mod] of Object.entries(modules)) {
    const plugin = mod.default
    if (!plugin?.id) {
      appLog.w(TAG, `plugin module ${path} has no default export with an id`)
      continue
    }
    if (runtime[plugin.id]) {
      // A duplicate id would silently shadow a plugin; the id is the stable
      // identity (config key, i18n prefix, deep-link target), so it must be
      // unique. First wins so the outcome does not depend on glob order.
      appLog.w(TAG, `duplicate plugin id "${plugin.id}" in ${path} — ignored`)
      continue
    }
    runtime[plugin.id] = plugin
  }

  // Every left-dock plugin, sorted by the `order` it declares. Sorting here
  // (rather than in each consumer) is what makes the order single-sourced.
  //
  // `chat` is excluded by the type guard: it has no manifest (`order`,
  // description, group, closable) because it is the right-hand pane, not a
  // left-dock entry.
  // `dockTab: false` marks a backend-only feature. It KEEPS its descriptor
  // (the feature manager renders a row from it, and the row is how its switch
  // is reached) but must not appear as a tab — so it is filtered further down,
  // where the left column's own list is built, not here.
  const dockPlugins = (Object.keys(runtime) as TabId[])
    .map((id) => runtime[id])
    .filter(
      (p): p is DockPluginWithManifest =>
        // `chat` is never a dock entry, whatever else it declares; every other
        // plugin qualifies by carrying the manifest's `order`.
        !!p &&
        p.id !== 'chat' &&
        typeof (p as Partial<DockTabPluginManifest>).order === 'number',
    )
    .sort((a, b) => {
      const diff = a.order - b.order
      // Equal numbers must not depend on glob order — pin a tie-break.
      return diff !== 0 ? diff : a.id < b.id ? -1 : a.id > b.id ? 1 : 0
    })

  // The dock-tab id set is the left column's vocabulary: a backend-only feature
  // must not be a valid tab id, or `switchLeftTab` would accept it and then have
  // nothing to render. Its DESCRIPTOR still ships (see `assembled`), because the
  // feature manager draws its switch row from it.
  const dockIds: DockTabId[] = dockPlugins.filter((p) => p.dockTab !== false).map((p) => p.id)

  const tabs: (DockTabDescriptor & { icon: Component })[] = []
  for (const plugin of dockPlugins) {
    const id = plugin.id
    tabs.push({
      id,
      titleKey: plugin.titleKey,
      descriptionKey: plugin.descriptionKey,
      group: plugin.group,
      closable: plugin.closable,
      feature: plugin.feature,
      ...(plugin.keepVisibleWhenDisabled ? { keepVisibleWhenDisabled: true } : {}),
      capability: plugin.capability,
      settingsCategory: plugin.settingsCategory,
      icon: plugin.icon,
      ...(plugin.dockTab === false ? { dockTab: false } : {}),
    })
  }

  return { runtime, tabs, defaultOrder: dockIds }
}

const { runtime: RUNTIME, tabs: assembled, defaultOrder } = assemblePluginModules(
  import.meta.glob<{ default: DockPlugin }>('@/plugins/*/plugin.ts', { eager: true }),
)

// Publish the plugin-declared order to `dockTabs.ts`, which must stay free of
// plugin imports (see its header). `dockTabs.ts` has no way to know the `order`
// numbers by itself, so this is the only writer.
installDockTabIds(defaultOrder)
// Logged once so a mistyped/missing plugin id is visible without a debugger:
// the compiler can no longer check ids (they are plain strings now), and a
// plugin that fails to assemble simply vanishes from this list.
appLog.i(TAG, `installed ${defaultOrder.length} dock tabs: ${defaultOrder.join(', ')}`)

/**
 * Every plugin that owns a left-dock tab, in default order.
 *
 * This is the ONE list the rail, the overflow menu and the order list read, so
 * a backend-only feature (`dockTab: false`) can never be rendered as a tab in
 * one place and missing from another.
 */
export const DOCK_TABS: readonly DockTabDescriptor[] = assembled.filter((t) => !isBackendOnly(t))

/** Manifest + static icon, in default order (left-dock tabs only). */
export const DOCK_TABS_WITH_ICONS: readonly (DockTabDescriptor & { icon: Component })[] = assembled.filter(
  (t) => !isBackendOnly(t),
)

/**
 * Descriptor lookup by id, INCLUDING backend-only features.
 *
 * The feature manager renders one row per descriptor — including the ones with
 * no tab, because that row is the only place their master switch can be
 * reached. `DOCK_TABS` above is what a tab list should use.
 */
export const DOCK_TAB_BY_ID: ReadonlyMap<DockTabId, DockTabDescriptor> = new Map(
  assembled.map((t) => [t.id, t]),
)

/**
 * Plugins that have a master switch and a settings page but NO left-dock tab,
 * in default order.
 *
 * The feature manager appends these after the tabs: they are feature switches
 * like any other (so they belong in 功能编排), but they are not part of `order`
 * — that list only holds tabs.
 */
export const DOCK_BACKEND_ONLY_TABS: readonly DockTabDescriptor[] = assembled.filter(isBackendOnly)

/** True for a plugin that declares no left-dock tab (`dockTab: false`). */
function isBackendOnly(t: DockTabDescriptor): boolean {
  return t.dockTab === false
}

/**
 * Every plugin whose switch writes a server master switch — tabs AND
 * backend-only features alike. The name says "plugins", not "tabs": a feature
 * need not own a left-dock entry to own a switch (WebDAV is the first).
 */
export const DOCK_FEATURE_PLUGINS: readonly DockTabId[] = assembled
  .filter((t) => t.feature)
  .map((t) => t.id)

/**
 * Every server master switch a dock plugin gates on, derived from the plugins.
 *
 * This is what a preset writes when it says "turn every feature on/off", and what
 * `useFeatureFlags` checks before reading the server registry. It used to be a
 * hand-written list in `dockTabs.ts`, which meant a new gated plugin had to be
 * added in two places — the plugin and the list — with a test as the only thing
 * keeping them equal. The plugins are now the only source.
 *
 * Deduplicated and sorted so the list is stable (presets diff it in tests).
 *
 * "Keep visible when off" features are left out: their switch is the same as
 * the tab's visibility, so a preset that turns every feature off must not also
 * hide the tab that explains how to turn it back on (自我提升).
 */
const DECLARED_FEATURES: readonly DockFeature[] = [
  ...new Set(
    assembled
      .filter((t) => !t.keepVisibleWhenDisabled)
      .map((t) => t.feature)
      .filter((f): f is DockFeature => !!f),
  ),
].sort()

// Publish to `dockTabs.ts`, which the preset rules import (see `dockFeatures`).
installDockFeatures(DECLARED_FEATURES)

/** A settings page contributed by a plugin, resolved and in DOCK order. */
export interface DockSettingsPageEntry {
  pluginId: DockTabId
  /** Settings category this page renders (the plugin's `settingsCategory`). */
  categoryId: string
  /** Index group the row hangs under (`dockModules` today). */
  group: string
  icon: Component
  kind: 'flat' | 'group' | 'custom'
  /** Only for `kind: 'custom'`: the page component's lazy loader. */
  component?: () => Promise<unknown>
}

/**
 * Every settings page the plugins contribute, in dock order.
 *
 * This is what lets the settings index and the category dispatcher stop naming
 * plugins: adding a page means declaring `settingsPage` in `plugin.ts`, not
 * editing `SettingsIndex.vue` / `SettingsCategory.vue`.
 *
 * Derived from the REGISTRY, not from the dock list: a backend-only feature
 * (`dockTab: false`) contributes no tab but does contribute a settings page —
 * it is the only place its own settings can live. Reading the dock list here
 * would silently hide WebDAV's page.
 */
export const DOCK_SETTINGS_PAGES: readonly DockSettingsPageEntry[] = (
  // Ordered by the plugin's own `order`, so a backend-only feature lands where
  // its manifest says instead of at the end. `RUNTIME`'s key order is the glob's
  // (filesystem) order — deriving the settings index from it would make the rows
  // reshuffle whenever a file is renamed.
  assembled.sort((a, b) => {
    const oa = (RUNTIME[a.id] as Partial<DockTabPluginManifest> | undefined)?.order ?? 0
    const ob = (RUNTIME[b.id] as Partial<DockTabPluginManifest> | undefined)?.order ?? 0
    return oa !== ob ? oa - ob : a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  })
).flatMap((tab) => {
  const plugin = RUNTIME[tab.id] as DockPluginWithManifest | undefined
  if (!plugin || !plugin.settingsPage) return []
  const page = plugin.settingsPage
  const categoryId = page.categoryId ?? plugin.settingsCategory ?? plugin.id
  return [{ pluginId: tab.id, categoryId, group: page.group, icon: page.icon, kind: page.kind, component: page.component }]
})

/** Every registered plugin id, `chat` included. */
export const DOCK_PLUGIN_IDS: readonly TabId[] = Object.keys(RUNTIME) as TabId[]

/** A deep link together with the plugin that declared it (for diagnostics). */
export interface RegisteredDockDeepLink {
  pluginId: TabId
  link: DockDeepLink
}

/**
 * Every deep link declared by a plugin, in plugin order.
 *
 * The host installs exactly these; nothing else knows the event names.
 */
export function dockDeepLinks(): RegisteredDockDeepLink[] {
  const out: RegisteredDockDeepLink[] = []
  for (const id of DOCK_PLUGIN_IDS) {
    for (const link of RUNTIME[id]?.deeplinks ?? []) out.push({ pluginId: id, link })
  }
  return out
}

/** The plugin that declares `id`, if any. `chat` included. */
export function resolveDockPlugin(id: string): DockPlugin | undefined {
  return RUNTIME[id as TabId]
}

/** Manifest + icon lookup; undefined for unknown ids. */
export function dockTabWithIcon(
  id: string,
): (DockTabDescriptor & { icon: Component }) | undefined {
  return assembled.find((t) => t.id === id)
}

export function resolveDockBadge(id: string): DockBadge | null {
  return resolveDockPlugin(id)?.badge?.() ?? null
}

export function resolveDockTitle(id: string): string | undefined {
  return resolveDockPlugin(id)?.title?.()
}

/** Dynamic icon override (Forge's platform glyph); static icons live on the manifest. */
export function resolveDockIcon(id: string): Component | undefined {
  return resolveDockPlugin(id)?.dynamicIcon?.()
}

/** Static manifest icon. `chat` included — its narrow-dock button uses it. */
export function dockTabIcon(id: string): Component | undefined {
  return resolveDockPlugin(id)?.icon
}

/** Manifest title key, or the plugin's state-dependent key (Forge). */
export function dockTabTitleKey(id: string): string | undefined {
  const plugin = resolveDockPlugin(id)
  return plugin?.dynamicTitleKey?.() ?? plugin?.titleKey
}

/**
 * Settings category id → the dock plugin that owns that page.
 *
 * The manifests already declare the pairing (`settingsCategory`), so this map
 * is derived rather than hand-written: a plugin that adds or renames its
 * settings page cannot leave the settings index behind.
 */
const SETTINGS_CATEGORY_OWNER: ReadonlyMap<string, DockTabId> = new Map(
  assembled
    .filter((tab) => tab.settingsCategory)
    .map((tab) => [tab.settingsCategory as string, tab.id]),
)

/**
 * The ONE i18n key for a feature's name, given its settings category.
 *
 * Settings pages used to carry their own `settings.categories.*` wording, so
 * the same feature read differently in the manager ("项目历史"), the settings
 * index ("Git 历史") and the panel header ("提交列表"). Returning the dock
 * plugin's key makes every surface say exactly the same thing; `undefined`
 * means "not a dock feature", and callers fall back to their own key.
 */
export function dockCategoryTitleKey(categoryId: string): string | undefined {
  const id = SETTINGS_CATEGORY_OWNER.get(categoryId)
  return id ? dockTabTitleKey(id) : undefined
}

/**
 * The dock entry that owns a settings category, or `undefined` for a page that
 * is not a dock feature at all (appearance, providers, the agent settings).
 *
 * Used by the settings home page to apply the SAME visibility rule the left
 * column does: a feature the user hid there must not keep an entry here, or the
 * settings page becomes the back door to an entry they switched off.
 */
export function dockIdForSettingsCategory(categoryId: string): DockTabId | undefined {
  return SETTINGS_CATEGORY_OWNER.get(categoryId)
}

/** True when the plugin is usable now; plugins without a check are usable. */
export function isDockPluginAvailable(id: string): boolean {
  return resolveDockPlugin(id)?.available?.() ?? true
}

/**
 * 这个页签在这台机器上是不是「有自己的另一套界面」。
 *
 * 为 true 时宿主**不把它当页签**：左栏不画它的按钮、也不挂它的面板（面板一挂
 * 就会把「网页盖在页签上」那套又露出来）。入口本身还在——安卓端的「浏览器」
 * 是底部导航里的一个按钮，点它走 {@link runDockOnClick} 打开原生页面。
 *
 * 安卓浏览器是唯一的例子：那边有独立的原生浏览器页面，主界面里的内置浏览器
 * 不该再被看见（用户的原话：永远不再看到内置的那个浏览器）。
 */
export function isExternalDockSurface(id: string): boolean {
  return resolveDockPlugin(id)?.externalSurface?.() === true
}

/** Whether the host should leave the tab when it becomes unavailable. */
export function shouldLeaveUnavailableDockTab(id: string): boolean {
  return resolveDockPlugin(id)?.leaveWhenUnavailable?.() ?? true
}

export function dockUnavailableReasonKey(id: string): string | undefined {
  return resolveDockPlugin(id)?.unavailableReasonKey
}

export function runDockOnEnter(id: string): void {
  resolveDockPlugin(id)?.onEnter?.()
}

export function runDockOnLeave(id: string): void {
  resolveDockPlugin(id)?.onLeave?.()
}

/**
 * Extra work a dock click performs before the host switches tabs.
 *
 * The host owns navigation; the plugin only contributes what "clicking my entry"
 * means beyond that (terminal clears the pending directory request).
 */
export function runDockOnClick(id: string, host: DockPanelHost, extras: DockPanelHostExtras): void {
  resolveDockPlugin(id)?.onClick?.(host, extras)
}

/** Start a plugin's background resource; returns its cleanup, or null. */
export function startDockBackground(id: string): (() => void) | null {
  const start = resolveDockPlugin(id)?.startBackground
  return start ? start() : null
}

export interface DockVisibilityOptions {
  /** Tabs whose server master switch is OFF. */
  featureDisabled?: ReadonlySet<DockTabId>
  /** Tabs the user hid in the manager. */
  hidden?: ReadonlySet<DockTabId>
  /**
   * Tabs whose runtime availability check currently fails (terminal runtime
   * down, no wire for port forwarding, …). One set for every host limitation —
   * App.vue derives it from each plugin's `available()`, so a capability never
   * has a second, differently-named gate here.
   */
  unavailable?: ReadonlySet<DockTabId>
  /** User order (any subset of ids; see mergeDockOrder). */
  order?: readonly DockTabId[]
  /**
   * Orderable entries that are not plugins — the runtime-installed apps
   * (`app:<id>`). They take their slots from `order` exactly like tabs, but
   * carry no manifest: the caller renders them from its own app list.
   */
  extraIds?: readonly string[]
}

const EMPTY_SET: ReadonlySet<DockTabId> = new Set()

function isGated(id: DockTabId, opts: DockVisibilityOptions): boolean {
  return !!opts.unavailable?.has(id) || !!opts.featureDisabled?.has(id)
}

/**
 * Only closable tabs can be hidden. A corrupt/stale `dockHidden` value must not
 * hide a permanent tab (settings in particular would lock the user out of the
 * manager that could fix it).
 */
function isUserHidden(id: DockTabId, hidden: ReadonlySet<DockTabId>): boolean {
  return !isPermanentDockTab(id) && hidden.has(id)
}

/**
 * The left dock's visible entries, in the user's order, with every gate applied.
 *
 * This is the ONE render list: the wide-screen vertical dock, the narrow
 * bottom dock's inline/overflow split and the settings manager all call it, so
 * an entry can never be rendered in one place and missing from another (the
 * original forge bug was exactly that divergence). Runtime apps arrive through
 * `extraIds`: they are orderable like tabs but have no descriptor here.
 *
 * Gates:
 *  - `unavailable` — the host cannot run the feature right now (terminal
 *    runtime down, no wire for port forwarding, …). `live` (会议) is
 *    deliberately NOT gated on capture: a host without a screen can still read
 *    its records, and a voice meeting only needs a microphone.
 *  - `featureDisabled` — the server master switch is off. The tab is the
 *    visible half of a real disable, so it disappears with the background work.
 *  - `hidden` — the user turned the entry off in the manager (closable tabs
 *    only). For feature tabs this is the same switch: the manager shows one
 *    switch per tab, not two.
 */
export function dockTabs(opts: DockVisibilityOptions = {}): DockTabId[] {
  const hidden = opts.hidden ?? EMPTY_SET
  return mergeDockOrder(opts.order, opts.extraIds).filter(
    (id) => !isGated(id, opts) && !isUserHidden(id, hidden),
  )
}
