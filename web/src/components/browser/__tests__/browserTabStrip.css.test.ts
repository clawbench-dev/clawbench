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

describe('the browser tab strip reserves the window controls', () => {
  it('marks the strip as a panel header', () => {
    expect(panel).toContain('class="browser-tabs browser-header"')
  })

  it('is listed in both shared header rules (inset + controls reservation)', () => {
    // 两条规则：一条给高度/底色/左右内边距（两种布局都要），一条在宽屏下
    // 给右上角的窗口控制按钮留位置。少一条就会有一边漏。
    const all = css.match(/\.col-left \.tab-panel :is\(([\s\S]*?)\)\s*\{/g) ?? []
    const chrome = css.match(/\.col-left--chrome \.tab-panel :is\(([\s\S]*?)\)\s*\{/g) ?? []
    expect(all.some((m) => m.includes('.browser-header')), 'shared inset rule').toBe(true)
    expect(chrome.some((m) => m.includes('.browser-header')), 'controls reservation rule').toBe(true)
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
    expect(panel).toContain("e.key.toLowerCase() === 'f'")
  })
})

describe('the pause-AI button is gone', () => {
  it('has no toggle-ai control and no paused state', () => {
    expect(panel).not.toContain('toggle-ai')
    expect(panel).not.toContain('browser-ai-state--paused')
  })
})
