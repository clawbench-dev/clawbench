import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 会议列表 / 详情头部的右侧工具条必须能跟着头部变宽（和画布头部
 * `.wf-header-toolbar` 同一个坑，jsdom 没有布局，只能按源码钉）。
 *
 * 以前它靠前面的 `.meeting-header__spacer`（flex: 1）推到右边，工具条自己的
 * 宽度只等于当前内容宽：拉窄 → ActionBar 折叠 → 内容缩到「一个按钮 + 更多」→
 * 再拉宽它不长回去，ActionBar 量到的可用宽度没变，按钮永远回不来。
 */

const ROOT = join(__dirname, '..', '..', '..', '..', '..')

function source(relative: string): string {
  return readFileSync(join(ROOT, relative), 'utf8')
}

function ruleDecls(css: string, selector: string): Record<string, string> {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const m = css.replace(/\/\*[\s\S]*?\*\//g, '').match(new RegExp(`${escaped}\\s*\\{([^}]*)\\}`))
  if (!m) throw new Error(`rule ${selector} not found`)
  const out: Record<string, string> = {}
  for (const decl of m[1].split(';')) {
    const i = decl.indexOf(':')
    if (i < 0) continue
    const prop = decl.slice(0, i).trim()
    const value = decl.slice(i + 1).trim().replace(/\s+/g, ' ')
    if (prop) out[prop] = value
  }
  return out
}

const sharedSheet = source('web/src/assets/meeting-panel.css')

const HEADER_SCREENS = ['MeetingList.vue', 'MeetingDetail.vue']

describe('meeting header actions grow with the header so folding is reversible', () => {
  it('declares .meeting-actions as a growing flex item in the shared sheet', () => {
    const decls = ruleDecls(sharedSheet, '.meeting-actions')
    expect(decls.flex).toBe('1 1 auto')
    expect(decls['min-width']).toBe('0')
  })

  it.each(HEADER_SCREENS)('%s aligns the bar to the end and drops the spacer', (file) => {
    const src = source(join('web/src/components/live', file))
    const header = src.slice(src.indexOf('class="meeting-header"'), src.indexOf('</ActionBar>'))
    // align="end" 把按钮贴右——spacer 拿掉后全靠它。
    expect(header).toMatch(/<ActionBar class="meeting-actions" mode="menu" align="end" size="bar" v-tip>/)
    expect(header).not.toContain('meeting-header__spacer')
  })

  it('keeps the spacer rule for the screens that still use it (footer / forms)', () => {
    // MeetingDetail 的底部栏、创建/加入页的头部还在用 spacer。
    expect(ruleDecls(sharedSheet, '.meeting-header__spacer').flex).toBe('1')
  })
})
