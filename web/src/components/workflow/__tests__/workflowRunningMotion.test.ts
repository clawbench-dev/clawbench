import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import RunStructure from '@/components/workflow/RunStructure.vue'

vi.mock('@vue-flow/core', () => ({
  Handle: { name: 'Handle', template: '<span class="stub-handle" />' },
  Position: { Left: 'left', Right: 'right', Bottom: 'bottom', Top: 'top' },
}))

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

function mountStructure(status: string) {
  return mount(RunStructure, {
    props: { run: runWith(status) },
  })
}

describe('workflow run structure row motion', () => {
  it('paints the running row with the shared surface class and the sheen band', () => {
    const wrapper = mountStructure('running')
    const row = wrapper.find('.wf-structure-row')
    expect(row.classes()).toContain('wf-running-surface')
    expect(row.find('.wf-running-sheen').exists()).toBe(true)
  })

  it('leaves other statuses motion-free', () => {
    for (const status of ['pending', 'succeeded', 'failed']) {
      const wrapper = mountStructure(status)
      const row = wrapper.find('.wf-structure-row')
      expect(row.classes(), status).not.toContain('wf-running-surface')
      expect(wrapper.find('.wf-running-sheen').exists(), status).toBe(false)
    }
  })

  it('breathes the row that is waiting for the user, without the running sheen', () => {
    for (const status of ['waiting_input']) {
      const wrapper = mountStructure(status)
      const row = wrapper.find('.wf-structure-row')
      expect(row.classes(), status).toContain('wf-waiting-surface')
      expect(row.classes(), status).not.toContain('wf-running-surface')
      expect(wrapper.find('.wf-running-sheen').exists(), status).toBe(false)
    }
  })
})

describe('workflow canvas node waiting motion', () => {
  // 只读快照页会把「打开的那条运行」的 nodeStatuses 挂到 data.runStatus 上；
  // 画布节点复用同一套等待闪烁（同一个全局类，不另写动画）。
  it('breathes the node whose run status is waiting for the user', async () => {
    const { default: WorkflowNode } = await import('@/components/workflow/WorkflowNode.vue')
    const mountNode = (runStatus: string) => mount(WorkflowNode, {
      props: {
        data: { id: 'a', type: 'agent', name: '执行', agentId: '', prompt: 'p', runStatus } as never,
      },
      global: { stubs: { Handle: true } },
    })
    for (const status of ['waiting_input']) {
      const node = mountNode(status)
      expect(node.find('.wf-node').classes(), status).toContain('wf-waiting-surface')
      expect(node.find('.wf-node').classes(), status).not.toContain('wf-running-surface')
    }
    const running = mountNode('running')
    expect(running.find('.wf-node').classes()).toContain('wf-running-surface')
    expect(running.find('.wf-node').classes()).not.toContain('wf-waiting-surface')
    const done = mountNode('succeeded')
    expect(done.find('.wf-node').classes()).not.toContain('wf-waiting-surface')
  })
})
