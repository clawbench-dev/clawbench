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
    const node = createNode()
    expect(node.agentId).toBe('a2')
  })

  it('falls back to the first usable agent when no default is set', () => {
    setAgents([{ id: 'a1', name: 'A1' }, { id: 'a2', name: 'A2' }])
    expect(createNode().agentId).toBe('a1')
  })

  it('skips a disabled default agent instead of pinning it', () => {
    setAgents([{ id: 'a1', name: 'A1' }, { id: 'a2', name: 'A2', disabled: true }], 'a2')
    expect(createNode().agentId).toBe('a1')
  })

  it('leaves the agent empty when the list has not loaded yet', () => {
    expect(createNode().agentId).toBe('')
  })

  it('always creates an agent node (script nodes are gone)', () => {
    setAgents([{ id: 'a1', name: 'A1' }], 'a1')
    expect(createNode().type).toBe('agent')
    expect(createNode().prompt).toBeTruthy()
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
  it('keeps condition prompt text as typed', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 'a', to: 'b', when: 'success',
      condition: { type: 'prompt', prompt: '检查后发现需要修改时走这条' },
      maxLoops: 3,
    } as never)
    expect(edge.condition).toEqual({ type: 'prompt', prompt: '检查后发现需要修改时走这条' })
  })

  it('saves the workflow-level settings (autoApprove and the four flow limits) into the graph', () => {
    const graph = flowToGraph([], [], {
      autoApprove: true, runTimeoutMin: 240, concurrency: 5, defaultTimeoutSec: 900, defaultMaxLoops: 7,
    })
    expect(graph.autoApprove).toBe(true)
    expect(graph.runTimeoutMin).toBe(240)
    expect(graph.concurrency).toBe(5)
    expect(graph.defaultTimeoutSec).toBe(900)
    expect(graph.defaultMaxLoops).toBe(7)
  })

  it('leaves blank flow settings out of the saved graph (follow the global defaults)', () => {
    const graph = flowToGraph([], [], {})
    expect(graph.autoApprove).toBeUndefined()
    expect(graph.runTimeoutMin).toBeUndefined()
    expect(graph.concurrency).toBeUndefined()
    expect(graph.defaultTimeoutSec).toBeUndefined()
    expect(graph.defaultMaxLoops).toBeUndefined()
  })

  it('new nodes and edges follow the flow defaults until a value is filled in', () => {
    setAgents([{ id: 'a1', name: 'A1' }], 'a1')
    expect(createNode().timeoutSec).toBe(0)
    expect(normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤' }).timeoutSec).toBe(0)
    expect(normalizeEdgeData({ id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } }).maxLoops).toBe(0)
  })

  it('carries per-node thinking effort and mode overrides', () => {
    const node = normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤', thinkingEffort: 'high', modeId: 'plan' })
    expect(node.thinkingEffort).toBe('high')
    expect(node.modeId).toBe('plan')
  })

  it('templates turn allowQuestion on for the clarify step and off for the rest', () => {
    for (const id of ['makerReviewer', 'parallelReview', 'blank'] as const) {
      const nodes = buildTemplateGraph(id).nodes
      expect(nodes[0].allowQuestion).toBe(true)
      expect((nodes[0] as Record<string, unknown>).clarify).toBeUndefined()
      for (const n of nodes.slice(1)) {
        expect(n.allowQuestion).toBe(false)
      }
    }
  })

  it('defaults confirmBeforeHandoff to false when the server omits it', () => {
    expect(normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤' }).confirmBeforeHandoff).toBe(false)
    expect(normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤', confirmBeforeHandoff: true }).confirmBeforeHandoff).toBe(true)
    expect(createNode().confirmBeforeHandoff).toBe(false)
  })

  it('defaults allowQuestion to true when the server omits it', () => {
    expect(normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤' }).allowQuestion).toBe(true)
    expect(normalizeNodeData({ id: 'n1', type: 'agent', name: '步骤', allowQuestion: false }).allowQuestion).toBe(false)
    expect(createNode().allowQuestion).toBe(true)
  })
})

describe('condition prompt normalization', () => {
  it('keeps the prompt on edges leaving an agent node', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 'a', to: 'b', when: 'success',
      condition: { type: 'prompt', prompt: '需要修改时走这条' },
      maxLoops: 3,
    } as never)
    expect(edge.condition).toEqual({ type: 'prompt', prompt: '需要修改时走这条' })
  })

  it('drops a prompt when the condition type is not prompt', () => {
    const edge = normalizeEdgeData({
      id: 'e1', from: 'a', to: 'b', when: 'success',
      condition: { type: 'none', prompt: '旧' },
      maxLoops: 3,
    } as never)
    expect(edge.condition).toEqual({ type: 'none', prompt: '' })
  })

  it('graphToFlow keeps condition prompts on all edges', async () => {
    const { graphToFlow } = await import('../graphAdapter')
    const flow = graphToFlow({
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '步骤', agentId: 'a1', prompt: 'p', x: 0, y: 100 },
        { id: 'b', type: 'agent', name: '步骤2', agentId: 'a1', prompt: 'p', x: 0, y: 200 },
      ] as never,
      edges: [
        { id: 'e2', from: 'a', to: 'b', when: 'success', condition: { type: 'prompt', prompt: '留' }, maxLoops: 3 },
      ],
    })
    const byId = new Map(flow.edges.map((e) => [e.id, e.data as { condition: { type: string; prompt: string } }]))
    expect(byId.get('e2')!.condition).toEqual({ type: 'prompt', prompt: '留' })
  })
})

describe('runStatus is a snapshot-only paint mark, never part of the saved graph', () => {
  it('strips runStatus when converting flow nodes back to the server graph', () => {
    const graph = flowToGraph(
      [
        {
          id: 'a',
          type: 'workflowNode',
          position: { x: 0, y: 0 },
          data: { id: 'a', type: 'agent', name: '步骤', agentId: 'ag', prompt: 'p', runStatus: 'paused' },
        },
      ] as never,
      [],
    )
    expect((graph.nodes[0] as unknown as Record<string, unknown>).runStatus).toBeUndefined()
    // 其余节点字段照旧保留
    expect(graph.nodes[0].id).toBe('a')
    expect(graph.nodes[0].prompt).toBe('p')
  })
})
