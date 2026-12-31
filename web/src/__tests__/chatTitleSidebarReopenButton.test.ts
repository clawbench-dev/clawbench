import { describe, it, expect } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: collapsing the pinned session sidebar must not leave the user with no
 * way back inside the chat column. The bar gets a "show session list" button,
 * rendered ONLY while the sidebar is closed (its own header already carries the
 * close (X) when open, so an always-on toggle would show two controls for one
 * panel).
 *
 * App.vue is the whole application and has no mount test, and the icon is a
 * component tag rather than a literal in the bundle, so this is asserted at the
 * source level (same approach as chatTitleRenameButton.test.ts).
 */
describe('chat title bar session-sidebar re-open button', () => {
  const APP = 'src/App.vue'

  /** Slice the `.chat-title-bar` block out of the template, bounded by the chat
   *  TabPanel that follows it, so the assertions cannot match anything else. */
  function titleBarBlock(src: string): string {
    const open = src.indexOf('<div class="chat-title-bar"')
    expect(open, '.chat-title-bar must exist').toBeGreaterThan(-1)
    const close = src.indexOf('<TabPanel class="chat-tab-panel"', open)
    expect(close, '.chat-title-bar must be followed by the chat TabPanel').toBeGreaterThan(open)
    return src.slice(open, close)
  }

  /** Just the re-open button, so the pencil's margin-left:auto cannot satisfy
   *  the ordering assertions below. */
  function sidebarButtonBlock(src: string): string {
    const start = src.indexOf('data-action="open-session-sidebar"')
    expect(start, 'the re-open button must exist').toBeGreaterThan(-1)
    const btnStart = src.lastIndexOf('<button', start)
    const btnEnd = src.indexOf('</button>', start)
    expect(btnStart).toBeGreaterThan(-1)
    expect(btnEnd).toBeGreaterThan(start)
    return src.slice(btnStart, btnEnd)
  }

  it('is hidden while the sidebar is open, and on narrow screens', () => {
    const block = sidebarButtonBlock(titleBarBlock(readWebFile(APP)))

    expect(block).toContain('v-if="isWideScreen && !sessionSidebar.open.value"')
  })

  it('sits to the RIGHT of the rename pencil', () => {
    const block = titleBarBlock(readWebFile(APP))
    const reopen = block.indexOf('data-action="open-session-sidebar"')
    const rename = block.indexOf('data-action="rename-session"')

    expect(reopen).toBeGreaterThan(-1)
    expect(rename).toBeGreaterThan(-1)
    expect(reopen).toBeGreaterThan(rename)
  })

  it('re-opens the pinned sidebar through the shared composable', () => {
    const block = sidebarButtonBlock(titleBarBlock(readWebFile(APP)))

    // openSidebar() (not toggleSidebar()) so a double click can never close it.
    expect(block).toContain('@click.stop="sessionSidebar.openSidebar()"')
  })

  it('uses the PanelLeftOpen icon and is labelled for accessibility', () => {
    const src = readWebFile(APP)
    const block = sidebarButtonBlock(titleBarBlock(src))

    expect(block).toContain('<PanelLeftOpen')
    // Icon-only: a title is required for hover and screen readers, and the
    // label must also be mirrored into aria-label.
    expect(block).toContain(':title="t(\'session.openSidebar\')"')
    expect(block).toContain(':aria-label="t(\'session.openSidebar\')"')
    // …and the icon must actually be imported, or the template fails to render.
    expect(src).toMatch(/import\s*\{[^}]*\bPanelLeftOpen\b[^}]*\}\s*from\s*'lucide-vue-next'/)
  })

  it('takes the push-to-the-right whether or not the pencil is present', () => {
    const src = readWebFile(APP)
    const start = src.indexOf('.chat-title-sidebar-btn {')
    expect(start, '.chat-title-sidebar-btn rule must exist').toBeGreaterThan(-1)
    const end = src.indexOf('}', start)

    expect(src.slice(start, end)).toContain('margin-left: auto')
    // It is the ONLY right-edge control: the title button follows the content,
    // so there is no override rule cancelling the push when both are present.
    const nameBtn = src.indexOf('.chat-title-name-btn {')
    const nameBtnEnd = src.indexOf('}', nameBtn)
    expect(src.slice(nameBtn, nameBtnEnd)).not.toContain('margin-left: auto')
    // The old separate pencil button box (which shared the sidebar button's
    // class) is gone.
    expect(src).not.toContain('chat-title-edit-btn')
  })
})

