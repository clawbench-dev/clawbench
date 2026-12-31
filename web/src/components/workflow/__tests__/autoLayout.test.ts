import { describe, expect, it } from 'vitest'
import { buildTemplateGraph } from '@/components/workflow/templates'

/**
 * 排版算法只有服务端一份（internal/plugin/workflow/layout.go）：前端模板
 * 不再自己算坐标，节点坐标一律留 0，新建流程时由服务端自动排好。
 * 这里的测试钉住「前端不再自带排版、坐标留空交给服务端」。
 */
describe('templates leave coordinates to the server layout', () => {
  it('every template node ships with zero coordinates', () => {
    for (const id of ['makerReviewer', 'parallelReview', 'blank'] as const) {
      const g = buildTemplateGraph(id)
      expect(g.nodes.length).toBeGreaterThan(0)
      for (const n of g.nodes) {
        expect(n.x).toBe(0)
        expect(n.y).toBe(0)
      }
    }
  })

  it('keeps the template structure intact (edges still connect the nodes)', () => {
    const g = buildTemplateGraph('parallelReview')
    const ids = new Set(g.nodes.map((n) => n.id))
    expect(g.edges.length).toBe(7)
    for (const e of g.edges) {
      expect(ids.has(e.from)).toBe(true)
      expect(ids.has(e.to)).toBe(true)
    }
  })
})

describe('canvas relayout button', () => {
  it('calls the server layout endpoint instead of a local layout module', async () => {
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
    expect(sfc).toContain('layoutWorkflow')
    expect(sfc).not.toContain('autoLayoutVertical')
    expect(sfc).toMatch(/function relayoutVertical\(\)[\s\S]{0,600}layoutWorkflow\(/)
  })
})
