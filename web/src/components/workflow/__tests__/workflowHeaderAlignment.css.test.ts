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
    // 这两条类名必须在 components.css 的 `:is(...)` 清单里，否则窄屏下拿不到
    // 统一高度/内缩/底色，宽屏下右侧按钮会钻到窗口控件底下。
    // 注释里带括号（「(quote, open in browser)」），先剥掉再找块，否则正则会在
    // 注释里的 `)` 处提前收尾，只剩第一块。
    const blocks = [...stripComments(componentsCss).matchAll(/\.col-left(?:--chrome)? \.tab-panel :is\(([\s\S]*?)\)\s*\{([\s\S]*?)\}/g)]
    const withHeight = blocks.filter((b) => /height:\s*var\(--header-height\)/.test(b[2]))
    expect(withHeight.length, 'a shared header list owning the height must exist').toBeGreaterThan(0)
    const selectors = withHeight.map((b) => b[1]).join('\n')
    expect(selectors).toContain('.wf-list-header')
    expect(selectors).toContain('.wf-canvas-header')

    const withReserve = blocks.filter((b) => /padding-right:\s*calc\(52 \* var\(--dp\)/.test(b[2]))
    const reserveSelectors = withReserve.map((b) => b[1]).join('\n')
    expect(reserveSelectors).toContain('.wf-list-header')
    expect(reserveSelectors).toContain('.wf-canvas-header')
  })

  it('keeps the header glyph on the same flex line as the title', () => {
    // 图标和标题要包在一条 inline/flex 行里（gap 由这条行给），别让 svg 直接
    // 和文字排在一行里按基线对齐。
    expect(listSfc).toMatch(/class="wf-list-title-line"[\s\S]*?panel-header-icon[\s\S]*?workflow-list-title/)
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
})

describe('status pill keeps its label vertically centred', () => {
  it('hugs the text: line-height 1 with equal top/bottom padding', () => {
    // 行高放大到 1.4/1.6 时，多出来的空白按字体度量分配，中文字形实际偏上，
    // 胶囊看起来就是「字没居中、下面空一截」。行高 1 + 等量内边距才真的居中。
    const decls = baseRule(listSfc, 'workflow-card-run')
    expect(decls, '.workflow-card-run rule must exist').not.toBeNull()
    expect(decls).toMatch(/line-height:\s*1\b/)
    expect(decls).toMatch(/padding:\s*4px 7px 4px 6px/)
  })

  it('centres the dot as a flex item, on the same line as the label', () => {
    const pill = baseRule(listSfc, 'workflow-card-run')
    expect(pill).toMatch(/display:\s*inline-flex/)
    expect(pill).toMatch(/align-items:\s*center/)
    const dot = baseRule(listSfc, 'workflow-dot')
    expect(dot, '.workflow-dot rule must exist').not.toBeNull()
    expect(dot).not.toMatch(/vertical-align/)
  })
})

describe('optical centring of the workflow chips', () => {
  it('nudges the pill label down onto the capsule centre line', () => {
    // 行高调准后，中文字形仍比行盒中线高约 1px（字体上伸多于下伸），要靠
    // 这一点点相对位移把墨迹、圆点、胶囊三者拉齐。
    expect(listSfc).toContain('workflow-card-run-label')
    const decls = baseRule(listSfc, 'workflow-card-run-label')
    expect(decls, '.workflow-card-run-label rule must exist').not.toBeNull()
    expect(decls).toMatch(/position:\s*relative/)
    expect(decls).toMatch(/top:\s*1\.5px/)
  })

  it('compensates the template badge with 1px more top padding', () => {
    const decls = baseRule(listSfc, 'workflow-template-badge')
    expect(decls, '.workflow-template-badge rule must exist').not.toBeNull()
    expect(decls).toMatch(/line-height:\s*1\b/)
    expect(decls).toMatch(/padding:\s*3px 6px 1px/)
  })
})
