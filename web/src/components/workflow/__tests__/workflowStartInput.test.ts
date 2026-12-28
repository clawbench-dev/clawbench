import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 初始输入改在运行会话里填（源码契约）：手动运行建出来先停在 pending，画布
 * 上不再弹输入框；运行会话的输入栏把这段话交给 POST /api/workflow-runs/{id}/start。
 *
 * 为什么不 mount：ChatPanelContent 拉起整棵聊天树，单独渲染不现实；这里钉的是
 * 「哪条路把输入送到哪个接口」这条接线，接错了就是静默不生效。
 */
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')
const CANVAS = readWebFile('src/components/workflow/WorkflowCanvas.vue')
const PANEL_RUN = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
const START_CARD = readWebFile('src/components/workflow/WorkflowRunStartCard.vue')
const API = readWebFile('src/components/workflow/api.ts')

describe('workflow initial input lives in the run session', () => {
  it('the canvas run button starts directly without an input dialog', () => {
    expect(CANVAS).not.toMatch(/data-role="workflow-run-input"/)
    expect(CANVAS).not.toMatch(/runDialogOpen/)
    expect(CANVAS).toMatch(/await startRun\(props\.workflowId, ''\)/)
    expect(CANVAS).toMatch(/data-action="workflow-run"[\s\S]{0,400}@click="startRunNow"/)
  })

  // 概览页不再挂聊天输入栏：待开始时的初始输入是时间轴最上方的一张内联卡片。
  it('the overview never mounts the chat composer; the start card posts the input to /start', () => {
    expect(PANEL).not.toContain('workflowAwaitingInput')
    expect(PANEL).not.toContain('sendWorkflowInput')
    expect(PANEL).toMatch(/v-if="agentsList\.length > 0 && \(!isWorkflowSession \|\| workflowNode\) && !isReadOnlySession"/)
    expect(START_CARD).toContain("data-action=\"workflow-run-start\"")
    expect(START_CARD).toMatch(/async function start\(input = text\.value\.trim\(\)\)/)
    expect(START_CARD).toMatch(/await startPendingRun\(props\.run\.id, input\)/)
    expect(START_CARD).toContain('data-action="workflow-run-start-empty"')
    expect(START_CARD).toMatch(/function startEmpty\(\) \{\s*void start\(''\)/)
    expect(API).toMatch(/\/api\/workflow-runs\/\$\{encodeURIComponent\(runId\)\}\/start/)
  })

  it('the start card sits at the top of the timeline while the run is pending', () => {
    expect(PANEL_RUN).toMatch(/<WorkflowRunStartCard[\s\S]{0,200}run\.status === 'pending'/)
    // 状态条和底部命令栏上都不再有开始按钮。
    expect(PANEL_RUN).not.toContain('data-action="workflow-run-start"')
  })

  it('the session drawer no longer starts a run with an empty input silently', () => {
    const drawer = readWebFile('src/components/session/SessionDrawer.vue')
    expect(drawer).toMatch(/startWorkflowRun\(workflowId, ''\)/)
    // 建出来的运行停在待开始（后端不自动 StartRun），由运行会话里的输入框开跑。
    expect(drawer).toMatch(/待开始/)
  })
})
