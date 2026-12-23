/**
 * 回边（指向上游的边 / 自环）的走线。
 *
 * 普通边是「右侧出、左侧进」，标准 S 形曲线正好。回边则是「右/下出、左侧进」，
 * 两个口的方向相反，标准曲线只能折回来、压在节点上——所有回边都拧成一团。
 * 这里改成一条绕行路线：从源节点底部的 `loop` 句柄出发，落到两个节点下方的
 * 空白通道，横向走到目标节点左侧，再拐进去。
 *
 * 纯函数：输入几何数据、输出 SVG path，方便单测（jsdom 里没有布局）。
 */

export interface Point {
  x: number
  y: number
}

export interface LoopGeometry {
  sourceX: number
  sourceY: number
  targetX: number
  targetY: number
  /** 源 / 目标节点的底边 y（flow 坐标）。 */
  sourceBottom: number
  targetBottom: number
  /** 目标节点左边缘的 x，走线的竖段落在它左边留出的空隙里。 */
  targetLeft: number
  /**
   * 这条回边是图里的第几条（0 起）。同一个环里两条回边（例如互指的
   * 评审↔修改）若共用一个通道，两条线会叠成一条、标签也糊在一起；
   * 按序号把通道往下错开，每条回边各占一道。
   */
  laneIndex?: number
}

/** 竖段离目标节点左边缘的横向间隙。 */
export const LOOP_MARGIN = 26
/** 横向通道离节点底边的纵向间隙。 */
export const LOOP_LANE_GAP = 30
/** 拐角圆弧半径。 */
const CORNER_RADIUS = 16

export interface LoopPath {
  path: string
  labelX: number
  labelY: number
}

function dist(a: Point, b: Point): number {
  return Math.hypot(b.x - a.x, b.y - a.y)
}

function towards(from: Point, to: Point, len: number): Point {
  const d = dist(from, to)
  if (d === 0) return { x: from.x, y: from.y }
  const t = len / d
  return { x: from.x + (to.x - from.x) * t, y: from.y + (to.y - from.y) * t }
}

function round(v: number): number {
  return Math.round(v * 100) / 100
}

/**
 * 把折线转成带圆角的 SVG path：每个拐角用一段二次贝塞尔削圆，
 * 半径按两侧线段长度折半夹住，不会越过相邻拐角。重复点先剔掉（零长度线段没有方向）。
 */
export function roundedPolyline(points: Point[], radius = CORNER_RADIUS): string {
  const pts = points.filter((p, i) => i === 0 || dist(points[i - 1], p) > 0.01)
  if (pts.length < 2) return ''
  let d = `M ${round(pts[0].x)} ${round(pts[0].y)}`
  for (let i = 1; i < pts.length - 1; i += 1) {
    const prev = pts[i - 1]
    const cur = pts[i]
    const next = pts[i + 1]
    const r = Math.min(radius, dist(prev, cur) / 2, dist(cur, next) / 2)
    const a = towards(cur, prev, r)
    const b = towards(cur, next, r)
    d += ` L ${round(a.x)} ${round(a.y)} Q ${round(cur.x)} ${round(cur.y)} ${round(b.x)} ${round(b.y)}`
  }
  const last = pts[pts.length - 1]
  d += ` L ${round(last.x)} ${round(last.y)}`
  return d
}

/** 箭头（三角形）的尺寸：长 9、半宽 4.5（flow 坐标）。 */
const ARROW_LENGTH = 9
const ARROW_HALF_WIDTH = 4.5

/** 目标端花括号：连线的终点从哪个方向进入节点。 */
export type EdgeEndDirection = 'left' | 'right' | 'top' | 'bottom'

/**
 * 在连线终点画一个实心三角形箭头，返回 SVG polygon 的 points 字符串。
 *
 * 方向取「进入节点的方向」：目标句柄在左侧时线是向右进节点的，箭头就朝右；
 * 其余同理。箭头贴在终点上，盖住线尾，让「哪条线指向哪」一眼能看出来。
 */
export function arrowPoints(tipX: number, tipY: number, direction: EdgeEndDirection): string {
  let dx = 0
  let dy = 0
  switch (direction) {
    case 'left':
      dx = 1
      break
    case 'right':
      dx = -1
      break
    case 'top':
      dy = 1
      break
    case 'bottom':
      dy = -1
      break
  }
  // 底边中点（沿反方向退 ARROW_LENGTH）与两侧翼点。
  const bx = tipX - dx * ARROW_LENGTH
  const by = tipY - dy * ARROW_LENGTH
  const px = -dy * ARROW_HALF_WIDTH
  const py = dx * ARROW_HALF_WIDTH
  const r = (v: number) => Math.round(v * 100) / 100
  return `${r(tipX)},${r(tipY)} ${r(bx + px)},${r(by + py)} ${r(bx - px)},${r(by - py)}`
}

/** 回边绕行：源 →（向下）→ 通道 →（横向）→ 目标左侧 →（向右进入左侧句柄）。 */
export function loopPath(g: LoopGeometry): LoopPath {
  // 通道一定落在所有相关点下方，保证竖段方向朝下、横向段不会穿过节点。
  // 多条回边按序号往下分道（第 0 条贴着节点底，之后每条再往下 LOOP_LANE_GAP）。
  const lane = Math.max(g.sourceBottom, g.targetBottom, g.sourceY, g.targetY)
  const laneY = lane + LOOP_LANE_GAP * (1 + (g.laneIndex ?? 0))
  const leftX = Math.min(g.targetLeft, g.targetX) - LOOP_MARGIN
  const path = roundedPolyline([
    { x: g.sourceX, y: g.sourceY },
    { x: g.sourceX, y: laneY },
    { x: leftX, y: laneY },
    { x: leftX, y: g.targetY },
    { x: g.targetX, y: g.targetY },
  ])
  return { path, labelX: (g.sourceX + leftX) / 2, labelY: laneY }
}
