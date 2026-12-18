import { describe, expect, it } from 'vitest'
import { dockTabIdsInDefaultOrder, isDockTabId, mergeDockOrder, type DockTabId } from '@/composables/dockTabs'
import {
  DOCK_FEATURE_PLUGINS,
  DOCK_TABS,
  DOCK_TAB_BY_ID,
  dockTabs,
} from '@/composables/dockPluginRuntime'

const PERMANENT = DOCK_TABS.filter((t) => !t.closable).map((t) => t.id)
const OPTIONAL = DOCK_TABS.filter((t) => t.closable).map((t) => t.id)

describe('dockTabs default order', () => {
  it('renders every left-column tab in registry order when nothing is hidden', () => {
    expect(dockTabs()).toEqual(dockTabIdsInDefaultOrder())
  })

  it('keeps only browse / view / settings permanent', () => {
    // The fixed head is gone, but these three still cannot be hidden. Asserting
    // the set (not the order) keeps the test honest about what "permanent"
    // means now: no position is pinned any more.
    expect(new Set(PERMANENT)).toEqual(new Set(['browse', 'view', 'settings']))
  })

  it('lets the notification log be hidden without touching the server', () => {
    // The log is append-only and is still written when the entry is hidden, so
    // this must stay a display-only switch: no `feature`, and hiding it works.
    expect(OPTIONAL).toContain('notifications')
    expect(DOCK_TAB_BY_ID.get('notifications')?.feature).toBeUndefined()
    expect(
      dockTabs({ hidden: new Set<DockTabId>(['notifications']) }),
    ).not.toContain('notifications')
  })

  it('lets the sharing tab be hidden', () => {
    expect(OPTIONAL).toContain('share')
    expect(dockTabs({ hidden: new Set<DockTabId>(['share']) })).not.toContain('share')
  })
})

describe('dockTabs ordering', () => {
  it('follows a complete user order verbatim — settings included', () => {
    const order = [...dockTabIdsInDefaultOrder()].reverse()
    expect(dockTabs({ order })).toEqual(order)
    // settings is no longer forced to the end: it is just another row.
    expect(dockTabs({ order })[0]).toBe('settings')
  })

  it('keeps a tab that is not mentioned in its default slot', () => {
    // A partial order must never drop a tab — it just leaves the rest alone.
    const order: DockTabId[] = ['mail']
    const result = dockTabs({ order })
    expect(result).toHaveLength(dockTabIdsInDefaultOrder().length)
    expect(new Set(result)).toEqual(new Set(dockTabIdsInDefaultOrder()))
  })

  it('drops hidden tabs but keeps their slot for when they come back', () => {
    const hidden = new Set<DockTabId>(['mail', 'tasks'])
    const result = dockTabs({ hidden })
    expect(result).not.toContain('mail')
    expect(result).not.toContain('tasks')
    expect(result).toContain('kb')
  })
})

describe('mergeDockOrder', () => {
  it('reproduces a complete stored order', () => {
    // `appcenter` is deliberately absent: it has no left-column tab any more
    // (`dockTab: false`), so it is not part of the order's vocabulary.
    const stored: DockTabId[] = [
      'settings', 'browse', 'view', 'history', 'forge', 'browser', 'tasks', 'workflow', 'terminal',
      'stats', 'mail', 'kb', 'selfimprove', 'live', 'share', 'proxy', 'connections', 'notifications',
    ]
    expect(mergeDockOrder(stored)).toEqual(stored)
  })

  it('migrates the old movable-only order without moving the permanent tabs', () => {
    // Pre-upgrade `dockOrder` only ever held the reorderable tail. Appending it
    // (or starting the list from it) would push the file manager to the end;
    // the stored sequence must only reorder the slots those ids occupy.
    const legacy: DockTabId[] = [
      'mail', 'forge', 'tasks', 'terminal', 'stats', 'kb', 'live', 'share', 'proxy',
    ]
    // `browser` is not in the legacy order either: it keeps its default slot
    // (between forge and tasks) instead of being appended at the end.
    const merged = mergeDockOrder(legacy)
    expect(merged.slice(0, 3)).toEqual(['browse', 'view', 'history'])
    expect(merged.at(-4)).toBe('proxy')
    expect(merged.at(-3)).toBe('connections')
    expect(merged.at(-2)).toBe('notifications')
    expect(merged.at(-1)).toBe('settings')
    // The nine movable ids keep their slots but take the stored sequence.
    // selfimprove is not in the legacy order, so it keeps its default slot.
    // selfimprove is not in the legacy order, so it keeps its default slot
    // (after kb) instead of being appended at the end.
    expect(merged.slice(3, 15).filter((id) => id !== 'selfimprove' && id !== 'browser' && id !== 'workflow')).toEqual(legacy)
    expect(merged.indexOf('selfimprove')).toBe(merged.indexOf('kb') + 1)
    expect(merged).toHaveLength(dockTabIdsInDefaultOrder().length)
  })

  it('drops unknown and duplicate ids', () => {
    const merged = mergeDockOrder([
      'mail',
      'mail',
      'not-a-tab' as DockTabId,
      'forge',
    ])
    expect(merged).toHaveLength(dockTabIdsInDefaultOrder().length)
    expect(new Set(merged).size).toBe(merged.length)
    for (const id of dockTabIdsInDefaultOrder()) expect(merged).toContain(id)
  })

  it('falls back to the default order for an empty or absent value', () => {
    expect(mergeDockOrder([])).toEqual(dockTabIdsInDefaultOrder())
    expect(mergeDockOrder()).toEqual(dockTabIdsInDefaultOrder())
  })

  it('never drops a tab added after the order was saved', () => {
    const saved: DockTabId[] = ['mail', 'tasks']
    const merged = mergeDockOrder(saved)
    for (const id of dockTabIdsInDefaultOrder()) expect(merged).toContain(id)
  })
})

