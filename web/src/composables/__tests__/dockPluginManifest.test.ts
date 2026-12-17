import { describe, expect, it } from 'vitest'
import {
  DOCK_PERMANENT_TAB_IDS,
  dockFeatures,
  dockTabIdsInDefaultOrder,
  isDockTabId,
  isPermanentDockTab,
  type DockFeature,
} from '@/composables/dockTabs'
import {
  DOCK_SETTINGS_PAGES,
  DOCK_TABS,
  DOCK_TABS_WITH_ICONS,
  DOCK_TAB_BY_ID,
  assemblePluginModules,
  resolveDockPlugin,
} from '@/composables/dockPluginRuntime'
import { dockPresetPlan } from '@/composables/useDockPlugins'
import { categoryItems } from '@/components/settings/settingsFieldMap'
import { readWebFile, writeWebFile } from '@/testUtils/readWebFile'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * Guard rails for the plugin manifest.
 *
 * Adding a plugin is now "drop a directory with a plugin.ts in it" — the id comes
 * from the directory name and the default position from the plugin's own `order`.
 * Every remaining requirement is a silent no-op when forgotten — a tab that never
 * renders, a tooltip that shows a raw key, a switch that writes a key nobody
 * reads — so each one is pinned here instead of being caught by a user.
 */

/** Every `plugin.ts` the bundler would pick up, keyed by its directory name. */
const PLUGIN_MODULES = import.meta.glob<{ default: { id?: string } }>('@/plugins/*/plugin.ts', {
  eager: true,
})

const PLUGIN_DIRS = Object.keys(PLUGIN_MODULES)
  .map((path) => path.match(/\/plugins\/([^/]+)\/plugin\.ts$/)?.[1])
  .filter((id): id is string => !!id)
  .sort()

/** The manifest fields this file derives lists from. */
interface ManifestFields {
  id?: string
  order?: number
  dockTab?: boolean
  feature?: string
  keepVisibleWhenDisabled?: boolean
}

/** One `plugin.ts` module, with its directory name — the manifest as declared. */
interface ManifestEntry {
  dir: string
  plugin: ManifestFields
}

/**
 * Every manifest that carries a dock manifest (`order`), in the plugin-declared
 * order the runtime uses: `order` ascending, ties broken by id.
 *
 * Derived straight from the glob, NOT from what `dockTabs.ts` was told. Reading
 * the installed lists back would make the assertions below restate their own
 * input (`dockPluginRuntime` installs the very ids it derived), so a broken
 * derivation would still be green.
 */
function pluginFeature(id: string | undefined): string | undefined {
  return manifestEntries().find((e) => e.dir === id)?.plugin.feature
}

function manifestEntries(): ManifestEntry[] {
  return Object.entries(PLUGIN_MODULES)
    .map(([path, mod]) => ({
      dir: path.match(/\/plugins\/([^/]+)\/plugin\.ts$/)?.[1] ?? '',
      plugin: (mod?.default ?? {}) as ManifestFields,
    }))
    .filter((e) => !!e.dir && !!e.plugin.id && typeof e.plugin.order === 'number')
    .sort((a, b) => {
      const diff = (a.plugin.order as number) - (b.plugin.order as number)
      return diff !== 0 ? diff : a.dir < b.dir ? -1 : a.dir > b.dir ? 1 : 0
    })
}

/**
 * The dock ids and master switches the manifests declare, in registry order.
 *
 * `chat` is the right-hand pane, not a left-dock entry; `dockTab: false` marks a
 * backend-only feature (webdav) that keeps its switch but owns no tab.
 */
function registryFromManifests(): { tabIds: string[]; features: string[] } {
  const entries = manifestEntries()
  return {
    tabIds: entries
      .filter((e) => e.dir !== 'chat' && e.plugin.dockTab !== false)
      .map((e) => e.dir),
    // Keep-visible switches are excluded on purpose: they are the tab's own
    // visibility switch, so a preset must not include them (it would hide the
    // panel that explains how to turn the feature back on).
    features: entries
      .filter((e) => !e.plugin.keepVisibleWhenDisabled)
      .map((e) => e.plugin.feature)
      .filter((f): f is string => !!f),
  }
}

