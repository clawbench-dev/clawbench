import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 标签条的三个「写错了不会报错、只会看起来乱」的地方：
 *  - 页头那一行必须给右上角的窗口控制按钮留位置（否则标签铺到最右边被压住）；
 *  - 标签必须固定宽度、不按内容伸缩（否则一行挤不下时中间的标签被压成一条缝）；
 *  - 触屏上没有悬停，关闭按钮必须一直看得见（否则手机上关不掉标签）。
 *
 * jsdom 没有 CSS 引擎，所以这是读源码的断言（与 panelWindowControlsCoverage
 * 同一个做法）。
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const panel = readWebFile('src/components/browser/BrowserPanel.vue')
const css = readWebFile('css/components.css')

function styleBlock(sfc: string): string {
  const m = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)
  return m ? m[1] : ''
}

function ruleBody(cssText: string, selector: string): string | null {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const m = cssText.match(new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`))
  return m ? m[1] : null
}

describe('the browser header row', () => {
  it('is a panel header row holding the section glyph and the tab strip', () => {
    // 页头（browser-header）承载共享几何；页签图标在滚动区外面，标签再多也
    // 不会被滚走（窄屏时这是浏览器页签唯一的图标来源）。
    expect(panel).toContain('class="browser-header"')
    expect(panel).toContain('class="browser-tabs" role="tablist"')
    expect(panel).toMatch(
      /class="browser-header"[\s\S]{0,400}class="panel-header-icon"/,
    )
  })

  it('is listed in the shared header rule, and nothing reserves a corner for the controls', () => {
    // 共享规则给高度 / 底色 / 左右内边距（两种布局都要）。窗口控制已经搬到
    // 左栏自己的页签栏（`PanelTitleBar`，在面板上面单独一行），所以页头不再
    // 需要留角落 —— 留了反而在标签条右端空出一条。
    const all = css.match(/\.col-left \.tab-panel :is\(([\s\S]*?)\)\s*\{/g) ?? []
    expect(all.some((m) => m.includes('.browser-header')), 'shared header rule').toBe(true)
    expect(css).not.toMatch(/\.col-left--chrome/)
  })

  it('keeps the new-tab button fixed at the right of the scrolling strip', () => {
    const header = panel.slice(panel.indexOf('class="browser-header"'), panel.indexOf('<!-- 工具条：'))
    expect(header).toMatch(/class="browser-tabs"[\s\S]*<\/div>\s*<button[\s\S]*data-action="new-tab"/)
    expect(panel).not.toMatch(/data-action="tab-search"/)
    expect(panel).toContain('data-action="menu-tab-search"')
  })

  it('places the bookmark star in the address box only when an address is present', () => {
    const address = panel.slice(panel.indexOf('class="browser-address-wrap"'), panel.indexOf('<!-- AI 只在真的在操作时才露面'))
    expect(address).toMatch(/v-if="address && activeTab\(\)\?\.url"[\s\S]*data-action="toggle-star"/)
    expect(panel).not.toMatch(/data-action="toggle-star"[\s\S]{0,120}browser-toolbar/)
    const input = ruleBody(styleBlock(panel), '.browser-address')
    expect(input).toMatch(/padding: 0 calc\(58 \* var\(--dp\)\)/)
  })

  it('lets the tab strip take the room the glyph leaves', () => {
    const header = ruleBody(styleBlock(panel), '.browser-header')
    expect(header, '.browser-header rule must exist').not.toBeNull()
    expect(header).toMatch(/display:\s*flex/)
    const strip = ruleBody(styleBlock(panel), '.browser-tabs')
    expect(strip, '.browser-tabs rule must exist').not.toBeNull()
    expect(strip).toMatch(/flex:\s*1/)
    expect(strip).toMatch(/min-width:\s*0/)
  })
})

describe('tabs fit their title and scroll instead of squeezing', () => {
  const body = ruleBody(styleBlock(panel), '.browser-tab')

  it('is never forced to a fixed width (no wasted space on a short title)', () => {
    expect(body, '.browser-tab rule must exist').not.toBeNull()
    // 宽度跟着标题走：不许有写死的 width，否则短标题左右会空出很多。
    expect(body, 'a tab must not have a hard-coded width').not.toMatch(
      /(^|;)\s*width:/,
    )
    expect(body, 'a tab sizes to its content').toMatch(/flex:\s*0 1 auto/)
  })

  it('caps a long title so one tab cannot eat the strip', () => {
    expect(body).toMatch(/max-width:\s*calc\(160 \* var\(--dp\)\)/)
  })

  it('lets the strip scroll sideways when the tabs do not fit', () => {
    const strip = ruleBody(styleBlock(panel), '.browser-tabs')
    expect(strip, '.browser-tabs rule must exist').not.toBeNull()
    expect(strip).toMatch(/overflow-x:\s*auto/)
  })
})

describe('the close button is reachable on a touch screen', () => {
  it('is visible by default and only hover-revealed on a fine pointer', () => {
    const close = ruleBody(styleBlock(panel), '.browser-tab-close')
    expect(close, '.browser-tab-close rule must exist').not.toBeNull()
    expect(close, 'must not start hidden').toMatch(/opacity:\s*1\b/)
    // 悬停才显现那条必须在 `(hover: hover) and (pointer: fine)` 里：手机上
    // 永远等不到 hover，写在外面等于把按钮藏起来。
    expect(styleBlock(panel)).toMatch(
      /@media \(hover: hover\) and \(pointer: fine\) \{\s*\.browser-tab-close\s*\{[^}]*opacity:\s*0/,
    )
  })
})

describe('the toolbar shows loading state', () => {
  it('swaps reload for stop while a page is loading', () => {
    expect(panel).toContain('data-action="stop"')
    expect(panel).toMatch(/v-if="loading"[\s\S]{0,200}data-action="stop"/)
  })

  it('puts a spinner on the tab that is loading', () => {
    expect(panel).toContain('class="browser-tab-loading"')
    expect(panel).toMatch(/v-if="tab\.loading"[\s\S]{0,120}browser-tab-loading/)
  })
})

describe('find in page', () => {
  it('has a find bar with a counter and next/prev/close', () => {
    expect(panel).toContain('data-role="browser-find"')
    expect(panel).toContain('data-role="browser-find-input"')
    expect(panel).toContain('data-action="find-next"')
    expect(panel).toContain('data-action="find-prev"')
    expect(panel).toContain('data-action="find-close"')
  })

  it('owns Ctrl+F while the browser tab is active', () => {
    expect(panel).toContain("document.addEventListener('keydown', onPanelKeydown)")
    expect(panel).toMatch(/if \(!props\.active\) return/)
    expect(panel).toContain("const key = e.key.toLowerCase()")
    expect(panel).toContain("if (mod && key === 'f')")
  })
})

describe('the pause-AI button is gone', () => {
  it('has no toggle-ai control and no paused state', () => {
    expect(panel).not.toContain('toggle-ai')
    expect(panel).not.toContain('browser-ai-state--paused')
  })
})

describe('the AI working mark is an icon, not a sentence', () => {
  const style = styleBlock(panel)

  it('renders the robot icon and no visible text', () => {
    // 工具条这一行已经有地址栏，常驻一句话会把地址栏压短。文字进悬停提示
    // （v-tip）与 aria-label，界面上只剩图标。
    expect(panel).toMatch(/v-if="busy"[\s\S]{0,400}class="browser-ai-icon"/)
    expect(panel).toMatch(/v-if="busy"[\s\S]{0,400}v-tip="aiStateLabel"/)
    expect(panel).not.toMatch(/browser-ai-state[\s\S]{0,200}\{\{\s*aiStateLabel\s*\}\}/)
  })

  it('breathes instead of spinning, and is not frozen by reduced-motion', () => {
    // 转圈说的是「在加载」，这里要说的是「有人在动这一页」；呼吸冻结了会读作
    // 卡住，所以与 BusyBar / 加载环同一条规则：不做 reduced-motion opt-out。
    //
    // 断言前必须先去掉注释：说明这段取舍的文字里就写着 prefers-reduced-motion，
    // 不去注释的话「没匹配到」可能只是碰巧（正则窗口没够着那条注释），
    // 以后真加了一条 opt-out 也照样通过。
    const css = styleBlock(panel)
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '')
    const icon = ruleBody(css, '.browser-ai-icon')
    expect(icon, '.browser-ai-icon rule must exist').not.toBeNull()
    expect(icon).toMatch(/animation:\s*browser-ai-breathe/)
    expect(css).toContain('@keyframes browser-ai-breathe')
    expect(css).not.toContain('prefers-reduced-motion')
  })

  it('stays on the toolbar button size so the row does not shift', () => {
    const mark = ruleBody(style, '.browser-ai-state')
    expect(mark, '.browser-ai-state rule must exist').not.toBeNull()
    expect(mark).toMatch(/width:\s*calc\(28 \* var\(--dp\)\)/)
    expect(mark).toMatch(/height:\s*calc\(28 \* var\(--dp\)\)/)
    expect(mark).toMatch(/color:\s*var\(--accent-color\)/)
  })
})

describe('the browser claim follows the page that made it', () => {
  // 认领只是面板挂载时的一条 POST，撤销由卸载 / 页面离开时发。几处都出过问题：
  //  - 刷新 / 关页时 Vue 的卸载钩子根本不跑，撤销发不出去 → 服务端留着一条
  //    「有人开着页签」的旧认领，AI 的命令推给空气、等到 60 秒超时
  //    （用户看到「timed out waiting for the browser」）。
  //  - 服务端在 socket 断开时清掉认领（ws.OnClientDisconnected），所以网络
  //    抖一下之后要补回来，否则 AI 会白切一次浏览器页签。
  //  - 但「后来者接管」的语义下，无条件补会把另一台设备正在进行的认领抢走。
  const panelSrc = readWebFile('src/composables/useBrowserPanel.ts')

  it('releases the claim with a keepalive request so a reload still lands it', () => {
    expect(panelSrc).toContain("'/api/browser/release'")
    expect(panelSrc).toMatch(/keepalive:\s*true/)
  })

  it('releases the claim when the page goes away (the unmount hook does not run then)', () => {
    // 刷新 / 关页时 onBeforeUnmount 不跑，只有 pagehide 会到；没有这一条，
    // keepalive 那条请求就是死代码。
    expect(panel).toContain("window.addEventListener('pagehide', onPageHide)")
    expect(panel).toContain("window.removeEventListener('pagehide', onPageHide)")
    expect(panel).toMatch(/function onPageHide\(\)[\s\S]{0,80}releaseBrowser\(\)/)
  })

  it('re-claims after the socket reconnects', () => {
    expect(panel).toContain("window.addEventListener('clawbench-reconnect', onReconnectClaim)")
    expect(panel).toContain("window.removeEventListener('clawbench-reconnect', onReconnectClaim)")
    expect(panel).toMatch(/function onReconnectClaim\(\)[\s\S]{0,120}claimBrowser\(\)/)
  })

  it('only re-claims when this device still owns the browser', () => {
    // 认领是「后来者接管」：另一台设备（手机）正在操作时，这台设备网络抖一下
    // 重连上来就无条件 claim，会把对方的认领抢走、对方收到「已被接管」。
    // 被接管时本地 claimed 会变 false，所以它就是「我还算不算数」那个判断。
    expect(panel).toMatch(/function onReconnectClaim\(\): void \{\s*if \(!claimed\.value\) return\s*void claimBrowser\(\)/)
  })

  it('android claims only while the native browser page is alive', () => {
    // 安卓上没有浏览器面板：认领由 installAndroidBrowserChannel 装。判据只能是
    // 原生浏览器页面（BrowserActivity）还活着——早先是「通道一装上就认领」，
    // App 启动时浏览器页根本没开，这台手机却已在服务端名单里，AI 选中它之后
    // 每条命令都回 notReady，用户不把浏览器页呼到前台就操作不了。
    expect(panelSrc).toContain('isBrowserPageOpen')
    expect(panelSrc).toContain("window.addEventListener('browser_page_state', syncClaim)")
    expect(panelSrc).toMatch(/const syncClaim = \(\): void => \{[\s\S]{0,160}pageOpen\(\)/)
  })
})

describe('desktop browser popups are the shared modal, not a bottom sheet', () => {
  // 底部滑出的抽屉是移动端那套（安卓端 BrowserActivity 自己的）。桌面面板里的
  // 列表一律走共享的居中模态框（ModalDialog），别再自己画一个贴底边的抽屉。
  it('renders the history / bookmarks / closed list through ModalDialog', () => {
    expect(panel).toContain("import ModalDialog from '@/components/common/ModalDialog.vue'")
    expect(panel).toContain('<ModalDialog')
    expect(panel).not.toContain('browser-sheet')
    // 贴底边的自绘面板（bottom: 0 + 顶部圆角）就是这个含义，样式里不该再有。
    expect(styleBlock(panel)).not.toMatch(/\.browser-sheet\b/)
  })

  it('asks before clearing browsing data through the shared confirm dialog', () => {
    expect(panel).toMatch(/import \{ useDialog \} from '@\/composables\/useDialog'/)
    expect(panel).toContain('dialog.confirm(')
    expect(panel).not.toContain('browser-confirm')
  })
})
