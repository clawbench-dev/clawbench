import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Design §1: the left column is ONE ordered list. There is no fixed head any
 * more — every tab (permanent ones and settings included) takes part in the
 * user's order — and the wide and narrow docks must render that same list, so
 * a tab can never sit in a different place depending on the viewport.
 *
 * App.vue has no component test (its only tests read it as source text), and
 * the risk here is silent: reintroducing a "primary head" would still render a
 * working dock, just one whose order disagrees with the manager.
 */
describe('dock renders a single ordered list', () => {
  const app = readWebFile('src/App.vue')
  const template = app.slice(0, app.indexOf('\n<script setup'))

  it('keeps no fixed-head concepts around', () => {
    for (const gone of [
      'primaryDockTabs',
      'secondaryDockTabs',
      'WIDE_SCREEN_PRIMARY_TABS',
      'visiblePrimaryTabs',
      'wideDockTabOrder',
    ]) {
      expect(app, `${gone} is a fixed-head leftover`).not.toContain(gone)
    }
  })

  it('renders exactly one loop in the wide dock, over the measured split', () => {
    const wide = template.slice(
      template.indexOf('class="wide-dock"'),
      template.indexOf('class="content-area"'),
    )
    // The wide rail now splits the same ordered list by available HEIGHT, so the
    // loop runs over the inline slice — still one loop, still the same order.
    expect(wide).toContain('v-for="tab in wideInlineTabs"')
    expect(wide.match(/v-for="tab in/g) ?? []).toHaveLength(1)
    expect(wide).not.toContain('v-for="tab in visibleDockTabs"')
  })

  it('does not hard-code the old head buttons in the narrow dock', () => {
    // browse / view / history used to be literal buttons before the overflow
    // area; a leftover would double-render them (once ordered, once pinned).
    expect(template).not.toContain('data-tab="browse"')
    expect(template).not.toContain('data-tab="view"')
    expect(template).not.toContain('data-tab="history"')
  })

  it('feeds the narrow overflow from the same list, with only chat pinned', () => {
    const start = app.indexOf('} = useDockOverflow(')
    expect(start, 'useDockOverflow call not found').toBeGreaterThan(-1)
    const body = app.slice(start, start + 900)
    expect(body).toContain('visibleDockTabs.value')
    expect(body).toContain('primaryCount: 1')
    // The overflow row renders the same ids through the ONE button: plugins and
    // runtime apps are the same kind of entry now (`resolveDockEntry`).
    expect(template).toContain('v-for="tab in inlineOverflowTabs"')
    expect(template).toContain('<DockTabButton')
    expect(template).not.toContain('<HostAppTabButton')
  })

  it('positions both active indicators from the rendered order', () => {
    // Runtime apps are drawn after the plugin tabs by the same column, so the
    // indicator's list must include them or `indexOf(leftTab)` is -1 and the
    // highlight jumps to the first entry when an app is active.
    const wideStart = app.indexOf('const wideDockRenderedTabs')
    expect(wideStart, 'wide dock render list not found').toBeGreaterThan(-1)
    const wideList = app.slice(wideStart, wideStart + 500)
    expect(wideList).toContain('wideInlineTabs.value')
    expect(wideList).toContain('wideSingleDirectTab.value')

    const wideIndex = app.indexOf('const wideDockActiveIndex')
    expect(wideIndex).toBeGreaterThan(-1)
    const wideIndexBody = app.slice(wideIndex, wideIndex + 300)
    expect(wideIndexBody).toContain('wideDockRenderedTabs.value.indexOf(leftTab.value)')
    // A tab folded into the flyout must highlight the overflow button instead
    // of falling back to the first entry (same rule as the bottom dock).
    expect(wideIndexBody).toContain('wideShowOverflowButton.value')

    const narrowStart = app.indexOf('const dockActiveIndex')
    expect(narrowStart).toBeGreaterThan(-1)
    expect(app.slice(narrowStart, narrowStart + 260)).toContain('allInlineOverflowTabs.value')
  })

  it('registers runtime app ids so the wide dock can switch to them', () => {
    // The wide dock renders app entries next to the plugin tabs, but those
    // ids (`app:<id>`) are not in the plugin registry. Without `isKnownTab`,
    // switchLeftTab logs "ignored unknown tab" and the click does nothing.
    const start = app.indexOf('registerWideScreenCallbacks({')
    expect(start, 'registerWideScreenCallbacks call not found').toBeGreaterThan(-1)
    const body = app.slice(start, start + 900)
    expect(body).toContain('isKnownTab')
    expect(body).toContain('hostAppIdFromTabId(tab)')
    expect(body).toContain('dockHostAppEntries.value.some')
  })

  it('routes every dock click through one shared entry point', () => {
    // Both layouts draw the same list, so a click must mean the same thing:
    // plugin click hook + switchTab (guards, navigation origin, runtime apps).
    // The wide dock used to call switchLeftTab directly and skipped all of it.
    const clicks = app.match(/@click="activateDockTab\(/g) ?? []
    // narrow inline row + single-direct item. Plugins and runtime apps are the
    // same button now, so one template site covers both.
    expect(clicks.length).toBeGreaterThanOrEqual(2)

    const start = app.indexOf('function handleWideDockTabClick')
    expect(start, 'wide dock click handler not found').toBeGreaterThan(-1)
    const body = app.slice(start, start + 1200)
    expect(body).toContain('activateDockTab(tab)')
    expect(body, 'wide dock bypasses the shared switch path').not.toContain('switchLeftTab(tab)')
  })

  it('restores a remembered runtime app instead of falling back to browse', () => {
    // resolvePanelTab only knows compile-time dock tabs and returns 'browse' for
    // anything else, so a project left on an app came back on the file manager —
    // AND applyProjectPanel writes the result back, so the choice was lost
    // permanently. The remembered id must be recognized as an app before that.
    const start = app.indexOf('function applyProjectPanel')
    expect(start, 'applyProjectPanel not found').toBeGreaterThan(-1)
    const body = app.slice(start, start + 900)
    expect(body).toContain('dockHostAppByTabId(remembered')
    // The app test must run BEFORE resolvePanelTab, not after it.
    expect(body.indexOf('dockHostAppByTabId(remembered')).toBeLessThan(
      body.indexOf('resolvePanelTab('),
    )
  })

  it('recognizes runtime apps when the remembered panel is applied', () => {
    // applyPanelTab is the shared landing path (cold start + project switch).
    // Routing an app straight into switchLeftTab without this check made it an
    // unknown tab: logged and dropped, so the column stayed where it was.
    const start = app.indexOf('function applyPanelTab')
    expect(start, 'applyPanelTab not found').toBeGreaterThan(-1)
    const body = app.slice(start, start + 500)
    expect(body).toContain('isDockTabId(tab) || dockHostAppByTabId(tab)')
  })

  it('has the app list when the remembered panel is restored', () => {
    // Both landing paths must reach applyProjectPanel with the project-scoped
    // app list already loaded, or a remembered app id is unrecognizable and the
    // 'browse' fallback is written back over the user's choice.
    //
    // Project switch: the list is cleared when leaving the old project, so the
    // restore has to await the fetch instead of only firing it.
    const switchStart = app.indexOf('const appList = loadHostApps()')
    expect(switchStart, 'project switch no longer keeps the app-list promise').toBeGreaterThan(-1)
    // 这段从取清单一直走到落地面板，中间隔着会话初始化与工作区还原。
    const switchBody = app.slice(switchStart, switchStart + 6000)
    const applyAt = switchBody.indexOf('applyProjectPanel(resolvedProjectPath)')
    expect(applyAt, 'applyProjectPanel call not found after app-list fetch').toBeGreaterThan(-1)
    expect(
      switchBody.slice(0, applyAt),
      'project switch applies the panel before the app list lands',
    ).toContain('await appList')

    // Cold start: the fetch used to happen only after `isAuthenticated` flipped,
    // i.e. after this whole function had already restored the panel.
    //
    // Both fetches are independent and must be awaited together (Promise.all
    // in either order); what matters is that applyProjectPanel runs only after
    // that await settles, so the project-scoped app list is already in the
    // store when it tries to recognize a remembered `app:<id>`.
    const initStart = app.indexOf('async function initializeApp()')
    expect(initStart, 'initializeApp not found').toBeGreaterThan(-1)
    const initBody = app.slice(initStart, initStart + 8000)
    const initApplyAt = initBody.indexOf('applyProjectPanel(store.state.projectRoot)')
    expect(initApplyAt, 'cold-start applyProjectPanel not found').toBeGreaterThan(-1)
    const beforeApply = initBody.slice(0, initApplyAt)
    expect(
      beforeApply,
      'cold start restores the panel before the app list lands',
    ).toMatch(
      /await\s+Promise\.all\(\s*\[\s*(?:restoreProjectWorkspace\(\),\s*loadHostApps\(\)|loadHostApps\(\),\s*restoreProjectWorkspace\(\)),?\s*\]\s*,?\s*\)/,
    )
  })
})