/**
 * The server-side plugin registry, snapshotted from Go.
 *
 * Written by `internal/plugin/all/registry_snapshot_test.go` (which fails when
 * the file is stale), read here so a `feature` key can be checked against the
 * real registry instead of against a second hand-written list. This is the
 * cross-language half: the switch keys are plain strings on both sides, and
 * nothing but this file connects them.
 */
const SERVER_REGISTRY = JSON.parse(readWebFile('src/testUtils/pluginSections.json')) as {
  plugins: { id: string; section: string }[]
}

function resolveKey(messages: unknown, key: string): unknown {
  return key
    .split('.')
    .reduce<unknown>(
      (acc, part) => (acc && typeof acc === 'object' ? (acc as Record<string, unknown>)[part] : undefined),
      messages,
    )
}

describe('plugin modules and dock order', () => {
  it('has one plugin.ts per directory, and the directory name is the plugin id', () => {
    expect(PLUGIN_DIRS.length).toBeGreaterThan(0)
    for (const dir of PLUGIN_DIRS) {
      const plugin = Object.entries(PLUGIN_MODULES).find(([path]) => path.includes(`/plugins/${dir}/`))
      expect(plugin?.[1].default?.id, `${dir}/plugin.ts declares a different id`).toBe(dir)
    }
  })

  it('registers every plugin directory as a dock tab, and nothing else', () => {
    // `chat` is the right-pane surface: it shares the runtime contract but is
    // deliberately not a left-dock entry. A plugin that declares `dockTab: false`
    // is a backend-only feature (webdav): it still has a manifest and a switch,
    // but nothing to render in the left column. Everything else must be
    // registered — a module whose `order` is missing would drop out silently.
    const dockPluginIds = PLUGIN_DIRS.filter((id) => id !== 'chat').filter((id) => {
      const mod = Object.entries(PLUGIN_MODULES).find(([path]) => path.includes(`/plugins/${id}/`))?.[1]
      return (mod?.default as { dockTab?: boolean } | undefined)?.dockTab !== false
    })
    expect([...dockTabIdsInDefaultOrder()].sort()).toEqual([...dockPluginIds].sort())
  })

  it('has a plugin module for every registered dock id', () => {
    // The reverse direction: an id without a module would be dropped from the
    // render list, leaving a hole in the dock with no error anywhere.
    for (const id of dockTabIdsInDefaultOrder()) {
      expect(resolveDockPlugin(id), `no plugin.ts for "${id}"`).toBeDefined()
    }
  })

  it('declares a distinct, positive `order` for every dock plugin', () => {
    // Order is now the ONLY thing that decides where a tab lands; two plugins
    // sharing a number would fall back to the id tie-break, which is stable but
    // not what either plugin asked for.
    const seen = new Map<number, string>()
    for (const id of dockTabIdsInDefaultOrder()) {
      const order = resolveDockPlugin(id)?.order
      expect(typeof order, `${id} declares no order`).toBe('number')
      expect(order as number, `${id} order is not positive`).toBeGreaterThan(0)
      const clash = seen.get(order as number)
      expect(clash, `${id} and ${clash} share order ${order}`).toBeUndefined()
      seen.set(order as number, id)
    }
  })

  it('assembles the manifest in the plugin-declared order', () => {
    const expected = [...dockTabIdsInDefaultOrder()]
    expect(DOCK_TABS.map((t) => t.id)).toEqual(expected)
    expect(DOCK_TABS_WITH_ICONS.map((t) => t.id)).toEqual(expected)
    for (const tab of DOCK_TABS_WITH_ICONS) {
      expect(tab.icon, `${tab.id} has no icon`).toBeTruthy()
    }
    // And that order really is ascending by the declared numbers.
    const numbers = DOCK_TABS.map((t) => resolveDockPlugin(t.id)?.order as number)
    expect([...numbers].sort((a, b) => a - b)).toEqual(numbers)
  })

  it('rejects unknown ids through the type guard', () => {
    expect(isDockTabId('chat')).toBe(false)
    expect(isDockTabId('not-a-tab')).toBe(false)
    for (const id of dockTabIdsInDefaultOrder()) expect(isDockTabId(id)).toBe(true)
  })

  it('keeps the import-free permanent list in sync with the manifests', () => {
    // `DOCK_PERMANENT_TAB_IDS` exists so `useDockPlugins` (reached from
    // FileHeader) never imports the plugin graph. The manifests are the display
    // source of truth; this pins the two together.
    const notClosable = DOCK_TABS.filter((t) => !t.closable).map((t) => t.id)
    expect([...DOCK_PERMANENT_TAB_IDS].sort()).toEqual([...notClosable].sort())
    for (const id of DOCK_PERMANENT_TAB_IDS) expect(isPermanentDockTab(id)).toBe(true)
    expect(isPermanentDockTab('mail')).toBe(false)
  })
})

