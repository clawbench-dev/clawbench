import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 条件边必须填条件提示词（默认边删掉之后，「留空 = 无条件」这条隐式状态也没了：
 * 无条件由面板上的开关明确表态）。留空的 prompt 边在保存时被服务端 400 拦，
 * 前端本地检查也要先报一条，让用户保存前就看到。
 */
describe('conditional edges require a prompt', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')

  it('leaves the check to the server (single source of truth)', () => {
    // 检查只有服务端一份；画布把未保存的图 POST 过去查，不再自己算。
    expect(canvas).not.toContain('collectIssues')
    expect(canvas).toContain('checkWorkflow(props.workflowId, dirty.value ? currentGraph.value : undefined)')
    const go = readWebFile('../internal/plugin/workflow/graph.go')
    expect(go).toContain('条件提示词不能为空')
  })
})
