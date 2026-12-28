import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunStartCard from '@/components/workflow/WorkflowRunStartCard.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const { mockStartPendingRun } = vi.hoisted(() => ({ mockStartPendingRun: vi.fn() }))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return { ...actual, startPendingRun: mockStartPendingRun }
})

const pendingRun = {
  id: 'run-1',
  workflowId: 'wf-1',
  sessionId: 's1',
  status: 'pending',
  input: '',
  totalNodes: 2,
  doneNodes: 0,
  skippedNodes: 0,
  nodes: [],
  graph: { version: 1, nodes: [], edges: [] },
}

describe('WorkflowRunStartCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockStartPendingRun.mockResolvedValue(undefined)
  })

  it('posts the typed text as the run input and asks the host to refresh', async () => {
    const wrapper = mount(WorkflowRunStartCard, { props: { run: pendingRun } })
    await wrapper.find('[data-role="workflow-start-input"]').setValue('  把周报整理成一页要点  ')
    await wrapper.find('[data-action="workflow-run-start"]').trigger('click')
    await flushPromises()
    expect(mockStartPendingRun).toHaveBeenCalledWith('run-1', '把周报整理成一页要点')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })

  it('starts with an empty input from the secondary action', async () => {
    const wrapper = mount(WorkflowRunStartCard, { props: { run: pendingRun } })
    await wrapper.find('[data-action="workflow-run-start-empty"]').trigger('click')
    await flushPromises()
    expect(mockStartPendingRun).toHaveBeenCalledWith('run-1', '')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })
})
