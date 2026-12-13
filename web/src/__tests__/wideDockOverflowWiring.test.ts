import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The wide-screen vertical dock used to render every tab inline and let the
 * rail scroll, so on a short window the bottom tabs simply ran past the edge
 * with no way to reach them (the scrollbar is hidden). It now measures its own
 * HEIGHT and folds the entries that do not fit into a flyout menu — the same
 * measured split the narrow bottom dock uses, on the other axis.
 *
 * App.vue has no component test (its tests read it as source text), and the
 * regression is silent: rendering everything inline still "works" on tall
 * windows, it just loses the tail on short ones.
 */
describe('wide dock height overflow', () => {
  const app = readWebFile('src/App.vue')
  const template = app.slice(0, app.indexOf('\n<script setup'))
  const wideTemplate = template.slice(
    template.indexOf('class="wide-dock"'),
    template.indexOf('class="content-area"'),
  )

  it('measures the rail vertically with no pinned entry', () => {
    const start = app.indexOf('const wideDockRef')
    expect(start, 'wide dock overflow setup not found').toBeGreaterThan(-1)
    const body = app.slice(start, start + 700)
    expect(body).toContain('useDockOverflow(')
    expect(body).toContain('wideDockRef.value')
    expect(body).toContain("direction: 'vertical'")
    // The rail has no chat button; every entry takes part in the split.
    expect(body).toContain('primaryCount: 0')
    // Runtime apps participate too, or they would be the ones pushed off-screen.
    // They now arrive through the shared `visibleDockTabs` (installed apps are
    // orderable like tabs, so their ids go in via `extraIds`) instead of being
    // appended to the wide dock's own list — one derivation for both docks.
    const tabs = app.slice(app.indexOf('const visibleDockTabs'))
    expect(tabs.slice(0, 700)).toContain(
      'extraIds: dockHostAppEntries.value.map((a) => hostAppTabId(a.id))',
    )
    expect(body).toContain('() => visibleDockTabs.value')
  })

  it('binds the measured element to the rail, not the bottom dock', () => {
    expect(wideTemplate).toContain('ref="wideDockRef"')
    expect(wideTemplate).toContain('class="wide-dock-center"')
  })

  it('renders the overflow button and a side flyout for the folded tabs', () => {
    // Gated on the layout as well: both docks stay mounted, and only the
    // visible one may own a `.dock-overflow-btn`.
    expect(wideTemplate).toContain('isWideScreen && wideShowOverflowButton')
    expect(wideTemplate).toContain('toggleWideOverflowMenu')
    expect(template).toContain('v-if="wideOverflowMenuOpen"')
    expect(template).toContain('v-for="entry in widePopupEntries"')
    // Opens beside the rail, not above a bottom bar.
    expect(template).toContain('dock-overflow-popup--side')
    expect(app).toContain('wideOverflowPopupStyle')
  })

  it('keeps the flyout on the left pane\'s active tab', () => {
    // The wide dock tracks `leftTab`; `activeTab` is 'chat' whenever the right
    // pane has focus, so comparing against it would highlight nothing.
    const popup = template.slice(
      template.indexOf('v-if="wideOverflowMenuOpen"'),
      template.indexOf('Download progress'),
    )
    expect(popup).toContain(':active="leftTab === entry.tab"')
    expect(popup).not.toContain('activeTab === entry.tab')
  })

  it('re-measures when the rail becomes visible and stops on unmount', () => {
    const watcher = app.slice(app.indexOf('watch(isWideScreen'), app.indexOf('registerWideScreenCallbacks({'))
    expect(watcher).toContain('startWideDockResize()')
    expect(watcher).toContain('wideOverflowMenuOpen.value = false')
    expect(app).toContain('stopWideDockResize()')
  })

  it('no longer claims the rail renders every tab inline', () => {
    const css = app.slice(app.indexOf('.wide-dock-center {'))
    expect(css.slice(0, 700)).not.toContain('All tabs are always rendered inline')
  })
})
