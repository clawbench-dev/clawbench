import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 初始输入在点「运行」时的弹窗里填（源码契约）：手动运行不再先建一条「待开始」
 * 的运行，点「运行」/ 在新建会话里选流程时，流程里有节点用到 {{input}} 就弹窗，
 * 填好（留空也行）带进创建请求直接开跑；没用到 input 的流程不弹窗直接开始。
 *
 * 为什么不 mount：ChatPanelContent / WorkflowCanvas 拉起整棵组件树，单独渲染
 * 不现实；这里钉的是「哪条路把输入送到哪个接口」这条接线，接错了就是静默不生效。
 */
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')
const CANVAS = readWebFile('src/components/workflow/WorkflowCanvas.vue')
const PANEL_RUN = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
const DRAWER = readWebFile('src/components/session/SessionDrawer.vue')
const DIALOG = readWebFile('src/components/workflow/startRunDialog.ts')
const API = readWebFile('src/components/workflow/api.ts')

describe('workflow initial input is asked in a dialog when the run starts', () => {
  it('the canvas run button starts directly without an input dialog', () => {
    expect(CANVAS).not.toMatch(/data-role="workflow-run-input"/)
    expect(CANVAS).not.toMatch(/runDialogOpen/)
    // 先弹窗（流程用到 input 才弹），再把填好的输入交给 startRun。
    expect(CANVAS).toMatch(/const input = await askWorkflowRunInput\(workflowUsesInput\.value\)/)
    expect(CANVAS).toMatch(/if \(input === null\) return/)
    expect(CANVAS).toMatch(/await startRun\(props\.workflowId, input\)/)
    expect(CANVAS).toMatch(/data-action="workflow-run"[\s\S]{0,400}@click="startRunNow"/)
  })

  // 运行会话里不再有输入卡片，也没有聊天输入栏。
  it('the overview never mounts the chat composer and has no start card', () => {
    expect(PANEL).not.toContain('workflowAwaitingInput')
    expect(PANEL).not.toContain('sendWorkflowInput')
    expect(PANEL).toMatch(/v-if="agentsList\.length > 0 && \(!isWorkflowSession \|\| workflowNode\) && !isReadOnlySession"/)
    expect(PANEL_RUN).not.toContain('WorkflowRunStartCard')
    expect(PANEL_RUN).not.toContain('workflow-run-start')
    expect(PANEL_RUN).not.toContain("status === 'pending'")
    expect(API).not.toContain('/api/workflow-runs/${encodeURIComponent(runId)}/start')
  })

  it('the dialog is only shown when some node uses {{input}}, and an empty answer still starts', () => {
    expect(DIALOG).toMatch(/if \(!usesInput\) return ''/)
    expect(DIALOG).toMatch(/allowEmpty: true/)
    expect(DIALOG).toMatch(/if \(input === null\) return null/)
    expect(DIALOG).toContain("t('workflow.run.startCardTitle')")
    expect(DIALOG).toContain("t('workflow.run.startRun')")
  })

  it('the session drawer asks the same dialog before starting a picked flow', () => {
    expect(DRAWER).toMatch(/askWorkflowRunInput\(usesInput === true\)/)
    expect(DRAWER).toMatch(/if \(input === null\) return/)
    expect(DRAWER).toMatch(/await startWorkflowRun\(workflowId, input\)/)
    expect(DRAWER).not.toContain("startWorkflowRun(workflowId, '')")
  })

  it('the picker forwards whether the flow uses input', () => {
    const picker = readWebFile('src/components/common/AgentSelectorDrawer.vue')
    expect(picker).toMatch(/handlePickWorkflow\(wf\.id, wf\.usesInput === true\)/)
    expect(picker).toMatch(/emit\('pick-workflow', workflowId, usesInput\)/)
  })
})
