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
    attempt: 0,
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

  // 打回：确认节点那条记录被标作废（stale），下一步重新正常跑 → 链路是「打回」。
  it('marks a rejected step that falls back to an upstream node', () => {
    const prev = exec({ nodeId: 'n2', status: 'stale' })
    const next = exec({ nodeId: 'n1', iteration: 1 })
    expect(linkBetween(prev, next, loopGraph)).toMatchObject({ kind: 'reject', tone: 'warning' })
  })

  // 打回后从上游重新往下走：顺向边不能因为「节点前面跑过」就被标成循环或打回。
  it('does not call a plain forward edge a loop after a reject', () => {
    const run = {
      graph: loopGraph,
      nodes: [
        exec({ nodeId: 'n0', status: 'stale', startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'n1', status: 'stale', startedAt: '2026-01-01T00:00:02Z' }),
        exec({ nodeId: 'n2', status: 'stale', startedAt: '2026-01-01T00:00:04Z' }),
        exec({ nodeId: 'n0', startedAt: '2026-01-01T00:00:06Z' }),
        exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:08Z' }),
        exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:10Z' }),
      ],
    }
    const timeline = buildRunTimeline(run)
    // 起草 → 评审 是顺向边（两条都被标了 stale，不算打回）→ 仍是「通过」。
    expect(timeline[2].link).toMatchObject({ kind: 'edge', tone: 'ok', edgeId: 'e2' })
    // 评审（作废）→ 整理要求（重跑成功）→ 打回。
    expect(timeline[3].link).toMatchObject({ kind: 'reject' })
    expect(timeline[4].link).toMatchObject({ kind: 'edge', tone: 'ok', edgeId: 'e1' })
    expect(timeline[5].link).toMatchObject({ kind: 'edge', tone: 'ok', edgeId: 'e2' })
  })

  // 失败出边：图上这条边是 when=failure → 链路标成失败。
  it('marks a failure edge as a failed transition', () => {
    const graph: WorkflowGraph = {
      ...loopGraph,
      edges: [{ id: 'f1', from: 'n1', to: 'n3', when: 'failure', condition: { type: 'none' } }],
    }
    const prev = exec({ nodeId: 'n1', status: 'failed' })
    const next = exec({ nodeId: 'n3' })
    expect(linkBetween(prev, next, graph)).toMatchObject({ kind: 'edge', tone: 'bad', edgeId: 'f1' })
  })

  // 图上没有直接连线（跳过中间步骤 / 并行 / 旧数据）→ 退回看上一步的结局。
  it('falls back to the previous status when the graph has no direct edge', () => {
    const prev = exec({ nodeId: 'n0', status: 'failed' })
    const next = exec({ nodeId: 'n3' })
    expect(linkBetween(prev, next, loopGraph)).toMatchObject({ kind: 'next', tone: 'bad' })
    const ok = exec({ nodeId: 'n0', status: 'succeeded' })
    expect(linkBetween(ok, next, loopGraph)).toMatchObject({ kind: 'next', tone: 'ok' })
  })

  // 从节点重跑：旧行原样保留，新的一轮（iteration > 0）追加在后面，链路是「重新往下跑」。
  it('marks a rerun round as a rerun link and keeps the old rows untouched', () => {
    const run = {
      graph: loopGraph,
      nodes: [
        exec({ nodeId: 'n0', startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:02Z' }),
        exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:04Z' }),
        exec({ nodeId: 'n3', startedAt: '2026-01-01T00:00:06Z' }),
        // 从 n1 重跑：n1 新的一轮（origin=rerun）追加在最后，然后是它的下游 n2 / n3。
        exec({ nodeId: 'n1', iteration: 1, origin: 'rerun', startedAt: '2026-01-01T00:00:08Z' }),
        exec({ nodeId: 'n2', iteration: 1, startedAt: '2026-01-01T00:00:10Z' }),
        exec({ nodeId: 'n3', iteration: 1, startedAt: '2026-01-01T00:00:12Z' }),
      ],
    }
    const timeline = buildRunTimeline(run)
    expect(timeline.map((t) => `${t.exec.nodeId}#${t.exec.iteration}`)).toEqual([
      'n0#0', 'n1#0', 'n2#0', 'n3#0', 'n1#1', 'n2#1', 'n3#1',
    ])
    // 旧行一个都没少，链路照旧。
    expect(timeline[1].link).toMatchObject({ kind: 'edge', edgeId: 'e1' })
    expect(timeline[2].link).toMatchObject({ kind: 'edge', edgeId: 'e2' })
    // n3(旧) → n1(新)：图上没有连线，且回到了前面跑过的节点 → 从节点重跑。
    expect(timeline[4].link).toMatchObject({ kind: 'rerun', tone: 'accent', nodeName: '起草', label: '', edgeId: '' })
    // 重跑那一轮的下游仍是普通边。
    expect(timeline[5].link).toMatchObject({ kind: 'edge', edgeId: 'e2' })
    expect(timeline[6].link).toMatchObject({ kind: 'edge', edgeId: 'e4', label: '通过' })
  })

  // 重跑起点的兄弟分支（同一波重跑里的下游）不是 rerun：只有 origin=rerun 的那一行才是。
  it('does not call a parallel sibling a rerun', () => {
    const graph: WorkflowGraph = {
      version: 1,
      nodes: [
        { id: 'n0', type: 'agent', name: '起点', x: 0, y: 0 },
        { id: 'n1', type: 'agent', name: '甲', x: 200, y: 0 },
        { id: 'n2', type: 'agent', name: '乙', x: 200, y: 100 },
      ],
      edges: [
        { id: 'e1', from: 'n0', to: 'n1', condition: { type: 'none' } },
        { id: 'e2', from: 'n0', to: 'n2', condition: { type: 'none' } },
      ],
    }
    const run = {
      graph,
      nodes: [
        exec({ nodeId: 'n0', startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:02Z' }),
        exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:04Z' }),
        exec({ nodeId: 'n0', iteration: 1, origin: 'rerun', startedAt: '2026-01-01T00:00:06Z' }),
        exec({ nodeId: 'n1', iteration: 1, startedAt: '2026-01-01T00:00:08Z' }),
        exec({ nodeId: 'n2', iteration: 1, startedAt: '2026-01-01T00:00:10Z' }),
      ],
    }
    const timeline = buildRunTimeline(run)
    expect(timeline[3].link).toMatchObject({ kind: 'rerun', nodeName: '起点' })
    // n1#1 → n2#1 之间没有连线，但 n2#1 不是重跑起点 → 不是 rerun。
    expect(timeline[5].link?.kind).not.toBe('rerun')
  })

  // 重跑起点恰好和上一行有回边连线（从评审那步回起草改）：仍按 origin 认成 rerun。
  it('calls the rerun root a rerun even when the graph has a back edge into it', () => {
    const run = {
      graph: loopGraph,
      nodes: [
        exec({ nodeId: 'n0', startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:02Z' }),
        exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:04Z' }),
        exec({ nodeId: 'n1', iteration: 1, origin: 'rerun', startedAt: '2026-01-01T00:00:06Z' }),
        exec({ nodeId: 'n2', iteration: 1, startedAt: '2026-01-01T00:00:08Z' }),
        exec({ nodeId: 'n3', iteration: 1, startedAt: '2026-01-01T00:00:10Z' }),
      ],
    }
    const timeline = buildRunTimeline(run)
    expect(timeline[3].link).toMatchObject({ kind: 'rerun', tone: 'accent', nodeName: '起草' })
    expect(timeline[4].link).toMatchObject({ kind: 'edge', edgeId: 'e2' })
  })

  // 空运行不炸。
  it('returns an empty timeline for a run without nodes', () => {
    expect(buildRunTimeline(null)).toEqual([])
    expect(buildRunTimeline({ nodes: [] })).toEqual([])
  })
})