describe('assemblePluginModules', () => {
  /** A minimal valid left-dock manifest for `id`. */
  function plugin(id: string, extra: Record<string, unknown> = {}) {
    return {
      id,
      order: 10,
      titleKey: 'nav.mail',
      descriptionKey: 'settings.dockPlugins.desc.mail',
      group: 'personal' as const,
      closable: true,
      icon: { name: id },
      ...extra,
    }
  }

  it('keeps the FIRST module when two declare the same id', () => {
    // The id is the plugin's stable identity (config key, i18n prefix,
    // deep-link target), so a duplicate must not depend on glob order.
    const { runtime, tabs } = assemblePluginModules({
      'a/mail.ts': { default: plugin('mail', { titleKey: 'first' }) },
      'b/mail.ts': { default: plugin('mail', { titleKey: 'second' }) },
    })
    expect((runtime.mail as { titleKey?: string }).titleKey).toBe('first')
    expect(tabs.filter((t) => t.id === 'mail')).toHaveLength(1)
  })

  it('drops a module with no default export instead of throwing', () => {
    const { runtime } = assemblePluginModules({
      'a/mail.ts': {},
      'b/kb.ts': { default: plugin('kb') },
    })
    expect(runtime.mail).toBeUndefined()
    expect(runtime.kb).toBeDefined()
  })

  it('emits no descriptor for a module without a manifest order', () => {
    // `order` is what marks a module as a dock entry; the guard test in this
    // file catches it, and the assembly must still not produce a nameless
    // button if one slips through.
    const { tabs } = assemblePluginModules({
      'a/mail.ts': { default: plugin('mail', { order: undefined }) },
      'b/kb.ts': { default: plugin('kb') },
    })
    expect(tabs.map((t) => t.id)).toEqual(['kb'])
  })

  it('sorts descriptors by the declared order, not by glob order', () => {
    const { tabs } = assemblePluginModules({
      'a/mail.ts': { default: plugin('mail', { order: 30 }) },
      'b/kb.ts': { default: plugin('kb', { order: 10 }) },
      'c/tasks.ts': { default: plugin('tasks', { order: 20 }) },
    })
    expect(tabs.map((t) => t.id)).toEqual(['kb', 'tasks', 'mail'])
  })

  it('breaks an order tie by id so the result never depends on glob order', () => {
    const { tabs } = assemblePluginModules({
      'a/tasks.ts': { default: plugin('tasks', { order: 10 }) },
      'b/kb.ts': { default: plugin('kb', { order: 10 }) },
    })
    expect(tabs.map((t) => t.id)).toEqual(['kb', 'tasks'])
  })

  it('never turns chat into a left-dock tab', () => {
    const { runtime, tabs } = assemblePluginModules({
      'a/chat.ts': { default: plugin('chat', { titleKey: 'nav.chat', icon: { name: 'chat' } }) },
    })
    expect(runtime.chat).toBeDefined()
    expect(tabs).toHaveLength(0)
  })
})

