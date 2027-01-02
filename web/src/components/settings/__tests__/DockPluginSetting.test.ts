import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent } from 'vue'
import DockPluginSetting from '@/components/settings/DockPluginSetting.vue'
import { DOCK_BACKEND_ONLY_TABS, DOCK_TABS } from '@/composables/dockPluginRuntime'
import {
  _resetDockPluginsForTest,
  isDockTabHidden,
  setDockTabVisible,
  useDockPlugins,
} from '@/composables/useDockPlugins'
import * as settingsMod from '@/composables/useSettingsConfig'
import { isDockPluginAvailable } from '@/composables/dockPluginRuntime'
import { syncFeatureConfig, syncServerFeatures } from '@/composables/useFeatureFlags'
import { useTerminalStatus } from '@/composables/useTerminalStatus'
import { categoryItems } from '@/components/settings/settingsFieldMap'
import zh from '@/i18n/locales/zh'

// The real component manipulates DOM/Sortable; the row assertions only need
// the slot rendered. Reorder persistence is covered in useDockPlugins.test.ts.
vi.mock('vue-draggable-plus', () => ({
  VueDraggable: defineComponent({
    name: 'VueDraggable',
    props: ['modelValue', 'handle'],
    emits: ['update:modelValue', 'end'],
    template: `<div class="vdp-stub"><slot /></div>`,
  }),
}))

// The manager reads the server switches and writes them back. Mock the config
// module so the test owns both directions (and can make a write fail).
vi.mock('@/composables/useSettingsConfig', async () => {
  const { ref } = await import('vue')
  const { syncFeatureConfig } = await import('@/composables/useFeatureFlags')
  const serverConfig = ref<Record<string, unknown>>({})
  const setServerValue = vi.fn(async (path: string, value: unknown) => {
    const [section, key] = path.split('.')
    const group = (serverConfig.value[section] ??= {}) as Record<string, unknown>
    group[key] = value
    // The real implementation reloads the config after a PATCH, and loadConfig
    // pushes BOTH snapshots into the readers: the config snapshot AND the
    // feature registry (`/api/features`), which is the authority for the master
    // switches (see useFeatureFlags).
    syncFeatureConfig(serverConfig.value)
    syncServerFeatures(featureRowsFromConfig(serverConfig.value))
    return { needsRestart: false, changedColdFields: [], warnings: [] }
  })
  const patchConfig = vi.fn(async () => ({
    needsRestart: false,
    changedColdFields: [],
    warnings: [],
  }))
  function getServerValueWithDefault(path: string): unknown {
    const [section, key] = path.split('.')
    const group = serverConfig.value[section] as Record<string, unknown> | undefined
    const value = group?.[key]
    return value === undefined ? true : value
  }
  return {
    serverConfig,
    useSettingsConfig: () => ({
      serverConfig,
      localConfig: {},
      getServerValueWithDefault,
      setServerValue,
      patchConfig,
    }),
    __mocks: { serverConfig, setServerValue, patchConfig, getServerValueWithDefault },
  }
})

// The manager only asks two questions of the runtime (is this usable here, and
// why not), but it also needs the real manifest to render its rows — so keep
// the module's own exports and override just those two predicates.
vi.mock('@/composables/dockPluginRuntime', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/dockPluginRuntime')>()
  return {
    ...actual,
    isDockPluginAvailable: vi.fn(() => true),
    dockUnavailableReasonKey: vi.fn((id: string) =>
      id === 'terminal' ? 'settings.dockPlugins.unavailable.terminal' : undefined,
    ),
  }
})

// A real confirmation dialog would wait forever with no DialogOverlay mounted.
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: confirmMock }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

const confirmMock = vi.hoisted(() => vi.fn())
const toastShow = vi.hoisted(() => vi.fn())

const mocks = (settingsMod as unknown as {
  __mocks: {
    serverConfig: { value: Record<string, unknown> }
    setServerValue: ReturnType<typeof vi.fn>
    patchConfig: ReturnType<typeof vi.fn>
  }
}).__mocks

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh },
})

function mountSetting() {
  return mount(DockPluginSetting, {
    global: {
      plugins: [i18n],
      stubs: {
        SettingsCard: { template: '<section><slot /></section>' },
      },
    },
  })
}

function row(wrapper: ReturnType<typeof mountSetting>, id: string) {
  return wrapper.find(`[data-dock-plugin="${id}"]`)
}

