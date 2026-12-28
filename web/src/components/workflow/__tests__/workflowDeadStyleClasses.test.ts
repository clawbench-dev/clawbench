import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * L13：已经没有任何 DOM 消费的旧样式类不该留在 scoped 块里（它们只会在下一
 * 个改样式的人眼里冒充「在用」）。
 */
describe('dead workflow style classes are gone', () => {
  const panel = readWebFile('src/components/workflow/WorkflowRunPanel.vue')
  const structure = readWebFile('src/components/workflow/RunStructure.vue')

  it('drops .wf-run-structure-btn (no template element carries it)', () => {
    expect(panel).not.toContain('wf-run-structure-btn')
  })

  it('drops the .wf-overview* rules (the overview graph was removed)', () => {
    for (const cls of ['wf-overview', 'wf-overview-node', 'wf-overview-name']) {
      expect(structure, `${cls} should be gone`).not.toContain(cls)
    }
  })
})
