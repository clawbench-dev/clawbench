/**
 * 交接卡上的「下一步」：按**这次执行自己的节点会话 id**，算出它后面接哪几步。
 *
 * 为什么不能靠 `inject`：交接卡是内置卡片，由 `CardHost` 用 `render()` 单独
 * 挂载（只继承了 app 级的 provide），宿主组件里的 `provide` 它拿不到——之前
 * 「下一步」显示成 `e1` 就是这个原因。这里改成模块级的 reactive 表，按
 * 节点会话 id 查，跟 `speakers.ts` 同一套路；`WorkflowRunPanel` 每轮轮询到的
 * 运行详情由宿主灌进来。
 *
 * 口径与引擎一致（`internal/plugin/workflow/graph.go` 的 `evaluateEdges`）：
 *   - 卡里的 `routes` 非空 → 走的就是那几条条件边；
 *   - 没写 `routes` → 所有无条件（且非默认）的出边；
 *   - 都没有才落到默认边；
 *   - 没有出边的终点节点 → 空数组（没有「下一步」，卡片就不画跳转入口）。
 */
import { reactive } from 'vue'
import type { WorkflowRun } from './api'

export interface HandoffTarget {
  /** 边 id（交接卡 routes 里写的就是它）。 */
  edgeId: string
  /** 下一步的节点 id。 */
  nodeId: string
  /** 下一步的名称（节点名，取不到才退回 id）。 */
  name: string
  /** 下一步最近一次执行的那条节点会话 id（空 = 还没跑过）。 */
  sessionId: string
  /** 这条边带「条件提示词」。 */
  conditional: boolean
  /** 这条边是默认边（只有没命中任何边时才走）。 */
  isDefault: boolean
}

/** 节点会话 id → 这一步的出边（下一步）。 */
const bySession = reactive(new Map<string, HandoffTarget[]>())

/** 把一次运行的出边表灌进来（宿主在拿到运行详情 / 切换会话时调用）。 */
export function setWorkflowHandoffTargets(run: WorkflowRun | null): void {
  if (!run) {
    bySession.clear()
    return
  }
  const nameOf = new Map<string, string>()
  for (const n of run.graph?.nodes ?? []) {
    if (n?.id) nameOf.set(n.id, n.name || n.id)
  }
  // 运行记录里的节点名兜底（快照图可能缺节点名）。
  for (const n of run.nodes ?? []) {
    if (n.nodeId && (!nameOf.get(n.nodeId) || nameOf.get(n.nodeId) === n.nodeId)) {
      nameOf.set(n.nodeId, n.nodeName || n.nodeId)
    }
  }
  // 每个节点最近一次执行的会话（节点记录按 started_at 升序，后面的覆盖前面的）。
  const latestSession = new Map<string, string>()
  for (const n of run.nodes ?? []) {
    if (n.nodeId && n.sessionId) latestSession.set(n.nodeId, n.sessionId)
  }

  const next = new Map<string, HandoffTarget[]>()
  for (const row of run.nodes ?? []) {
    if (!row.sessionId) continue
    const edges = (run.graph?.edges ?? []).filter((e) => e.from === row.nodeId)
    next.set(
      row.sessionId,
      edges.map((e) => ({
        edgeId: e.id,
        nodeId: e.to,
        name: nameOf.get(e.to) || e.to,
        sessionId: latestSession.get(e.to) || '',
        conditional: e.condition?.type === 'prompt',
        isDefault: e.default === true,
      })),
    )
  }
  bySession.clear()
  for (const [k, v] of next) bySession.set(k, v)
}

/** 这条节点会话后面接哪几步（空数组 = 终点节点 / 没有数据）。 */
export function handoffTargetsFor(sessionId: string | undefined): HandoffTarget[] {
  if (!sessionId) return []
  return bySession.get(sessionId) ?? []
}

/**
 * 这条节点会话是不是流程的最后一步（图里已确认它没有任何出边）。
 *
 * 必须区分「确认是终点」和「拿不到运行详情」：后者 bySession 里没有这一项，
 * 卡片不能因此写成「流程到此结束」。
 */
export function handoffIsFinal(sessionId: string | undefined): boolean {
  if (!sessionId) return false
  const targets = bySession.get(sessionId)
  return targets !== undefined && targets.length === 0
}

/**
 * 一张交接卡实际会走到的下一步。
 *
 * `routes` 是卡里写的条件边 id（可多个）：写了就只看那几条；没写就看无条件边
 * （引擎在成功时会把无条件出边全部走通），都没有才退回默认边。
 */
export function handoffNextFor(
  sessionId: string | undefined,
  routes: string[] | undefined,
): HandoffTarget[] {
  const targets = handoffTargetsFor(sessionId)
  if (targets.length === 0) return []
  const picked = (routes ?? []).map((r) => String(r || '')).filter((r) => r !== '')
  if (picked.length > 0) {
    return targets.filter((t) => picked.includes(t.edgeId))
  }
  const plain = targets.filter((t) => !t.conditional && !t.isDefault)
  if (plain.length > 0) return plain
  return targets.filter((t) => t.isDefault)
}
