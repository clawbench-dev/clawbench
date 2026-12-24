import { describe, it, expect } from 'vitest'
import { existsSync } from 'node:fs'
import { resolve } from 'node:path'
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
    const open = src.indexOf('<div class="chat-title-bar">')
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

/** 文件在 web/ 下是否还在（cwd 可能是仓库根或 web/，两种都试）。 */
function componentExists(relPath: string): boolean {
  return [process.cwd(), resolve(process.cwd(), 'web'), resolve(process.cwd(), '../web')]
    .some((base) => existsSync(resolve(base, relPath)))
}

describe('workflow run controls live on the status bar, not a bottom footer', () => {
  // 运行会话把输入栏整块藏掉之后，会话列表入口在 ActionBar 上（那个胶囊按钮）。
  // 原来另外挂在底部的 WorkflowRunFooter 已整条删除：暂停 / 继续 / 取消与无人值守
  // 开关都搬到顶部吸顶状态条（WorkflowRunPanel）。
  it('opens the session drawer from the shared ActionBar entry', () => {
    const panel = readWebFile('src/components/chat/ChatPanelContent.vue')
    expect(panel).toContain(`@open-session-tab="identity.openSessionTab"`)
    expect(panel).not.toContain('<WorkflowRunFooter')

    // 标题栏右边那个临时入口已经删掉，也不再引入只为它用的图标。
    const app = readWebFile('src/App.vue')
    expect(app).not.toContain('data-action="open-session-list"')
    expect(app).not.toMatch(/import\s*\{[^}]*\bList\b[^}]*\}\s*from\s*'lucide-vue-next'/)
  })

  it('puts the pause / resume / cancel buttons on the run status bar', () => {
    const src = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(src).toContain('data-action="workflow-run-resume"')
    expect(src).toContain('data-action="workflow-run-pause"')
    expect(src).toContain('data-action="workflow-run-cancel"')
    // 状态条上还带无人值守开关。
    expect(src).toContain('data-action="workflow-unattended"')
  })

  it('has no bottom operation bar left', () => {
    // 底栏组件已删除，也不再从面板里挂载它。
    expect(componentExists('src/components/workflow/WorkflowRunFooter.vue')).toBe(false)
    const runPanel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(runPanel).not.toContain('data-role="workflow-run-footer"')
    expect(runPanel).not.toContain('wf-run-footer')
  })
})