describe('localisation', () => {
  it('resolves every title and description in both locales, non-empty', () => {
    for (const [locale, messages] of Object.entries({ en, zh })) {
      for (const tab of DOCK_TABS) {
        for (const key of [tab.titleKey, tab.descriptionKey]) {
          const value = resolveKey(messages, key)
          expect(typeof value, `${key} missing in ${locale}`).toBe('string')
          expect(value, `${key} is empty in ${locale}`).not.toBe('')
        }
      }
    }
  })

  it('keeps every plugin\'s copy in its own directory, not the global tables', () => {
    // A new plugin must not need an edit to `i18n/locales/*.ts`: its description
    // (and its "this host cannot run it" reason) come from
    // `plugins/<id>/i18n.ts`. The merge is what makes them addressable under
    // `settings.dockPlugins.*`, so assert the value ARRIVES and that the base
    // literal alone does not already carry it.
    const pluginWithCopy = PLUGIN_DIRS.filter((id) => id !== 'chat')
    for (const id of pluginWithCopy) {
      expect(zh.settings.dockPlugins.desc[id], `zh desc for ${id}`).toBeTruthy()
      expect(en.settings.dockPlugins.desc[id], `en desc for ${id}`).toBeTruthy()
    }
    for (const reason of Object.keys(zh.settings.dockPlugins.unavailable)) {
      expect(en.settings.dockPlugins.unavailable[reason as keyof typeof en.settings.dockPlugins.unavailable], `en unavailable for ${reason}`).toBeTruthy()
    }
  })

  it('resolves every unavailable-reason key in both locales', () => {
    for (const tab of DOCK_TABS) {
      const plugin = resolveDockPlugin(tab.id)
      const key = plugin?.unavailableReasonKey
      if (!key) continue
      for (const [locale, messages] of Object.entries({ en, zh })) {
        const value = resolveKey(messages, key)
        expect(typeof value, `${tab.id}: ${key} missing in ${locale}`).toBe('string')
        expect(value, `${tab.id}: ${key} is empty in ${locale}`).not.toBe('')
      }
    }
  })
})