/**
 * Seed the server config. The manager reads switches through
 * `useFeatureFlags`, which keeps a snapshot pushed by `loadConfig`, so the test
 * has to push it too.
 */
/** Build `/api/features` rows for every registered master switch. */
function featureRowsFromConfig(cfg: Record<string, unknown>) {
  return ['forge', 'mail', 'terminal', 'kb', 'tasks', 'share'].map((id) => {
    const section = cfg[id] as { enabled?: unknown } | undefined
    const enabled = section?.enabled === undefined ? true : section.enabled === true
    return { id, enabled, available: true, reason: enabled ? '' : 'disabled', defaultOn: true }
  })
}

function setServerConfig(cfg: Record<string, unknown>) {
  mocks.serverConfig.value = cfg
  syncFeatureConfig(cfg)
  syncServerFeatures(featureRowsFromConfig(cfg))
}

describe('DockPluginSetting', () => {
  beforeEach(() => {
    localStorage.clear()
    _resetDockPluginsForTest()
    setServerConfig({})
    mocks.setServerValue.mockClear()
    mocks.patchConfig.mockClear()
    confirmMock.mockReset()
    confirmMock.mockResolvedValue(true)
    toastShow.mockReset()
  })

  it('renders the three presets and a row for every feature, tabs and backend-only alike', () => {
    const wrapper = mountSetting()
    expect(wrapper.findAll('.preset-card')).toHaveLength(3)
    // Left-dock tabs + the features without one (WebDAV, PDF translation and
    // the app center since it lost its tab). All are features, so all get a
    // row.
    for (const tab of [...DOCK_TABS, ...DOCK_BACKEND_ONLY_TABS]) {
      expect(row(wrapper, tab.id).exists(), `${tab.id} row missing`).toBe(true)
    }
    expect(DOCK_TABS).toHaveLength(18)
    // 应用中心 has no tab any more: its settings page is the only way in.
    // PDF 译文 is a switch on the PDF preview, not a page, so it has no tab
    // either — but it still owns a server master switch.
    expect(DOCK_BACKEND_ONLY_TABS.map((t) => t.id)).toEqual(['webdav', 'pdftrans', 'appcenter'])
    expect(wrapper.findAll('[data-dock-plugin]')).toHaveLength(21)
  })

  // A settings-search hit hands over the plugin ids to narrow to (issue #691:
  // these rows are generated from the registry, so the index cannot filter them
  // the way it filters `categoryItems`).
  it('narrows to the rows a settings search hit pointed at', () => {
    const wrapper = mount(DockPluginSetting, {
      props: { searchKeys: ['webdav'] },
      global: {
        plugins: [i18n],
        stubs: { SettingsCard: { template: '<section><slot /></section>' } },
      },
    })

    expect(wrapper.findAll('[data-dock-plugin]')).toHaveLength(1)
    const hit = row(wrapper, 'webdav')
    expect(hit.exists()).toBe(true)
    // The page scrolls to the hit by this attribute (see SettingsPage).
    expect(hit.attributes('data-settings-key')).toBe('webdav')
    // Presets are not rows: a filtered page must not show them.
    expect(wrapper.find('.preset-list').exists()).toBe(false)
    // No drag handles either — reordering a subset would collapse the rest.
    expect(wrapper.find('.plugin-drag-handle:not(.plugin-drag-handle--placeholder)').exists()).toBe(false)
  })

  // A backend-only feature (WebDAV) keeps its switch here but owns no left-dock
  // tab, so its row is the only one carrying the 「仅后台」 label. Labelling the
  // others would repeat an entry the user can already see in the left column.
  it('labels every feature without a left-column tab', () => {
    const wrapper = mountSetting()
    const labelled = DOCK_BACKEND_ONLY_TABS.map((tab) => tab.id)
    expect(labelled, 'webdav, PDF translation and the app center have no tab').toEqual([
      'webdav',
      'pdftrans',
      'appcenter',
    ])

    for (const tab of [...DOCK_TABS, ...DOCK_BACKEND_ONLY_TABS]) {
      const chip = row(wrapper, tab.id).find('[data-dock-surface="backend"]')
      if (labelled.includes(tab.id)) {
        expect(chip.exists(), `${tab.id} should be labelled`).toBe(true)
        // 两种标签说的是两件事：有总开关的写「仅后台」，连开关都没有的
        // （应用中心）写「仅设置页」——它这一行只是进设置页的入口。
        expect(chip.text()).toBe(tab.id === 'appcenter' ? '仅设置页' : '仅后台')
      } else {
        expect(chip.exists(), `${tab.id} must NOT carry the label`).toBe(false)
      }
    }
  })

  it('gives the app center row no switch — there is nothing it could switch', () => {
    const wrapper = mountSetting()
    const appCenterRow = row(wrapper, 'appcenter')
    expect(appCenterRow.exists()).toBe(true)
    // 没有页签（setDockTabVisible 会直接返回）、也没有总开关：画出开关就是
    // 一个点了没反应的控件。
    expect(appCenterRow.find('.plugin-switch').exists()).toBe(false)
    // 但它是进设置页的唯一入口，所以齿轮必须在。
    expect(appCenterRow.find('.icon-btn').exists()).toBe(true)
  })

  // A backend-only feature has no tab, so the visibility half of the switch
  // cannot apply to it: `setDockTabVisible` rejects a non-tab id outright. The
  // row must therefore present the one thing it CAN do — the master switch —
  // and must never look like it hides anything.
  it('offers only the master switch on a backend-only row, never a hide action', async () => {
    setServerConfig({ webdav: { enabled: true } })
    const wrapper = mountSetting()
    const webdavRow = row(wrapper, 'webdav')
    const box = webdavRow.find('input[type="checkbox"]')
    expect(box.exists()).toBe(true)
    // Tooltip says 启用, not 在 Dock 中显示 — there is no dock entry to show.
    expect(webdavRow.find('.plugin-switch').attributes('title')).toBe('启用')

    await box.trigger('change')
    expect(mocks.setServerValue).toHaveBeenCalledWith('webdav.enabled', false)
    // Nothing was written to the hidden set: hiding a feature that has no tab
    // is not a thing the product can do.
    expect(isDockTabHidden('webdav')).toBe(false)
  })

  // Only a tab has a slot in `order`, so only a tab may carry a drag handle.
  // A handle on the backend-only row would be dropped on the floor: the merge
  // ignores its id and the row snaps back to the end.
  it('gives a drag handle to tab rows only', () => {
    const wrapper = mountSetting()
    for (const tab of DOCK_TABS) {
      expect(row(wrapper, tab.id).find('.plugin-drag-handle:not(.plugin-drag-handle--placeholder)').exists(), `${tab.id} should be draggable`).toBe(true)
    }
    for (const tab of DOCK_BACKEND_ONLY_TABS) {
      const handle = row(wrapper, tab.id).find('.plugin-drag-handle')
      expect(handle.exists(), `${tab.id} still needs the spacer cell`).toBe(true)
      expect(handle.classes(), `${tab.id} must not be draggable`).toContain('plugin-drag-handle--placeholder')
    }
  })

  it('gives every preset card an icon, and calls the middle one 标准', () => {
    const wrapper = mountSetting()
    const cards = wrapper.findAll('.preset-card')
    for (const card of cards) {
      // Icon sits on the name line, not floating above the description.
      expect(card.find('.preset-card__head .preset-card__icon').exists()).toBe(true)
    }
    // The middle preset is the everyday set; it used to be labelled 办公.
    expect(cards[1].find('.preset-card__name').text()).toBe('标准')
  })

  it('gives EVERY row a drag handle — permanent tabs and settings included', () => {
    const wrapper = mountSetting()
    for (const tab of DOCK_TABS) {
      expect(
        row(wrapper, tab.id).find('.plugin-drag-handle').exists(),
        `${tab.id} has no drag handle`,
      ).toBe(true)
    }
  })

  // A switch that cannot do anything is not drawn at all: permanent tabs can
  // never be hidden, so a greyed-out switch was a dead control. The row keeps
  // its gear (and its drag handle).
  it('gives the three permanent tabs no switch at all', () => {
    const wrapper = mountSetting()
    for (const id of ['browse', 'view', 'settings']) {
      expect(row(wrapper, id).find('input[type="checkbox"]').exists(), `${id} must have no switch`).toBe(false)
      expect(row(wrapper, id).find('.plugin-switch').exists()).toBe(false)
    }
  })

  it('keeps the notification log switch operable — hiding it is display-only', () => {
    const wrapper = mountSetting()
    const input = row(wrapper, 'notifications').find('input[type="checkbox"]')
    expect((input.element as HTMLInputElement).disabled).toBe(false)
    expect(row(wrapper, 'notifications').find('.plugin-switch').attributes('title')).toBe(
      '在 Dock 中显示',
    )
  })

  it('keeps the switch label out of the row — only the tooltip explains it', () => {
    const wrapper = mountSetting()
    // Server-backed feature and display-only differ, but only on hover.
    expect(row(wrapper, 'mail').find('.plugin-switch').attributes('title')).toBe('启用')
    expect(row(wrapper, 'history').find('.plugin-switch').attributes('title')).toBe(
      '在 Dock 中显示',
    )
    // Nothing is printed next to the switches any more.
    for (const tab of DOCK_TABS) {
      const r = row(wrapper, tab.id)
      expect(r.find('.plugin-switch-label').exists(), `${tab.id} still prints a label`).toBe(false)
      const actions = r.find('.plugin-row__actions').text()
      expect(actions, `${tab.id} prints switch wording`).not.toMatch(/启用|在 Dock 中显示|常驻/)
    }
  })

  it('puts the icon on the title line and the description on its own line', () => {
    const wrapper = mountSetting()
    const r = row(wrapper, 'mail')
    // Icon shares the line with the name and the group chip.
    const titleLine = r.find('.plugin-row__title-line')
    expect(titleLine.find('.plugin-row__icon').exists()).toBe(true)
    expect(titleLine.find('.plugin-row__name').exists()).toBe(true)
    // The description is NOT inside that line, and is not inside the icon
    // wrapper either — it is the row's second line.
    expect(titleLine.find('.plugin-row__desc').exists()).toBe(false)
    expect(r.find('.plugin-row__desc').exists()).toBe(true)
    expect(r.find('.plugin-row__main > .plugin-row__icon').exists()).toBe(false)
  })

  it('folds the drag / unsupported notes into the intro instead of a footer', () => {
    const wrapper = mountSetting()
    const intro = wrapper.find('.plugin-intro').text()
    // The three facts the footer used to repeat below the rows.
    expect(intro).toContain('聊天固定在右栏')
    expect(intro).toContain('包括常驻功能')
    expect(intro).toContain('当前环境不支持的功能')
    // And nothing prints them a second time under the list.
    expect(wrapper.find('.plugin-hints').exists()).toBe(false)
  })

  it('hides a display-only tab locally and marks the profile custom', async () => {
    const wrapper = mountSetting()
    await row(wrapper, 'history').find('input[type="checkbox"]').trigger('change')
    expect(isDockTabHidden('history')).toBe(true)
    expect(useDockPlugins().preset.value).toBe('custom')
    expect(mocks.setServerValue).not.toHaveBeenCalled()
  })

  it('writes the server switch for a feature tab', async () => {
    const wrapper = mountSetting()
    await row(wrapper, 'mail').find('input[type="checkbox"]').trigger('change')
    expect(mocks.setServerValue).toHaveBeenCalledWith('mail.enabled', false)
    // Turning mail off is reversible, so it must not ask.
    expect(confirmMock).not.toHaveBeenCalled()
    expect(useDockPlugins().preset.value).toBe('custom')
  })

  it('turns a feature back on and clears a local hide in the same action', async () => {
    setServerConfig({ mail: { enabled: false } })
    _resetDockPluginsForTest()
    // Hidden locally as well — the single switch has to undo both halves.
    setDockTabVisible('mail', false)
    const wrapper = mountSetting()
    await row(wrapper, 'mail').find('input[type="checkbox"]').trigger('change')
    expect(mocks.setServerValue).toHaveBeenCalledWith('mail.enabled', true)
    expect(isDockTabHidden('mail')).toBe(false)
  })

  it('asks before switching off a destructive feature and does nothing on cancel', async () => {
    confirmMock.mockResolvedValueOnce(false)
    const wrapper = mountSetting()
    await row(wrapper, 'forge').find('input[type="checkbox"]').trigger('change')
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(mocks.setServerValue).not.toHaveBeenCalled()
  })

  it('confirms every destructive feature, including tasks and sharing', async () => {
    const wrapper = mountSetting()
    for (const id of ['terminal', 'tasks', 'share']) {
      confirmMock.mockClear()
      await row(wrapper, id).find('input[type="checkbox"]').trigger('change')
      expect(confirmMock, `${id} must ask first`).toHaveBeenCalledTimes(1)
    }
  })

  it('keeps the switch on and toasts when the server write fails', async () => {
    mocks.setServerValue.mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountSetting()
    await row(wrapper, 'mail').find('input[type="checkbox"]').trigger('change')
    expect(toastShow).toHaveBeenCalled()
    // The cached config is unchanged, so the row still reads as enabled.
    expect(isDockTabHidden('mail')).toBe(false)
    expect((row(wrapper, 'mail').find('input[type="checkbox"]').element as HTMLInputElement).checked).toBe(true)
  })

  it('hides the switch and explains why when the host cannot run the feature', () => {
    vi.mocked(isDockPluginAvailable).mockReturnValue(false)
    try {
      const wrapper = mountSetting()
      expect(row(wrapper, 'terminal').find('input[type="checkbox"]').exists()).toBe(false)
      expect(row(wrapper, 'terminal').find('.plugin-switch').exists()).toBe(false)
      expect(row(wrapper, 'terminal').find('.plugin-row__reason').text()).toContain('终端')
    } finally {
      vi.mocked(isDockPluginAvailable).mockReturnValue(true)
    }
  })

  it('also hides terminal\'s switch when the OS has no PTY but the server reports it enabled', () => {
    // Windows with `terminal.enabled: true`: the runtime says available, the
    // dock deliberately keeps the tab (its panel shows an "unsupported" state),
    // and only the platform flag reveals that the switch cannot work.
    const { platformSupported } = useTerminalStatus()
    platformSupported.value = false
    try {
      const wrapper = mountSetting()
      expect(row(wrapper, 'terminal').find('input[type="checkbox"]').exists()).toBe(false)
      expect(row(wrapper, 'terminal').find('.plugin-row__reason').text()).toContain('终端')
    } finally {
      platformSupported.value = null
    }
  })

  it('applies the standard preset in ONE request after confirmation', async () => {
    const wrapper = mountSetting()
    await wrapper.findAll('.preset-card')[1].trigger('click')
    await vi.waitFor(() => expect(mocks.patchConfig).toHaveBeenCalledTimes(1))
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(mocks.patchConfig).toHaveBeenCalledWith({
      browser: { enabled: true },
      forge: { enabled: false },
      mail: { enabled: true },
      terminal: { enabled: false },
      kb: { enabled: true },
      tasks: { enabled: true },
      todo: { enabled: true },
      share: { enabled: true },
      // webdav declares a master switch, so the preset writes it too. It is not
      // in `disableFeatures`, so the standard preset leaves it ON — unlike
      // forge/terminal, sharing files is not a developer-only concern.
      pdftrans: { enabled: true },
      webdav: { enabled: true },
      // pdftrans is a backend-only feature with its own master switch; the
      // standard preset leaves it on like webdav.
      pdftrans: { enabled: true },
    })
    expect(useDockPlugins().preset.value).toBe('standard')
    expect(isDockTabHidden('forge')).toBe(true)
  })

  it('applies nothing when the preset confirmation is cancelled', async () => {
    confirmMock.mockResolvedValueOnce(false)
    const wrapper = mountSetting()
    await wrapper.findAll('.preset-card')[1].trigger('click')
    expect(mocks.patchConfig).not.toHaveBeenCalled()
    expect(useDockPlugins().preset.value).toBe('developer')
    expect(isDockTabHidden('forge')).toBe(false)
  })

  it('rolls back the whole preset when the request fails', async () => {
    mocks.patchConfig.mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountSetting()
    await wrapper.findAll('.preset-card')[2].trigger('click')
    await vi.waitFor(() => expect(toastShow).toHaveBeenCalled())
    const state = useDockPlugins()
    expect(state.preset.value).toBe('developer')
    expect(state.hidden.value.size).toBe(0)
    expect(isDockTabHidden('mail')).toBe(false)
  })

  it('applies the developer preset from the reset button without a confirmation', async () => {
    const wrapper = mountSetting()
    await wrapper.findAll('.preset-card')[2].trigger('click') // minimal, confirmed
    await vi.waitFor(() => expect(useDockPlugins().preset.value).toBe('minimal'))
    confirmMock.mockClear()

    // The preset write is still in flight for a tick after the local state
    // changes; the buttons stay disabled until it settles.
    const reset = wrapper.findAll('button.fbtn')[0]
    await vi.waitFor(() => expect(reset.attributes('disabled')).toBeUndefined())
    await reset.trigger('click')
    await vi.waitFor(() => expect(useDockPlugins().preset.value).toBe('developer'))
    expect(confirmMock).not.toHaveBeenCalled()
  })

  it('emits navigate from the gear button of an enabled feature', async () => {
    const wrapper = mountSetting()
    const gear = row(wrapper, 'mail').find('.icon-btn')
    expect(gear.attributes('aria-label')).toBe('功能设置')
    await gear.trigger('click')
    expect(wrapper.emitted('navigate')).toEqual([['mail']])
  })

  it('only offers gears that lead to a real settings category', () => {
    // A category id that does not exist in settingsFieldMap renders an empty
    // page, so the gear would look live and do nothing. The id must be declared
    // there; an empty item list is legitimate (notifications is a dedicated
    // panel, not a field list), so only presence is asserted.
    const wrapper = mountSetting()
    for (const tab of DOCK_TABS) {
      if (!tab.settingsCategory) continue
      expect(
        categoryItems[tab.settingsCategory],
        `${tab.id} → ${tab.settingsCategory} is not a settings category`,
      ).toBeTruthy()
      expect(
        row(wrapper, tab.id).find('.icon-btn').exists(),
        `${tab.id} declares a settings page but has no gear`,
      ).toBe(true)
    }
  })

  it('reaches the git history page from its row', async () => {
    const wrapper = mountSetting()
    await row(wrapper, 'history').find('.icon-btn').trigger('click')
    expect(wrapper.emitted('navigate')).toEqual([['gitHistory']])
  })

  it('hides the config entry when the feature is switched off', () => {
    setServerConfig({ mail: { enabled: false } })
    const wrapper = mountSetting()
    expect(row(wrapper, 'mail').find('.icon-btn').exists()).toBe(false)
  })

  describe('orphan tab ids', () => {
    // `localPlugins` is derived from the DESCRIPTOR map, so an id that is in the
    // stored order but has no plugin definition in this build renders no row —
    // the dock still draws the tab, and its switch became unreachable (the only
    // fix was clearing localStorage).
    const seedOrder = (ids: string[]) => {
      localStorage.setItem('clawbench-panel.dock-order', JSON.stringify(ids))
      _resetDockPluginsForTest()
    }


    it('lists an id that has no plugin definition and offers a reset', () => {
      seedOrder(['weather', ...DOCK_TABS.map((t) => t.id)])
      const wrapper = mountSetting()
      const orphans = wrapper.find('[data-plugin-orphans]')
      expect(orphans.exists()).toBe(true)
      expect(orphans.find('[data-unknown-tab="weather"]').text()).toContain('缺少插件定义：weather')
      expect(orphans.find('[data-plugin-orphans-reset]').text()).toBe('重置顺序')
      // The orphan is NOT a row: there is no plugin behind it to toggle, drag
      // or open settings for.
      expect(row(wrapper, 'weather').exists()).toBe(false)
    })

    it('shows no notice when every id resolves', () => {
      const wrapper = mountSetting()
      expect(wrapper.find('[data-plugin-orphans]').exists()).toBe(false)
    })

    it('drops the orphan from the stored order and hides the notice', async () => {
      seedOrder(['weather', ...DOCK_TABS.map((t) => t.id)])
      const wrapper = mountSetting()
      expect(wrapper.find('[data-plugin-orphans]').exists()).toBe(true)
      await wrapper.find('[data-plugin-orphans-reset]').trigger('click')
      await vi.waitFor(() => expect(wrapper.find('[data-plugin-orphans]').exists()).toBe(false))
      expect(useDockPlugins().storedOrder.value).not.toContain('weather')
      const stored = JSON.parse(localStorage.getItem('clawbench-panel.dock-order') || '[]')
      expect(stored).not.toContain('weather')
      expect(stored).toHaveLength(DOCK_TABS.length)
      // …and every real row is still there.
      for (const tab of DOCK_TABS) expect(row(wrapper, tab.id).exists()).toBe(true)
    })
  })
})

