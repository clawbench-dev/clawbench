import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 画布头部的三条约定（jsdom 没有布局，按源码钉）：
 *  1. 图标动作统一走公共 ActionBar，每个按钮有悬停气泡（v-tip），没有可见文字；
 *  2. 名称区宽度跟着内容走（不再写死 flex-basis），但留最小宽度；
 *  3. 名称区和右侧工具块之间有一条分隔 + 工具块自己的底色，挤在一起也能分开看；
 *  4. 节点创建入口挪进 header 的 ＋ 按钮（原来的左侧节点条已删除）。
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

const canvasSfc = readWebFile('src/components/workflow/WorkflowCanvas.vue')

function rule(sfc: string, cls: string): string {
  const css = sfc.replace(/<script[\s\S]*?<\/script>/, '').replace(/\/\*[\s\S]*?\*\//g, '')
  const m = css.match(new RegExp(`\\.${cls}\\s*\\{([^}]*)\\}`))
  return m ? m[1] : ''
}

describe('workflow canvas header', () => {
  it('uses the shared ActionBar for its icon row', () => {
    expect(canvasSfc).toMatch(/import ActionBar from '@\/components\/common\/ActionBar\.vue'/)
    expect(canvasSfc).toMatch(/<ActionBar class="wf-header-actions" mode="menu" align="end" size="header" v-tip>/)
  })

  it('gives every header action an icon-only button with a tooltip', () => {
    for (const action of ['workflow-refresh', 'workflow-check', 'workflow-save', 'workflow-run']) {
      expect(canvasSfc, `${action} must be an icon button`).toMatch(
        new RegExp(`data-action="${action}"[\\s\\S]{0,400}?<[A-Z][A-Za-z0-9]* :size="14" />`),
      )
      expect(canvasSfc, `${action} must carry a tooltip`).toMatch(
        new RegExp(`data-action="${action}"[\\s\\S]{0,400}?:title="[^"]+"`),
      )
    }
    // 头部不再出现带文字标签的旧按钮。
    const header = canvasSfc.slice(canvasSfc.indexOf('wf-canvas-header'), canvasSfc.indexOf('<PanelSkeleton'))
    expect(header).not.toMatch(/class="wf-btn"/)
  })

  it('names the auto-approve switch with a different glyph per state and reports it', () => {
    expect(canvasSfc).toMatch(/<ShieldCheck v-if="autoApprove" :size="14" \/>/)
    expect(canvasSfc).toMatch(/<ShieldOff v-else :size="14" \/>/)
    expect(canvasSfc).toMatch(/autoApprove\.value \? 'workflow\.canvas\.autoApproveOn' : 'workflow\.canvas\.autoApproveOff'/)
  })

  it('keeps the auto-approve menu row short and puts the long hint in the tooltip', () => {
    // 「更多」菜单的行文案取自 title：title 必须是短名，长说明只能走 data-tip（v-tip 的气泡）。
    const btn = canvasSfc.slice(
      canvasSfc.indexOf('data-role="workflow-auto-approve"'),
      canvasSfc.indexOf('data-role="workflow-auto-approve"') + 600,
    )
    expect(btn).toMatch(/:title="t\('workflow\.canvas\.autoApprove'\)"/)
    expect(btn).toMatch(/:data-tip="t\('workflow\.canvas\.autoApproveHint'\)"/)
  })

  it('sizes the name area to its content with a floor instead of a fixed basis', () => {
    const decls = rule(canvasSfc, 'wf-name-btn')
    expect(decls, '.wf-name-btn rule must exist').not.toBe('')
    expect(decls).toMatch(/flex:\s*0 1 auto/)
    expect(decls).toMatch(/min-width:\s*calc\(80 \* var\(--dp\)\)/)
    expect(decls).not.toMatch(/flex:\s*0 1 calc\(/)
  })

  it('grows with the header so folding is reversible', () => {
    // `flex: 0 1 auto` 时栏不跟着变宽：拉窄折叠后内容缩到「一个按钮+更多」，
    // 再拉宽栏也不长回去，ActionBar 量到的可用宽度没变，按钮永远回不来。
    const decls = rule(canvasSfc, 'wf-header-toolbar')
    expect(decls).toMatch(/flex:\s*1 1 auto/)
    expect(decls).toMatch(/min-width:\s*0/)
  })

  it('keeps the readonly banner inside the ActionBar so it hugs the buttons', () => {
    const bar = canvasSfc.slice(canvasSfc.indexOf('<ActionBar class="wf-header-actions"'))
    const toolbar = canvasSfc.slice(canvasSfc.indexOf('class="wf-header-toolbar"'), canvasSfc.indexOf('<ActionBar class="wf-header-actions"'))
    expect(toolbar).not.toContain('wf-run-banner')
    expect(bar.slice(0, bar.indexOf('</ActionBar>'))).toContain('wf-run-banner')
  })

  it('separates the title from the action block visually', () => {
    const decls = rule(canvasSfc, 'wf-header-toolbar')
    expect(decls, '.wf-header-toolbar rule must exist').not.toBe('')
    // 只有一条竖线分隔：不要外框、不要底色。
    expect(decls).toMatch(/border-left:\s*1px solid var\(--border-color/)
    expect(decls).not.toMatch(/(^|[^-])border:/)
    expect(decls).not.toMatch(/background:/)
  })

  it('floats node creation as a round ＋ button on the canvas, outside the ActionBar', () => {
    expect(canvasSfc).not.toMatch(/NodePalette/)
    // 悬浮按钮在画布区、不在 header 的 ActionBar 里。
    const barEnd = canvasSfc.indexOf('</ActionBar>')
    const fabAt = canvasSfc.indexOf('class="wf-add-fab"')
    expect(fabAt).toBeGreaterThan(barEnd)
    expect(canvasSfc).toMatch(/data-action="workflow-add-node"/)
    // 节点只有专家一种：点一下直接建节点，不再弹节点类型菜单。
    expect(canvasSfc).not.toMatch(/addMenuOpen/)
    expect(canvasSfc).not.toMatch(/data-node-type=/)
  })

  it('styles the add button as a round floating button in the top-left', () => {
    const decls = canvasSfc.match(/\.wf-add-fab\s*\{([^}]*)\}/)
    expect(decls, '.wf-add-fab rule must exist').not.toBeNull()
    expect(decls![1]).toMatch(/position:\s*absolute/)
    expect(decls![1]).toMatch(/top:/)
    expect(decls![1]).toMatch(/left:/)
    expect(decls![1]).toMatch(/border-radius:\s*var\(--radius-full\)/)
  })

  it('keeps the add button below the inspector panel so they never overlap', () => {
    // 右侧面板两种排布都要压住悬浮按钮，否则左栏被压窄、面板挤到画布上时按钮会画在面板上。
    const fab = canvasSfc.match(/\.wf-add-fab\s*\{([^}]*)\}/)![1]
    const overlay = canvasSfc.match(/\.wf-inspector-slot\.is-overlay\s*\{([^}]*)\}/)![1]
    const inline = canvasSfc.match(/\.wf-inspector-slot\s*\{([^}]*)\}/)![1]
    const z = (css: string) => Number(css.match(/z-index:\s*(\d+)/)![1])
    expect(z(fab)).toBeLessThan(z(overlay))
    expect(z(fab)).toBeLessThan(z(inline))
  })

  it('never uses the translucent --bg-hover on an opaque surface (it turns the button see-through)', () => {
    const css = canvasSfc.replace(/\/\*[\s\S]*?\*\//g, '')
    expect(css).not.toMatch(/background:\s*var\(--bg-hover\)/)
  })
})
