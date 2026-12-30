import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  _resetDockPluginsForTest,
  APPLICABLE_DOCK_PRESETS,
  dockPresetPlan,
  applyDockPreset,
  isDockTabHidden,
  markDockPresetCustom,
  resetDockPlugins,
  setDockTabOrder,
  setDockTabVisible,
  toggleDockTab,
  useDockPlugins,
  usePluginProfile,
} from '@/composables/useDockPlugins'
import { dockTabIdsInDefaultOrder, installDockTabIds } from '@/composables/dockTabs'
import { DOCK_TAB_BY_ID } from '@/composables/dockPluginRuntime'
import { readPanelState } from '@/utils/panelState'

const PERMANENT = ['browse', 'view', 'settings']

describe('useDockPlugins defaults', () => {
  beforeEach(() => {
    localStorage.clear()
    _resetDockPluginsForTest()
  })

  it('defaults to the developer preset with nothing hidden', () => {
    const state = useDockPlugins()
    expect(state.preset.value).toBe('developer')
    expect(state.hidden.value.size).toBe(0)
    expect(state.visibleIds.value).toContain('terminal')
    expect(state.visibleIds.value).toContain('forge')
    expect(state.order.value).toEqual(dockTabIdsInDefaultOrder())
  })

  it('keeps the order list complete after a legacy partial order', () => {
    localStorage.setItem('clawbench-panel.dockOrder', JSON.stringify(['mail', 'forge']))
    _resetDockPluginsForTest()
    const state = useDockPlugins()
    expect(state.order.value).toHaveLength(dockTabIdsInDefaultOrder().length)
    expect(state.order.value.slice(0, 3)).toEqual(['browse', 'view', 'history'])
  })
})

