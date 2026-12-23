import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import RunStructure from '@/components/workflow/RunStructure.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function runWith(status: string) {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    status,
    trigger: 'manual',
    input: '',
    doneNodes: 0,
    totalNodes: 1,
    skippedNodes: 0,
    graph: {
      version: 1,
      nodes: [{ id: 'a', type: 'agent', name: '执行', agentId: 'ag', prompt: 'x' }],
      edges: [],
    },
    nodes: [
      {
        nodeId: 'a',
        nodeName: '执行',
        agentId: 'ag',
        status,
        iteration: 0,
        attempt: 0,
        durationMs: 0,
        output: '',
        error: '',
        sessionId: 's1',
        execSeq: 0,
      },
    ],
  }
}

function mountStructure(status: string, active: boolean) {
  return mount(RunStructure, {
    props: { run: runWith(status), active },
    global: { stubs: { RunGraph: true } },
  })
}

describe('workflow run structure row motion', () => {
  it('paints the running row with the shared surface class and the sheen band', () => {
    const wrapper = mountStructure('running', true)
    const row = wrapper.find('.wf-structure-row')
    expect(row.classes()).toContain('wf-running-surface')
    expect(row.find('.wf-running-sheen').exists()).toBe(true)
  })

  it('leaves other statuses motion-free', () => {
    for (const status of ['pending', 'succeeded', 'failed']) {
      const wrapper = mountStructure(status, false)
      const row = wrapper.find('.wf-structure-row')
      expect(row.classes(), status).not.toContain('wf-running-surface')
      expect(wrapper.find('.wf-running-sheen').exists(), status).toBe(false)
    }
  })
})
