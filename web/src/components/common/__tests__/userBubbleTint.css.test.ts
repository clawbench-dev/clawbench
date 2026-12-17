import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 用户消息气泡里的「块」混色契约。
 *
 * 用户定的规矩只有一条：**表格和代码块要长成一个样**，都用「半透明黑盖在
 * 气泡色（--user-msg-color）上」这一套，整块一个底色。
 * 代码块是基准；表格照抄它。
 *
 * 所以这里钉三件事：
 *
 *   1. 表格的每一处底色 = 代码块的底色（同一个 alpha）。表头、内容行、
 *      冻结列、筛选行、合计行全都一样——不做「表头深一档、斑马纹两档」。
 *   2. 深度落在 12%（不是 8% 那种几乎看不出、也不是 15% 那种压成黑板）。
 *   3. 「片头」那一档（代码块顶栏 / 表格标题栏）比主体淡一档，两边同样是同一个值。
 *
 * 方向只能是压暗：气泡里是白字，往气泡色上叠白会让白字更糊
 * （实测最浅的 ayu-light 主题 3.32:1 → 2.82:1）。
 */

const WEB_ROOT = join(__dirname, '..', '..', '..', '..')

function read(relPath: string): string {
  return readFileSync(join(WEB_ROOT, relPath), 'utf8')
}

const tableCss = read('css/table.css')
const mdCommonCss = read('css/markdown-common.css')
const chatItem = read('src/components/chat/ChatMessageItem.vue')

/** 去掉注释，避免注释里的示例数值把断言喂饱。 */
function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** 取某条选择器命中的所有规则体（同名选择器在文件里出现多次时不能漏）。 */
function ruleBodies(source: string, selector: string): string[] {
  const body = stripComments(source)
  const out: string[] = []
  // 逐个顶层规则比对选择器列表：必须「整条相等」，不能用子串匹配——
  // 否则 `.dt-grid th` 会把 `.dt-grid th:hover` 一起吞进来，断言就假了。
  const re = /([^{}]+)\{([^{}]*)\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(body)) !== null) {
    const selectors = m[1].split(',').map(s => s.trim().replace(/\s+/g, ' '))
    if (selectors.includes(selector)) out.push(m[2])
  }
  expect(out.length, `未找到规则: ${selector}`).toBeGreaterThan(0)
  return out
}

/** 该选择器所有规则体里出现的 `background: rgba(0, 0, 0, X)` 的 X。 */
function blackAlphas(source: string, selector: string): number[] {
  const out: number[] = []
  const re = /background(?:-color)?\s*:\s*rgba\(\s*0\s*,\s*0\s*,\s*0\s*,\s*([\d.]+)\s*\)/g
  for (const decls of ruleBodies(source, selector)) {
    let m: RegExpExecArray | null
    while ((m = re.exec(decls)) !== null) out.push(Number(m[1]))
  }
  return out
}

/** 一个块的主体底色：整块表/代码的这个值。 */
const BLOCK = 0.12
/** 「片头」那一档（代码块顶栏 / 表格标题栏 / 工具条）：比主体淡一档。 */
const BLOCK_HEADER = 0.08
/** 悬停/交互态：比静止态深一档，但不是另一个体系。 */
const HOVER_MIN = BLOCK
const HOVER_MAX = 0.2

/** 断言某条规则的每一个黑色遮罩都等于 期望值。 */
function expectAlpha(source: string, selector: string, expected: number): void {
  const alphas = blackAlphas(source, selector)
  expect(alphas.length, `${selector} 应该声明一条黑色遮罩`).toBeGreaterThan(0)
  for (const a of alphas) {
    expect(a, `${selector} 的遮罩应为 ${expected}（实际 ${a}）`).toBe(expected)
  }
}

describe('代码块：用户气泡里的基准', () => {
  it('代码块主体底色是 12%（加深过的那一档）', () => {
    expectAlpha(mdCommonCss, '.chat-message.user pre', BLOCK)
    expectAlpha(mdCommonCss, '.chat-message.user .code-block-wrapper pre', BLOCK)
  })

  it('ChatMessageItem 里的同名规则必须与 markdown-common 同步', () => {
    // 两条规则都命中同一个 <pre>，只改一处会有一半赢一半输。
    const inItem = blackAlphas(chatItem, '.chat-message.user pre')
    const inCss = blackAlphas(mdCommonCss, '.chat-message.user pre')
    expect(inItem, 'ChatMessageItem 里的 .chat-message.user pre 应该有一档遮罩').not.toEqual([])
    expect(inItem[0]).toBe(inCss[0])
  })

  it('代码块顶栏比主体淡一档（8%）', () => {
    expectAlpha(mdCommonCss, '.chat-message.user .code-block-wrapper .code-block-header', BLOCK_HEADER)
  })
})

