import { describe, expect, it, beforeEach } from 'vitest'
import {
  injectChatInput,
  consumePendingChatInput,
  pendingChatInput,
  _resetChatInputInjectionForTesting,
} from '../chatInputInjection.ts'

describe('chatInputInjection', () => {
  beforeEach(() => {
    _resetChatInputInjectionForTesting()
  })

  it('queues text for later consumption', () => {
    injectChatInput('hello')
    expect(pendingChatInput.value).toEqual({ text: 'hello', files: [] })
  })

  it('consume returns the queued text and clears it', () => {
    injectChatInput('hello')
    expect(consumePendingChatInput()).toEqual({ text: 'hello', files: [] })
    expect(consumePendingChatInput()).toBeNull()
    expect(pendingChatInput.value).toBeNull()
  })

  it('ignores empty input', () => {
    injectChatInput('')
    expect(pendingChatInput.value).toBeNull()
  })

  it('queues attachment paths alongside text', () => {
    injectChatInput('look', ['.clawbench/uploads/a.png', '', 42 as unknown as string])
    expect(consumePendingChatInput()).toEqual({
      text: 'look',
      files: ['.clawbench/uploads/a.png'],
    })
  })

  it('allows an attachment-only injection', () => {
    injectChatInput('', ['.clawbench/uploads/a.png'])
    expect(consumePendingChatInput()).toEqual({ text: '', files: ['.clawbench/uploads/a.png'] })
  })

  it('later injections replace earlier ones (last wins)', () => {
    injectChatInput('first')
    injectChatInput('second')
    expect(consumePendingChatInput()).toEqual({ text: 'second', files: [] })
  })
})
