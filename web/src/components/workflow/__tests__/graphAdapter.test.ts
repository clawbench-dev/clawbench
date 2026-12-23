import { beforeEach, describe, expect, it } from 'vitest'
import { useAgents } from '@/composables/useAgents'
import { createNode, flowToGraph, normalizeEdgeData, normalizeNodeData } from '../graphAdapter'
import { buildTemplateGraph } from '../templates'

const { agents, defaultAgentId } = useAgents()

function setAgents(list: Array<{ id: string; name: string; disabled?: boolean }>, defaultId = '') {
  agents.value = list as never
  defaultAgentId.value = defaultId
}

beforeEach(() => {
  setAgents([])
})

describe('new agent nodes pick the default agent', () => {
  it('uses the default agent when one is configured', () => {
    setAgents([{ id: 'a1', name: 'A1' }, { id: 'a2', name: 'A2' }], 'a2')
    const node = createNode('agent')
    expect(node.agentId).toBe('a2')
  })

  it('falls back to the first usable agent when no default is set', () => {
    setAgents([{ id: 'a1', name: 'A1' }, { id: 'a2', name: 'A2' }])
    expect(createNode('agent').agentId).toBe('a1')
  })

  it('skips a disabled default agent instead of pinning it', () => {
    setAgents([{ id: 'a1', name: 'A1' }, { id: 'a2', name: 'A2', disabled: true }], 'a2')
    expect(createNode('agent').agentId).toBe('a1')
  })

  it('leaves the agent empty when the list has not loaded yet', () => {
    expect(createNode('agent').agentId).toBe('')
  })

  it('does not touch script nodes', () => {
    setAgents([{ id: 'a1', name: 'A1' }], 'a1')
    expect(createNode('script').agentId).toBeUndefined()
  })
})

describe('templates prefill the default agent', () => {
  it('every agent node in a template carries the default agent', () => {
    setAgents([{ id: 'a1', name: 'A1' }], 'a1')
    for (const id of ['makerReviewer', 'parallelReview', 'blank'] as const) {
      const graph = buildTemplateGraph(id)
      const agentNodes = graph.nodes.filter(n => n.type === 'agent')
      expect(agentNodes.length).toBeGreaterThan(0)
      for (const n of agentNodes) expect(n.agentId).toBe('a1')
    }
  })

  it('stays empty when there is no agent to pick', () => {
    const graph = buildTemplateGraph('blank')
    expect(graph.nodes[0].agentId).toBe('')
  })
})


describe('revision: condition prompt, auto approve, node overrides', () => {
  it('migrates legacy route conditions to an editable condition prompt', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 'a', to: 'b', when: 'success',
      condition: { type: 'route', values: ['需修改', '没问题'] },
      maxLoops: 3,
    } as never)
    expect(edge.condition).toEqual({ type: 'prompt', prompt: '需修改 或 没问题' })
  })

  it('keeps condition prompt text as typed', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 'a', to: 'b', when: 'success',
      condition: { type: 'prompt', prompt: '检查后发现需要修改时走这条' },
      maxLoops: 3,
    } as never)
    expect(edge.condition).toEqual({ type: 'prompt', prompt: '检查后发现需要修改时走这条' })
  })

  it('saves the workflow-level autoApprove flag into the graph', () => {
    const graph = flowToGraph([], [], true)
    expect(graph.autoApprove).toBe(true)
  })

  it('carries per-node thinking effort and mode overrides', () => {
    const node = normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤', thinkingEffort: 'high', modeId: 'plan' })
    expect(node.thinkingEffort).toBe('high')
    expect(node.modeId).toBe('plan')
  })

  it('entry templates use allowQuestion instead of the removed clarify switch', () => {
    for (const id of ['makerReviewer', 'parallelReview', 'blank'] as const) {
      const first = buildTemplateGraph(id).nodes[0]
      expect(first.allowQuestion).toBe(true)
      expect(first.clarify).toBeUndefined()
    }
  })
})

describe('condition prompt is only kept when the source is an agent', () => {
  it('drops the condition prompt on edges leaving a script node', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 's', to: 'a', when: 'success',
      condition: { type: 'prompt', prompt: '写得再详细也不生效' },
      maxLoops: 3,
    } as never, false)
    expect(edge.condition).toEqual({ type: 'none', prompt: '' })
  })

  it('drops a legacy route condition on an edge leaving a script node', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 's', to: 'a', when: 'success',
      condition: { type: 'route', values: ['需修改'] },
      maxLoops: 3,
    } as never, false)
    expect(edge.condition).toEqual({ type: 'none', prompt: '' })
  })

  it('keeps the prompt on edges leaving an agent node', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 'a', to: 'b', when: 'success',
      condition: { type: 'prompt', prompt: '需要修改时走这条' },
      maxLoops: 3,
    } as never, true)
    expect(edge.condition).toEqual({ type: 'prompt', prompt: '需要修改时走这条' })
  })

  it('graphToFlow positions by source node type', async () => {
    const { graphToFlow } = await import('../graphAdapter')
    const flow = graphToFlow({
      version: 1,
      nodes: [
        { id: 's', type: 'script', name: '脚本', x: 0, y: 0 },
        { id: 'a', type: 'agent', name: '步骤', agentId: 'a1', prompt: 'p', x: 0, y: 100 },
        { id: 'b', type: 'agent', name: '步骤2', agentId: 'a1', prompt: 'p', x: 0, y: 200 },
      ] as never,
      edges: [
        { id: 'e1', from: 's', to: 'a', when: 'success', condition: { type: 'prompt', prompt: '旧' }, maxLoops: 3 },
        { id: 'e2', from: 'a', to: 'b', when: 'success', condition: { type: 'prompt', prompt: '留' }, maxLoops: 3 },
      ],
    })
    const byId = new Map(flow.edges.map((e) => [e.id, e.data as { condition: { type: string; prompt: string } }]))
    expect(byId.get('e1')!.condition).toEqual({ type: 'none', prompt: '' })
    expect(byId.get('e2')!.condition).toEqual({ type: 'prompt', prompt: '留' })
  })
})