describe('workflow run overview: controls split by kind (state / view / command / input)', () => {
  // 运行会话把输入栏整块藏掉之后，会话列表入口在聊天输入栏的 ActionBar 上（胶囊）。
  // 概览页：状态条放只读信息 + 模式 chip（交互式/无人值守）；查看快照在时间轴
  // 顶部工具行；底部命令栏（排在 ChatInputBar 之后，整块面板最底部）最左侧是
  // 会话列表入口（跟输入栏同一个 SessionListPill 组件），右侧是命令（暂停/继续/
  // 取消运行）；待开始的输入在时间轴顶部卡片。
  it('opens the session drawer from the shared ActionBar entry', () => {
    const panel = readWebFile('src/components/chat/ChatPanelContent.vue')
    expect(panel).toContain(`@open-session-tab="identity.openSessionTab"`)
    // 底栏挂在输入框之后：按钮栏是整块面板的最底部。
    expect(panel.indexOf('<WorkflowRunFooter')).toBeGreaterThan(panel.indexOf('<ChatInputBar'))

    // 标题栏右边那个临时入口已经删掉，也不再引入只为它用的图标。
    const app = readWebFile('src/App.vue')
    expect(app).not.toContain('data-action="open-session-list"')
    expect(app).not.toMatch(/import\s*\{[^}]*\bList\b[^}]*\}\s*from\s*'lucide-vue-next'/)
  })

  it('carries the snapshot entry and the mode chip on the left of the bottom command bar', () => {
    const src = readWebFile('src/components/workflow/WorkflowRunFooter.vue')
    expect(src).toContain('data-role="workflow-run-footer"')
    // 最左侧是会话列表入口：跟聊天输入栏同一个 SessionListPill 组件。
    expect(src).toContain('<SessionListPill')
    expect(src).toContain('@open="emit(\'open-session-list\')"')
    // 紧挨着会话列表的是「查看快照」与「交互式 / 无人值守」两颗描边轻按钮，
    // 它们排在右侧命令之前（DOM 顺序），样式也与实心 .fbtn 命令区分开。
    expect(src).toContain('data-action="workflow-view-snapshot"')
    expect(src).toContain('data-action="workflow-unattended"')
    expect(src).toContain('fbtn-ghost')
    const html = src
    expect(html.indexOf('data-action="workflow-view-snapshot"')).toBeLessThan(html.indexOf('data-action="workflow-run-cancel"'))
    expect(html.indexOf('data-action="workflow-unattended"')).toBeLessThan(html.indexOf('data-action="workflow-run-cancel"'))
    // 待开始输入仍在时间轴顶部卡片，不在底栏。
    expect(src).not.toContain('data-action="workflow-run-start"')
    // 运行面板自己不再渲染这条底栏（它包着消息区，排不到输入框下面）。
    const panel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(panel).not.toContain('data-role="workflow-run-footer"')
    expect(panel).not.toContain('wf-run-footer')
  })

  it('leaves the overview status bar with read-only info only (no chip, no commands, no session-list entry)', () => {
    const src = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    const barStart = src.indexOf('data-role="workflow-statusbar"')
    // 状态条模板内部还有 <template v-if=…>，按「默认视图」注释切出整块状态条。
    const barEnd = src.indexOf('<!-- 默认视图', barStart)
    expect(barStart).toBeGreaterThan(-1)
    expect(barEnd).toBeGreaterThan(barStart)
    const bar = src.slice(barStart, barEnd)
    // 模式 chip 已搬到面板底部的命令栏（整条运行级，只管这一次运行）。
    expect(bar).not.toContain('workflow-unattended')
    // 概览页没有输入栏，会话列表入口在底部命令栏最左侧（不在状态条上）。
    expect(bar).not.toContain('data-action="session"')
    expect(bar).not.toContain('workflow-session-list')
    // 命令不在状态条上。
    expect(bar).not.toContain('data-action="workflow-run-start"')
    expect(bar).not.toContain('data-action="workflow-run-resume"')
    expect(bar).not.toContain('data-action="workflow-run-pause"')
    expect(bar).not.toContain('data-action="workflow-run-cancel"')
    // 查看快照也在底部命令栏（不在状态条上）。
    expect(bar).not.toContain('data-action="workflow-view-snapshot"')
  })

  it('no longer hangs a mode chip on the node stage header (it lives in the bottom bar only)', () => {
    const header = readWebFile('src/components/workflow/WorkflowStageHeader.vue')
    expect(header).not.toContain('mode-chip')
    expect(header).not.toContain('workflow-unattended')
  })

  it('replaces the node-chat status line with the stage header', () => {
    const src = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(src).toContain('<WorkflowStageHeader')
    // 旧的「正在与「X」对话」一行小字已经删掉（文案键也不再存在）。
    expect(src).not.toContain('chattingWith')
    expect(readWebFile('src/i18n/locales/zh.ts')).not.toContain('chattingWith')
    expect(readWebFile('src/i18n/locales/en.ts')).not.toContain('chattingWith')
    const header = readWebFile('src/components/workflow/WorkflowStageHeader.vue')
    // 阶段条一列 = 一个阶段，并排即并行；窄栏收成一行、点开看整条流程。
    expect(header).toContain('wf-stage-col')
    expect(header).toContain('wf-stage-mprogress')
    expect(header).toMatch(/@container chat-pane \(max-width: 40rem\)/)
  })
})