describe('presets', () => {
  beforeEach(() => {
    localStorage.clear()
    _resetDockPluginsForTest()
  })

  it('offers exactly the three applicable presets', () => {
    expect(APPLICABLE_DOCK_PRESETS).toEqual(['developer', 'standard', 'minimal'])
  })

  it('recomputes the plan instead of freezing the pre-install list', () => {
    // Regression: the plans used to be a module-level constant built at import
    // time. Any module that imported this file before the plugin runtime had
    // installed the ids froze an empty plan — every preset then hid nothing and
    // wrote no switches, silently. Expanding on demand is what keeps the order
    // the presets apply identical to the dock's.
    const installed = dockTabIdsInDefaultOrder()
    try {
      installDockTabIds([])
      expect(dockPresetPlan('minimal').order).toEqual([])
      installDockTabIds(installed)
      expect(dockPresetPlan('minimal').order).toEqual(installed)
    } finally {
      installDockTabIds(installed)
    }
  })

  it('developer shows everything and turns every server feature on', async () => {
    await applyDockPreset('developer')
    const state = useDockPlugins()
    expect(state.preset.value).toBe('developer')
    expect(state.hidden.value.size).toBe(0)
    expect(state.order.value).toEqual(dockTabIdsInDefaultOrder())
    expect(dockPresetPlan('developer').features.every((f) => f.value)).toBe(true)
  })

  it('office hides and switches off forge + terminal, keeps the rest on', async () => {
    await applyDockPreset('standard')
    const state = useDockPlugins()
    expect(state.preset.value).toBe('standard')
    expect(isDockTabHidden('forge')).toBe(true)
    expect(isDockTabHidden('terminal')).toBe(true)
    expect(isDockTabHidden('proxy')).toBe(true)
    expect(isDockTabHidden('mail')).toBe(false)
    expect(isDockTabHidden('tasks')).toBe(false)

    const features = Object.fromEntries(
      dockPresetPlan('standard').features.map((f) => [f.key, f.value]),
    )
    expect(features['forge.enabled']).toBe(false)
    expect(features['terminal.enabled']).toBe(false)
    expect(features['mail.enabled']).toBe(true)
    expect(features['kb.enabled']).toBe(true)
    expect(features['tasks.enabled']).toBe(true)
    expect(features['share.enabled']).toBe(true)
  })

  it('keeps installed-app entries at their slot across every preset', async () => {
    // 预设只管编译进去的页签：装进来的应用是用户自己放的，一键预设既不能把
    // 它藏掉，也不能把它拖好的位置冲掉。
    const state = useDockPlugins()
    const appId = 'app:todo-app'
    const defaults = [...dockTabIdsInDefaultOrder()]
    // 放在第 4 个页签之后（也就是默认顺序里第 4 个位置）。
    setDockTabOrder([...defaults.slice(0, 4), appId, ...defaults.slice(4)], [appId])
    expect(state.storedOrder.value).toContain(appId)

    for (const preset of ['standard', 'minimal', 'developer'] as const) {
      await applyDockPreset(preset, undefined, [appId])
      const order = state.storedOrder.value
      expect(order, `${preset} dropped the app entry`).toContain(appId)
      // 位置还在：它前面仍然是 4 个页签（预设怎么排页签，应用都不动）。
      expect(order.slice(0, order.indexOf(appId)).filter((id) => !id.startsWith('app:'))).toHaveLength(4)
      // 预设从不隐藏它：隐藏集合里只有页签 id。
      expect([...state.hidden.value].some((id) => id.startsWith('app:'))).toBe(false)
    }
  })

  it('drops an app entry that is no longer installed when the preset is applied', async () => {
    const state = useDockPlugins()
    const ghost = 'app:ghost'
    // Put it first so the order really changes (appending it to the end would
    // equal the merged default and be treated as a no-op).
    setDockTabOrder([ghost, ...dockTabIdsInDefaultOrder()], [ghost])
    expect(state.storedOrder.value).toContain(ghost)

    await applyDockPreset('developer', undefined, [])
    expect(state.storedOrder.value).not.toContain(ghost)
  })

  it('office order parks the hidden developer tabs before settings', async () => {
    await applyDockPreset('standard')
    expect(useDockPlugins().order.value).toEqual([
      'browse', 'view', 'history', 'browser', 'tasks', 'todo', 'workflow', 'stats', 'mail', 'kb',
      'selfimprove', 'live', 'share', 'notifications', 'forge', 'terminal', 'proxy', 'settings',
    ])
  })

  it('minimal keeps only the permanent tabs and turns every feature off', async () => {
    await applyDockPreset('minimal')
    const state = useDockPlugins()
    expect(state.preset.value).toBe('minimal')
    expect(state.visibleIds.value).toEqual(PERMANENT)
    for (const id of ['notifications', 'history', 'forge', 'tasks', 'terminal', 'stats', 'mail', 'kb', 'live', 'share', 'proxy', 'selfimprove']) {
      expect(isDockTabHidden(id), `${id} should be hidden`).toBe(true)
    }
    expect(dockPresetPlan('minimal').features.every((f) => !f.value)).toBe(true)
  })

  it('minimal hides notifications without adding a server switch for it', async () => {
    await applyDockPreset('minimal')
    // Display-only: the log keeps being written, so the tab must carry no
    // feature key and the plan must not try to switch one off.
    expect(DOCK_TAB_BY_ID.get('notifications')?.feature).toBeUndefined()
    // 10 server switches now: the nine tabs that own one plus the backend-only
    // PDF translation feature.
    expect(dockPresetPlan('minimal').features).toHaveLength(10)
  })

  it('parks the hidden tabs before settings so a re-enabled one lands in a stable slot', async () => {
    await applyDockPreset('minimal')
    const order = useDockPlugins().order.value
    const hidden = new Set(dockPresetPlan('minimal').hidden)
    // Only the permanent tabs are visible…
    expect(order.filter((id) => !hidden.has(id))).toEqual(['browse', 'view', 'settings'])
    // …and the hidden block keeps the DEFAULT relative order, parked right
    // before settings (the order is derived, never hand-written).
    expect(order.filter((id) => hidden.has(id))).toEqual(dockTabIdsInDefaultOrder().filter((id) => hidden.has(id)))
    expect(order.at(-1)).toBe('settings')
  })

  it('commits every server switch in ONE call', async () => {
    const commit = vi.fn(async () => {})
    await applyDockPreset('minimal', commit)
    expect(commit).toHaveBeenCalledTimes(1)
    expect(commit).toHaveBeenCalledWith(dockPresetPlan('minimal').features)
  })

  it('applies NOTHING when the commit fails', async () => {
    const commit = vi.fn(async () => {
      throw new Error('network down')
    })
    await expect(applyDockPreset('minimal', commit)).rejects.toThrow('network down')
    const state = useDockPlugins()
    // Nothing local moved: the preset, the hidden set and the order are exactly
    // what they were before the failed attempt.
    expect(state.preset.value).toBe('developer')
    expect(state.hidden.value.size).toBe(0)
    expect(state.order.value).toEqual(dockTabIdsInDefaultOrder())
  })

  it('does not leave a half-applied preset behind when the second attempt fails', async () => {
    await applyDockPreset('standard')
    await expect(
      applyDockPreset('minimal', async () => {
        throw new Error('boom')
      }),
    ).rejects.toThrow('boom')
    const state = useDockPlugins()
    expect(state.preset.value).toBe('standard')
    expect(isDockTabHidden('mail')).toBe(false)
    expect(state.order.value).toEqual(dockPresetPlan('standard').order)
  })
})

