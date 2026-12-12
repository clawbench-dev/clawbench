import { beforeEach, describe, expect, it } from 'vitest'
import { useAgents } from '@/composables/useAgents'
import { createNode } from '../graphAdapter'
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
