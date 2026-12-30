import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Markdown 元素分色的守卫测试。
 *
 * 规则在 css/markdown-common.css 末尾（`--md-*` 变量 + 一组
 * `:is(.chat-message.assistant, .markdown-body) …` 规则）：助手气泡与 Markdown
 * 渲染面（文件预览 / 任务详情 / 确认卡）里的标题 / 行内代码 / 引用竖线 / 列表
 * 圆点 / 表头 / 分隔线 / 删除线 / 斜体各用一种颜色。颜色来自每套主题自己的语法
 * 配色（--code-syntax-*），没有开关，始终生效。
 *
 * 为什么读源码算对比度：jsdom 没有 CSS 引擎（没有 color-mix / var），只能照
 * annotationContrast.css.test.ts 的做法把配方从样式表里读回来、自己算 WCAG 比值。
 */

const css = readWebFile('css/markdown-common.css')
const tableCss = readWebFile('css/table.css')
const variables = readWebFile('css/variables.css')

/** 去掉注释，免得注释里的词句满足断言。 */
function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** 取某个选择器（整条相等）的声明体；没有则返回 null。 */
function declarationsFor(source: string, selector: string): string | null {
  const clean = stripComments(source)
  for (const m of clean.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const selectors = m[1].split(',').map(s => s.trim().replace(/\s+/g, ' '))
    if (selectors.includes(selector)) return m[2]
  }
  return null
}

// ── 颜色 maths（与 annotationContrast.css.test.ts 同一套） ────────────────────

type RGB = [number, number, number]

function hex(value: string): RGB {
  const h = value.replace('#', '').trim()
  if (h.length === 3) return [parseInt(h[0] + h[0], 16), parseInt(h[1] + h[1], 16), parseInt(h[2] + h[2], 16)]
  return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)]
}

function relativeLuminance([r, g, b]: RGB): number {
  const f = (c: number) => {
    const s = c / 255
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b)
}

