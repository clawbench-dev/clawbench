import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { LOOP_LANE_GAP, LOOP_MARGIN, arrowPoints, loopPath, roundedPolyline } from '../edgePath'
import { SELF_LOOP_CONDITION_HANDLE, isBackEdgeToDraw, isLoopEdge } from '../graphAdapter'

/**
 * 回边走线（jsdom 没有布局，几何用纯函数测、组件接线按源码钉）。
 *
 * 规则：指回上游的边（含自环）从源节点底部绕到目标节点左侧，不再用标准
 * S 形——两侧句柄方向相反，S 形只能折回来压在节点上。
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

function numbersInPath(d: string): number[] {
  return [...d.matchAll(/-?\d+(?:\.\d+)?/g)].map((m) => Number(m[0]))
}

const nodeA = { x: 0, y: 0, w: 160, h: 60 }
const nodeB = { x: 420, y: 0, w: 160, h: 60 }

function loopFor(a = nodeA, b = nodeB) {
  return loopPath({
    sourceX: a.x + a.w / 2,
    sourceY: a.y + a.h,
    sourceBottom: a.y + a.h,
    targetX: b.x,
    targetY: b.y + b.h / 2,
    targetBottom: b.y + b.h,
    targetLeft: b.x,
  })
}

describe('loop edge routing', () => {
  it('leaves the source at its bottom centre and enters the target from the left', () => {
    const { path } = loopFor()
    expect(path.startsWith(`M ${nodeA.w / 2} ${nodeA.h}`)).toBe(true)
    expect(path.endsWith(`${nodeB.x} ${nodeB.h / 2}`)).toBe(true)
  })

  it('routes below both nodes so the lane never cuts through a node box', () => {
    const laneY = Math.max(nodeA.y + nodeA.h, nodeB.y + nodeB.h) + LOOP_LANE_GAP - 0.01
    const ys = numbersInPath(loopFor().path).filter((_, i) => i % 2 === 1)
    expect(Math.max(...ys)).toBeLessThanOrEqual(nodeB.y + nodeB.h + LOOP_LANE_GAP)
    expect(Math.max(...ys)).toBeGreaterThanOrEqual(nodeA.y + nodeA.h)
    expect(ys.filter((y) => y > nodeA.h + 1).length).toBeGreaterThan(0)
    expect(laneY).toBeGreaterThan(nodeA.h)
  })

  it('keeps the vertical run clear of the target node by LOOP_MARGIN', () => {
    const laneX = nodeB.x - LOOP_MARGIN
    const { path, labelX, labelY } = loopFor()
    const xs = numbersInPath(path).filter((_, i) => i % 2 === 0)
    expect(xs).toContain(laneX)
    // 标签坐在通道上，别盖在节点里。
    expect(labelY).toBeGreaterThan(nodeA.y + nodeA.h)
    expect(labelX).toBeGreaterThan(nodeA.x)
  })

  it('anchors the lane under the lower node when the target sits below the source', () => {
    const low = { x: 300, y: 220, w: 160, h: 60 }
    const { path } = loopFor(nodeA, low)
    const ys = numbersInPath(path).filter((_, i) => i % 2 === 1)
    expect(Math.max(...ys)).toBeGreaterThanOrEqual(low.y + low.h)
  })

  it('stacks multiple back edges on separate lanes instead of overlapping', () => {
    const a = loopFor()
    const b = loopPath({
      sourceX: nodeA.x + nodeA.w / 2,
      sourceY: nodeA.y + nodeA.h,
      sourceBottom: nodeA.y + nodeA.h,
      targetX: nodeB.x,
      targetY: nodeB.y + nodeB.h / 2,
      targetBottom: nodeB.y + nodeB.h,
      targetLeft: nodeB.x,
      laneIndex: 1,
    })
    const laneOf = (d: string) => Math.max(...numbersInPath(d).filter((_, i) => i % 2 === 1))
    expect(laneOf(b.path) - laneOf(a.path)).toBe(LOOP_LANE_GAP)
    expect(b.labelY - a.labelY).toBe(LOOP_LANE_GAP)
  })

  it('rounds corners so the loop reads as a curve, not a hard rectangle', () => {
    const d = roundedPolyline([
      { x: 0, y: 0 },
      { x: 0, y: 50 },
      { x: 80, y: 50 },
      { x: 80, y: 20 },
    ])
    expect(d).toContain(' Q ')
    expect(d.match(/ Q /g)?.length).toBe(2)
  })

  it('drops duplicate points instead of producing zero-length segments', () => {
    const d = roundedPolyline([
      { x: 0, y: 0 },
      { x: 0, y: 0 },
      { x: 0, y: 50 },
    ])
    expect(d).toBe('M 0 0 L 0 50')
  })

  it('returns an empty path when there is nothing to draw', () => {
    expect(roundedPolyline([{ x: 0, y: 0 }])).toBe('')
  })
})

describe('edge arrow head', () => {
  it('points right into a left-side target handle', () => {
    const pts = arrowPoints(100, 50, 'left').split(' ').map((p) => p.split(',').map(Number))
    // 顶点（第一点）就在目标句柄上
    expect(pts[0]).toEqual([100, 50])
    // 底边在顶点左边（-11），上下各撕开一个半宽
    for (const p of pts.slice(1)) expect(p[0]).toBe(91)
    expect(Math.abs(pts[1][1] - 50)).toBeCloseTo(4.5)
    expect(Math.abs(pts[2][1] - 50)).toBeCloseTo(4.5)
    expect(pts[1][1]).not.toBe(pts[2][1])
  })

  it('mirrors for the other three handle sides', () => {
    const x = (d: 'left'|'right'|'top'|'bottom') => arrowPoints(10, 10, d).split(' ').map((p) => p.split(',').map(Number))
    expect(x('right').slice(1).every((p) => p[0] === 19)).toBe(true)
    expect(x('top').slice(1).every((p) => p[1] === 1)).toBe(true)
    expect(x('bottom').slice(1).every((p) => p[1] === 19)).toBe(true)
  })

  it('draws the arrow at the target handle and colours it like the line', () => {
    const sfc = readWebFile('src/components/workflow/WorkflowEdge.vue')
    expect(sfc).toContain('<polygon class="wf-edge-arrow" :points="arrowPointsAttr" :fill="edgeStroke" />')
    expect(sfc).toMatch(/arrowPoints\(props\.targetX, props\.targetY, props\.targetPosition as EdgeEndDirection\)/)
    // 箭头不再用图库自带的 marker（颜色固定、和选中/回边颜色对不上）
    expect(sfc).not.toContain(':marker-end=')
  })
})

describe('back-edge classification feeding the router', () => {
  const chain = [
    { from: 'a', to: 'b' },
    { from: 'b', to: 'c' },
  ]

  it('marks a self-loop and the closing edge of a cycle', () => {
    const cyc = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'c' },
      { from: 'c', to: 'a' },
    ]
    // 图上判据是松的（和服务端一致）：环里三条边都算。
    expect(isLoopEdge(cyc, 'c', 'a')).toBe(true)
    expect(isLoopEdge(cyc, 'a', 'b')).toBe(true)
    expect(isLoopEdge([{ from: 'b', to: 'b' }], 'b', 'b')).toBe(true)
  })

  it('treats a plain chain as forward-only', () => {
    expect(isLoopEdge(chain, 'a', 'b')).toBe(false)
    expect(isLoopEdge(chain, 'b', 'c')).toBe(false)
  })

  it('only draws the upward edge of a two-way pair as the loop edge', () => {
    const pair = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'a' },
    ]
    // 图上两条都算回边（与服务端判据一致），但画布只把往回的那条绕行。
    expect(isLoopEdge(pair, 'a', 'b')).toBe(true)
    expect(isLoopEdge(pair, 'b', 'a')).toBe(true)
    const pos = { fromX: 100, fromY: 200, toX: 400, toY: 100 }
    // a→b：目标在右（下游）→ 普通线。
    expect(isBackEdgeToDraw(pair, { from: 'a', to: 'b' }, pos)).toBe(false)
    // b→a：目标在左（上游）→ 回边走绕行。
    expect(isBackEdgeToDraw(pair, { from: 'b', to: 'a' }, { fromX: 400, fromY: 100, toX: 100, toY: 200 })).toBe(true)
  })
})

describe('canvas wiring for loop edges', () => {
  const edgeSfc = readWebFile('src/components/workflow/WorkflowEdge.vue')
  const nodeSfc = readWebFile('src/components/workflow/WorkflowNode.vue')

  it('uses the loop router for back edges instead of the standard bezier', () => {
    expect(edgeSfc).toContain('loopPath')
    expect(edgeSfc).toMatch(/if \(isBackEdge\.value && props\.sourceNode && props\.targetNode\)/)
  })

  it('numbers back edges so each lane gets its own row', () => {
    expect(edgeSfc).toContain('laneIndex: laneIndex.value')
    expect(edgeSfc).toMatch(/const laneIndex = computed\(\(\) => \{/)
  })

  it('keeps back edges in the same colour and dashes them instead', () => {
    // 回边不再用橙色：同一条颜色（未走时灰、走过/选中主题色），靠虚线 + 绕行辨认。
    expect(edgeSfc).not.toContain('--color-orange')
    expect(edgeSfc).not.toMatch(/'is-loop'/)
    expect(edgeSfc).toMatch(/props\.data\?\.when === 'failure' \|\| isBackEdge\.value \? '5 4' : undefined/)
    expect(edgeSfc).toContain('const labelX = computed(() => pathInfo.value.labelX)')
  })

  it('gives nodes a bottom source handle so a self-loop has its own exit', () => {
    expect(nodeSfc).toContain(':id="SELF_LOOP_CONDITION_HANDLE"')
    expect(nodeSfc).toContain('class="wf-handle wf-handle-loop"')
    expect(SELF_LOOP_CONDITION_HANDLE).toBe('loop')
  })
})
