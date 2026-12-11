import { describe, expect, it } from 'vitest'
import { scopeAppCss } from '../styleScope'

const opts = { scope: '.host-app-page[data-host-app="demo"]', keyframesPrefix: 'demo-' }
const scoped = (css: string) => scopeAppCss(css, opts)

/**
 * 这一层是"应用样式不许漏到主界面"的机制所在。
 *
 * 每条用例对应一种真实的写法：待办样例就是因为写了 body / :root / * 才把整个
 * ClawBench 改了。这里钉的是"无论应用怎么写，出来的 CSS 都只能命中容器内部"。
 */
describe('scopeAppCss', () => {
  it('body / html / :root 变成容器本身', () => {
    expect(scoped('body { background: #000 }')).toBe(`${opts.scope}{ background: #000 }`)
    expect(scoped('html { height: 100% }')).toBe(`${opts.scope}{ height: 100% }`)
    expect(scoped(':root { --bg: #000 }')).toBe(`${opts.scope}{ --bg: #000 }`)
  })

  it('普通选择器加前缀', () => {
    expect(scoped('.btn { color: red }')).toBe(`${opts.scope} .btn{ color: red }`)
  })

  it('逗号列表逐条加前缀', () => {
    const out = scoped('.a, .b { color: red }')
    expect(out).toContain(`${opts.scope} .a`)
    expect(out).toContain(`${opts.scope} .b`)
  })

  it('* 只作用于容器内部', () => {
    expect(scoped('* { box-sizing: border-box }')).toBe(`${opts.scope} *{ box-sizing: border-box }`)
  })

  it('html[data-theme] 去掉标签，在容器里找', () => {
    const out = scoped('html[data-theme="dark"] { --bg: #000 }')
    expect(out).toBe(`${opts.scope} [data-theme="dark"]{ --bg: #000 }`)
  })

  it('@media 里的规则也加作用域', () => {
    const out = scoped('@media (max-width: 600px) { body { color: red } }')
    expect(out).toContain('@media (max-width: 600px)')
    expect(out).toContain(`${opts.scope}{ color: red }`)
    expect(out).not.toMatch(/(^|[^\w-])body\s*\{/)
  })

  it('@keyframes 改名，animation 引用跟着改', () => {
    const css = '@keyframes spin { to { transform: rotate(360deg) } } .x { animation: spin 1s linear }'
    const out = scoped(css)
    expect(out).toContain('@keyframes demo-spin')
    expect(out).toContain('animation: demo-spin 1s linear')
    expect(out).not.toContain('@keyframes spin')
  })

  it('animation-name 也改名', () => {
    const out = scoped('@keyframes pulse { to { opacity: 0 } } .x { animation-name: pulse }')
    expect(out).toContain('animation-name: demo-pulse')
  })

  it('注释里的 body 不会被当成选择器', () => {
    const out = scoped('/* body { color: red } */ .a { color: blue }')
    expect(out).not.toContain('body {')
    expect(out).toContain(`${opts.scope} .a`)
  })

  it('字符串里的花括号不会打乱解析', () => {
    const out = scoped('.a::after { content: "}" }')
    expect(out).toBe(`${opts.scope} .a::after{ content: "}" }`)
  })

  it('@font-face 原样保留（没有作用域概念）', () => {
    const out = scoped('@font-face { font-family: X; src: url(x.woff2) }')
    expect(out).toContain('@font-face')
    expect(out).toContain('font-family: X')
  })

  it('空输入返回空串', () => {
    expect(scoped('')).toBe('')
    expect(scoped('   ')).toBe('')
  })
})