describe('manual changes', () => {
  beforeEach(() => {
    localStorage.clear()
    _resetDockPluginsForTest()
  })

  it('ignores stale hidden values for permanent tabs but honours notifications', () => {
    // The real key is `dock-hidden` (panelState prefixes `clawbench-panel.`);
    // writing `dockHidden` would store nothing and make this test vacuous.
    localStorage.setItem(
      'clawbench-panel.dock-hidden',
      JSON.stringify(['notifications', 'browse', 'settings']),
    )
    _resetDockPluginsForTest()
    expect(isDockTabHidden('browse')).toBe(false)
    expect(isDockTabHidden('settings')).toBe(false)
    expect(isDockTabHidden('notifications')).toBe(true)
    expect(useDockPlugins().visibleIds.value).not.toContain('notifications')
  })

  it('switches the profile to custom on a manual visibility change', () => {
    setDockTabVisible('mail', false)
    expect(isDockTabHidden('mail')).toBe(true)
    expect(useDockPlugins().preset.value).toBe('custom')
    setDockTabVisible('mail', true)
    expect(isDockTabHidden('mail')).toBe(false)
    expect(useDockPlugins().preset.value).toBe('custom')
  })

  it('refuses to hide a permanent tab', () => {
    setDockTabVisible('browse', false)
    expect(isDockTabHidden('browse')).toBe(false)
    expect(useDockPlugins().preset.value).toBe('developer')
  })

  it('toggle flips the current state', () => {
    toggleDockTab('tasks')
    expect(isDockTabHidden('tasks')).toBe(true)
    toggleDockTab('tasks')
    expect(isDockTabHidden('tasks')).toBe(false)
  })

  it('replaces the order wholesale after a drag, settings included', () => {
    const state = useDockPlugins()
    const ids = [...state.order.value]
    ids.splice(ids.indexOf('settings'), 1)
    ids.unshift('settings')
    setDockTabOrder(ids)
    expect(state.order.value[0]).toBe('settings')
    expect(state.preset.value).toBe('custom')
  })

  it('keeps the other tabs when the dragged list is partial', () => {
    setDockTabOrder(['mail'])
    const order = useDockPlugins().order.value
    expect(order).toHaveLength(dockTabIdsInDefaultOrder().length)
    expect(order.slice(0, 3)).toEqual(['browse', 'view', 'history'])
  })

  it('gives runtime app ids their slot when they are handed in', () => {
    const state = useDockPlugins()
    const ids = [...state.order.value]
    const at = ids.indexOf('mail')
    ids.splice(at, 0, 'app:todo')
    setDockTabOrder(ids, ['app:todo'])
    // `order` stays plugin-only; the app id lives in the stored order, which is
    // what the dock and the manager merge against.
    expect(state.storedOrder.value[at]).toBe('app:todo')
    expect(state.storedOrder.value).toContain('mail')
    expect(state.preset.value).toBe('custom')
  })

  it('marks the profile custom without touching visibility or order', () => {
    markDockPresetCustom()
    const state = useDockPlugins()
    expect(state.preset.value).toBe('custom')
    expect(state.hidden.value.size).toBe(0)
    expect(state.order.value).toEqual(dockTabIdsInDefaultOrder())
  })

  describe('unknown ids in the stored order', () => {
    // A plugin removed/renamed in a later build leaves its id behind in the
    // saved order. The dock must ignore it (no tab), but the settings manager
    // has to SEE it — otherwise the row vanishes from every UI while the tab it
    // refers to is still drawn, and only clearing localStorage could fix it.
    beforeEach(() => {
      localStorage.setItem(
        'clawbench-panel.dock-order',
        JSON.stringify(['weather', ...dockTabIdsInDefaultOrder()]),
      )
      _resetDockPluginsForTest()
    })

    it('keeps the id in storedOrder and out of the visible order', () => {
      const state = useDockPlugins()
      expect(state.storedOrder.value).toContain('weather')
      expect(state.order.value).not.toContain('weather')
      expect(state.order.value).toEqual(dockTabIdsInDefaultOrder())
    })

    it('writeOrder persists the list verbatim, removing the unknown id', () => {
      const state = useDockPlugins()
      state.writeOrder([...state.order.value])
      expect(state.storedOrder.value).not.toContain('weather')
      expect(readPanelState<string[]>('dockOrder')).toEqual([...dockTabIdsInDefaultOrder()])
    })

    it('setOrder alone cannot clear it when the merged order is unchanged', () => {
      // The reason `writeOrder` exists: the merged result already equals the
      // visible order, so `setOrder` returns early and the stale id survives.
      const state = useDockPlugins()
      setDockTabOrder([...state.order.value])
      expect(state.storedOrder.value).toContain('weather')
      state.writeOrder([...state.order.value])
      expect(state.storedOrder.value).not.toContain('weather')
    })
  })
})