describe('feature switches', () => {
  it('gates only on switches the server registry knows', () => {
    // A typo'd switch key reads as "on" forever (the reader falls back to the
    // default), so the tab would never disappear when the server feature is off.
    //
    // The local half (the key is one a manifest declares) is not enough, because
    // both sides of that comparison come from the same glob. The load-bearing
    // check is the cross-language one below it: `forge.enabled` is a plain
    // string, and the server only knows it if a registered plugin declares the
    // section `forge`.
    for (const tab of DOCK_TABS) {
      if (!tab.feature) continue
      // A keep-visible tab is deliberately not in dockFeatures() (see the
      // exposure test below), so its switch is checked against the manifests
      // instead; the cross-language check after this loop still applies to it.
      const declared = pluginFeature(tab.id)
      expect(
        tab.keepVisibleWhenDisabled ? [tab.feature] : dockFeatures(),
        `${tab.id} gates on unknown feature "${tab.feature}"`,
      ).toContain(tab.feature)
      expect(declared, `${tab.id} gates on a feature its manifest does not declare`).toBe(tab.feature)
    }

    expect(SERVER_REGISTRY.plugins.length, 'the Go snapshot is empty').toBeGreaterThan(0)
    const sections = new Set(
      SERVER_REGISTRY.plugins.map((p) => p.section).filter((section) => !!section),
    )
    for (const entry of manifestEntries()) {
      const feature = entry.plugin.feature
      if (!feature) continue
      // The contract on both sides: `feature` is `<server config section>.enabled`
      // — see 05-pitfalls.md. The server answers that switch only because a plugin
      // declared the section (plugins.IsFeatureSwitchPath), and the plugin that
      // owns a tab names the section after itself.
      expect(feature, `${entry.dir}: "${feature}" is not <id>.enabled`).toMatch(/^[a-z0-9_]+\.enabled$/)
      const prefix = feature.slice(0, -'.enabled'.length)
      // The owning server plugin is found by its config section; a plugin's
      // registry id may differ (selfimprove / self_improve).
      const owner = SERVER_REGISTRY.plugins.find((p) => p.section === prefix)
      expect(owner, `${entry.dir}: feature "${feature}" gates on a section no server plugin declares`).toBeTruthy()
      if (entry.dir !== prefix) {
        expect(owner?.id ?? prefix, `${entry.dir}: feature "${feature}" belongs to another plugin`).toBe(entry.dir)
      }
    }
  })

  it('derives the server-switch tabs from the manifests', () => {
    // This used to be a hand-written six-element set. It was already a
    // description of the manifests rather than a rule, and it drifted the moment
    // webdav declared a switch with no tab — with no failure anywhere. Derived
    // now, so the only way to change it is to change a manifest.
    const switchedTabs = manifestEntries()
      .filter((e) => e.dir !== 'chat' && e.plugin.dockTab !== false && !!e.plugin.feature)
      .map((e) => e.dir)
    // Vacuity guard: an empty manifest set would make the equality below pass
    // for the wrong reason.
    expect(switchedTabs.length).toBeGreaterThan(0)
    expect(DOCK_TABS.filter((t) => t.feature).map((t) => t.id)).toEqual(switchedTabs)
    // And a backend-only plugin's switch is NOT a tab gate — it has no tab.
    for (const entry of manifestEntries()) {
      if (entry.plugin.dockTab !== false) continue
      expect(DOCK_TABS.map((t) => t.id)).not.toContain(entry.dir)
    }
  })

  it('exposes exactly the switches the manifests declare', () => {
    // `dockFeatures()` is what the preset rules (a leaf module) read to switch
    // everything off without importing the plugin graph. It is derived from the
    // manifests, so this pins the derivation — a plugin whose `feature` never
    // reaches the list would be one a preset cannot turn off.
    // Derived from EVERY manifest, not just the dock tabs: a backend-only plugin
    // (webdav) declares a switch without owning a tab, and a preset must still
    // be able to turn it off.
    const declared = Object.values(PLUGIN_MODULES)
      .map((mod) => mod.default as { feature?: DockFeature; keepVisibleWhenDisabled?: boolean })
      .filter((p) => !!p.feature)
    // A keep-visible switch is the tab's own visibility switch, so presets do
    // not turn it off (a preset must not hide the panel that explains it).
    const presetDriven = declared.filter((p) => !p.keepVisibleWhenDisabled).map((p) => p.feature as DockFeature)
    expect([...dockFeatures()].sort()).toEqual([...new Set(presetDriven)].sort())
    // Vacuity: the excluded ones must be excluded on purpose, not by a typo.
    expect(declared.filter((p) => p.keepVisibleWhenDisabled).map((p) => p.feature)).toEqual(['self_improve.enabled'])
    // …and the tab that carries it must still be in the tab list.
    expect(DOCK_TABS.map((t) => t.id)).toContain('selfimprove')
  })
})

describe('presets', () => {
  it('expands every preset to the complete tab set', () => {
    // A hand-written preset that forgets an id leaves the tab in a strange
    // position (or hidden) after applying it. Each preset's order must be a
    // permutation of the registry's ids, and its hidden set must be drawn from it.
    const all = [...dockTabIdsInDefaultOrder()].sort()
    // Without this the permutation check below would pass vacuously if the
    // registry were empty (the exact failure mode of a pre-install snapshot).
    expect(all.length).toBeGreaterThan(0)
    for (const name of ['developer', 'standard', 'minimal'] as const) {
      const plan = dockPresetPlan(name)
      expect([...plan.order].sort(), `${name}.order is not the full set`).toEqual(all)
      for (const id of plan.hidden) {
        expect(dockTabIdsInDefaultOrder(), `${name}.hidden has unknown "${id}"`).toContain(id)
      }
      for (const change of plan.features) {
        expect(dockFeatures(), `${name} writes unknown feature "${change.key}"`).toContain(
          change.key,
        )
      }
    }
  })

  it('turns WebDAV on in the developer preset', () => {
    // The 开发 profile promises "every server switch on"; WebDAV is the one
    // backend-only feature whose server default used to be off, so it is the
    // switch that silently disagreed with the card. Pin it: the card must write
    // `webdav.enabled: true` like every other switch.
    const plan = dockPresetPlan('developer')
    const webdav = plan.features.find((f) => f.key === 'webdav.enabled')
    expect(webdav, 'developer preset must write webdav.enabled').toBeTruthy()
    expect(webdav?.value).toBe(true)
  })
})

