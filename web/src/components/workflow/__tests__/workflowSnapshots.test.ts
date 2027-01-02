import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 工作流「历史快照」：运行会话头部第一行的「流程快照」在会话里就地展示只读快照
 * （复用 WorkflowCanvas 快照模式）；画布头部的「历史快照」按钮打开侧边面板，
 * 一条 = 一张图（按内容去重），可展开看关联的运行。
 */

const { mockListSnapshots } = vi.hoisted(() => ({ mockListSnapshots: vi.fn() }))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return { ...actual, listWorkflowSnapshots: mockListSnapshots }
})
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import WorkflowSnapshotPanel from '@/components/workflow/WorkflowSnapshotPanel.vue'

const graph = {
  version: 1,
  nodes: [
    { id: 'a', type: 'agent', name: '执行', agentId: 'ag', prompt: 'x' },
    { id: 'b', type: 'agent', name: '收尾', agentId: 'a1', prompt: '收尾' },
  ],
  edges: [{ id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } }],
}

function snapshot(overrides: Record<string, unknown> = {}) {
  return {
    key: 'k1',
    graph,
    nodeCount: 2,
    edgeCount: 1,
    agents: ['ag'],
    runCount: 2,
    firstUsedAt: '2026-01-01T10:00:00Z',
    lastUsedAt: '2026-01-02T10:00:00Z',
    runs: [
      { id: 'r2', status: 'succeeded', trigger: 'manual', sessionId: 's2', startedAt: '2026-01-02T10:00:00Z', finishedAt: '' },
      { id: 'r1', status: 'paused', trigger: 'cron', sessionId: 's1', startedAt: '2026-01-01T10:00:00Z', finishedAt: '' },
    ],
    ...overrides,
  }
}

function mountPanel() {
  return mount(WorkflowSnapshotPanel, { props: { workflowId: 'wf1' } })
}

describe('workflow snapshot panel', () => {
  beforeEach(() => {
    mockListSnapshots.mockReset()
  })

  it('lists one row per distinct graph and shows how many runs used it', async () => {
    mockListSnapshots.mockResolvedValue([snapshot()])
    const w = mountPanel()
    await flushPromises()
    expect(mockListSnapshots).toHaveBeenCalledWith('wf1')
    expect(w.findAll('.wf-snap-item')).toHaveLength(1)
    expect(w.find('.wf-snap-item').text()).toContain('workflow.snapshot.runCount')
    expect(w.find('.wf-snap-item').text()).toContain('workflow.list.nodeCount')
  })

  it('expands a snapshot to show its associated runs, and clicking a run opens that snapshot', async () => {
    mockListSnapshots.mockResolvedValue([snapshot()])
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.wf-snap-runs').exists()).toBe(false)

    await w.find('.wf-snap-expand').trigger('click')
    const runs = w.findAll('.wf-snap-run')
    expect(runs).toHaveLength(2)
    // 手动 / 定时 的触发文案都能翻出来
    expect(w.find('.wf-snap-runs').text()).toContain('workflow.snapshot.triggerManual')
    expect(w.find('.wf-snap-runs').text()).toContain('workflow.snapshot.triggerCron')

    await runs[1].trigger('click')
    expect(w.emitted('open-snapshot')?.[0]).toEqual([{ runId: 'r1', workflowId: 'wf1' }])
  })

  it('clicking the snapshot row opens the latest run of that snapshot', async () => {
    mockListSnapshots.mockResolvedValue([snapshot()])
    const w = mountPanel()
    await flushPromises()
    await w.find('.wf-snap-item-main').trigger('click')
    expect(w.emitted('open-snapshot')?.[0]).toEqual([{ runId: 'r2', workflowId: 'wf1' }])
  })

  it('shows the empty state when the flow has never run', async () => {
    mockListSnapshots.mockResolvedValue([])
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.wf-snap-list').exists()).toBe(false)
    expect(w.text()).toContain('workflow.snapshot.empty')
  })
})

