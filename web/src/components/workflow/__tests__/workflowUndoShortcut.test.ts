import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 画布 Ctrl/Cmd+Z 撤销、Ctrl/Cmd+Shift+Z / Ctrl+Y 重做的接线守卫（源码断言式，
 * Vue Flow 画布在 jsdom 里挂不动）。
 */
describe('workflow canvas undo / redo shortcuts', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const handler = canvas.slice(canvas.indexOf('function onKeydown'))
  const body = handler.slice(0, handler.indexOf('\n}'))

  it('handles Ctrl/Cmd+Z and Ctrl+Y / Shift+Z inside the tab-scoped keydown handler', () => {
    expect(body).toMatch(/key === 'z' \|\| key === 'y'/)
    expect(body).toMatch(/key === 'y' \|\| e\.shiftKey/)
    expect(body).toMatch(/undoEdit\(\)/)
    expect(body).toMatch(/redoEdit\(\)/)
    expect(body).toMatch(/e\.preventDefault\(\)/)
  })

  it('leaves text editing to the browser when focus is in an input or editor', () => {
    expect(body).toMatch(/isEditableKeyTarget\(e\.target\)/)
    expect(body).toMatch(/dialog\.state\.value\.visible \|\| hasOpenDrawer\.value/)
  })

  it('is gated on the tab being visible and the canvas not being read-only', () => {
    expect(body.indexOf('if (!panelActive.value) return')).toBeLessThan(body.indexOf("key === 'z'"))
    expect(body.indexOf('if (locked.value) return')).toBeLessThan(body.indexOf("key === 'z'"))
  })

  it('records history from the dirty watcher and resets it on load', () => {
    expect(canvas).toMatch(/scheduleHistory\(\)/)
    expect(canvas).toMatch(/history\.record\(saveableSnapshot\(\)\)/)
    expect(canvas).toMatch(/history\.reset\(savedGraphSnapshot\)/)
    expect(canvas).toMatch(/applySnapshot/)
  })

  it('keeps restored edges: the duplicate check ignores the edge being validated itself', () => {
    // 整组替换连线时 Vue Flow 会拿新集合逐条回来校验；不排除自己，每条线
    // 都会被当成「重复边」丢掉——表现就是撤销后线没了。
    expect(canvas).toMatch(/function hasEdgeBetween\(source: string, target: string, ignoreId\?: string\)/)
    expect(canvas).toMatch(/e\.id !== ignoreId && e\.source === source && e\.target === target/)
    expect(canvas).toMatch(/hasEdgeBetween\(conn\.source, conn\.target, conn\.id\)/)
  })
})
