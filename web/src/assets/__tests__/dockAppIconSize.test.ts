import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * 应用自定义图标必须和它替换掉的 lucide 图标同尺寸。
 *
 * 之前组件里写的是 `width: 1em`：跟着字号走，比宽栏的 20dp / 窄栏的 16dp 小一圈，
 * 在一排图标里看起来像没加载完整。尺寸规则统一放在 dock.css（和 `.dock-btn svg`
 * 挨着），这条测试钉住两处数字，避免以后又各改各的。
 */
const dockCss = readFileSync(resolve(__dirname, '../dock.css'), 'utf-8')
const button = readFileSync(
  resolve(__dirname, '../../components/dock/DockTabButton.vue'),
  'utf-8',
)

describe('dock 应用图标尺寸', () => {
  it('窄栏与 lucide 图标一致（16dp）', () => {
    expect(dockCss).toMatch(
      /\.dock-btn img\.dock-app-icon\s*\{[^}]*width:\s*calc\(16 \* var\(--dp\)\)/,
    )
  })

  it('宽栏跟随宽栏图标放大（20dp）', () => {
    expect(dockCss).toMatch(
      /\.wide-dock \.dock-btn img\.dock-app-icon\s*\{[^}]*width:\s*calc\(20 \* var\(--dp\)\)/,
    )
  })

  it('溢出菜单里的应用行也是 16dp', () => {
    expect(dockCss).toMatch(
      /\.dock-overflow-item img\.dock-app-icon\s*\{[^}]*width:\s*calc\(16 \* var\(--dp\)\)/,
    )
  })

  it('组件本身不再自己定尺寸（否则又会和 dock.css 打架）', () => {
    expect(button).not.toMatch(/\.dock-app-icon\s*\{[^}]*width:/)
  })

  it('非正方形图标等比缩进盒子、带圆角（HostAppTabButton 删掉时丢过这两条）', () => {
    for (const selector of ['.dock-btn img.dock-app-icon', '.dock-overflow-item img.dock-app-icon']) {
      const start = dockCss.indexOf(`${selector} {`)
      expect(start, `${selector} rule not found`).toBeGreaterThan(-1)
      const body = dockCss.slice(start, start + dockCss.slice(start).indexOf('}'))
      expect(body).toMatch(/object-fit:\s*contain/)
      expect(body).toMatch(/border-radius:/)
    }
  })

  it('坏应用的红色标记有样式（不是和 liveDot 同一种强调色圆点）', () => {
    expect(dockCss).toMatch(/\.dock-badge\.app-badge-bad\s*\{[^}]*background:\s*var\(--color-red/)
    expect(dockCss).toMatch(/\.dock-overflow-item \.app-badge-bad-text\s*\{[^}]*color:\s*var\(--color-red/)
  })
})
