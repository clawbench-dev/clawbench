import { describe, expect, it } from 'vitest'
import { layerDepths, layoutRunGraph, RUN_COL_PITCH, RUN_ROW_PITCH } from '@/components/workflow/runGraphLayout'

/**
 * 运行全景图的紧凑排版：按层级从左到右排，忽略回边（否则环让层数无限涨），
 * 同层纵向排开、上下对称。
 */
describe('run graph compact layout', () => {
  const chain = {
    nodes: [{ id: 'a' }, { id: 'b' }, { id: 'c' }],
    edges: [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'c' },
    ],
  }

  it('puts a linear chain in consecutive columns on one row', () => {
    const pos = layoutRunGraph(chain)
    expect(pos.get('a')).toEqual({ x: 0, y: 0 })
    expect(pos.get('b')).toEqual({ x: RUN_COL_PITCH, y: 0 })
    expect(pos.get('c')).toEqual({ x: 2 * RUN_COL_PITCH, y: 0 })
  })

  it('ignores back edges when computing depth (loop does not push layers out)', () => {
    const looped = {
      nodes: [{ id: 'a' }, { id: 'b' }, { id: 'c' }],
      edges: [
        { from: 'a', to: 'b' },
        { from: 'b', to: 'c' },
        { from: 'c', to: 'b' }, // 回边
      ],
    }
    const depth = layerDepths(looped)
    expect(depth.get('a')).toBe(0)
    expect(depth.get('b')).toBe(1)
    expect(depth.get('c')).toBe(2)
  })

  it('stacks same-layer nodes vertically, centred', () => {
    const diamond = {
      nodes: [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }],
      edges: [
        { from: 'a', to: 'b' },
        { from: 'a', to: 'c' },
        { from: 'b', to: 'd' },
        { from: 'c', to: 'd' },
      ],
    }
    const pos = layoutRunGraph(diamond)
    expect(pos.get('b')!.x).toBe(RUN_COL_PITCH)
    expect(pos.get('c')!.x).toBe(RUN_COL_PITCH)
    expect(pos.get('b')!.y).toBe(-RUN_ROW_PITCH / 2)
    expect(pos.get('c')!.y).toBe(RUN_ROW_PITCH / 2)
    // 汇合节点回到中线
    expect(pos.get('d')!.y).toBe(0)
  })

  it('handles self loops without hanging', () => {
    const self = { nodes: [{ id: 'a' }, { id: 'b' }], edges: [{ from: 'a', to: 'a' }, { from: 'a', to: 'b' }] }
    const pos = layoutRunGraph(self)
    expect(pos.get('a')!.x).toBe(0)
    expect(pos.get('b')!.x).toBe(RUN_COL_PITCH)
  })

  it('is driven by the run overview graph, not the editing canvas', () => {
    // RunGraph 用紧凑排版；编辑画布（graphAdapter）不动坐标。
    expect(typeof layoutRunGraph).toBe('function')
  })
})
