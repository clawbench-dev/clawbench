import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { LOOP_LANE_GAP, LOOP_MARGIN, arrowPoints, loopPath, roundedPolyline } from '../edgePath'
import { SELF_LOOP_CONDITION_HANDLE, isBackEdgeIn, isBackEdgeToDraw, isLoopEdge } from '../graphAdapter'

/**
 * 回边走线（jsdom 没有布局，几何用纯函数测、组件接线按源码钉）。
 *
 * 规则（竖向布局）：指回上游的边（含自环）从源节点底部出发，绕右侧回到目标
 * 节点顶部，不再用标准 S 形——两侧方向相反，S 形只能折回来压在节点上。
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
const nodeB = { x: 0, y: 260, w: 160, h: 60 }

function loopFor(a = nodeA, b = nodeB) {
  return loopPath({
    sourceX: a.x + a.w / 2,
    sourceY: a.y + a.h,
    sourceBottom: a.y + a.h,
    sourceRight: a.x + a.w,
    targetX: b.x + b.w / 2,
    targetY: b.y,
    targetTop: b.y,
    targetRight: b.x + b.w,
  })
}

describe('loop edge routing', () => {
  it('leaves the source at its bottom centre and enters the target from the top', () => {
    const { path } = loopFor()
    expect(path.startsWith(`M ${nodeA.w / 2} ${nodeA.h}`)).toBe(true)
    expect(path.endsWith(`${nodeB.x + nodeB.w / 2} ${nodeB.y}`)).toBe(true)
  })

  it('routes to the right of both nodes so the vertical run never cuts through a node box', () => {
    const laneX = Math.max(nodeA.x + nodeA.w, nodeB.x + nodeB.w) + LOOP_MARGIN
    const xs = numbersInPath(loopFor().path).filter((_, i) => i % 2 === 0)
    expect(xs).toContain(laneX)
    // 下方通道在源节点底边之下、上方通道在目标顶边之上。
    const ys = numbersInPath(loopFor().path).filter((_, i) => i % 2 === 1)
    expect(Math.max(...ys)).toBeGreaterThanOrEqual(nodeA.y + nodeA.h)
    expect(Math.min(...ys)).toBeLessThanOrEqual(nodeB.y)
  })

  it('keeps the label on the top lane, clear of both node boxes', () => {
    const { labelX, labelY } = loopFor()
    expect(labelY).toBeLessThan(nodeB.y)
    expect(labelX).toBeGreaterThan(nodeA.x)
  })

  it('puts the top lane above the upper node when the target sits above the source', () => {
    const up = { x: 0, y: -260, w: 160, h: 60 }
    const { path } = loopFor(nodeA, up)
    const ys = numbersInPath(path).filter((_, i) => i % 2 === 1)
    expect(Math.min(...ys)).toBeLessThanOrEqual(up.y)
  })

  it('stacks multiple back edges on separate lanes instead of overlapping', () => {
    const a = loopFor()
    const b = loopPath({
      sourceX: nodeA.x + nodeA.w / 2,
      sourceY: nodeA.y + nodeA.h,
      sourceBottom: nodeA.y + nodeA.h,
      sourceRight: nodeA.x + nodeA.w,
      targetX: nodeB.x + nodeB.w / 2,
      targetY: nodeB.y,
      targetTop: nodeB.y,
      targetRight: nodeB.x + nodeB.w,
      laneIndex: 1,
    })
    const laneOf = (d: string) => Math.max(...numbersInPath(d).filter((_, i) => i % 2 === 0))
    expect(laneOf(b.path) - laneOf(a.path)).toBe(LOOP_LANE_GAP)
    expect(b.labelY).not.toBe(a.labelY)
  })

  it('pushes the vertical lane past a sibling node that sits to the right', () => {
    // 分支图：源/目标的右边还有别的节点（avoidRight），竖段要绕到它外面。
    const avoidRight = 600
    const { path } = loopPath({
      sourceX: nodeA.x + nodeA.w / 2,
      sourceY: nodeA.y + nodeA.h,
      sourceBottom: nodeA.y + nodeA.h,
      sourceRight: nodeA.x + nodeA.w,
      targetX: nodeB.x + nodeB.w / 2,
      targetY: nodeB.y,
      targetTop: nodeB.y,
      targetRight: nodeB.x + nodeB.w,
      avoidRight,
    })
    const xs = numbersInPath(path).filter((_, i) => i % 2 === 0)
    expect(xs).toContain(avoidRight + LOOP_MARGIN)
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
    // 画布走线的判据是松的（与服务端 isCycleEdge 一致）：环里三条边都算。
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
    const pos = { fromX: 100, fromY: 100, toX: 100, toY: 400 }
    // 竖向布局：a→b 目标在下方（下游）→ 普通线。
    expect(isBackEdgeToDraw(pair, { from: 'a', to: 'b' }, pos)).toBe(false)
    // b→a 目标在上方（上游）→ 回边走绕行。
    expect(isBackEdgeToDraw(pair, { from: 'b', to: 'a' }, { fromX: 100, fromY: 400, toX: 100, toY: 100 })).toBe(true)
  })

  it('breaks the tie on the horizontal axis when both nodes share a row', () => {
    const pair = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'a' },
    ]
    // 同一行：往左走的那条才算往回（竖向布局下同层的节点是左右并排的）。
    expect(isBackEdgeToDraw(pair, { from: 'a', to: 'b' }, { fromX: 200, fromY: 100, toX: 100, toY: 100 })).toBe(true)
    expect(isBackEdgeToDraw(pair, { from: 'a', to: 'b' }, { fromX: 100, fromY: 100, toX: 200, toY: 100 })).toBe(false)
  })

  it('draws the loop edge when the vertical position is unknown', () => {
    const pair = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'a' },
    ]
    // 没量到纵坐标（节点还没测量）：无法判断往不往回，按回边画。
    expect(isBackEdgeToDraw(pair, { from: 'a', to: 'b' }, { fromX: 100, toX: 100 })).toBe(true)
  })
})

describe('strict back-edge test (loop limit / isBackEdge)', () => {
  // 与服务端 graphIndex.computeBackEdges 同口径：从入口做 DFS，指向当前递归
  // 路径上节点（灰色）的边才是回边——它收口了环。
  it('counts only the closing edge of a cycle', () => {
    const cyc = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'c' },
      { from: 'c', to: 'a' },
    ]
    expect(isBackEdgeIn(cyc, { from: 'c', to: 'a' })).toBe(true)
    // a→b 与 b→c 拿掉后环就断了，不算回边（这正是 EdgeInspector 不该显示
    // 「循环上限」的那两条）。
    expect(isBackEdgeIn(cyc, { from: 'a', to: 'b' })).toBe(false)
    expect(isBackEdgeIn(cyc, { from: 'b', to: 'c' })).toBe(false)
  })

  it('counts only the second edge of a two-way pair, and self-loops', () => {
    const pair = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'a' },
    ]
    // DFS 先走 a→b，b 看到的 a 还在递归路径上 → 只有 b→a 是回边。
    expect(isBackEdgeIn(pair, { from: 'a', to: 'b' })).toBe(false)
    expect(isBackEdgeIn(pair, { from: 'b', to: 'a' })).toBe(true)
    expect(isBackEdgeIn([{ from: 'b', to: 'b' }], { from: 'b', to: 'b' })).toBe(true)
  })

  it('counts nothing on a plain chain', () => {
    const chain = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'c' },
    ]
    expect(isBackEdgeIn(chain, { from: 'a', to: 'b' })).toBe(false)
    expect(isBackEdgeIn(chain, { from: 'b', to: 'c' })).toBe(false)
  })

  it('follows the entry-first DFS order when a graph has a bypass chord', () => {
    // a→b→c→a 外加 b→a：从入口 a 出发先走 a→b，b 的 b→a 指向灰色节点 a（回边），
    // 随后 b→c、c→a 也指向灰色 a（回边）；a→b 不是回边。
    const g = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'c' },
      { from: 'c', to: 'a' },
      { from: 'b', to: 'a' },
    ]
    expect(isBackEdgeIn(g, { from: 'c', to: 'a' })).toBe(true)
    expect(isBackEdgeIn(g, { from: 'b', to: 'a' })).toBe(true)
    expect(isBackEdgeIn(g, { from: 'a', to: 'b' })).toBe(false)
    expect(isBackEdgeIn(g, { from: 'b', to: 'c' })).toBe(false)
  })

  it('uses the graph node order to pick which edge of a pair closes the loop', () => {
    // 节点顺序 [b, a] → DFS 先从 b 出发：b→a，a→b 指向灰色 b → a→b 是回边。
    const pair = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'a' },
    ]
    expect(isBackEdgeIn(pair, { from: 'b', to: 'a' }, ['b', 'a'])).toBe(false)
    expect(isBackEdgeIn(pair, { from: 'a', to: 'b' }, ['b', 'a'])).toBe(true)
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
    // 分道判据必须与「是不是回边」同口径（收紧后的 isBackEdgeIn），不能用
    // 松口径的 isLoopEdge：环里只画一条边时按松口径数会留下道号空洞。
    const laneBlock = edgeSfc.slice(edgeSfc.indexOf('const laneIndex = computed'), edgeSfc.indexOf('const pathInfo = computed'))
    expect(laneBlock).toContain('computeBackEdges(')
    expect(laneBlock).not.toContain('isLoopEdge(')
  })

  it('keeps back edges in the same colour and dashes them instead', () => {
    // 回边不再用橙色：同一条颜色（未走时灰、走过/选中主题色），靠虚线 + 绕行辨认。
    expect(edgeSfc).not.toContain('--color-orange')
    expect(edgeSfc).not.toMatch(/'is-loop'/)
    expect(edgeSfc).toMatch(/props\.data\?\.when === 'failure' \|\| isBackEdge\.value \? '5 4' : undefined/)
    expect(edgeSfc).toContain('const labelX = computed(() => pathInfo.value.labelX)')
  })

  it('gives nodes a right-side source handle so a self-loop has its own exit', () => {
    expect(nodeSfc).toContain(':id="SELF_LOOP_CONDITION_HANDLE"')
    expect(nodeSfc).toContain('class="wf-handle wf-handle-loop"')
    expect(SELF_LOOP_CONDITION_HANDLE).toBe('loop')
  })

  it('orients the node handles vertically (target on top, source at the bottom)', () => {
    expect(nodeSfc).toMatch(/type="target" :position="Position\.Top"/)
    expect(nodeSfc).toMatch(/type="source" :position="Position\.Bottom"/)
    // 旧的左右句柄（横向布局）不能再回来。
    expect(nodeSfc).not.toContain('Position.Left')
  })
})
