import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 功能编排页的嵌套关系：它不是左栏页面的最外层，`SettingsCategory` 已经把它包在
 * `.settings-category` 里，页面底色和留白由那一层负责。
 *
 * 这里曾经把同样的留白又写了一遍，两层叠起来，卡片比别的设置页往里缩了 8 像素
 * （实测卡片左边在 64，标准页在 56）。这个测试钉住"只留白一次"。
 */
describe('DockPluginSetting nesting', () => {
  it('does not add a second page inset on top of the SettingsCategory wrapper', () => {
    const css = readWebFile('src/components/settings/DockPluginSetting.vue')
    const rule = css.match(/(?:^|\n)\.dock-plugins\s*\{([^}]*)\}/)
    expect(rule, '.dock-plugins rule must exist').not.toBeNull()
    expect(rule![1]).not.toMatch(/padding:/)
    // The surface belongs to the wrapper; painting it twice made the page look
    // like it started deeper than its siblings.
    expect(rule![1]).not.toMatch(/background:\s*var\(--panel-page-bg\)/)
  })

  it('renders inside the shared category wrapper rather than replacing it', () => {
    // If this ever becomes a root-level page, the rule above would have to be
    // reversed together with this test.
    const src = readWebFile('src/components/settings/SettingsCategory.vue')
    expect(src).toMatch(/categoryId === 'dockPlugins'[\s\S]{0,200}class="settings-category"/)
  })
})
