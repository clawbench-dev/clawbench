import { describe, expect, it } from 'vitest'
import { stripEngineTags } from '@/utils/engineTags'

describe('stripEngineTags', () => {
  it('removes the clarify-done marker', () => {
    expect(stripEngineTags('好的。\n<clawbench-clarify-done/>')).toBe('好的。')
    expect(stripEngineTags('<clawbench-clarify-done>结论')).toBe('结论')
  })

  it('removes route / goal / group-end markers', () => {
    expect(stripEngineTags('完成 <clawbench-route value="pass"/>')).toBe('完成')
    expect(stripEngineTags('结束<clawbench-goal-satisfied/>')).toBe('结束')
    expect(stripEngineTags('收尾 <clawbench-group-end/>')).toBe('收尾')
  })

  it('leaves mention tags and normal text alone', () => {
    const mention = '<clawbench-mention targets="B">给 B 的话</clawbench-mention>'
    expect(stripEngineTags(mention)).toBe(mention)
    expect(stripEngineTags('普通正文')).toBe('普通正文')
  })
})