// ── Installed apps: runtime rows appended after the compile-time features ──
//
// They belong on this page because "should it appear in the left column" is the
// same question every other switch here answers. The mock owns the list so the
// component never reaches the network.
vi.mock('@/composables/useHostApps', async (importOriginal) => {
  const { ref } = await import('vue')
  // Keep the real id helpers (`hostAppTabId` / `hostAppIdFromTabId`): the
  // manager now puts app entries into the shared order, so it needs the same
  // `app:<id>` vocabulary the dock uses.
  const actual = await importOriginal<typeof import('@/composables/useHostApps')>()
  const list = ref<Array<Record<string, unknown>>>([])
  const brokenList = ref<Array<Record<string, unknown>>>([])
  const hidden = ref<Record<string, boolean>>({})
  return {
    ...actual,
    __hostApps: { list, brokenList, hidden },
    loadHostApps: vi.fn(async () => {}),
    useHostApps: () => ({
      apps: list,
      broken: brokenList,
      isHidden: (id: string) => hidden.value[id] === true,
      setHidden: (id: string, value: boolean) => {
        hidden.value = { ...hidden.value, [id]: value }
      },
    }),
  }
})

describe('DockPluginSetting — installed apps', () => {
  async function hostAppsMock() {
    const mod = (await import('@/composables/useHostApps')) as unknown as {
      __hostApps: {
        list: { value: Array<Record<string, unknown>> }
        brokenList: { value: Array<Record<string, unknown>> }
        hidden: { value: Record<string, boolean> }
      }
    }
    return mod.__hostApps
  }

  beforeEach(async () => {
    const { list, brokenList, hidden } = await hostAppsMock()
    list.value = []
    brokenList.value = []
    hidden.value = {}
  })

  it('lists an installed app with the 应用 chip and a real drag handle', async () => {
    const { list } = await hostAppsMock()
    list.value = [{ id: 'todo-app', name: '待办', kind: 'hosted', runtime: { appId: 'todo-app', state: 'stopped' } }]

    const wrapper = mountSetting()
    const appRow = wrapper.find('[data-dock-plugin="app:todo-app"]')
    expect(appRow.exists()).toBe(true)
    expect(appRow.text()).toContain('待办')
    expect(appRow.find('[data-dock-surface="app"]').text()).toBe('应用')
    // 应用和页签共用一份顺序：它在第一组里，和页签一样有拖动手柄。
    expect(appRow.find('.plugin-drag-handle:not(.plugin-drag-handle--placeholder)').exists()).toBe(true)
    expect(appRow.element.closest('.vdp-stub'), 'app row belongs to the orderable group').not.toBeNull()
  })

  it('is enabled by default and the switch hides it without uninstalling', async () => {
    const { list, hidden } = await hostAppsMock()
    list.value = [{ id: 'todo-app', name: '待办', kind: 'hosted', runtime: { appId: 'todo-app', state: 'stopped' } }]

    const wrapper = mountSetting()
    const appRow = wrapper.find('[data-dock-plugin="app:todo-app"]')
    const box = appRow.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).checked).toBe(true)

    await box.trigger('change')
    expect(hidden.value).toEqual({ 'todo-app': true })
  })

  it('opens the app\'s own detail page from an app row, like a plugin opens its own settings', async () => {
    const { list } = await hostAppsMock()
    list.value = [{ id: 'todo-app', name: '待办', kind: 'frontend', runtime: { appId: 'todo-app', state: 'stopped' } }]

    const wrapper = mountSetting()
    await wrapper.find('[data-dock-plugin="app:todo-app"] .icon-btn').trigger('click')
    expect(wrapper.emitted('navigate')).toEqual([['appcenter:todo-app']])
  })

  it('prints why an app cannot be opened, the same way an unavailable feature does', async () => {
    const { brokenList } = await hostAppsMock()
    brokenList.value = [{
      id: 'oops',
      name: '坏应用',
      kind: 'hosted',
      runtime: { appId: 'oops', state: 'failed', lastError: 'health check failed' },
      capabilities: [],
    }]

    const wrapper = mountSetting()
    const reason = wrapper.find('[data-dock-plugin="app:oops"] .plugin-row__reason')
    expect(reason.exists()).toBe(true)
    expect(reason.text()).toContain('health check failed')
  })

  it('is found by settings search and survives the search filter', async () => {
    const { list } = await hostAppsMock()
    list.value = [{ id: 'todo-app', name: '待办清单', description: '自己写的待办应用', kind: 'frontend', runtime: { appId: 'todo-app', state: 'stopped' } }]

    const wrapper = mount(DockPluginSetting, {
      props: { searchKeys: ['app:todo-app'] },
      global: {
        plugins: [i18n],
        stubs: { SettingsCard: { template: '<section><slot /></section>' } },
      },
    })
    expect(wrapper.findAll('[data-dock-plugin]')).toHaveLength(1)
    expect(wrapper.find('[data-dock-plugin="app:todo-app"]').exists()).toBe(true)
  })
})
