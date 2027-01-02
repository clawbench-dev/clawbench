import { describe, expect, it, vi } from 'vitest'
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

function makeRun(overrides: Record<string, unknown> = {}) {
  return {
    id: 'run-1',
    sessionId: 's1',
    workflowId: 'wf-1',
    status: 'running',
    unattended: false,
    pausedCount: 0,
    totalNodes: 1,
    doneNodes: 0,
    skippedNodes: 0,
    round: 0,
    nodes: [],
    graph: { version: 1, nodes: [], edges: [] },
    ...overrides,
  }
}

/** 运行详情由宿主 ChatPanelContent 持有并刷新，面板只收 prop。 */
function mountPanel(props: Record<string, unknown> = {}) {
  return mount(WorkflowRunPanel, {
    props: { enabled: true, run: null, ...props },
    slots: { default: '<div class="messages-stub">messages</div>' },
  })
}

describe('WorkflowRunPanel', () => {
  it('renders the message slot without any run chrome when disabled', () => {
    const wrapper = mountPanel({ enabled: false })
    expect(wrapper.find('.messages-stub').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(false)
    // 底部命令栏拆到 WorkflowRunFooter（挂在面板最底部），面板自己不再渲染它。
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
    // 非运行会话不渲染任何运行相关的头部/状态。
    expect(wrapper.find('[data-role="workflow-run-header"]').exists()).toBe(false)
  })

  it('shows the unified header (segmented progress + status + flow-snapshot pill) once the run is loaded', async () => {
    const wrapper = mountPanel({ run: makeRun() })
    await flushPromises()
    // 概览视图与节点视图共用同一个头部（WorkflowStageHeader）。
    expect(wrapper.find('[data-role="workflow-run-header"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="workflow-statusbar"]').exists()).toBe(true)
    // 概览视图没有返回按钮。
    expect(wrapper.find('[data-action="workflow-node-back"]').exists()).toBe(false)
    // 流程快照在头部第一行；无人值守开关与整条运行的命令（暂停 / 中止）在底部
    // 命令栏 WorkflowRunFooter 里，面板自己不再渲染。
    expect(wrapper.find('[data-action="workflow-view-snapshot"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-unattended"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-run-commands"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    // 底部条拆到 WorkflowRunFooter（挂在 ChatPanelContent 的最底部），
    // 面板自己不再渲染它。
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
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

  // 无人值守开关在底部命令栏 WorkflowRunFooter，头部没有它。
  it('keeps the mode chip out of the header (it lives in the footer)', async () => {
    const wrapper = mountPanel({ run: makeRun() })
    await flushPromises()
    expect(wrapper.find('[data-role="workflow-run-header"] [data-action="workflow-unattended"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-run-footer"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('opens on the execution timeline overview, not the chat message list', () => {
    const wrapper = mountPanel({ enabled: true, run: makeRun() })
    // 默认是执行时间轴（RunStructure）：不渲染聊天消息插槽，等用户点节点再进会话。
    expect(wrapper.find('.wf-structure').exists()).toBe(true)
    expect(wrapper.find('.messages-stub').exists()).toBe(false)
  })

  // 运行详情刷新（如从快照页返回后重新拉取）后仍是时间轴，不会被换成消息列表。
  it('keeps the timeline when the run detail is refreshed', async () => {
    const wrapper = mountPanel({ enabled: true, run: makeRun() })
    expect(wrapper.find('.wf-structure').exists()).toBe(true)
    await wrapper.setProps({ run: makeRun({ status: 'succeeded' }) })
    expect(wrapper.find('.wf-structure').exists()).toBe(true)
    expect(wrapper.find('.messages-stub').exists()).toBe(false)
    wrapper.unmount()
  })

  // 运行详情还没到时概览页用骨架屏占位，不再只显示一行「正在读取运行…」；
  // 读取失败那条文案保留在骨架之后的分支里。
  it('previews the overview with a skeleton while the run detail is loading', async () => {
    // 宿主还在查运行 id / 拉详情（run 还是 null，runLoading 为真）→ 骨架屏。
    const wrapper = mountPanel({ run: null, runLoading: true })
    expect(wrapper.find('.wf-run-loading .panel-skeleton').exists()).toBe(true)
    expect(wrapper.find('.wf-run-overview-empty').exists()).toBe(false)
    await wrapper.setProps({ run: makeRun(), runLoading: false })
    expect(wrapper.find('.wf-run-loading').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-run-header"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows the load-failed copy when resolving the run by session failed', () => {
    const wrapper = mountPanel({ run: null, resolveError: true })
    expect(wrapper.find('.wf-run-overview-empty').text()).toContain('workflow.run.loadFailed')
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
    const wrapper = mountPanel({
      run: makeRun({
        status: 'succeeded',
        doneNodes: 1,
        nodes: [
          { id: 'n1', runId: 'run-1', nodeId: 'n1', nodeName: '步骤一', iteration: 0, execSeq: 0, status: 'succeeded', sessionId: 'ns1', inputPrompt: '做一件事' },
        ],
        counts: { succeeded: 1, skipped: 0, paused: 0, pending: 0 },
      }),
      nodeChat: { nodeId: 'n1', name: '步骤一', sessionId: 'ns1' },
    })
    await flushPromises()

    // 提示词已经写成节点会话里的一条普通用户消息，状态条上不再有单独入口。
    expect(wrapper.find('[data-action="workflow-node-prompt"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-node-prompts"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 概览头部只讲整条运行：状态行 + 分段进度条 +「已完成 X / Y 节点」；明细不再单列。
  it('shows the segmented progress and the done/total node count in the overview header', async () => {
    const wrapper = mountPanel({
      run: makeRun({
        status: 'succeeded',
        totalNodes: 5,
        doneNodes: 4,
        skippedNodes: 1,
        round: 2,
        counts: { succeeded: 3, skipped: 1, paused: 1, pending: 0 },
      }),
    })
    await flushPromises()
    const bar = wrapper.find('[data-role="workflow-statusbar"]')
    expect(bar.find('.wf-ov-progress').exists()).toBe(true)
    expect(bar.find('.wf-ov-count').text()).toContain('已完成 4 / 5 节点')
    // 旧的分类明细（成功 N · 跳过 N …）已删：进度改成按节点数画的一条进度条。
    expect(wrapper.find('.wf-run-breakdown').exists()).toBe(false)
    wrapper.unmount()
  })

  // 「待开始」状态已删：初始输入改在点「运行」时的弹窗里填。运行面板不再有
  // 输入卡片，状态条上也没有「怎么开始」的提示。
  it('has no start card and no pending hint any more', async () => {
    const wrapper = mountPanel({ run: makeRun({ totalNodes: 2 }) })
    await flushPromises()
    expect(wrapper.find('[data-role="workflow-start-card"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-start"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="workflow-stage-hint"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // 状态条说明要写清「等你处理谁、为什么」。
  it('shows the paused node name and reason on the status bar', async () => {
    const wrapper = mountPanel({
      run: makeRun({
        status: 'paused',
        pausedCount: 1,
        nodes: [
          { id: 'exec-1', nodeId: 'n1', nodeName: '起草', iteration: 0, execSeq: 0, status: 'paused', error: 'no_handoff' },
        ],
      }),
    })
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
    const wrapper = mountPanel({
      run: makeRun({
        status: 'paused',
        totalNodes: 2,
        doneNodes: 1,
        nodeStatuses: { n1: 'succeeded', n2: 'pending' },
        nodes: [
          { id: 'exec-0', nodeId: 'n1', nodeName: '实施', iteration: 0, execSeq: 0, status: 'paused', error: '这一步不在暂停状态，不能提交交接卡' },
          { id: 'exec-1', nodeId: 'n1', nodeName: '实施', iteration: 1, execSeq: 0, status: 'succeeded', error: '' },
        ],
      }),
    })
    await flushPromises()
    const hint = wrapper.find('[data-role="workflow-stage-hint"]')
    expect(hint.text()).not.toContain('需要处理')
    wrapper.unmount()
  })

  // 概览视图不渲染消息列表，滑动切换会话的触摸监听就挂在概览容器上：
  // 事件转发给宿主（useSwipeSession 的判定在 ChatPanelContent 里）。
  it('forwards touch events from the overview container so swipe-to-switch works there', async () => {
    const wrapper = mountPanel({ run: makeRun() })
    await flushPromises()
    const overview = wrapper.find('.wf-run-overview')
    expect(overview.exists()).toBe(true)
    await overview.trigger('touchstart')
    await overview.trigger('touchend')
    expect(wrapper.emitted('swipe-touchstart')?.length).toBe(1)
    expect(wrapper.emitted('swipe-touchend')?.length).toBe(1)
    wrapper.unmount()
  })
})
