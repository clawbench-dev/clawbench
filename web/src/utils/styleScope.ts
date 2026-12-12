/**
 * 把应用页面的 CSS 限定到它自己的容器里。
 *
 * # 为什么需要
 *
 * 应用页面与主界面同页渲染（没有 iframe），所以应用样式会直接进入主界面的
 * `<head>`。应用里一句 `body { background: #000 }` 或 `:root { --bg: ... }`
 * 会把整个 ClawBench 改掉——待办样例就踩过这个坑。
 *
 * 这里在注入前把每条规则改写成"只在应用容器内生效"：
 *
 *   body { ... }        →  .host-app-page[data-host-app=x] { ... }
 *   :root { --bg: ... } →  .host-app-page[data-host-app=x] { --bg: ... }
 *   .btn { ... }        →  .host-app-page[data-host-app=x] .btn { ... }
 *   html[data-theme]    →  .host-app-page[data-host-app=x] [data-theme]
 *
 * 应用代码一个字都不用改。这是"机制"，不是约定：应用怎么写都漏不出去。
 *
 * # 为什么不直接用 CSSOM
 *
 * `CSSStyleSheet.replaceSync` 只有浏览器有，jsdom 没有——那样这层逻辑就只能靠
 * e2e 测。这里自己扫一遍，纯函数、可单测、不依赖环境。
 *
 * # 已知边界
 *
 * - `@keyframes` 的名字会加应用前缀，规则里的 `animation` / `animation-name`
 *   同步改名，避免两个应用的同名动画互相覆盖。
 * - `@font-face` / `@import` / `@page` 原样保留（它们没有"作用域"这个概念）。
 * - 取不到文本的外部样式表（跨域）由调用方保留原 `<link>`，不在本函数的范围。
 */

/** 作用域前缀：容器自身的属性选择器。 */
export interface ScopeOptions {
  /** 容器选择器，例如 `.host-app-page[data-host-app="todo-app"]`。 */
  scope: string
  /** `@keyframes` 名前缀，通常带应用 id，例如 `todo-app-`。 */
  keyframesPrefix: string
}

/** 这些 at-rule 的块里还是普通规则，需要递归加作用域。 */
const NESTED_AT_RULES = new Set(['media', 'supports', 'layer', 'container', 'scope', 'document'])

/** 这些 at-rule 没有块，读到分号为止。 */
const STATEMENT_AT_RULES = new Set(['import', 'charset', 'namespace'])

/** 跳过空白与注释。 */
function skipTrivia(s: string, i: number): number {
  for (;;) {
    while (i < s.length && /\s/.test(s[i])) i++
    if (s.startsWith('/*', i)) {
      const end = s.indexOf('*/', i + 2)
      i = end === -1 ? s.length : end + 2
      continue
    }
    return i
  }
}

/** 读到 stops 里的某个字符（字符串与注释里的不算）。 */
function readUntil(s: string, i: number, stops: string): { text: string; index: number; stop: string } {
  let text = ''
  let quote = ''
  for (; i < s.length; i++) {
    const c = s[i]
    if (quote) {
      text += c
      if (c === '\\') {
        text += s[i + 1] ?? ''
        i++
      } else if (c === quote) {
        quote = ''
      }
      continue
    }
    if (c === '"' || c === "'") {
      quote = c
      text += c
      continue
    }
    if (s.startsWith('/*', i)) {
      const end = s.indexOf('*/', i + 2)
      i = end === -1 ? s.length : end + 1
      text += ' '
      continue
    }
    if (stops.includes(c)) return { text, index: i, stop: c }
    text += c
  }
  return { text, index: s.length, stop: '' }
}

/** 从 `{` 之后读到配对的 `}`，返回块内文本与结束位置。 */
function readBlock(s: string, i: number): { text: string; end: number } {
  const start = i
  let depth = 1
  let quote = ''
  while (i < s.length) {
    const c = s[i]
    if (quote) {
      if (c === '\\') {
        i += 2
        continue
      }
      if (c === quote) quote = ''
      i++
      continue
    }
    if (c === '"' || c === "'") {
      quote = c
      i++
      continue
    }
    if (s.startsWith('/*', i)) {
      const end = s.indexOf('*/', i + 2)
      i = end === -1 ? s.length : end + 2
      continue
    }
    if (c === '{') depth++
    else if (c === '}') {
      depth--
      if (depth === 0) return { text: s.slice(start, i), end: i + 1 }
    }
    i++
  }
  return { text: s.slice(start), end: s.length }
}

