import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunFooter from '@/components/workflow/WorkflowRunFooter.vue'

// 只替换 useI18n；createI18n 等仍用真实实现——@/i18n 模块初始化要用它。
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const { mockPauseRun, mockResumeRun, mockCancelRun } = vi.hoisted(() => ({
  mockPauseRun: vi.fn(),
  mockResumeRun: vi.fn(),
  mockCancelRun: vi.fn(),
}))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    pauseRun: mockPauseRun,
    resumeRun: mockResumeRun,
    cancelRun: mockCancelRun,
  }
})

function mountFooter(props: Record<string, unknown>) {
  return mount(WorkflowRunFooter, {
    props: { run: null, ...props },
  })
}

const runningRun = { id: 'run-1', sessionId: 's1', status: 'running', totalNodes: 2, doneNodes: 0, skippedNodes: 0, nodes: [] }

describe('WorkflowRunFooter', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockPauseRun.mockResolvedValue(undefined)
    mockResumeRun.mockResolvedValue(undefined)
    mockCancelRun.mockResolvedValue(undefined)
  })

  it('keeps a pause button while running and calls pauseRun, then asks the host to refresh', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const btn = wrapper.find('[data-action="workflow-run-pause"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockPauseRun).toHaveBeenCalledWith('run-1')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })

  it('shows a continue button when paused and calls resumeRun, then asks the host to refresh', async () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'paused' } })
    const btn = wrapper.find('[data-action="workflow-run-resume"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockResumeRun).toHaveBeenCalledWith('run-1')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })

  it('offers cancel while a run is still active and calls cancelRun', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const btn = wrapper.find('[data-action="workflow-run-cancel"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockCancelRun).toHaveBeenCalledWith('run-1')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })

  it('has no actions and no conclusion sentence once the run is terminal', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'succeeded', doneNodes: 2 } })
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    // 结论句只在顶部吸顶条说一次，底部不再重复。
    expect(wrapper.find('.wf-run-footer-text').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the waiting hint for an input-blocked run and the node-scoped wording on a node view', () => {
    const run = { ...runningRun, status: 'waiting_input', currentNode: '步骤一' }
    const overview = mountFooter({ run })
    expect(overview.find('.wf-run-footer-text').text()).toBe('workflow.run.waitingInputOverview')
    overview.unmount()

    const nodeView = mountFooter({ run, nodeChat: { nodeId: 'n1', name: '步骤一', sessionIds: ['ns1'] } })
    expect(nodeView.find('.wf-run-footer-text').text()).toBe('workflow.run.waitingInputAt')
    nodeView.unmount()
  })

  it('offers the session-list pill wired to open-session-list', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const btn = wrapper.find('[data-action="open-session-list"]')
    expect(btn.exists()).toBe(true)
    expect(btn.classes()).toContain('fbtn')
    await btn.trigger('click')
    expect(wrapper.emitted('open-session-list')).toHaveLength(1)
    wrapper.unmount()
  })
})
