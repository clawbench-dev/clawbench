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
  // 概览页：头部第一行是阶段条 + 流程快照胶囊（交互式/无人值守在底栏最右端）；
  // 底部命令栏（排在 ChatInputBar 之后，整块面板最底部）最左侧是会话列表入口
  // （跟输入栏同一个 SessionListPill 组件），右侧是命令（暂停/继续/中止）与
  // 无人值守开关；待开始的输入在时间轴顶部卡片。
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

  it('keeps the session list, run commands and mode chip in the bottom bar (no snapshot)', () => {
    const src = readWebFile('src/components/workflow/WorkflowRunFooter.vue')
    expect(src).toContain('data-role="workflow-run-footer"')
    // 最左侧是会话列表入口：跟聊天输入栏同一个 SessionListPill 组件。
    expect(src).toContain('<SessionListPill')
    expect(src).toContain('@open="emit(\'open-session-list\')"')
    // 右侧是整条运行的命令（继续 / 暂停 / 中止）与最右端的无人值守开关。
    expect(src).toContain("'workflow-run-pause'")
    expect(src).toContain("'workflow-run-resume'")
    expect(src).toContain("'workflow-run-cancel'")
    expect(src).toContain('data-role="workflow-run-commands"')
    expect(src).toContain('class="fbtn fbtn--lg')
    // 流程快照入口在头部，不在底栏。
    expect(src).not.toContain('data-action="workflow-view-snapshot"')
    // 无人值守开关在底栏命令组最右端。
    expect(src).toContain('data-action="workflow-unattended"')
    // 模板里开关排在命令按钮之后（命令组最右端）。
    const tpl = src.slice(0, src.indexOf('</template>'))
    expect(tpl.indexOf('data-role="workflow-run-commands"')).toBeLessThan(tpl.indexOf('data-action="workflow-unattended"'))
    expect(tpl.indexOf('data-action="workflow-run-more"')).toBeLessThan(tpl.indexOf('data-action="workflow-unattended"'))
    // 运行不再有「待开始」输入卡片，底栏里也没有开始按钮。
    expect(src).not.toContain('data-action="workflow-run-start"')
    // 运行面板自己不再渲染这条底栏（它包着消息区，排不到输入框下面）。
    const panel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(panel).not.toContain('data-role="workflow-run-footer"')
    expect(panel).not.toContain('wf-run-footer')
  })

  it('puts the flow-snapshot pill in the stage header top row (overview only)', () => {
    const header = readWebFile('src/components/workflow/WorkflowStageHeader.vue')
    expect(header).toContain('data-action="workflow-view-snapshot"')
    expect(header).toMatch(/v-if="isOverview && showSnapshot"\s+type="button"\s+class="wf-stage-snapshot"/)
    expect(header).not.toContain('data-action="workflow-unattended"')
    // 整条运行的命令不在头部（在底栏）。
    for (const action of ['workflow-run-pause', 'workflow-run-resume', 'workflow-run-cancel']) {
      expect(header).not.toContain(`data-action="${action}"`)
    }
    // 节点视图的命令组还在（现在交接 / 继续这一步）。
    expect(header).toContain('data-role="workflow-run-commands"')
    expect(header).toContain('data-action="workflow-start-handoff"')
    // 概览视图的头部有状态行（原来 WorkflowRunPanel 的那条吸顶状态条挪进头部）；节点视图没有。
    expect(header).toContain('data-role="workflow-statusbar"')
    expect(header).toMatch(/v-if="isOverview"\s+class="wf-stage-status"/)
    expect(header).toContain('wf-run-breakdown')
    // 概览视图没有返回按钮：返回圆钮只在节点视图（`v-if="!isOverview"`）渲染。
    expect(header).toMatch(/v-if="!isOverview"\s+type="button"\s+class="wf-stage-back"/)
    // 运行面板自己不再挂状态条（旧 .wf-run-statusbar 只剩「运行详情还没到」的回退条）。
    const panel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(panel).not.toContain('wf-run-breakdown')
    expect(panel).not.toContain('wf-run-hint')
  })

  it('no longer hangs a mode chip on the footer (it is a footer button now)', () => {
    const footer = readWebFile('src/components/workflow/WorkflowRunFooter.vue')
    expect(footer).not.toContain('mode-chip')
    expect(footer).toContain('data-action="workflow-unattended"')
    expect(footer).toContain('wf-run-footer-mode')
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
