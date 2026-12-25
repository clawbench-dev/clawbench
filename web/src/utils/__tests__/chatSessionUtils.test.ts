import { describe, expect, it, vi } from 'vitest'
import {
  buildMessageSnapshot,
  parseMessages,
  applySummaryUpdate,
  isLastAssistantMessage,
  normalizeDisplayMode,
  resolveMidTurnSupported,
} from '@/utils/chatSessionUtils.ts'

// ── buildMessageSnapshot ──

describe('buildMessageSnapshot', () => {
  it('creates fingerprint from message properties', () => {
    const msgs = [
      { id: '1', role: 'user', content: 'hello', createdAt: '2026-01-01T00:00:00Z', streaming: false },
    ]
    expect(buildMessageSnapshot(msgs)).toBe('1:user:5:2026-01-01T00:00:00Z:0')
  })

  it('handles missing id', () => {
    const msgs = [
      { role: 'user', content: 'hi', createdAt: '2026-01-01', streaming: false },
    ]
    expect(buildMessageSnapshot(msgs)).toBe(':user:2:2026-01-01:0')
  })

  it('handles empty content', () => {
    const msgs = [
      { id: '2', role: 'assistant', content: '', createdAt: '', streaming: true },
    ]
    expect(buildMessageSnapshot(msgs)).toBe('2:assistant:0::1')
  })

  it('handles multiple messages', () => {
    const msgs = [
      { id: '1', role: 'user', content: 'hello', createdAt: '2026-01-01', streaming: false },
      { id: '2', role: 'assistant', content: 'world', createdAt: '2026-01-01', streaming: false },
    ]
    expect(buildMessageSnapshot(msgs)).toBe('1:user:5:2026-01-01:0|2:assistant:5:2026-01-01:0')
  })

  it('returns empty for empty array', () => {
    expect(buildMessageSnapshot([])).toBe('')
  })

  it('detects content length changes', () => {
    const msgs1 = [{ id: '1', role: 'user', content: 'hi', createdAt: '2026-01-01', streaming: false }]
    const msgs2 = [{ id: '1', role: 'user', content: 'hello', createdAt: '2026-01-01', streaming: false }]
    expect(buildMessageSnapshot(msgs1)).not.toBe(buildMessageSnapshot(msgs2))
  })

  it('detects streaming flag change', () => {
    const msgs1 = [{ id: '1', role: 'assistant', content: '', createdAt: '', streaming: false }]
    const msgs2 = [{ id: '1', role: 'assistant', content: '', createdAt: '', streaming: true }]
    expect(buildMessageSnapshot(msgs1)).not.toBe(buildMessageSnapshot(msgs2))
  })

  it('detects role change', () => {
    const msgs1 = [{ id: '1', role: 'user', content: 'hi', createdAt: '2026-01-01', streaming: false }]
    const msgs2 = [{ id: '1', role: 'assistant', content: 'hi', createdAt: '2026-01-01', streaming: false }]
    expect(buildMessageSnapshot(msgs1)).not.toBe(buildMessageSnapshot(msgs2))
  })

  it('detects id change', () => {
    const msgs1 = [{ id: '1', role: 'user', content: 'hi', createdAt: '2026-01-01', streaming: false }]
    const msgs2 = [{ id: '2', role: 'user', content: 'hi', createdAt: '2026-01-01', streaming: false }]
    expect(buildMessageSnapshot(msgs1)).not.toBe(buildMessageSnapshot(msgs2))
  })

  it('detects createdAt change', () => {
    const msgs1 = [{ id: '1', role: 'user', content: 'hi', createdAt: '2026-01-01', streaming: false }]
    const msgs2 = [{ id: '1', role: 'user', content: 'hi', createdAt: '2026-01-02', streaming: false }]
    expect(buildMessageSnapshot(msgs1)).not.toBe(buildMessageSnapshot(msgs2))
  })

  it('produces stable output for identical input', () => {
    const msgs = [{ id: '1', role: 'user', content: 'hello', createdAt: '2026-01-01', streaming: false }]
    expect(buildMessageSnapshot(msgs)).toBe(buildMessageSnapshot(msgs))
  })

  it('handles null content', () => {
    const msgs = [
      { id: '1', role: 'user', content: null, createdAt: '2026-01-01', streaming: false },
    ]
    // (null || '') = '', length is 0
    expect(buildMessageSnapshot(msgs)).toContain(':0:')
  })

  it('handles undefined content', () => {
    const msgs = [
      { id: '1', role: 'user', content: undefined, createdAt: '2026-01-01', streaming: false },
    ]
    expect(buildMessageSnapshot(msgs)).toContain(':0:')
  })

  it('handles very long content (only checks length)', () => {
    const longContent = 'x'.repeat(10000)
    const msgs = [
      { id: '1', role: 'user', content: longContent, createdAt: '2026-01-01', streaming: false },
    ]
    expect(buildMessageSnapshot(msgs)).toContain(':10000:')
  })
})

