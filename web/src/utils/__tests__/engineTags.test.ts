import { describe, expect, it } from 'vitest'
import { stripEngineTags } from '@/utils/engineTags'
import { blk, gm } from '@/utils/__tests__/testSignalBlocks'

describe('stripEngineTags', () => {
  const clarify = blk({ schedule: 'clarify-done' })
  const route = blk({ schedule: 'workflow-route', data: { route: 'pass' } })

  it('removes the clarify-done block', () => {
    expect(stripEngineTags('好的。\n' + clarify)).toBe('好的。')
    expect(stripEngineTags(clarify + '结论')).toBe('结论')
  })

  it('removes route / goal / group-end blocks', () => {
    expect(stripEngineTags('完成\n' + route)).toBe('完成')
    expect(stripEngineTags('结束\n' + blk({ schedule: 'goal-satisfied' }))).toBe('结束')
    expect(stripEngineTags('收尾\n' + blk({ schedule: 'group-end' }))).toBe('收尾')
  })

  it('leaves mention blocks and normal text alone', () => {
    const mention = gm('给 B 的话', 'B')
    expect(stripEngineTags(mention)).toBe(mention)
    expect(stripEngineTags('普通正文')).toBe('普通正文')
  })

  it('strips status blocks behind an uppercase fence too', () => {
    expect(stripEngineTags('好的。\n```CB-SCHEDULE\n{"schedule":"clarify-done"}\n```')).toBe('好的。')
  })

  it('ignores legacy XML tags (no longer recognised)', () => {
    const legacy = '好的。\n<clawbench-clarify-done/>'
    expect(stripEngineTags(legacy)).toBe(legacy)
  })
})
