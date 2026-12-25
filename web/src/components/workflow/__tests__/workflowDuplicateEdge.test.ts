import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'
import { duplicateDirectedEdges } from '../graphAdapter'

/**
 * 两个节点之间同方向只允许一条边：A→B 只能有一条，B→A 是另一条。
 *
 * 画布上有两层挡住：拖线时 isValidConnection 让连线落不到已有同向边的节点上，
 * onConnect 再兜一层并弹提示；旧图/导入数据里带重复的，在本地检查里报出来。
 */
describe('duplicate directed edges', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')

  it('keeps the first edge of a direction and reports the rest', () => {
    const dups = duplicateDirectedEdges([
      { id: 'e1', from: 'a', to: 'b' },
      { id: 'e2', from: 'b', to: 'a' },
      { id: 'e3', from: 'a', to: 'b' },
      { id: 'e4', from: 'a', to: 'b' },
    ])
    expect(dups.map((d) => d.id)).toEqual(['e3', 'e4'])
    expect(dups.every((d) => d.firstId === 'e1')).toBe(true)
  })

  it('treats the opposite direction as its own edge', () => {
    expect(duplicateDirectedEdges([
      { id: 'e1', from: 'a', to: 'b' },
      { id: 'e2', from: 'b', to: 'a' },
    ])).toEqual([])
  })

  it('treats a repeated self-loop as a duplicate', () => {
    const dups = duplicateDirectedEdges([
      { id: 'e1', from: 'a', to: 'a' },
      { id: 'e2', from: 'a', to: 'a' },
    ])
    expect(dups.map((d) => d.id)).toEqual(['e2'])
  })

  it('wires the canvas to reject a second edge between the same pair', () => {
    expect(canvas).toMatch(/function hasEdgeBetween\(source: string, target: string, ignoreId\?: string\)/)
    expect(canvas).toMatch(/:is-valid-connection="isValidConnection"/)
    expect(canvas).toMatch(/return !hasEdgeBetween\(conn\.source, conn\.target, conn\.id\)/)
    // onConnect 是第二道闸：不让程序化 addEdges 绕过。
    expect(canvas).toMatch(/if \(hasEdgeBetween\(conn\.source, conn\.target\)\) \{/)
    expect(canvas).toContain("toast.show(t('workflow.canvas.duplicateEdge')")
  })

  it('also reports duplicates from pre-existing graphs in the local check', () => {
    expect(canvas).toMatch(/for \(const d of duplicateDirectedEdges\(graph\.edges\)\)/)
    expect(canvas).toContain("t('workflow.check.duplicateEdge'")
  })

  it('has both Chinese and English copy for the toast and the check row', () => {
    const zh = readWebFile('src/i18n/locales/zh.ts')
    const en = readWebFile('src/i18n/locales/en.ts')
    expect(zh).toContain('duplicateEdge:')
    expect(en).toContain('duplicateEdge:')
  })
})