// ── parseMessages ──

describe('parseMessages', () => {
  const mockParser = (content: string) => {
    if (!content) return { blocks: [], metadata: null, cancelled: false }
    try {
      const parsed = JSON.parse(content)
      if (parsed.blocks) return { blocks: parsed.blocks, metadata: parsed.metadata || null, cancelled: parsed.cancelled || false }
    } catch {}
    return { blocks: [{ type: 'text', text: content }], metadata: null, cancelled: false }
  }

  it('parses assistant messages with blocks', () => {
    const msgs = [
      { role: 'assistant', content: JSON.stringify({ blocks: [{ type: 'text', text: 'Hello' }] }) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Hello' }])
  })

  it('parses user messages into text blocks', () => {
    const msgs = [
      { role: 'user', content: 'Hello AI' },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Hello AI' }])
  })

  it('creates empty blocks for user messages with no content', () => {
    const msgs = [
      { role: 'user', content: '' },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([])
  })

  it('preserves user blocks if already present', () => {
    const msgs = [
      { role: 'user', content: 'Hello', blocks: [{ type: 'text', text: 'Hello' }] },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Hello' }])
  })

  it('marks streaming assistant messages as fromDB', () => {
    const msgs = [
      { role: 'assistant', content: '', streaming: true },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].fromDB).toBe(true)
    expect(result[0].streaming).toBe(true)
  })

  it('does not mark non-streaming messages as fromDB', () => {
    const msgs = [
      { role: 'assistant', content: JSON.stringify({ blocks: [{ type: 'text', text: 'Done' }] }) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].fromDB).toBeUndefined()
  })

  // rebuildFromDb uses this to tell a FINALIZED row from a snapshot that merely
  // looked finalized because the session went idle while the row was still
  // streaming=1 — the stale `streaming` flag is stripped below, so the raw
  // value has to be remembered first.
  it('records the raw DB streaming flag as _dbStreaming before stripping it', () => {
    const msgs = [
      { role: 'assistant', content: '{}', streaming: true },
      { role: 'assistant', content: '{}', streaming: false },
      { role: 'assistant', content: '{}' },
    ]
    const result = parseMessages(msgs, mockParser, false)
    expect(result[0]._dbStreaming).toBe(true)
    expect(result[0].streaming).toBeUndefined()
    expect(result[1]._dbStreaming).toBe(false)
    expect(result[2]._dbStreaming).toBe(false)
  })

  // The parser needs to know whether the row it is handed belongs to a turn
  // that is still running, because a live row's `done` flags are current facts
  // that must not be defaulted to "finished" (see chatBlocks.ts). Regression
  // guard for the running sub-agent that showed its green check.
  describe('liveStreaming flag forwarded to the parser', () => {
    const capturingParser = vi.fn((content: string) => ({ blocks: [], metadata: null, cancelled: false }))

    it('is true for a streaming row while the session is running', () => {
      parseMessages([{ role: 'assistant', content: '{}', streaming: true }], capturingParser, true)
      expect(capturingParser).toHaveBeenCalledWith('{}', { liveStreaming: true })
    })

    it('is false for a streaming row once the session is idle (stale flag)', () => {
      parseMessages([{ role: 'assistant', content: '{}', streaming: true }], capturingParser, false)
      expect(capturingParser).toHaveBeenCalledWith('{}', { liveStreaming: false })
    })

    it('is false for a finalized row', () => {
      parseMessages([{ role: 'assistant', content: '{}' }], capturingParser, true)
      expect(capturingParser).toHaveBeenCalledWith('{}', { liveStreaming: false })
    })

    it('is false when sessionRunning is unknown (old callers)', () => {
      parseMessages([{ role: 'assistant', content: '{}', streaming: true }], capturingParser)
      expect(capturingParser).toHaveBeenCalledWith('{}', { liveStreaming: false })
    })
  })

  it('handles mixed user and assistant messages', () => {
    const msgs = [
      { role: 'user', content: 'Question' },
      { role: 'assistant', content: JSON.stringify({ blocks: [{ type: 'text', text: 'Answer' }] }) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result).toHaveLength(2)
    expect(result[0].blocks[0].text).toBe('Question')
    expect(result[1].blocks[0].text).toBe('Answer')
  })

  it('extracts metadata from assistant content', () => {
    const msgs = [
      { role: 'assistant', content: JSON.stringify({ blocks: [{ type: 'text', text: 'Hi' }], metadata: { tokens: 50 } }) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].metadata).toEqual({ tokens: 50 })
  })

  it('extracts cancelled flag from assistant content', () => {
    const msgs = [
      { role: 'assistant', content: JSON.stringify({ blocks: [{ type: 'text', text: 'partial' }], cancelled: true }) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].cancelled).toBe(true)
  })

  // A stopped group-member speech is a different state from a cancelled turn,
  // so the flag must land on the message (the bubble renders its own badge).
  it('adopts the stopped flag from the parser', () => {
    const parser = vi.fn().mockReturnValue({
      blocks: [{ type: 'text', text: '说了一半' }],
      metadata: null,
      cancelled: false,
      stopped: true,
    })
    const result = parseMessages([{ role: 'assistant', content: 'x' }], parser)
    expect(result[0].stopped).toBe(true)
    expect(result[0].cancelled).toBeUndefined()
  })

  it('handles empty array', () => {
    expect(parseMessages([], mockParser)).toEqual([])
  })

  it('preserves other message properties', () => {
    const msgs = [
      { role: 'user', content: 'Hello', id: 'msg-1', createdAt: '2026-01-01' },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].id).toBe('msg-1')
    expect(result[0].createdAt).toBe('2026-01-01')
  })

  it('delegates to the parser function', () => {
    const customParser = vi.fn().mockReturnValue({ blocks: [{ type: 'text', text: 'custom' }], metadata: null, cancelled: false })
    const msgs = [
      { role: 'assistant', content: 'test content' },
    ]
    parseMessages(msgs, customParser)
    // The parser also receives whether the row belongs to a still-running turn
    // (see the liveStreaming describe block below).
    expect(customParser).toHaveBeenCalledWith('test content', { liveStreaming: false })
  })

  it('handles user message with null content', () => {
    const msgs = [
      { role: 'user', content: null },
    ]
    const result = parseMessages(msgs, customParser)
    expect(result[0].blocks).toEqual([])
  })

  it('handles user message with non-string content (no blocks field)', () => {
    const msgs = [
      { role: 'user', content: 42 },
    ]
    const result = parseMessages(msgs, mockParser)
    // content is 42 (number), (42 || '') = 42 (truthy), so blocks = [{ type: 'text', text: 42 }]
    // But actually msg.content ? [{ type: 'text', text: msg.content }] : []
    // 42 is truthy, so blocks = [{ type: 'text', text: 42 }]
    expect(result[0].blocks).toEqual([{ type: 'text', text: 42 }])
  })

  it('unwraps bare content-array JSON user messages', () => {
    const msgs = [
      { role: 'user', content: JSON.stringify([{ type: 'text', text: '数组用户消息' }]) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: '数组用户消息' }])
  })

  it('unwraps ACP notification wrapper JSON user messages', () => {
    const msgs = [
      { role: 'user', content: JSON.stringify({ content: { text: '通知用户消息', type: 'text' }, messageId: 'm1', sessionUpdate: 'user_message_chunk' }) },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: '通知用户消息' }])
  })

  it('unwraps nested ACP notification in a text block of user messages', () => {
    const msgs = [
      {
        role: 'user',
        content: JSON.stringify({
          blocks: [
            {
              text: JSON.stringify({ content: { text: '嵌套消息', type: 'text' }, messageId: 'm1', sessionUpdate: 'user_message_chunk' }),
              type: 'text',
            },
          ],
        }),
      },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: '嵌套消息' }])
  })

  it('keeps user message with blocks already parsed intact', () => {
    const msgs = [
      { role: 'user', content: '原内容', blocks: [{ type: 'text', text: '已解析' }] },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: '已解析' }])
  })

  // The field stays undefined until the user toggles; parseMessages preserves an
  // existing preference but never derives a default boolean. The render decision
  // is made by shouldShowSummary().





  // ── shouldShowSummary: the render decision ──







  // ── isShowingSummary: the latch-aware UI decision ──









  // ── sessionRunning parameter: strip stale streaming for completed sessions ──

  it('strips streaming from assistant message when sessionRunning=false', () => {
    const msgs = [
      { role: 'assistant', content: '', streaming: true },
    ]
    const result = parseMessages(msgs, mockParser, false)
    expect(result[0].streaming).toBeUndefined()
    expect(result[0].fromDB).toBeUndefined()
  })

  it('preserves streaming on assistant message when sessionRunning=true', () => {
    const msgs = [
      { role: 'assistant', content: '', streaming: true },
    ]
    const result = parseMessages(msgs, mockParser, true)
    expect(result[0].streaming).toBe(true)
    expect(result[0].fromDB).toBe(true)
  })

  it('preserves streaming on assistant message when sessionRunning is undefined (backward compat)', () => {
    const msgs = [
      { role: 'assistant', content: '', streaming: true },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].streaming).toBe(true)
    expect(result[0].fromDB).toBe(true)
  })

  it('always strips streaming from user messages', () => {
    const msgs = [
      { role: 'user', content: 'Hello', streaming: true },
    ]
    const result = parseMessages(msgs, mockParser)
    expect(result[0].streaming).toBeUndefined()
  })

  it('strips streaming from user messages even when sessionRunning=true', () => {
    const msgs = [
      { role: 'user', content: 'Hello', streaming: true },
    ]
    const result = parseMessages(msgs, mockParser, true)
    expect(result[0].streaming).toBeUndefined()
  })

  it('handles mixed messages with sessionRunning=false', () => {
    const msgs = [
      { role: 'user', content: 'Question' },
      { role: 'assistant', content: '', streaming: true },  // stale streaming from crash
      { role: 'user', content: 'Follow up', streaming: true },  // user msg with stale streaming
    ]
    const result = parseMessages(msgs, mockParser, false)
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Question' }])
    expect(result[1].streaming).toBeUndefined()  // stripped for completed session
    expect(result[2].streaming).toBeUndefined()  // always stripped for user messages
  })
})