describe('表格：照抄代码块那套', () => {
  it('表头与内容行是同一个 12%（不再做表头深一档 / 斑马纹）', () => {
    expectAlpha(tableCss, '.chat-message.user th', BLOCK)
    expectAlpha(tableCss, '.chat-message.user table:not(.dt-grid) tr:nth-child(odd) td', BLOCK)
    expectAlpha(tableCss, '.chat-message.user table:not(.dt-grid) tr:nth-child(even) td', BLOCK)
  })

  it('数据表的所有格子（含表头 / 冻结列 / 筛选行 / 合计行）也是同一个 12%', () => {
    for (const s of [
      '.chat-message.user .dt .dt-grid th',
      '.chat-message.user .dt .dt-grid td',
      '.chat-message.user .dt.is-data .dt-grid th',
      '.chat-message.user .dt:not(.is-data) .dt-grid th',
      '.chat-message.user .dt .dt-grid tfoot td',
    ]) {
      expectAlpha(tableCss, s, BLOCK)
    }
  })

  it('表格标题栏与工具条 = 代码块顶栏那一档（8%）', () => {
    expectAlpha(tableCss, '.chat-message.user .table-block-header', BLOCK_HEADER)
    expectAlpha(tableCss, '.chat-message.user .dt-head', BLOCK_HEADER)
    expectAlpha(tableCss, '.chat-message.user .dt-bar', BLOCK_HEADER)
  })

  it('悬停态比静止态深，但仍在这一套里（不跳到主题实底）', () => {
    for (const s of [
      '.chat-message.user .dt .dt-grid th:hover',
      '.chat-message.user .dt.is-data .dt-row:hover td',
    ]) {
      const alphas = blackAlphas(tableCss, s)
      expect(alphas.length, `${s} 应该有悬停态遮罩`).toBeGreaterThan(0)
      for (const a of alphas) {
        expect(a).toBeGreaterThanOrEqual(HOVER_MIN)
        expect(a).toBeLessThanOrEqual(HOVER_MAX)
      }
    }
  })

  it('数据表不再借用主题实底（那会开出一块与气泡无关的板）', () => {
    for (const selector of [
      '.chat-message.user .dt-head',
      '.chat-message.user .dt-bar',
      '.chat-message.user .dt.is-data .dt-grid th',
      '.chat-message.user .dt .dt-grid tfoot td',
    ]) {
      const decls = ruleBodies(tableCss, selector).join('\n')
      expect(decls, `${selector} 不该再用主题实底`).not.toMatch(/var\(--(?:bg|code)-\w+\)/)
    }
  })

  it('DataTable 容器自身的不透明底必须被揭掉', () => {
    // 组件 `DataTable.vue` 的 scoped 样式给 `.dt` 写了 `background: var(--bg-primary)`。
    // 不揭掉它，格子上的 12% 遮罩是叠在一块深色板上，表格看着还是一块黑板
    // （这就是「表格跟代码块不一样」的真实原因）。
    const decls = ruleBodies(tableCss, '.chat-message.user .dt').join('\n')
    expect(decls, '.chat-message.user .dt 必须把组件的实底改成 transparent').toMatch(
      /background\s*:\s*transparent/,
    )
    expect(decls, '.chat-message.user .dt 不该保留主题实底').not.toMatch(/var\(--(?:bg|code)-\w+\)/)
  })
})

describe('表格与代码块必须同值', () => {
  it('主体的 alpha 完全一致', () => {
    const code = blackAlphas(mdCommonCss, '.chat-message.user pre')[0]
    const cell = blackAlphas(tableCss, '.chat-message.user th')[0]
    expect(cell, '表格主体的底色必须和代码块一致').toBe(code)
  })

  it('片头那一档也一致', () => {
    const codeHeader = blackAlphas(
      mdCommonCss, '.chat-message.user .code-block-wrapper .code-block-header',
    )[0]
    const tableHeader = blackAlphas(tableCss, '.chat-message.user .table-block-header')[0]
    expect(tableHeader, '表格标题栏必须和代码块顶栏一致').toBe(codeHeader)
  })

  it('整块表只有一个值：表头与内容行不许再分档', () => {
    const th = blackAlphas(tableCss, '.chat-message.user th')[0]
    const odd = blackAlphas(
      tableCss, '.chat-message.user table:not(.dt-grid) tr:nth-child(odd) td',
    )[0]
    const even = blackAlphas(
      tableCss, '.chat-message.user table:not(.dt-grid) tr:nth-child(even) td',
    )[0]
    expect(odd).toBe(th)
    expect(even).toBe(th)
  })
})
