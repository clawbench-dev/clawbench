import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunPanel from '@/components/workflow/WorkflowRunPanel.vue'

/**
 * 消息列表是面板的默认插槽，所以组件必须始终渲染——以前外层用
 * `v-if="isWorkflowSession"` 包着它，普通单聊/群聊的消息列表跟着一起消失
 * （群聊 e2e 的「发一条消息没有气泡」就是这么红的）。
 */
// 只替换 useI18n；createI18n 等仍用真实实现——@/i18n 模块初始化要用它。
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const { mockGetRunBySession, mockGetRun, mockPauseRun, mockResumeRun } = vi.hoisted(() => ({
  mockGetRunBySession: vi.fn(),
  mockGetRun: vi.fn(),
  mockPauseRun: vi.fn(),
  mockResumeRun: vi.fn(),
}))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    getRunBySession: mockGetRunBySession,
    getRun: mockGetRun,
    pauseRun: mockPauseRun,
    resumeRun: mockResumeRun,
  }
})

function mountPanel(props: Record<string, unknown>) {
  return mount(WorkflowRunPanel, {
    props: { sessionId: 's1', active: true, ...props },
    slots: { default: '<div class="messages-stub">messages</div>' },
  })
}

describe('WorkflowRunPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGetRunBySession.mockResolvedValue(null)
    mockGetRun.mockResolvedValue(null)
    mockPauseRun.mockResolvedValue(undefined)
    mockResumeRun.mockResolvedValue(undefined)
  })

  it('renders the message slot without any run chrome when disabled', () => {
    const wrapper = mountPanel({ enabled: false })
    expect(wrapper.find('.messages-stub').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
    // 非运行会话不该去查运行详情。
    expect(mockGetRunBySession).not.toHaveBeenCalled()
  })

  it('shows the status bar and footer for a run session', () => {
    const wrapper = mountPanel({ enabled: true })
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(true)
    expect(mockGetRunBySession).toHaveBeenCalledWith('s1')
  })

  it('opens on the node-graph overview, not the chat timeline', () => {
    const wrapper = mountPanel({ enabled: true })
    // 默认是全景视图：不直接渲染聊天消息插槽，等用户点节点再进入会话。
    expect(wrapper.find('.messages-stub').exists()).toBe(false)
  })

  it('renders the chat slot once a node is selected', () => {
    const wrapper = mountPanel({
      enabled: true,
      nodeChat: { nodeId: 'n1', name: '步骤一', sessionIds: ['ns1'] },
    })
    expect(wrapper.find('.messages-stub').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-node-back"]').exists()).toBe(true)
    // 节点视图没有轮次下拉：一个节点就一条对话。
    expect(wrapper.find('[data-role="workflow-node-round"]').exists()).toBe(false)
  })

  it('keeps a pause button while running and calls pauseRun', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({ id: 'run-1', sessionId: 's1', status: 'running', totalNodes: 2, doneNodes: 0, skippedNodes: 0, nodes: [] })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const btn = wrapper.find('[data-action="workflow-run-pause"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockPauseRun).toHaveBeenCalledWith('run-1')
    wrapper.unmount()
  })

  it('shows a continue button when paused and calls resumeRun', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({ id: 'run-1', sessionId: 's1', status: 'paused', totalNodes: 2, doneNodes: 1, skippedNodes: 0, nodes: [] })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const btn = wrapper.find('[data-action="workflow-run-resume"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockResumeRun).toHaveBeenCalledWith('run-1')
    wrapper.unmount()
  })
})