describe('settings pages', () => {
  it('declares a page for every plugin that owns a settings category', () => {
    // The manager renders a gear for every `settingsCategory`; without a
    // `settingsPage` the category exists in the field map but never appears on
    // the settings index, so the gear would lead nowhere.
    for (const tab of DOCK_TABS) {
      const plugin = resolveDockPlugin(tab.id)
      if (!plugin || plugin.id === 'chat') continue
      if (!tab.settingsCategory) continue
      expect(plugin.settingsPage, `${tab.id} has a category but no settingsPage`).toBeDefined()
      expect(plugin.settingsPage?.group).toBe('dockModules')
      expect(plugin.settingsPage?.icon, `${tab.id} settings row has no icon`).toBeTruthy()
    }
  })

  it('points every declared page at a real settings category', () => {
    for (const page of DOCK_SETTINGS_PAGES) {
      expect(
        categoryItems[page.categoryId],
        `${page.pluginId} → "${page.categoryId}" is not a settings category`,
      ).toBeTruthy()
    }
  })

  it('gives every custom page a lazy component', () => {
    for (const page of DOCK_SETTINGS_PAGES) {
      if (page.kind !== 'custom') continue
      expect(page.component, `${page.categoryId} is custom but has no loader`).toBeTypeOf('function')
    }
  })

  it('uses the plugin\'s settings category as the page id', () => {
    // One id, two consumers: the manager's gear (settingsCategory) and the
    // settings index row (settingsPage). A divergence would make the gear land
    // on a category that has no row.
    for (const page of DOCK_SETTINGS_PAGES) {
      const tab = DOCK_TAB_BY_ID.get(page.pluginId)
      expect(page.categoryId).toBe(tab?.settingsCategory ?? page.pluginId)
    }
  })
})

describe('plugin manifest runtime contract', () => {
  it('answers "available" with a boolean and does not throw', () => {
    for (const [path, mod] of Object.entries(PLUGIN_MODULES)) {
      const available = (mod.default as { available?: () => unknown }).available
      if (!available) continue
      let verdict: unknown
      expect(() => { verdict = available() }, `${path}.available() threw`).not.toThrow()
      expect(typeof verdict, `${path}.available() must return a boolean`).toBe('boolean')
    }
  })

  it('declares a settingsCategory that exists in the settings field map', () => {
    for (const [path, mod] of Object.entries(PLUGIN_MODULES)) {
      const category = (mod.default as { settingsCategory?: string }).settingsCategory
      if (!category) continue
      expect(
        Object.prototype.hasOwnProperty.call(categoryItems, category),
        `${path} points at settings category "${category}", which does not exist`,
      ).toBe(true)
    }
  })

  it('gives every closable tab a description and a group for the plugin manager', () => {
    const groups = new Set<string>()
    for (const [path, mod] of Object.entries(PLUGIN_MODULES)) {
      const m = mod.default as { id?: string; closable?: boolean; descriptionKey?: string; group?: string }
      if (m.group) groups.add(m.group)
      if (m.closable === false || m.id === 'chat') continue
      expect(m.descriptionKey, `${path} is closable but has no description`).toBeTruthy()
      expect(m.group, `${path} is closable but declares no group`).toBeTruthy()
    }
    expect(groups.size, 'the manager groups rows by this value').toBeGreaterThan(1)
  })

  it('declares one icon for a dock tab and its settings row', () => {
    for (const [path, mod] of Object.entries(PLUGIN_MODULES)) {
      const m = mod.default as { icon?: unknown; settingsPage?: { icon?: unknown } }
      if (!m.settingsPage?.icon) continue
      expect(
        m.settingsPage.icon,
        `${path}: 设置页图标与左侧栏 tab 图标不一致（应同为一个 lucide 图标）`,
      ).toBe(m.icon)
    }
  })
})

