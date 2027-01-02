import { describe, expect, it } from 'vitest'
import {
  EMPTY_NODE_FOLLOW,
  advanceNodeFollow,
  filterMessagesForNode,
  mergeNodeMessages,
  nextHandoffExecution,
  nodeExecutionView,
  nodeExecutions,
  oldestDbMessageId,
  viewedExecOfRun,
} from '@/components/workflow/nodeChat'
import type { WorkflowRun } from '@/components/workflow/api'

describe('advanceNodeFollow (the follow state machine the panel drives)', () => {
  /** a(起草) → b(评审) → c(定稿) */
  function run(status: string, nodes: unknown[]) {
    return {
      status,
      graph: {
        nodes: [
          { id: 'a', name: '起草' },
          { id: 'b', name: '评审' },
          { id: 'c', name: '定稿' },
        ],
        edges: [
          { id: 'e1', from: 'a', to: 'b' },
          { id: 'e2', from: 'b', to: 'c' },
        ],
      },
      nodes,
    } as unknown as WorkflowRun
  }
  const exec = (id: string, nodeId: string, status: string, sessionId: string) => ({
    id, nodeId, nodeName: nodeId, execSeq: 0, status, sessionId,
  })
  const viewedA = { nodeId: 'a', name: '起草', execId: 'x1', sessionId: 's-a' }

  it('jumps to the next step when the viewed execution goes running → succeeded', () => {
    const running = run('running', [exec('x1', 'a', 'running', 's-a')])
    const first = advanceNodeFollow(running, viewedA, EMPTY_NODE_FOLLOW)
    expect(first.next).toBeNull()
    expect(first.state).toEqual({ armedExecId: '', lastStatus: 'running' })

    // 交接走了：a 成功，b 有了自己的执行记录。
    const next = run('running', [
      exec('x1', 'a', 'succeeded', 's-a'),
      exec('x2', 'b', 'running', 's-b'),
    ])
    const second = advanceNodeFollow(next, viewedA, first.state)
    expect(second.next).toEqual({ nodeId: 'b', name: 'b', execId: 'x2', sessionId: 's-b' })
    expect(second.state).toEqual({ armedExecId: '', lastStatus: 'running' })
  })

  it('waits for the next step to start, then jumps on a later refresh', () => {
    const succeeded = run('running', [exec('x1', 'a', 'succeeded', 's-a')])
    const first = advanceNodeFollow(succeeded, viewedA, { armedExecId: '', lastStatus: 'running' })
    // 下一步还没开跑：留在原地，记住这次执行还在等。
    expect(first.next).toBeNull()
    expect(first.state.armedExecId).toBe('x1')

    const started = run('running', [
      exec('x1', 'a', 'succeeded', 's-a'),
      exec('x2', 'b', 'running', 's-b'),
    ])
    const second = advanceNodeFollow(started, viewedA, first.state)
    expect(second.next?.execId).toBe('x2')
    expect(second.state.armedExecId).toBe('')
  })

  it('follows through several already-finished steps in one refresh', () => {
    const r = run('running', [
      exec('x1', 'a', 'succeeded', 's-a'),
      exec('x2', 'b', 'succeeded', 's-b'),
      exec('x3', 'c', 'running', 's-c'),
    ])
    const res = advanceNodeFollow(r, viewedA, { armedExecId: '', lastStatus: 'running' })
    expect(res.next?.execId).toBe('x3')
    expect(res.next?.nodeId).toBe('c')
  })

  it('stops at a terminal step without leaving a stale armed id', () => {
    const r = run('succeeded', [
      exec('x1', 'a', 'succeeded', 's-a'),
      exec('x2', 'b', 'succeeded', 's-b'),
    ])
    const res = advanceNodeFollow(r, viewedA, { armedExecId: '', lastStatus: 'running' })
    expect(res.next?.nodeId).toBe('b')
    expect(res.state.armedExecId).toBe('')
  })

  it('does not drag the user away when looking back at a finished step', () => {
    const done = run('succeeded', [
      exec('x1', 'a', 'succeeded', 's-a'),
      exec('x2', 'b', 'succeeded', 's-b'),
    ])
    // 点进来已经是成功（起点为空、运行也结束了）：不跟随。
    expect(advanceNodeFollow(done, viewedA, EMPTY_NODE_FOLLOW).next).toBeNull()
    // 手动点一个已完成的节点：上次状态也是成功 → 不跟随。
    expect(advanceNodeFollow(done, viewedA, { armedExecId: '', lastStatus: 'succeeded' }).next).toBeNull()
  })

  it('follows when the detail arrives late but the run is still going', () => {
    const r = run('running', [
      exec('x1', 'a', 'succeeded', 's-a'),
      exec('x2', 'b', 'running', 's-b'),
    ])
    // 点进正在跑的节点，详情晚到、第一次拿到就已是成功 → 仍应跟。
    const res = advanceNodeFollow(r, viewedA, EMPTY_NODE_FOLLOW)
    expect(res.next?.execId).toBe('x2')
  })

  it('does not follow a failed step (the user wants to read the error)', () => {
    const r = run('running', [
      exec('x1', 'a', 'failed', 's-a'),
      exec('x2', 'b', 'running', 's-b'),
    ])
    const res = advanceNodeFollow(r, viewedA, { armedExecId: '', lastStatus: 'running' })
    expect(res.next).toBeNull()
    expect(res.state.armedExecId).toBe('')
  })

  it('clears the follow state when the run detail or the viewed node is gone', () => {
    expect(advanceNodeFollow(null, viewedA, { armedExecId: 'x1', lastStatus: 'succeeded' }))
      .toEqual({ next: null, state: EMPTY_NODE_FOLLOW })
    expect(advanceNodeFollow(run('running', []), null, { armedExecId: 'x1', lastStatus: 'succeeded' }))
      .toEqual({ next: null, state: EMPTY_NODE_FOLLOW })
  })
})

