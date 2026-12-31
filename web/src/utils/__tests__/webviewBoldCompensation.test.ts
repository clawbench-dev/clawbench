import { afterEach, describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'
import {
  WEBVIEW_BOLD_ATTR,
  _flushWebviewBoldCompensationForTest,
  _resetWebviewBoldCompensationForTest,
  installWebviewBoldCompensation,
} from '@/utils/webviewBoldCompensation'

/**
 * Android WebView 的加粗补偿。
 *
 * 背景：WebView 里 `font-weight: 600/700` 是靠加粗轮廓模拟的，看起来比浏览器细。
 * 以前只有 `strong`/`b` 有 `-webkit-text-stroke` 补偿，标题（600）、`th`（600）
 * 等其它半粗元素在手机上是细的。CSS 选不了「计算字重」，所以 JS 给计算字重
 * ≥600 的元素标 `data-wv-bold`，`css/base.css` 在 `[data-webview-mode]` 下描边。
 */

const baseCss = readWebFile('css/base.css')

function add(html: string): HTMLElement {
  const host = document.createElement('div')
  host.innerHTML = html
  document.body.appendChild(host)
  return host
}

function resetDom(): void {
  document.body.innerHTML = ''
  document.documentElement.removeAttribute('data-webview-mode')
}

afterEach(() => {
  _resetWebviewBoldCompensationForTest()
  resetDom()
})

describe('webview bold compensation', () => {
  it('stamps elements whose computed font-weight is 600 or more', () => {
    document.documentElement.setAttribute('data-webview-mode', '')
    add(`
      <h1 style="font-weight: 600">t</h1>
      <p style="font-weight: 400"><strong style="font-weight: 700">b</strong></p>
      <span style="font-weight: 500">medium</span>
    `)
    installWebviewBoldCompensation()
    _flushWebviewBoldCompensationForTest()

    const h1 = document.querySelector('h1')!
    const strong = document.querySelector('strong')!
    const span = document.querySelector('span')!
    expect(h1.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(true)
    expect(strong.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(true)
    expect(span.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(false)
  })

  it('does not stamp anything when the WebView mode attribute is absent', () => {
    add('<h1 style="font-weight: 600">t</h1>')
    installWebviewBoldCompensation()
    _flushWebviewBoldCompensationForTest()
    expect(document.querySelector('h1')!.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(false)
  })

  it('stamps every bold element, and leaves normal-weight descendants unstamped', () => {
    // 描边是继承属性：只标最外层祖先会把普通字重的后代（如标题里的行内 code）
    // 也加粗，所以每个加粗元素各自标记，非加粗后代由 base.css 的
    // `[data-wv-bold] :not([data-wv-bold])` 规则重置回 0。
    document.documentElement.setAttribute('data-webview-mode', '')
    add('<div class="outer" style="font-weight: 600"><span style="font-weight: 700">x</span><em style="font-weight: 400">e</em></div>')
    installWebviewBoldCompensation()
    _flushWebviewBoldCompensationForTest()

    const div = document.querySelector('.outer')!
    const span = document.querySelector('.outer span')!
    const em = document.querySelector('.outer em')!
    expect(div.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(true)
    expect(span.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(true)
    expect(em.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(false)
  })

  it('drops a stale stamp when the element stops being bold', async () => {
    document.documentElement.setAttribute('data-webview-mode', '')
    add('<h1 id="h" style="font-weight: 600">t</h1>')
    installWebviewBoldCompensation()
    _flushWebviewBoldCompensationForTest()
    const h = document.querySelector('#h') as HTMLElement
    expect(h.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(true)

    // 字重掉了（例如换了 class）之后，下一次整篇重扫（切回 webview 模式）要把旧标清掉
    h.style.fontWeight = '400'
    document.documentElement.removeAttribute('data-webview-mode')
    await Promise.resolve()
    await new Promise((r) => setTimeout(r, 10))
    document.documentElement.setAttribute('data-webview-mode', '')
    await Promise.resolve()
    await new Promise((r) => setTimeout(r, 10))
    _flushWebviewBoldCompensationForTest()
    expect(h.hasAttribute(WEBVIEW_BOLD_ATTR)).toBe(false)
  })

  it('css strokes the stamped elements only under [data-webview-mode]', () => {
    expect(baseCss).toContain('[data-webview-mode] [data-wv-bold]')
    expect(baseCss).toMatch(/\[data-webview-mode\] \[data-wv-bold\]\s*\{[^}]*-webkit-text-stroke:\s*0\.12px currentColor/)
    // 继承的描边不能把普通字重的后代也加粗：重置规则必须存在且排在后面
    expect(baseCss).toMatch(/\[data-webview-mode\] \[data-wv-bold\] :not\(\[data-wv-bold\]\)\s*\{[^}]*-webkit-text-stroke:\s*0;?\s*\}/)
    // 桌面 Chromium 有真正的 bold 字形，描边会双重加深 —— 没有 webview-mode 就不生效
    expect(baseCss).not.toMatch(/^\[data-wv-bold\]\s*\{/m)
  })

  it('both entries install it', () => {
    expect(readWebFile('src/main.ts')).toContain('installWebviewBoldCompensation()')
    expect(readWebFile('src/share/main.ts')).toContain('installWebviewBoldCompensation()')
  })
})
