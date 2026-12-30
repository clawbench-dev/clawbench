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

const { mockGetRunBySession, mockGetRun, mockSetRunUnattended, mockRetryHandoff, mockToastShow } = vi.hoisted(() => ({
  mockGetRunBySession: vi.fn(),
  mockGetRun: vi.fn(),
  mockSetRunUnattended: vi.fn(),
  mockRetryHandoff: vi.fn(),
  mockToastShow: vi.fn(),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    getRunBySession: mockGetRunBySession,
    getRun: mockGetRun,
    setRunUnattended: mockSetRunUnattended,
    retryHandoff: mockRetryHandoff,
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
    mockSetRunUnattended.mockResolvedValue(undefined)
    mockRetryHandoff.mockResolvedValue(undefined)
  })

  it('renders the message slot without any run chrome when disabled', () => {
    const wrapper = mountPanel({ enabled: false })
    expect(wrapper.find('.messages-stub').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(false)
    // 底部命令栏拆到 WorkflowRunFooter（挂在面板最底部），面板自己不再渲染它。
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
    // 非运行会话不该去查运行详情。
    expect(mockGetRunBySession).not.toHaveBeenCalled()
  })

  it('shows the status bar for a run session (the command bar is its own component)', () => {
    const wrapper = mountPanel({ enabled: true })
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(true)
    // 底部命令栏拆到 WorkflowRunFooter（挂在 ChatPanelContent 的最底部），
    // 面板自己不再渲染它。
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
    expect(mockGetRunBySession).toHaveBeenCalledWith('s1')
  })

  // 概览页的会话列表入口已经搬到底部命令栏（WorkflowRunFooter），跟聊天输入栏
  // 同一个 SessionListPill 组件；状态条上不再有它。
  it('no longer carries the session-list entry on the status bar (it moved to the footer)', () => {
    const wrapper = mountPanel({ enabled: true })
    expect(wrapper.find('[data-role="workflow-statusbar"] [data-action="session"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-session-list"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 状态位：交互式 / 无人值守的 chip 在状态条最右端（不是动作按钮）。
  it('shows the interactive / unattended mode chip on the status bar and toggles it', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'running',
      unattended: false,
      totalNodes: 1,
      doneNodes: 0,
      skippedNodes: 0,
      round: 0,
      nodes: [],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const chip = wrapper.find('[data-action="workflow-unattended"]')
    expect(chip.exists()).toBe(true)
    expect(chip.text()).toBe('workflow.run.interactive')
    expect(chip.attributes('aria-pressed')).toBe('false')
    await chip.trigger('click')
    await flushPromises()
    expect(mockSetRunUnattended).toHaveBeenCalledWith('run-1', true)
    wrapper.unmount()
  })

  it('disables the mode chip once the run is finished', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'succeeded',
      unattended: false,
      totalNodes: 1,
      doneNodes: 1,
      skippedNodes: 0,
      round: 0,
      nodes: [],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const chip = wrapper.find('[data-action="workflow-unattended"]')
    expect(chip.exists()).toBe(true)
    expect(chip.attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('opens on the node-graph overview, not the chat timeline', () => {
    const wrapper = mountPanel({ enabled: true })
    // 默认是全景视图：不直接渲染聊天消息插槽，等用户点节点再进入会话。
    expect(wrapper.find('.messages-stub').exists()).toBe(false)
  })

  // 运行详情还没到时概览页用骨架屏占位，不再只显示一行「正在读取运行…」；
  // 读取失败那条文案保留在骨架之后的分支里。
  it('previews the overview with a skeleton while the run detail is loading', async () => {
    let resolveRun: (v: unknown) => void = () => {}
    mockGetRunBySession.mockReturnValue(new Promise((r) => { resolveRun = r }))
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    expect(wrapper.find('.wf-run-loading .panel-skeleton').exists()).toBe(true)
    expect(wrapper.find('.wf-run-overview-empty').exists()).toBe(false)
    resolveRun({ id: 'run-1' })
    await flushPromises()
    await flushPromises()
    expect(wrapper.find('.wf-run-loading').exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders the chat slot once a node is selected', () => {
    const wrapper = mountPanel({
      enabled: true,
      nodeChat: { nodeId: 'n1', name: '步骤一', sessionId: 'ns1' },
    })
    expect(wrapper.find('.messages-stub').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-node-back"]').exists()).toBe(true)
    // 节点视图没有轮次下拉：点进哪次执行就只看哪次执行。
    expect(wrapper.find('[data-role="workflow-node-exec"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-node-round"]').exists()).toBe(false)
  })

  it('does not render a separate prompt panel (the prompt is an ordinary user message)', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'succeeded',
      totalNodes: 1,
      doneNodes: 1,
      skippedNodes: 0,
      round: 0,
      nodes: [
        { id: 'n1', runId: 'run-1', nodeId: 'n1', nodeName: '步骤一', iteration: 0, execSeq: 0, status: 'succeeded', sessionId: 'ns1', inputPrompt: '做一件事' },
      ],
      counts: { succeeded: 1, skipped: 0, failed: 0, pending: 0 },
    })
    const wrapper = mountPanel({
      enabled: true,
      nodeChat: { nodeId: 'n1', name: '步骤一', sessionId: 'ns1' },
    })
    await flushPromises()
    await flushPromises()

    // 提示词已经写成节点会话里的一条普通用户消息，状态条上不再有单独入口。
    expect(wrapper.find('[data-action="workflow-node-prompt"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-node-prompts"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 状态、进度、轮次、成功/失败明细只在顶部吸顶条说一次，只读；整条运行级的
  // 操作都在概览页底部 Footer 上（WorkflowRunPanel）。
  it('keeps the progress breakdown in the sticky status bar only', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'succeeded',
      totalNodes: 4,
      doneNodes: 4,
      skippedNodes: 1,
      round: 2,
      nodes: [],
      counts: { succeeded: 3, skipped: 1, failed: 0, pending: 0 },
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const bar = wrapper.find('[data-role="workflow-statusbar"]')
    expect(bar.find('.wf-run-breakdown').exists()).toBe(true)
    expect(wrapper.findAll('.wf-run-breakdown').length).toBe(1)
    // 有环路的图里「n/m 步」的分母（固定节点数）会和实际执行步数对不上，
    // 所以状态条不再显示这个计数，只看按节点分类的明细。
    expect(bar.text()).not.toContain('workflow.run.steps')
    wrapper.unmount()
  })

  // 手动运行建出来先停在「待开始」：状态条说清怎么开始，初始输入卡片在时间轴
  // 最上方（概览页不再挂聊天输入栏），命令在底部命令栏。
  it('shows the start card at the top of the timeline while pending', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'pending',
      totalNodes: 2,
      doneNodes: 0,
      skippedNodes: 0,
      round: 0,
      nodes: [],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('[data-role="workflow-run-hint"]').text()).toBe('workflow.run.pendingHint')
    const card = wrapper.find('[data-role="workflow-start-card"]')
    expect(card.exists()).toBe(true)
    expect(card.find('[data-action="workflow-run-start"]').exists()).toBe(true)
    // 状态条上不再有动作按钮。
    const bar = wrapper.find('[data-role="workflow-statusbar"]')
    expect(bar.find('[data-action="workflow-run-start"]').exists()).toBe(false)
    expect(bar.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('drops the start card once the run has left pending', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'running',
      totalNodes: 2,
      doneNodes: 0,
      skippedNodes: 0,
      round: 0,
      nodes: [],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    expect(wrapper.find('[data-role="workflow-start-card"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 并行分支同时停在提问上时有多条 waiting_input：答案要喂回**最新**的那条
  // （iteration / execSeq 最大），与 ChatPanelContent 的 workflowWaitingRow 同一
  // 口径——服务端按 started_at 排的第一条可能不是用户正在看的那一步。
  it('answers the newest waiting node when several branches are waiting at once', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'waiting_input',
      totalNodes: 2,
      doneNodes: 0,
      skippedNodes: 0,
      round: 0,
      nodes: [
        // 服务端按 started_at 排：较早的那条在前。
        { id: 'e1', nodeId: 'n1', nodeName: '甲', iteration: 0, execSeq: 0, status: 'waiting_input' },
        { id: 'e2', nodeId: 'n2', nodeName: '乙', iteration: 0, execSeq: 1, status: 'waiting_input' },
        { id: 'e3', nodeId: 'n3', nodeName: '丙', iteration: 1, execSeq: 0, status: 'succeeded' },
      ],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    expect(wrapper.vm.waitingAnswerTarget()).toEqual({ runId: 'run-1', nodeId: 'n2' })
    wrapper.unmount()
  })

  // 交接卡解析失败后点「重新生成交接卡」：调 retryHandoff(runId, nodeId, execId)，
  // 成功后刷新详情并提示；失败时提示错误（不静默）。
  it('retries a failed handoff through the api and reloads the run', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1', sessionId: 's1', status: 'failed', unattended: false,
      totalNodes: 1, doneNodes: 0, skippedNodes: 0, round: 0,
      nodes: [
        { id: 'exec-1', nodeId: 'n1', nodeName: '甲', iteration: 0, execSeq: 0, status: 'failed', failureKind: 'handoff_parse', sessionId: 'ns1' },
      ],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const btn = wrapper.find('[data-action="workflow-retry-handoff"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(mockRetryHandoff).toHaveBeenCalledWith('run-1', 'n1', 'exec-1')
    expect(mockToastShow).toHaveBeenCalledWith('workflow.run.retryHandoffStarted')
    wrapper.unmount()
  })

  it('toasts an error when the handoff retry fails', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1', sessionId: 's1', status: 'failed', unattended: false,
      totalNodes: 1, doneNodes: 0, skippedNodes: 0, round: 0,
      nodes: [
        { id: 'exec-1', nodeId: 'n1', nodeName: '甲', iteration: 0, execSeq: 0, status: 'failed', failureKind: 'handoff_parse', sessionId: 'ns1' },
      ],
    })
    mockRetryHandoff.mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    await wrapper.find('[data-action="workflow-retry-handoff"]').trigger('click')
    await flushPromises()
    expect(mockToastShow).toHaveBeenCalledWith('workflow.run.retryHandoffFailed', expect.anything())
    wrapper.unmount()
  })
})
