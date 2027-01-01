import { beforeEach, describe, expect, it } from 'vitest'
import {
  handoffIsFinal,
  handoffNextFor,
  handoffTargetsFor,
  setWorkflowHandoffTargets,
} from '@/components/workflow/handoffTargets'

/**
 * 交接卡后面接哪几步：与引擎 evaluateEdges 同一口径。
 *  n1(起草, s1) → n2(评审, s2)：无条件边 e1
 *  n2 → n3(定稿, s3)：无条件边 e2
 *  n2 → n1：条件边 e3（「不通过，重写」）
 *  n2 → n4(归档, s4)：默认边 e4
 */
function seedRun() {
  setWorkflowHandoffTargets({
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    projectId: 1,
    input: '',
    status: 'running',
    waitReason: '',
    trigger: 'manual',
    sessionId: 'run-sess',
    totalNodes: 4,
    doneNodes: 1,
    skippedNodes: 0,
    currentNode: 'n1',
    round: 0,
    error: '',
    startedAt: '',
    finishedAt: '',
    graph: {
      version: 1,
      nodes: [
        { id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 },
        { id: 'n2', type: 'agent', name: '评审', x: 300, y: 0 },
        { id: 'n3', type: 'agent', name: '定稿', x: 600, y: 0 },
        { id: 'n4', type: 'agent', name: '归档', x: 600, y: 200 },
      ],
      edges: [
        { id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } },
        { id: 'e2', from: 'n2', to: 'n3', condition: { type: 'none' } },
        { id: 'e3', from: 'n2', to: 'n1', condition: { type: 'prompt', prompt: '需要改进' } },
        { id: 'e4', from: 'n2', to: 'n4', condition: { type: 'none' }, default: true },
      ],
    },
    nodes: [
      { id: 'x1', runId: 'r1', nodeId: 'n1', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:01Z', finishedAt: '' },
      { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '评审', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's2', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:02Z', finishedAt: '' },
      { id: 'x3', runId: 'r1', nodeId: 'n3', nodeName: '定稿', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's3', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:03Z', finishedAt: '' },
    ],
  })
}

beforeEach(() => {
  setWorkflowHandoffTargets(null)
  seedRun()
})

describe('handoffTargets', () => {
  it('lists outgoing edges by node name, with the next step session', () => {
    const t = handoffTargetsFor('s1')
    expect(t).toHaveLength(1)
    expect(t[0]).toMatchObject({ edgeId: 'e1', nodeId: 'n2', name: '评审', sessionId: 's2' })
  })

  it('a terminal node has no next step at all', () => {
    expect(handoffTargetsFor('s3')).toEqual([])
    expect(handoffNextFor('s3', undefined)).toEqual([])
    expect(handoffIsFinal('s3')).toBe(true)
    // 有下一步的不是终点；拿不到运行详情（表里没有这条会话）也不算终点。
    expect(handoffIsFinal('s1')).toBe(false)
    expect(handoffIsFinal('unknown')).toBe(false)
    expect(handoffIsFinal(undefined)).toBe(false)
  })

  it('routes written in the card pick exactly those conditional edges', () => {
    expect(handoffNextFor('s2', ['e3']).map((t) => t.name)).toEqual(['起草'])
  })

  it('without routes it follows the unconditional edges (success path)', () => {
    expect(handoffNextFor('s2', undefined).map((t) => t.name)).toEqual(['定稿'])
    expect(handoffNextFor('s2', []).map((t) => t.name)).toEqual(['定稿'])
  })

  it('falls back to the default edge only when nothing else matched', () => {
    // 只有默认边的节点。
    setWorkflowHandoffTargets({
      id: 'r2', workflowId: 'wf', workflowName: '测试', projectId: 1, input: '', status: 'running',
      waitReason: '', trigger: 'manual', sessionId: 'run-sess', totalNodes: 2, doneNodes: 1, skippedNodes: 0,
      currentNode: 'n1', round: 0, error: '', startedAt: '', finishedAt: '',
      graph: {
        version: 1,
        nodes: [
          { id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 },
          { id: 'n2', type: 'agent', name: '兜底', x: 300, y: 0 },
        ],
        edges: [{ id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' }, default: true }],
      },
      nodes: [
        { id: 'x1', runId: 'r2', nodeId: 'n1', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '', finishedAt: '' },
      ],
    })
    expect(handoffNextFor('s1', undefined).map((t) => t.name)).toEqual(['兜底'])
    // 下一步还没跑过 → sessionId 为空（卡片就不画跳转入口）。
    expect(handoffNextFor('s1', undefined)[0].sessionId).toBe('')
  })

  it('forgets everything when the run detail is cleared (session switch)', () => {
    setWorkflowHandoffTargets(null)
    expect(handoffTargetsFor('s1')).toEqual([])
  })
})
