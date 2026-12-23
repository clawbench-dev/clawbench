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

describe('chat title bar narrow-screen session list button', () => {
  // 窄屏没有常驻侧栏；工作流运行会话又把输入栏整块藏掉（会话列表的那个胶囊
  // 按钮跟着没了），所以标题栏自己补一个同功能的入口：打开会话抽屉。
  it('renders on narrow screens only and opens the shared session drawer', () => {
    const src = readWebFile('src/App.vue')
    const start = src.indexOf('data-action="open-session-list"')
    expect(start).toBeGreaterThan(-1)
    const btnStart = src.lastIndexOf('<button', start)
    const btnEnd = src.indexOf('</button>', start)
    const block = src.slice(btnStart, btnEnd)

    expect(block).toContain('v-if="!isWideScreen"')
    expect(block).toContain('@click.stop="sessionIdentity.openSessionTab()"')
    expect(block).toContain(`:title="t('chat.actions.actionSession')"`)
    expect(block).toContain(`:aria-label="t('chat.actions.actionSession')"`)
    expect(block).toContain('<List')
    expect(src).toMatch(/import\s*\{[^}]*\bList\b[^}]*\}\s*from\s*'lucide-vue-next'/)
  })
})