describe('viewedExecOfRun', () => {
  const run = {
    nodes: [
      { id: 'x1', nodeId: 'a', nodeName: '起草', execSeq: 0, status: 'succeeded', sessionId: 's-a' },
      { id: 'x2', nodeId: 'a', nodeName: '起草', execSeq: 1, status: 'running', sessionId: 's-a2' },
    ],
  } as unknown as WorkflowRun

  it('returns the execution named by execId with an execId field (not the raw run node)', () => {
    const hit = viewedExecOfRun(run, { nodeId: 'a', execId: 'x1' })
    expect(hit?.execId).toBe('x1')
    expect(hit?.status).toBe('succeeded')
  })

  it('falls back to the latest execution of that node when execId is missing', () => {
    expect(viewedExecOfRun(run, { nodeId: 'a' })?.execId).toBe('x2')
  })
})

describe('nextHandoffExecution (node view auto-follow)', () => {
  const run = {
    graph: {
      nodes: [
        { id: 'a', name: '起草' },
        { id: 'b', name: '评审' },
        { id: 'c', name: '定稿' },
      ],
      edges: [
        { id: 'e1', from: 'a', to: 'b' },
        { id: 'e2', from: 'b', to: 'c' },
      ],
    },
    nodes: [
      { id: 'x1', nodeId: 'a', nodeName: '起草', execSeq: 0, status: 'succeeded', sessionId: 's-a' },
      { id: 'x2', nodeId: 'b', nodeName: '评审', execSeq: 0, status: 'running', sessionId: 's-b' },
    ],
  } as unknown as WorkflowRun

  it('jumps to the next step once it has an execution of its own', () => {
    expect(nextHandoffExecution(run, 'a', 'x1')).toEqual({
      execId: 'x2', sessionId: 's-b', nodeId: 'b', name: '评审',
    })
  })

  it('stays put while the next step has not started yet', () => {
    expect(nextHandoffExecution(run, 'b', 'x2')).toBeNull()
  })

  it('a terminal node has nowhere to go', () => {
    const withC = {
      ...run,
      nodes: [
        ...(run.nodes ?? []),
        { id: 'x3', nodeId: 'c', nodeName: '定稿', execSeq: 0, status: 'succeeded', sessionId: 's-c' },
      ],
    } as unknown as WorkflowRun
    expect(nextHandoffExecution(withC, 'c', 'x3')).toBeNull()
  })

  it('an unknown execution or missing run returns null', () => {
    expect(nextHandoffExecution(run, 'a', 'nope')).toBeNull()
    expect(nextHandoffExecution(null, 'a', 'x1')).toBeNull()
  })

  it('picks the earliest branch when two parallel targets both have records', () => {
    const parallel = {
      graph: {
        nodes: [{ id: 'a', name: '起草' }, { id: 'b', name: '甲' }, { id: 'c', name: '乙' }],
        edges: [
          { id: 'e1', from: 'a', to: 'b' },
          { id: 'e2', from: 'a', to: 'c' },
        ],
      },
      nodes: [
        { id: 'x1', nodeId: 'a', nodeName: '起草', execSeq: 0, status: 'succeeded', sessionId: 's-a' },
        { id: 'x2', nodeId: 'b', nodeName: '甲', execSeq: 0, status: 'running', sessionId: 's-b' },
        { id: 'x3', nodeId: 'c', nodeName: '乙', execSeq: 0, status: 'running', sessionId: 's-c' },
      ],
    } as unknown as WorkflowRun
    expect(nextHandoffExecution(parallel, 'a', 'x1')?.execId).toBe('x2')
  })

  it('waits for the target record while its session id is not written back yet', () => {
    const pending = {
      ...run,
      nodes: [
        { id: 'x1', nodeId: 'a', nodeName: '起草', execSeq: 0, status: 'succeeded', sessionId: 's-a' },
        { id: 'x2', nodeId: 'b', nodeName: '评审', execSeq: 0, status: 'running', sessionId: '' },
        { id: 'x3', nodeId: 'b', nodeName: '评审', execSeq: 1, status: 'pending', sessionId: 's-b2' },
      ],
    } as unknown as WorkflowRun
    // 不能越过还没写回会话的那条去选后面那条（环路里会选错轮次）。
    expect(nextHandoffExecution(pending, 'a', 'x1')).toBeNull()
  })

  it('a self loop follows the node’s own next round', () => {
    const self = {
      graph: {
        nodes: [{ id: 'a', name: '打磨' }],
        edges: [{ id: 'e1', from: 'a', to: 'a' }],
      },
      nodes: [
        { id: 'x1', nodeId: 'a', nodeName: '打磨', execSeq: 0, status: 'succeeded', sessionId: 's-a1' },
        { id: 'x2', nodeId: 'a', nodeName: '打磨', execSeq: 1, status: 'running', sessionId: 's-a2' },
      ],
    } as unknown as WorkflowRun
    expect(nextHandoffExecution(self, 'a', 'x1')?.execId).toBe('x2')
    expect(nextHandoffExecution(self, 'a', 'x2')).toBeNull()
  })

  it('follows a loop back edge to the upstream node’s new round', () => {
    const loop = {
      graph: {
        nodes: [{ id: 'a', name: '起草' }, { id: 'b', name: '评审' }],
        edges: [
          { id: 'e1', from: 'a', to: 'b' },
          { id: 'e2', from: 'b', to: 'a' },
        ],
      },
      nodes: [
        { id: 'x1', nodeId: 'a', nodeName: '起草', execSeq: 0, status: 'succeeded', sessionId: 's-a1' },
        { id: 'x2', nodeId: 'b', nodeName: '评审', execSeq: 0, status: 'succeeded', sessionId: 's-b1' },
        // 回边回到 a 的新一轮执行，排在 b 之后。
        { id: 'x3', nodeId: 'a', nodeName: '起草', execSeq: 0, status: 'running', sessionId: 's-a2' },
      ],
    } as unknown as WorkflowRun
    // 评审 → 起草 是出边，新一轮执行已经开跑：跟过去是符合预期的（就是交接到的下一步）。
    expect(nextHandoffExecution(loop, 'b', 'x2')?.execId).toBe('x3')
    // 但往回看第一轮的起草时，它的下一步是评审（排在后面的那条），不会被旧记录抢。
    expect(nextHandoffExecution(loop, 'a', 'x1')?.execId).toBe('x2')
  })
})

