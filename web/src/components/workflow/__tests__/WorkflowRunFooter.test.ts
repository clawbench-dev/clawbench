import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunFooter from '@/components/workflow/WorkflowRunFooter.vue'

// 只替换 useI18n；createI18n 等仍用真实实现——@/i18n 模块初始化要用它。
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const { mockPauseRun, mockResumeRun, mockCancelRun, mockSetRunUnattended, mockToastShow, mockDialogConfirm } = vi.hoisted(() => ({
  mockPauseRun: vi.fn(),
  mockResumeRun: vi.fn(),
  mockCancelRun: vi.fn(),
  mockSetRunUnattended: vi.fn(),
  mockToastShow: vi.fn(),
  mockDialogConfirm: vi.fn(),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: mockDialogConfirm }) }))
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

describe('WorkflowRunFooter (bottom bar)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockPauseRun.mockResolvedValue(undefined)
    mockResumeRun.mockResolvedValue(undefined)
    mockCancelRun.mockResolvedValue(undefined)
    mockSetRunUnattended.mockResolvedValue(undefined)
    mockDialogConfirm.mockResolvedValue(true)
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

  it('uses the small pill so it lines up with the small .fbtn commands beside it', () => {
    const wrapper = mountFooter({ run: runningRun })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.classes()).not.toContain('chat-primary-pill--lg')
    wrapper.unmount()
  })

  // 概览底栏的按钮一律小档（.fbtn，24dp）：命令、更多、无人值守开关同档，别混排。
  it('keeps every footer button at the small .fbtn size (no --lg)', () => {
    const src = mountFooter({ run: runningRun })
    const buttons = src.findAll('[data-role="workflow-run-footer"] button')
    expect(buttons.length).toBeGreaterThan(0)
    for (const b of buttons) expect(b.classes(), b.html()).not.toContain('fbtn--lg')
    src.unmount()
  })

  it('forwards the unread / running state to the session-list pill (same as the composer)', async () => {
    const wrapper = mountFooter({ run: runningRun, chatUnreadCount: 3, chatRunning: true })
    const pill = wrapper.find('[data-action="session"]')
    expect(pill.classes()).toContain('has-unread')
    expect(pill.classes()).toContain('has-running')
    wrapper.unmount()
  })

  // 左侧是会话列表；右侧是整条运行的命令（继续/暂停/中止）与最右端的无人值守开关。
  // 流程快照入口在头部 WorkflowStageHeader，不在底栏。
  it('carries the session list on the left and the run-level commands on the right', async () => {
    const src = mountFooter({ run: { ...runningRun, status: 'running' } })
    expect(src.find('[data-action="workflow-view-snapshot"]').exists()).toBe(false)
    expect(src.find('[data-action="workflow-run-pause"]').exists()).toBe(true)
    expect(src.find('[data-action="workflow-run-cancel"]').exists()).toBe(true)
    src.unmount()
  })

  it('keeps the unattended chip at the right end of the command group in footer-button style', async () => {
    const src = mountFooter({ run: { ...runningRun, status: 'running' } })
    const chip = src.find('[data-action="workflow-unattended"]')
    expect(chip.exists()).toBe(true)
    expect(chip.classes()).toContain('fbtn')
    expect(chip.classes()).not.toContain('fbtn--lg')
    expect(chip.attributes('aria-pressed')).toBe('false')
    // 在最右端：排在所有命令之后。
    const html = src.find('[data-role="workflow-run-footer"]').html()
    expect(html.indexOf('data-action="workflow-run-pause"')).toBeLessThan(html.indexOf('data-action="workflow-unattended"'))
    src.unmount()
  })

  it('toggles the unattended mode from the footer chip and asks the host to refresh', async () => {
    const wrapper = mountFooter({ run: runningRun })
    await wrapper.find('[data-action="workflow-unattended"]').trigger('click')
    await flushPromises()
    expect(mockSetRunUnattended).toHaveBeenCalledWith('run-1', true)
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    expect(mockToastShow).toHaveBeenCalledWith('workflow.run.unattendedOnToast', expect.objectContaining({ type: 'success' }))
    wrapper.unmount()
  })

  it('toasts "off" when turning unattended back off', async () => {
    const wrapper = mountFooter({ run: { ...runningRun, unattended: true } })
    const chip = wrapper.find('[data-action="workflow-unattended"]')
    expect(chip.classes()).toContain('is-on')
    await chip.trigger('click')
    await flushPromises()
    expect(mockSetRunUnattended).toHaveBeenCalledWith('run-1', false)
    expect(mockToastShow).toHaveBeenCalledWith('workflow.run.unattendedOffToast', expect.objectContaining({ type: 'success' }))
    wrapper.unmount()
  })

  it('does not toast when the toggle request fails', async () => {
    mockSetRunUnattended.mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountFooter({ run: runningRun })
    await wrapper.find('[data-action="workflow-unattended"]').trigger('click')
    await flushPromises()
    expect(mockToastShow).not.toHaveBeenCalled()
    expect(wrapper.emitted('refresh')).toBeUndefined()
    wrapper.unmount()
  })

  it('disables the unattended chip once the run is finished, keeps it on a cancelled run', () => {
    const done = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(done.find('[data-action="workflow-unattended"]').attributes('disabled')).toBeDefined()
    done.unmount()
    const cancelled = mountFooter({ run: { ...runningRun, status: 'cancelled' } })
    expect(cancelled.find('[data-action="workflow-unattended"]').attributes('disabled')).toBeUndefined()
    cancelled.unmount()
  })

  it('renders the unattended chip even with no run-level commands', () => {
    const done = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(done.find('[data-role="workflow-run-commands"]').exists()).toBe(true)
    expect(done.find('[data-action="workflow-unattended"]').exists()).toBe(true)
    done.unmount()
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
    expect(done.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    expect(done.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(done.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    done.unmount()
  })

  it('labels a partially paused run as "pause all"', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'running', pausedCount: 1, phase: 'waiting' } })
    expect(wrapper.find('[data-action="workflow-run-pause"]').text()).toBe('workflow.run.pauseAll')
    wrapper.unmount()
  })

  // 常用 / 破坏性顺序：暂停在前，中止在最后（放不下时先收它）。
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

  // 归档 / 删除收进「更多」菜单（不平铺在底栏上），确认后 emit 给宿主。
  it('offers archive and delete in the "more" menu (session actions, not flat buttons)', async () => {
    const wrapper = mountFooter({ run: runningRun })
    // 底栏上不直接出现这两颗：只在「更多」菜单里。
    expect(wrapper.find('[data-action="workflow-session-archive"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-session-destroy"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-more"]').isVisible()).toBe(true)
    await wrapper.find('[data-action="workflow-run-more"]').trigger('click')
    await flushPromises()
    expect(document.body.querySelector('[data-menu-action="workflow-session-archive"]')).not.toBeNull()
    expect(document.body.querySelector('[data-menu-action="workflow-session-destroy"]')).not.toBeNull()
    document.body.innerHTML = ''
    wrapper.unmount()
  })

  it('confirms before archiving, and the confirm box says archiving ends the run', async () => {
    const wrapper = mountFooter({ run: runningRun })
    await wrapper.find('[data-action="workflow-run-more"]').trigger('click')
    await flushPromises()
    ;(document.body.querySelector('[data-menu-action="workflow-session-archive"]') as HTMLElement).click()
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalledWith('workflow.run.archiveSessionConfirm', expect.objectContaining({ confirmText: 'workflow.run.archiveSession' }))
    expect(wrapper.emitted('archive-session')).toHaveLength(1)
    document.body.innerHTML = ''
    wrapper.unmount()
  })

  it('does not archive when the confirm is cancelled', async () => {
    mockDialogConfirm.mockResolvedValueOnce(false)
    const wrapper = mountFooter({ run: runningRun })
    await wrapper.find('[data-action="workflow-run-more"]').trigger('click')
    await flushPromises()
    ;(document.body.querySelector('[data-menu-action="workflow-session-archive"]') as HTMLElement).click()
    await flushPromises()
    expect(wrapper.emitted('archive-session')).toBeUndefined()
    document.body.innerHTML = ''
    wrapper.unmount()
  })

  it('asks a running-aware question before deleting a run session', async () => {
    const running = mountFooter({ run: runningRun })
    await running.find('[data-action="workflow-run-more"]').trigger('click')
    await flushPromises()
    ;(document.body.querySelector('[data-menu-action="workflow-session-destroy"]') as HTMLElement).click()
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalledWith('workflow.run.destroySessionConfirmRunning', expect.objectContaining({ dangerous: true }))
    expect(running.emitted('destroy-session')).toHaveLength(1)
    document.body.innerHTML = ''
    running.unmount()

    mockDialogConfirm.mockClear()
    const done = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    await done.find('[data-action="workflow-run-more"]').trigger('click')
    await flushPromises()
    ;(document.body.querySelector('[data-menu-action="workflow-session-destroy"]') as HTMLElement).click()
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalledWith('workflow.run.destroySessionConfirm', expect.objectContaining({ dangerous: true }))
    document.body.innerHTML = ''
    done.unmount()
  })

  it('keeps the session-list entry and unattended chip once the run is finished (no commands)', () => {
    const wrapper = mountFooter({ run: { ...runningRun, status: 'succeeded' } })
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="session"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-unattended"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
