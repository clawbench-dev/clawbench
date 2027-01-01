import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import WorkflowStageHeader from '@/components/workflow/WorkflowStageHeader.vue'
import type { WorkflowGraph, WorkflowRun } from '@/components/workflow/api'
import { readWebFile } from '@/testUtils/readWebFile'

const { mockSetRunUnattended, mockStartHandoff, mockToastShow } = vi.hoisted(() => ({
  mockSetRunUnattended: vi.fn(),
  mockStartHandoff: vi.fn(),
  mockToastShow: vi.fn(),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    setRunUnattended: mockSetRunUnattended,
    startHandoff: mockStartHandoff,
  }
})

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }) }
})

const graph: WorkflowGraph = {
  version: 1,
  nodes: [
    { id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 },
    { id: 'n2', type: 'agent', name: '评审·论据', x: 200, y: 0 },
    { id: 'n3', type: 'agent', name: '评审·文风', x: 200, y: 80 },
    { id: 'n4', type: 'agent', name: '收尾', x: 400, y: 40 },
  ],
  edges: [
    { id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } },
    { id: 'e2', from: 'n1', to: 'n3', condition: { type: 'none' } },
    { id: 'e3', from: 'n2', to: 'n4', condition: { type: 'none' } },
    { id: 'e4', from: 'n3', to: 'n4', condition: { type: 'none' } },
  ],
}

