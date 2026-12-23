import { describe, expect, it } from 'vitest'
import { filterMessagesForNode, nodeSessions } from '@/components/workflow/nodeChat'
import type { WorkflowRun } from '@/components/workflow/api'

describe('workflow node chat helpers', () => {
  it('lists the node\'s sessions in execution order, deduplicated', () => {
    // 一个节点在一次运行里只有一条节点会话：循环第 1 / 2 轮写的是同一个 id。
    const run = {
      nodes: [
        { nodeId: 'a', iteration: 1, execSeq: 0, sessionId: 's1', status: 'succeeded' },
        { nodeId: 'a', iteration: 0, execSeq: 0, sessionId: 's1', status: 'succeeded' },
        { nodeId: 'b', iteration: 0, execSeq: 0, sessionId: 'other', status: 'succeeded' },
      ],
    } as unknown as WorkflowRun
    expect(nodeSessions(run, 'a')).toEqual(['s1'])
    expect(nodeSessions(run, 'missing')).toEqual([])
    expect(nodeSessions(null, 'a')).toEqual([])
  })

  it('keeps a second session created by an automatic retry', () => {
    const run = {
      nodes: [
        { nodeId: 'a', iteration: 0, attempt: 0, execSeq: 0, sessionId: 's-main' },
        { nodeId: 'a', iteration: 0, attempt: 1, execSeq: 1, sessionId: 's-retry' },
        { nodeId: 'a', iteration: 1, attempt: 0, execSeq: 2, sessionId: 's-main' },
      ],
    } as unknown as WorkflowRun
    expect(nodeSessions(run, 'a')).toEqual(['s-main', 's-retry'])
  })

  it('filters messages to the selected node sessions', () => {
    const messages = [
      { id: 1, agentId: 'node-a' },
      { id: 2, agentId: 'node-b' },
      { id: 3, agentId: 'node-a' },
    ]
    expect(filterMessagesForNode(messages, ['node-a']).map((m) => m.id)).toEqual([1, 3])
    expect(filterMessagesForNode(messages, []).map((m) => m.id)).toEqual([])
  })

  it('keeps the run\'s confirm-card message in the node view', () => {
    // 确认卡是引擎写在运行会话里的一条无 speaker 的 assistant 消息；只按
    // speaker 过滤会把它滤掉，而总览是节点图全景（不渲染消息列表）——这张卡
    // 就哪儿都看不到，流程卡在「等你确认」。
    const messages = [
      { id: 1, agentId: 'node-a' },
      { id: 2, agentId: '', blocks: [{ name: 'WorkflowConfirm' }] },
      { id: 3, agentId: 'node-b' },
      { id: 4, agentId: '', blocks: [{ name: 'AskUserQuestion' }] },
    ]
    expect(filterMessagesForNode(messages, ['node-a']).map((m) => m.id)).toEqual([1, 2])
  })
})
