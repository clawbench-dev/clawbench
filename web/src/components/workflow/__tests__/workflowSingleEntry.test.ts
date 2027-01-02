import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 入口节点（没有入边的节点）必须恰好一个。
 *
 * 两个入口会同时就绪、并行开跑，用户输入被多条线同时消费，流程没有唯一
 * 起点。服务端 validateGraph 拒绝保存，画布本地检查也报同一类问题。
 */
describe('single entry node', () => {
  it('rejects saving a graph with more than one entry node on the server', () => {
    const src = readWebFile('../internal/plugin/workflow/graph.go')
    expect(src).toContain('只能有一个入口节点')
    expect(src).toMatch(/if len\(entries\) > 1 \{/)
  })

  it('has no local check: the canvas shows exactly the server list', () => {
    // 多入口曾因前端本地检查每个入口各报一条、再跟服务端那条合并，变成 3 行。
    // 现在画布完全不自己检查，只把图（未保存时 POST 当前图）交给服务端。
    const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
    expect(canvas).not.toContain('collectIssues')
    expect(canvas).not.toContain('workflow.check.multipleEntry')
    expect(canvas).toContain('checkWorkflow(props.workflowId, dirty.value ? currentGraph.value : undefined)')
  })

  it('accepts a POSTed graph on the check route (unsaved edits)', () => {
    const routes = readWebFile('../internal/plugin/workflow/routes.go')
    expect(routes).toMatch(/case http\.MethodPost:[\s\S]{0,300}?writeWorkflowCheck\(w, in\.Graph\.normalized\(\)\)/)
  })
})
