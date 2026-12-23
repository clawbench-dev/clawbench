/**
 * 运行全景图的紧凑排版：按「层级」把节点排成从左到右的网格。
 *
 * 为什么不用编辑画布的坐标：画布上的坐标是用户自己拖的，间距按大节点留
 * （列距 220），缩略图里节点已经压到只剩图标 + 名字，再照搬那套坐标，
 * fitView 只能缩到 0.4 倍，屏幕上一个节点只有 30px 宽、字 4px，看不清。
 *
 * 这里只做一件事：算层级（忽略回边，避免循环把层数推上去），同一层纵向
 * 排开；列距 / 行距按紧凑节点的实际尺寸给。
 */

/** 紧凑节点宽度上限（与 WorkflowNode.vue 的 .wf-node--compact 对应）。 */
export const RUN_NODE_MAX_WIDTH = 110
/** 列距：紧凑节点宽 + 连线长度的余量。 */
export const RUN_COL_PITCH = 140
/** 行距：紧凑节点高 + 间距。 */
export const RUN_ROW_PITCH = 64

export interface LayoutGraph {
  nodes: Array<{ id: string }>
  edges: Array<{ from: string; to: string }>
}

/** 回边（DFS 时指向栈上祖先的边，或自环）：排版时忽略，否则层数无限增长。 */
function backEdgeSet(graph: LayoutGraph): Set<string> {
  const children = new Map<string, string[]>()
  for (const e of graph.edges) {
    const list = children.get(e.from) ?? []
    list.push(e.to)
    children.set(e.from, list)
  }
  const back = new Set<string>()
  const state = new Map<string, 1 | 2>() // 1 = 在栈上, 2 = 已完成
  const visit = (id: string) => {
    state.set(id, 1)
    for (const nxt of children.get(id) ?? []) {
      const s = state.get(nxt)
      if (nxt === id || s === 1) {
        back.add(`${id}->${nxt}`)
      } else if (s === undefined) {
        visit(nxt)
      }
    }
    state.set(id, 2)
  }
  for (const n of graph.nodes) {
    if (!state.has(n.id)) visit(n.id)
  }
  return back
}

/** 每个节点的层级：没有入边的是 0，其余是「所有前驱层级 + 1」的最大值。 */
export function layerDepths(graph: LayoutGraph): Map<string, number> {
  const depth = new Map<string, number>()
  const ids = graph.nodes.map((n) => n.id)
  for (const id of ids) depth.set(id, 0)
  const back = backEdgeSet(graph)
  const forward = graph.edges.filter((e) => !back.has(`${e.from}->${e.to}`))
  // 松弛：层级最多被推 n 次，没有回边时必定收敛。
  for (let round = 0; round < ids.length; round++) {
    let changed = false
    for (const e of forward) {
      const from = depth.get(e.from)
      const to = depth.get(e.to)
      if (from === undefined || to === undefined) continue
      if (to < from + 1) {
        depth.set(e.to, from + 1)
        changed = true
      }
    }
    if (!changed) break
  }
  return depth
}

/** 紧凑排版：返回每个节点的新坐标。
 *
 * `viewport` 是全景图面板的尺寸（CSS px）。按「最小可读缩放」换算面板能容纳
 * 几列几行（`MIN_READABLE_ZOOM` 与 RunGraph.vue 的 MIN_FIT_ZOOM 对应），
 * 列数超了就折到下一行：否则 7 个节点的链条会被缩到看不清，或者被裁掉一半。
 */
export function layoutRunGraph(
  graph: LayoutGraph,
  viewport?: { width: number; height: number },
): Map<string, { x: number; y: number }> {
  const depth = layerDepths(graph)
  const columns = new Map<number, string[]>()
  for (const n of graph.nodes) {
    const d = depth.get(n.id) ?? 0
    const list = columns.get(d) ?? []
    list.push(n.id)
    columns.set(d, list)
  }
  const ordered = [...columns.entries()].sort((a, b) => a[0] - b[0])

  let maxCols = Infinity
  if (viewport && viewport.width > 0) {
    const usableW = viewport.width / MIN_READABLE_ZOOM
    maxCols = Math.max(1, Math.floor(usableW / RUN_COL_PITCH))
  }

  const positions = new Map<string, { x: number; y: number }>()
  let col = 0
  let rowTop = 0
  let rowMaxStack = 1
  for (const [, ids] of ordered) {
    if (col >= maxCols) {
      // 这一行排满了：换到下一行，并把游标移回这一行的最大堆叠高度之下。
      rowTop += rowMaxStack * RUN_ROW_PITCH
      col = 0
      rowMaxStack = 1
    }
    ids.forEach((id, i) => {
      positions.set(id, {
        x: col * RUN_COL_PITCH,
        // 同一列纵向排开，分支上下对称，再整体下沉到当前行。
        y: rowTop + (i - (ids.length - 1) / 2) * RUN_ROW_PITCH,
      })
    })
    rowMaxStack = Math.max(rowMaxStack, ids.length)
    col += 1
  }
  return positions
}

/** 面板缩到这个比例以下就再也看不清了（与 RunGraph.vue 的 MIN_FIT_ZOOM 一致）。 */
export const MIN_READABLE_ZOOM = 0.55