function contrast(a: RGB, b: RGB): number {
  const [hi, lo] = [relativeLuminance(a), relativeLuminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

function mix(a: RGB, b: RGB, shareOfA: number): RGB {
  return [0, 1, 2].map(i => Math.round(a[i] * shareOfA + b[i] * (1 - shareOfA))) as RGB
}

// ── 主题表 ────────────────────────────────────────────────────────────────────

interface Theme { name: string; tokens: Map<string, string> }

const themes: Theme[] = [...variables.matchAll(/\[data-theme="([^"]+)"\]\s*\{([\s\S]*?)\n\}/g)].map(([, name, body]) => {
  const tokens = new Map<string, string>()
  for (const m of body.matchAll(/(--[a-z0-9-]+)\s*:\s*(#[0-9a-fA-F]{6})\s*;/g)) tokens.set(m[1], m[2])
  return { name, tokens }
})

const DARK_IDS = new Set([
  'solarized-dark', 'monokai', 'material-darker', 'dark-plus', 'bluloco-dark', 'nord', 'everforest-dark',
  'one-dark-pro', 'dracula', 'rose-pine', 'gruvbox-dark', 'solarized-deep', 'github-dark', 'catppuccin-mocha',
  'vitesse-dark', 'tokyo-night', 'kanagawa', 'ayu-dark', 'night-owl', 'high-contrast-dark',
])

const BACKGROUNDS = ['--bg-primary', '--bg-secondary', '--bg-tertiary', '--bg-elevated', '--code-bg'] as const

/**
 * 一条 `--md-*` 配方在 36 套主题 × 5 个底色上的最差对比度。
 *
 * 配方形状只有一种：`color-mix(in srgb, var(--x) N%, #000|#fff)` —— N% 是语法色
 * 的占比，其余掺黑（浅色主题）或掺白（深色主题）压饱和度。
 */
function parseRecipe(recipe: string): { token: string; share: number; ink: RGB } {
  const m = recipe.match(/color-mix\(\s*in srgb\s*,\s*var\((--[a-z0-9-]+)\)\s+(\d+)%\s*,\s*(#000|#fff)\s*\)/i)
  expect(m, `unexpected --md-* recipe shape: ${recipe}`).not.toBeNull()
  const [, token, pct, ink] = m!
  return {
    token: token!,
    share: Number(pct) / 100,
    ink: ink!.toLowerCase() === '#000' ? [0, 0, 0] : [255, 255, 255],
  }
}

/** 浅色配方掺黑、深色配方掺白；按主题的明暗各取一条。 */
function worstContrast(lightRecipe: string, darkRecipe: string): { ratio: number; where: string } {
  const light = parseRecipe(lightRecipe)
  const dark = parseRecipe(darkRecipe)
  let worst = { ratio: Infinity, where: '' }
  for (const theme of themes) {
    const { token, share, ink } = DARK_IDS.has(theme.name) ? dark : light
    const base = theme.tokens.get(token)
    expect(base, `theme "${theme.name}" must define ${token}`).toBeTruthy()
    const fg = mix(hex(base!), ink, share)
    for (const bgToken of BACKGROUNDS) {
      const bg = theme.tokens.get(bgToken)
      if (!bg) continue
      const ratio = contrast(fg, hex(bg))
      if (ratio < worst.ratio) worst = { ratio, where: `${theme.name} / ${bgToken}` }
    }
  }
  return worst
}

// ── 配方与规则的接线 ──────────────────────────────────────────────────────────

/** 每个 `--md-*` 变量被哪个元素消费（读回来而不是手写，防止改了变量名没改规则）。 */
const MD_TOKENS = ['--md-h1', '--md-h2', '--md-h3', '--md-h4', '--md-code', '--md-quote', '--md-marker', '--md-th', '--md-hr', '--md-del'] as const

function tokenBlock(block: ':root[data-theme-base="light"]' | ':root[data-theme-base="dark"]'): Map<string, string> {
  const body = declarationsFor(css, block)
  expect(body, `missing ${block}`).not.toBeNull()
  return new Map([...body!.matchAll(/(--md-[a-z0-9-]+)\s*:\s*([^;]+);/g)].map(m => [m[1], m[2].trim()]))
}

describe('markdown element colors', () => {
  it('colors every element in assistant bubbles and markdown bodies, and each rule consumes its own token', () => {
    const clean = stripComments(css)
    // 每条规则都必须同时覆盖助手气泡与 .markdown-body，且不碰用户气泡
    const rules = [...clean.matchAll(/^(:is\(\.chat-message\.assistant, \.markdown-body\)[^{]*)\{([^}]*)\}/gm)]
    expect(rules.length).toBeGreaterThanOrEqual(10)
    for (const [, selector, body] of rules) {
      expect(selector).not.toContain('.chat-message.user')
      expect(body.trim(), `rule ${selector} must be a single var() declaration`).toMatch(/^(color|border-left-color|border-top-color)\s*:\s*var\((--md-[a-z0-9-]+|--text-secondary)\)\s*;?$/)
    }
    // 十个元素各自有一条规则
    for (const sel of ['h1', 'h2', 'h3', 'h4', ':not(pre) > code', 'blockquote', 'li', 'th', 'hr', 'del', 'em']) {
      expect(rules.some(([, s]) => s.includes(sel)), `missing rule for ${sel}`).toBeTruthy()
    }
    // 十个 --md-* 变量都被规则消费（反过来：变量表里没有没人用的）
    const used = new Set([...clean.matchAll(/var\((--md-[a-z0-9-]+)\)/g)].map(m => m[1]))
    for (const tok of MD_TOKENS) expect(used, `${tok} must be consumed by a rule`).toContain(tok)
  })

  it('excludes thinking content and annotation chips from the coloring', () => {
    const clean = stripComments(css)
    // 深度思考区是整块压成次级文字的安静小字，不该被染上色
    for (const sel of ['h1', 'h2', 'h3', 'h4', 'blockquote', 'th', 'hr', 'del', 'em', 'li']) {
      const line = clean.split('\n').find(l => l.startsWith(':is(.chat-message.assistant, .markdown-body)') && l.includes(sel) && l.includes('{'))
      expect(line, `rule for ${sel} must exclude thinking`).toContain(':not(.thinking-inline-content *)')
    }
    // 行内代码的规则不能命中带标注类名的 <code> 芯片（文件路径 / commit / 分支 / worktree）
    const codeRule = clean.split('\n').find(l => l.includes(':not(pre) > code'))!
    for (const cls of ['.chat-file-path', '.chat-commit-hash', '.chat-commit-hash-pending', '.chat-worktree-path', '.chat-branch-name']) {
      expect(codeRule, `inline code rule must not hit ${cls} chips`).toContain(`:not(${cls})`)
    }
  })

  it('derives the colors from each theme own syntax palette, not the shared accent', () => {
    const clean = stripComments(css)
    expect(clean).not.toContain('color-mix(in srgb, var(--accent-color)')
    // 明暗两套各声明一次同一组变量，配方只差掺黑 / 掺白
    const light = tokenBlock(':root[data-theme-base="light"]')
    const dark = tokenBlock(':root[data-theme-base="dark"]')
    expect([...light.keys()].sort()).toEqual([...dark.keys()].sort())
    for (const tok of MD_TOKENS) {
      expect(light.get(tok), `${tok} must use a syntax token`).toMatch(/--code-syntax-|--color-red/)
      expect(dark.get(tok), `${tok} dark block must mirror the light one`).toBe(light.get(tok)!.replace('#000', '#fff'))
    }
    // 每个元素各用一个不同的语法色 token，避免同一主题里多个元素撞色
    expect(light.get('--md-code')).toContain('--code-syntax-type')
    expect(light.get('--md-quote')).toContain('--code-syntax-keyword')
    expect(light.get('--md-marker')).toContain('--code-syntax-string')
    expect(light.get('--md-th')).toContain('--code-syntax-number')
    expect(light.get('--md-hr')).toContain('--code-syntax-comment')
    expect(light.get('--md-del')).toContain('--color-red')
  })

  it('keeps every token above 4.5:1 on all 36 themes and all five backgrounds', () => {
    const light = tokenBlock(':root[data-theme-base="light"]')
    const dark = tokenBlock(':root[data-theme-base="dark"]')
    for (const tok of MD_TOKENS) {
      const { ratio, where } = worstContrast(light.get(tok)!, dark.get(tok)!)
      expect(ratio, `${tok} (${light.get(tok)}) is too low: ${ratio.toFixed(2)} on ${where}`).toBeGreaterThanOrEqual(4.5)
    }
  })

  it('paints the DataTable header (the real markdown table) with the same --md-th', () => {
    // markdown 表格在聊天与文件预览里都走 DataTable（.dt-grid），它的表头色在
    // table.css 里由更高特异性的规则给出 —— 那里必须用同一条 --md-th，否则表头
    // 色永远不生效。
    const cleanTable = stripComments(tableCss)
    expect(cleanTable).toMatch(/\.chat-message\.assistant \.dt\.is-data \.dt-grid th[\s\S]*?color:\s*var\(--md-th\)/)
    expect(cleanTable).toMatch(/\.markdown-body \.dt\.is-data \.dt-grid th[\s\S]*?color:\s*var\(--md-th\)/)
    expect(cleanTable).toMatch(/\.chat-message\.assistant \.dt:not\(\.is-data\) \.dt-grid th[\s\S]*?color:\s*var\(--md-th\)/)
    // 用户气泡的表头仍是白字，不能被染
    const userTh = declarationsFor(tableCss, '.chat-message.user .dt .dt-grid th')
    expect(userTh).toContain('rgba(255, 255, 255, 0.95)')
  })

  it('has no switch: no settings row, no config key, no boot script, no gating attribute', () => {
    const clean = stripComments(css)
    expect(clean).not.toContain('data-md-element-colors')
    expect(readWebFile('src/components/settings/SettingsItem.vue')).not.toContain('mdElementColors')
    expect(readWebFile('src/composables/useSettingsConfig.ts')).not.toContain('mdElementColors')
    expect(readWebFile('src/components/settings/settingsFieldMap.ts')).not.toContain('mdElementColors')
    for (const html of [readWebFile('index.html'), readWebFile('share.html')]) {
      expect(html).not.toContain('mdElementColors')
      expect(html).not.toContain('data-md-element-colors')
    }
  })
})
