import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Workflow 的两个头部（流程列表、画布）必须和知识库 / 任务面板读成同一条横条。
 *
 * 出过的问题：列表头只挂了一个不存在的类（`.wf-list-header` 没有任何规则），
 * 于是 div 退回 block，svg 图标和标题按行内基线排——图标看起来比文字低一截，
 * 整条也没有高度、底色和分隔线，还会跟着卡片一起滚走。
 *
 * jsdom 没有 CSS 引擎，所以这里做源码检查（和 settingsHeaderAlignment 同一套做法）。
 * cwd 在裸 vitest（web/）和 scripts/vitest-run.sh（仓库根）之间不同，两处都试。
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

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

function styleBlock(sfc: string): string {
  const m = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)
  return m ? m[1] : ''
}

function baseRule(sfc: string, cls: string): string | null {
  const target = `.${cls}`
  for (const m of stripComments(styleBlock(sfc)).matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].trim() === target) return m[2]
  }
  return null
}

const listSfc = readWebFile('src/components/workflow/WorkflowList.vue')
const canvasSfc = readWebFile('src/components/workflow/WorkflowCanvas.vue')
const componentsCss = readWebFile('css/components.css')

/** 每条面板头都要有的几何声明（照抄 .list-header / .kb-header）。 */
const BAR_GEOMETRY = [
  /display:\s*flex/,
  /align-items:\s*center/,
  /height:\s*var\(--header-height\)/,
  /padding:\s*0 var\(--space-2\) 0 var\(--space-6\)/,
  /background:\s*var\(--bg-primary\)/,
  /border-bottom:\s*1px solid var\(--border-color/,
  /flex:\s*none/,
]

describe('workflow headers read as the same bar as other panels', () => {
  for (const [label, sfc, cls] of [
    ['list', listSfc, 'wf-list-header'],
    ['canvas', canvasSfc, 'wf-canvas-header'],
  ] as const) {
    it(`${label} header declares the shared bar geometry`, () => {
      const decls = baseRule(sfc, cls)
      expect(decls, `.${cls} rule must exist`).not.toBeNull()
      for (const prop of BAR_GEOMETRY) {
        expect(decls, `.${cls} must declare ${prop}`).toMatch(prop)
      }
    })
  }

  it('registers both headers in the shared narrow/wide header list', () => {
    // 这两条类名必须在 components.css 的 `:is(...)` 清单里，否则拿不到
    // 统一高度/内缩/底色，页头看起来就和别的面板不是同一条横条。
    // 注释里带括号（「(quote, open in browser)」），先剥掉再找块，否则正则会在
    // 注释里的 `)` 处提前收尾，只剩第一块。
    const blocks = [...stripComments(componentsCss).matchAll(/\.col-left(?:--chrome)? \.tab-panel :is\(([\s\S]*?)\)\s*\{([\s\S]*?)\}/g)]
    const withHeight = blocks.filter((b) => /height:\s*var\(--header-height\)/.test(b[2]))
    expect(withHeight.length, 'a shared header list owning the height must exist').toBeGreaterThan(0)
    const selectors = withHeight.map((b) => b[1]).join('\n')
    expect(selectors).toContain('.wf-list-header')
    expect(selectors).toContain('.wf-canvas-header')
    // 窗口控件已收进独立的页签标题栏（PanelTitleBar），不再浮在页头右侧，
    // 所以「给控件预留 padding-right」那套规则整体删掉了——页头自然拥有整行。
  })

  it('keeps the header glyph on the same flex line as the title', () => {
    // 图标和标题要包在一条 inline/flex 行里（gap 由这条行给），别让 svg 直接
    // 和文字排在一行里按基线对齐。
    expect(listSfc).toMatch(/class="wf-list-title-line"[\s\S]*?<span class="panel-header-icon"[^>]*>\s*<Network\b[\s\S]*?workflow-list-title/)
    const line = baseRule(listSfc, 'wf-list-title-line')
    expect(line, '.wf-list-title-line rule must exist').not.toBeNull()
    expect(line).toMatch(/display:\s*flex/)
    expect(line).toMatch(/align-items:\s*center/)
  })

  it('keeps the list header out of the scrolling area', () => {
    // 头部固定在顶上，只有卡片区滚：结构上 body 必须包住列表内容、且在头部之后。
    const headAt = listSfc.indexOf('class="wf-list-header"')
    const bodyAt = listSfc.indexOf('class="workflow-list-body"')
    const cardsAt = listSfc.indexOf('class="workflow-cards"')
    expect(headAt).toBeGreaterThan(-1)
    expect(bodyAt).toBeGreaterThan(headAt)
    expect(cardsAt).toBeGreaterThan(bodyAt)

    const shell = baseRule(listSfc, 'workflow-list')
    expect(shell, '.workflow-list rule must exist').not.toBeNull()
    expect(shell).toMatch(/overflow:\s*hidden/)

    const body = baseRule(listSfc, 'workflow-list-body')
    expect(body, '.workflow-list-body rule must exist').not.toBeNull()
    expect(body).toMatch(/overflow-y:\s*auto/)
  })

  it('uses the body-sized title, like the knowledge base header', () => {
    const decls = baseRule(listSfc, 'workflow-list-title')
    expect(decls, '.workflow-list-title rule must exist').not.toBeNull()
    expect(decls).toMatch(/font-size:\s*var\(--font-size-md\)/)
  })

  it('lists the cards in a single column', () => {
    // 不再按最小列宽分列：一行一张卡片，占满整行宽度。
    // 列必须带 minmax(0, …)：1fr 的下限是 auto，卡片的最小内容宽度会把列撑宽，
    // 手机上整块横向溢出。
    const cards = baseRule(listSfc, 'workflow-cards')
    expect(cards, '.workflow-cards rule must exist').not.toBeNull()
    expect(cards).toMatch(/grid-template-columns:\s*minmax\(0,\s*1fr\)/)
    expect(cards).not.toMatch(/auto-fill|auto-fit/)
  })
})

describe('optical centring of the workflow chips', () => {
  it('compensates the template badge with 1px more top padding', () => {
    const decls = baseRule(listSfc, 'workflow-template-badge')
    expect(decls, '.workflow-template-badge rule must exist').not.toBeNull()
    expect(decls).toMatch(/line-height:\s*1\b/)
    expect(decls).toMatch(/padding:\s*3px 6px 1px/)
  })
})
