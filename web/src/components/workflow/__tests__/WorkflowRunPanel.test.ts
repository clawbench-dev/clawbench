import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowRunPanel from '@/components/workflow/WorkflowRunPanel.vue'

/**
 * 消息列表是面板的默认插槽，所以组件必须始终渲染——以前外层用
 * `v-if="isWorkflowSession"` 包着它，普通单聊/群聊的消息列表跟着一起消失
 * （群聊 e2e 的「发一条消息没有气泡」就是这么红的）。
 */
// 只替换 useI18n；createI18n 等仍用真实实现——@/i18n 模块初始化要用它。
// 带参数的 t 按 zh 原文插值：缺了某个参数时字面量 `{paused}` 会原样留在渲染文本里，
// 这样断言能抓到「占位符与传参对不上」（只返回 key 的假 t 抓不到）。
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  const { default: zh } = await import('@/i18n/locales/zh')
  const lookup = (key: string): string | undefined => {
    let cur: unknown = zh
    for (const part of key.split('.')) {
      if (cur && typeof cur === 'object' && part in (cur as Record<string, unknown>)) {
        cur = (cur as Record<string, unknown>)[part]
      } else return undefined
    }
    return typeof cur === 'string' ? cur : undefined
  }
  const t = (key: string, params?: Record<string, unknown>) => {
    if (!params) return key
    const raw = lookup(key)
    if (!raw) return key
    return raw.replace(/\{(\w+)\}/g, (m, k) => (k in params ? String(params[k]) : m))
  }
  return { ...actual, useI18n: () => ({ t }) }
})

