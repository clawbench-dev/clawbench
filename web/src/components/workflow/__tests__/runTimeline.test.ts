import { describe, expect, it } from 'vitest'
import { buildRunTimeline, linkBetween, orderExecutions } from '@/components/workflow/runTimeline'
import type { RunNode, WorkflowGraph } from '@/components/workflow/api'

function exec(over: Partial<RunNode> & { nodeId: string }): RunNode {
  return {
    id: `e-${over.nodeId}-${over.startedAt ?? '0'}`,
    runId: 'r1',
    nodeName: over.nodeId,
    nodeType: 'agent',
    agentId: 'ag',
    model: '',
    iteration: 0,
    execSeq: 0,
    status: 'succeeded',
    sessionId: 's',
    messageId: 0,
    inputPrompt: '',
    output: '',
    error: '',
    startedAt: '2026-01-01T00:00:00Z',
    finishedAt: '',
    ...over,
  }
}

// 评审(n2) 条件边回 起草(n1)，默认边去 定稿(n3)。从左到右排开：回边是往左走的那条。
const loopGraph: WorkflowGraph = {
  version: 1,
  nodes: [
    { id: 'n0', type: 'agent', name: '整理', x: 0, y: 0 },
    { id: 'n1', type: 'agent', name: '起草', x: 200, y: 0 },
    { id: 'n2', type: 'agent', name: '评审', x: 400, y: 0 },
    { id: 'n3', type: 'agent', name: '定稿', x: 600, y: 0 },
  ],
  edges: [
    { id: 'e1', from: 'n0', to: 'n1', condition: { type: 'none' } },
    { id: 'e2', from: 'n1', to: 'n2', condition: { type: 'none' } },
    { id: 'e3', from: 'n2', to: 'n1', condition: { type: 'prompt', prompt: '不通过' }, label: '不通过，重写' },
    { id: 'e4', from: 'n2', to: 'n3', condition: { type: 'none' }, default: true, label: '通过' },
  ],
}

describe('run timeline ordering', () => {
  // 只按真实发生的先后排：即使服务端顺序被打乱，也按 startedAt 升序还原成一条直线。
  it('orders executions by when they started, regardless of input order', () => {
    const rows = [
      exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:04Z' }),
      exec({ nodeId: 'n0', startedAt: '2026-01-01T00:00:00Z' }),
      exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:02Z' }),
    ]
    expect(orderExecutions(rows).map((r) => r.nodeId)).toEqual(['n0', 'n1', 'n2'])
  })

  // 同一秒内先后开始的两条（时间戳秒级精度）：保留原顺序。
  it('keeps the original order when timestamps are equal', () => {
    const same = '2026-01-01T00:00:00Z'
    const rows = [exec({ nodeId: 'b', startedAt: same }), exec({ nodeId: 'a', startedAt: same })]
    expect(orderExecutions(rows).map((r) => r.nodeId)).toEqual(['b', 'a'])
  })
})

describe('run timeline links', () => {
  // 循环里同一节点再跑一次，位置仍然是当时发生的位置（往后排），链路是「循环回边」。
  it('walks a loop in the order it happened and marks the loop edge', () => {
    const run = {
      graph: loopGraph,
      nodes: [
        exec({ nodeId: 'n0', startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:02Z' }),
        exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:04Z' }),
        exec({ nodeId: 'n1', iteration: 1, startedAt: '2026-01-01T00:00:06Z' }),
        exec({ nodeId: 'n2', iteration: 2, startedAt: '2026-01-01T00:00:08Z' }),
        exec({ nodeId: 'n3', startedAt: '2026-01-01T00:00:10Z' }),
      ],
    }
    const timeline = buildRunTimeline(run)
    expect(timeline.map((t) => t.exec.nodeId)).toEqual(['n0', 'n1', 'n2', 'n1', 'n2', 'n3'])
    expect(timeline[0].link).toBeNull()
    expect(timeline[1].link).toMatchObject({ kind: 'edge', tone: 'ok', edgeId: 'e1' })
    // 评审 → 起草：回边
    expect(timeline[3].link).toMatchObject({ kind: 'loop', tone: 'warning', edgeId: 'e3', label: '不通过，重写' })
    // 评审 → 定稿：普通默认边
    expect(timeline[5].link).toMatchObject({ kind: 'edge', tone: 'ok', edgeId: 'e4', label: '通过' })
  })

  // 图上没有直接连线（跳过中间步骤 / 并行 / 旧数据）→ 退回看上一步的结局：
  // paused → warning，其余 → ok。
  it('falls back to the previous status when the graph has no direct edge', () => {
    const prev = exec({ nodeId: 'n0', status: 'paused' })
    const next = exec({ nodeId: 'n3' })
    expect(linkBetween(prev, next, loopGraph)).toMatchObject({ kind: 'next', tone: 'warning' })
    const ok = exec({ nodeId: 'n0', status: 'succeeded' })
    expect(linkBetween(ok, next, loopGraph)).toMatchObject({ kind: 'next', tone: 'ok' })
  })

  // 空运行不炸。
  it('returns an empty timeline for a run without nodes', () => {
    expect(buildRunTimeline(null)).toEqual([])
    expect(buildRunTimeline({ nodes: [] })).toEqual([])
  })
})
