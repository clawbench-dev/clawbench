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
    // usePanelBack folds the visibility check in, so `active` is a separate
    // callback rather than being hand-written into the predicate.
    expect(tab).toMatch(/usePanelBack\(/)
    expect(tab).toMatch(/usePanelBack\('workflow',\s*\{[\s\S]*?active: \(\) => props\.active,[\s\S]*?canGoBack: \(\) => !!editing\.value \|\| !!snapshotRunId\.value,/)
  })

  it('canvas back reuses requestBack (the unsaved-changes guard), not a second leave path', () => {
    expect(canvas).toMatch(/defineExpose\(\{ requestBack, confirmLeave \}\)/)
    expect(tab).toMatch(/canvasRef\.value\?\.requestBack\?\.\(\)/)
    // 画布只暴露已有的离开守卫，不新写一套 save / discard 逻辑。
    expect(canvas.match(/async function requestBack\(/g)?.length ?? 0).toBe(1)
  })

  it('node chat view registers back to the overview only while it is showing', () => {
    expect(chat).toMatch(/usePanelBack\('workflow-node',\s*\{[\s\S]*?active: \(\) => props\.keyboardActive,[\s\S]*?canGoBack: \(\) => isWorkflowSession\.value && !!workflowNode\.value,/)
  })

  it('node back closes the node view through the existing handler', () => {
    expect(chat).toMatch(/usePanelBack\('workflow-node'[\s\S]{0,300}?closeWorkflowNode\(\)/)
  })

  it('the canvas check list answers the back press before the canvas leaves', () => {
    // The list floats over the canvas with its own backdrop. Without a handler
    // the press ran requestBack() and raised the leave-confirmation while the
    // list was still on screen.
    expect(canvas).toMatch(/registerBackHandler\(\{\s*id: 'workflow-issues',[\s\S]*?tier: 'inFlow',/)
  })
})
