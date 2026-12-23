import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import WorkflowAvatarStack from '../WorkflowAvatarStack.vue'
import { agentsOfRunGraph } from '../runAgents'

vi.mock('@/components/common/AgentIcon.vue', () => ({
  default: { name: 'AgentIcon', props: ['backend', 'name', 'avatar', 'size'], template: '<span class="agent-icon-stub" />' },
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgent: (id: string) => (id.startsWith('a') ? { id } : undefined),
    getAgentBackend: () => 'cli',
    getAgentName: (id: string) => `Name ${id}`,
  }),
  getAgentAvatar: () => '',
}))

describe('WorkflowAvatarStack', () => {
  it('renders one disc per agent id, capped at 4, after the workflow glyph badge', () => {
    const w = mount(WorkflowAvatarStack, { props: { agentIds: ['a1', 'a2', 'a3'] } })
    expect(w.find('.wf-stack-badge').exists()).toBe(true)
    expect(w.findAll('.avatar-disc')).toHaveLength(3)
    // The tooltip lists the resolved agent names (unknown ids fall back to the id).
    const w2 = mount(WorkflowAvatarStack, { props: { agentIds: ['a1', 'zzz'] } })
    expect(w2.find('.wf-avatar-stack').attributes('title')).toBe('Name a1, zzz')
  })

  it('caps the stack at 4 discs and summarises the rest as +N', () => {
    const w = mount(WorkflowAvatarStack, { props: { agentIds: ['a1', 'a2', 'a3', 'a4', 'a5', 'a6'] } })
    expect(w.findAll('.avatar-disc')).toHaveLength(4)
    expect(w.find('.avatar-more').text()).toBe('+2')
  })

  it('renders nothing without agents (no empty badge)', () => {
    const w = mount(WorkflowAvatarStack, { props: { agentIds: [] } })
    expect(w.find('.wf-avatar-stack').exists()).toBe(false)
  })
})

describe('agentsOfRunGraph', () => {
  it('collects distinct agent ids of agent nodes in node order', () => {
    expect(agentsOfRunGraph({
      nodes: [
        { type: 'agent', agentId: 'a1' },
        { type: 'script' },
        { type: 'agent', agentId: 'a2' },
        { type: 'agent', agentId: 'a1' },
        { type: 'agent', agentId: '' },
      ],
    })).toEqual(['a1', 'a2'])
  })

  it('returns an empty list for a missing graph', () => {
    expect(agentsOfRunGraph(null)).toEqual([])
    expect(agentsOfRunGraph({})).toEqual([])
  })
})
