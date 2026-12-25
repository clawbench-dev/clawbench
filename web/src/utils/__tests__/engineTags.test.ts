import { describe, expect, it } from 'vitest'
import { stripEngineTags } from '@/utils/engineTags'
import { blk, gm } from '@/utils/__tests__/testSignalBlocks'

describe('stripEngineTags', () => {
  it('removes goal / group-end blocks', () => {
    expect(stripEngineTags('结束\n' + blk({ schedule: 'goal-satisfied' }))).toBe('结束')
    expect(stripEngineTags('收尾\n' + blk({ schedule: 'group-end' }))).toBe('收尾')
  })

  it('leaves mention blocks and normal text alone', () => {
    const mention = gm('给 B 的话', 'B')
    expect(stripEngineTags(mention)).toBe(mention)
    expect(stripEngineTags('普通正文')).toBe('普通正文')
  })

  it('strips status blocks behind an uppercase fence too', () => {
    expect(stripEngineTags('好的。\n```CB-SCHEDULE\n{"schedule":"goal-satisfied"}\n```')).toBe('好的。')
  })

  it('no longer treats the retired workflow signals as engine tags', () => {
    // 工作流的路由与入口澄清都改成了 handoff 卡片块（cb-card），旧 cb-schedule
    // 信号不再是引擎状态块。
    const legacyRoute = blk({ schedule: 'workflow-route', data: { route: 'pass' } })
    const legacyClarify = blk({ schedule: 'clarify-done' })
    expect(stripEngineTags('好的。\n' + legacyRoute)).toContain('workflow-route')
    expect(stripEngineTags('好的。\n' + legacyClarify)).toContain('clarify-done')
  })
})
