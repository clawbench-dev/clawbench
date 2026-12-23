import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import RunStructure from '@/components/workflow/RunStructure.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function runWith(nodeStatus: string) {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    status: 'failed',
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
        status: nodeStatus,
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

function mountStructure(nodeStatus: string) {
  return mount(RunStructure, {
    props: { run: runWith(nodeStatus), active: false },
    global: { stubs: { RunGraph: true } },
  })
}

describe('RunStructure retry hint', () => {
  // 重跑的说明收进了按钮旁的问号里（气泡），不再在底部摊一行小字。
  it('carries the retry explanation in a question mark next to the button', () => {
    const wrapper = mountStructure('failed')
    const retry = wrapper.find('[data-action="workflow-retry-node"]')
    expect(retry.exists()).toBe(true)

    const help = wrapper.find('.wf-structure-retry .field-help')
    expect(help.exists()).toBe(true)
    expect(help.attributes('data-tip')).toBe('workflow.run.retryHint')
    // 旧的原生 title 与底部整行说明都删掉了
    expect(retry.attributes('title')).toBeUndefined()
    expect(wrapper.find('.wf-structure-hint').exists()).toBe(false)
    expect(wrapper.findAll('p').map((p) => p.text())).not.toContain('workflow.run.retryHint')
  })

  // 不能重跑的行（还在排队 / 正在跑）不出现按钮，也就没有问号。
  it('shows neither the button nor the question mark on a row that cannot retry', () => {
    const wrapper = mountStructure('pending')
    expect(wrapper.find('[data-action="workflow-retry-node"]').exists()).toBe(false)
    expect(wrapper.find('.field-help').exists()).toBe(false)
  })
})

describe('RunStructure progress', () => {
  // 进度条删掉了：运行中它只是个与真实进度无关的滑动块，旁边已有计数与分解文案。
  it('keeps the numeric count but draws no progress bar', () => {
    const wrapper = mountStructure('running')
    expect(wrapper.find('.wf-progress-text').text()).toBe('0/1')
    expect(wrapper.find('.wf-progress-bar').exists()).toBe(false)
    expect(wrapper.find('.wf-progress-fill').exists()).toBe(false)
  })
})