describe('workflow node executions', () => {
  // 一次执行一条节点会话：同一节点跑两遍是两条记录、两条会话，按实际发生的先后列出。
  it("lists a node's executions in the order they happened", () => {
    const run = {
      nodes: [
        { id: 'e1', nodeId: 'a', iteration: 0, execSeq: 0, attempt: 0, sessionId: 's-a1', status: 'succeeded' },
        { id: 'e2', nodeId: 'a', iteration: 1, execSeq: 0, attempt: 0, sessionId: 's-a2', status: 'succeeded' },
        { id: 'e3', nodeId: 'b', iteration: 0, execSeq: 0, attempt: 0, sessionId: 's-b1', status: 'succeeded' },
      ],
    } as unknown as WorkflowRun
    expect(nodeExecutions(run, 'a').map((e) => e.execId)).toEqual(['e1', 'e2'])
    expect(nodeExecutions(run, 'a').map((e) => e.sessionId)).toEqual(['s-a1', 's-a2'])
    expect(nodeExecutions(run, 'missing')).toEqual([])
    expect(nodeExecutions(null, 'a')).toEqual([])
  })
})

describe('nodeExecutionView (display normalisation for the execution cards)', () => {
  const exec = (over: Record<string, unknown>) => ({
    execId: 'e1', nodeId: 'a', sessionId: 's1', status: 'succeeded', iteration: 0, execSeq: 0,
    output: '', error: '', startedAt: '', finishedAt: '', ...over,
  }) as never

  it('turns a paused row of a cancelled run into cancelled and drops its error', () => {
    const run = { status: 'cancelled' } as never
    const v = nodeExecutionView(run, exec({ status: 'paused', error: 'cancelled' }))
    expect(v.status).toBe('cancelled')
    expect(v.error).toBe('')
    // 运行不是已取消时原样保留
    const v2 = nodeExecutionView({ status: 'paused' } as never, exec({ status: 'paused', error: 'timeout' }))
    expect(v2.status).toBe('paused')
    expect(v2.error).toBe('timeout')
  })

  it('numbers attempts only when the same iteration ran more than once', () => {
    const run = { status: 'running' } as never
    const siblings = [
      exec({ execId: 'e1', iteration: 0 }),
      exec({ execId: 'e2', iteration: 0, execSeq: 1 }),
      exec({ execId: 'e3', iteration: 1 }),
    ]
    expect(nodeExecutionView(run, siblings[0], siblings)).toMatchObject({ round: 1, attempt: 1 })
    expect(nodeExecutionView(run, siblings[1], siblings)).toMatchObject({ round: 1, attempt: 2 })
    expect(nodeExecutionView(run, siblings[2], siblings)).toMatchObject({ round: 2, attempt: null })
    // 没有 siblings（默认）时不判同轮多次
    expect(nodeExecutionView(run, siblings[0])).toMatchObject({ round: 1, attempt: null })
  })
})

