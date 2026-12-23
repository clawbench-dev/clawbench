import { describe, expect, it } from 'vitest'
import {
  canSubmitConfirm,
  confirmActionLabelKey,
  isConfirmHandled,
  isWorkflowConfirmTool,
  parseConfirmOutput,
  readConfirmCard,
} from '@/components/workflow/confirmCard'

const input = {
  runId: 'run-1',
  nodeId: 'n1',
  title: '评审完成',
  preview: '三个问题',
  rejectTargets: [{ id: 't0', name: '执行' }],
}

describe('confirmCard', () => {
  it('matches the tool name case-insensitively and nothing else', () => {
    expect(isWorkflowConfirmTool('WorkflowConfirm')).toBe(true)
    expect(isWorkflowConfirmTool('workflowconfirm')).toBe(true)
    expect(isWorkflowConfirmTool('AskUserQuestion')).toBe(false)
    expect(isWorkflowConfirmTool(undefined)).toBe(false)
  })

  it('treats empty output as not handled', () => {
    expect(parseConfirmOutput('')).toBeNull()
    expect(parseConfirmOutput(null)).toBeNull()
    expect(parseConfirmOutput(undefined)).toBeNull()
    // Unparseable output must not read as an action — the card stays actionable.
    expect(parseConfirmOutput('ok')).toBeNull()
    expect(parseConfirmOutput({ action: 'maybe' })).toBeNull()
  })

  it('reads a handled action and its comment', () => {
    expect(parseConfirmOutput({ action: 'reject', comment: '要补测试' })).toEqual({ action: 'reject', comment: '要补测试' })
    expect(parseConfirmOutput({ action: 'approve' })).toEqual({ action: 'approve', comment: '' })
  })

  it('normalises input into card state', () => {
    const st = readConfirmCard(input, '')
    expect(st).not.toBeNull()
    expect(st!.input).toEqual({
      runId: 'run-1',
      nodeId: 'n1',
      title: '评审完成',
      preview: '三个问题',
      rejectTargets: [{ id: 't0', name: '执行' }],
    })
    expect(isConfirmHandled(st)).toBe(false)
  })

  it('refuses cards that cannot be answered', () => {
    expect(readConfirmCard(null, '')).toBeNull()
    expect(readConfirmCard({ nodeId: 'n1' }, '')).toBeNull()
    expect(readConfirmCard({ runId: 'run-1' }, '')).toBeNull()
  })

  it('marks a card handled from its output', () => {
    const st = readConfirmCard(input, { action: 'abort', comment: '' })
    expect(isConfirmHandled(st)).toBe(true)
    expect(st!.action).toBe('abort')
  })

  it('requires a comment and a target for reject', () => {
    expect(canSubmitConfirm('approve', '')).toBe(true)
    expect(canSubmitConfirm('abort', '')).toBe(true)
    expect(canSubmitConfirm('reject', '')).toBe(false)
    expect(canSubmitConfirm('reject', '   ', 't0')).toBe(false)
    expect(canSubmitConfirm('reject', ' 补测试 ')).toBe(false)
    expect(canSubmitConfirm('reject', ' 补测试 ', '   ')).toBe(false)
    expect(canSubmitConfirm('reject', ' 补测试 ', 't0')).toBe(true)
  })

  it('drops malformed reject targets and tolerates a card without any', () => {
    const none = readConfirmCard({ runId: 'r', nodeId: 'n' }, '')
    expect(none!.input.rejectTargets).toEqual([])
    const mixed = readConfirmCard(
      { runId: 'r', nodeId: 'n', rejectTargets: [{ id: 'a', name: 'A' }, { name: 'no id' }, 'junk', null] },
      '',
    )
    expect(mixed!.input.rejectTargets).toEqual([{ id: 'a', name: 'A' }])
  })

  it('maps actions to their done labels', () => {
    expect(confirmActionLabelKey('approve')).toBe('workflow.confirm.doneApprove')
    expect(confirmActionLabelKey('reject')).toBe('workflow.confirm.doneReject')
    expect(confirmActionLabelKey('abort')).toBe('workflow.confirm.doneAbort')
  })
})
