import { describe, expect, it } from 'vitest'
import { buildRunStages, displayNodeStatus, isWaitingNode, latestExecOf, layerizeGraph, waitingAnswerTargetOf } from '@/components/workflow/runStages'
import type { NodeStatus, RunNode, WorkflowGraph, WorkflowRun } from '@/components/workflow/api'

function exec(over: Partial<RunNode> & { nodeId: string }): RunNode {
  return {
    id: `e-${over.nodeId}-${over.iteration ?? 0}`,
    runId: 'r1',
    nodeName: over.nodeId,
    nodeType: 'agent',
    agentId: 'ag',
    model: '',
    iteration: 0,
    attempt: 0,
    execSeq: 0,
    status: 'succeeded',
    sessionId: `s-${over.nodeId}`,
    messageId: 0,
    inputPrompt: '',
    output: '',
    error: '',
    startedAt: '2026-01-01T00:00:00Z',
    finishedAt: '',
    ...over,
  }
}

// 起草 →（评审·论据 / 评审·文风 / 直接发布）→ 汇总修改 → 收尾
const fanGraph: WorkflowGraph = {
  version: 1,
  nodes: [
    { id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 },
    { id: 'n2', type: 'agent', name: '评审·论据', x: 200, y: 0 },
    { id: 'n3', type: 'agent', name: '评审·文风', x: 200, y: 80 },
    { id: 'n4', type: 'agent', name: '直接发布', x: 200, y: 160 },
    { id: 'n5', type: 'agent', name: '汇总修改', x: 400, y: 40 },
    { id: 'n6', type: 'agent', name: '收尾', x: 600, y: 40 },
  ],
  edges: [
    { id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } },
    { id: 'e2', from: 'n1', to: 'n3', condition: { type: 'none' } },
    { id: 'e3', from: 'n1', to: 'n4', condition: { type: 'none' } },
    { id: 'e4', from: 'n2', to: 'n5', condition: { type: 'none' } },
    { id: 'e5', from: 'n3', to: 'n5', condition: { type: 'none' } },
    { id: 'e6', from: 'n4', to: 'n6', condition: { type: 'none' } },
    { id: 'e7', from: 'n5', to: 'n6', condition: { type: 'none' } },
  ],
}

function run(over: Partial<WorkflowRun>): WorkflowRun {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    projectId: 0,
    input: '',
    status: 'running',
    waitReason: '',
    trigger: 'manual',
    sessionId: 's1',
    totalNodes: 6,
    doneNodes: 0,
    skippedNodes: 0,
    currentNode: '',
    round: 0,
    error: '',
    startedAt: '',
    finishedAt: '',
    graph: fanGraph,
    nodes: [],
    nodeStatuses: {},
    ...over,
  }
}

describe('layerizeGraph', () => {
  // 同一层里的并排 = 并行；串行是一层一个节点。
  it('puts parallel branches in the same layer and serial steps one per layer', () => {
    const layers = layerizeGraph(fanGraph.nodes, fanGraph.edges).map((col) => col.map((n) => n.id))
    expect(layers).toEqual([['n1'], ['n2', 'n3', 'n4'], ['n5'], ['n6']])
  })

  it('ignores loop back edges so a serial chain with a loop is not collapsed into one layer', () => {
    const nodes = [{ id: 'a' }, { id: 'b' }, { id: 'c' }]
    const edges = [
      { from: 'a', to: 'b' },
      { from: 'b', to: 'c' },
      { from: 'c', to: 'a' },
    ]
    // 回边 c→a 不参与分层：a/b/c 依次是第 1/2/3 层，不会被压成同一层（那会读成并行）。
    expect(layerizeGraph(nodes, edges).map((col) => col.map((n) => n.id))).toEqual([['a'], ['b'], ['c']])
  })
})

