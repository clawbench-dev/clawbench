import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunFooter from '@/components/workflow/WorkflowRunFooter.vue'

// 只替换 useI18n；createI18n 等仍用真实实现——@/i18n 模块初始化要用它。
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const { mockPauseRun, mockResumeRun, mockCancelRun, mockSetRunUnattended } = vi.hoisted(() => ({
  mockPauseRun: vi.fn(),
  mockResumeRun: vi.fn(),
  mockCancelRun: vi.fn(),
  mockSetRunUnattended: vi.fn(),
}))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    pauseRun: mockPauseRun,
    resumeRun: mockResumeRun,
    cancelRun: mockCancelRun,
    setRunUnattended: mockSetRunUnattended,
  }
})

function mountFooter(props: Record<string, unknown>) {
  return mount(WorkflowRunFooter, { props: { run: null, ...props } })
}

const runningRun = {
  id: 'run-1',
  workflowId: 'wf-1',
  sessionId: 's1',
  status: 'running',
  unattended: false,
  totalNodes: 2,
  doneNodes: 0,
  skippedNodes: 0,
  nodes: [],
  graph: { version: 1, nodes: [], edges: [] },
}

describe('WorkflowRunFooter (command bar)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockPauseRun.mockResolvedValue(undefined)
    mockResumeRun.mockResolvedValue(undefined)
    mockCancelRun.mockResolvedValue(undefined)
    mockSetRunUnattended.mockResolvedValue(undefined)
  })

  it('renders nothing once a node session is open (the node view has its own composer)', () => {
    const node = mountFooter({ run: runningRun, nodeChat: { nodeId: 'n1', name: '步骤一' } })
    expect(node.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
  })

  it('renders the session-list entry on the left even with no run / no commands', () => {
    const empty = mountFooter({ run: null })
    expect(empty.find('[data-role="workflow-run-footer"]').exists()).toBe(true)
    expect(empty.find('[data-action="session"]').exists()).toBe(true)
    empty.unmount()
  })

  it('puts the session-list pill before the command buttons and emits open-session-list', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const root = wrapper.find('[data-role="workflow-run-footer"]')
    const pill = root.find('[data-action="session"]')
    expect(pill.exists()).toBe(true)
    // 最左侧：DOM 里排在命令按钮之前。
    const html = root.html()
    expect(html.indexOf('data-action="session"')).toBeLessThan(html.indexOf('data-action="workflow-run-cancel"'))
    await pill.trigger('click')
    expect(wrapper.emitted('open-session-list')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps the desktop text label on the pill even on a coarse pointer (space is there)', () => {
    const wrapper = mountFooter({ run: runningRun })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.text()).toContain('chat.actions.actionSession')
    // 触摸屏上默认会收起文字；底栏空间够，传 show-label 强制保留。
    expect(pill.classes()).toContain('chat-primary-pill--labeled')
    wrapper.unmount()
  })

  it('forwards the unread / running state to the session-list pill (same as the composer)', async () => {
    const wrapper = mountFooter({ run: runningRun, chatUnreadCount: 3, chatRunning: true })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.classes()).toContain('has-unread')
    expect(pill.classes()).toContain('has-running')
    wrapper.unmount()
  })

  it('keeps a pause button while running and asks the host to refresh after pausing', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const btn = wrapper.find('[data-action="workflow-run-pause"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockPauseRun).toHaveBeenCalledWith('run-1')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })

  it('shows resume when paused and cancel while active', async () => {
    const paused = mountFooter({ run: { ...runningRun, status: 'paused' } })
    const resume = paused.find('[data-action="workflow-run-resume"]')
    expect(resume.exists()).toBe(true)
    await resume.trigger('click')
    await flushPromises()
    expect(mockResumeRun).toHaveBeenCalledWith('run-1')
    paused.unmount()

    const active = mountFooter({ run: runningRun })
    const cancel = active.find('[data-action="workflow-run-cancel"]')
    expect(cancel.exists()).toBe(true)
    await cancel.trigger('click')
    await flushPromises()
    expect(mockCancelRun).toHaveBeenCalledWith('run-1')
    active.unmount()
  })

  // 左侧一组：会话列表 + 查看快照 + 交互式/无人值守（描边轻按钮），
  // 待开始的输入仍在时间轴顶部卡片，不在底栏。
  it('carries the snapshot entry and the mode chip on the left, never the start button', async () => {
    for (const status of ['pending', 'running', 'paused', 'succeeded', 'cancelled']) {
      const src = mountFooter({ run: { ...runningRun, status } })
      const snap = src.find('[data-action="workflow-view-snapshot"]')
      expect(snap.exists(), status).toBe(true)
      expect(snap.classes()).toContain('fbtn-ghost')
      expect(src.find('[data-action="workflow-unattended"]').exists(), status).toBe(true)
      expect(src.find('[data-action="workflow-run-start"]').exists(), status).toBe(false)
      src.unmount()
    }
  })

  it('emits open-snapshot with the run and workflow ids', async () => {
    const wrapper = mountFooter({ run: runningRun })
    await wrapper.find('[data-action="workflow-view-snapshot"]').trigger('click')
    expect(wrapper.emitted('open-snapshot')).toEqual([[{ runId: 'run-1', workflowId: 'wf-1' }]])
    wrapper.unmount()
  })

  it('hides the snapshot button when the run has no frozen graph', () => {
    const wrapper = mountFooter({ run: { ...runningRun, graph: undefined } })
    expect(wrapper.find('[data-action="workflow-view-snapshot"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('toggles the run-level unattended mode and asks the host to refresh', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const chip = wrapper.find('[data-action="workflow-unattended"]')
    expect(chip.attributes('aria-pressed')).toBe('false')
    await chip.trigger('click')
    await flushPromises()
    expect(mockSetRunUnattended).toHaveBeenCalledWith('run-1', true)
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    wrapper.unmount()
  })

  it('disables the mode chip once the run is finished', () => {
    for (const status of ['succeeded', 'cancelled']) {
      const wrapper = mountFooter({ run: { ...runningRun, status } })
      expect(wrapper.find('[data-action="workflow-unattended"]').attributes('disabled'), status).toBeDefined()
      wrapper.unmount()
    }
  })

  it('has no commands for a pending run (no pause to offer; the start card owns starting)', () => {
    const pending = mountFooter({ run: { ...runningRun, status: 'pending' } })
    expect(pending.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(pending.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    // 待开始只有「取消运行」这一条命令。
    expect(pending.find('[data-action="workflow-run-cancel"]').exists()).toBe(true)
    pending.unmount()
  })

  it('keeps only the session-list entry once the run is terminal (no commands left)', () => {
    for (const status of ['succeeded', 'cancelled']) {
      const wrapper = mountFooter({ run: { ...runningRun, status } })
      expect(wrapper.find('[data-role="workflow-run-footer"]').exists(), status).toBe(true)
      expect(wrapper.find('[data-action="session"]').exists(), status).toBe(true)
      expect(wrapper.find('[data-action="workflow-run-pause"]').exists(), status).toBe(false)
      expect(wrapper.find('[data-action="workflow-run-resume"]').exists(), status).toBe(false)
      expect(wrapper.find('[data-action="workflow-run-cancel"]').exists(), status).toBe(false)
      wrapper.unmount()
    }
  })
})
