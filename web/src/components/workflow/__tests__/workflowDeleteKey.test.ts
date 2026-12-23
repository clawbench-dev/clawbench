import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 画布删除键的接线守卫（源码断言式，Vue Flow 画布在 jsdom 里挂不动）。
 *
 * 出过的事：在提示词抽屉的编辑器里按退格，弹窗问「确定删除这个节点？」——
 * 画布把 window 上的 Backspace 当成删节点，可那会儿用户明明在删字。
 * 同一处还得挡住输入框 / 内容可编辑区 / 确认框 / 抽屉。
 */
describe('workflow canvas delete key', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const handler = canvas.slice(canvas.indexOf('function onKeydown'))
  const body = handler.slice(0, handler.indexOf('\n}'))
  const helper = canvas.slice(canvas.indexOf('function isEditableKeyTarget'))
  const helperBody = helper.slice(0, helper.indexOf('\n}'))

  it('ignores Delete/Backspace when the event target is an editable control', () => {
    expect(body).toMatch(/isEditableKeyTarget\(e\.target\)/)
    expect(helperBody).toMatch(/tag === 'INPUT' \|\| tag === 'TEXTAREA' \|\| tag === 'SELECT'/)
    expect(helperBody).toMatch(/el\.isContentEditable/)
    // CodeMirror 的 contenteditable 是 .cm-content；jsdom 里 isContentEditable 是 undefined
    expect(helperBody).toMatch(/closest\(['"]\.cm-content['"]\)/)
  })

  it('ignores Delete/Backspace while a confirm dialog or a drawer is open', () => {
    expect(body).toMatch(/dialog\.state\.value\.visible/)
    expect(body).toMatch(/hasOpenDrawer\.value/)
    expect(canvas).toMatch(/import \{ hasOpenDrawer \} from '@\/utils\/drawerStack'/)
  })

  it('still deletes the selected node when nothing is editable or open', () => {
    expect(body).toMatch(/e\.key === 'Delete' \|\| e\.key === 'Backspace'/)
    expect(body).toMatch(/e\.preventDefault\(\)/)
    expect(body).toMatch(/deleteSelected\(\)/)
  })
})