describe('buildRunStages', () => {
  it('builds one column per layer with statuses from nodeStatuses', () => {
    const stages = buildRunStages(
      run({
        nodeStatuses: {
          n1: 'succeeded',
          n2: 'running',
          n3: 'running',
          n4: 'skipped',
          n5: 'pending',
          n6: 'pending',
        },
        nodes: [exec({ nodeId: 'n1', status: 'succeeded' })],
      }),
    )
    expect(stages.columns.map((c) => c.nodes.map((n) => n.nodeId))).toEqual([
      ['n1'],
      ['n2', 'n3', 'n4'],
      ['n5'],
      ['n6'],
    ])
    const byId = new Map(stages.columns.flatMap((c) => c.nodes).map((n) => [n.nodeId, n]))
    expect(byId.get('n1')?.status).toBe('succeeded')
    expect(byId.get('n4')?.status).toBe('skipped')
    expect(stages.layerOf.n3).toBe(1)
    expect(stages.layerOf.n6).toBe(3)
  })

  it('falls back to the latest execution status when nodeStatuses is empty', () => {
    const stages = buildRunStages(
      run({
        nodes: [
          exec({ nodeId: 'n1', status: 'succeeded' }),
          exec({ nodeId: 'n2', status: 'paused' }),
          exec({ nodeId: 'n2', iteration: 1, status: 'running' }),
        ],
      }),
    )
    const byId = new Map(stages.columns.flatMap((c) => c.nodes).map((n) => [n.nodeId, n]))
    expect(byId.get('n2')?.status).toBe('running')
    expect(byId.get('n2')?.showRound).toBe(true)
    expect(byId.get('n2')?.round).toBe(1)
    expect(byId.get('n1')?.showRound).toBe(false)
    // 一条执行记录都没有的节点是「还没轮到」。
    expect(byId.get('n6')?.status).toBe('pending')
  })

  it('returns nothing when the run has no snapshot graph', () => {
    expect(buildRunStages(run({ graph: undefined })).columns).toEqual([])
    expect(buildRunStages(null).columns).toEqual([])
  })

  // 回边（循环）不画线：进 loops 表，带边的文字与「走过了没有」。
  it('collects loop back edges (including self loops) with their label and fired state', () => {
    const loopGraph: WorkflowGraph = {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '起草', x: 0, y: 0 },
        { id: 'b', type: 'agent', name: '评审', x: 200, y: 0 },
      ],
      edges: [
        { id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } },
        { id: 'e2', from: 'b', to: 'a', condition: { type: 'none' }, label: '不通过' },
        { id: 'e3', from: 'b', to: 'b', condition: { type: 'none' } },
      ],
    }
    const notFired = buildRunStages(run({
      graph: loopGraph,
      nodeStatuses: { a: 'succeeded', b: 'running' },
      nodes: [exec({ nodeId: 'a' }), exec({ nodeId: 'b', status: 'running' })],
    }))
    expect(notFired.loops.map((l) => `${l.from}>${l.to}`)).toEqual(['b>a', 'b>b'])
    expect(notFired.loops[0]).toMatchObject({ label: '不通过', toName: '起草', fired: false })

    const fired = buildRunStages(run({
      graph: loopGraph,
      nodeStatuses: { a: 'running', b: 'succeeded' },
      nodes: [
        exec({ nodeId: 'a', iteration: 0 }),
        exec({ nodeId: 'b', iteration: 0 }),
        exec({ nodeId: 'a', iteration: 1, status: 'running' }),
      ],
    }))
    expect(fired.loops.find((l) => l.from === 'b' && l.to === 'a')?.fired).toBe(true)
    // 前行边不进 loops。
    expect(fired.loops.some((l) => l.from === 'a' && l.to === 'b')).toBe(false)
  })
})

describe('latestExecOf', () => {
  it('picks the highest iteration, then the highest execSeq', () => {
    const r = run({
      nodes: [
        exec({ nodeId: 'a', iteration: 0, execSeq: 0 }),
        exec({ nodeId: 'a', iteration: 1, execSeq: 0 }),
        exec({ nodeId: 'a', iteration: 1, execSeq: 1 }),
        exec({ nodeId: 'b', iteration: 5 }),
      ],
    })
    expect(latestExecOf(r, 'a')?.execSeq).toBe(1)
    expect(latestExecOf(r, 'missing')).toBeUndefined()
  })
})

