import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Markdown 元素分色的守卫测试。
 *
 * 规则在 css/markdown-common.css 末尾：助手气泡（.chat-message.assistant）与
 * Markdown 渲染面（.markdown-body）里的标题 / 行内代码 / 引用竖线 / 列表圆点 /
 * 表头 / 分隔线 / 删除线 / 斜体各用一种颜色，颜色来自每套主题自己的语法配色
 * （--code-syntax-*）。没有开关——这是主题配色的一部分，始终生效。
 */

const css = readWebFile('css/markdown-common.css')

/** 去掉注释，免得注释里的词句满足断言。 */
function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, '')
}

describe('markdown element colors', () => {
  it('colors every element in assistant bubbles and markdown bodies, but not user bubbles', () => {
    const clean = stripComments(css)
    for (const sel of ['h1', 'h2', 'h3', 'h4', 'blockquote', 'li::marker', 'th', 'hr', 'del', 'em']) {
      const rule = clean.split('\n').find(l => l.startsWith(':is(.chat-message.assistant, .markdown-body)') && l.includes(sel))
      expect(rule, `missing rule for ${sel}`).toBeTruthy()
    }
    // 没有任何门控属性 / 开关：规则无条件生效
    expect(clean).not.toContain('data-md-element-colors')
    // 用户气泡不在这组规则里
    for (const line of clean.split('\n').filter(l => l.includes(':is(.chat-message.assistant, .markdown-body)'))) {
      expect(line).not.toContain('.chat-message.user')
    }
  })

  it('derives the colors from each theme own syntax palette, not the shared accent', () => {
    const clean = stripComments(css)
    // 每套主题自己的语法色是唯一来源；强调色在 36 套里 22 套都是蓝色，不能用
    expect(clean).not.toContain('color-mix(in srgb, var(--accent-color)')
    expect(clean).toContain('--md-h1: color-mix(in srgb, var(--code-syntax-heading) 55%, #000)')
    expect(clean).toContain('--md-h1: color-mix(in srgb, var(--code-syntax-heading) 55%, #fff)')
    // 明暗两套各声明一次，保证压住饱和度后对比度仍达标
    expect(clean).toContain(':root[data-theme-base="light"] {')
    expect(clean).toContain(':root[data-theme-base="dark"] {')
    // 每个元素各用一个不同的语法色 token，避免同一主题里多个元素撞色
    expect(clean).toContain('--md-code: color-mix(in srgb, var(--code-syntax-type) 55%')
    expect(clean).toContain('--md-quote: color-mix(in srgb, var(--code-syntax-keyword) 55%')
    expect(clean).toContain('--md-marker: color-mix(in srgb, var(--code-syntax-string) 55%')
    expect(clean).toContain('--md-th: color-mix(in srgb, var(--code-syntax-number) 55%')
    expect(clean).toContain('--md-hr: color-mix(in srgb, var(--code-syntax-comment) 45%')
    expect(clean).toContain('--md-del: color-mix(in srgb, var(--color-red) 55%')
  })

  it('has no leftover switch: no settings row, no config key, no boot script', () => {
    const settingsItem = readWebFile('src/components/settings/SettingsItem.vue')
    const config = readWebFile('src/composables/useSettingsConfig.ts')
    const fieldMap = readWebFile('src/components/settings/settingsFieldMap.ts')
    expect(settingsItem).not.toContain('mdElementColors')
    expect(settingsItem).not.toContain('theme-picker-md-colors')
    expect(config).not.toContain('mdElementColors')
    expect(fieldMap).not.toContain('mdElementColors')
    for (const html of [readWebFile('index.html'), readWebFile('share.html')]) {
      expect(html).not.toContain('mdElementColors')
      expect(html).not.toContain('data-md-element-colors')
    }
  })
})