describe('snapshot entry points and read-only page wiring (source contract)', () => {
  const structure = readWebFile('src/components/workflow/RunStructure.vue')
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const tab = readWebFile('src/components/workflow/WorkflowTab.vue')
  const app = readWebFile('src/App.vue')
  const chat = readWebFile('src/components/chat/ChatPanelContent.vue')

  it('the stage header carries the "flow snapshot" pill (the timeline tool row and footer entry are gone)', () => {
    expect(structure).not.toContain('RunGraph')
    // 时间轴顶部的工具行整个删掉；入口现在在头部第一行的胶囊上，底栏不再有它。
    expect(structure).not.toContain('workflow-view-snapshot')
    const header = readWebFile('src/components/workflow/WorkflowStageHeader.vue')
    expect(header).toContain('data-action="workflow-view-snapshot"')
    expect(header).toContain("emit('open-snapshot', { runId: props.run.id, workflowId: props.run.workflowId })")
    const footer = readWebFile('src/components/workflow/WorkflowRunFooter.vue')
    expect(footer).not.toContain('workflow-view-snapshot')
  })

  it('the run snapshot is shown inside the conversation, not by jumping to the workflow tab', () => {
    const panel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    expect(panel).toContain('@open-snapshot="$emit(\'open-snapshot\', $event)"')
    expect(chat).toContain('@open-snapshot="openWorkflowSnapshot"')
    // 快照视图复用工作流编辑画布（快照模式），在聊天面板里顶掉运行面板与消息列表。
    expect(chat).toContain('const WorkflowCanvas = defineAsyncComponent(')
    expect(chat).toMatch(/<WorkflowCanvas\s+v-if="workflowSnapshotOpen"[\s\S]{0,300}?:snapshot-run-id="workflowSnapshotRunId"/)
    expect(chat).toMatch(/<WorkflowRunPanel\s+v-else/)
    // 不再跨界面跳转：App 与请求队列里的那条旧链路整块删掉。
    expect(app).not.toContain('onOpenWorkflowSnapshot')
    expect(app).not.toContain('requestOpenSnapshot')
    expect(readWebFile('src/components/workflow/newRequest.ts')).not.toContain('openSnapshotRequest')
    expect(tab).not.toContain('openSnapshotRequest')
    // 快照视图里底栏不出现（它在概览页才有意义）。
    expect(chat).toMatch(/v-if="isWorkflowSession && !isReadOnlySession && !workflowSnapshotOpen"/)
  })

  it('the chat panel runs the single run-detail poller and feeds both the run panel and the snapshot canvas', () => {
    const panel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
    // 运行详情（按会话查 id + 事件驱动刷新）统一在聊天面板，面板与快照画布都读同一份。
    expect(chat).toContain("import { useRunPolling } from '@/components/workflow/useRunPolling'")
    expect(chat).toContain('const { run: workflowRun, loading: workflowRunLoading, reload: reloadWorkflowRun } =')
    expect(chat).toMatch(/useRunPolling\(workflowRunId, workflowRunPollingEnabled\)/)
    expect(chat).toMatch(/getRunBySession\(sessionId\)/)
    expect(chat).toContain(':run="workflowRun"')
    expect(chat).toContain(':snapshot-run="workflowRun"')
    // 运行面板自己不再拉取或订阅。
    expect(panel).not.toContain("import { useRunPolling }")
    expect(panel).not.toContain('getRunBySession')
    expect(panel).not.toContain('useWorkflowRunUpdates')
    // 画布在宿主喂了运行详情时不自拉、不自订。
    expect(canvas).toContain('snapshotRun?: WorkflowRun | null')
    expect(canvas).toMatch(/const hostManaged = computed\(\(\) => snapshotMode\.value && props\.snapshotRun !== undefined\)/)
    expect(canvas).toMatch(/if \(hostManaged\.value\) return/)
    expect(canvas).toMatch(/hostManaged\.value\s*\n\s*\? await waitForHostSnapshotRun\(\)/)
  })

  it('does not replay history when the run detail is cleared on session switch', () => {
    // 切会话时 workflowRun = null 会触发状态 watcher；空状态不是状态变化，不能 bump / 重放
    //（否则切到一条正在跑的运行会先把实时气泡换成历史快照）。
    expect(chat).toMatch(/watch\(\s*\(\) => \[workflowRun\.value\?\.status, workflowRun\.value\?\.pausedCount \?\? 0\],[\s\S]{0,200}?if \(!status\) return/)
  })

  it('does not hang on a skeleton when the host cannot get the run detail', () => {
    // 宿主拿不到运行详情（按会话查运行失败 / 没有运行）要能结束等待、显示失败；
    // 否则快照画布永远停在骨架屏。
    expect(chat).toContain(':snapshot-run-error=')
    expect(canvas).toContain('snapshotRunError?: boolean')
    expect(canvas).toMatch(/if \(props\.snapshotRunError\) return Promise\.resolve\(null\)/)
    expect(canvas).toMatch(/watch\(\(\) => props\.snapshotRunError/)
  })

  it('opening a snapshot from the conversation stays in the chat (back returns to the run overview)', () => {
    expect(chat).toMatch(/function openWorkflowSnapshot\(payload\) \{[\s\S]*?workflowSnapshotRunId\.value = payload\.runId/)
    expect(chat).toMatch(/function closeWorkflowSnapshot\(\) \{\s*workflowSnapshotRunId\.value = null/)
    expect(chat).toContain('@back="closeWorkflowSnapshot"')
    // 快照视图是下钻页：内滑 / 安卓返回键回运行总览。
    expect(chat).toMatch(/usePanelBack\('workflow-snapshot',\s*\{[\s\S]*?canGoBack: \(\) => workflowSnapshotOpen\.value,[\s\S]*?goBack: \(\) => closeWorkflowSnapshot\(\)/)
    // 换会话时快照视图一起收掉。
    expect(chat).toMatch(/workflowNode\.value = null\s*\n\s*workflowSnapshotRunId\.value = null/)
    // 快照页里点某次执行：就在这条运行会话里进那次执行的节点视图。
    // 先开节点视图、成功了才收快照页（找不到那次执行时不静默把用户丢回总览）。
    expect(chat).toMatch(/function openWorkflowExecution\(payload\) \{[\s\S]*?if \(!openWorkflowNode\(\{[\s\S]*?\}\)\) return[\s\S]*?workflowSnapshotRunId\.value = null/)
    expect(chat).toContain('@open-exec="openWorkflowExecution"')
    // 工作流页签里的快照页只剩「历史快照」面板这条入口。
    expect(tab).toContain('@open-snapshot="openSnapshot"')
    expect(tab).toContain('function closeSnapshot()')
  })

  it('the canvas in snapshot mode reads the run snapshot and locks every edit path', () => {
    expect(canvas).toContain('snapshotRunId?: string')
    expect(canvas).toContain('const snapshotMode = computed(() => !!props.snapshotRunId)')
    expect(canvas).toContain('const locked = computed(() => appOwned.value || snapshotMode.value)')
    // 快照页取的是运行详情里的 graph，不是流程当前的图
    expect(canvas).toMatch(/if \(snapshotMode\.value\) \{[\s\S]*?getRun\(props\.snapshotRunId/)
    // 头部在快照页里不出「保存 / 运行 / 检查 / 改名 / 作用域 / 快照面板」
    expect(canvas).toMatch(/v-if="!snapshotMode"\s+type="button"[\s\S]*?data-action="workflow-save"/)
    expect(canvas).toContain('v-if="!appOwned && !snapshotMode"')
    // 快照列表按钮本身也只在编辑页出现（快照页里不显示）
    expect(canvas).toMatch(/v-if="!snapshotMode"[\s\S]{0,200}?data-action="workflow-snapshots"/)
    // 快照页返回不走未保存守卫
    expect(canvas).toMatch(/if \(snapshotMode\.value \|\| !dirty\.value \|\| locked\.value\)/)
  })

  it('the snapshot list lives behind a header button that opens the side panel', () => {
    expect(canvas).toContain('data-action="workflow-snapshots"')
    expect(canvas).toContain('<WorkflowSnapshotPanel')
    expect(canvas).toContain(':workflow-id="workflowId"')
    expect(canvas).toContain('const showSnapshots = ref(false)')
  })
})

describe('opening a snapshot with unsaved edits on the canvas (source contract)', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const tab = readWebFile('src/components/workflow/WorkflowTab.vue')

  it('shares ONE leave guard between going back and going to a snapshot', () => {
    // 三选一弹窗只在 confirmLeave 里写一次；requestBack 复用它，不另写一份
    expect(canvas.match(/dialog\.confirm\(t\('workflow\.canvas\.unsavedDesc'\)/g)?.length ?? 0).toBe(1)
    expect(canvas).toMatch(/async function confirmLeave\(\): Promise<boolean>/)
    expect(canvas).toMatch(/async function requestBack\(\) \{\s*if \(await confirmLeave\(\)\) emit\('back'\)/)
    expect(canvas).toContain('defineExpose({ requestBack, confirmLeave })')
  })

  it('asks the editing canvas before switching to the snapshot page and stays put on cancel', () => {
    expect(tab).toMatch(/async function openSnapshot\([\s\S]*?canvasRef\.value\?\.confirmLeave\?\.\(\)[\s\S]*?if \(ok === false\) return/)
    // 取消（false）时在设置 snapshotRunId 之前就返回，编辑画布不会被卸载
    const fn = tab.slice(tab.indexOf('async function openSnapshot'), tab.indexOf('/** 快照页返回'))
    expect(fn.indexOf('confirmLeave')).toBeLessThan(fn.indexOf('snapshotRunId.value = payload.runId'))
  })
})

describe('snapshot page paints the state of the run that was opened (source contract)', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const node = readWebFile('src/components/workflow/WorkflowNode.vue')

  it('writes nodeStatuses of the opened run onto the nodes (not of other runs on the same snapshot)', () => {
    // 状态来源只能是 props.snapshotRunId 这一次运行的 nodeStatuses
    expect(canvas).toMatch(/runStatuses = run\n/)
    // 状态经 displayNodeStatus 映射后再落到节点上（已取消的运行里残留 paused 显示成 cancelled）。
    expect(canvas).toMatch(/function applyRunStatuses\(run[\s\S]*?displayNodeStatus/)
    expect(canvas).toMatch(/if \(snapshotMode\.value\) applyRunStatuses\(runStatuses\)/)
    expect(canvas).toMatch(/function applyRunStatuses[\s\S]*?data\.runStatus = s[\s\S]*?delete data\.runStatus/)
    // 同一张快照被多条运行用过：不按快照去拉别人的状态，也不合并
    expect(canvas).not.toContain('listWorkflowSnapshots(')
    expect(canvas).toMatch(/if \(!snapshotMode\.value \|\| props\.snapshotRunId !== run\.id\) return/)
  })

  it('refreshes the opened snapshot run from the workflow_run_update event (no timer)', () => {
    // 节点状态跟着后端广播的状态事件刷新；快照页只认自己那条运行。
    expect(canvas).toMatch(/useWorkflowRunUpdates\(\(update\) => \{[\s\S]{0,300}update\.run_id !== props\.snapshotRunId/)
    expect(canvas).toMatch(/async function refreshSnapshotRun\(\)/)
    expect(canvas).toContain('offRunUpdates()')
    // 旧的定时轮询已删除。
    expect(canvas).not.toContain('SNAPSHOT_POLL_MS')
    expect(canvas).not.toContain('scheduleSnapshotPoll')
    expect(canvas).not.toContain('stopSnapshotPoll')
  })

  it('the snapshot canvas node uses the shared waiting motion class', () => {
    expect(node).toContain(`'wf-waiting-surface': isWaiting`)
    expect(node).toMatch(/const isWaiting = computed\(\(\) => status\.value === 'paused'\)/)
  })
})

describe('entering an execution from the snapshot page (source contract)', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const tab = readWebFile('src/components/workflow/WorkflowTab.vue')
  const inspector = readWebFile('src/components/workflow/NodeInspector.vue')

  it('keeps the opened run detail and feeds the node executions to the inspector', () => {
    // 快照页把这次运行的详情留下来（含 nodes 执行记录），点节点时按节点过滤
    expect(canvas).toContain('const snapshotRunDetail = ref<WorkflowRun | null>(null)')
    expect(canvas).toMatch(/const selectedNodeExecutions = computed\([\s\S]*?nodeExecutions\(snapshotRunDetail\.value, selectedNodeId\.value\)/)
    // 只认打开的那条运行：WS 刷新时一起更新
    expect(canvas).toMatch(/refreshSnapshotRun[\s\S]*?snapshotRunDetail\.value = run/)
    expect(canvas).toContain(':executions="selectedNodeExecutions"')
    // 编辑页不传（undefined → 块不渲染）
    expect(canvas).toMatch(/if \(!snapshotMode\.value \|\| !selectedNodeId\.value\) return undefined/)
    // 点了某次执行：带 execId 交给宿主（不带 execId 会落到最近一次执行）
    expect(canvas).toMatch(/function onOpenExecution\(ex: NodeExecution\)[\s\S]*?emit\('open-exec', \{[\s\S]*?execId: ex\.execId/)
    expect(canvas).toContain('@open-exec="onOpenExecution"')
  })

  it('the tab switches to the run session and asks the chat panel for that execution', () => {
    expect(tab).toContain('@open-exec="openExecution"')
    expect(tab).toMatch(/async function openExecution\(payload[\s\S]*?requestOpenWorkflowNode\(\{[\s\S]*?sessionId: payload\.sessionId,[\s\S]*?execId: payload\.execId/)
    expect(tab).toMatch(/async function openExecution\(payload[\s\S]*?sessionIdentity\.switchSession\(payload\.sessionId, undefined, \{ includeArchived: true \}\)/)
    expect(tab).toMatch(/async function openExecution\(payload[\s\S]*?sessionIdentity\.openChatPanel\(\)/)
    // 已经在运行会话里不重复 switchSession（重载一遍）
    expect(tab).toMatch(/if \(sessionIdentity\.currentSessionId\.value !== payload\.sessionId\)/)
    // 归档 / 定时触发的运行会话不带 includeArchived 会 404 被当成会话没了
    expect(tab).toContain('includeArchived: true')
  })

  it('the inspector keeps executions in their own tab, one card per execution', () => {
    expect(inspector).toContain('data-role="workflow-node-executions"')
    expect(inspector).toContain('data-action="workflow-open-execution"')
    expect(inspector).toMatch(/:disabled="!ex\.sessionId"/)
    expect(inspector).toContain("emit('open-exec', ex)")
    // 执行记录是独立的页签（只快照页有），默认停在它上面，不和配置挤在一起
    expect(inspector).toContain("type NodeInspectorTab = 'basic' | 'advanced' | 'exec'")
    expect(inspector).toMatch(/const tab = ref<NodeInspectorTab>\(props\.executions \? 'exec' : 'basic'\)/)
    expect(inspector).toMatch(/props\.executions[\s\S]{0,120}\{ value: 'exec', label: t\('workflow\.node\.executions'/)
    // 卡片正文是这次执行的产出，长内容默认收起、点底部折叠条展开
    expect(inspector).toContain('v-html="outputHtml(ex.output)"')
    expect(inspector).toContain("data-action=\"workflow-toggle-exec\"")
    expect(inspector).toMatch(/isLongOutput\(ex\.output \|\| ''\)/)
  })
})
