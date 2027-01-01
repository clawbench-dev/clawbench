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
    mockPauseRun.mockResolvedValue(undefined)
    mockResumeRun.mockResolvedValue(undefined)
    mockCancelRun.mockResolvedValue(undefined)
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

  // 左侧一组：会话列表 + 查看快照；右侧是整条运行的命令（继续/暂停/取消运行）。
  // 无人值守开关在头部 WorkflowStageHeader，不在底栏。
  it('carries the snapshot entry on the left and the run-level commands on the right', async () => {
    const src = mountFooter({ run: { ...runningRun, status: 'running' } })
    const snap = src.find('[data-action="workflow-view-snapshot"]')
    expect(snap.exists()).toBe(true)
    expect(snap.classes()).toContain('fbtn')
    expect(snap.classes()).toContain('fbtn--lg')
    expect(src.find('[data-action="workflow-unattended"]').exists()).toBe(false)
    expect(src.find('[data-action="workflow-run-pause"]').exists()).toBe(true)
    expect(src.find('[data-action="workflow-run-cancel"]').exists()).toBe(true)
    // 命令在「查看快照」之后（靠右）。
    const html = src.find('[data-role="workflow-run-footer"]').html()
    expect(html.indexOf('data-action="workflow-view-snapshot"')).toBeLessThan(html.indexOf('data-action="workflow-run-pause"'))
    src.unmount()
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

  it('pauses and cancels from the footer commands and asks the host to refresh', async () => {
    const wrapper = mountFooter({ run: runningRun })
    await wrapper.find('[data-action="workflow-run-pause"]').trigger('click')
    await flushPromises()
    expect(mockPauseRun).toHaveBeenCalledWith('run-1')
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    await wrapper.find('[data-action="workflow-run-cancel"]').trigger('click')
    await flushPromises()
    expect(mockCancelRun).toHaveBeenCalledWith('run-1')
    expect(wrapper.emitted('refresh')).toHaveLength(2)
    wrapper.unmount()
  })

  it('offers resume (not pause) while paused or cancelled, and no commands once succeeded', () => {
    for (const status of ['paused', 'cancelled']) {
      const w = mountFooter({ run: { ...runningRun, status } })
      expect(w.find('[data-action="workflow-run-resume"]').exists(), status).toBe(true)
      expect(w.find('[data-action="workflow-run-pause"]').exists(), status).toBe(false)
      w.unmount()
    }
    const done = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(done.find('[data-role="workflow-run-commands"]').exists()).toBe(false)
    done.unmount()
  })

  it('labels a partially paused run as "pause all"', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'running', pausedCount: 1, phase: 'waiting' } })
    expect(wrapper.find('[data-action="workflow-run-pause"]').text()).toBe('workflow.run.pauseAll')
    wrapper.unmount()
  })

  // 常用 / 破坏性顺序：暂停在前，取消运行在最后（放不下时先收它）。
  it('orders the commands with cancel last', () => {
    const wrapper = mountFooter({ run: runningRun })
    const html = wrapper.find('[data-role="workflow-run-commands"]').html()
    expect(html.indexOf('data-action="workflow-run-pause"')).toBeLessThan(html.indexOf('data-action="workflow-run-cancel"'))
    wrapper.unmount()
  })

  // 放不下时不横向滚动：靠右的命令收进「更多」弹出菜单。
  it('folds the commands that do not fit into a "more" popup instead of scrolling', async () => {
    const wrapper = mountFooter({ run: runningRun })
    const root = wrapper.find('[data-role="workflow-run-footer"]').element as HTMLElement
    // jsdom 无布局：给一个很窄的宽度，量出来的按钮宽度也按 100 算。
    Object.defineProperty(root, 'clientWidth', { configurable: true, value: 150 })
    const cmds = wrapper.find('[data-role="workflow-run-commands"]')
    const buttons = cmds.findAll('[data-cmd]')
    buttons.forEach((b) => {
      ;(b.element as HTMLElement).getBoundingClientRect = () =>
        ({ width: 100, left: 0, right: 100, top: 0, bottom: 0, height: 28, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    })
    ;(wrapper.vm as unknown as { measure?: () => void }).measure?.()
    await flushPromises()
    expect(wrapper.find('[data-action="workflow-run-more"]').isVisible()).toBe(true)
    // 打开菜单，折叠的命令都在里面，点了照样能跑。
    await wrapper.find('[data-action="workflow-run-more"]').trigger('click')
    await flushPromises()
    const menuItem = document.body.querySelector('[data-menu-action="workflow-run-cancel"]') as HTMLElement | null
    expect(menuItem).not.toBeNull()
    menuItem?.click()
    await flushPromises()
    expect(mockCancelRun).toHaveBeenCalledWith('run-1')
    document.body.innerHTML = ''
    wrapper.unmount()
  })

  it('keeps the session-list entry and snapshot once the run is finished (no commands)', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="session"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
