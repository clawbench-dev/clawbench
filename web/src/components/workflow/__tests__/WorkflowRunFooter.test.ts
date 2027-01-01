import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunFooter from '@/components/workflow/WorkflowRunFooter.vue'

// 只替换 useI18n；createI18n 等仍用真实实现——@/i18n 模块初始化要用它。
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const { mockSetRunUnattended } = vi.hoisted(() => ({
  mockSetRunUnattended: vi.fn(),
}))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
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

describe('WorkflowRunFooter (bottom bar)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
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


  it('keeps the desktop text label on the pill even on a coarse pointer (space is there)', () => {
    const wrapper = mountFooter({ run: runningRun })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.text()).toContain('chat.actions.actionSession')
    // 触摸屏上默认会收起文字；底栏空间够，传 show-label 强制保留。
    expect(pill.classes()).toContain('chat-primary-pill--labeled')
    wrapper.unmount()
  })

  it('asks for the large pill so it lines up with the .fbtn--lg commands beside it', () => {
    const wrapper = mountFooter({ run: runningRun })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.classes()).toContain('chat-primary-pill--lg')
    wrapper.unmount()
  })

  it('forwards the unread / running state to the session-list pill (same as the composer)', async () => {
    const wrapper = mountFooter({ run: runningRun, chatUnreadCount: 3, chatRunning: true })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.classes()).toContain('has-unread')
    expect(pill.classes()).toContain('has-running')
    wrapper.unmount()
  })



  // 左侧一组：会话列表 + 查看快照；模式 chip 靠右。待开始的输入在时间轴顶部
  // 卡片，命令（继续/暂停/取消）在头部命令组里——都不在底栏。
  it('carries the snapshot entry on the left and the mode chip on the right, never a command', async () => {
    for (const status of ['pending', 'running', 'paused', 'succeeded', 'cancelled']) {
      const src = mountFooter({ run: { ...runningRun, status } })
      const snap = src.find('[data-action="workflow-view-snapshot"]')
      expect(snap.exists(), status).toBe(true)
      expect(snap.classes()).toContain('fbtn')
      expect(snap.classes()).toContain('fbtn--lg')
      expect(src.find('[data-action="workflow-unattended"]').exists(), status).toBe(true)
      expect(src.find('[data-action="workflow-run-start"]').exists(), status).toBe(false)
      expect(src.find('[data-action="workflow-run-pause"]').exists(), status).toBe(false)
      expect(src.find('[data-action="workflow-run-resume"]').exists(), status).toBe(false)
      expect(src.find('[data-action="workflow-run-cancel"]').exists(), status).toBe(false)
      // 模式 chip 在 DOM 里排在左边两颗之后（靠右）。
      const html = src.find('[data-role="workflow-run-footer"]').html()
      expect(html.indexOf('data-action="workflow-view-snapshot"')).toBeLessThan(html.indexOf('data-action="workflow-unattended"'))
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

  it('disables the mode chip only once the run is finished (succeeded)', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(wrapper.find('[data-action="workflow-unattended"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('keeps the mode chip usable on a cancelled run (it can still be resumed)', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'cancelled' } })
    expect(wrapper.find('[data-action="workflow-unattended"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('keeps the session-list entry, snapshot and mode chip once the run is finished (no commands)', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="session"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