const { mockGetRunBySession, mockGetRun, mockSetRunUnattended } = vi.hoisted(() => ({
  mockGetRunBySession: vi.fn(),
  mockGetRun: vi.fn(),
  mockSetRunUnattended: vi.fn(),
}))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    getRunBySession: mockGetRunBySession,
    getRun: mockGetRun,
    setRunUnattended: mockSetRunUnattended,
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

  it('shows the unified header (stage strip + status + commands) once the run is loaded', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1', sessionId: 's1', status: 'running', unattended: false,
      totalNodes: 1, doneNodes: 0, skippedNodes: 0, round: 0, nodes: [],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    // 概览视图与节点视图共用同一个头部（WorkflowStageHeader）。
    expect(wrapper.find('[data-role="workflow-run-header"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(true)
    // 概览视图没有返回按钮。
    expect(wrapper.find('[data-action="workflow-node-back"]').exists()).toBe(false)
    // 命令（暂停 / 取消运行）在头部命令组里，不在面板里另起一条。
    const commands = wrapper.find('[data-role="workflow-run-commands"]')
    expect(commands.find('[data-action="workflow-run-pause"]').exists()).toBe(true)
    expect(commands.find('[data-action="workflow-run-cancel"]').exists()).toBe(true)
    // 底部条拆到 WorkflowRunFooter（挂在 ChatPanelContent 的最底部），
    // 面板自己不再渲染它。
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
    expect(mockGetRunBySession).toHaveBeenCalledWith('s1')
    wrapper.unmount()
  })

  // 概览页的会话列表入口已经搬到底部命令栏（WorkflowRunFooter），跟聊天输入栏
  // 同一个 SessionListPill 组件；状态条上不再有它。
  it('no longer carries the session-list entry on the status bar (it moved to the footer)', () => {
    const wrapper = mountPanel({ enabled: true })
    expect(wrapper.find('[data-role="workflow-statusbar"] [data-action="session"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-session-list"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 模式 chip 已搬到面板底部的命令栏（WorkflowRunFooter），面板自己不再挂它。
  it('no longer renders the mode chip (it lives in the bottom command bar)', async () => {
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
    expect(wrapper.find('[data-action="workflow-unattended"]').exists()).toBe(false)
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
      counts: { succeeded: 1, skipped: 0, paused: 0, pending: 0 },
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

  // 状态、进度、轮次、成功/跳过/已暂停/待执行明细只在顶部吸顶条说一次，只读；整条运行级的
  // 操作都在概览页底部 Footer 上（WorkflowRunPanel）。
  it('keeps the progress breakdown in the sticky status bar only', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'succeeded',
      totalNodes: 5,
      doneNodes: 4,
      skippedNodes: 1,
      round: 2,
      nodes: [],
      counts: { succeeded: 3, skipped: 1, paused: 1, pending: 0 },
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const bar = wrapper.find('[data-role="workflow-statusbar"]')
    expect(bar.find('.wf-run-breakdown').exists()).toBe(true)
    expect(wrapper.findAll('.wf-run-breakdown').length).toBe(1)
    // 进度明细的占位符必须都被填上（缺 paused 参数会原样渲染 `{paused}`）。
    const breakdown = bar.find('.wf-run-breakdown').text()
    expect(breakdown).toContain('成功 3')
    expect(breakdown).toContain('跳过 1')
    expect(breakdown).toContain('已暂停 1')
    expect(breakdown).toContain('待执行 0')
    expect(breakdown).not.toContain('{paused}')
    expect(breakdown).not.toContain('{ok}')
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

    expect(wrapper.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.pendingHint')
    const card = wrapper.find('[data-role="workflow-start-card"]')
    expect(card.exists()).toBe(true)
    expect(card.find('[data-action="workflow-run-start"]').exists()).toBe(true)
    // 状态行只读：开始 / 暂停不在状态行上（开始归输入卡片，暂停不适用于待开始）；
    // 待开始只有头部命令组里的「取消运行」。
    const bar = wrapper.find('[data-role="workflow-statusbar"]')
    expect(bar.find('[data-action="workflow-run-start"]').exists()).toBe(false)
    expect(bar.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-run-commands"] [data-action="workflow-run-cancel"]').exists()).toBe(true)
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

  // 并行分支同时停在已暂停时有多条 paused：答案要喂回**最新**的那条
  // （iteration / execSeq 最大），与 ChatPanelContent 的 workflowWaitingRow 同一口径。
  it('answers the newest paused node when several branches are paused at once', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1',
      sessionId: 's1',
      status: 'paused',
      pausedCount: 2,
      totalNodes: 2,
      doneNodes: 0,
      skippedNodes: 0,
      round: 0,
      nodes: [
        { id: 'e1', nodeId: 'n1', nodeName: '甲', iteration: 0, execSeq: 0, status: 'paused', error: 'no_handoff' },
        { id: 'e2', nodeId: 'n2', nodeName: '乙', iteration: 0, execSeq: 1, status: 'paused', error: '超时' },
        { id: 'e3', nodeId: 'n3', nodeName: '丙', iteration: 1, execSeq: 0, status: 'succeeded' },
      ],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    expect(wrapper.vm.waitingAnswerTarget()).toEqual({ runId: 'run-1', nodeId: 'n2' })
    wrapper.unmount()
  })

  // 状态条说明要写清「等你处理谁、为什么」。
  it('shows the paused node name and reason on the status bar', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1', sessionId: 's1', status: 'paused', pausedCount: 1,
      totalNodes: 1, doneNodes: 0, skippedNodes: 0, round: 0,
      nodes: [
        { id: 'exec-1', nodeId: 'n1', nodeName: '起草', iteration: 0, execSeq: 0, status: 'paused', error: 'no_handoff' },
      ],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const hint = wrapper.find('[data-role="workflow-stage-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('需要处理：起草：未写出交接卡')
    // 「N 个已暂停」跟明细里的「已暂停 N」重复，状态行不再单列。
    expect(wrapper.find('[data-role="workflow-run-paused-count"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 同一步的历史 paused 行不能当成「现在在等你」：账本说这一步已经 succeeded，
  // 就不该在状态条写「等你处理：X：…」（那句原因可能还是上次被拒留下的）。
  it('ignores a paused execution row that the ledger already moved past', async () => {
    mockGetRunBySession.mockResolvedValue({ id: 'run-1' })
    mockGetRun.mockResolvedValue({
      id: 'run-1', sessionId: 's1', status: 'paused', pausedCount: 0,
      totalNodes: 2, doneNodes: 1, skippedNodes: 0, round: 0,
      nodeStatuses: { n1: 'succeeded', n2: 'pending' },
      nodes: [
        { id: 'exec-0', nodeId: 'n1', nodeName: '实施', iteration: 0, execSeq: 0, status: 'paused', error: '这一步不在暂停状态，不能提交交接卡' },
        { id: 'exec-1', nodeId: 'n1', nodeName: '实施', iteration: 1, execSeq: 0, status: 'succeeded', error: '' },
      ],
    })
    const wrapper = mountPanel({ enabled: true })
    await flushPromises()
    await flushPromises()
    const hint = wrapper.find('[data-role="workflow-stage-hint"]')
    expect(hint.text()).not.toContain('需要处理')
    expect(wrapper.vm.waitingAnswerTarget()).toBeNull()
    wrapper.unmount()
  })
})
