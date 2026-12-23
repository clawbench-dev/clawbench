import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: every left-panel tab shows its section glyph in its own header row on
 * narrow screens, and NONE of them repeats it on wide screens.
 *
 * Why the rule is inverted like that: wide screens have `PanelTitleBar`
 * (`App.vue`) — a 26dp row above the panel with the tab's glyph and name. The
 * header row below used to draw the same glyph again, so every tab showed its
 * icon twice. `web/css/components.css` now hides `.panel-header-icon` (and a
 * hosted app's picture icon, `.host-app-heading-icon`) whenever the
 * `.main-content.wide-screen` layout is on, and narrow layouts — where there is
 * no title bar — keep the header glyph as the only section mark.
 *
 * Two failure modes this test is here to stop:
 *   1. a tab's header row has no glyph at all, so on a phone the panel has no
 *      section identity (the browser tab and the git commit list were missing
 *      it);
 *   2. the glyph is hidden unconditionally (or NOT hidden on wide screens), so
 *      the icon disappears from every phone or shows twice on every desktop.
 *
 * The tab list is derived from the plugin manifests (the same glob the registry
 * uses), and the table below has to answer for every left-dock tab — a new tab
 * that forgets its header glyph fails the coverage assertion before it can
 * ship.
 */

interface PluginManifest {
  id?: string
  order?: number
  dockTab?: boolean
}

const PLUGIN_MODULES = import.meta.glob<{ default: PluginManifest }>(
  '@/plugins/*/plugin.ts',
  { eager: true },
)

/** Every left-dock tab id, derived from the manifests rather than hand-listed. */
function dockTabIdsFromManifests(): string[] {
  return Object.entries(PLUGIN_MODULES)
    .map(([path, mod]) => ({
      dir: path.match(/\/plugins\/([^/]+)\/plugin\.ts$/)?.[1] ?? '',
      plugin: mod?.default ?? {},
    }))
    .filter(
      (e) =>
        !!e.dir &&
        !!e.plugin.id &&
        typeof e.plugin.order === 'number' &&
        e.dir !== 'chat' &&
        e.plugin.dockTab !== false,
    )
    .map((e) => e.dir)
    .sort()
}

/**
 * Files that draw the section glyph for each left-dock tab's header row(s).
 *
 * Every file listed must contain `class="panel-header-icon"`. A tab whose
 * header is a shared breadcrumb lists THAT component (that is where the glyph
 * lives), plus a `DELEGATES` entry below asserting the tab pages really use
 * it — otherwise renaming the breadcrumb import would silently drop the icon.
 */
const TAB_HEADER_GLYPHS: Record<string, string[]> = {
  browse: ['src/components/file/FileManagerContent.vue'],
  view: ['src/components/file/FileHeader.vue', 'src/App.vue'],
  history: ['src/components/git/GitBreadcrumb.vue', 'src/components/git/GitCommitList.vue'],
  forge: [
    'src/components/forge/ForgePanelContent.vue',
    'src/components/forge/ForgeDetail.vue',
    'src/components/forge/ForgePipelineDetail.vue',
  ],
  browser: ['src/components/browser/BrowserPanel.vue'],
  tasks: ['src/components/task/TaskBreadcrumb.vue'],
  terminal: ['src/components/terminal/TerminalPanelContent.vue'],
  // The stats tab's header row is the shared PanelTabBar (it renders the glyph
  // wrapper itself); StatsTabHost only supplies the glyph through the slot.
  stats: ['src/components/common/PanelTabBar.vue'],
  mail: [
    'src/components/mail/MailPanel.vue',
    'src/components/mail/MailFolderBar.vue',
    'src/components/mail/MailReader.vue',
    'src/components/mail/MailCompose.vue',
  ],
  kb: ['src/components/kb/KnowledgePanel.vue'],
  selfimprove: ['src/components/selfimprove/SelfImprovePanel.vue'],
  live: [
    'src/components/live/MeetingList.vue',
    'src/components/live/MeetingCreate.vue',
    'src/components/live/MeetingJoin.vue',
    'src/components/live/MeetingDetail.vue',
    'src/components/live/MeetingStage.vue',
  ],
  share: ['src/components/share/ShareCenterPanel.vue'],
  proxy: ['src/components/proxy/ProxyPanelContent.vue'],
  workflow: ['src/components/workflow/WorkflowList.vue'],
  notifications: ['src/components/notifications/NotificationsPanelContent.vue'],
  workflow: ['src/components/workflow/WorkflowList.vue'],
  settings: [
    'src/components/settings/SettingsPage.vue',
    'src/components/settings/SettingsBreadcrumb.vue',
  ],
}

/**
 * Tabs whose header glyph lives in a shared child; each page/view that shows
 * that header must still render the child. Losing the child loses the icon on
 * a phone even though the table above still says the child has one.
 */
const DELEGATES: Array<{ file: string; uses: string }> = [
  { file: 'src/components/git/GitHistoryContent.vue', uses: '<GitBreadcrumb' },
  { file: 'src/components/git/GitHistoryDrawer.vue', uses: '<GitBreadcrumb' },
  { file: 'src/components/task/TaskListPage.vue', uses: '<TaskBreadcrumb' },
  { file: 'src/components/task/TaskDetailPage.vue', uses: '<TaskBreadcrumb' },
  { file: 'src/components/task/TaskFormPage.vue', uses: '<TaskBreadcrumb' },
  { file: 'src/components/task/TaskExecDetail.vue', uses: '<TaskBreadcrumb' },
  { file: 'src/components/settings/SettingsPage.vue', uses: '<SettingsBreadcrumb' },
  { file: 'src/components/settings/SettingsPage.vue', uses: 'class="panel-header-icon"' },
]

describe('panel section glyph: shown on narrow, hidden on wide', () => {
  const css = readWebFile('css/components.css')
  const baseRule = css.match(/\.panel-header-icon\s*\{([\s\S]*?)\}/)

  it('hides the header glyph (and a hosted app picture) only while the title bar is shown', () => {
    // `PanelTitleBar` renders under exactly this `.main-content.wide-screen`
    // flag (App.vue binds it to `isWideScreen`), so the two states cannot
    // disagree: whenever the glyph above exists, the duplicate below is hidden;
    // whenever it does not, the header's glyph stays.
    const hide = css.match(
      /\.main-content\.wide-screen \.col-left \.tab-panel \.panel-header-icon,\s*\.main-content\.wide-screen \.col-left \.tab-panel \.host-app-heading-icon\s*\{([\s\S]*?)\}/,
    )
    expect(
      hide,
      'components.css must hide the header glyph under .main-content.wide-screen only',
    ).not.toBeNull()
    expect(hide![1]).toMatch(/display:\s*none/)
  })

  it('keeps the glyph visible by default (narrow screens have no title bar)', () => {
    expect(baseRule, '.panel-header-icon rule must exist').not.toBeNull()
    expect(baseRule![1], 'the base rule must not hide the glyph').not.toMatch(
      /display:\s*none/,
    )
    expect(baseRule![1]).toMatch(/flex:\s*0 0 auto/)
    expect(baseRule![1]).toMatch(/align-self:\s*center/)
    // Circular accent tile (a real wrapper box), glyph one step larger than
    // the 14dp row icons, sized by its own rule.
    expect(baseRule![1]).toMatch(/display:\s*flex/)
    expect(baseRule![1]).toMatch(/border-radius:\s*50%/)
    expect(baseRule![1]).toMatch(/color:\s*var\(--accent-color\)/)
  })

  it('draws the glyph at 16dp inside a padded-free tile (no svg padding clipping)', () => {
    // The tile is a wrapper and the glyph a plain 16dp <svg>: padding on an
    // <svg> keeps its viewBox scale and clip box tied to the content box, which
    // some mobile WebViews round to whole pixels — the outermost stroke of the
    // glyph got shaved off inside an otherwise roomy circle. No padding here,
    // and the glyph is pinned to 16dp on its own rule.
    expect(baseRule![1], 'the tile must not use padding to inset the glyph').not.toMatch(
      /padding:/,
    )
    const svgRule = css.match(/\.panel-header-icon > svg\s*\{([\s\S]*?)\}/)
    expect(svgRule, '.panel-header-icon > svg rule must exist').not.toBeNull()
    expect(svgRule![1]).toMatch(/width:\s*calc\(16 \* var\(--dp\)\)/)
    expect(svgRule![1]).toMatch(/height:\s*calc\(16 \* var\(--dp\)\)/)
  })

  it('uses a slightly smaller accent tile in the title bar', () => {
    // The desktop title-bar mark is intentionally smaller than the panel header
    // mark.
    const bar = readWebFile('src/components/common/PanelTitleBar.vue')
    const icon = bar.match(/\.panel-title-bar__icon\s*\{([\s\S]*?)\}/)
    expect(icon, '.panel-title-bar__icon rule must exist').not.toBeNull()
    expect(icon![1]).toMatch(/border-radius:\s*50%/)
    expect(icon![1]).toMatch(/width:\s*calc\(24 \* var\(--dp\)\)/)
    expect(icon![1]).toMatch(/height:\s*calc\(24 \* var\(--dp\)\)/)
    expect(icon![1]).toMatch(
      /background:\s*color-mix\(in srgb,\s*var\(--accent-color\) 14%,\s*transparent\)/,
    )
    expect(icon![1]).toMatch(/color:\s*var\(--accent-color\)/)
    expect(bar).toMatch(
      /\.panel-title-bar__icon svg\s*\{[^}]*width:\s*calc\(14 \* var\(--dp\)\)/,
    )

    // A hosted app's picture icon takes the same tile (padding included).
    const frame = readWebFile('src/components/dock/HostAppFrame.vue')
    const img = frame.match(/\.host-app-heading-icon\s*\{([\s\S]*?)\}/)
    expect(img, '.host-app-heading-icon rule must exist').not.toBeNull()
    expect(img![1]).toMatch(/border-radius:\s*50%/)
    expect(img![1]).toMatch(/width:\s*calc\(26 \* var\(--dp\)\)/)
    expect(img![1]).toMatch(/padding:\s*calc\(5 \* var\(--dp\)\)/)
    expect(img![1]).toMatch(
      /background:\s*color-mix\(in srgb,\s*var\(--accent-color\) 14%,\s*transparent\)/,
    )
  })

  it('draws the glyph larger than the ordinary header row icons', () => {
    // A 26dp tile holding a 16dp glyph: one step above the 14dp icons the same
    // header row uses for its buttons.
    const tile = baseRule![1].match(/width:\s*calc\((\d+) \* var\(--dp\)\)/)!
    expect(Number(tile[1])).toBe(26)
    const svgRule = css.match(/\.panel-header-icon > svg\s*\{([\s\S]*?)\}/)!
    const glyph = svgRule[1].match(/width:\s*calc\((\d+) \* var\(--dp\)\)/)!
    expect(Number(glyph[1])).toBe(16)
    expect(Number(glyph[1])).toBeGreaterThan(14)
  })

  it('does not hide it through a different selector', () => {
    // The hide must stay scoped to the wide-screen layout: a bare
    // `.tab-panel .panel-header-icon { display: none }` would blank every
    // phone header too.
    const hides = [...css.matchAll(/([^{}]+)\{[^}]*display:\s*none[^}]*\}/g)]
      .map((m) => m[1])
      .filter((sel) => /panel-header-icon|host-app-heading-icon/.test(sel))
    expect(hides).toHaveLength(1)
    expect(hides[0]).toContain('.main-content.wide-screen')
  })

  it('covers every left-dock tab declared by the plugin manifests', () => {
    // The table is the guard's coverage statement: add a plugin, and this
    // fails until its header glyph is registered (or the omission is a
    // conscious decision made here).
    expect(Object.keys(TAB_HEADER_GLYPHS).sort()).toEqual(dockTabIdsFromManifests())
  })

  for (const [tab, files] of Object.entries(TAB_HEADER_GLYPHS)) {
    it(`${tab} draws the section glyph in its header`, () => {
      for (const file of files) {
        expect(
          readWebFile(file),
          `${file} must render class="panel-header-icon" for the ${tab} tab`,
        ).toContain('class="panel-header-icon"')
      }
    })
  }

  it('keeps the tabs that delegate their glyph to a shared breadcrumb connected', () => {
    for (const { file, uses } of DELEGATES) {
      expect(
        readWebFile(file),
        `${file} must keep using ${uses} — it is where the header glyph lives`,
      ).toContain(uses)
    }
  })

  it('gives the hosted-app header the same glyph pair (picture, or Boxes fallback)', () => {
    // A hosted app's icon is an image, not a lucide glyph: it is the same
    // duplicate of the title bar's image, so the hide rule covers it too.
    const frame = readWebFile('src/components/dock/HostAppFrame.vue')
    expect(frame).toContain('class="host-app-heading-icon"')
    expect(frame).toContain('class="panel-header-icon"')
  })

  it('keeps a header row in the empty states of the mail and forge tabs', () => {
    // Both panels used to draw only the centred EmptyState (skeleton while
    // loading) — no header row at all, so on a phone those tabs had no section
    // identity. They now render the same header row (glyph + tab title) above
    // the empty state; the guard pins the glyph inside that row.
    const mail = readWebFile('src/components/mail/MailPanel.vue')
    expect(mail, 'the mail header row must exist').toContain('class="mail-empty-header"')
    expect(mail).toMatch(
      /class="mail-empty-header"[\s\S]{0,200}class="panel-header-icon"/,
    )
    expect(mail).toMatch(/class="mail-empty-header"[\s\S]{0,300}t\('nav\.mail'\)/)

    const forge = readWebFile('src/components/forge/ForgePanelContent.vue')
    // The row must be gated on the same two states that have no full header:
    // no project, or not bound (and not still loading).
    expect(forge).toMatch(
      /v-if="!projectPath \|\| \(!items\.isBound\.value && !items\.loading\.value\)"[\s\S]{0,120}class="forge-header/,
    )
    expect(forge).toMatch(
      /class="forge-header forge-header--state"[\s\S]{0,300}class="panel-header-icon"/,
    )
  })
})
