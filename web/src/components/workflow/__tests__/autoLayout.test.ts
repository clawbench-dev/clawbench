import { describe, expect, it } from 'vitest'
import {
  LAYOUT_LAYER_GAP,
  LAYOUT_ORIGIN_X,
  LAYOUT_ORIGIN_Y,
  LAYOUT_ROW_GAP,
  autoLayoutVertical,
} from '@/components/workflow/autoLayout'
import { buildTemplateGraph } from '@/components/workflow/templates'

/**
 * 竖向默认排版：入口在上，每往下一层往下排，同层节点左右并排、整层居中。
 */
describe('autoLayoutVertical', () => {
  it('lays a linear chain out top to bottom in one column', () => {
    const pos = autoLayoutVertical(
      [{ id: 'a' }, { id: 'b' }, { id: 'c' }],
      [{ from: 'a', to: 'b' }, { from: 'b', to: 'c' }],
    )
    expect(pos.a).toEqual({ x: LAYOUT_ORIGIN_X, y: LAYOUT_ORIGIN_Y })
    expect(pos.b).toEqual({ x: LAYOUT_ORIGIN_X, y: LAYOUT_ORIGIN_Y + LAYOUT_LAYER_GAP })
    expect(pos.c).toEqual({ x: LAYOUT_ORIGIN_X, y: LAYOUT_ORIGIN_Y + LAYOUT_LAYER_GAP * 2 })
  })

  it('puts parallel branches side by side on the same row and centers the whole layer', () => {
    const pos = autoLayoutVertical(
      [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }],
      [{ from: 'a', to: 'b' }, { from: 'a', to: 'c' }, { from: 'b', to: 'd' }, { from: 'c', to: 'd' }],
    )
    // 分支 b、c 同一行、左右并排
    expect(pos.b.y).toBe(pos.c.y)
    expect(Math.abs(pos.b.x - pos.c.x)).toBe(LAYOUT_ROW_GAP)
    // 分支那行有两个节点、比单节点那两行宽 → 单节点居中对齐分支行的中点
    expect(pos.a.x).toBeGreaterThan(pos.b.x)
    expect(pos.a.x).toBeLessThan(pos.c.x)
    // 汇聚在下一层
    expect(pos.d.y).toBe(pos.a.y + LAYOUT_LAYER_GAP * 2)
  })

  it('ignores back edges when computing layers so a loop does not collapse the chain', () => {
    const pos = autoLayoutVertical(
      [{ id: 'a' }, { id: 'b' }, { id: 'c' }],
      [{ from: 'a', to: 'b' }, { from: 'b', to: 'c' }, { from: 'c', to: 'a' }],
    )
    expect(pos.a.y).toBeLessThan(pos.b.y)
    expect(pos.b.y).toBeLessThan(pos.c.y)
  })

  it('returns an empty map for an empty graph', () => {
    expect(autoLayoutVertical([], [])).toEqual({})
  })
})

describe('templates use the vertical layout', () => {
  it('makerReviewer stacks its three steps vertically', () => {
    const g = buildTemplateGraph('makerReviewer')
    const ys = g.nodes.map((n) => n.y)
    expect(ys[0]).toBeLessThan(ys[1])
    expect(ys[1]).toBeLessThan(ys[2])
    expect(new Set(g.nodes.map((n) => n.x)).size).toBe(1)
  })

  it('parallelReview puts the three reviewers on one row below the prep step', () => {
    const g = buildTemplateGraph('parallelReview')
    const byName = new Map(g.nodes.map((n) => [n.name, n]))
    const prep = byName.get('准备')!
    const reviewers = g.nodes.filter((n) => n.name.startsWith('评审'))
    expect(reviewers).toHaveLength(3)
    for (const r of reviewers) expect(r.y).toBeGreaterThan(prep.y)
    expect(new Set(reviewers.map((r) => r.y)).size).toBe(1)
    expect(new Set(reviewers.map((r) => r.x)).size).toBe(3)
  })
})

describe('canvas relayout button', () => {
  it('adds an icon-only header action that re-runs the vertical layout', async () => {
    const { readFileSync } = await import('node:fs')
    const { join } = await import('node:path')
    let sfc = ''
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        sfc = readFileSync(join(base, 'src/components/workflow/WorkflowCanvas.vue'), 'utf8')
        break
      } catch {
        // try the next candidate root
      }
    }
    expect(sfc).toContain('data-action="workflow-relayout"')
    expect(sfc).toMatch(/data-action="workflow-relayout"[\s\S]{0,400}?<Wand2 :size="14" \/>/)
    expect(sfc).toMatch(/data-action="workflow-relayout"[\s\S]{0,400}?:title="[^"]+"/)
    expect(sfc).toContain("import { autoLayoutVertical } from './autoLayout'")
    expect(sfc).toMatch(/function relayoutVertical\(\)[\s\S]{0,600}autoLayoutVertical\(/)
  })
})