describe('waitingAnswerTargetOf', () => {
  it('picks the newest waiting execution and only while the run is paused or running', () => {
    const r = run({
      status: 'paused',
      nodes: [
        exec({ nodeId: 'n1', iteration: 0, execSeq: 0, status: 'paused' }),
        exec({ nodeId: 'n2', iteration: 0, execSeq: 1, status: 'paused' }),
        exec({ nodeId: 'n3', iteration: 1, execSeq: 0, status: 'succeeded' }),
      ],
    })
    expect(waitingAnswerTargetOf(r)).toEqual({ runId: 'r1', nodeId: 'n2' })
    expect(waitingAnswerTargetOf({ ...r, status: 'cancelled' })).toBeNull()
    expect(waitingAnswerTargetOf({ ...r, status: 'succeeded' })).toBeNull()
    expect(waitingAnswerTargetOf(null)).toBeNull()
  })
})

// 账本 nodeStatuses 才是「这一步现在是不是停在等你处理」的权威：同一步被后续
// 轮次跑成功后，早先那条 paused 的执行记录还在 nodes 里（历史行）。只看记录
// 会把历史当现状——界面写「等你处理：X：…」并给「现在交接」，点了必被后端拒。
describe('isWaitingNode', () => {
  it('follows the ledger, not a stale paused execution row', () => {
    const r = run({
      nodeStatuses: { a: 'succeeded', b: 'paused' },
      nodes: [
        exec({ nodeId: 'a', iteration: 0, status: 'paused' }), // 历史行：后来跑成功了
        exec({ nodeId: 'b', iteration: 0, status: 'paused' }),
      ],
    })
    expect(isWaitingNode(r, 'a')).toBe(false)
    expect(isWaitingNode(r, 'b')).toBe(true)
  })

  it('falls back to the execution rows when there is no ledger (old data)', () => {
    const r = run({
      nodes: [exec({ nodeId: 'a', status: 'paused' }), exec({ nodeId: 'b', status: 'succeeded' })],
    })
    expect(isWaitingNode(r, 'a')).toBe(true)
    expect(isWaitingNode(r, 'b')).toBe(false)
  })

  it('treats nothing as waiting once the run is cancelled (stopped, not asking)', () => {
    const r = run({
      status: 'cancelled',
      nodeStatuses: { a: 'paused', b: 'pending' },
      nodes: [exec({ nodeId: 'a', status: 'paused' })],
    })
    expect(isWaitingNode(r, 'a')).toBe(false, '已取消的运行不再催你处理')
  })
})

describe('displayNodeStatus', () => {
  it('shows a leftover paused node as cancelled while the run is cancelled', () => {
    const cancelled = run({ status: 'cancelled' })
    expect(displayNodeStatus(cancelled, 'paused')).toBe('cancelled')
    expect(displayNodeStatus(cancelled, 'succeeded')).toBe('succeeded')
    // 暂停的运行照旧显示已暂停。
    expect(displayNodeStatus(run({ status: 'paused' }), 'paused')).toBe('paused')
    // 运行还在跑、只有某一步 paused：那一步仍是「等你处理」。
    expect(displayNodeStatus(run({ status: 'running' }), 'paused')).toBe('paused')
  })

  it('builds stage chips with the cancelled display status', () => {
    const r = run({
      status: 'cancelled',
      nodeStatuses: { n1: 'succeeded', n2: 'paused' },
      graph: { version: 1, nodes: [{ id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 }, { id: 'n2', type: 'agent', name: '评审', x: 0, y: 0 }], edges: [{ id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } }] },
    })
    const stages = buildRunStages(r)
    const all = stages.columns.flatMap((c) => c.nodes)
    expect(all.find((n) => n.nodeId === 'n1')?.status).toBe('succeeded')
    expect(all.find((n) => n.nodeId === 'n2')?.status).toBe('cancelled')
  })
})

// 类型守卫：这里用到的状态都落在 NodeStatus 里（编译期，不需运行）。
const _statuses: NodeStatus[] = ['pending', 'running', 'paused', 'succeeded', 'skipped', 'cancelled']
void _statuses
