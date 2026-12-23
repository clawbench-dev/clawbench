import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: the panel's window controls have a row of their own.
 *
 * They used to be overlaid on the panel's OWN header row (App.vue's
 * `.panel-head` over `.col-left`), which meant every header had to reserve a
 * 52dp corner with `padding-right` and remember to do so — and any header that
 * changed height or forgot the reservation rendered under the translucent
 * cluster. They now live in the left panel's own title bar (`PanelTitleBar`):
 * one narrow row above the panel holding the tab's glyph, its centred name and
 * the two controls. The panel's header below owns its whole row and reserves
 * nothing.
 *
 * What this pins:
 *   - the bar is rendered once, by App.vue, above the panel body, wide-screen
 *     only — and no panel view renders its own copy of the controls;
 *   - the bar is SHORTER than `--header-height` (it is window chrome, not the
 *     page's toolbar);
 *   - the controls sit in the bar's flow (no absolute positioning), so nothing
 *     can be drawn over or under them;
 *   - the header-row reservation rule is gone and must not come back.
 *
 * Source-level assertions because mounting App.vue means mounting the app; the
 * invariants here are structural.
 */
const HEADERS = [
  '.dir-toolbar',
  '.file-header-bar',
  '.view-empty-header',
  '.settings-page__header',
  '.share-header',
  '.forge-header',
  '.list-header',
  '.detail-header',
  '.form-header',
  '.exec-detail-header',
  '.drilldown-header',
  '.proxy-header',
  '.meeting-header',
  '.live-panel__header',
  '.mail-bar',
  '.mail-empty-header',
  '.mail-reader__head',
  '.mail-compose__head',
  '.panel-tab-bar',
  '.terminal-tab-bar',
  '.terminal-empty-header',
  '.browser-header',
]

const PANEL_VIEWS = [
  'src/components/file/FileManagerContent.vue',
  'src/components/file/FileHeader.vue',
  'src/components/git/GitCommitList.vue',
  'src/components/git/GitHistoryContent.vue',
  'src/components/live/MeetingList.vue',
  'src/components/live/MeetingCreate.vue',
  'src/components/live/MeetingJoin.vue',
  'src/components/live/MeetingDetail.vue',
  'src/components/live/MeetingStage.vue',
  'src/components/mail/MailFolderBar.vue',
  'src/components/mail/MailReader.vue',
  'src/components/mail/MailCompose.vue',
  'src/components/share/ShareCenterPanel.vue',
  'src/components/proxy/ProxyPanelContent.vue',
  'src/components/terminal/TerminalPanelContent.vue',
  'src/components/forge/ForgePanelContent.vue',
  'src/components/task/TaskListPage.vue',
  'src/components/task/TaskDetailPage.vue',
  'src/components/task/TaskFormPage.vue',
  'src/components/task/TaskExecDetail.vue',
  'src/components/notifications/NotificationsPanelContent.vue',
  'src/components/stats/StatsTabHost.vue',
  'src/components/settings/SettingsPage.vue',
]

/**
 * The declaration block of the first rule whose selector is exactly `.cls`
 * inside a component's `<style>` block. The template is skipped because SFC
 * interpolations contain braces the rule regex would mis-parse.
 */
function headerRule(sfc: string, cls: string): string {
  const style = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)?.[1] ?? ''
  const clean = style.replace(/\/\*[\s\S]*?\*\//g, '')
  const m = clean.match(new RegExp(`\\.${cls}\\s*\\{([^}]*)\\}`))
  return m ? m[1] : ''
}

describe('the window controls have a title bar of their own', () => {
  const APP = readWebFile('src/App.vue')
  const BAR = readWebFile('src/components/common/PanelTitleBar.vue')

  it('renders the bar once, above the panel body', () => {
    expect(APP).toContain('<PanelTitleBar')
    // The bar is a row of the panel column, and the panels live in the body
    // below it — not under an absolutely positioned overlay.
    const barAt = APP.indexOf('<PanelTitleBar')
    const bodyAt = APP.indexOf('class="col-left-body"')
    expect(barAt, 'App.vue must render the title bar').toBeGreaterThan(-1)
    expect(bodyAt, 'the panels must sit in .col-left-body').toBeGreaterThan(barAt)
    // The old overlay is gone: one row, no shared head cell on the header.
    expect(APP).not.toContain('class="panel-head"')
    expect(APP).not.toContain('<PanelWindowControls')
    // The panels' positioning ancestor is the body, so they start below the
    // bar instead of under it.
    expect(headerRule(APP, 'col-left-body')).toMatch(/position:\s*relative/)
    expect(headerRule(APP, 'col-left-body')).toMatch(/flex:\s*1/)
  })

  it('puts the tab glyph, centred name and controls in one wide-screen row', () => {
    expect(BAR).toContain('v-if="isWideScreen"')
    expect(BAR).toContain('class="panel-title-bar__icon"')
    expect(BAR).toContain('class="panel-title-bar__title"')
    expect(BAR).toContain('<PanelWindowControls />')
    const rule = headerRule(BAR, 'panel-title-bar')
    // Three grid columns with the name in the middle, the two side tracks equal
    // so the name stays optically centred.
    expect(rule).toMatch(/display:\s*grid/)
    expect(rule).toMatch(/grid-template-columns:\s*minmax\(0,\s*1fr\)\s+minmax\(0,\s*auto\)\s+minmax\(0,\s*1fr\)/)
    expect(rule).toMatch(/height:\s*var\(--panel-title-bar-height\)/)
  })

  it('is shorter than a panel header', () => {
    // The bar is window chrome ("which panel is this"), not the page's
    // toolbar: it must read as a thinner strip above the 36dp header.
    const vars = readWebFile('css/variables.css')
    const bar = vars.match(/--panel-title-bar-height:\s*calc\((\d+)\s*\*\s*var\(--dp\)\)/)
    const header = vars.match(/--header-height:\s*calc\((\d+)\s*\*\s*var\(--dp\)\)/)
    expect(bar, '--panel-title-bar-height must be a --dp multiple').not.toBeNull()
    expect(header, '--header-height must be a --dp multiple').not.toBeNull()
    // 28dp: the 26dp icon tile must sit inside the bar with a hair of air.
    expect(Number(bar![1])).toBe(28)
    expect(Number(bar![1])).toBeLessThan(Number(header![1]))
  })
})

describe('no panel header reserves a corner for the controls', () => {
  const css = readWebFile('css/components.css')

  it('has no wide-screen reservation rule', () => {
    // The overlay is gone, so the rule that padded every header's right end by
    // two control cells is gone with it. Bringing it back would leave a bare
    // strip at the right of every header (and imply an overlay on top of it).
    expect(css).not.toMatch(/\.col-left--chrome/)
    expect(css).not.toMatch(/padding-right:\s*calc\(52 \* var\(--dp\)/)
  })

  it('keeps the window controls in flow inside the title bar', () => {
    // Absolutely positioning them was what made every header reserve a corner.
    const controls = readWebFile('src/components/common/PanelWindowControls.vue')
    const rule = controls.match(/\.panel-window-controls\s*\{([\s\S]*?)\}/)
    expect(rule, '.panel-window-controls rule must exist').not.toBeNull()
    expect(rule![1]).not.toMatch(/position:\s*absolute/)
    expect(rule![1]).toMatch(/justify-self:\s*end/)
    // No tinted block behind them any more either: they sit on the bar's own
    // surface like any other button in a row.
    expect(rule![1]).not.toMatch(/background:/)
  })

  it('makes each control a small cell sized for the short bar', () => {
    const controls = readWebFile('src/components/common/PanelWindowControls.vue')
    const button = controls.match(/\.panel-control\s*\{[^}]*width:\s*calc\((\d+)\s*\*\s*var\(--dp\)\)/)
    expect(button, 'the button width must be expressed in design px').not.toBeNull()
    expect(Number(button![1])).toBe(20)
    const decls = headerRule(controls, 'panel-control')
    expect(decls).toMatch(/height:\s*calc\(var\(--panel-title-bar-height\)/)
  })
})

describe('one panel header row', () => {
  const APP = readWebFile('src/App.vue')

  it('uses one horizontal inset token for every header in both layouts', () => {
    const css = readWebFile('css/components.css')
    const rule = css.match(/\.col-left \.tab-panel :is\(([\s\S]*?)\)\s*\{([\s\S]*?)\}/)
    expect(rule, 'the shared inset rule must exist').not.toBeNull()
    for (const cls of HEADERS) {
      expect(rule![1], `${cls} must share the inset`).toContain(cls)
    }
    expect(rule![2]).toMatch(/padding-left:\s*var\(--panel-header-pad-x\)/)
    expect(rule![2]).toMatch(/padding-right:\s*var\(--panel-header-pad-x\)/)
    // ONE row height in both layouts, with the vertical padding reset: a header
    // that keeps 4dp of vertical padding renders taller than the token says.
    expect(rule![2]).toMatch(/height:\s*var\(--header-height\)/)
    expect(rule![2]).toMatch(/padding-top:\s*0/)
    expect(rule![2]).toMatch(/padding-bottom:\s*0/)
    expect(rule![2]).toMatch(/border-bottom:\s*1px solid var\(--border-color\)/)
    expect(rule![2]).toMatch(/flex-shrink:\s*0/)

    const vars = readWebFile('css/variables.css')
    expect(vars, 'the horizontal-inset token must be declared once').toMatch(
      /--panel-header-pad-x:\s*var\(--space-4\)/,
    )
    // The two panes sit side by side, so the dock headers' inset must stay the
    // same step as the chat title bar's horizontal padding — a wider value on
    // one of them reads as "that header is too roomy" even though both are
    // internally consistent.
    const app = readWebFile('src/App.vue')
    const chatTitle = app.match(/\.chat-title-bar\s*\{([\s\S]*?)\}/)
    expect(chatTitle, '.chat-title-bar rule must exist').not.toBeNull()
    expect(chatTitle![1]).toMatch(/padding:\s*var\(--space-1\) var\(--space-4\)/)
    expect(vars, 'the row-height token must be declared once').toMatch(
      /--header-height:\s*calc\(36 \* var\(--dp\)\)/,
    )
  })

  it('paints every header with the same surface in both layouts', () => {
    // Each panel's own header rule used to decide the colour on narrow screens
    // (`--bg-primary` for kb/forge/tasks/proxy/settings/share, nothing at all
    // for mail/meeting/file). One surface everywhere now.
    const css = readWebFile('css/components.css')
    const rule = css.match(/\.col-left \.tab-panel :is\(([\s\S]*?)\)\s*\{([\s\S]*?)\}/)
    expect(rule, 'the shared header rule must exist').not.toBeNull()
    for (const cls of HEADERS) {
      expect(rule![1], `${cls} must share the header surface`).toContain(cls)
    }
    expect(rule![2]).toMatch(/background:\s*var\(--bg-secondary\)/)
  })

  it('keeps the empty-state header row in narrow mode too', () => {
    // The empty state has no toolbar of its own, so it must carry the row
    // geometry itself — otherwise narrow screens render its title flush against
    // the panel edge with no surface and no divider. Its left inset comes from
    // the shared token rule, not from this block.
    const rule = APP.match(/\.view-empty-header\s*\{([\s\S]*?)\}/)
    expect(rule, '.view-empty-header rule must exist').not.toBeNull()
    expect(rule![1]).toMatch(/height:\s*var\(--header-height\)/)
    expect(rule![1]).toMatch(/background:\s*var\(--bg-secondary\)/)
    expect(rule![1]).toMatch(/border-bottom:\s*1px solid var\(--border-color\)/)
  })

  it('gives the section glyph one shared style for every header', () => {
    const css = readWebFile('css/components.css')
    const icon = css.match(/\.panel-header-icon\s*\{([\s\S]*?)\}/)
    expect(icon, '.panel-header-icon rule must exist').not.toBeNull()
    expect(icon![1]).toMatch(/flex:\s*0 0 auto/)
    expect(icon![1]).toMatch(/align-self:\s*center/)
    // One circular accent tile for the tab's own mark: a 26dp wrapper with a
    // plain 16dp glyph inside (one step larger than the ordinary 14dp row
    // icons, so it reads as an identity badge, not another toolbar button).
    expect(icon![1]).toMatch(/display:\s*flex/)
    expect(icon![1]).toMatch(/align-items:\s*center/)
    expect(icon![1]).toMatch(/justify-content:\s*center/)
    expect(icon![1]).toMatch(/width:\s*calc\(26 \* var\(--dp\)\)/)
    expect(icon![1]).toMatch(/height:\s*calc\(26 \* var\(--dp\)\)/)
    expect(icon![1]).toMatch(/border-radius:\s*50%/)
    expect(icon![1]).toMatch(
      /background:\s*color-mix\(in srgb,\s*var\(--accent-color\) 14%,\s*transparent\)/,
    )
    expect(icon![1]).toMatch(/color:\s*var\(--accent-color\)/)
    // No padding on the tile — padding on an <svg> is what clipped glyphs on
    // some mobile WebViews; the glyph is sized on its own rule instead.
    expect(icon![1], 'the tile must not size the glyph via padding').not.toMatch(/padding:/)
  })

  it('is not duplicated inside any panel view', () => {
    for (const file of PANEL_VIEWS) {
      expect(readWebFile(file), `${file} must not render the window controls`).not.toContain(
        'PanelWindowControls',
      )
    }
  })

  it('gives the mail rows the same height as every other header', () => {
    // The mail bar is a wrapper around its row, and the reader / composer
    // heads are rows of their own. All three used to size themselves (34dp for
    // the wrapper, ~28dp for the drill-down heads), so opening a mail made the
    // header shorter than the list toolbar it came from. Height and vertical
    // padding now come from the shared rule, and the wrapper's row fills it.
    const css = readWebFile('css/components.css')
    const shared = css.match(/\.col-left \.tab-panel :is\(([\s\S]*?)\)\s*\{([\s\S]*?)\}/)
    expect(shared, 'the shared header rule must exist').not.toBeNull()
    expect(shared![2]).toMatch(/height:\s*var\(--header-height\)/)
    expect(shared![2]).toMatch(/padding-top:\s*0/)
    expect(shared![2]).toMatch(/padding-bottom:\s*0/)

    const fill = readWebFile('src/components/mail/MailFolderBar.vue').match(
      /\.mail-bar__top,\s*\.mail-bar__search-row\s*\{([^}]*)\}/,
    )
    expect(fill, 'the mail row must fill the wrapper').not.toBeNull()
    expect(fill![1]).toMatch(/flex:\s*1 1 auto/)
  })

  it('keeps no header on a private row height', () => {
    // The magic values that used to live in these rules (file toolbar 32,
    // stats / mail 34, terminal 28) are exactly what made the header change
    // height between layouts and between a page and its drill-down.
    const cases: Array<[string, string]> = [
      ['src/components/file/FileManagerContent.vue', 'dir-toolbar'],
      ['src/components/common/PanelTabBar.vue', 'panel-tab-bar'],
      ['src/components/terminal/TerminalPanelContent.vue', 'terminal-tab-bar'],
      ['src/components/mail/MailFolderBar.vue', 'mail-bar'],
      ['src/components/mail/MailReader.vue', 'mail-reader__head'],
      ['src/components/mail/MailCompose.vue', 'mail-compose__head'],
    ]
    for (const [file, cls] of cases) {
      const decls = headerRule(readWebFile(file), cls)
      expect(decls, `.${cls} rule must exist in ${file}`).not.toBe('')
      expect(decls, `.${cls} must use the header token`).toMatch(
        /height:\s*var\(--header-height\)/,
      )
      expect(decls, `.${cls} must not carry a magic height`).not.toMatch(
        /height:\s*(calc\(|\d)/,
      )
    }
  })
})
