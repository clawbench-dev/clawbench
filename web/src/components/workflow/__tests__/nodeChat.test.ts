import { describe, expect, it } from 'vitest'
import { filterMessagesForNode, nodeRounds } from '@/components/workflow/nodeChat'
import type { WorkflowRun } from '@/components/workflow/api'

describe('workflow node chat helpers', () => {
  it('lists node rounds sorted by iteration and picks the latest exec per round', () => {
    const run = {
      nodes: [
        { nodeId: 'a', iteration: 1, execSeq: 0, sessionId: 's2-old', status: 'failed' },
        { nodeId: 'a', iteration: 0, execSeq: 0, sessionId: 's1', status: 'succeeded' },
        { nodeId: 'a', iteration: 1, execSeq: 2, sessionId: 's2', status: 'succeeded' },
        { nodeId: 'b', iteration: 0, execSeq: 0, sessionId: 'other', status: 'succeeded' },
      ],
    } as unknown as WorkflowRun
    expect(nodeRounds(run, 'a')).toEqual([
      { iteration: 0, sessionId: 's1', status: 'succeeded' },
      { iteration: 1, sessionId: 's2', status: 'succeeded' },
    ])
    expect(nodeRounds(run, 'missing')).toEqual([])
    expect(nodeRounds(null, 'a')).toEqual([])
  })

  it('filters messages to the selected node session speaker', () => {
    const messages = [
      { id: 1, agentId: 'node-a' },
      { id: 2, agentId: 'node-b' },
      { id: 3, agentId: 'node-a' },
    ]
    expect(filterMessagesForNode(messages, 'node-a').map((m) => m.id)).toEqual([1, 3])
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
    expect(filterMessagesForNode(messages, 'node-a').map((m) => m.id)).toEqual([1, 2])
  })
})
