import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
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

describe('RunStructure row layout', () => {
  // 操作按钮只占标题行右侧，正文（输出 / 错误）是另一块 sibling，占满卡片宽度；
  // 否则右侧按钮列会把正文整列挤窄，右边空出一大片。
  function runWithOutput(status: string) {
    const run = runWith(status)
    run.nodes[0].output = '一段很长的节点输出文本'
    return run
  }

  it('keeps the actions in the head row and the output outside it', () => {
    const wrapper = mount(RunStructure, {
      props: { run: runWithOutput('succeeded'), active: false },
      global: { stubs: { RunGraph: true } },
    })
    const row = wrapper.find('.wf-structure-row')
    const head = row.find('.wf-structure-row-head')
    const main = row.find('.wf-structure-row-main')

    expect(head.exists()).toBe(true)
    expect(head.find('.wf-structure-row-actions').exists()).toBe(true)
    expect(head.find('[data-action="workflow-open-node"]').exists()).toBe(true)
    // 按钮与正文不在同一个横向 flex 行里：head 在前、main 在后，都是 row 的直接子块
    expect(head.element.nextElementSibling).toBe(main.element)
    expect(main.find('.wf-structure-row-actions').exists()).toBe(false)
    expect(main.find('.wf-structure-row-output').text()).toContain('一段很长的节点输出文本')
    // 行的方向是纵向堆叠，正文才能拿满宽度
    const rowRule = readFileSync(join(process.cwd(), 'src/components/workflow/RunStructure.vue'), 'utf8')
      .match(/\.wf-structure-row \{[\s\S]*?\}/)?.[0] ?? ''
    expect(rowRule).toContain('flex-direction: column')
  })

  // 卡片之间要留出呼吸感（10dp），卡片内的「进入会话 / 重跑」按钮要抬到
  // 28dp 高、12dp 字，不再是被挤扁的小碎块。
  it('gives the cards breathing room and the inline buttons a 28dp touch height', () => {
    const sfc = readFileSync(join(process.cwd(), 'src/components/workflow/RunStructure.vue'), 'utf8')
    const listRule = sfc.match(/\.wf-structure-list \{[\s\S]*?\}/)?.[0] ?? ''
    const smallBtnRule = sfc.match(/\.wf-structure-btn-small \{[\s\S]*?\}/)?.[0] ?? ''

    expect(listRule).toContain('gap: var(--space-5)')
    expect(smallBtnRule).toContain('min-height: calc(28 * var(--dp))')
    expect(smallBtnRule).toContain('font-size: var(--font-size-sm)')
    expect(smallBtnRule).toContain('padding: 0 var(--space-5)')
  })
})