describe('workflow node chat message filter', () => {
  it('shows only that execution’s own conversation', () => {
    const messages = [
      { id: 1, agentId: 's-a1' },
      { id: 2, agentId: 's-a2' },
      { id: 3, agentId: 's-b1' },
    ]
    expect(filterMessagesForNode(messages, { sessionId: 's-a1', nodeId: 'a', execId: 'e1' }).map((m) => m.id)).toEqual([1])
    expect(filterMessagesForNode(messages, { sessionId: '', nodeId: 'a' }).map((m) => m.id)).toEqual([])
  })


  it('filters by the session the row was written to (aggregate query)', () => {
    // 一次执行一条会话之后，聚合接口给每条消息盖上了它自己那条会话的 id。
    const messages = [
      { id: 1, sessionId: 's-a1' },
      { id: 2, sessionId: 's-a2' },
      { id: 3, sessionId: 'run-session' },
    ]
    expect(filterMessagesForNode(messages, { sessionId: 's-a1', nodeId: 'a', execId: 'e1' }).map((m) => m.id))
      .toEqual([1])
  })

  it('keeps only messages of this execution session (no confirm-card fallback any more)', () => {
    // 交接卡是 AI 写在它那条回复里的 card 块，随消息属于这次执行；旧的
    // WorkflowConfirm 确认卡已删除，不再有跨会话的卡片过滤。
    const messages = [
      { id: 1, agentId: 's-a1' },
      { id: 2, agentId: '', sessionId: 's-other' },
      { id: 3, agentId: 's-a1' },
    ]
    expect(
      filterMessagesForNode(messages, { sessionId: 's-a1', nodeId: 'a', execId: 'e1' }).map((m) => m.id),
    ).toEqual([1, 3])
  })
})

describe('node view history merge (its own session, not the whole run)', () => {
  it('merges the node session history with live/aggregate messages, aggregate wins on same id', () => {
    const history = [
      { id: 10, role: 'user', content: '提示词' },
      { id: 11, role: 'assistant', content: '旧回复' },
    ]
    const live = [
      { id: 11, role: 'assistant', content: '流式更新后的回复' },
      { id: 12, role: 'assistant', content: '确认卡' },
    ]
    const merged = mergeNodeMessages(history, live)
    expect(merged.map((m) => m.id)).toEqual([10, 11, 12])
    expect(merged[1].content).toBe('流式更新后的回复')
  })

  it('oldestDbMessageId ignores transient string ids', () => {
    expect(oldestDbMessageId([{ id: 'pending-1' }, { id: 5 }, { id: 9 }])).toBe(5)
    expect(oldestDbMessageId([{ id: 'pending-1' }])).toBeNull()
  })
})
