import { describe, expect, it } from 'vitest'
import { filterMessagesForNode, mergeNodeMessages, nodeExecutions, oldestDbMessageId } from '@/components/workflow/nodeChat'
import type { WorkflowRun } from '@/components/workflow/api'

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

  it("keeps this execution's confirm card in the node view", () => {
    // 确认卡是引擎写在运行会话里的一条无 speaker 的 assistant 消息；只按 speaker
    // 过滤会把它滤掉，而总览是节点图全景（不渲染消息列表）——这张卡就哪儿都看不到。
    const messages = [
      { id: 1, agentId: 's-a1' },
      { id: 2, agentId: '', blocks: [{ name: 'WorkflowConfirm', input: { runId: 'r1', nodeId: 'a', execId: 'e1' } }] },
      { id: 3, agentId: '', blocks: [{ name: 'WorkflowConfirm', input: { runId: 'r1', nodeId: 'a', execId: 'e2' } }] },
      { id: 4, agentId: '', blocks: [{ name: 'AskUserQuestion' }] },
    ]
    // 只看这次执行自己的卡（e1），别的轮次的卡（e2）不跟着出现。
    expect(
      filterMessagesForNode(messages, { sessionId: 's-a1', nodeId: 'a', execId: 'e1' }).map((m) => m.id),
    ).toEqual([1, 2])
  })

  it('falls back to node id for an old card without execId', () => {
    const messages = [
      { id: 1, agentId: 's-a1' },
      { id: 2, agentId: '', blocks: [{ name: 'WorkflowConfirm', input: { runId: 'r1', nodeId: 'a' } }] },
    ]
    expect(
      filterMessagesForNode(messages, { sessionId: 's-a1', nodeId: 'a', execId: 'e1' }).map((m) => m.id),
    ).toEqual([1, 2])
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
