import { describe, expect, it, vi } from 'vitest'
import { canJumpQuoteToSource, jumpToQuoteSource, quoteJumpLocator, type QuoteJumperContext } from '@/utils/quoteJump'
import { todoDragPayload } from '@/utils/quoteDrag'

function ctx(over: Partial<QuoteJumperContext> = {}): QuoteJumperContext {
  return {
    openFile: vi.fn(),
    openUrl: vi.fn(),
    forgeEnabled: () => true,
    tasksEnabled: () => true,
    todosEnabled: () => true,
    notifyDisabled: vi.fn(),
    openSession: vi.fn(),
    dispatch: vi.fn(),
    ...over,
  }
}

describe('todo quote jump', () => {
  it('dispatches clawbench-open-todo with the todo id', async () => {
    const c = ctx()
    const quote = todoDragPayload({ id: 12, title: '清掉旧产物' })!
    expect(canJumpQuoteToSource(quote as never)).toBe(true)
    expect(quoteJumpLocator(quote as never)).toBe('todo')
    await expect(jumpToQuoteSource(quote as never, c)).resolves.toBe(true)
    expect(c.dispatch).toHaveBeenCalledWith('clawbench-open-todo', { todoId: 12 })
  })

  it('warns instead of jumping when the todo feature is off', async () => {
    const c = ctx({ todosEnabled: () => false })
    const quote = todoDragPayload({ id: 12, title: 'x' })!
    await jumpToQuoteSource(quote as never, c)
    expect(c.notifyDisabled).toHaveBeenCalled()
    expect(c.dispatch).not.toHaveBeenCalled()
  })
})
