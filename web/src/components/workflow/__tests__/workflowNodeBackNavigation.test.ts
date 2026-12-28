import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 工作流下钻页的返回登记守卫（源码断言式）。
 *
 * 工作流页签以前一条返回处理都没注册：节点会话、画布这两层下钻只有左上角
 * 返回按钮，内滑 / 安卓返回键落到「再滑一次退出应用」。
 */
describe('workflow drill-down back navigation', () => {
  const tab = readWebFile('src/components/workflow/WorkflowTab.vue')
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const chat = readWebFile('src/components/chat/ChatPanelContent.vue')

  it('canvas back handler is registered only while the canvas (drill-down) is open', () => {
    expect(tab).toMatch(/useFeatureBackHandler\(/)
    expect(tab).toMatch(/useFeatureBackHandler\(\s*'workflow',\s*\(\) => props\.active && \(!!editing\.value \|\| !!snapshotRunId\.value\),/)
  })

  it('canvas back reuses requestBack (the unsaved-changes guard), not a second leave path', () => {
    expect(canvas).toMatch(/defineExpose\(\{ requestBack, confirmLeave \}\)/)
    expect(tab).toMatch(/canvasRef\.value\?\.requestBack\?\.\(\)/)
    // 画布只暴露已有的离开守卫，不新写一套 save / discard 逻辑。
    expect(canvas.match(/async function requestBack\(/g)?.length ?? 0).toBe(1)
  })

  it('node chat view registers back to the overview only while it is showing', () => {
    expect(chat).toMatch(/useFeatureBackHandler\(\s*'workflow-node',\s*\(\) => props\.keyboardActive && isWorkflowSession\.value && !!workflowNode\.value,/)
  })

  it('node back closes the node view through the existing handler', () => {
    expect(chat).toMatch(/useFeatureBackHandler\([\s\S]{0,300}?closeWorkflowNode\(\)/)
  })
})
