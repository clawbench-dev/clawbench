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
    const src = readWebFile('../../internal/plugin/workflow/graph.go')
    expect(src).toContain('只能有一个入口节点')
    expect(src).toMatch(/if len\(entries\) > 1 \{/)
  })

  it('reports multiple entry nodes in the canvas local check', () => {
    const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
    expect(canvas).toMatch(/const entries = graph\.nodes\.filter\(\(n\) => !hasIncoming\.has\(n\.id\)\)/)
    expect(canvas).toMatch(/else if \(entries\.length > 1\) \{/)
    expect(canvas).toContain("t('workflow.check.multipleEntry'")
  })

  it('has both Chinese and English copy for the multiple-entry check row', () => {
    const zh = readWebFile('src/i18n/locales/zh.ts')
    const en = readWebFile('src/i18n/locales/en.ts')
    expect(zh).toContain('multipleEntry:')
    expect(en).toContain('multipleEntry:')
  })
})
