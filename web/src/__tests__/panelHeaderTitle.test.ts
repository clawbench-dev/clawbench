import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: a panel header's own copy of the tab's NAME is hidden on wide screens
 * (the same duplicate the glyph rule in panelSectionGlyph.test.ts removes).
 *
 * Wide screens render `PanelTitleBar` above the panel: tab glyph + centred tab
 * name. The panel header below also printed the tab's name (待办 / 知识库 /
 * 工作流 / 端口映射 / …), so every tab said its own name twice, stacked.
 * Narrow screens have no title bar, so the header keeps its name there — the
 * hide is scoped to `.main-content.wide-screen .col-left .tab-panel` exactly
 * like the glyph rule.
 *
 * The class is `panel-header-title`, put on the span that carries the tab's
 * NAME only. A breadcrumb root that doubles as the way back (task detail, git
 * drill-down, settings drill-down) or a drill-down page's own title (meeting
 * detail, mail reader subject) is NOT marked with it.
 */

/** Files whose header prints the tab name, and the title text they print. */
const TAB_TITLE_HEADERS: Array<{ file: string; text: string }> = [
  { file: 'src/components/todo/TodoPanel.vue', text: "t('nav.todos')" },
  { file: 'src/components/kb/KnowledgePanel.vue', text: "t('nav.knowledgeBase')" },
  { file: 'src/components/workflow/WorkflowList.vue', text: "t('nav.workflow')" },
  { file: 'src/components/proxy/ProxyPanelContent.vue', text: "t('nav.portForward')" },
  { file: 'src/components/share/ShareCenterPanel.vue', text: "t('nav.share')" },
  { file: 'src/components/notifications/NotificationsPanelContent.vue', text: "t('nav.notifications')" },
  { file: 'src/components/selfimprove/SelfImprovePanel.vue', text: "t('nav.selfImprove')" },
  { file: 'src/components/settings/SettingsPage.vue', text: "t('nav.settings')" },
  { file: 'src/components/live/MeetingList.vue', text: "t('nav.meeting')" },
  { file: 'src/components/live/MeetingStage.vue', text: "t('nav.meeting')" },
  { file: 'src/components/mail/MailPanel.vue', text: "t('nav.mail')" },
  { file: 'src/components/terminal/TerminalPanelContent.vue', text: "t('terminal.title')" },
  { file: 'src/components/forge/ForgePanelContent.vue', text: 't(forgeTabTitleKey(forgePlatform))' },
  { file: 'src/components/dock/HostAppFrame.vue', text: '{{ app.name }}' },
]

describe('panel header title: shown on narrow, hidden on wide', () => {
  const css = readWebFile('css/components.css')

  it('hides the header title only while the title bar is shown', () => {
    const hide = css.match(
      /\.main-content\.wide-screen \.col-left \.tab-panel \.panel-header-title\s*\{([\s\S]*?)\}/,
    )
    expect(
      hide,
      'components.css must hide .panel-header-title under .main-content.wide-screen only',
    ).not.toBeNull()
    expect(hide![1]).toMatch(/display:\s*none/)
  })

  it('does not hide the title through a different selector', () => {
    // A bare `.tab-panel .panel-header-title { display: none }` would blank
    // every phone header too (narrow screens have no title bar).
    const hides = [...css.matchAll(/([^{}]+)\{[^}]*display:\s*none[^}]*\}/g)]
      .map((m) => m[1])
      .filter((sel) => /panel-header-title/.test(sel))
    expect(hides).toHaveLength(1)
    expect(hides[0]).toContain('.main-content.wide-screen')
  })

  it('marks the tab-name span in every panel header that prints it', () => {
    for (const { file, text } of TAB_TITLE_HEADERS) {
      const source = readWebFile(file)
      const at = source.indexOf(text)
      expect(at, `${file} must still print ${text}`).toBeGreaterThan(-1)
      // The class rides on the same element as the title text (within the tag
      // that opens right before it).
      const tagStart = source.lastIndexOf('<', at)
      const tag = source.slice(tagStart, at)
      expect(
        tag,
        `${file}: the element printing ${text} must carry panel-header-title`,
      ).toContain('panel-header-title')
    }
  })

  it('keeps the task breadcrumb root as a title only on the list page', () => {
    // On the list page the root crumb is the tab name (duplicate of the title
    // bar) → hidden on wide. On a drill-down page the same crumb is the way
    // back to the list, so it must stay visible.
    const crumb = readWebFile('src/components/task/TaskBreadcrumb.vue')
    expect(crumb).toMatch(/'panel-header-title':\s*isList/)
  })
})