describe('dockTabs.ts stays import-free', () => {
  it('has no runtime import', () => {
    // A batch of component tests mock `lucide-vue-next` with only the handful of
    // icons they use; pulling icons (or any module) in here makes those tests
    // throw at module load. `useWideScreenLayout` depends on this file and is
    // reached from many components, so the constraint is load-bearing.
    const src = readWebFile('src/composables/dockTabs.ts')
    const imports = src.match(/^\s*import\s/gm) ?? []
    expect(imports, 'dockTabs.ts must not import anything').toHaveLength(0)
    expect(src).not.toMatch(/\bimport\.meta\b/)
  })
})

describe('test registry helper', () => {
  /**
   * Render `testUtils/dockRegistryIds.ts` from the manifests.
   *
   * It stays a plain literal file (rather than a glob evaluated in
   * `test-setup.ts`) because the setup file runs before a spec's `vi.mock`
   * factories resolve: pulling the plugin graph in there evaluates modules the
   * spec is about to mock, which fails at load with "Cannot access 'X' before
   * initialization". Plain data has no such ordering problem.
   *
   * What changed is that nobody edits it any more: the list is generated from
   * the same manifests the app reads, and this spec fails when the checked-in
   * copy no longer matches. Adding a plugin is again "add a directory" — the
   * only difference is one regeneration command.
   */
  function renderRegistryFile(): string {
    const { tabIds, features } = registryFromManifests()
    const listed = (items: string[]) => items.map((item) => `  '${item}',`).join('\n')
    return [
      '// Code generated from the plugin manifests. DO NOT EDIT.',
      '//',
      '// Regenerate (from the repo root) after adding, removing or reordering a',
      '// plugin:',
      '//',
      '//   UPDATE_DOCK_REGISTRY=1 npx vitest run web/src/composables/__tests__/dockPluginManifest.test.ts',
      '//',
      '// WHY A CHECKED-IN LIST AT ALL: `test-setup.ts` imports this module, and it',
      '// runs before any spec\'s `vi.mock` factories resolve. Globbing the plugin',
      '// modules there would evaluate the plugin graph too early and break specs',
      '// that mock something a plugin imports (`useWideScreenLayout`, the store, …)',
      '// with "Cannot access \'X\' before initialization". Plain data has no such',
      '// ordering problem.',
      '//',
      '// WHY IT CANNOT DRIFT: `dockPluginManifest.test.ts` ("test registry helper")',
      '// re-derives both lists from the manifests and fails when this file differs,',
      '// in either direction. Only `web/src/test-setup.ts` should import it.',
      'export const TEST_DOCK_TAB_IDS: readonly string[] = [',
      listed(tabIds),
      ']',
      '',
      '/**',
      ' * The server master switches the plugins declare.',
      ' *',
      ' * Needed by tests that APPLY a preset: a preset writes exactly this list, so',
      ' * an empty one makes "turn every feature off" a no-op that still passes a',
      ' * shallow assertion. Includes backend-only plugins (webdav) that own no tab.',
      ' */',
      'export const TEST_DOCK_FEATURES: readonly string[] = [',
      listed(features),
      ']',
      '',
    ].join('\n')
  }

  it('is generated from the manifests, and up to date', () => {
    const rendered = renderRegistryFile()
    if (process.env.UPDATE_DOCK_REGISTRY) {
      writeWebFile('src/testUtils/dockRegistryIds.ts', rendered)
      return
    }
    const checkedIn = readWebFile('src/testUtils/dockRegistryIds.ts')
    expect(
      checkedIn.replace(/\r\n/g, '\n'),
      'testUtils/dockRegistryIds.ts is stale — regenerate with ' +
        'UPDATE_DOCK_REGISTRY=1 npx vitest run web/src/composables/__tests__/dockPluginManifest.test.ts',
    ).toBe(rendered)
  })

  it('lists exactly the plugin-declared ids and switches', async () => {
    // The generated file is what test-setup installs, so it must also agree with
    // the real runtime's order (a sorted-comparison-only check would hide a
    // reordered tab).
    const { TEST_DOCK_TAB_IDS, TEST_DOCK_FEATURES } = await import('@/testUtils/dockRegistryIds')
    expect([...TEST_DOCK_TAB_IDS]).toEqual([...dockTabIdsInDefaultOrder()])
    expect([...TEST_DOCK_FEATURES].sort()).toEqual([...dockFeatures()].sort())
  })
})
