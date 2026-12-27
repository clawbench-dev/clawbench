import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 画布 Ctrl/Cmd+S 保存的接线守卫（源码断言式，Vue Flow 画布在 jsdom 里挂不动）。
 *
 * 画布的 keydown 监听挂在 window 上，页签是 v-show 常驻挂载的——漏掉「本页签
 * 可见」这道门，用户在别的页签按 Ctrl+S 也会去保存后台那张图。
 */
describe('workflow canvas Ctrl+S save', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const handler = canvas.slice(canvas.indexOf('function onKeydown'))
  const body = handler.slice(0, handler.indexOf('\n}'))

  it('registers the keydown listener on mount and removes it on unmount', () => {
    expect(canvas).toMatch(/onMounted\(\(\) => window\.addEventListener\('keydown', onKeydown\)\)/)
    expect(canvas).toMatch(/window\.removeEventListener\('keydown', onKeydown\)/)
  })

  it('only acts while its own dock tab is the visible one', () => {
    expect(canvas).toMatch(/useTabPanelScope\(\)/)
    expect(body).toMatch(/if \(!panelActive\.value\) return/)
  })

  it('matches Ctrl/Cmd+S without Shift or Alt and swallows the browser save dialog', () => {
    expect(body).toMatch(/e\.ctrlKey \|\| e\.metaKey/)
    expect(body).toMatch(/e\.shiftKey/)
    expect(body).toMatch(/e\.altKey/)
    expect(body).toMatch(/toLowerCase\(\) === 's'/)
    expect(body).toMatch(/e\.preventDefault\(\)/)
  })

  it('does nothing while a confirm dialog is open, or when locked / not dirty', () => {
    expect(body).toMatch(/dialog\.state\.value\.visible/)
    expect(body).toMatch(/if \(!locked\.value && dirty\.value\) void save\(\)/)
  })

  it('also bails out while any drawer is open (prompt editor draft not committed yet)', () => {
    // 提示词抽屉是 CodeEditorModal → BottomSheet 会 pushDrawer；抽屉开着按 Ctrl+S
    // 必须和「确认框开着」一样什么都不做，否则保存的是不含草稿的图。
    const saveBranch = body.slice(body.indexOf("toLowerCase() === 's'"), body.indexOf('if (locked.value) return'))
    expect(saveBranch).toMatch(/dialog\.state\.value\.visible \|\| hasOpenDrawer\.value/)
  })

  it('reuses the header save button path instead of a second save implementation', () => {
    // 头部按钮也是直接调 save()，快捷键走同一条路。
    expect(canvas).toMatch(/data-action="workflow-save"[\s\S]{0,400}?@click="save"/)
    expect(canvas.match(/async function save\(/g)?.length ?? 0).toBe(1)
  })
})