describe('persistence', () => {
  beforeEach(() => {
    localStorage.clear()
    _resetDockPluginsForTest()
  })

  it('persists visibility, order and preset', async () => {
    await applyDockPreset('standard')
    setDockTabOrder(['mail', ...dockTabIdsInDefaultOrder().filter((id) => id !== 'mail')])
    setDockTabVisible('tasks', false)

    expect(readPanelState<string[]>('dockHidden')).toContain('tasks')
    expect(readPanelState<string>('dockPreset')).toBe('custom')
    expect(readPanelState<string[]>('dockOrder').length).toBeGreaterThan(0)

    // Re-read as a fresh page load would.
    _resetDockPluginsForTest()
    expect(isDockTabHidden('tasks')).toBe(true)
    expect(useDockPlugins().preset.value).toBe('custom')
  })

  it('reset restores the developer preset through the same commit path', async () => {
    const commit = vi.fn(async () => {})
    await applyDockPreset('minimal')
    await resetDockPlugins(commit)
    const state = useDockPlugins()
    expect(state.preset.value).toBe('developer')
    expect(state.hidden.value.size).toBe(0)
    expect(state.order.value).toEqual(dockTabIdsInDefaultOrder())
    expect(commit).toHaveBeenCalledTimes(1)
  })
})

describe('usePluginProfile', () => {
  beforeEach(() => {
    localStorage.clear()
    _resetDockPluginsForTest()
  })

  it('exposes the preset to plugins', async () => {
    await applyDockPreset('standard')
    const profile = usePluginProfile()
    expect(profile.profile.value).toBe('standard')
    expect(profile.isStandard.value).toBe(true)
    expect(profile.isDeveloper.value).toBe(false)
  })
})
