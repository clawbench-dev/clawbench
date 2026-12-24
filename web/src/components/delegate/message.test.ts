import { expect, it } from 'vitest'
import { delegateLabel } from './message'

it.each([
  ['以下是平台转来的成员审批请求\nReview', 'delegate.approvalSource'],
  ['委派已继续，请检查进度', 'delegate.resumed'],
  ['成员回复：委派已继续', 'delegate.resultSource'],
  [undefined, 'delegate.resultSource'],
])('classifies delegation notices by prefix only: %s', (text, label) => {
  expect(delegateLabel(text)).toBe(label)
})
