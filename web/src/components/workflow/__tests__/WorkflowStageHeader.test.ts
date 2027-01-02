import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import WorkflowStageHeader from '@/components/workflow/WorkflowStageHeader.vue'
import type { WorkflowGraph, WorkflowRun } from '@/components/workflow/api'
import { readWebFile } from '@/testUtils/readWebFile'

const { mockStartHandoff, mockToastShow } = vi.hoisted(() => ({
  mockStartHandoff: vi.fn(),
  mockToastShow: vi.fn(),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: mockToastShow }) }))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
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
    mockStartHandoff.mockResolvedValue(undefined)
  })

  // ── 节点视图：只画「自己那条轴」 ──

  // 一条线 = 已跑过的上游 + 自己 + 已跑过的下游；并行的兄弟分支不出现。
  it('draws only the current node’s own line (siblings on other branches are absent)', () => {
    const w = mountHeader(makeRun())
    const ids = w.findAll('.wf-stage-chip').map((c) => c.attributes('data-node-id'))
    expect(ids).toContain('n1')
    expect(ids).toContain('n2')
    // 评审·文风 是并行的兄弟分支，不在这条线上。
    expect(ids).not.toContain('n3')
    // 当前节点高亮。
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-node-id')).toBe('n2')
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-status')).toBe('running')
    w.unmount()
  })

  // 当前节点还没交接：后面接一段渐隐虚线 + 「待定」。
  it('appends a faded dashed tail with the pending label while the step has not handed off', () => {
    const w = mountHeader(makeRun())
    expect(w.find('.wf-chain-dash').exists()).toBe(true)
    const unknown = w.find('[data-role="workflow-chain-unknown"]')
    expect(unknown.exists()).toBe(true)
    expect(unknown.text()).toBe('workflow.run.chainPending')
    w.unmount()
  })

  // 这一步已成功且下游跑过：轴变完整，没有「待定」。
  it('shows the full line without a pending tail once the step succeeded and downstream ran', () => {
    const run = makeRun({
      nodeStatuses: { n1: 'succeeded', n2: 'succeeded', n4: 'succeeded' },
      nodes: [
        { id: 'x1', runId: 'r1', nodeId: 'n1', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-n1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:00Z', finishedAt: '' },
        { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '评审·论据', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-n2', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:06Z', finishedAt: '' },
        { id: 'x4', runId: 'r1', nodeId: 'n4', nodeName: '收尾', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-n4', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:09Z', finishedAt: '' },
      ],
    })
    const w = mountHeader(run, { nodeId: 'n2', name: '评审·论据', execId: 'x2', sessionId: 's-n2' })
    expect(w.findAll('.wf-stage-chip').map((c) => c.attributes('data-node-id'))).toEqual(['n1', 'n2', 'n4'])
    expect(w.find('[data-role="workflow-chain-unknown"]').exists()).toBe(false)
    w.unmount()
  })

  // 已交接、唯一出边、目标还没跑：那个待执行节点补进轴里，后面再接「待定」。
  it('shows the single determined next step as a dim chip before the pending tail', () => {
    const run = makeRun({
      nodeStatuses: { n1: 'succeeded', n2: 'succeeded', n3: 'skipped', n4: 'pending' },
    })
    // n2 成功 → 唯一出边 n4（n4 还没跑过）。
    const w = mountHeader(run, { nodeId: 'n2', name: '评审·论据', execId: 'x2', sessionId: 's-n2' })
    const chips = w.findAll('.wf-stage-chip')
    const last = chips[chips.length - 1]
    expect(last.attributes('data-node-id')).toBe('n4')
    expect(last.attributes('data-status')).toBe('pending')
    expect(w.find('[data-role="workflow-chain-unknown"]').exists()).toBe(true)
    w.unmount()
  })

  // 循环：同一个节点跑几轮就有几格，格子带「第 N 轮」；默认收起，只露前后各 3 格。
  it('collapses a long looping line to the current node ±3 with a fold chip', async () => {
    const loopGraph: WorkflowGraph = {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '起草', x: 0, y: 0 },
        { id: 'b', type: 'agent', name: '评审', x: 200, y: 0 },
        { id: 'c', type: 'agent', name: '修改', x: 400, y: 0 },
      ],
      edges: [
        { id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } },
        { id: 'e2', from: 'b', to: 'c', condition: { type: 'none' } },
        { id: 'e3', from: 'c', to: 'a', condition: { type: 'none' }, label: '不通过', maxLoops: 3 },
      ],
    }
    const nodes = []
    for (let it = 0; it < 3; it += 1) {
      for (const id of ['a', 'b', 'c']) {
        nodes.push({
          id: `x-${id}-${it}`, runId: 'r1', nodeId: id, nodeName: id, nodeType: 'agent', agentId: 'ag', model: '',
          iteration: it, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: `s-${id}-${it}`, messageId: 0,
          inputPrompt: '', output: '', error: '', startedAt: `2026-01-01T00:0${it}:0${id === 'a' ? 1 : id === 'b' ? 2 : 3}Z`, finishedAt: '',
        })
      }
    }
    const run = makeRun({ graph: loopGraph, nodes, nodeStatuses: { a: 'succeeded', b: 'succeeded', c: 'running' } })
    const w = mountHeader(run, { nodeId: 'c', name: 'c', execId: 'x-c-2', sessionId: 's-c-2' })
    // 9 格、当前是最后一格：只露当前格 + 前面 3 格，前面折成「… 还有 5 个」。
    expect(w.findAll('.wf-stage-chip')).toHaveLength(4)
    const fold = w.find('[data-action="workflow-chain-expand"]')
    expect(fold.exists()).toBe(true)
    expect(fold.text()).toBe('workflow.run.chainFold:{"n":5}')
    // 当前格带「第 3 轮」。
    expect(w.find('.wf-stage-chip.is-viewed .wf-stage-tag').text()).toBe('workflow.run.round:{"n":3}')
    // 回边小字挂在轴尾。
    const loops = w.findAll('[data-role="workflow-stage-loop"]')
    expect(loops).toHaveLength(1)
    expect(loops[0].text()).toContain('workflow.run.stageLoopBack:{"node":"起草"}')
    // 展开后全部列出。
    await fold.trigger('click')
    expect(w.findAll('.wf-stage-chip')).toHaveLength(9)
    expect(w.find('[data-action="workflow-chain-collapse"]').exists()).toBe(true)
    w.unmount()
  })

  // 已取消的运行里残留的 paused 显示成「已取消」，不再催你。
  it('shows a leftover paused step as cancelled on a cancelled run', () => {
    const run = makeRun({
      status: 'cancelled',
      nodeStatuses: { n1: 'succeeded', n2: 'paused', n3: 'pending', n4: 'pending' },
      pausedCount: 0,
    })
    const w = mountHeader(run, { nodeId: 'n2', name: '评审·论据', execId: 'x2', sessionId: 's-n2' })
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-status')).toBe('cancelled')
    w.unmount()
  })

  // ── 概览视图 ──

  it('renders the overview header without a back button and with no stage strip', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    expect(w.find('[data-action="workflow-node-back"]').exists()).toBe(false)
    expect(w.find('.wf-stage-stepper').exists()).toBe(false)
    expect(w.find('[data-role="workflow-statusbar"]').exists()).toBe(true)
    expect(w.find('.wf-ov-progress').exists()).toBe(true)
    expect(w.find('.wf-ov-count').text()).toContain('workflow.run.progressCount')
    w.unmount()
  })

  // 「总耗时」在概览头部那一行：数值取服务端给的 elapsedMs（实际在跑的时间），
  // 没有值时不显示这一格。
  it('shows the total duration from elapsedMs in the overview header', () => {
    const w = mount(WorkflowStageHeader, {
      props: { run: makeRun({ status: 'succeeded', elapsedMs: 738000 }), viewed: null },
    })
    const el = w.find('[data-role="workflow-elapsed"]')
    expect(el.exists()).toBe(true)
    expect(el.text()).toContain('workflow.run.totalDuration')
    expect(el.text()).toContain('12.3m')
    w.unmount()
    const empty = mount(WorkflowStageHeader, { props: { run: makeRun({ elapsedMs: 0 }), viewed: null } })
    expect(empty.find('[data-role="workflow-elapsed"]').exists()).toBe(false)
    empty.unmount()
  })

  it('carries the flow-snapshot pill in the overview header and no run-level commands', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    const chip = w.find('[data-action="workflow-view-snapshot"]')
    expect(chip.exists()).toBe(true)
    expect(chip.classes()).toContain('wf-stage-snapshot')
    expect(chip.text()).toContain('workflow.run.viewSnapshot')
    // 无人值守开关在底部命令栏，不在头部。
    expect(w.find('[data-action="workflow-unattended"]').exists()).toBe(false)
    expect(w.find('[data-role="workflow-run-commands"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-pause"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    expect(w.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
    w.unmount()
  })

  it('emits open-snapshot with the run and workflow ids', async () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun({ workflowId: 'wf-9' }), viewed: null } })
    await w.find('[data-action="workflow-view-snapshot"]').trigger('click')
    expect(w.emitted('open-snapshot')).toEqual([[{ runId: 'r1', workflowId: 'wf-9' }]])
    w.unmount()
  })

  it('hides the snapshot pill when the run has no frozen graph', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun({ graph: undefined }), viewed: null } })
    expect(w.find('[data-action="workflow-view-snapshot"]').exists()).toBe(false)
    w.unmount()
  })

  it('has no snapshot pill in the node view (overview only)', () => {
    const w = mountHeader(makeRun())
    expect(w.find('[data-action="workflow-view-snapshot"]').exists()).toBe(false)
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
    const bar = w.find('[data-role="workflow-statusbar"]')
    expect(bar.attributes('data-tone')).toBe('waiting')
    expect(bar.find('.wf-run-dot').classes()).toContain('pulse')
    w.unmount()
  })

  // 分段进度条：一个节点一格（快照节点数），段间留断点，下面一行节点名；
  // 悬停提示带名字 + 状态 + 耗时。
  it('renders one progress segment per graph node with a break tick between them', () => {
    const w = mount(WorkflowStageHeader, { props: { run: makeRun(), viewed: null } })
    const segs = w.findAll('.wf-ov-seg')
    const classes = segs.map((s) => s.classes().find((c) => c.startsWith('is-')))
    expect(classes).toEqual(['is-succeeded', 'is-running', 'is-paused', 'is-pending'])
    expect(segs.map((s) => s.attributes('data-node-id'))).toEqual(['n1', 'n2', 'n3', 'n4'])
    // 段间 3 道断点；节点名与段一一对应。
    expect(w.findAll('.wf-ov-progress .wf-ov-tick')).toHaveLength(3)
    expect(w.findAll('.wf-ov-name').map((n) => n.text())).toEqual(['起草', '评审·论据', '评审·文风', '收尾'])
    expect(w.find('.wf-ov-count').text()).toBe('workflow.run.progressCount:{"done":1,"total":4}')
    w.unmount()
  })

  // 已取消的运行不把残留 paused 算成「已暂停」。
  it('presents a cancelled run as stopped-not-asking', () => {
    const w = mount(WorkflowStageHeader, {
      props: {
        run: makeRun({
          status: 'cancelled',
          nodeStatuses: { n1: 'succeeded', n2: 'paused', n3: 'pending', n4: 'pending' },
          pausedCount: 0,
        }),
        viewed: null,
      },
    })
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.cancelledHint')
    expect(w.find('.wf-ov-seg.is-paused').exists()).toBe(false)
    w.unmount()
  })

  // ── 提示横幅 ──

  // 横幅一律不缩进：两个视图都从最左排起。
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

  // 节点视图只讲这一步：没有整条运行的状态行，也没有整条运行的命令。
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

  // 你正在看旧节点、引擎已经走到下一步：提示横幅说明。
  it('explains when the engine has moved on from the viewed step', () => {
    const w = mountHeader(makeRun(), { nodeId: 'n1', name: '起草', execId: 'x1', sessionId: 's-n1' })
    const hint = w.find('[data-role="workflow-stage-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('workflow.run.stageViewingOther')
    w.unmount()
  })

  // 已暂停：横幅写固定提示（没有原因时），窄栏圆点变橙。
  it('surfaces the paused state on the viewed step', () => {
    const w = mountHeader(makeRun(), { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' })
    expect(w.find('[data-role="workflow-stage-badge"]').attributes('data-status')).toBe('paused')
    expect(w.find('.wf-stage-chip.is-viewed').attributes('data-status')).toBe('paused')
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.stageWaitingHint')
    w.unmount()
  })

  // 暂停时给「现在交接」按钮（带 v-tip），信息区是一条带图标的横幅。
  it('shows the handoff button with a tooltip and an info banner on pause', () => {
    const w = mountHeader(
      makeRun({ status: 'paused' }),
      { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' },
    )
    const hint = w.find('[data-role="workflow-stage-hint"]')
    const banner = hint.find('.wf-stage-hint-banner')
    expect(banner.exists()).toBe(true)
    expect(banner.find('.wf-stage-hint-icon').exists()).toBe(true)
    expect(banner.find('.wf-stage-hint-text').text()).toBe('workflow.run.stageWaitingHint')
    const commands = w.find('[data-role="workflow-run-commands"]')
    const btn = commands.find('[data-action="workflow-start-handoff"]')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('title')).toBe('workflow.run.startHandoffTip')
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

  // 节点视图里的中止也给一句提示。
  it('shows the cancelled hint in the node view too', () => {
    const w = mountHeader(makeRun({ status: 'cancelled' }), { nodeId: 'n3', name: '评审·文风', execId: 'x3', sessionId: 's-n3' })
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.cancelledHint')
    expect(w.find('[data-action="workflow-start-handoff"]').exists()).toBe(false)
    w.unmount()
  })

  // 概览视图的提示（暂停原因）与节点视图的提示共用同一条横幅。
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

  // 运行级暂停原因（没有 paused 节点，如运行超时 / 循环超限 / 调度停滞）：
  // 原来在结构视图顶部的红色横幅里，现在并进这条提示横幅，不再另起一条。
  it('shows the run-level pause reason in the hint banner when no node is waiting', () => {
    const w = mount(WorkflowStageHeader, {
      props: {
        run: makeRun({
          status: 'paused',
          waitReason: 'node',
          error: 'run_timeout',
          pausedCount: 0,
          nodeStatuses: { n1: 'succeeded', n2: 'succeeded', n3: 'skipped', n4: 'pending' },
          nodes: [{ ...makeRun().nodes[0], nodeId: 'n3', nodeName: '评审·文风', status: 'skipped', error: '' }],
        }),
        viewed: null,
      },
    })
    const hint = w.find('[data-role="workflow-stage-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('workflow.pauseReason.run_timeout')
    w.unmount()
  })

  it('keeps the generic paused hint when the run has no error', () => {
    const w = mount(WorkflowStageHeader, {
      props: {
        run: makeRun({
          status: 'paused',
          waitReason: 'manual',
          error: '',
          pausedCount: 0,
          nodeStatuses: { n1: 'succeeded', n2: 'succeeded', n3: 'skipped', n4: 'pending' },
          nodes: [{ ...makeRun().nodes[0], nodeId: 'n3', nodeName: '评审·文风', status: 'skipped', error: '' }],
        }),
        viewed: null,
      },
    })
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toBe('workflow.run.pausedHint')
    w.unmount()
  })

  it('shows the cancel reason (e.g. wait timeout) instead of the generic cancelled hint', () => {
    const w = mount(WorkflowStageHeader, {
      props: { run: makeRun({ status: 'cancelled', error: 'wait_timeout' }), viewed: null },
    })
    expect(w.find('[data-role="workflow-stage-hint"]').text()).toContain('workflow.pauseReason.wait_timeout')
    w.unmount()
  })

  // ── 轴上格子的交互 ──

  // 点轴上另一个已执行过的节点 → 打开它的会话（带上那次执行的 execId）。
  it('emits open-node when another executed step on the line is clicked', async () => {
    const w = mountHeader(makeRun())
    const chip = w.find('.wf-stage-chip[data-node-id="n1"]')
    expect(chip.element.tagName).toBe('BUTTON')
    await chip.trigger('click')
    expect(w.emitted('open-node')?.[0]).toEqual([{ nodeId: 'n1', name: '起草', execId: 'x1' }])
    w.unmount()
  })

  // 还没跑过的节点（没有会话）不是按钮，点了也不发事件。
  it('does not make unexecuted steps clickable', () => {
    const run = makeRun({ nodeStatuses: { n1: 'succeeded', n2: 'succeeded', n3: 'skipped', n4: 'pending' } })
    const w = mountHeader(run, { nodeId: 'n2', name: '评审·论据', execId: 'x2', sessionId: 's-n2' })
    const chip = w.find('.wf-stage-chip[data-node-id="n4"]')
    expect(chip.element.tagName).toBe('SPAN')
    expect(chip.attributes('data-action')).toBeUndefined()
    w.unmount()
  })

  // 窄栏：收成一行「节点名」胶囊，点一下展开竖着看这条轴。
  it('toggles the vertical chain sheet on narrow panes', async () => {
    const w = mountHeader(makeRun())
    expect(w.find('[data-role="workflow-stage-sheet"]').exists()).toBe(false)
    const pill = w.find('[data-action="workflow-stage-toggle"]')
    expect(pill.find('.wf-stage-msub').text()).toBe('评审·论据')
    await pill.trigger('click')
    const sheet = w.find('[data-role="workflow-stage-sheet"]')
    expect(sheet.exists()).toBe(true)
    expect(sheet.findAll('.wf-stage-chip')).toHaveLength(2)
    await pill.trigger('click')
    expect(w.find('[data-role="workflow-stage-sheet"]').exists()).toBe(false)
    w.unmount()
  })
})
