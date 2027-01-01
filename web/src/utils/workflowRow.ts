import { pauseReasonText } from '@/utils/workflowPauseReason'

/**
 * 工作流运行会话行（列表里的 run 行）的展示口径。
 *
 * 运行状态由会话列表接口直接带在行上（`session.workflowRun`，见
 * `internal/handler/chat_session.go` 的 attachWorkflowRuns），所以本项目列表
 * 与全局列表都只读这一份数据，不再各自去查运行详情。
 *
 * 这个模块是叶子模块（不 import 组件），两个列表与 SessionRow 共用同一套判断。
 */

export interface WorkflowRunNodeBrief {
  id: string
  nodeId: string
  nodeName: string
  status: string
  agentId: string
  /** 节点暂停的原因（用户手动暂停/ 未写出交接卡 / 超时…）。 */
  error?: string
  sessionId?: string
}

export interface WorkflowRunBrief {
  id: string
  workflowId: string
  status: string
  round: number
  /** 停在「已暂停、等你处理」的节点数（运行并行时仍是 running）。 */
  pausedCount?: number
  nodes?: WorkflowRunNodeBrief[]
}

/** 这条会话是不是工作流运行会话（手动运行 / 定时触发两种类型）。 */
export function isWorkflowSessionType(sessionType?: string | null): boolean {
  return sessionType === 'workflow' || sessionType === 'workflow_cron'
}

/**
 * 运行行要不要画运行态（底部扫光 / 琥珀呼吸条）。
 *
 *   - running       → 扫光（正在推进）
 *   - 有节点 paused → 扫光位换成琥珀呼吸条（在等你处理，没在推进）
 *   - run 自己 paused → 同样琥珀呼吸条
 * 其余（待开始 / 终态）一律按静止处理。
 */
export function workflowRowRunState(run?: WorkflowRunBrief | null): { running: boolean; waiting: boolean } {
  const status = run?.status
  if ((run?.pausedCount ?? 0) > 0 || status === 'paused') return { running: true, waiting: true }
  if (status === 'running') return { running: true, waiting: false }
  return { running: false, waiting: false }
}

/** 运行行下面挂的「正在执行 / 已暂停」节点：暂停的排在前面。 */
export function activeWorkflowNodes(run?: WorkflowRunBrief | null): WorkflowRunNodeBrief[] {
  const list = (run?.nodes || []).filter((n) => n.status === 'running' || n.status === 'paused')
  return [...list.filter((n) => n.status === 'paused'), ...list.filter((n) => n.status === 'running')]
}

/**
 * 行上的状态文字：有暂停节点时「执行中 · 1 个已暂停（原因）」；
 * 多个取第一个 + 「等 N 个」。
 */
export function workflowRowStatusText(
  run: WorkflowRunBrief | null | undefined,
  t: (key: string, params?: Record<string, unknown>) => string,
): string {
  if (!run) return ''
  // 已取消的运行停着但不再催你：不拼「N 个已暂停」。
  const paused = run.status === 'cancelled' ? [] : (run.nodes || []).filter((n) => n.status === 'paused')
  const base = t(`workflow.status.${run.status === 'paused' ? 'paused' : run.status === 'running' ? 'running' : run.status}`)
  if (paused.length === 0) return base
  const first = paused[0]
  const reasonText = pauseReasonText(first.error, t).text
  const reason = reasonText ? `（${reasonText}）` : ''
  const head = t('workflow.run.pausedCount', { n: paused.length })
  if (run.status === 'running') {
    return `${t('workflow.status.running')} · ${head}${paused.length === 1 ? reason : ''}`
  }
  return paused.length === 1
    ? `${base} · ${first.nodeName || first.nodeId}${reason}`
    : `${base} · ${first.nodeName || first.nodeId}${reason} ${t('workflow.run.pausedNeedsYou', { n: paused.length, node: '' }).trim()}`
}

/**
 * 一行是不是「在跑」：普通会话看行上的 running 与实时运行集合；工作流运行
 * 会话没有自己的回合（runningSessionIds 里永远没有它），看行上的 run 状态。
 * 两个列表的行渲染与行菜单都用这一处判断，避免两边口径不一致。
 */
export function sessionRowRunning(
  session: { id?: string; running?: boolean; workflowRun?: WorkflowRunBrief | null } | null | undefined,
  runningSessionIds?: Set<string> | null,
): boolean {
  if (!session) return false
  if (session.running) return true
  if (session.id && runningSessionIds?.has(session.id)) return true
  return workflowRowRunState(session.workflowRun).running
}

/** 行底部那条「不推进」的琥珀条：等审批（普通会话）或工作流等你回答。 */
export function sessionRowBlocked(
  session: { pendingCard?: boolean; workflowRun?: WorkflowRunBrief | null } | null | undefined,
): boolean {
  if (!session) return false
  return !!session.pendingCard || workflowRowRunState(session.workflowRun).waiting
}
