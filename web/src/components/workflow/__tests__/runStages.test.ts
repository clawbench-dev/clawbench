import { describe, expect, it } from 'vitest'
import { buildRunStages, latestExecOf, layerizeGraph } from '@/components/workflow/runStages'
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
          exec({ nodeId: 'n2', status: 'failed' }),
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

// 类型守卫：这里用到的状态都落在 NodeStatus 里（编译期，不需运行）。
const _statuses: NodeStatus[] = ['pending', 'running', 'waiting_input', 'succeeded', 'failed', 'skipped']
void _statuses
