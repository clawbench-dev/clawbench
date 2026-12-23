import { describe, expect, it } from 'vitest'
import { looksLikeAskAnswer, normalizeAskAnswer, resolveWorkflowAskTarget } from '@/components/workflow/askRouting'

const target = { runId: 'run-1', nodeId: 'n1' }

// The exact shape the ask card submits (renderToolDetail.submitAskView).
const cardAnswer = '**1. 用哪种方案？**\n答案：方案 A\n\n**2. 要不要补测试**\n补充说明：要'

describe('askRouting', () => {
  it('recognises a card answer', () => {
    expect(looksLikeAskAnswer(cardAnswer)).toBe(true)
    expect(looksLikeAskAnswer('**1. 换个问题**\n答案：是')).toBe(true)
  })

  it('does not mistake ordinary chat text for a card answer', () => {
    expect(looksLikeAskAnswer('继续')).toBe(false)
    expect(looksLikeAskAnswer('')).toBe(false)
    expect(looksLikeAskAnswer('**注意** 这不是编号')).toBe(false)
  })

  it('routes a card answer to the waiting node only inside a workflow run', () => {
    expect(resolveWorkflowAskTarget(true, target, cardAnswer)).toEqual(target)
    // Plain chat: the answer is a normal message.
    expect(resolveWorkflowAskTarget(false, target, cardAnswer)).toBeNull()
    // Workflow, but nothing is waiting.
    expect(resolveWorkflowAskTarget(true, null, cardAnswer)).toBeNull()
    // Workflow, but this is not a card answer (the composer is hidden, but a
    // stray send must still not be swallowed).
    expect(resolveWorkflowAskTarget(true, target, '你好')).toBeNull()
  })

  it('keeps the question → answer structure and only trims', () => {
    expect(normalizeAskAnswer('\n  **1. Q**\n答案：A\n\n')).toBe('**1. Q**\n答案：A')
  })
})