function customParser(content: string) {
  if (!content) return { blocks: [], metadata: null, cancelled: false }
  return { blocks: [{ type: 'text', text: content }], metadata: null, cancelled: false }
}

// ── applySummaryUpdate ──




// ── mixed display mode ──
// Mixed mode: the LAST assistant reply renders as original text; older
// summarized messages render their summaries. Explicit per-message preference
// and the stripped-content fallback always win.




// ── resolveMidTurnSupported ──
//
// A group turn is a multi-round loop with no single "current reply" to join, so
// mid-turn INSERT is never available in a group — the only meaningful action on
// a queued group message is "interrupt and send". The GROUP branch must win
// regardless: a CodeBuddy-hosted group is steer-capable, yet its "insert" path
// can never land (the inject endpoint looks up a connection keyed by the group
// id, which never exists) so showing "insert into the current reply" is a lie
// that fails on click.
//
// Outside a group the only input is the AGENT's capability, and it covers both
// transports: ACP backends inject over their connection, the in-process
// built-in agent injects through its own turn loop. There is deliberately no
// "runs over ACP" condition — it would hide the button for the built-in agent,
// which is the one backend this capability was extended to.
describe('resolveMidTurnSupported', () => {
  it('forces interrupt for a group session even when the backend is steer-capable', () => {
    expect(resolveMidTurnSupported(true, true)).toBe(false)
  })

  it('forces interrupt for a group session when the agent is not capable', () => {
    expect(resolveMidTurnSupported(true, false)).toBe(false)
  })

  it('allows insert for a single chat when the agent is steer-capable', () => {
    expect(resolveMidTurnSupported(false, true)).toBe(true)
  })

  // An agent the client has not fetched yet reports supportsMidTurn=false (see
  // useAgents.supportsMidTurn), so the mount-before-/api/agents window stays on
  // "interrupt" rather than optimistically promising an insert.
  it('falls back to interrupt when the agent is not steer-capable', () => {
    expect(resolveMidTurnSupported(false, false)).toBe(false)
  })
})
