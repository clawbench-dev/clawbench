import { describe, expect, it } from 'vitest'
import { buildNodeChain, displayNodeStatus, isWaitingNode, latestExecOf, layerizeGraph, waitingAnswerTargetOf } from '@/components/workflow/runStages'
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

})

// 类型守卫：这里用到的状态都落在 NodeStatus 里（编译期，不需运行）。
const _statuses: NodeStatus[] = ['pending', 'running', 'paused', 'succeeded', 'skipped', 'cancelled']
void _statuses

describe('buildNodeChain', () => {
  // 起草 →（评审·论据 / 评审·文风 / 直接发布）→ 汇总修改 → 收尾
  const lineRun = (over: Partial<WorkflowRun> = {}) => run({
    nodes: [
      exec({ nodeId: 'n1', startedAt: '2026-01-01T00:00:00Z' }),
      exec({ nodeId: 'n2', startedAt: '2026-01-01T00:00:05Z', status: 'running', sessionId: 's-n2' }),
    ],
    nodeStatuses: { n1: 'succeeded', n2: 'running', n3: 'running', n4: 'skipped', n5: 'pending', n6: 'pending' },
    ...over,
  })

  it('keeps only the current node’s own line (parallel siblings are excluded)', () => {
    const chain = buildNodeChain(lineRun(), { nodeId: 'n2', execId: 'e-n2-0' })
    expect(chain.entries.map((e) => e.nodeId)).toEqual(['n1', 'n2'])
    expect(chain.currentIndex).toBe(1)
    // 这一步还没交接 → 后面接「待定」。
    expect(chain.tailUnknown).toBe(true)
  })

  it('appends the single determined next step as pending and still marks the tail unknown', () => {
    const r = run({
      graph: {
        version: 1,
        nodes: [
          { id: 'a', type: 'agent', name: '起草', x: 0, y: 0 },
          { id: 'b', type: 'agent', name: '评审', x: 200, y: 0 },
          { id: 'c', type: 'agent', name: '收尾', x: 400, y: 0 },
        ],
        edges: [
          { id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } },
          { id: 'e2', from: 'b', to: 'c', condition: { type: 'none' } },
        ],
      },
      nodes: [
        exec({ nodeId: 'a', startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'b', startedAt: '2026-01-01T00:00:05Z' }),
      ],
      nodeStatuses: { a: 'succeeded', b: 'succeeded', c: 'pending' },
    })
    const chain = buildNodeChain(r, { nodeId: 'b' })
    expect(chain.entries.map((e) => e.nodeId)).toEqual(['a', 'b', 'c'])
    expect(chain.entries[2].status).toBe('pending')
    expect(chain.tailUnknown).toBe(true)
  })

  it('has no pending tail once the line ends at a succeeded terminal node', () => {
    const r = run({
      graph: {
        version: 1,
        nodes: [{ id: 'a', type: 'agent', name: '起草', x: 0, y: 0 }],
        edges: [],
      },
      nodes: [exec({ nodeId: 'a' })],
      nodeStatuses: { a: 'succeeded' },
      status: 'succeeded',
    })
    const chain = buildNodeChain(r, { nodeId: 'a' })
    expect(chain.tailUnknown).toBe(false)
  })

  it('lists one entry per execution so a loop repeats its nodes with round tags', () => {
    const loopGraph: WorkflowGraph = {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '起草', x: 0, y: 0 },
        { id: 'b', type: 'agent', name: '评审', x: 200, y: 0 },
      ],
      edges: [
        { id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } },
        { id: 'e2', from: 'b', to: 'a', condition: { type: 'none' }, label: '不通过' },
      ],
    }
    const r = run({
      graph: loopGraph,
      nodes: [
        exec({ nodeId: 'a', iteration: 0, startedAt: '2026-01-01T00:00:00Z' }),
        exec({ nodeId: 'b', iteration: 0, startedAt: '2026-01-01T00:00:01Z' }),
        exec({ nodeId: 'a', iteration: 1, startedAt: '2026-01-01T00:00:02Z', status: 'running', sessionId: 's-a1' }),
      ],
      nodeStatuses: { a: 'running', b: 'succeeded' },
    })
    const chain = buildNodeChain(r, { nodeId: 'a', execId: 'e-a-1' })
    expect(chain.entries.map((e) => `${e.nodeId}#${e.round}`)).toEqual(['a#0', 'b#0', 'a#1'])
    expect(chain.entries[2].showRound).toBe(true)
    expect(chain.currentIndex).toBe(2)
    // 回边走过了（a 到了第 2 轮）。
    expect(chain.loops.map((l) => `${l.from}>${l.to}`)).toEqual(['b>a'])
    expect(chain.loops[0].fired).toBe(true)
  })

  it('draws the node itself as pending when it has never run', () => {
    const chain = buildNodeChain(lineRun({ nodes: [] }), { nodeId: 'n5' })
    expect(chain.entries).toHaveLength(1)
    expect(chain.entries[0].nodeId).toBe('n5')
    expect(chain.entries[0].status).toBe('pending')
  })

  it('returns an empty chain without a viewed node or a run', () => {
    expect(buildNodeChain(null, { nodeId: 'a' }).entries).toEqual([])
    expect(buildNodeChain(lineRun(), null).entries).toEqual([])
  })
})