function makeRun(over: Partial<WorkflowRun> = {}): WorkflowRun {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    projectId: 0,
    input: '',
    status: 'running',
    waitReason: '',
    trigger: 'manual',
    sessionId: 's1',
    totalNodes: 4,
    doneNodes: 1,
    skippedNodes: 0,
    currentNode: '',
    round: 0,
    error: '',
    startedAt: '',
    finishedAt: '',
    graph,
    nodes: [
      { id: 'x1', runId: 'r1', nodeId: 'n1', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-n1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:00Z', finishedAt: '2026-01-01T00:00:05Z' },
      { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '评审·论据', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'running', sessionId: 's-n2', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:06Z', finishedAt: '' },
      { id: 'x3', runId: 'r1', nodeId: 'n3', nodeName: '评审·文风', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'paused', sessionId: 's-n3', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:06Z', finishedAt: '' },
    ],
    nodeStatuses: { n1: 'succeeded', n2: 'running', n3: 'paused', n4: 'pending' },
    ...over,
  }
}

function mountHeader(run: WorkflowRun, viewed = { nodeId: 'n2', name: '评审·论据', execId: 'x2', sessionId: 's-n2' }) {
  return mount(WorkflowStageHeader, { props: { run, viewed } })
}

describe('WorkflowStageHeader', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSetRunUnattended.mockResolvedValue(undefined)
    mockStartHandoff.mockResolvedValue(undefined)
  })

  // 一列 = 一个阶段：并行节点同列，列数 = 图的分层数。
  it('renders one column per stage with parallel nodes in the same column', () => {
    const w = mountHeader(makeRun())
    const cols = w.findAll('.wf-stage-col')
    expect(cols).toHaveLength(3)
    expect(cols[1].findAll('.wf-stage-chip')).toHaveLength(2)
    expect(w.findAll('.wf-stage-chip[data-node-id="n3"]').length).toBeGreaterThan(0)
    w.unmount()
  })

  // 状态并进阶段条：下面那行状态不再单起一行，正在跑的那一格整格呼吸 + 状态圆点。
  it('shows the viewed step status on the stage strip, without a separate status line', () => {
    const w = mountHeader(makeRun())
    expect(w.find('.wf-stage-line').exists()).toBe(false)
    expect(w.find('.wf-stage-name').exists()).toBe(false)
    expect(w.find('.wf-stage-meta').exists()).toBe(false)
    // 状态圆点只剩窄栏胶囊里那一颗，不再单独起一行。
    expect(w.findAll('[data-role="workflow-stage-badge"]')).toHaveLength(1)
    expect(w.find('.wf-stage-mprogress [data-role="workflow-stage-badge"]').attributes('data-status')).toBe('running')
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-node-id')).toBe('n2')
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-status')).toBe('running')
    expect(w.text()).toContain('workflow.run.stageParallelShort:{"n":2}')
    w.unmount()
  })

  // 窄栏收成一行：状态圆点长在胶囊按钮上，文字仍只写「第 N / M 阶段 · 节点名」。
  it('puts the status dot into the narrow bar pill', () => {
    const w = mountHeader(makeRun())
    const pill = w.find('[data-action="workflow-stage-toggle"]')
    expect(pill.find('.wf-stage-mdot').attributes('data-status')).toBe('running')
    expect(pill.attributes('data-status')).toBe('running')
    expect(pill.find('.wf-stage-mlabel').text()).toBe('workflow.run.stageCompact:{"n":2,"total":3}')
    expect(pill.find('.wf-stage-msub').text()).toBe('评审·论据 · workflow.run.stageParallelShort:{"n":2}')
    w.unmount()
  })

  // 没走的分支留在原位划掉（data-status=skipped，名字走删除线）；还没轮到的是 pending。
  it('keeps skipped branches in place and marks pending nodes', () => {
    const w = mountHeader(makeRun({ nodeStatuses: { n1: 'succeeded', n2: 'running', n3: 'skipped', n4: 'pending' } }))
    const skipped = w.find('.wf-stage-chip[data-node-id="n3"]')
    expect(skipped.attributes('data-status')).toBe('skipped')
    expect(skipped.find('.wf-stage-chip-name').text()).toBe('评审·文风')
    expect(w.find('.wf-stage-chip[data-node-id="n4"]').attributes('data-status')).toBe('pending')
    w.unmount()
  })

  // 你正在看旧节点、引擎已经走到下一步：下面多一行说明（当前格已经是黄色 + 圆点）。
  it('explains when the engine has moved on from the viewed step', () => {
    const w = mountHeader(makeRun(), { nodeId: 'n1', name: '起草', execId: 'x1', sessionId: 's-n1' })
    const hint = w.find('[data-role="workflow-stage-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('workflow.run.stageViewingOther')
    expect(w.find('.wf-stage-chip[data-node-id="n2"]').attributes('data-status')).toBe('running')
    w.unmount()
  })

  // 已暂停：提示行照旧（原因是节点 error，没有就退回固定提示），窄栏圆点变橙。
  it('surfaces the paused state on the viewed step', () => {
    const w = mountHeader(makeRun(), { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' })
    expect(w.find('[data-role="workflow-stage-badge"]').attributes('data-status')).toBe('paused')
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-status')).toBe('paused')
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.stageWaitingHint')
    w.unmount()
  })

  // 暂停时只有一个「现在交接」按钮（「继续」已删：想接着聊直接在下面输入框说），
  // 信息区是一条带图标的横幅，按钮带 v-tip 说明；按钮在头部右侧的命令组里。
  it('shows one handoff button with a tooltip and an info banner on pause', () => {
    const w = mountHeader(
      makeRun({ status: 'paused' }),
      { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' },
    )
    const hint = w.find('[data-role="workflow-stage-hint"]')
    const banner = hint.find('.wf-stage-hint-banner')
    expect(banner.exists()).toBe(true)
    expect(banner.find('.wf-stage-hint-icon').exists()).toBe(true)
    expect(banner.find('.wf-stage-hint-text').text()).toBe('workflow.run.stageWaitingHint')
    expect(w.find('[data-action="workflow-resume-node"]').exists()).toBe(false)
    const commands = w.find('[data-role="workflow-run-commands"]')
    const btn = commands.find('[data-action="workflow-start-handoff"]')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('title')).toBe('workflow.run.startHandoffTip')
    w.unmount()
  })

  // 横幅一律不缩进：两个视图都从最左排起（不跟返回圆钮 / 阶段条对齐）。
  it('never indents the hint banner', () => {
    const overview = mount(WorkflowStageHeader, { props: { run: makeRun({ status: 'paused' }), viewed: null } })
    expect(overview.find('[data-role="workflow-stage-hint"]').classes()).not.toContain('is-indented')
    overview.unmount()
    const nodeView = mountHeader(makeRun({ status: 'paused' }), { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' })
    expect(nodeView.find('[data-role="workflow-stage-hint"]').classes()).not.toContain('is-indented')
    nodeView.unmount()
    const src = readWebFile('src/components/workflow/WorkflowStageHeader.vue')
    const rule = src.match(/^\.wf-stage-hint\s*\{([^}]*)\}/m)?.[1] ?? ''
    expect(rule).not.toMatch(/padding-left/)
  })

  // 节点视图只讲这一步：没有整条运行的状态行，也没有整条运行的命令（暂停/继续/中止）。
  it('keeps the node view to this step only: no run status line, no run-level commands', () => {
    const w = mountHeader(makeRun())
    expect(w.find('[data-role="workflow-statusbar"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    // 这一步暂停了才有「现在交接」，那是本步的事。
    const paused = mountHeader(
      makeRun({ status: 'paused' }),
      { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' },
    )
    expect(paused.find('[data-action="workflow-start-handoff"]').exists()).toBe(true)
    expect(paused.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    paused.unmount()
    w.unmount()
  })

  // 概览视图的状态行只留状态 + 轮次 + 进度明细：「当前节点」和「N 个已暂停」都不再重复。
  it('drops the duplicated current node and paused count from the overview status line', () => {
    const w = mount(WorkflowStageHeader, {
      props: { run: makeRun({ status: 'paused', pausedCount: 2, currentNode: '评审·论据' }), viewed: null },
    })
    const bar = w.find('[data-role="workflow-statusbar"]')
    expect(bar.exists()).toBe(true)
    expect(bar.text()).not.toContain('评审·论据')
    expect(w.find('[data-role="workflow-run-paused-count"]').exists()).toBe(false)
    expect(w.find('.wf-run-breakdown').exists()).toBe(true)
    w.unmount()
  })

  // 节点视图已暂停且有原因：横幅写「这一步已暂停：原因。在下方输入框回复，或点「现在交接」」。
  it('puts the pause reason into the node-view banner', () => {
    const run = makeRun({ status: 'paused' })
    run.nodes![2].error = 'stopped_by_user'
    const w = mountHeader(run, { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' })
    expect(w.find('[data-role="workflow-stage-hint"]').text())
      .toBe('workflow.run.stageStoppedHint:{"reason":"workflow.pauseReason.stopped_by_user:{}"}')
    w.unmount()
  })

  // ── 概览视图（viewed 为空）：同一个头部，概览页没有返回按钮 ──
  it('renders the overview header without a back button and highlights the node the engine is on', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    expect(w.find('[data-action="workflow-node-back"]').exists()).toBe(false)
    // 概览高亮引擎现在停的那一步（n2 running）。
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-node-id')).toBe('n2')
    expect(w.find('[data-role="workflow-statusbar"]').exists()).toBe(true)
    w.unmount()
  })

  it('carries the unattended chip in the top row and no run-level commands (they live in the footer)', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    const chip = w.find('[data-action="workflow-unattended"]')
    expect(chip.exists()).toBe(true)
    expect(chip.classes()).toContain('wf-stage-mode')
    expect(chip.attributes('aria-pressed')).toBe('false')
    expect(w.find('[data-role="workflow-run-commands"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    w.unmount()
  })

  it('toggles the unattended mode from the top-row chip and asks the host to refresh', async () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    await w.find('[data-action="workflow-unattended"]').trigger('click')
    await flushPromises()
    expect(mockSetRunUnattended).toHaveBeenCalledWith('r1', true)
    expect(w.emitted('refresh')).toHaveLength(1)
    expect(mockToastShow).toHaveBeenCalledWith('workflow.run.unattendedOnToast', expect.objectContaining({ type: 'success' }))
    w.unmount()
  })

  it('toasts "off" when turning unattended back off', async () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun({ unattended: true }), viewed: null } })
    await w.find('[data-action="workflow-unattended"]').trigger('click')
    await flushPromises()
    expect(mockSetRunUnattended).toHaveBeenCalledWith('r1', false)
    expect(mockToastShow).toHaveBeenCalledWith('workflow.run.unattendedOffToast', expect.objectContaining({ type: 'success' }))
    w.unmount()
  })

  it('does not toast when the toggle request fails', async () => {
    mockSetRunUnattended.mockRejectedValueOnce(new Error('boom'))
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    await w.find('[data-action="workflow-unattended"]').trigger('click')
    await flushPromises()
    expect(mockToastShow).not.toHaveBeenCalled()
    expect(w.emitted('refresh')).toBeUndefined()
    w.unmount()
  })

  it('disables the unattended chip once the run is finished, keeps it on a cancelled run', () => {
    const done = mount(WorkflowStageHeader, { props: { run: makeRun({ status: 'succeeded' }), viewed: null } })
    expect(done.find('[data-action="workflow-unattended"]').attributes('disabled')).toBeDefined()
    done.unmount()
    const cancelled = mount(WorkflowStageHeader, { props: { run: makeRun({ status: 'cancelled' }), viewed: null } })
    expect(cancelled.find('[data-action="workflow-unattended"]').attributes('disabled')).toBeUndefined()
    cancelled.unmount()
  })

  it('has no unattended chip in the node view (overview only)', () => {
    const w = mountHeader(makeRun())
    expect(w.find('[data-action="workflow-unattended"]').exists()).toBe(false)
    w.unmount()
  })

  it('keeps no run-level command group in the header on any status', () => {
    for (const status of ['running', 'paused', 'cancelled', 'succeeded']) {
      const w = mount(WorkflowStageHeader, { props: { run: makeRun({ status }), viewed: null } })
      expect(w.find('[data-role="workflow-run-commands"]').exists(), status).toBe(false)
      w.unmount()
    }
  })

  // 部分暂停（运行还在跑、有节点停住等你处理）：状态词是「部分暂停 · 等你处理」。
  it('labels a partially paused run as waiting', () => {
    const w = mount(WorkflowStageHeader, {
      props: { run: makeRun({ status: 'running', pausedCount: 1, phase: 'waiting' }), viewed: null },
    })
    expect(w.find('.wf-run-status-text').text()).toBe('workflow.status.waiting')
    // 状态点要呼吸：data-tone 按 phase（waiting）走，不是按 status（running）。
    const bar = w.find('[data-role="workflow-statusbar"]')
    expect(bar.attributes('data-tone')).toBe('waiting')
    expect(bar.find('.wf-run-dot').classes()).toContain('pulse')
    w.unmount()
  })

  // 部分暂停的节点视图：这一步停住、别的分支还在跑 → 给「现在交接」与「继续这一步」。
  it('offers handoff and resume-step in the node view while other branches still run', () => {
    const w = mountHeader(
      makeRun({ status: 'running', pausedCount: 1, phase: 'waiting' }),
      { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' },
    )
    expect(w.find('[data-action="workflow-start-handoff"]').exists()).toBe(true)
    expect(w.find('[data-action="workflow-resume-step"]').exists()).toBe(true)
    w.unmount()
  })

  // 取消后的展示口径：提示横幅、进度明细不把残留 paused 算成「已暂停」、阶段格显示「已取消」、
  // 概览不高亮任何一格（引擎没停在任何一步）。
  it('presents a cancelled run as stopped-not-asking', () => {
    const w = mount(WorkflowStageHeader, {
      props: {
        run: makeRun({
          status: 'cancelled',
          nodeStatuses: { n1: 'succeeded', n2: 'paused', n3: 'pending', n4: 'pending' },
          nodes: [
            { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '评审·论据', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'paused', sessionId: 's-n2', messageId: 0, inputPrompt: '', output: '', error: 'cancelled', startedAt: '', finishedAt: '' },
          ],
          pausedCount: 0,
        }),
        viewed: null,
      },
    })
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.cancelledHint')
    const breakdown = w.find('.wf-run-breakdown').text()
    expect(breakdown).not.toContain('已暂停 1')
    expect(w.find('.wf-stage-chip[data-node-id="n2"]').attributes('data-status')).toBe('cancelled')
    expect(w.find('.wf-stage-chip.is-viewed').exists()).toBe(false)
    w.unmount()
  })

  // 窄栏胶囊（手机 / 窄窗格）：已取消的运行没有「现在停在哪一步」，胶囊写整条
  // 运行的状态「已取消」，不能退回第一格写成「还没轮到」。
  it('does not show the first stage as not-reached on a cancelled overview (narrow bar)', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun({ status: 'cancelled' }), viewed: null } })
    const btn = w.find('[data-action="workflow-stage-toggle"]')
    expect(btn.attributes('data-status')).toBe('cancelled')
    expect(btn.attributes('title')).toBe('workflow.status.cancelled')
    expect(btn.find('.wf-stage-msub').text()).toBe('')
    w.unmount()
  })

  // 节点视图里的中止也给一句提示（命令组不在节点视图给「继续」）。
  it('shows the cancelled hint in the node view too', () => {
    const w = mountHeader(makeRun({ status: 'cancelled' }), { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' })
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.cancelledHint')
    expect(w.find('[data-action="workflow-start-handoff"]').exists()).toBe(false)
    w.unmount()
  })

  // 概览视图的提示（暂停原因 / 待开始提示）与节点视图的提示共用同一条横幅。
  it('shows the paused-node hint banner in the overview', () => {
    const w = mount(WorkflowStageHeader, {
      props: {
        run: makeRun({
          status: 'paused',
          pausedCount: 1,
          nodes: [
            { id: 'x3', runId: 'r1', nodeId: 'n3', nodeName: '评审·文风', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'paused', sessionId: 's-n3', messageId: 0, inputPrompt: '', output: '', error: 'no_handoff', startedAt: '', finishedAt: '' },
          ],
          nodeStatuses: { n1: 'succeeded', n2: 'succeeded', n3: 'paused', n4: 'pending' },
        }),
        viewed: null,
      },
    })
    const hint = w.find('[data-role="workflow-stage-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.attributes('data-tone')).toBe('waiting')
    w.unmount()
  })

  // 点阶段条里另一个已执行过的节点 → 打开它的会话（带上那次执行的 execId）。
  it('emits open-node when another executed step is clicked', async () => {
    const w = mountHeader(makeRun())
    const chip = w.find('.wf-stage-col .wf-stage-chip[data-node-id="n1"]')
    expect(chip.element.tagName).toBe('BUTTON')
    await chip.trigger('click')
    expect(w.emitted('open-node')?.[0]).toEqual([{ nodeId: 'n1', name: '起草', execId: 'x1' }])
    w.unmount()
  })

  // 没执行过的节点（没有会话）不是按钮，点了也不发事件。
  it('does not make unexecuted steps clickable', () => {
    const w = mountHeader(makeRun())
    const chip = w.find('.wf-stage-col .wf-stage-chip[data-node-id="n4"]')
    expect(chip.element.tagName).toBe('SPAN')
    expect(chip.attributes('data-action')).toBeUndefined()
    w.unmount()
  })

  // 回边（循环）不画线：只在阶段条尾部挂一行小字，跑过的那条变黄。
  it('lists loop back edges as a short line at the end of the strip', () => {
    const loopGraph: WorkflowGraph = {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '起草', x: 0, y: 0 },
        { id: 'b', type: 'agent', name: '评审', x: 200, y: 0 },
      ],
      edges: [
        { id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } },
        { id: 'e2', from: 'b', to: 'a', condition: { type: 'none' }, label: '不通过', maxLoops: 3 },
      ],
    }
    const w = mountHeader(
      makeRun({
        graph: loopGraph,
        nodes: [
          { id: 'y1', runId: 'r1', nodeId: 'a', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-a1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:00Z', finishedAt: '' },
          { id: 'y2', runId: 'r1', nodeId: 'b', nodeName: '评审', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-b1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:01Z', finishedAt: '' },
          { id: 'y3', runId: 'r1', nodeId: 'a', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 1, attempt: 0, execSeq: 0, status: 'running', sessionId: 's-a2', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:02Z', finishedAt: '' },
        ],
        nodeStatuses: { a: 'running', b: 'succeeded' },
      }),
      { nodeId: 'a', name: '起草', execId: 'y3', sessionId: 's-a2' },
    )
    const loops = w.findAll('[data-role="workflow-stage-loop"]')
    expect(loops).toHaveLength(1)
    expect(loops[0].text()).toContain('workflow.run.stageLoopBack:{"node":"起草"}')
    // 起草已经跑到第 2 轮 → 这条回边走过了。
    expect(loops[0].classes()).toContain('is-fired')
    // 跑过不止一轮的格挂「第 N 轮」。
    expect(w.find('.wf-stage-chip[data-node-id="a"] .wf-stage-tag').text()).toBe('workflow.run.round:{"n":2}')
    w.unmount()
  })

  // 窄栏那一行：点一下展开竖着的阶段列表（每阶段一行），再点收起。
  it('toggles the vertical stage sheet on narrow panes', async () => {
    const w = mountHeader(makeRun())
    expect(w.find('[data-role="workflow-stage-sheet"]').exists()).toBe(false)
    await w.find('[data-action="workflow-stage-toggle"]').trigger('click')
    const sheet = w.find('[data-role="workflow-stage-sheet"]')
    expect(sheet.exists()).toBe(true)
    expect(sheet.findAll('.wf-stage-sheet-row')).toHaveLength(3)
    await w.find('[data-action="workflow-stage-toggle"]').trigger('click')
    expect(w.find('[data-role="workflow-stage-sheet"]').exists()).toBe(false)
    w.unmount()
  })
})