/** 给一个选择器（可能是逗号分隔的列表）加作用域。 */
function scopeSelectorList(selector: string, scope: string): string {
  return selector
    .split(',')
    .map((part) => {
      const t = part.trim()
      if (!t) return ''
      // 整条就是根元素：它要表达的是"应用这一块"，直接换成容器。
      if (/^(html|body|:root)$/i.test(t)) return scope
      // `html[data-theme]` / `body.dark` 这类：去掉根标签，剩下的在容器内找。
      const rest = t.replace(/^(html|body|:root)(?![-\w])/i, '').trim()
      return rest ? `${scope} ${rest}` : scope
    })
    .filter(Boolean)
    .join(', ')
}

/** 把声明里的动画名换成加前缀后的名字。 */
function replaceKeyframeRefs(decls: string, names: Set<string>, prefix: string): string {
  if (names.size === 0) return decls
  return decls.replace(/\b(animation(?:-name)?)\s*:\s*([^;]+)/gi, (_m, prop: string, value: string) => {
    let v = value
    for (const name of names) {
      const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
      v = v.replace(new RegExp(`(^|[\\s,])${escaped}(?=[\\s,]|$)`, 'g'), (_x, lead: string) => lead + prefix + name)
    }
    return `${prop}: ${v}`
  })
}

/** 处理一段规则列表（顶层或某个 at-rule 块内）。 */
function processRules(css: string, options: ScopeOptions, keyframes: Set<string>): string {
  let out = ''
  let i = 0
  while (i < css.length) {
    i = skipTrivia(css, i)
    if (i >= css.length) break

    const head = readUntil(css, i, '{;')
    const prelude = head.text.trim()
    if (head.stop === ';') {
      // `@import ...;` 这类没有块，原样保留。
      out += `${prelude};`
      i = head.index + 1
      continue
    }
    if (head.stop !== '{') {
      out += head.text
      break
    }

    const body = readBlock(css, head.index + 1)
    i = body.end

    if (!prelude.startsWith('@')) {
      out += `${scopeSelectorList(prelude, options.scope)}{${replaceKeyframeRefs(body.text, keyframes, options.keyframesPrefix)}}`
      continue
    }

    const atName = prelude.match(/^@([\w-]+)/)?.[1]?.toLowerCase() ?? ''
    if (STATEMENT_AT_RULES.has(atName)) {
      // 走到这里说明它带了块（写法不标准），原样保留，不猜。
      out += `${prelude}{${body.text}}`
      continue
    }
    if (atName === 'keyframes' || atName === '-webkit-keyframes') {
      const rawName = prelude.replace(/^@(-webkit-)?keyframes\s+/i, '').trim()
      const renamed = rawName ? options.keyframesPrefix + rawName : rawName
      out += `${prelude.replace(rawName, renamed)}{${body.text}}`
      continue
    }
    if (NESTED_AT_RULES.has(atName)) {
      out += `${prelude}{${processRules(body.text, options, keyframes)}}`
      continue
    }
    // @font-face / @page / @property …：没有作用域概念，原样保留。
    out += `${prelude}{${body.text}}`
  }
  return out
}

/** 收集所有 `@keyframes` 的名字（改名与引用替换都要用）。 */
function collectKeyframes(css: string): Set<string> {
  const names = new Set<string>()
  for (const m of css.matchAll(/@(?:-webkit-)?keyframes\s+([\w-]+)/gi)) names.add(m[1])
  return names
}

/**
 * 把一段应用 CSS 限定到 `options.scope` 里。
 *
 * 输入输出都是 CSS 文本；不抛错——解析不了的片段按原样保留，宁可少作用域化
 * 也不要让整个页面样式消失。
 */
export function scopeAppCss(css: string, options: ScopeOptions): string {
  if (!css.trim()) return ''
  return processRules(css, options, collectKeyframes(css))
}
