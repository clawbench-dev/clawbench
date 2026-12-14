import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 用户消息气泡里的混色强度契约。
 *
 * 气泡底色 = `--user-msg-color`（一套饱和的中明度色），气泡里所有文字都是
 * 白字。所以「往气泡色上叠什么」只有两个方向：
 *
 *   - 叠黑 = 压暗 → 白字对比度**上升**；
 *   - 叠白 = 提亮 → 白字对比度**下降**（ayu-light 上的白字会跌到 2.8:1，
 *     也就是用户说的「看不清楚」）。
 *
 * 所以可调的自变量只有黑色遮罩的**浓度**。这两条契约钉住的就是它：
 *
 *   1. 浓度必须在「淡」的那一档（≤ 0.12、表头与代码块 ≤ 0.09）——旧值是
 *      0.15/0.10，用户反馈「混得太严重」；
 *   2. 不能降到 0——那就分不出「这是代码块 / 这是表头」，等于取消分层。
 *      下界统一定在 0.02。
 *
 * 阈值不是拍脑袋：36 套主题的 `--user-msg-color` 里最浅的一套是 ayu-light
 * （白字 3.32:1）。黑色遮罩 0.15 → 4.42、0.09 → 3.96、0.08 → 3.87、
 * 0.04 → 3.60，全部高于气泡本身——即「变淡」不会以可读性为代价。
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

/** 取某条选择器命中的所有规则体（同名选择器在本文件里出现多次时不能漏）。 */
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

const LIGHT = 0.12 // 「淡」的上界（表头栏 / 工具条 / 悬停行这一档）
const HEADER_MAX = 0.09 // 表头与代码块：气泡里最深的那一档，不许再深
const FLOOR = 0.02 // 不能降到 0，否则分层消失

function expectFadingRule(source: string, selector: string, max: number): void {
  const alphas = blackAlphas(source, selector)
  expect(alphas.length, `${selector} 应该声明一条黑色遮罩`).toBeGreaterThan(0)
  for (const a of alphas) {
    expect(a, `${selector} 混色过重（${a} > ${max}）`).toBeLessThanOrEqual(max)
    expect(a, `${selector} 混色过淡（${a} < ${FLOOR}），分层会消失`).toBeGreaterThanOrEqual(FLOOR)
  }
}

describe('用户气泡里的表格混色（轻微）', () => {
  it('表头这一档最重，但不超过 0.09（悬停态放宽到 0.15）', () => {
    expectFadingRule(tableCss, '.chat-message.user th', HEADER_MAX)
    for (const s of [
      '.chat-message.user .dt.is-data .dt-grid th',
      '.chat-message.user .dt:not(.is-data) .dt-grid th',
    ]) {
      expectFadingRule(tableCss, s, HEADER_MAX)
    }
    expectFadingRule(tableCss, '.chat-message.user .dt .dt-grid th:hover', LIGHT)
  })

  it('斑马纹两档都更淡，且奇偶行仍有差异（否则看不出行）', () => {
    const odd = blackAlphas(
      tableCss, '.chat-message.user table:not(.dt-grid) tr:nth-child(odd) td',
    )
    const even = blackAlphas(
      tableCss, '.chat-message.user table:not(.dt-grid) tr:nth-child(even) td',
    )
    expect(odd[0]).toBeLessThanOrEqual(LIGHT)
    expect(even[0]).toBeLessThanOrEqual(LIGHT)
    expect(even[0], '偶数行必须比奇数行深一档').toBeGreaterThan(odd[0])
    expect(even[0] - odd[0], '两档之差太小就看不出斑马纹').toBeGreaterThanOrEqual(0.02)
  })

  it('表头栏 / 工具条也走淡的一档', () => {
    expectFadingRule(tableCss, '.chat-message.user .table-block-header', LIGHT)
    expectFadingRule(tableCss, '.chat-message.user .dt-head', LIGHT)
    expectFadingRule(tableCss, '.chat-message.user .dt-bar', LIGHT)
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
})

describe('用户气泡里的代码块混色（变淡）', () => {
  it('pre / 行内 code 都降到 0.09 以内', () => {
    expectFadingRule(mdCommonCss, '.chat-message.user pre', HEADER_MAX)
    expectFadingRule(mdCommonCss, '.chat-message.user code', HEADER_MAX)
  })

  it('ChatMessageItem 里的同名规则必须与 markdown-common 同步', () => {
    // 两条规则都命中同一个 <pre> / <code>，只改一处会有一半赢一半输。
    const inItem = blackAlphas(chatItem, '.chat-message.user pre')
    const inCss = blackAlphas(mdCommonCss, '.chat-message.user pre')
    expect(inItem, 'ChatMessageItem 里的 .chat-message.user pre 应该有一档遮罩').not.toEqual([])
    expect(inItem[0]).toBe(inCss[0])
  })

  it('代码块比行内 code 淡或等淡：整段文本更怕压黑', () => {
    const block = blackAlphas(mdCommonCss, '.chat-message.user pre')[0]
    const inline = blackAlphas(mdCommonCss, '.chat-message.user code')[0]
    expect(block).toBeLessThanOrEqual(inline)
  })
})
