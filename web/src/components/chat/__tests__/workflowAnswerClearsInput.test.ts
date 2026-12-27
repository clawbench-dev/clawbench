import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 单聊、工作流、定时发送共用同一套「发送前清空输入框 / 失败恢复原文与卡片」。
 *
 * 以前工作流（sendWorkflowAnswer）把清空写在 await 之后，而节点追问与回答澄清
 * 都是同步阻塞到这一轮结束才返回的请求，用户发出去的字一直挂在输入框里。
 * 现在三处都调同一个 clearComposerState()，恢复走 restoreComposerState()。
 */
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')

function fnBody(decl: string): string {
  const start = PANEL.indexOf(decl)
  expect(start, `${decl} should exist in ChatPanelContent.vue`).toBeGreaterThanOrEqual(0)
  const end = PANEL.indexOf('\n}\n', start)
  expect(end, `${decl} should have a top-level closing brace`).toBeGreaterThan(start)
  return PANEL.slice(start, end)
}

describe('工作流会话发送先清空输入框', () => {
  it('节点追问：清空发生在 chatWithNode 之前，失败时恢复', () => {
    const body = fnBody('async function sendWorkflowAnswer(text)')
    const clearAt = body.indexOf('clearComposerState()')
    const chatAt = body.indexOf('await chatWithNode(')
    expect(clearAt, 'sendWorkflowAnswer must clear the composer').toBeGreaterThanOrEqual(0)
    expect(chatAt, 'the node chat call should exist').toBeGreaterThan(0)
    expect(clearAt, 'the composer must be cleared BEFORE awaiting the reply').toBeLessThan(chatAt)
    expect(body, 'a failed node chat must restore the user text').toMatch(/catch[\s\S]*restoreComposerState\(raw, captured\)/)
  })

  it('回答澄清：清空发生在 answerQuestion 之前，失败时恢复', () => {
    const body = fnBody('async function sendWorkflowAnswer(text)')
    const answerAt = body.indexOf('await answerQuestion(')
    expect(answerAt, 'the answer call should exist').toBeGreaterThan(0)
    expect(body.slice(0, answerAt), 'the composer must be cleared BEFORE awaiting the answer').toContain('clearComposerState()')
    expect(body, 'a failed answer must restore the user text').toMatch(/catch[\s\S]*restoreComposerState\(raw, captured\)/)
  })

  it('单聊与定时发送也走同一套 helper，不再各写一份', () => {
    for (const decl of ['async function sendMessage(text)', 'async function scheduleMessage(sendAtISO)']) {
      const body = fnBody(decl)
      expect(body, `${decl} should call the shared clear`).toContain('clearComposerState()')
      expect(body, `${decl} must not inline the clear steps`).not.toMatch(/clearAll\(\)\s*\n\s*resetQuotePin\(\)/)
    }
    const send = fnBody('async function sendMessage(text)')
    expect(send.match(/restoreComposerState\(rawText, captured\)/g)?.length, 'all three send failure paths restore').toBe(3)
  })

  it('helper 本身：清空四个状态，恢复只放回原文与卡片', () => {
    const clear = fnBody('function clearComposerState()')
    expect(clear).toContain('clearAll()')
    expect(clear).toContain('resetQuotePin()')
    expect(clear).toContain('clearInput()')
    expect(clear).toContain('clearPendingFiles()')
    const restore = fnBody('function restoreComposerState(rawText, captured)')
    expect(restore).toContain('restoreInput(rawText)')
    expect(restore).toContain('restoreStagedCards(captured.mentions, captured.quotes)')
  })
})