describe('mergeDockOrder with runtime entries', () => {
  const APPS = ['app:todo', 'app:ledger']

  it('appends apps after the plugin defaults when nothing is stored', () => {
    const merged = mergeDockOrder([], APPS)
    expect(merged.slice(-2)).toEqual(APPS)
    expect(merged).toHaveLength(dockTabIdsInDefaultOrder().length + 2)
  })

  it('reproduces a complete order that interleaves apps and tabs', () => {
    const stored = [...dockTabIdsInDefaultOrder()]
    stored.splice(stored.indexOf('mail'), 0, 'app:todo')
    stored.push('app:ledger')
    expect(mergeDockOrder(stored, APPS)).toEqual(stored)
  })

  it('drops app ids that are no longer installed', () => {
    const merged = mergeDockOrder(['app:gone', 'mail'], APPS)
    expect(merged).not.toContain('app:gone')
    expect(merged.slice(-2)).toEqual(APPS)
  })

  it('lets dockTabs render an app in the user order', () => {
    const order = [...dockTabIdsInDefaultOrder()]
    order.unshift('app:todo')
    const result = dockTabs({ order, extraIds: APPS })
    expect(result[0]).toBe('app:todo')
    // The unmentioned app keeps its default slot at the end.
    expect(result.at(-1)).toBe('app:ledger')
  })
})

describe('dockTabs gates', () => {
  it('hides tabs whose server feature is switched off', () => {
    const featureDisabled = new Set<DockTabId>(['forge', 'share'])
    const result = dockTabs({ featureDisabled })
    expect(result).not.toContain('forge')
    expect(result).not.toContain('share')
    expect(result).toEqual(dockTabIdsInDefaultOrder().filter((id) => id !== 'forge' && id !== 'share'))
  })

  it('declares every server-switch plugin, tabs and backend-only alike', () => {
    expect(new Set(DOCK_FEATURE_PLUGINS)).toEqual(
      new Set(['forge', 'browser', 'mail', 'terminal', 'kb', 'selfimprove', 'tasks', 'share', 'webdav', 'pdftrans']),
    )
  })

  it('applies the capability gates through the one unavailable set', () => {
    expect(dockTabs({ unavailable: new Set<DockTabId>(['terminal']) })).not.toContain('terminal')
    expect(dockTabs({ unavailable: new Set<DockTabId>(['proxy']) })).not.toContain('proxy')
  })

  it('keeps 会议 on every host (records are readable without capture)', () => {
    expect(dockTabs()).toContain('live')
    expect(
      dockTabs({ unavailable: new Set<DockTabId>(['terminal', 'proxy']) }),
    ).toContain('live')
  })

  it('drops runtime-unavailable tabs', () => {
    const unavailable = new Set<DockTabId>(['mail'])
    expect(dockTabs({ unavailable })).not.toContain('mail')
  })

  it('applies gates to the user order, not the other way round', () => {
    const order = [...dockTabIdsInDefaultOrder()].reverse()
    const result = dockTabs({
      order,
      unavailable: new Set<DockTabId>(['terminal']),
      hidden: new Set<DockTabId>(['share']),
    })
    expect(result).not.toContain('terminal')
    expect(result).not.toContain('share')
    expect(result[0]).toBe('settings')
  })
})

describe('dockTabs hidden set safety', () => {
  it('never hides a permanent tab even if the stored set is corrupt', () => {
    const hidden = new Set<DockTabId>(['browse', 'view', 'settings'])
    const result = dockTabs({ hidden })
    for (const id of PERMANENT) expect(result).toContain(id)
  })

  it('ignores unknown ids in the stored order', () => {
    expect(dockTabs({ order: ['nope' as DockTabId] })).toEqual(dockTabIdsInDefaultOrder())
  })
})

describe('registry integrity', () => {
  it('has unique ids and every id is reachable by the type guard', () => {
    expect(new Set(dockTabIdsInDefaultOrder()).size).toBe(dockTabIdsInDefaultOrder().length)
    for (const id of dockTabIdsInDefaultOrder()) expect(isDockTabId(id)).toBe(true)
  })

  it('has no chat entry — chat is the right-hand pane', () => {
    expect(isDockTabId('chat')).toBe(false)
  })

  it('points the history tab at its own settings page', () => {
    // The manager renders a gear for every tab that declares a category. A tab
    // whose settings page exists but is not declared here is unreachable from
    // the manager (the "双向可达" rule), which is how git history was missed.
    expect(DOCK_TAB_BY_ID.get('history')?.settingsCategory).toBe('gitHistory')
  })

  it('only the settings tab itself, the browser tab and connections have no settings page', () => {
    // 浏览器页签没有自己的设置页：它的唯一设置是总开关，那在「功能编排」里
    // （`feature: 'browser.enabled'`），和 PDF 译文、WebDAV 同一套做法。
    // 设备与服务页签也没有设置页：它的内容全部来自 /api/connections/*，
    // 没有可配置项（连接器配对、设备管理都在页签里）。
    const withoutPage = DOCK_TABS.filter((t) => !t.settingsCategory).map((t) => t.id)
    expect(withoutPage.sort()).toEqual(['browser', 'connections', 'settings'])
  })
})
