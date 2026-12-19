import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 浏览器页签的界面是 Chrome 移动版布局（用户给的安卓 Chrome 截图）：
 * 工具条在**顶部**、地址栏只显示域名、点开是搜索页；菜单在右上角弹出；
 * 标签切换器带缩略图 + 搜索标签页；历史 / 书签 / 最近关闭共用一个列表抽屉。
 *
 * jsdom 没有 CSS 引擎，所以这是读源码的断言（与 panelWindowControlsCoverage
 * 同一个做法）。钉的是写错了不会报错、只会看起来不对的事。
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

function templateBlock(sfc: string): string {
  const m = sfc.match(/<template>([\s\S]*)<\/template>/)
  return m ? m[1] : ''
}

function ruleBody(cssText: string, selector: string): string | null {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const m = cssText.match(new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`))
  return m ? m[1] : null
}

describe('the browser toolbar IS the panel header (it reserves the window controls)', () => {
  it('marks the toolbar row as the shared panel header', () => {
    expect(templateBlock(panel)).toContain('class="browser-toolbar browser-header"')
  })

  it('is listed in both shared header rules (inset + controls reservation)', () => {
    const all = css.match(/\.col-left \.tab-panel :is\(([\s\S]*?)\)\s*\{/g) ?? []
    const chrome = css.match(/\.col-left--chrome \.tab-panel :is\(([\s\S]*?)\)\s*\{/g) ?? []
    expect(all.some((m) => m.includes('.browser-header')), 'shared inset rule').toBe(true)
    expect(chrome.some((m) => m.includes('.browser-header')), 'controls reservation rule').toBe(true)
  })

  it('is the first row (the window controls are overlaid on it)', () => {
    const tpl = templateBlock(panel)
    const head = tpl.indexOf('class="browser-toolbar browser-header"')
    const view = tpl.indexOf('class="browser-view-host"')
    expect(head).toBeGreaterThan(-1)
    expect(view).toBeGreaterThan(head)
  })
})

describe('the toolbar is at the top and has no back / forward / reload', () => {
  it('renders the toolbar before the web view host', () => {
    const tpl = templateBlock(panel)
    const host = tpl.indexOf('class="browser-view-host"')
    const toolbar = tpl.indexOf('class="browser-toolbar browser-header"')
    expect(toolbar).toBeGreaterThan(-1)
    expect(host).toBeGreaterThan(toolbar)
  })

  it('has home / address / new-tab / tab-count / more and nothing else', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toContain('data-action="home"')
    expect(tpl).toContain('data-action="open-search"')
    expect(tpl).toContain('data-action="tabs"')
    expect(tpl).toContain('data-action="menu"')
    // 后退 / 前进 / 刷新按钮在工具条里没有了（在菜单里 / 用键盘）。
    expect(tpl).not.toContain('data-action="back"')
    expect(tpl).not.toContain('data-action="forward"')
    expect(tpl).not.toContain('data-action="reload"')
  })

  it('the address bar is a button showing the host, not an input (Chrome style)', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toMatch(/<button[^>]*class="browser-address"[^>]*data-action="open-search"/s)
    // 常驻输入框只在搜索页里
    expect(tpl.match(/<input[^>]*data-role="browser-address"/s)).not.toBeNull()
  })

  it('swaps more for stop while a page is loading', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toMatch(/v-if="!loading"[\s\S]{0,400}data-action="menu"/)
    expect(tpl).toMatch(/v-else[\s\S]{0,300}data-action="stop"/)
  })
})

describe('the address bar opens a search page', () => {
  it('has a search page with an input, a current-page card and frequent sites', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toContain('data-role="browser-search-page"')
    expect(tpl).toContain('data-role="browser-address"')
    expect(tpl).toContain('data-role="browser-page-card"')
    expect(tpl).toContain('data-action="page-copy"')
    expect(tpl).toContain('data-action="page-edit"')
    expect(tpl).toContain('data-role="browser-search-sites"')
  })
})

describe('the menu is a popup at the top right with quick actions', () => {
  it('anchors the menu to the top right, not the bottom', () => {
    const menu = ruleBody(styleBlock(panel), '.browser-menu')
    expect(menu, '.browser-menu rule must exist').not.toBeNull()
    expect(menu).toMatch(/position:\s*absolute/)
    expect(menu).toMatch(/top:/)
    expect(menu).toMatch(/right:/)
    expect(menu).not.toMatch(/bottom:\s*0/)
  })

  it('has the round quick-action row plus grouped items', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toContain('class="browser-menu-quick"')
    expect(tpl).toContain('data-action="quick-back"')
    expect(tpl).toContain('data-action="quick-forward"')
    expect(tpl).toContain('data-action="quick-star"')
    expect(tpl).toContain('data-action="quick-reload"')
    expect(tpl).toContain('data-action="menu-new-tab"')
    expect(tpl).toContain('data-action="menu-history"')
    expect(tpl).toContain('data-action="menu-bookmarks"')
    expect(tpl).toContain('data-action="menu-closed"')
    expect(tpl).toContain('data-action="menu-find"')
    expect(tpl).toContain('data-action="menu-clear-data"')
  })
})

describe('the tab switcher has thumbnails and a tab search', () => {
  it('draws a thumbnail area, a search box and a new-tab card', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toContain('data-role="browser-tab-switcher"')
    expect(tpl).toContain('class="browser-switcher-thumb"')
    expect(tpl).toContain('data-role="browser-tab-search"')
    expect(tpl).toContain('data-role="browser-tab-search-empty"')
    expect(tpl).toContain('browser-switcher-card--new')
  })

  it('keeps a close button on every card (touch screens have no hover)', () => {
    const close = ruleBody(styleBlock(panel), '.browser-switcher-card-close')
    expect(close, '.browser-switcher-card-close rule must exist').not.toBeNull()
    expect(close).not.toMatch(/opacity:\s*0\b/)
  })
})

describe('history / bookmarks / recently closed share one list sheet', () => {
  it('has a bottom sheet with a clear button and a per-row remove', () => {
    const sheet = ruleBody(styleBlock(panel), '.browser-sheet')
    expect(sheet, '.browser-sheet rule must exist').not.toBeNull()
    expect(sheet).toMatch(/position:\s*absolute/)
    expect(sheet).toMatch(/bottom:\s*0/)
    const tpl = templateBlock(panel)
    expect(tpl).toContain('data-role="browser-sheet"')
    expect(tpl).toContain('data-action="sheet-clear"')
    expect(tpl).toContain('data-action="sheet-remove"')
    expect(tpl).toContain('data-role="browser-sheet-empty"')
  })
})

describe('the new tab page is a real page, not an empty state', () => {
  it('has a search box, frequent sites and the continue card', () => {
    const tpl = templateBlock(panel)
    expect(tpl).toContain('data-role="browser-newtab"')
    expect(tpl).toContain('data-role="browser-newtab-search"')
    expect(tpl).toContain('data-action="newtab-site"')
    expect(tpl).toContain('data-action="newtab-continue"')
    expect(tpl).toContain('data-action="newtab-more"')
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
    expect(panel).toContain("key === 'f'")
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
    expect(panel).toMatch(/v-if="busy"[\s\S]{0,400}class="browser-ai-icon"/)
    expect(panel).toMatch(/v-if="busy"[\s\S]{0,400}v-tip="aiStateLabel"/)
    expect(panel).not.toMatch(/browser-ai-state[\s\S]{0,200}\{\{\s*aiStateLabel\s*\}\}/)
  })

  it('breathes instead of spinning, and is not frozen by reduced-motion', () => {
    const cleaned = style
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '')
    const icon = ruleBody(cleaned, '.browser-ai-icon')
    expect(icon, '.browser-ai-icon rule must exist').not.toBeNull()
    expect(icon).toMatch(/animation:\s*browser-ai-breathe/)
    expect(cleaned).toContain('@keyframes browser-ai-breathe')
    expect(cleaned).not.toContain('prefers-reduced-motion')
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
  const panelSrc = readWebFile('src/composables/useBrowserPanel.ts')

  it('releases the claim with a keepalive request so a reload still lands it', () => {
    expect(panelSrc).toContain("'/api/browser/release'")
    expect(panelSrc).toMatch(/keepalive:\s*true/)
  })

  it('releases the claim when the page goes away (the unmount hook does not run then)', () => {
    expect(panel).toContain("window.addEventListener('pagehide', onPageHide)")
    expect(panel).toContain("window.removeEventListener('pagehide', onPageHide)")
    expect(panel).toMatch(/function onPageHide\(\)[\s\S]{0,120}releaseBrowser\(\)/)
  })

  it('re-claims after the socket reconnects', () => {
    expect(panel).toContain("window.addEventListener('clawbench-reconnect', onReconnectClaim)")
    expect(panel).toContain("window.removeEventListener('clawbench-reconnect', onReconnectClaim)")
    expect(panel).toMatch(/function onReconnectClaim\(\)[\s\S]{0,120}claimBrowser\(\)/)
  })

  it('only re-claims when this device still owns the browser', () => {
    expect(panel).toMatch(/function onReconnectClaim\(\): void \{\s*if \(!claimed\.value\) return\s*void claimBrowser\(\)/)
  })
})
