import { describe, expect, it } from 'vitest'
import {
  activeWorkflowNodes, isWorkflowSessionType, sessionRowBlocked, sessionRowRunning, workflowRowRunState, workflowRowStatusText,
} from '@/utils/workflowRow'

/**
 * 工作流运行行的展示口径（两个列表 + SessionRow 共用）。
 *
 * 运行状态来自会话列表接口带在行上的 `session.workflowRun`；以前只有本项目
 * 列表会逐条去查 /api/workflow-runs，全局列表没有这一层，所以它的运行行
 * 永远不亮。归一之后这一份纯函数决定「在不在跑 / 等不等你回答 / 挂哪些子行」。
 */
describe('workflow row state', () => {
  it('treats both workflow session types as workflow runs', () => {
    expect(isWorkflowSessionType('workflow')).toBe(true)
    expect(isWorkflowSessionType('workflow_cron')).toBe(true)
    expect(isWorkflowSessionType('chat')).toBe(false)
    expect(isWorkflowSessionType(undefined)).toBe(false)
  })

  it('maps run status to the row running state', () => {
    expect(workflowRowRunState({ id: 'r', workflowId: 'w', status: 'running', round: 0 })).toEqual({ running: true, waiting: false })
    expect(workflowRowRunState({ id: 'r', workflowId: 'w', status: 'paused', round: 0 })).toEqual({ running: true, waiting: true })
    // 运行还是 running，但有一个节点 paused：琥珀呼吸条 + 有子行。
    expect(workflowRowRunState({ id: 'r', workflowId: 'w', status: 'running', round: 0, pausedCount: 1 })).toEqual({ running: true, waiting: true })
    for (const status of ['pending', 'succeeded', 'cancelled']) {
      expect(workflowRowRunState({ id: 'r', workflowId: 'w', status, round: 0 }), status).toEqual({ running: false, waiting: false })
    }
    expect(workflowRowRunState(null)).toEqual({ running: false, waiting: false })
  })

  it('lists only the running / paused nodes as child rows (paused first)', () => {
    const nodes = activeWorkflowNodes({
      id: 'r', workflowId: 'w', status: 'running', round: 0,
      nodes: [
        { id: 'e0', nodeId: 'n0', nodeName: 'done', status: 'succeeded', agentId: 'a' },
        { id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'a' },
        { id: 'e2', nodeId: 'n2', nodeName: '起草', status: 'paused', error: '还没写出交接卡', agentId: 'b' },
        { id: 'e3', nodeId: 'n3', nodeName: 'idle', status: 'pending', agentId: 'a' },
      ],
    })
    expect(nodes.map((n) => n.nodeName)).toEqual(['起草', '评审'])
  })

  it('a workflow row is running from its run state alone (no runner is registered for it)', () => {
    // 运行会话没有自己的回合，runningSessionIds 里永远没有它。
    const session = { id: 'w1', sessionType: 'workflow', workflowRun: { id: 'r', workflowId: 'wf', status: 'running', round: 0 } }
    expect(sessionRowRunning(session, new Set())).toBe(true)
    expect(sessionRowBlocked(session)).toBe(false)

    const waiting = { id: 'w2', sessionType: 'workflow', workflowRun: { id: 'r', workflowId: 'wf', status: 'paused', round: 0 } }
    expect(sessionRowRunning(waiting, new Set())).toBe(true)
    expect(sessionRowBlocked(waiting)).toBe(true)

    // 运行仍在跑、只有节点 paused：也算在跑、也要琥珀条。
    const partial = { id: 'w4', sessionType: 'workflow', workflowRun: { id: 'r', workflowId: 'wf', status: 'running', round: 0, pausedCount: 1 } }
    expect(sessionRowRunning(partial, new Set())).toBe(true)
    expect(sessionRowBlocked(partial)).toBe(true)

    const done = { id: 'w3', sessionType: 'workflow', workflowRun: { id: 'r', workflowId: 'wf', status: 'succeeded', round: 0 } }
    expect(sessionRowRunning(done, new Set())).toBe(false)
    expect(sessionRowBlocked(done)).toBe(false)
  })

  it('writes the partially paused row as "waiting for you", not "running"', () => {
    const t = (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key
    const run = {
      id: 'r', workflowId: 'w', status: 'running', phase: 'waiting', round: 0, pausedCount: 1,
      nodes: [{ id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'paused', error: 'no_handoff', agentId: 'a' }],
    }
    const text = workflowRowStatusText(run, t)
    expect(text).toContain('workflow.status.waiting')
    expect(text).not.toContain('workflow.status.running')
    expect(text).not.toContain('workflow.run.pausedCount')
    expect(text).toContain('评审') // 单个节点：写节点名 + 原因
    expect(text).toContain('workflow.pauseReason.no_handoff')

    // 多个节点停住：写个数，不列名字。
    const many = { ...run, pausedCount: 2, nodes: [...run.nodes, { ...run.nodes[0], id: 'e2', nodeId: 'n2', nodeName: '改写' }] }
    expect(workflowRowStatusText(many, t)).toContain('workflow.run.pausedCount')

    // 只给 phase（没有 pausedCount）也要判成 waiting（判定只认一处）。
    expect(workflowRowRunState({ id: 'r', workflowId: 'w', status: 'running', phase: 'waiting', round: 0 }))
      .toEqual({ running: true, waiting: true })
  })

  it('keeps the plain-session sources working alongside the run state', () => {
    expect(sessionRowRunning({ id: 's1', running: true }, new Set())).toBe(true)
    expect(sessionRowRunning({ id: 's1' }, new Set(['s1']))).toBe(true)
    expect(sessionRowRunning({ id: 's1' }, new Set())).toBe(false)
    expect(sessionRowBlocked({ pendingCard: true })).toBe(true)
    expect(sessionRowBlocked({})).toBe(false)
    expect(sessionRowBlocked(null)).toBe(false)
  })
})
