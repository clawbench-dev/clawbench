import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import WorkflowNode from '@/components/workflow/WorkflowNode.vue'
import RunGraph from '@/components/workflow/RunGraph.vue'

/**
 * 运行全景图（缩略流程图）节点只留「图标 + 节点名」：
 * 节点在 fitView 后缩得很小，多余元素（智能体名、状态文字/图标、锁、问号、错误角标）
 * 会让每个节点糊成一团。编辑画布的节点保持原样。
 */

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgent: () => ({ id: 'ag' }),
    getAgentBackend: () => 'claude',
    getAgentName: () => '代码评审',
    getAgentAvatar: () => '',
  }),
}))

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const nodeSfc = readWebFile('src/components/workflow/WorkflowNode.vue')
const runGraphSfc = readWebFile('src/components/workflow/RunGraph.vue')

const baseData = {
  id: 'a',
  type: 'agent' as const,
  name: '选题',
  agentId: 'ag',
  model: '',
  thinkingEffort: '',
  modeId: '',
  prompt: 'x',
  allowQuestion: true,
  scriptLanguage: 'shell' as const,
  script: '',
  maxRetries: 0,
  retryDelaySec: 2,
  timeoutSec: 1800,
  confirm: { enabled: true },
}

function mountNode(compact: boolean, status = 'failed') {
  return mount(WorkflowNode, {
    props: { data: { ...baseData, compact }, type: 'workflowNode', runStatus: status, errorText: status === 'failed' ? '炸了' : '' },
    global: { stubs: { Handle: true, AgentIcon: { template: '<i class="agent-icon-stub" />' } } },
  })
}

describe('run overview compact node', () => {
  it('drops everything but icon + name in compact mode', () => {
    const compact = mountNode(true)
    expect(compact.find('.wf-node').classes()).toContain('wf-node--compact')
    expect(compact.find('.wf-node-name').text()).toBe('选题')
    expect(compact.find('.wf-node-compact-icon').exists()).toBe(true)
    // 第二行（智能体名 / 状态文字 / 锁 / 问号）与错误角标都不渲染
    expect(compact.find('.wf-node-meta').exists()).toBe(false)
    expect(compact.find('.wf-node-status').exists()).toBe(false)
    expect(compact.find('.wf-node-agent').exists()).toBe(false)
    expect(compact.find('.wf-node-error').exists()).toBe(false)
    expect(compact.find('.wf-node-badge').exists()).toBe(false)
  })

  it('keeps the status colour class so state is still readable without text', () => {
    expect(mountNode(true, 'succeeded').find('.wf-node').classes()).toContain('is-succeeded')
    expect(mountNode(true, 'failed').find('.wf-node').classes()).toContain('is-failed')
    expect(mountNode(true, 'running').find('.wf-node').classes()).toContain('wf-running-surface')
    expect(mountNode(true, 'running').find('.wf-running-sheen').exists()).toBe(true)
  })

  it('leaves the editing canvas node untouched when compact is absent', () => {
    const full = mountNode(false)
    expect(full.find('.wf-node').classes()).not.toContain('wf-node--compact')
    expect(full.find('.wf-node-meta').exists()).toBe(true)
    expect(full.find('.wf-node-status').exists()).toBe(true)
    expect(full.find('.wf-node-error').exists()).toBe(true)
    expect(full.find('.wf-node-compact-icon').exists()).toBe(false)
  })

  it('turns compact on only in the run overview graph', () => {
    expect(runGraphSfc).toContain('compact: true')
    // 编辑画布（graphAdapter）不写 compact，两者外观由此分道。
    const adapter = readWebFile('src/components/workflow/graphAdapter.ts')
    expect(adapter).not.toContain('compact')
    expect(nodeSfc).toContain("'wf-node--compact': compact")
  })
})
