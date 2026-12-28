/**
 * 流程画布的默认排版：**竖向**（入口在上，每往下一层往下排，同层节点左右并排）。
 *
 * 两层来源共用这一套间距：新建流程的模板（templates.ts）与画布头部的
 * 「自动重排」按钮；服务端 MCP 的 `applyAutoLayout` 用同样的数值，所以 AI 建的
 * 流程与手工新建的打开后长得一样。
 *
 * 分层复用 `runStages.ts` 的 `layerizeGraph`（DFS 剔掉回边再按最长路径分层）——
 * 带循环的串行流程不会被压成同一层。
 */
import type { WorkflowEdge, WorkflowNode } from './api'
import { layerizeGraph } from './runStages'

/** 层与层之间的纵向间距（flow 坐标）。节点高约 46，留出连线与标签的位置。 */
export const LAYOUT_LAYER_GAP = 140
/** 同一层里相邻节点的横向间距（flow 坐标）。节点最宽 220。 */
export const LAYOUT_ROW_GAP = 260
/** 整张图的左上角起点。 */
export const LAYOUT_ORIGIN_X = 60
export const LAYOUT_ORIGIN_Y = 40

export interface LayoutPoint {
  x: number
  y: number
}

/**
 * 给每个节点算一个竖向坐标（返回 id → 坐标）。同层的节点以该层最宽的一行
 * 为基准居中，分支图看起来是左右对称的。
 */
export function autoLayoutVertical(
  nodes: Array<Pick<WorkflowNode, 'id'>>,
  edges: Array<Pick<WorkflowEdge, 'from' | 'to'>>,
): Record<string, LayoutPoint> {
  const out: Record<string, LayoutPoint> = {}
  if (!nodes.length) return out
  const layers = layerizeGraph(nodes, edges)
  const widest = layers.reduce((m, l) => Math.max(m, l.length), 0)
  layers.forEach((layer, li) => {
    const shift = ((widest - layer.length) * LAYOUT_ROW_GAP) / 2
    layer.forEach((n, ri) => {
      out[n.id] = {
        x: LAYOUT_ORIGIN_X + shift + ri * LAYOUT_ROW_GAP,
        y: LAYOUT_ORIGIN_Y + li * LAYOUT_LAYER_GAP,
      }
    })
  })
  return out
}
