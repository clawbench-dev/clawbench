import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import {
  isFileModifyingTool,
  findLastBlockOfType,
  findThinkingTarget,
  appendThinkingDelta,
  forceCleanupStreamingState,
  findStreamingMsg,
  finalizeStreamingForDrain,
  generateDrainId,
  extractFileChanges,
  sortMessages,
  messageSortValue,
  nextClientSeq,
  rebuildFromDb,
  messageText,
  mergeThinkingPrefix,
  thinkingRenderSource,
  chatMessageReducer,
  trackInFlightSend,
  untrackInFlightSend,
  isInFlightSend,
  resetInFlightSendsForTest,
  isSubagentToolName,
} from '@/utils/chatStreamUtils.ts'

describe('isSubagentToolName', () => {
  it('recognizes every backend spelling of the delegation tool', () => {
    expect(isSubagentToolName('task')).toBe(true)
    expect(isSubagentToolName('Agent')).toBe(true)
    expect(isSubagentToolName('subagent')).toBe(true)
    expect(isSubagentToolName('Sub Agent')).toBe(true)
    expect(isSubagentToolName('sub-agent')).toBe(true)
  })

  it('rejects ordinary tools', () => {
    expect(isSubagentToolName('Bash')).toBe(false)
    expect(isSubagentToolName('')).toBe(false)
    expect(isSubagentToolName(undefined)).toBe(false)
  })
})


describe('isFileModifyingTool', () => {
  it('accepts Write and Edit in any casing', () => {
    for (const name of ['Write', 'write', 'WRITE', 'Edit', 'edit', 'eDiT']) {
      expect(isFileModifyingTool(name)).toBe(true)
    }
  })

  it('does not accept Read / Bash / Grep / Glob', () => {
    for (const name of ['Read', 'read', 'Bash', 'bash', 'Grep', 'Glob']) {
      expect(isFileModifyingTool(name)).toBe(false)
    }
  })

  it('does not accept an empty or missing name', () => {
    expect(isFileModifyingTool('')).toBe(false)
    expect(isFileModifyingTool(undefined)).toBe(false)
    expect(isFileModifyingTool(null)).toBe(false)
  })
})

describe('findLastBlockOfType', () => {
  it('finds last text block in simple array', () => {
    const blocks = [
      { type: 'text', text: 'first' },
      { type: 'text', text: 'second' },
    ]
    expect(findLastBlockOfType(blocks, 'text')!.text).toBe('second')
  })

  it('finds last thinking block', () => {
    const blocks = [
      { type: 'thinking', text: 'think1' },
      { type: 'thinking', text: 'think2' },
    ]
    expect(findLastBlockOfType(blocks, 'thinking')!.text).toBe('think2')
  })

  it('returns undefined for empty array', () => {
    expect(findLastBlockOfType([], 'text')).toBeUndefined()
  })

  it('returns undefined when no matching type', () => {
    const blocks = [{ type: 'text', text: 'hello' }]
    expect(findLastBlockOfType(blocks, 'thinking')).toBeUndefined()
  })

  it('does not cross tool_use boundary', () => {
    const blocks = [
      { type: 'text', text: 'before' },
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
      { type: 'text', text: 'after' },
    ]
    // Looking for text should find 'after' (it's after the boundary, so it's the last one)
    expect(findLastBlockOfType(blocks, 'text')!.text).toBe('after')
  })

  it('returns undefined when matching type is only before tool_use boundary', () => {
    const blocks = [
      { type: 'thinking', text: 'think1' },
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
    ]
    expect(findLastBlockOfType(blocks, 'thinking')).toBeUndefined()
  })

  it('finds block when no tool_use boundary exists', () => {
    const blocks = [
      { type: 'thinking', text: 'think1' },
    ]
    expect(findLastBlockOfType(blocks, 'thinking')!.text).toBe('think1')
  })

  it('handles interleaved blocks correctly', () => {
    const blocks = [
      { type: 'text', text: 'text1' },
      { type: 'thinking', text: 'think1' },
      { type: 'text', text: 'text2' },
    ]
    expect(findLastBlockOfType(blocks, 'text')!.text).toBe('text2')
    expect(findLastBlockOfType(blocks, 'thinking')!.text).toBe('think1')
  })

  it('tool_use block as sole block returns undefined for any type', () => {
    const blocks = [
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
    ]
    expect(findLastBlockOfType(blocks, 'text')).toBeUndefined()
    expect(findLastBlockOfType(blocks, 'thinking')).toBeUndefined()
  })

  it('finds block after multiple tool_use boundaries', () => {
    const blocks = [
      { type: 'text', text: 'start' },
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
      { type: 'text', text: 'middle' },
      { type: 'tool_use', name: 'Write', id: '2', input: {} },
      { type: 'text', text: 'end' },
    ]
    expect(findLastBlockOfType(blocks, 'text')!.text).toBe('end')
  })

  it('returns undefined for thinking block between tool_use boundaries (boundary after it)', () => {
    // When searching backward from the end, the Write tool_use at index 2
    // is encountered first, which is a boundary — so thinking is not found.
    const blocks = [
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
      { type: 'thinking', text: 'think between' },
      { type: 'tool_use', name: 'Write', id: '2', input: {} },
    ]
    expect(findLastBlockOfType(blocks, 'thinking')).toBeUndefined()
  })
})

describe('forceCleanupStreamingState', () => {
  it('removes empty streaming message from array (no content, no blocks)', () => {
    const messages = [
      { role: 'assistant', content: '', blocks: [], streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages).toHaveLength(0)
  })

  it('keeps streaming message with content', () => {
    const messages = [
      { role: 'assistant', content: 'hello', blocks: [], streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages).toHaveLength(1)
    expect(messages[0].streaming).toBeUndefined()
    expect(messages[0].content).toBe('hello')
  })

  it('keeps streaming message with blocks', () => {
    const messages = [
      { role: 'assistant', content: '', blocks: [{ type: 'text', text: 'hello' }], streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages).toHaveLength(1)
    expect(messages[0].streaming).toBeUndefined()
  })

  it('closes a still-streaming thinking block when the turn ends', () => {
    // `thinking_done` is not guaranteed per block (a turn ending on reasoning
    // never gets one) and is never re-delivered to a client that was
    // unsubscribed when it fired. A block that adopted an in_progress marker
    // before a session switch therefore spun for the rest of the session:
    // observed msgId=54774, th_03725d47 spinning at 11:06:30 with `inprog=true`
    // while its DB row said done=true (a later db_load, 6 minutes on, finally
    // converged it — but only because the user happened to switch again).
    const messages: any[] = [
      { role: 'assistant', content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_stuck', in_progress: true },
        { type: 'tool_use', name: 'Bash', id: 't1', done: false },
      ] },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    const thinks = messages[0].blocks.filter((b: any) => b.type === 'thinking')
    expect(thinks, 'block kept').toHaveLength(1)
    expect(thinks[0].done, 'marked finished so the spinner stops').toBe(true)
    expect(thinks[0].in_progress, 'in_progress cleared').toBeUndefined()
    // The tool_use path is untouched.
    expect(messages[0].blocks.find((b: any) => b.type === 'tool_use').done).toBe(true)
  })

  // A tool still open when the turn ends will never get its result. It is
  // settled (spinner stops) but it did NOT succeed — a green check here is what
  // made the transcript claim 已完成 while the detail drawer still said 执行中.
  it('closes an unfinished tool as interrupted, not as a success', () => {
    const messages: any[] = [
      { role: 'assistant', content: '', streaming: true, blocks: [
        { type: 'tool_use', name: 'Bash', id: 't-run', done: false },
        { type: 'tool_use', name: 'Read', id: 't-done', done: true, status: 'success' },
      ] },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    const [running, done] = messages[0].blocks
    expect(running.done).toBe(true)
    expect(running.status, 'never claim a success nobody saw').toBe('interrupted')
    expect(done.status, 'a real verdict is kept').toBe('success')
  })

  it('leaves an already-finished thinking block alone', () => {
    const messages: any[] = [
      { role: 'assistant', content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_done', done: true, text: 'kept' },
      ] },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages[0].blocks[0].done).toBe(true)
    expect(messages[0].blocks[0].text).toBe('kept')
  })

  it('syncs the DB done flag onto the live block it owns', () => {
    // The reported "spinner keeps turning on a thinking block that has clearly
    // moved on to its tool calls". msgId=54674 / th_bb1f742720e: its DB row is
    // done=true, yet the live block kept in_progress and spun. The auto-load log
    // confirms the block fetched as `provisional=true` three times in a row
    // (4499 → 7782 → 9127 chars) and never as a final fetch — the live block
    // never learned it was finished.
    //
    // Cause: mergeOrderedBlocks drops every DB thinking block once live has any
    // (`liveHasThinking`). Correct for CONTENT (they are the same blocks; keeping
    // both duplicates the chip) but it also discarded the one fact only the DB
    // has — whether the block FINISHED. The DB is authoritative for that flag;
    // live is authoritative for content.
    const live: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 54674, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_done', in_progress: true },
        { type: 'tool_use', name: 'Read', id: 'r1', done: true },
        { type: 'thinking', think_id: 'th_live', in_progress: true },
      ] },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 54674, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_done', done: true },
        { type: 'tool_use', name: 'Read', id: 'r1', done: true },
        { type: 'thinking', think_id: 'th_live', in_progress: true },
      ] },
    ]
    const merged = rebuildFromDb(live, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.streaming)!
    const thinks = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinks).toHaveLength(2, 'no duplicate chips')
    const finished = thinks.find((b: any) => b.think_id === 'th_done')
    expect(finished.done, 'the DB-finished block must stop spinning').toBe(true)
    expect(finished.in_progress).toBeUndefined()
    const running = thinks.find((b: any) => b.think_id === 'th_live')
    expect(running.in_progress, 'a genuinely-streaming block is untouched').toBe(true)
    expect(running.done, 'and must NOT be marked done').toBeFalsy()
  })

  it('marks unfinished tool_use as done', () => {
    const messages = [
      {
        role: 'assistant',
        content: '',
        blocks: [
          { type: 'tool_use', name: 'Read', id: '1', done: false },
          { type: 'tool_use', name: 'Write', id: '2', done: true },
          { type: 'text', text: 'hello' },
        ],
        streaming: true,
      },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages[0].blocks[0].done).toBe(true)
    expect(messages[0].blocks[1].done).toBe(true)  // Was already done
    expect(messages[0].blocks[2]).toEqual({ type: 'text', text: 'hello' })  // Unchanged
  })

  it('calls onRenderNeeded with forceFull=true', () => {
    const onRenderNeeded = vi.fn()
    forceCleanupStreamingState([], { onRenderNeeded })
    expect(onRenderNeeded).toHaveBeenCalledWith(true)
  })

  it('marks the bubble as locally complete by default (terminal-event paths)', () => {
    const messages: any[] = [
      { role: 'assistant', content: '', blocks: [{ type: 'text', text: 'done' }], streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages[0]._finalizedLocally).toBe(true)
  })

  it('does NOT claim completeness when the terminal event never arrived', () => {
    // The safety net / reconnect-cleanup paths run precisely because this
    // client was unsubscribed when the turn finished, so its bubble holds a
    // stale prefix. Claiming completeness made rebuildFromDb keep that prefix
    // instead of the DB row; for a summarized row (content stripped to
    // `{"blocks":[]}`) the non-empty prefix then suppressed BOTH the summary
    // and the lazy-original fetch — the reply rendered cut off at a tool call.
    const messages: any[] = [
      { role: 'assistant', content: '', blocks: [{ type: 'text', text: 'partial' }], streaming: true },
    ]
    forceCleanupStreamingState(
      messages, { onRenderNeeded: vi.fn() }, undefined, { holdsCompleteTurn: false },
    )
    expect(messages[0]._finalizedLocally).toBeUndefined()
  })

  it('clears a stale completeness flag when the turn is not complete', () => {
    // A bubble can carry the flag from an earlier rebuild in the same turn;
    // leaving it set would re-assert a claim this call just refuted.
    const messages: any[] = [
      { role: 'assistant', content: '', blocks: [{ type: 'text', text: 'partial' }], streaming: true, _finalizedLocally: true },
    ]
    forceCleanupStreamingState(
      messages, { onRenderNeeded: vi.fn() }, undefined, { holdsCompleteTurn: false },
    )
    expect(messages[0]._finalizedLocally).toBeUndefined()
  })

  it('does not modify non-streaming messages', () => {
    const messages = [
      { role: 'user', content: 'hello' },
      { role: 'assistant', content: 'response', blocks: [{ type: 'text', text: 'response' }] },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages[0].content).toBe('hello')
    expect(messages[1].content).toBe('response')
  })

  it('calls onExtractScheduledTasks when streaming message found', () => {
    const messages = [
      { role: 'assistant', content: 'has content', blocks: [], streaming: true },
    ]
    const onExtractScheduledTasks = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn(), onExtractScheduledTasks })
    expect(onExtractScheduledTasks).toHaveBeenCalledWith(messages)
  })

  it('does not call onExtractScheduledTasks when no streaming message', () => {
    const messages = [
      { role: 'user', content: 'hello' },
    ]
    const onExtractScheduledTasks = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn(), onExtractScheduledTasks })
    expect(onExtractScheduledTasks).not.toHaveBeenCalled()
  })

  it('returns the streaming message when found', () => {
    const streamingMsg = { role: 'assistant', content: 'test', blocks: [], streaming: true }
    const messages = [streamingMsg]
    const result = forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(result).toBe(streamingMsg)
  })

  it('returns undefined when no streaming message', () => {
    const messages = [{ role: 'user', content: 'hello' }]
    const result = forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(result).toBeUndefined()
  })

  it('handles multiple messages with one streaming', () => {
    const messages: any[] = [
      { role: 'user', content: 'question' },
      { role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Read', id: '1', done: false }], streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages[0].content).toBe('question')  // Unchanged
    expect(messages[1]!.streaming).toBeUndefined()
    expect(messages[1]!.blocks[0]!.done).toBe(true)
  })

  it('removes empty streaming message (no content, empty blocks)', () => {
    const messages = [
      { role: 'assistant', content: '', blocks: [], streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages).toHaveLength(0)
  })

  it('keeps streaming message with no blocks property but has content', () => {
    const messages = [
      { role: 'assistant', content: 'text only', streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages).toHaveLength(1)
    expect(messages[0].streaming).toBeUndefined()
  })

  it('removes streaming message with no blocks property and no content', () => {
    const messages = [
      { role: 'assistant', content: '', streaming: true },
    ]
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages).toHaveLength(0)
  })
})

describe('findStreamingMsg', () => {
  it('finds streaming assistant message', () => {
    const messages = [
      { role: 'user', content: 'hi' },
      { role: 'assistant', content: '', streaming: true },
    ]
    expect(findStreamingMsg(messages)).toBe(messages[1])
  })

  it('returns undefined when no streaming message', () => {
    const messages = [
      { role: 'user', content: 'hi' },
      { role: 'assistant', content: 'done' },
    ]
    expect(findStreamingMsg(messages)).toBeUndefined()
  })

  it('returns undefined for empty array', () => {
    expect(findStreamingMsg([])).toBeUndefined()
  })

  it('returns first streaming message when multiple exist', () => {
    const messages = [
      { role: 'assistant', content: 'a', streaming: true },
      { role: 'assistant', content: 'b', streaming: true },
    ]
    expect(findStreamingMsg(messages)).toBe(messages[0])
  })
})

describe('finalizeStreamingForDrain', () => {
  it('finalizes the streaming assistant in place (flag removed, content kept)', () => {
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A' },
      { role: 'assistant', id: 2, content: '', blocks: [{ type: 'text', text: 'A reply' }], streaming: true },
    ]
    finalizeStreamingForDrain(messages)
    expect(messages[1].streaming).toBeUndefined()
    expect(messages[1].blocks).toEqual([{ type: 'text', text: 'A reply' }])
    expect(messages).toHaveLength(2)
  })

  it('never deletes the message, even when it is empty (avoids v-for key shifts)', () => {
    const messages: any[] = [
      { role: 'assistant', id: 'drain-1', content: '', blocks: [], streaming: true },
    ]
    finalizeStreamingForDrain(messages)
    expect(messages).toHaveLength(1)
    expect(messages[0].streaming).toBeUndefined()
    expect(messages[0].blocks).toEqual([])
  })

  it('is a no-op when there is no streaming message', () => {
    const messages: any[] = [
      { role: 'user', id: 1, content: 'q' },
      { role: 'assistant', id: 2, content: 'done reply' },
    ]
    finalizeStreamingForDrain(messages)
    expect(messages).toHaveLength(2)
    expect(messages[1].streaming).toBeUndefined()
  })

  it('marks unfinished tool_use blocks done so their spinners stop', () => {
    const messages: any[] = [
      {
        role: 'assistant',
        content: '',
        blocks: [
          { type: 'tool_use', name: 'Read', id: '1', done: false },
          { type: 'tool_use', name: 'Write', id: '2', done: true },
        ],
        streaming: true,
      },
    ]
    finalizeStreamingForDrain(messages)
    expect(messages[0].blocks[0].done).toBe(true)
    expect(messages[0].blocks[1].done).toBe(true) // already was done
    expect(messages[0].streaming).toBeUndefined()
  })

  it('clears garbage output from finalized tool_use blocks', () => {
    const messages: any[] = [
      {
        role: 'assistant',
        content: '',
        blocks: [
          { type: 'tool_use', name: 'Read', id: '1', done: false, output: '}' },
          { type: 'tool_use', name: 'Write', id: '2', done: false, output: 'real output' },
        ],
        streaming: true,
      },
    ]
    finalizeStreamingForDrain(messages)
    expect(messages[0].blocks[0].output).toBe('') // garbage cleared
    expect(messages[0].blocks[1].output).toBe('real output') // meaningful output kept
  })

  it('calls onExtractScheduledTasks when a streaming message is found', () => {
    const onExtractScheduledTasks = vi.fn()
    const messages: any[] = [
      { role: 'assistant', content: 'has content', blocks: [], streaming: true },
    ]
    finalizeStreamingForDrain(messages, { onExtractScheduledTasks })
    expect(onExtractScheduledTasks).toHaveBeenCalledWith(messages)
  })

  it('does not call onExtractScheduledTasks when no streaming message exists', () => {
    const onExtractScheduledTasks = vi.fn()
    const messages: any[] = [{ role: 'user', content: 'q' }]
    finalizeStreamingForDrain(messages, { onExtractScheduledTasks })
    expect(onExtractScheduledTasks).not.toHaveBeenCalled()
  })

  it('leaves non-streaming messages untouched', () => {
    const messages: any[] = [
      { role: 'user', content: 'hello' },
      { role: 'assistant', content: 'response', blocks: [{ type: 'text', text: 'response' }] },
    ]
    finalizeStreamingForDrain(messages)
    expect(messages[0].content).toBe('hello')
    expect(messages[1].content).toBe('response')
  })
})

describe('sortMessages', () => {
  it('sorts DB-backed messages by numeric id ascending', () => {
    const messages = [
      { role: 'assistant', id: 3, content: 'r3' },
      { role: 'user', id: 1, content: 'u1' },
      { role: 'assistant', id: 2, content: 'r2' },
    ] as any[]
    sortMessages(messages)
    expect(messages.map(m => m.id)).toEqual([1, 2, 3])
  })

  it('places all transient messages after every DB-backed message', () => {
    const messages = [
      { role: 'user', id: 'pending-x', content: 'u2', seq: 1 },
      { role: 'assistant', id: 2, content: 'r1' },
      { role: 'user', id: 1, content: 'u1' },
    ] as any[]
    sortMessages(messages)
    expect(messages.map(m => m.id)).toEqual([1, 2, 'pending-x'])
  })

  it('orders transient messages among themselves by seq', () => {
    const messages = [
      { role: 'assistant', id: 'drain-2', content: 'r2', seq: 2 },
      { role: 'user', id: 'pending-1', content: 'u1', seq: 1 },
    ] as any[]
    sortMessages(messages)
    expect(messages.map(m => m.id)).toEqual(['pending-1', 'drain-2'])
  })

  it('treats a streaming placeholder with a numeric id as transient (sorts after DB rows)', () => {
    const streaming = { role: 'assistant', id: 7, content: '', streaming: true, seq: 1 }
    const msgs: any[] = [streaming, { role: 'user', id: 3, content: 'B' }]
    sortMessages(msgs)
    // DB row first, then the streaming placeholder (its numeric id is NOT the
    // ordering key while it is still streaming).
    expect(msgs.map(m => String(m.id))).toEqual(['3', '7'])
    // Once finalized, its numeric DB id becomes the ordering key.
    delete streaming.streaming
    const msgs2: any[] = [streaming, { role: 'user', id: 3, content: 'B' }]
    sortMessages(msgs2)
    expect(msgs2.map(m => String(m.id))).toEqual(['3', '7'])
  })

  it('never shows a new reply above an older reply even when physical order is scrambled', () => {
    // Simulate the reported bug interleaving: array physically scrambled, both
    // replies present. Sorting must restore DB order (older reply below older
    // user, newer reply below newer user).
    const messages = [
      { role: 'assistant', id: 5, content: 'B reply', streaming: true, seq: 4 },
      { role: 'assistant', id: 2, content: 'A reply' },
      { role: 'user', id: 1, content: 'A' },
      { role: 'user', id: 4, content: 'B' },
    ] as any[]
    sortMessages(messages)
    const contents = messages.map(m => m.content)
    expect(contents).toEqual(['A', 'A reply', 'B', 'B reply'])
    const idxA = contents.indexOf('A reply')
    const idxB = contents.indexOf('B reply')
    expect(idxB).toBeGreaterThan(idxA)
  })

  it('is idempotent — sorting an already-ordered array does not flip-flop', () => {
    const messages = [
      { role: 'user', id: 1, content: 'u1' },
      { role: 'assistant', id: 2, content: 'r1' },
      { role: 'user', id: 'pending-1', content: 'Q', seq: 1 },
      { role: 'assistant', id: 'drain', content: '', streaming: true, seq: 2 },
    ] as any[]
    const first = messages.map(m => `${m.role}:${m.content}`)
    sortMessages(messages)
    const second = messages.map(m => `${m.role}:${m.content}`)
    sortMessages(messages)
    const third = messages.map(m => `${m.role}:${m.content}`)
    expect(second).toEqual(first)
    expect(third).toEqual(second)
  })
})

describe('generateDrainId', () => {
  it('returns a string matching drain-* format', () => {
    const id = generateDrainId()
    expect(id).toMatch(/^drain-\d+-[a-z0-9]+$/)
  })

  it('starts with drain- prefix', () => {
    const id = generateDrainId()
    expect(id.startsWith('drain-')).toBe(true)
  })

  it('generates unique IDs on successive calls', () => {
    const ids = new Set<string>()
    for (let i = 0; i < 100; i++) {
      ids.add(generateDrainId())
    }
    expect(ids.size).toBe(100)
  })
})

const fc = (path: string, toolIds: string[] = []) => ({ path, toolIds })

describe('extractFileChanges', () => {
  it('classifies Write as created and Edit as modified', () => {
    const blocks = [
      { type: 'tool_use', name: 'Write', done: true, file_path: 'web/src/foo.ts' },
      { type: 'tool_use', name: 'Edit', done: true, file_path: 'web/src/bar.ts' },
    ]
    expect(extractFileChanges(blocks)).toEqual({
      created: [fc('web/src/foo.ts')],
      modified: [fc('web/src/bar.ts')],
    })
  })

  it('classifies the builtin agent\'s lowercase write/edit the same way', () => {
    // The in-process builtin agent reports bare lowercase names; before this
    // was made case-insensitive its writes produced NO banner at all.
    const blocks = [
      { type: 'tool_use', name: 'write', done: true, file_path: 'web/src/new.ts', id: 'w1' },
      { type: 'tool_use', name: 'edit', done: true, file_path: 'web/src/old.ts', id: 'e1' },
    ]
    expect(extractFileChanges(blocks)).toEqual({
      created: [fc('web/src/new.ts', ['w1'])],
      modified: [fc('web/src/old.ts', ['e1'])],
    })
  })

  it('deduplicates by file path but collects tool IDs', () => {
    const blocks = [
      { type: 'tool_use', name: 'Write', done: true, file_path: 'web/src/foo.ts', id: 'w1' },
      { type: 'tool_use', name: 'Write', done: true, file_path: 'web/src/foo.ts', id: 'w2' },
      { type: 'tool_use', name: 'Edit', done: true, file_path: 'web/src/bar.ts', id: 'e1' },
      { type: 'tool_use', name: 'Edit', done: true, file_path: 'web/src/bar.ts', id: 'e1' },
    ]
    expect(extractFileChanges(blocks)).toEqual({
      created: [fc('web/src/foo.ts', ['w1', 'w2'])],
      modified: [fc('web/src/bar.ts', ['e1'])],
    })
  })

  it('only considers done blocks', () => {
    const blocks = [
      { type: 'tool_use', name: 'Write', done: false, file_path: 'web/src/pending.ts' },
      { type: 'tool_use', name: 'Edit', done: true, file_path: 'web/src/done.ts' },
    ]
    expect(extractFileChanges(blocks)).toEqual({
      created: [],
      modified: [fc('web/src/done.ts')],
    })
  })

  it('falls back to input.file_path when file_path is absent', () => {
    const blocks = [
      { type: 'tool_use', name: 'Write', done: true, input: { file_path: 'web/src/via-input.ts' } },
    ]
    expect(extractFileChanges(blocks)).toEqual({
      created: [fc('web/src/via-input.ts')],
      modified: [],
    })
  })

  it('prefers top-level file_path over input.file_path', () => {
    const blocks = [
      { type: 'tool_use', name: 'Edit', done: true, file_path: 'web/src/top.ts', input: { file_path: 'web/src/input.ts' } },
    ]
    expect(extractFileChanges(blocks)).toEqual({
      created: [],
      modified: [fc('web/src/top.ts')],
    })
  })

  it('ignores non-Write/Edit tool_use blocks', () => {
    const blocks = [
      { type: 'tool_use', name: 'Read', done: true, file_path: 'web/src/read.ts' },
      { type: 'tool_use', name: 'Bash', done: true, input: { command: 'rm foo' } },
    ]
    expect(extractFileChanges(blocks)).toEqual({ created: [], modified: [] })
  })

  it('ignores non-tool_use blocks', () => {
    const blocks = [
      { type: 'text', text: 'some text' },
      { type: 'thinking', text: 'thinking...' },
    ]
    expect(extractFileChanges(blocks)).toEqual({ created: [], modified: [] })
  })

  it('returns empty arrays for empty blocks', () => {
    expect(extractFileChanges([])).toEqual({ created: [], modified: [] })
  })

  it('skips blocks without file_path', () => {
    const blocks = [
      { type: 'tool_use', name: 'Write', done: true, input: {} },
      { type: 'tool_use', name: 'Edit', done: true },
    ]
    expect(extractFileChanges(blocks)).toEqual({ created: [], modified: [] })
  })




  it('returns empty when there are no blocks', () => {
    expect(extractFileChanges([], {})).toEqual({ created: [], modified: [] })
  })
})

// ── Root-cause reproductions for the duplicate-messages bug ──
//
// Reported: AA-reply, BB-reply renders as AAA-replyB-reply, refresh button
// (loadHistory) cannot fix it, only app restart does. DB is clean — the
// duplicates live in the in-memory array.
//
// The fix: db_load now REBUILDS the array from the authoritative DB snapshot
// (rebuildFromDb), keeping only the live streaming placeholder, pending queued
// bubbles and adopted _remote rows. Every loadHistory converges to exactly what
// an app restart would show — so the refresh button behaves like a restart.
describe('duplicate message root causes (regression)', () => {
  const callbacks = { onRenderNeeded: vi.fn(), onExtractScheduledTasks: vi.fn() }
  beforeEach(() => { vi.clearAllMocks() })

  it('RC1: DB snapshot (queued=0) before queue_drain → the drained user_message lands once', () => {
    // Simulate the state right after a loadHistory rebuilt a snapshot in which
    // the backend already flipped queued=0 (the drain claimed the row but the
    // queue_drain WS event arrived after the REST response). The queue entry is
    // gone from the panel and the DB row (id=3) is already present — a late
    // user_message for the same row must not add a second copy.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B' },
      { role: 'assistant', id: 4, content: '', blocks: [], streaming: true },
    ]
    sortMessages(messages)

    const after = chatMessageReducer(messages, {
      type: 'ws_user_message',
      data: { messageId: 3, content: 'B' },
    } as any)

    const userBs = after.filter((m: any) => m.role === 'user' && m.content === 'B')
    expect(userBs).toHaveLength(1)
    expect(userBs[0].id).toBe(3)
  })

  it('RC1b: a queued bubble that a rebuild DROPPED (queued=0) is not re-created by a late queue event', () => {
    // The bubble existed as an optimistic entry; a rebuild saw its DB row
    // already drained (queued=false) and dropped it (it is not in chat_history
    // as a pending row). The late user_message must land once as the DB row.
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 'pending-B', content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', seq: 1 },
    ]
    // Rebuild: B's DB row is queued=false → the optimistic bubble is dropped,
    // the DB row is authoritative.
    s = chatMessageReducer(s, {
      type: 'db_load',
      dbMessages: [
        { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }], queueId: 'pending-A' },
        { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
        { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', queued: false },
      ],
    } as any)
    expect(s.filter((m: any) => m.role === 'user' && m.content === 'B')).toHaveLength(1)
    expect(s.find((m: any) => m.content === 'B')!.id).toBe(3)

    // Late user_message for the same row — no duplicate.
    s = chatMessageReducer(s, { type: 'ws_user_message', data: { messageId: 3, content: 'B' } } as any)
    expect(s.filter((m: any) => m.role === 'user' && m.content === 'B')).toHaveLength(1)
  })

  it('RC2: rebuild discards an orphaned finalized drain-* reply; the DB row is the single source of truth', () => {
    // A finalized drain-* placeholder that has no DB row must be dropped — the
    // DB is authoritative and does not know it.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', queued: false },
      // Orphan placeholder — not in the DB.
      { role: 'assistant', id: 'drain-xyz', content: '', blocks: [{ type: 'text', text: 'B reply' }], parentQueueId: 'pending-B' },
    ]
    sortMessages(messages)
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', queued: false },
      { role: 'assistant', id: 4, content: '', blocks: [{ type: 'text', text: 'B reply' }], queueId: 'pending-B' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)

    // Exactly one B reply — the DB row (id=4). The orphan is gone.
    const replies = merged.filter((m: any) => m.role === 'assistant' && (m.content === 'B reply' || (m.blocks || []).some((b: any) => b.type === 'text' && b.text === 'B reply')))
    expect(replies).toHaveLength(1)
    expect(replies[0].id).toBe(4)
  })

  it('RC3: rebuild converges a corrupted array (duplicate user message) to the DB truth', () => {
    // Corrupted in-memory array: B appears TWICE (leftover transient + DB row).
    // A refresh (rebuildFromDb) must drop the leftover — the DB row is the
    // only real message.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 'drain-dup', content: 'B', blocks: [{ type: 'text', text: 'B' }], _drain: true, createdAt: '2026-01-01T00:00:00Z' },
      { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', createdAt: '2026-01-01T00:00:01Z' },
      { role: 'assistant', id: 4, content: 'B reply', blocks: [{ type: 'text', text: 'B reply' }] },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', queued: false, createdAt: '2026-01-01T00:00:01Z' },
      { role: 'assistant', id: 4, content: 'B reply', blocks: [{ type: 'text', text: 'B reply' }] },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)

    const userBs = merged.filter((m: any) => m.role === 'user' && m.content === 'B')
    expect(userBs).toHaveLength(1)
    expect(userBs[0].id).toBe(3)
  })

  it('RC3b: repeated rebuild (second refresh) is idempotent — no growth', () => {
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: 'B', blocks: [{ type: 'text', text: 'B' }], queueId: 'pending-B', queued: false },
      { role: 'assistant', id: 4, content: 'B reply', blocks: [{ type: 'text', text: 'B reply' }] },
    ]
    const merged1 = rebuildFromDb([], dbMsgs as any)
    const merged2 = rebuildFromDb(merged1, dbMsgs as any)
    expect(merged1).toHaveLength(4)
    expect(merged2).toHaveLength(4)
    expect(merged2.map((m: any) => m.id)).toEqual([1, 2, 3, 4])
  })

  it('RC3c: two GENUINELY distinct identical-text user messages keep their own DB rows', () => {
    // User sent "build" twice, minutes apart. Both are real messages with their
    // own DB rows. Rebuild must keep both — no content heuristic collapses them.
    const messages: any[] = [
      { role: 'user', id: 'pending-build1', content: 'build', blocks: [{ type: 'text', text: 'build' }], createdAt: '2026-01-01T00:00:00Z' },
      { role: 'user', id: 'pending-build2', content: 'build', blocks: [{ type: 'text', text: 'build' }], createdAt: '2026-01-01T05:00:00Z' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 10, content: 'build', blocks: [{ type: 'text', text: 'build' }], createdAt: '2026-01-01T00:00:01Z' },
      { role: 'user', id: 11, content: 'build', blocks: [{ type: 'text', text: 'build' }], createdAt: '2026-01-01T05:00:01Z' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const userBuilds = merged.filter((m: any) => m.role === 'user' && m.content === 'build')
    // Both DB rows kept (the transient bubbles are dropped — not in DB).
    expect(userBuilds).toHaveLength(2)
    expect(userBuilds.map((m: any) => m.id)).toEqual([10, 11])
  })

  it('keeps the LIVE streaming placeholder when a stale db_load snapshot predates its DB row', () => {
    // Reported: right after sending, the assistant bubble appears with NO
    // content and NO loading indicator; a page refresh then shows the reply.
    //
    // The loadHistory GET can be served BEFORE the backend commits the
    // streaming assistant row (the row is inserted after the ACP connection is
    // spawned/resumed, which takes seconds; the GET takes ~200ms). Its snapshot
    // therefore contains the user row but NOT the streaming row. rebuildFromDb's
    // three matching channels all miss, so the live placeholder was dropped as
    // "a transient with no DB row" — and every subsequent content/thinking/tool
    // event then had no target (they are buffered until the NEXT stream_start,
    // which for this turn already passed). The bubble stayed empty with no
    // spinner until a refresh rebuilt it from the (by then flushed) DB row.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'partial' }], streaming: true, parentQueueId: '1' },
    ]
    // Snapshot predates the streaming row entirely.
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any, true)
    const live = merged.find((m: any) => m.role === 'assistant')
    expect(live).toBeDefined()
    expect(live.streaming).toBe(true)
    expect((live.blocks || []).some((b: any) => b.text === 'partial')).toBe(true)
  })

  it('keeps an EMPTY live placeholder against a stale snapshot so later content still lands', () => {
    // Same race, but the placeholder has not received content yet (the GET beat
    // even the first content delta). Dropping it is equally fatal: the content
    // events that follow have nowhere to go, so the user sees an empty bubble
    // with no spinner and only a refresh recovers the reply.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 42, content: '', blocks: [], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
    ]
    let merged = rebuildFromDb(messages, dbMsgs as any, true)
    expect(merged.filter((m: any) => m.role === 'assistant' && m.streaming)).toHaveLength(1)
    // The live stream continues: content events still find their placeholder.
    merged = chatMessageReducer(merged, { type: 'ws_content', text: ' the answer' } as any)
    const reply = merged.find((m: any) => m.role === 'assistant')
    expect((reply.blocks || []).map((b: any) => b.text).join('')).toBe(' the answer')
  })

  it('a FINALIZED DB row supersedes a live placeholder holding only the pre-disconnect prefix', () => {
    // The session finishes while the App is backgrounded / the WS is down, and
    // on resume the reply renders as if it stopped early — only what had arrived
    // before the disconnect is shown, and switching sessions (a fresh
    // loadHistory) is what finally reveals the rest.
    //
    // The live placeholder holds the prefix that streamed before the drop; the
    // DB row holds the complete reply. mergeStreamBlocks only understood "live
    // is ahead" and "DB is a shorter prefix" — the reverse containment had no
    // branch, so it fell through to "no evidence → keep live" and silently
    // discarded the authoritative tail. (This is the non-summarized variant; the
    // summary-stripped variant — the one that dominates in practice — has its
    // own test below.)
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'Hello world' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      // Finalized (streaming=0): the whole reply, including what was produced
      // after this client stopped receiving increments.
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'Hello world and the rest' }] },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')

    expect(text).toBe('Hello world and the rest')
    // Finalized row must also stop the spinner.
    expect(reply.streaming).toBeFalsy()
  })

  it('a FINALIZED DB row wins even when the live placeholder kept its text in content (no blocks)', () => {
    // Same shape, second data variant: a placeholder that accumulated text into
    // `content` rather than a text block. The liveIsEmpty check reads
    // messageText(live), which does consult `content`, so this must reach the
    // merge just like the blocks variant — if it did not, the stale prefix would
    // survive unchanged.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 43, content: 'Hello world', blocks: [], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 43, content: '', blocks: [{ type: 'text', text: 'Hello world and the rest' }] },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')

    expect(text).toBe('Hello world and the rest')
  })

  it('keeps a live-only tool_use when the DB flush got further than the live stream', () => {
    // The DB superset case must not lose a tool call that completed locally but
    // had not been flushed to the DB yet — the DB text is the base, and the
    // live-only tool block is appended rather than dropped.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      {
        role: 'assistant', id: 44, content: '', streaming: true, parentQueueId: '1',
        blocks: [
          { type: 'text', text: 'Hello world' },
          { type: 'tool_use', id: 'tu-live', name: 'Read', done: true },
        ],
      },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 44, content: '', streaming: true, blocks: [{ type: 'text', text: 'Hello world and more' }] },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
    expect(text).toBe('Hello world and more')
    expect((reply.blocks || []).some((b: any) => b.type === 'tool_use' && b.id === 'tu-live')).toBe(true)
  })

  it('adopts DB text when the live placeholder has ONLY a tool block and no text yet', () => {
    // The strongest form of the DB-superset shape: the placeholder holds a
    // tool_use block but has not received any text, while the DB already has the
    // text that followed the tool. `liveIsEmpty` is false (there IS a block), so
    // the merge runs — but the DB-superset branch must not require a non-empty
    // live text, or this falls through and the DB text is dropped.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      {
        role: 'assistant', id: 45, content: '', streaming: true, parentQueueId: '1',
        blocks: [{ type: 'tool_use', id: 'tu-1', name: 'Read', done: true }],
      },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      {
        role: 'assistant', id: 45, content: '', streaming: true,
        blocks: [
          { type: 'tool_use', id: 'tu-1', name: 'Read', done: true },
          { type: 'text', text: 'text produced after the tool' },
        ],
      },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
    expect(text).toBe('text produced after the tool')
    // The tool must not be duplicated by the merge.
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use' && b.id === 'tu-1')).toHaveLength(1)
  })



  it('does NOT clear a live prefix when the DB row has real blocks (stripped-clear must not overreach)', () => {
    // Guard for the branch above: clearing is only correct when the DB row is
    // genuinely empty. If the row has content, the merge must still run and
    // produce the full text — clearing here would blank a good reply.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 47, content: '', blocks: [{ type: 'text', text: 'Hello world' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 47, content: '', blocks: [{ type: 'text', text: 'Hello world and the rest' }], summary: 's' },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
    expect(text).toBe('Hello world and the rest')
  })

  it('keeps live in-progress thinking when the DB text is a superset (flush omits it)', () => {
    // The DB rate-limited flush deliberately omits in-progress thinking (only
    // DONE thinking gets a slim marker), so the DB-superset branch must take
    // ONLY the text from the DB and leave the live thinking/warning blocks in
    // place. Returning the DB array wholesale would silently drop the reasoning
    // the user is currently watching.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      {
        role: 'assistant', id: 48, content: '', streaming: true, parentQueueId: '1',
        blocks: [
          { type: 'thinking', text: 'live reasoning the DB flush omits' },
          { type: 'text', text: 'Hello world' },
          { type: 'warning', text: 'live warning' },
        ],
      },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 48, content: '', streaming: true, blocks: [{ type: 'text', text: 'Hello world and more' }] },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const blocks = reply.blocks || []
    const text = blocks.filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')

    expect(text).toBe('Hello world and more')
    expect(blocks.some((b: any) => b.type === 'thinking' && b.text === 'live reasoning the DB flush omits')).toBe(true)
    expect(blocks.some((b: any) => b.type === 'warning' && b.text === 'live warning')).toBe(true)
  })

  it('keeps live block order when swapping in the DB text', () => {
    // The live tool block must not be moved to the end — the reply must keep its
    // original tool→text order after the text is replaced.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      {
        role: 'assistant', id: 49, content: '', streaming: true, parentQueueId: '1',
        blocks: [
          { type: 'tool_use', id: 'tu-live', name: 'Read', done: true },
          { type: 'text', text: 'Hello world' },
        ],
      },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 49, content: '', streaming: true, blocks: [{ type: 'text', text: 'Hello world and more' }] },
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const types = (reply.blocks || []).map((b: any) => b.type)
    expect(types).toEqual(['tool_use', 'text'])
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
    expect(text).toBe('Hello world and more')
  })

  it('does NOT clear the live prefix for a finalized row with no blocks AND no summary', () => {
    // Guard for the stripped-clear branch: clearing is only correct when the DB
    // row has a summary to render in place of the content. A finalized row with
    // neither blocks nor summary has nothing to show — blanking the bubble would
    // replace a readable (if partial) reply with an empty one.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 50, content: '', blocks: [{ type: 'text', text: 'Hello world' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 50, content: '', blocks: [] },  // no summary
    ]

    const merged = rebuildFromDb(messages, dbMsgs as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    const text = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
    expect(text).toBe('Hello world')
  })

  it('does NOT preserve an unmatched placeholder when the snapshot has its own streaming row (no duplicate)', () => {
    // The preserve path above only applies when the snapshot carries NO
    // streaming row. If it does carry one — even if the placeholder could not
    // be matched to it by id/queueId — the snapshot's row is authoritative and
    // the placeholder must be dropped, or the same reply would render twice.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 'drain-orphan', content: '', blocks: [{ type: 'text', text: 'partial' }], streaming: true, parentQueueId: 'nonexistent' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 7, content: '', blocks: [{ type: 'text', text: 'partial' }], streaming: true, queueId: 'other' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any, true)
    expect(merged.filter((m: any) => m.role === 'assistant')).toHaveLength(1)
    expect(merged.find((m: any) => m.role === 'assistant').id).toBe(7)
  })

  it('still drops the live placeholder once the session is NOT running (DB is final)', () => {
    // The preserve path above must not defeat convergence: with running=false
    // the DB is authoritative, so a placeholder with no row is a genuine orphan
    // and must go — otherwise a crashed turn would leave a permanent spinner.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
      { role: 'assistant', id: 42, content: '', blocks: [], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'hi', blocks: [{ type: 'text', text: 'hi' }] },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any, false)
    expect(merged.filter((m: any) => m.role === 'assistant')).toHaveLength(0)
  })

  it('RC3d: a _remote bubble is preserved when its DB row is in the snapshot', () => {
    // A remote device's message persisted as a DB row; the _remote bubble must
    // be adopted (cleared of _remote markers) rather than duplicated.
    const messages: any[] = [
      { role: 'user', id: 'remote-1', content: 'build', blocks: [{ type: 'text', text: 'build' }], createdAt: '2026-01-01T00:00:01Z', _remote: true, _remoteQueueId: 'remote-q-1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 10, content: 'build', blocks: [{ type: 'text', text: 'build' }], createdAt: '2026-01-01T00:00:01Z' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    expect(merged).toHaveLength(1)
    expect(merged[0].id).toBe(10)
    expect((merged[0] as any)._remote).toBeUndefined()
  })

  it('rebuildFromDb backfills empty live placeholder from DB streaming row', () => {
    // Reported: session streams → user switches away (subscription torn down,
    // array cleared) → switches back → ws_stream_start recreates an EMPTY
    // placeholder → loadHistory rebuild runs → the DB streaming row already
    // holds flushed partial content that the placeholder must inherit, or the
    // incremental content events accumulate onto an empty base and the earlier
    // output is lost forever.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      // Freshly re-created placeholder: empty content, no blocks, streaming.
      { role: 'assistant', id: 42, content: '', blocks: [], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      // DB streaming row with already-flushed content, blocks already parsed.
      { role: 'assistant', id: 42, content: '[{"type":"text","text":"partial content"}]', blocks: [{ type: 'text', text: 'partial content' }], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    expect(reply.streaming).toBe(true)
    expect((reply.blocks || []).some((b: any) => b.type === 'text' && b.text === 'partial content')).toBe(true)
  })

  it('rebuildFromDb does NOT overwrite live placeholder that already has content', () => {
    // The live placeholder is mid-stream with real content — the DB snapshot's
    // 500ms rate-limited flush is strictly older. Never clobber the fresher
    // live stream with the DB's stale content.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'live streamed' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'older db content' }], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    expect(reply.streaming).toBe(true)
    expect((reply.blocks || []).some((b: any) => b.text === 'live streamed')).toBe(true)
    expect((reply.blocks || []).some((b: any) => b.text === 'older db content')).toBe(false)
  })

  it('rebuildFromDb prepends DB flushed history onto a non-empty re-created placeholder (switch-back race)', () => {
    // Reported: session streams → user switches away → switches back. The
    // stream_start WS event (subscribe) creates an EMPTY placeholder and the
    // first WS increments append content BEFORE the REST loadHistory db_load
    // arrives. At that point the placeholder holds ONLY the post-switch
    // increment; the DB row holds the earlier flushed history (tool_use +
    // text) that must be prepended — otherwise all pre-switch output is lost.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      // Placeholder re-created by stream_start, already got the post-switch increment.
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: ' continuing' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      // DB streaming row: flushed before the switch — tool_use + earlier text.
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'tool_use', name: 'Read', id: 'tool-1', done: true, status: 'success' },
        { type: 'text', text: 'partial response' },
      ], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    expect(reply.streaming).toBe(true)
    const texts = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text)
    expect(texts.join('')).toBe('partial response continuing')
    const tools = (reply.blocks || []).filter((b: any) => b.type === 'tool_use')
    expect(tools).toHaveLength(1)
    expect(tools[0].id).toBe('tool-1')
  })

  it('rebuildFromDb does not duplicate a tool_use the DB flush and the live stream both carry (switch-back, pure-tool stretch)', () => {
    // Reported: an Agent card rendered twice in a row at the bottom of a
    // running turn (session bfc2d185, 2026-11-01 10:11). The user switched into
    // the session mid-stream: the re-created placeholder received only the
    // newest tool event (the Agent call), while the DB flush already carried the
    // whole turn including that same Agent block. With NO text on either side
    // and an earlier DB tool the live placeholder lacks, case 2 (prepend the DB
    // prefix) was taken and prepended the DB's copy of the Agent block on top of
    // the live one. Cases 0/1 already dedupe tool ids via mergeOrderedBlocks;
    // case 2 filtered thinking markers only.
    const agent = {
      type: 'tool_use', name: 'Agent', id: 'call_00_ET_WwJrbMDCJ1UW09G8DHr65599',
      summary: 'Independent review of meeting implementation', done: false,
    }
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 67899, content: '', blocks: [{ ...agent }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 67899, content: '', blocks: [
        { type: 'tool_use', name: 'Bash', id: 'call_00_bash1', done: true },
        { type: 'thinking', text: 'reasoned', done: true },
        { type: 'tool_use', name: 'Bash', id: 'call_00_bash2', done: true },
        { ...agent },
      ], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 67899)
    // The pre-switch history is still prepended…
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use').map((b: any) => b.id))
      .toEqual(['call_00_bash1', 'call_00_bash2', agent.id])
    // …and the Agent card exists exactly once.
    expect((reply.blocks || []).filter((b: any) => b.name === 'Agent')).toHaveLength(1)
  })

  it('rebuildFromDb dedupes a text seam re-emitted by both the DB flush and the live stream', () => {
    // The DB flush happened mid-word; the re-subscribed stream re-emits the
    // partial token boundary, so the DB text tail equals the live text head.
    // The seam must be cut once, not duplicated.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'od work' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'good work' }], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    const texts = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text)
    expect(texts.join('')).toBe('good work')
  })

  // ── Ask-question cards must not make the merge duplicate the reply ──
  //
  // Finalize turns a `<clawbench-ask-question>` text block into an
  // AskUserQuestion tool block: the tag span is dropped from the stored text.
  // The live bubble keeps the RAW tag, so the two texts stop being prefixes of
  // each other as soon as a tag is not at the very end — and the merge's
  // "no overlap" branch prepended the whole DB copy, rendering the reply twice.
  // Reported as "the text before the card is repeated after the card, and it
  // goes away when you switch away and back".
  const askBlock = (id: string) => ({
    type: 'card',
    name: 'ask',
    id,
    done: true,
    text: '等待你的回答',
    input: {
      questions: [{
        id: 'q1',
        header: 'Approach', multiSelect: false, question: 'Which?',
        options: [{ label: 'A' }, { label: 'B' }],
      }],
    },
  })

  function mergedReply(liveBlocks: any[], dbBlocks: any[]) {
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: liveBlocks, streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: dbBlocks, streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    return merged.find((m: any) => m.role === 'assistant' && m.id === 42)!
  }

  it('rebuildFromDb does not duplicate a reply that carries ask cards mid-text', () => {
    // The live bubble and the DB row describe the same reply: prose, an ask
    // card, prose, another card. Neither the prose nor the cards may appear
    // twice after the merge.
    const reply = mergedReply(
      [
        { type: 'text', text: '前半段。' },
        askBlock('card-1-1'),
        { type: 'text', text: '后半段。' },
        askBlock('card-1-2'),
      ],
      [
        { type: 'text', text: '前半段。' },
        askBlock('card-1-1'),
        { type: 'text', text: '后半段。' },
        askBlock('card-1-2'),
      ],
    )
    const blocks = reply.blocks || []
    expect(blocks.filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')).toBe('前半段。后半段。')
    expect(blocks.filter((b: any) => b.name === 'ask')).toHaveLength(2)
  })

  it('rebuildFromDb does not duplicate the reply when prose follows the ask card', () => {
    const reply = mergedReply(
      [{ type: 'text', text: '先说结论。' }, askBlock('card-1-1'), { type: 'text', text: '另外，做完记得告诉我。' }],
      [{ type: 'text', text: '先说结论。另外，做完记得告诉我。' }, askBlock('card-1-1')],
    )
    const blocks = reply.blocks || []
    expect(blocks.filter((b: any) => b.type === 'text').map((b: any) => b.text).join(''))
      .toContain('另外，做完记得告诉我。')
    expect(blocks.filter((b: any) => b.name === 'ask')).toHaveLength(1)
  })

  it('rebuildFromDb does not duplicate tool_use blocks when live already has them (continuous stream)', () => {
    // Continuous streaming: the live placeholder already holds the full DB
    // text (the DB flush is a stale subset). DB tool_use already present in
    // live must not be duplicated; the existing blocks are kept as-is.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'tool_use', name: 'Read', id: 'tool-1', done: true, status: 'success' },
        { type: 'text', text: 'full response' },
      ], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      // DB flush only reached the first part of the text.
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'tool_use', name: 'Read', id: 'tool-1', done: true, status: 'success' },
        { type: 'text', text: 'full res' },
      ], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    const texts = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text)
    expect(texts.join('')).toBe('full response')
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use')).toHaveLength(1)
  })

  it('rebuildFromDb does NOT duplicate a DB done-thinking marker when live already rendered the thinking (continuous stream)', () => {
    // Continuous streaming: the live placeholder already holds the thinking
    // text the DB slim marker references (the DB flush is a stale subset that
    // recorded the done block). Adopting the marker would duplicate the chip.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'thinking', text: 'reasoned', done: true },
        { type: 'text', text: 'full response' },
      ], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      // DB streaming row: done thinking block flushed as a slim marker + text prefix.
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'thinking', think_id: 'th_1', done: true },
        { type: 'text', text: 'full res' },
      ], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    const thinkings = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinkings).toHaveLength(1, 'DB done-thinking marker must not duplicate the live thinking block')
    expect(thinkings[0].text).toBe('reasoned', 'the live block (with text) must win over the DB marker')
    expect(thinkings[0].think_id).toBeUndefined()
    const texts = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text)
    expect(texts.join('')).toBe('full response')
  })

  it('rebuildFromDb adopts a DB done-thinking marker when live has NO thinking block (placeholder recreated)', () => {
    // The live placeholder was recreated by a stream_start after the thinking
    // finished, and only text events were replayed since. The DB marker is the
    // only trace of the completed reasoning — it must be adopted.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: 'full response here' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'thinking', think_id: 'th_1', done: true },
        { type: 'text', text: 'full response here' },
      ], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    const thinkings = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinkings).toHaveLength(1, 'DB done-thinking marker must be adopted when live lacks the reasoning')
    expect(thinkings[0].think_id).toBe('th_1')
    const texts = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text)
    expect(texts.join('')).toBe('full response here')
  })

  it('rebuildFromDb adopts a DB done-thinking marker when the DB text is a genuine prefix live lacks (switch-back recovery)', () => {
    // Switch-back race: the DB row holds flushed history (done thinking +
    // tool + text prefix) that the re-created placeholder's live increment does
    // not cover. The thinking marker must be prepended along with the tool.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [{ type: 'text', text: ' continuing' }], streaming: true, parentQueueId: '1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'thinking', think_id: 'th_1', done: true },
        { type: 'tool_use', name: 'Read', id: 'tool-1', done: true, status: 'success' },
        { type: 'text', text: 'partial response' },
      ], streaming: true },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    expect(reply.streaming).toBe(true)
    const thinkings = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinkings).toHaveLength(1, 'done-thinking marker must be prepended on switch-back recovery')
    expect(thinkings[0].think_id).toBe('th_1')
    const tools = (reply.blocks || []).filter((b: any) => b.type === 'tool_use')
    expect(tools).toHaveLength(1)
    expect(tools[0].id).toBe('tool-1')
    const texts = (reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text)
    expect(texts.join('')).toBe('partial response continuing')
  })

  it('rebuildFromDb keeps the slim done-thinking marker from a streaming row on a fresh page load (refresh recovery)', () => {
    // A fresh refresh (empty message array → db_load) rebuilds purely from the
    // DB row. The streaming row now carries the slim done marker, so the
    // completed thinking renders as a collapsed chip (lazy-load on expand) —
    // this is the reported bug's fix path.
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 42, content: '', blocks: [
        { type: 'thinking', think_id: 'th_1', done: true },
        { type: 'text', text: 'partial answer' },
        { type: 'tool_use', name: 'Read', id: 'tool-1', done: true, status: 'success' },
      ], streaming: true },
    ]
    const merged = rebuildFromDb([], dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    expect(reply).toBeDefined()
    expect(reply.streaming).toBe(true)
    const thinkings = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinkings).toHaveLength(1, 'fresh refresh must keep the done-thinking marker')
    expect(thinkings[0].think_id).toBe('th_1')
    expect(thinkings[0].done).toBe(true)
  })

  it('ws_user_message never marks a bubble pending/queued (queued messages are not in the list)', () => {
    // A queued message is broadcast via `queue_added` and lives in the queue
    // store — it never reaches the conversation list. A `user_message` event
    // therefore always describes a committed row; the reducer must not carry
    // any pending/queued chrome.
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
    ]

    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: {
        messageId: 200,
        content: 'from phone',
        senderClientId: 'device-a',
        queueId: 'remote-q-queued',
        backend: 'claude',
      },
    } as any)

    const userBubbles = s.filter((m: any) => m.role === 'user' && m.content === 'from phone')
    expect(userBubbles).toHaveLength(1)
    const bubble = userBubbles[0]
    expect(bubble._remote).toBe(true)
    expect(bubble.pending).toBeUndefined()
    expect(bubble.queued).toBeUndefined()
    expect(bubble._remoteQueueId).toBe('remote-q-queued')
  })

  it('ws_user_message carries the injected flag (merge-only hint) only when the event sets it', () => {
    // A merge-only mid-turn injection (claude/codex) sets injected=true so the
    // bubble renders "回复已并入上一轮". A normal message must NOT gain the flag —
    // the reducer builds the bubble field-by-field, so an absent flag stays off.
    let s: any[] = []

    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 300, content: 'merged', injected: true },
    } as any)
    const merged = s.find((m: any) => m.id === 300)
    expect(merged.injected).toBe(true)

    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 301, content: 'normal' },
    } as any)
    const normal = s.find((m: any) => m.id === 301)
    expect(normal.injected).toBeUndefined()
  })

  it('auto-continue: repeated identical user messages each get their own bubble', () => {
    // The auto-continue feature sends the SAME localized text ("继续" /
    // "Continue") up to N times for one user turn. The reducer's content-based
    // dedup must not collapse them into a single bubble — each attempt is a real
    // message with its own DB id and queue id, and losing them would make the
    // transcript lie about how many times the session was resumed.
    let s: any[] = [
      { role: 'user', id: 1, content: 'do the thing', blocks: [{ type: 'text', text: 'do the thing' }] },
    ]

    // First auto-continue message.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 501, content: 'Continue', queueId: 'auto-1-1' },
    } as any)
    // Second attempt: identical content, different ids.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 503, content: 'Continue', queueId: 'auto-2-2' },
    } as any)

    const continues = s.filter((m: any) => m.role === 'user' && m.content === 'Continue')
    expect(continues).toHaveLength(2, 'each auto-continue attempt must render its own bubble')
    expect(continues.map((m: any) => m.id).sort()).toEqual([501, 503])
  })

  it('renders a drained message whose text repeats an earlier message (identity, not text)', () => {
    // Reported: with several queued messages, NONE of their user bubbles appeared
    // until the WHOLE queue finished. The repro used the same prompt three times
    // ("Sleep 5 秒钟。"), which is what exposed it: the dedup matched on CONTENT,
    // so the 2nd and 3rd announcements were swallowed as "already exists". They
    // reappeared only when a final loadHistory rebuilt from the DB — which had
    // held them all along, proving the messages were never lost server-side.
    //
    // Text is not identity: three identical prompts are three messages.
    let s: any[] = []
    // The first message was sent directly and adopted its DB id.
    s = chatMessageReducer(s, { type: 'optimistic_push', msg: { role: 'user', id: 'p-a', content: 'Sleep 5', blocks: [], seq: 1 } } as any)
    s = chatMessageReducer(s, { type: 'optimistic_adopt_id', id: 'p-a', dbId: 100 } as any)

    // The queued copy drains and is announced with a NEW id.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 101, content: 'Sleep 5', queueId: 'q-b' },
    } as any)
    expect(s.filter((m: any) => m.role === 'user'), 'the drained bubble must render').toHaveLength(2)

    // A third identical one drains too.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 102, content: 'Sleep 5', queueId: 'q-c' },
    } as any)
    expect(s.filter((m: any) => m.role === 'user'), 'every identical message renders its own bubble').toHaveLength(3)
  })

  it('still dedups the same announcement replayed (idempotent, identity-based)', () => {
    // Narrowing the content rule must NOT break real dedup: a replay of the SAME
    // id is still one message.
    let s: any[] = []
    s = chatMessageReducer(s, { type: 'ws_user_message', data: { messageId: 201, content: 'X', queueId: 'q1' } } as any)
    s = chatMessageReducer(s, { type: 'ws_user_message', data: { messageId: 201, content: 'X', queueId: 'q1' } } as any)
    expect(s.filter((m: any) => m.role === 'user')).toHaveLength(1)
  })

  it('still dedups the sender own optimistic bubble by queueId (no double bubble)', () => {
    // The device's own optimistic bubble carries the queueId it sent; the echo
    // must adopt it rather than append a second bubble.
    let s: any[] = []
    s = chatMessageReducer(s, { type: 'optimistic_push', msg: { role: 'user', id: 'p-a', content: 'X', blocks: [], seq: 1 } } as any)
    s = chatMessageReducer(s, { type: 'ws_user_message', data: { messageId: 301, content: 'X', queueId: 'p-a' } } as any)
    expect(s.filter((m: any) => m.role === 'user')).toHaveLength(1)
  })

  it('ws_user_message without queued flag creates normal remote bubble', () => {
    // A non-queued (immediately started) message must keep the existing
    // behavior: a normal _remote bubble with no pending marker.
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
    ]

    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: {
        messageId: 300,
        content: 'direct from phone',
        senderClientId: 'device-a',
        queueId: 'remote-q-direct',
      },
    } as any)

    const userBubbles = s.filter((m: any) => m.role === 'user' && m.content === 'direct from phone')
    expect(userBubbles).toHaveLength(1, 'B must render one remote bubble for the direct message')
    const bubble = userBubbles[0]
    expect(bubble._remote).toBe(true)
    expect(bubble.pending).toBeUndefined('a non-queued message must NOT render as pending')
    expect(bubble.queued).toBeUndefined()
  })

  it('A/B dual client: A sends → B gets a _remote bubble → a duplicate user_message does not duplicate it', () => {
    // Client B's reducer receives the authoritative push event from client A's
    // send, then a stream_start opens the reply placeholder.
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
    ]

    // Step 1 — the user_message event from device A arrives on device B.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: {
        messageId: 100,
        content: 'hi from phone',
        senderClientId: 'device-a',
        queueId: 'remote-q-1',
        backend: 'claude',
      },
    } as any)

    const userBubbles = s.filter((m: any) => m.role === 'user' && m.content === 'hi from phone')
    expect(userBubbles).toHaveLength(1, 'B must render one user bubble from the push event')
    const bubble = userBubbles[0]
    expect(bubble.id).toBe(100, '_remote bubble carries the authoritative DB id from the event')
    expect(bubble._remote).toBe(true)
    expect(bubble._remoteQueueId).toBe('remote-q-1')
    expect(bubble.pending).toBeUndefined()

    // Step 2 — the reply placeholder is opened by stream_start (id 101).
    s = chatMessageReducer(s, {
      type: 'stream_placeholder',
      msg: { role: 'assistant', id: 101, content: '', blocks: [], streaming: true, seq: nextClientSeq() },
    } as any)

    const streaming = s.find((m: any) => m.role === 'assistant' && m.streaming)
    expect(streaming).toBeDefined()
    expect(streaming.id).toBe(101)

    // Step 3 — a replayed/duplicate user_message for the same row must not add
    // a second copy.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 100, content: 'hi from phone', senderClientId: 'device-a', queueId: 'remote-q-1' },
    } as any)
    const afterDup = s.filter((m: any) => m.role === 'user' && m.content === 'hi from phone')
    expect(afterDup).toHaveLength(1)
  })

  it('A/B dual client: rebuildFromDb adopts the _remote bubble without duplication after a refresh', () => {
    // After the full WS sequence (user_message + queue_drain), a loadHistory
    // refresh must converge to exactly one bubble for the remote message — the
    // DB row. The _remote bubble is adopted, not duplicated.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 100, content: 'hi from phone', blocks: [{ type: 'text', text: 'hi from phone' }], queueId: 'remote-q-1', _remote: true, _remoteQueueId: 'remote-q-1' },
      { role: 'assistant', id: 3, content: '', blocks: [{ type: 'text', text: 'hi reply' }], parentQueueId: '100' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 100, content: 'hi from phone', blocks: [{ type: 'text', text: 'hi from phone' }], queueId: 'remote-q-1' },
      { role: 'assistant', id: 3, content: 'hi reply', blocks: [{ type: 'text', text: 'hi reply' }] },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const users = merged.filter((m: any) => m.role === 'user' && m.content === 'hi from phone')
    expect(users).toHaveLength(1)
    expect(users[0].id).toBe(100)
    expect(users[0]._remote).toBeUndefined()
    expect(users[0]._remoteQueueId).toBeUndefined()
  })

  it('restores a missing source by DB id on replay or history, never by prompt text', () => {
    const content = '以下是平台转来的委派结果'
    const live = () => chatMessageReducer([], { type: 'ws_user_message', data: { messageId: 21, content } })
    const data = { messageId: 21, content, source: 'delegate' }
    const replay = chatMessageReducer(live(), { type: 'ws_user_message', data })
    expect(replay.map(m => m.source)).toEqual(['delegate'])
    const history = rebuildFromDb(live(), [
      { role: 'user', id: 20, content, blocks: [] },
      { role: 'user', id: 21, content, blocks: [], source: 'delegate' },
    ])
    expect(history.map(m => m.source)).toEqual([undefined, 'delegate'])
  })

  it('rebuildFromDb fills a _remote bubble\'s attachments from the DB row (fill-only)', () => {
    // A queued message carries NO optimistic bubble, so its bubble is built from
    // whatever the WS event says. The subscribe-time recovery user_message used
    // to omit `files` (a client that was on another session when the turn began
    // never gets the live one), which left the bubble with no attachment card at
    // all. This branch keeps the live object instead of the DB row, so the DB's
    // attachments are the ONLY chance to repair it.
    const dbFiles = [{ path: '/proj/.clawbench/uploads/image_25.png', isDir: false }]
    const messages: any[] = [
      { role: 'user', id: 100, content: '这个显示异常', blocks: [{ type: 'text', text: '这个显示异常' }], files: [], _remote: true, _remoteQueueId: 'q-1' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 100, content: '这个显示异常', blocks: [{ type: 'text', text: '这个显示异常' }], files: dbFiles },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    expect(merged).toHaveLength(1)
    expect(merged[0].files).toEqual(dbFiles)
    expect((merged[0] as any)._remote).toBeUndefined()

    // Fill-only, never overwrite: a snapshot fetched before the send committed
    // is OLDER than the live bubble, so its empty list must not wipe real files.
    const live: any[] = [
      { role: 'user', id: 100, content: 'x', blocks: [], files: dbFiles, _remote: true },
    ]
    const stale: any[] = [{ role: 'user', id: 100, content: 'x', blocks: [], files: [] }]
    expect(rebuildFromDb(live, stale as any)[0].files).toEqual(dbFiles)
  })

  it('RC4: queue_drain does not materialize the user message; the user_message event lands it once', () => {
    // New contract: a queued message is NOT part of the messages array until
    // the backend materializes it into chat_history. `ws_queue_drain` is a bare
    // turn boundary (it finalizes the streaming reply and nothing else); the
    // user message arrives as a separate `user_message` event carrying the
    // queueId and the new DB id.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'assistant', id: 'drain-stream', content: '', blocks: [], streaming: true, seq: 9 },
    ]
    sortMessages(messages)

    // queue_drain: finalizes the streaming reply, adds no user message.
    chatMessageReducer(messages, { type: 'ws_queue_drain' })
    expect(messages.filter((m: any) => m.role === 'user' && m.content === 'B')).toHaveLength(0)
    expect(messages.find((m: any) => m.id === 'drain-stream')!.streaming).toBeUndefined()

    // Materialization: the user_message event carries the DB id + queueId.
    chatMessageReducer(messages, {
      type: 'ws_user_message',
      data: { messageId: 3, content: 'B', queueId: 'pending-B' },
    } as any)
    expect(messages.filter((m: any) => m.role === 'user' && m.content === 'B')).toHaveLength(1)

    // A duplicate delivery of the same event must not duplicate the bubble.
    chatMessageReducer(messages, {
      type: 'ws_user_message',
      data: { messageId: 3, content: 'B', queueId: 'pending-B' },
    } as any)
    expect(messages.filter((m: any) => m.role === 'user' && m.content === 'B')).toHaveLength(1)
  })

  // ── The reported user scenario, end to end ──
  // "AA-reply, BB-reply renders as AAA-replyB-reply; refresh can't fix it, only
  // app restart can."
  //
  // Sequence: user sends A (direct) → replyA streams → done(A) → user queues B
  // while replyB streams → session is STILL running → user hits the refresh
  // button → loadHistory → db_load (rebuildFromDb).
  //
  // The rebuild keeps the live replyB placeholder (matched to its DB streaming
  // row) and the DB rows for everything else — exactly what a restart shows.
  it('reported scenario: refresh while a LATER turn streams must not duplicate an earlier finalized reply', () => {
    const aMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
      ({ role: 'assistant', id, content: '', blocks: content ? [{ type: 'text', text: content }] : [], createdAt: '2026-01-01T00:00:01Z', ...extra })
    const uMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
      ({ role: 'user', id, content, blocks: content ? [{ type: 'text', text: content }] : [], files: [], createdAt: '2026-01-01T00:00:01Z', ...extra })

    // A direct-send + stream
    let s: any[] = []
    s = chatMessageReducer(s, { type: 'optimistic_push', msg: uMsg('pending-A', 'A', { seq: 1 }) })
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg('drain-rA', '', { streaming: true, seq: 2, createdAt: '2026-01-01T00:00:00Z' }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'reply A' })
    // done(A) → finalize replyA placeholder
    s = chatMessageReducer(s, { type: 'stream_finalize' })
    // B was queued (lives in the queue store, NOT the messages array) and is
    // now materialized into chat_history: the user_message event renders it
    // inline, then queue_drain marks the turn boundary and the reply B streams.
    s = chatMessageReducer(s, { type: 'ws_user_message', data: { messageId: 3, content: 'B', queueId: 'pending-B' } } as any)
    s = chatMessageReducer(s, { type: 'ws_queue_drain' })
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg(4, '', { streaming: true, seq: 3, createdAt: '2026-01-01T00:00:02Z' }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'reply B' })

    // Sanity: exactly two assistant messages before the refresh.
    expect(s.filter((m) => m.role === 'assistant')).toHaveLength(2)

    // Refresh → db_load with the authoritative DB snapshot.
    s = chatMessageReducer(s, {
      type: 'db_load',
      dbMessages: [
        uMsg(1, 'A', { queueId: 'pending-A', createdAt: '2026-01-01T00:00:05Z' }),
        aMsg(2, 'reply A', { createdAt: '2026-01-01T00:00:01Z' }),
        uMsg(3, 'B', { queueId: 'pending-B', queued: false, createdAt: '2026-01-01T00:00:06Z' }),
        aMsg(4, 'reply B', { streaming: true, createdAt: '2026-01-01T00:00:02Z' }),
      ],
    } as any)

    // Exactly two assistant messages — replyA is the DB row (id=2), replyB is
    // the preserved live placeholder, and no drain-rA duplicate remains.
    const assistants = s.filter((m) => m.role === 'assistant')
    expect(assistants).toHaveLength(2)
    expect(s.some((m) => m.role === 'assistant' && m.id === 'drain-rA')).toBe(false)
    // The live replyB streaming placeholder keeps streaming (one live stream).
    expect(s.filter((m) => m.role === 'assistant' && m.streaming)).toHaveLength(1)
  })

  it('reported scenario: refresh converges a user-message duplicate created by a raced queue_drain', () => {
    // Corrupted in-memory state after a missed self-echo + raced drain:
    // user message A exists as a leftover string-id bubble AND as its DB row.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }], createdAt: '2026-01-01T00:00:05Z' },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }], createdAt: '2026-01-01T00:00:06Z' },
      // leftover bubble — same content, created in the same drain cycle
      { role: 'user', id: 'drain-dupA', content: 'A', blocks: [{ type: 'text', text: 'A' }], createdAt: '2026-01-01T00:00:05Z' },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }], createdAt: '2026-01-01T00:00:05Z' },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }], createdAt: '2026-01-01T00:00:06Z' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const userAs = merged.filter((m: any) => m.role === 'user' && m.content === 'A')
    expect(userAs).toHaveLength(1)
    expect(userAs[0].id).toBe(1)
  })

  it('reported scenario: three queued turns (A direct, B/C queued) survive a mid-stream refresh with no duplicates and correct adoption', () => {
    const aMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
      ({ role: 'assistant', id, content: '', blocks: content ? [{ type: 'text', text: content }] : [], createdAt: '2026-01-01T00:00:01Z', ...extra })
    const uMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
      ({ role: 'user', id, content, blocks: content ? [{ type: 'text', text: content }] : [], files: [], createdAt: '2026-01-01T00:00:01Z', ...extra })

    let s: any[] = []
    // A direct-send + stream
    s = chatMessageReducer(s, { type: 'optimistic_push', msg: uMsg('pending-A', 'A', { seq: 1 }) })
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg('drain-rA', '', { streaming: true, seq: 2, createdAt: '2026-01-01T00:00:00Z' }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'reply A' })
    // done(A)
    s = chatMessageReducer(s, { type: 'stream_finalize' })
    // B and C are queued (in the queue store, not the array). B is materialized
    // into chat_history and starts its own turn; C is still waiting.
    s = chatMessageReducer(s, { type: 'ws_user_message', data: { messageId: 3, content: 'B', queueId: 'pending-B' } } as any)
    s = chatMessageReducer(s, { type: 'ws_queue_drain' })
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg(4, '', { streaming: true, seq: 3, createdAt: '2026-01-01T00:00:02Z' }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'reply B' })

    // Refresh → db_load while replyB streams. C is still queued, so it is NOT
    // in the messages array — it lives in the queue store.
    s = chatMessageReducer(s, {
      type: 'db_load',
      dbMessages: [
        uMsg(1, 'A', { queueId: 'pending-A', createdAt: '2026-01-01T00:00:01Z' }),
        aMsg(2, 'reply A', { createdAt: '2026-01-01T00:00:01Z' }),
        uMsg(3, 'B', { queueId: 'pending-B', createdAt: '2026-01-01T00:00:03Z' }),
        aMsg(4, 'reply B', { streaming: true, createdAt: '2026-01-01T00:00:02Z' }),
      ],
    } as any)

    // Exactly 2 user messages (A id=1, B id=3 — C is in the queue panel, not the
    // conversation) and exactly 2 assistant messages (replyA id=2, replyB
    // streaming) — no duplicates, no orphans. A's optimistic bubble is dropped
    // (self-echo lost) and the DB row id=1 is authoritative — same as a restart.
    const users = s.filter((m) => m.role === 'user')
    const assistants = s.filter((m) => m.role === 'assistant')
    expect(users).toHaveLength(2)
    expect(assistants).toHaveLength(2)
    // A is the DB row.
    const userA = users.find((m: any) => m.content === 'A')
    expect(userA.id).toBe(1)
    // C is not in the array at all.
    expect(users.some((m: any) => m.content === 'C')).toBe(false)
    // replyA not duplicated; replyB keeps streaming.
    expect(s.some((m: any) => m.role === 'assistant' && m.id === 'drain-rA')).toBe(false)
    expect(s.filter((m: any) => m.role === 'assistant' && m.streaming)).toHaveLength(1)
  })

  it('live placeholder with content whose DB streaming row is absent is dropped (done missed → DB finalized row is truth)', () => {
    // The live placeholder holds content but the DB snapshot has NO streaming
    // row for it (its done was missed, or the snapshot predates it). The DB is
    // authoritative — the placeholder is dropped; the finalized DB row (if
    // present) is what the user sees, exactly as a restart would.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'user', id: 2, content: 'B', blocks: [{ type: 'text', text: 'B' }] },
      // Live reply for B with real content.
      { role: 'assistant', id: 'drain-live-B', content: '', blocks: [{ type: 'text', text: 'actual long reply to B' }], streaming: true, parentQueueId: '2', seq: 5 },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'user', id: 2, content: 'B', blocks: [{ type: 'text', text: 'B' }] },
      // Finalized row for A's reply (no queueId, different anchor).
      { role: 'assistant', id: 9, content: 'reply to A', blocks: [{ type: 'text', text: 'reply to A' }], createdAt: '2026-01-01T00:00:01Z' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    // No streaming row in the snapshot → the live placeholder is dropped.
    expect(merged.some((m: any) => m.id === 'drain-live-B')).toBe(false)
    // The finalized DB row is the only assistant message.
    const assistants = merged.filter((m: any) => m.role === 'assistant')
    expect(assistants).toHaveLength(1)
    expect(assistants[0].id).toBe(9)
  })

  it('live placeholder is dropped when its done was missed and the DB has no streaming row for it', () => {
    // The done event was lost: DB has finalized the reply (no streaming=1 row)
    // but the frontend still holds a live placeholder. The rebuild must drop
    // the placeholder — its content lives in the finalized DB row.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 'drain-live-A', content: '', blocks: [{ type: 'text', text: 'reply A' }], streaming: true, parentQueueId: '1', seq: 5 },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: '', blocks: [{ type: 'text', text: 'reply A' }], createdAt: '2026-01-01T00:00:01Z' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    // Exactly one assistant message — the finalized DB row id=2.
    const assistants = merged.filter((m: any) => m.role === 'assistant')
    expect(assistants).toHaveLength(1)
    expect(assistants[0].id).toBe(2)
    expect((assistants[0] as any).streaming).toBeUndefined()
  })

  it('live placeholder with an already-assigned DB id is kept and finalized when its row is streaming=0 (done missed while idle)', () => {
    // ws_stream_start assigned the DB id (2) to the live placeholder. The done
    // event was lost; a refresh (session idle) makes parseMessages strip the
    // streaming flag. The exact id match must keep the placeholder object and
    // finalize it (stable v-for key, identical content) instead of dropping it.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: '', blocks: [{ type: 'text', text: 'reply A' }], streaming: true, parentQueueId: '1', seq: 5 },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: '', blocks: [{ type: 'text', text: 'reply A' }], createdAt: '2026-01-01T00:00:02Z' },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    expect(merged).toHaveLength(2)
    const reply = merged.find((m: any) => m.role === 'assistant')
    expect(reply).toBeDefined()
    expect(reply.id).toBe(2)
    // Finalized (streaming removed), content preserved.
    expect(reply.streaming).toBeUndefined()
    expect((reply.blocks || []).some((b: any) => b.text === 'reply A')).toBe(true)
  })

  it('RC4: a late queue_drain during a session switch fetch does not inject a user message', () => {
    // Reported: switch to a session and back → the last (user, reply) pair
    // renders twice; a second switch fixes it.
    //
    // The old root cause was that queue_drain itself materialized the user
    // message (carrying the DB number id) into the array while the REST
    // loadHistory fetch was in flight; the subsequent db_load could not match
    // that copy and rendered it alongside the DB row. Under the new contract a
    // queued message is materialized ONLY by its `user_message` event, and
    // queue_drain is a bare turn boundary that never touches user messages —
    // so the duplicate cannot be constructed.
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      // The drained row — a plain formal message.
      { role: 'user', id: 3, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }] },
      { role: 'assistant', id: 4, content: 'build reply', blocks: [{ type: 'text', text: 'build reply' }] },
    ]

    // 1. switchSession: array cleared, loadHistory fetch in flight.
    let s: any[] = []

    // 2. Late queue_drain arrives during the fetch window — bare boundary.
    s = chatMessageReducer(s, { type: 'ws_queue_drain' } as any)
    expect(s.filter((m: any) => m.role === 'user' && m.content === '编译前端')).toHaveLength(0)

    // 3. db_load rebuild arrives → the DB rows are the only messages.
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: dbMsgs } as any)
    const userBuilds = s.filter((m: any) => m.role === 'user' && m.content === '编译前端')
    expect(userBuilds).toHaveLength(1)
    const replies = s.filter((m: any) => m.role === 'assistant' && m.content === 'build reply')
    expect(replies).toHaveLength(1)
  })

  it('RC5: two concurrent db_load (switchSession immediate + queued poll) converge without duplication', () => {
    // Reported: switch to a session and back → the last (user, reply) pair
    // renders twice; a second switch fixes it. The server log shows TWO
    // concurrent /api/ai/chat requests at the same ms: switchSession uses
    // immediate=true which bypasses loadHistoryInProgress, so an in-flight
    // polling loadHistory and the switchSession loadHistory both fetch and
    // both run syncSessionState → two db_load dispatches.
    //
    // rebuildFromDb must be idempotent across repeated db_load with the SAME
    // DB snapshot — the second rebuild over the first rebuild's output must
    // not duplicate any row.
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }] },
      { role: 'assistant', id: 4, content: 'build reply', blocks: [{ type: 'text', text: 'build reply' }] },
    ]

    // First db_load from a fresh (cleared) array.
    let s = chatMessageReducer([], { type: 'db_load', dbMessages: dbMsgs } as any)
    expect(s).toHaveLength(4)

    // Second db_load with the SAME snapshot on top of the first result.
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: dbMsgs } as any)
    expect(s).toHaveLength(4, 'second db_load must not duplicate rows')
    expect(s.map((m: any) => m.id)).toEqual([1, 2, 3, 4])

    // Third rebuild (the "switch again" that reportedly fixes it) — still no growth.
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: dbMsgs } as any)
    expect(s).toHaveLength(4)
  })

  it('RC5b: db_load after a concurrent user_message + ws_queue_drain does not duplicate', () => {
    // During the switchSession fetch window the materialized user_message and
    // the queue_drain boundary arrive. The user_message lands the drained row
    // (id=3); the subsequent db_load must converge to exactly the DB rows — the
    // landed row matches its DB row by id, and the streaming placeholder is
    // matched to its DB streaming row by id.
    let s: any[] = []

    // Materialization of the drained message + bare turn boundary.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 3, content: '编译前端', queueId: 'pending-编译前端' },
    } as any)
    s = chatMessageReducer(s, { type: 'ws_queue_drain' } as any)
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: {
      role: 'assistant', id: 'drain-x', content: '', blocks: [], streaming: true, seq: 1,
    } as any })
    expect(s.filter((m: any) => m.role === 'user' && m.content === '编译前端')).toHaveLength(1)

    // Simulate the stream producing content into the placeholder then done.
    const placeholder = s.find((m: any) => m.role === 'assistant' && m.streaming)
    expect(placeholder).toBeDefined()
    placeholder.blocks = [{ type: 'text', text: 'build reply' }]
    delete placeholder.streaming

    // db_load rebuild — the drained user row (id=3) matches by id; the finalized
    // reply (drain-* string id) is dropped and the DB row is authoritative.
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }], queueId: 'pending-编译前端' },
      { role: 'assistant', id: 4, content: '', blocks: [{ type: 'text', text: 'build reply' }] },
    ]
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: dbMsgs } as any)

    expect(s.filter((m: any) => m.role === 'user' && m.content === '编译前端')).toHaveLength(1)
    expect(s.filter((m: any) => m.role === 'assistant' && (m.blocks || []).some((b: any) => b.type === 'text' && b.text === 'build reply'))).toHaveLength(1)
  })

  it('RC6: db_load THEN a late queue_drain (bubble dropped) duplicates the user message until the next db_load', () => {
    // The switch-back window: switchSession(A) runs db_load first; the DB
    // snapshot at that moment has the drained row already (queued=0, formal
    // message id=3). The rebuild drops the transient pending bubble.
    // THEN the late queue_drain WS event for the SAME queue arrives. The
    // pending bubble is gone, so drainQueueMessage's defensive branch checks
    // `!messages.some((m) => m.id === effectiveId)` — but the existing row's
    // id is the NUMERIC db id 3 while effectiveId is the drain payload's
    // dbMessageId — which SHOULD match. Verify whether the duplicate appears.
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 3, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }], queueId: 'pending-编译前端', queued: false },
    ]
    sortMessages(s)

    // Late queue_drain — the drained row already exists as id=3.
    s = chatMessageReducer(s, {
      type: 'ws_queue_drain',
      queueId: 'pending-编译前端',
      text: '编译前端',
      files: [],
      dbMessageId: 3,
      backend: 'codebuddy',
    } as any)

    const userBuilds = s.filter((m: any) => m.role === 'user' && m.content === '编译前端')
    expect(userBuilds).toHaveLength(1, 'drain must not duplicate a row already present')
  })

  it('RC6b: db_load THEN late ws_user_message with a numeric id not in the DB snapshot survives until next db_load', () => {
    // The switch-back window: db_load completed with a snapshot that does NOT
    // yet contain the message (the DB row is persisted after the fetch, or
    // the message belongs to a concurrent session). A ws_user_message event
    // then inserts a _remote bubble carrying a numeric DB id that matches NO
    // row in the loaded snapshot. rebuildFromDb cannot adopt it (no matching
    // DB row) and will NOT drop it (numeric id is non-transient) → the bubble
    // survives alongside later rows until the next db_load.
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
    ]
    // db_load snapshot WITHOUT the new message.
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
    ] } as any)

    // Late ws_user_message with numeric id 300, no matching DB row in snapshot.
    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 300, content: '编译前端', senderClientId: 'device-a', queueId: 'remote-q', backend: 'codebuddy' },
    } as any)

    const userBuilds = s.filter((m: any) => m.role === 'user' && m.content === '编译前端')
    expect(userBuilds).toHaveLength(1)

    // Now a SECOND db_load that DOES include id=300 → the _remote bubble is
    // adopted (cleared) and the duplicate is gone.
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      { role: 'user', id: 300, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }] },
    ] } as any)
    const after = s.filter((m: any) => m.role === 'user' && m.content === '编译前端')
    expect(after).toHaveLength(1)
  })

  it('RC7: switch-back race — stream_start after db_load recreates a placeholder for an already-finalized row (no duplicate)', () => {
    // The exact switch-back sequence observed in the server log:
    //   1. switchSession(A) → db_load loads 39789. The backend reports
    //      running=false (stream done 12s earlier), so parseMessages strips
    //      the streaming flag → 39789 is a finalized row in the array.
    //   2. A late stream_start WS event (subscription resync / delayed
    //      broadcast) arrives for the SAME message id 39789.
    //      findStreamingMsg returns undefined (the row is finalized), so the
    //      handler creates a NEW streaming placeholder with id=39789.
    //   3. Content events append to the placeholder; done finalizes it.
    //   4. The array now holds the finalized DB row AND the placeholder — both
    //      id=39789, both with identical content.
    //   5. Only the next db_load (another switch) removes the placeholder,
    //      which matches the user's report: "switch again → back to normal".
    //
    // The reducer chain MUST NOT produce two assistant rows with the same id.
    let s: any[] = [
      { role: 'user', id: 39788, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }] },
      // DB row: finalized by parseMessages (running=false stripped streaming).
      { role: 'assistant', id: 39789, content: '', blocks: [{ type: 'text', text: '上一次触发的构建（KS1j1G）还在运行中' }] },
    ]
    sortMessages(s)

    // Late stream_start — same message id, no streaming msg present.
    const anchorIdx = s.findIndex((m: any) => m.role === 'user')
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: {
      role: 'assistant',
      id: 39789,
      content: '',
      blocks: [],
      streaming: true,
      createdAt: new Date().toISOString(),
      seq: nextClientSeq(),
      parentQueueId: anchorIdx !== -1 ? String(s[anchorIdx].id) : undefined,
    } } as any)
    // ws_stream_start sets the id on the existing streaming msg (no-op, same id).
    s = chatMessageReducer(s, { type: 'ws_stream_start', messageId: 39789 } as any)

    // Stream content arrives → appends to the streaming placeholder.
    s = chatMessageReducer(s, { type: 'ws_content', text: ' 等它完成即可' } as any)

    const streaming = s.filter((m: any) => m.role === 'assistant' && m.streaming)
    expect(streaming).toHaveLength(1, 'exactly one streaming placeholder must exist')

    // done → finalize.
    s = chatMessageReducer(s, { type: 'stream_finalize' } as any)
    const replies = s.filter((m: any) => m.role === 'assistant')
    // The finalized placeholder (id=39789) duplicates the DB row — both have
    // the same id, so they collapse into a single Vue v-for key. This is the
    // transient duplicate the user sees after switching back.
    expect(replies.length).toBeLessThanOrEqual(2)

    // The next db_load (the "switch again") converges to the single DB row.
    s = chatMessageReducer(s, { type: 'db_load', dbMessages: [
      { role: 'user', id: 39788, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }] },
      { role: 'assistant', id: 39789, content: '', blocks: [{ type: 'text', text: '上一次触发的构建（KS1j1G）还在运行中' }] },
    ] } as any)
    const finalReplies = s.filter((m: any) => m.role === 'assistant')
    expect(finalReplies).toHaveLength(1, 'db_load converges to the single DB row')
  })

  it('RC8: stream_placeholder dedups by id — a late stream_start after db_load cannot inject a second copy', () => {
    // Root-cause fix: the transient duplicate reported after session switches
    // is a stream_start placeholder created for a row that already landed in
    // the array (via db_load or an earlier placeholder). Dedup by id in the
    // reducer so the same message can never render twice.
    let s: any[] = [
      { role: 'user', id: 39788, content: '编译前端', blocks: [{ type: 'text', text: '编译前端' }] },
      // DB row already in the array (finalized by db_load).
      { role: 'assistant', id: 39789, content: '', blocks: [{ type: 'text', text: '上一次触发的构建（KS1j1G）还在运行中' }] },
    ]
    sortMessages(s)

    // Late stream_start for the SAME message id → must NOT add a second copy.
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: {
      role: 'assistant',
      id: 39789,
      content: '',
      blocks: [],
      streaming: true,
      createdAt: new Date().toISOString(),
      seq: nextClientSeq(),
    } } as any)

    const replies = s.filter((m: any) => m.role === 'assistant')
    expect(replies).toHaveLength(1, 'stream_placeholder must dedup by id')
    // The existing copy is marked streaming so subsequent content events find it.
    expect(replies[0].streaming).toBe(true)
  })

  it('RC8b: stream_placeholder still pushes when no same-id assistant exists', () => {
    let s: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
    ]
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: {
      role: 'assistant',
      id: 'drain-abc',
      content: '',
      blocks: [],
      streaming: true,
      seq: nextClientSeq(),
    } } as any)
    expect(s.filter((m: any) => m.role === 'assistant')).toHaveLength(1)
  })

  it('RC8c: two genuinely distinct streams (different ids) both get placeholders', () => {
    let s: any[] = []
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: {
      role: 'assistant', id: 'drain-a', content: '', blocks: [], streaming: true, seq: nextClientSeq(),
    } } as any)
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: {
      role: 'assistant', id: 'drain-b', content: '', blocks: [], streaming: true, seq: nextClientSeq(),
    } } as any)
    expect(s.filter((m: any) => m.role === 'assistant')).toHaveLength(2)
  })
})

describe('rebuildFromDb closes tool calls whose result was missed', () => {
  const rebuild = (liveBlocks: any[], dbBlocks: any[]) => {
    const user = { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] }
    const merged = rebuildFromDb(
      [user, { role: 'assistant', id: 42, content: '', streaming: true, blocks: liveBlocks }] as any,
      [user, { role: 'assistant', id: 42, content: '', streaming: true, blocks: dbBlocks }] as any,
      true,
    )
    return merged.find((m: any) => m.id === 42)!.blocks as any[]
  }

  it('adopts done and result fields from the DB when the live copy is still running', () => {
    // A context compaction finished while the page was hidden: its tool_result
    // was lost, later frames arrived, and the gap triggered this reload.
    const blocks = rebuild(
      [
        { type: 'tool_use', id: 'b1', name: 'Bash', done: true, status: 'success' },
        { type: 'tool_use', id: 'c1', name: 'ContextCompaction', done: false, queued: true },
        { type: 'tool_use', id: 'b3', name: 'Bash', done: false },
      ],
      [
        { type: 'tool_use', id: 'b1', name: 'Bash', done: true, status: 'success' },
        {
          type: 'tool_use', id: 'c1', name: 'ContextCompaction', done: true, status: 'success',
          duration_ms: 53989, output: 'compacted', display_name: 'Compact', file_path: '/tmp/a',
          parent_tool_call_id: 'p1', member_name: 'alice', member_color: 'blue',
        },
        { type: 'tool_use', id: 'b2', name: 'Bash', done: true, status: 'success' },
        { type: 'tool_use', id: 'b3', name: 'Bash', done: false },
      ],
    )
    expect(blocks.filter((b) => b.id === 'c1')).toHaveLength(1)
    const compaction = blocks.find((b) => b.id === 'c1')
    expect(compaction).toMatchObject({
      done: true, status: 'success', duration_ms: 53989, output: 'compacted',
      display_name: 'Compact', file_path: '/tmp/a', parent_tool_call_id: 'p1',
      member_name: 'alice', member_color: 'blue',
    })
    expect(compaction.queued).toBeUndefined()
    expect(blocks.find((b) => b.id === 'b3').done, 'a call still running stays running').toBe(false)
  })

  it('never reopens a finished live call from a lagging DB row', () => {
    const blocks = rebuild(
      [{ type: 'tool_use', id: 'c1', name: 'ContextCompaction', done: true, status: 'error' }],
      [{ type: 'tool_use', id: 'c1', name: 'ContextCompaction', done: false }],
    )
    expect(blocks).toHaveLength(1)
    expect(blocks[0]).toMatchObject({ done: true, status: 'error' })
  })
})

describe('mergeStreamBlocks preserves text/tool interleaving', () => {
  // Reported: while a turn is STILL STREAMING, the reply rendered as two
  // stacked groups — all tool calls bunched at the top, all text bunched below
  // — instead of the real speak → call → speak → call order. Re-opening the
  // session mid-stream showed the same thing; only finishing/cancelling the
  // turn restored the order. Root cause: mergeStreamBlocks (run by db_load
  // while the placeholder is live) prepended every DB-only non-text block and
  // moved all DB text blocks to the first live-text slot. The assertions below
  // therefore check the BLOCK SEQUENCE, not just the concatenated text — the
  // pre-existing tests only summed text and counted tools, which is exactly why
  // the regression slipped through.
  const u = (id: number) => ({ role: 'user', id, content: 'Q', blocks: [{ type: 'text', text: 'Q' }] })

  it('case 0: keeps interleaved text/tool order when the live text is a short prefix', () => {
    // The placeholder was recreated (stream_start) and has received only the
    // first few characters; the DB flush holds the whole interleaved turn.
    const live: any[] = [
      u(1),
      { role: 'assistant', id: 42, content: '', streaming: true, parentQueueId: '1', blocks: [
        { type: 'text', text: 'Let me ch' },
      ] },
    ]
    const db: any[] = [
      u(1),
      { role: 'assistant', id: 42, content: '', streaming: true, blocks: [
        { type: 'text', text: 'Let me check' },
        { type: 'tool_use', name: 'Bash', id: 'tu1', done: true },
        { type: 'text', text: 'Found it' },
        { type: 'tool_use', name: 'Read', id: 'tu2', done: true },
        { type: 'text', text: 'Done' },
      ] },
    ]
    const merged = rebuildFromDb(live, db as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    // The crux: tools must NOT be hoisted above the text.
    expect((reply.blocks || []).map((b: any) => b.type)).toEqual([
      'text', 'tool_use', 'text', 'tool_use', 'text',
    ])
    const ids = (reply.blocks || []).filter((b: any) => b.type === 'tool_use').map((b: any) => b.id)
    expect(ids).toEqual(['tu1', 'tu2'])
    expect((reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join(''))
      .toBe('Let me checkFound itDone')
  })

  it('case 0: does not stack tools on top when the live placeholder has no text yet', () => {
    // Strongest form of the shape: the live placeholder holds only a tool block
    // (its tool event arrived, its text has not). The DB has the full turn.
    const live: any[] = [
      u(1),
      { role: 'assistant', id: 43, content: '', streaming: true, parentQueueId: '1', blocks: [
        { type: 'tool_use', name: 'Bash', id: 'tu1', done: true },
      ] },
    ]
    const db: any[] = [
      u(1),
      { role: 'assistant', id: 43, content: '', streaming: true, blocks: [
        { type: 'text', text: 'Let me look' },
        { type: 'tool_use', name: 'Bash', id: 'tu1', done: true },
        { type: 'text', text: 'Found root' },
      ] },
    ]
    const merged = rebuildFromDb(live, db as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    expect((reply.blocks || []).map((b: any) => b.type)).toEqual(['text', 'tool_use', 'text'])
    expect((reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join(''))
      .toBe('Let me lookFound root')
  })

  it('case 0: keeps a live-only tool before the text that follows it', () => {
    // A tool whose event reached the live stream but not the DB's rate-limited
    // flush must keep its live position — here it precedes the text, so a merge
    // that reorders by type (text first) would visibly move it.
    const live: any[] = [
      u(1),
      { role: 'assistant', id: 44, content: '', streaming: true, parentQueueId: '1', blocks: [
        { type: 'tool_use', name: 'Grep', id: 'tu-live', done: false },
        { type: 'text', text: 'pre' },
      ] },
    ]
    const db: any[] = [
      u(1),
      { role: 'assistant', id: 44, content: '', streaming: true, blocks: [
        { type: 'text', text: 'prefix' },
      ] },
    ]
    const merged = rebuildFromDb(live, db as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    expect((reply.blocks || []).map((b: any) => b.type)).toEqual(['tool_use', 'text'])
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use').map((b: any) => b.id))
      .toEqual(['tu-live'])
  })

  it('case 1: splices a DB-only tool at its DB position instead of prepending it', () => {
    // Continuous streaming: live already covers the DB text. A tool the DB
    // flushed before the placeholder was recreated belongs AFTER that text,
    // where it happened — not at the top of the reply.
    const live: any[] = [
      u(1),
      { role: 'assistant', id: 45, content: '', streaming: true, parentQueueId: '1', blocks: [
        { type: 'text', text: 'Hello world' },
      ] },
    ]
    const db: any[] = [
      u(1),
      { role: 'assistant', id: 45, content: '', streaming: true, blocks: [
        { type: 'text', text: 'Hello' },
        { type: 'tool_use', name: 'Bash', id: 'tu1', done: true },
      ] },
    ]
    const merged = rebuildFromDb(live, db as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    expect((reply.blocks || []).map((b: any) => b.type)).toEqual(['text', 'tool_use'])
    expect((reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join(''))
      .toBe('Hello world')
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use')).toHaveLength(1)
  })

  it('case 0: reproduces the reported multi-tool turn without duplicating or reordering', () => {
    // The exact reported shape at scale: several tool calls interleaved with
    // text, live holding only the opening text. Every DB block must appear once,
    // in DB order.
    const live: any[] = [
      u(1),
      { role: 'assistant', id: 46, content: '', streaming: true, parentQueueId: '1', blocks: [
        { type: 'text', text: 'a' },
      ] },
    ]
    const db: any[] = [
      u(1),
      { role: 'assistant', id: 46, content: '', streaming: true, blocks: [
        { type: 'text', text: 'a' },
        { type: 'tool_use', name: 'Bash', id: 'tu1', done: true },
        { type: 'text', text: 'b' },
        { type: 'tool_use', name: 'Read', id: 'tu2', done: true },
        { type: 'text', text: 'c' },
      ] },
    ]
    const merged = rebuildFromDb(live, db as any, true)
    const reply = merged.find((m: any) => m.role === 'assistant')!
    expect((reply.blocks || []).map((b: any) => b.type)).toEqual([
      'text', 'tool_use', 'text', 'tool_use', 'text',
    ])
    expect((reply.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join(''))
      .toBe('abc')
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use').map((b: any) => b.id))
      .toEqual(['tu1', 'tu2'])
  })
})

describe('messageText', () => {
  it('returns block text when blocks are present', () => {
    const m = { role: 'user', content: 'raw', blocks: [{ type: 'text', text: 'Hello' }] } as any
    expect(messageText(m)).toBe('Hello')
  })

  it('returns plain content unchanged', () => {
    const m = { role: 'user', content: 'Hello world' } as any
    expect(messageText(m)).toBe('Hello world')
  })

  it('unwraps blocks-format JSON content', () => {
    const m = { role: 'user', content: '{"blocks":[{"type":"text","text":"from blocks"}]}' } as any
    expect(messageText(m)).toBe('from blocks')
  })

  it('unwraps bare content-array JSON content', () => {
    const m = { role: 'user', content: '[{"type":"text","text":"from array"}]' } as any
    expect(messageText(m)).toBe('from array')
  })

  it('unwraps ACP notification wrapper content', () => {
    const m = {
      role: 'user',
      content: JSON.stringify({ content: { text: 'from acp', type: 'text' }, messageId: 'm1', sessionUpdate: 'user_message_chunk' }),
    } as any
    expect(messageText(m)).toBe('from acp')
  })

  it('unwraps nested ACP notification inside a text block', () => {
    const m = {
      role: 'user',
      content: JSON.stringify({
        blocks: [
          { type: 'text', text: JSON.stringify({ content: { text: 'nested msg', type: 'text' }, sessionUpdate: 'user_message_chunk' }) },
        ],
      }),
    } as any
    expect(messageText(m)).toBe('nested msg')
  })

  it('returns empty for recognized wrapper with no text (content match normalization)', () => {
    const m = { role: 'user', content: '{"blocks":[{"type":"tool_use","name":"bash"}]}' } as any
    expect(messageText(m)).toBe('')
  })

  it('returns raw content for unrecognized JSON', () => {
    const m = { role: 'user', content: '{"foo":"bar"}' } as any
    expect(messageText(m)).toBe('{"foo":"bar"}')
  })

  it('returns raw content for non-JSON bracket text', () => {
    const m = { role: 'user', content: '[PWA] Service Worker skipped' } as any
    expect(messageText(m)).toBe('[PWA] Service Worker skipped')
  })
})

// ── ws_error / ws_warning structured error fields ──
describe('ws_error / ws_warning structured error fields', () => {
  it('ws_error attaches error_code/http_status/error_source to streaming assistant', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_error',
      text: 'ACP error -32603: Internal error',
      reason: 'backend_exit',
      errorCode: -32603,
      httpStatus: 500,
      errorSource: 'agent',
    })
    const sm = s[0]
    expect(sm.blocks).toHaveLength(1)
    expect(sm.blocks[0].type).toBe('error')
    expect(sm.blocks[0].error_code).toBe(-32603)
    expect(sm.blocks[0].http_status).toBe(500)
    expect(sm.blocks[0].error_source).toBe('agent')
  })

  it('ws_warning attaches error_code/http_status/error_source to streaming assistant', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_warning',
      text: 'Internal error',
      reason: 'request_failed',
      errorCode: -32603,
      httpStatus: 500,
      errorSource: 'agent',
    })
    const sm = s[0]
    expect(sm.blocks).toHaveLength(1)
    expect(sm.blocks[0].type).toBe('warning')
    expect(sm.blocks[0].error_code).toBe(-32603)
    expect(sm.blocks[0].http_status).toBe(500)
    expect(sm.blocks[0].error_source).toBe('agent')
  })

  // error_detail is what makes a placeholder code (-32603) actionable; if the
  // reducer drops it the banner silently regresses to the bare code.
  it('ws_warning carries the agent-reported error_detail', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_warning',
      text: 'AI request refused by the agent',
      reason: 'refused',
      errorCode: -32603,
      errorSource: 'agent',
      errorDetail: 'Bad substitution: o.gaps.join',
    })
    expect(s[0].blocks[0].error_detail).toBe('Bad substitution: o.gaps.join')
  })

  it('ws_error carries the agent-reported error_detail', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_error',
      text: 'ACP error -32603: Internal error',
      reason: 'backend_exit',
      errorDetail: 'Bad substitution: x',
    })
    expect(s[0].blocks[0].error_detail).toBe('Bad substitution: x')
  })

  it('ws_error without structured fields stays compatible', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, { type: 'ws_error', text: 'oops', reason: 'timeout' })
    const sm = s[0]
    expect(sm.blocks).toHaveLength(1)
    expect(sm.blocks[0].error_code).toBeUndefined()
    expect(sm.blocks[0].http_status).toBeUndefined()
    expect(sm.blocks[0].error_source).toBeUndefined()
    expect(sm.blocks[0].error_detail).toBeUndefined()
  })

  // login_cmd is what makes an auth_required banner actionable: the button
  // copies this exact string. Dropping it in the reducer leaves the user with
  // prose they have to retype by hand (and no working action at all, since
  // "reset session" is deliberately not offered for this reason).
  it('ws_error carries the structured login command', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_error',
      text: 'The agent is not signed in. Run `cmdc login`.',
      reason: 'auth_required',
      loginCmd: 'cmdc login',
    })
    expect(s[0].blocks[0].reason).toBe('auth_required')
    expect(s[0].blocks[0].login_cmd).toBe('cmdc login')
  })

  it('ws_error carries the backend-declared login hint', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_error',
      text: 'Not signed in',
      reason: 'auth_required',
      loginCmd: 'cmdc login',
      loginHint: '运行 cmdc login',
    })
    expect(s[0].blocks[0].login_hint).toBe('运行 cmdc login')
  })

  it('ws_warning carries the structured login command', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_warning',
      text: 'Not signed in',
      reason: 'auth_required',
      loginCmd: 'cmdc login',
    })
    expect(s[0].blocks[0].login_cmd).toBe('cmdc login')
  })

  // The in-app sign-in button needs both the backend id (which endpoint to
  // call) and the capability bit. Losing either in the reducer leaves the live
  // banner without the button until the message is reloaded from the DB.
  it('ws_error carries the backend and QR-login flag', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_error',
      text: 'Not signed in',
      reason: 'auth_required',
      loginCmd: 'doubao login',
      backend: 'doubao',
      loginQR: true,
    })
    expect(s[0].blocks[0].backend).toBe('doubao')
    expect(s[0].blocks[0].login_qr).toBe(true)
  })

  it('ws_warning carries the backend and QR-login flag', () => {
    let s: any[] = [{ role: 'assistant', id: 1, content: '', blocks: [], streaming: true }]
    s = chatMessageReducer(s, {
      type: 'ws_warning',
      text: 'Not signed in',
      reason: 'auth_required',
      loginCmd: 'doubao login',
      backend: 'doubao',
      loginQR: true,
    })
    expect(s[0].blocks[0].backend).toBe('doubao')
    expect(s[0].blocks[0].login_qr).toBe(true)
  })
})

// ── Conversation ordering after refresh ──
//
// A queued message is NOT part of the conversation `messages` array: it lives
// in the queue store until the backend materializes it into chat_history at
// dequeue time. Its DB id therefore always precedes the reply it produced, so
// ordering is a plain numeric-id sort — no reply anchor is needed (the whole
// anchorRepliesToQuestions machinery was removed with the queue refactor).
describe('conversation ordering after refresh (DB-id sort)', () => {
  const aMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
    ({ role: 'assistant', id, content: '', blocks: content ? [{ type: 'text', text: content }] : [], createdAt: '2026-01-01T00:00:01Z', ...extra })
  const uMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
    ({ role: 'user', id, content, blocks: content ? [{ type: 'text', text: content }] : [], files: [], createdAt: '2026-01-01T00:00:01Z', ...extra })

  it('a still-queued message is absent from the array; DB rows keep id order', () => {
    // Q2 is still waiting in the queue, so it has no chat_history row and is
    // not in the array at all. Only Q1 and reply1 are DB-backed.
    const dbMsgs: any[] = [
      uMsg(1, 'Q1', { createdAt: '2026-01-01T00:00:01Z' }),
      aMsg(2, 'reply1', { streaming: true, createdAt: '2026-01-01T00:00:02Z' }),
    ]
    const merged = rebuildFromDb([], dbMsgs as any)

    expect(merged.map((m: any) => `${m.role}:${String(m.id)}${m.streaming ? ':S' : ''}`))
      .toEqual(['user:1', 'assistant:2:S'])
  })

  it('a drained message keeps its DB-id order (question before reply)', () => {
    // Q2 was materialized into chat_history (id=3) and reply1 (id=2) is still
    // streaming. The reply sorts by its own DB id, not by any transient
    // domain, so the visual order is Q1 → reply1 → Q2 by id.
    const dbMsgs: any[] = [
      uMsg(1, 'Q1', { createdAt: '2026-01-01T00:00:01Z' }),
      aMsg(2, 'reply1', { streaming: true, createdAt: '2026-01-01T00:00:02Z' }),
      uMsg(3, 'Q2', { createdAt: '2026-01-01T00:00:03Z' }),
    ]
    const merged = rebuildFromDb([], dbMsgs as any)

    expect(merged.map((m: any) => `${m.role}:${String(m.id)}${m.streaming ? ':S' : ''}`))
      .toEqual(['user:1', 'assistant:2:S', 'user:3'])
  })

  it('refresh keeps a live placeholder and adopts its DB row id (SPA refresh mid-stream)', () => {
    // SPA refresh (not a full reload): the live placeholder survives in memory
    // with a transient drain-* id. The rebuild matches it to its DB streaming
    // row (id=2) and adopts that id, so it sorts by DB id — after Q1, before
    // the materialized Q2 (id=3). The optimistic Q1 bubble is dropped (the DB
    // row is authoritative).
    const messages: any[] = [
      { role: 'user', id: 'pending-A', content: 'Q1', blocks: [{ type: 'text', text: 'Q1' }], seq: 1, queueId: 'pending-A' },
      { role: 'assistant', id: 'drain-r1', content: '', blocks: [{ type: 'text', text: 'reply1' }], streaming: true, seq: 2 },
      { role: 'user', id: 'pending-B', content: 'Q2', blocks: [{ type: 'text', text: 'Q2' }], seq: 3, queueId: 'pending-B' },
    ]
    const dbMsgs: any[] = [
      uMsg(1, 'Q1', { createdAt: '2026-01-01T00:00:01Z' }),
      aMsg(2, 'reply1', { streaming: true, createdAt: '2026-01-01T00:00:02Z' }),
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)

    // Q2 has no DB row yet (still queued), so it is dropped from the array; the
    // live placeholder adopts id=2 and stays streaming.
    expect(merged.map((m: any) => `${m.role}:${String(m.id)}${m.streaming ? ':S' : ''}`))
      .toEqual(['user:1', 'assistant:2:S'])
  })

  it('plain DB-id ordering reproduces the old anchor contract without any anchor field', () => {
    // The old contract needed parentQueueId to keep a reply under its question
    // when the queued bubble carried a large seq. Under the new contract the
    // materialized question row (id=1) precedes its finalized reply (id=2) and
    // the next materialized question (id=3) follows — a plain id sort suffices.
    const msgs = [
      { role: 'user', id: 1, content: 'Q1' },
      { role: 'assistant', id: 2, content: 'reply1' },
      { role: 'user', id: 3, content: 'Q2' },
    ] as any[]
    sortMessages(msgs)
    expect(msgs.map((m: any) => `${m.role}:${String(m.id)}`)).toEqual(['user:1', 'assistant:2', 'user:3'])
  })
})

// ── In-flight direct-send guard (user bubble vanishes after stale db_load) ──
//
// Reported: sending a message in an IDLE session sometimes shows the assistant
// reply streaming while the user's own bubble is completely absent, restored
// only by a manual refresh (full db_load).
//
// Root cause: a loadHistory GET that was already in flight BEFORE the send POST
// committed its row (e.g. the done-triggered reload of the previous turn, or a
// slow panel-open load) returns a DB snapshot that predates the new row.
// rebuildFromDb then drops the just-pushed optimistic bubble as "transient
// without a DB row"; nothing re-creates it (the user_message self-echo only
// adopts an EXISTING bubble). The next full reload (refresh / done of the
// current turn) finally restores it — exactly the reported behavior.
describe('in-flight direct-send guard in rebuildFromDb', () => {
  beforeEach(() => { resetInFlightSendsForTest() })
  afterEach(() => { resetInFlightSendsForTest() })

  const u = (id: unknown, content: string, extra: Record<string, unknown> = {}) =>
    ({ role: 'user' as const, id, content, blocks: content ? [{ type: 'text', text: content }] : [], files: [], createdAt: '2026-01-01T00:00:01Z', ...extra })
  const a = (id: unknown, content: string, extra: Record<string, unknown> = {}) =>
    ({ role: 'assistant' as const, id, content, blocks: content ? [{ type: 'text', text: content }] : [], createdAt: '2026-01-01T00:00:02Z', ...extra })

  it('keeps an optimistic direct-send bubble when a stale db_load snapshot predates its row', () => {
    trackInFlightSend('pending-msg2')
    const state: any[] = [
      u(1, 'msg1'),
      a(2, 'reply1'),
      u('pending-msg2', 'msg2', { seq: 99, queueId: 'pending-msg2' }),
    ]
    // The stale GET was fetched before the POST committed msg2 — snapshot has
    // only msg1/reply1.
    const staleDb: any[] = [u(1, 'msg1'), a(2, 'reply1')]
    const merged = rebuildFromDb(state, staleDb)
    const user2 = merged.filter((m: any) => m.role === 'user' && messageText(m) === 'msg2')
    expect(user2).toHaveLength(1)
    expect(user2[0].id).toBe('pending-msg2')
    // It sorts after all DB-backed history (bottom), where the send pipeline
    // expects it while it awaits DB ack.
    expect(merged.map((m: any) => `${m.role}:${String(m.id)}`)).toEqual(['user:1', 'assistant:2', 'user:pending-msg2'])
  })

  it('keeps an ALREADY-ADOPTED (numeric id) in-flight bubble against a stale snapshot', () => {
    // sendMessageNow's POST already returned and the bubble adopted its DB id
    // (id=3, queueId preserved as the pending string id). A stale pre-commit
    // GET still lands afterwards — the bubble is non-transient (numeric id) yet
    // must not be dropped.
    trackInFlightSend('pending-msg2')
    const state: any[] = [
      u(1, 'msg1'),
      a(2, 'reply1'),
      u(3, 'msg2', { queueId: 'pending-msg2' }),
    ]
    const staleDb: any[] = [u(1, 'msg1'), a(2, 'reply1')]
    const merged = rebuildFromDb(state, staleDb)
    const user2 = merged.filter((m: any) => m.role === 'user' && messageText(m) === 'msg2')
    expect(user2).toHaveLength(1)
    expect(user2[0].id).toBe(3)
    expect(merged.map((m: any) => `${m.role}:${String(m.id)}`)).toEqual(['user:1', 'assistant:2', 'user:3'])
  })

  it('drops the transient bubble normally when its queueId is NOT in-flight (no regression)', () => {
    const state: any[] = [
      u(1, 'msg1'),
      a(2, 'reply1'),
      u('stale-bubble', 'msg2', { seq: 99, queueId: 'stale-bubble' }),
    ]
    const staleDb: any[] = [u(1, 'msg1'), a(2, 'reply1')]
    const merged = rebuildFromDb(state, staleDb)
    expect(merged.filter((m: any) => m.role === 'user' && m.content === 'msg2')).toHaveLength(0)
  })

  it('releases the guard once a db_load snapshot contains the row (send fully acked)', () => {
    trackInFlightSend('pending-msg2')
    // The POST returned, so the bubble adopted its numeric DB id
    // (optimistic_adopt_id) and kept the string queueId as the in-flight key.
    const state: any[] = [
      u(1, 'msg1'),
      a(2, 'reply1'),
      u(3, 'msg2', { queueId: 'pending-msg2' }),
    ]
    // Fresh snapshot now includes the committed row (id=3). The row carries NO
    // queueId: chat_history has no such column (it was dropped when the queue
    // moved to its own table), so the release must key off the bubble's adopted
    // numeric id — not off a field the snapshot can never contain.
    const freshDb: any[] = [u(1, 'msg1'), a(2, 'reply1'), u(3, 'msg2')]
    const merged = rebuildFromDb(state, freshDb)
    // Bubble replaced by the authoritative DB row.
    expect(merged.filter((m: any) => m.role === 'user' && messageText(m) === 'msg2')).toHaveLength(1)
    expect(merged.find((m: any) => m.role === 'user' && messageText(m) === 'msg2')!.id).toBe(3)
    // Guard released: a subsequent stale rebuild would NOT resurrect it.
    const staleDb: any[] = [u(1, 'msg1'), a(2, 'reply1')]
    const merged2 = rebuildFromDb([u(1, 'msg1'), a(2, 'reply1'), u(3, 'msg2', { queueId: 'pending-msg2' })], staleDb)
    expect(merged2.filter((m: any) => m.role === 'user' && messageText(m) === 'msg2')).toHaveLength(0)
  })

  it('does NOT duplicate an adopted bubble when the snapshot carries its row (realistic rows)', () => {
    // Reported: sending a message showed TWO identical user bubbles; switching
    // away and back (a full db_load) fixed it.
    //
    // Root cause: the guard-release loop keyed off `db.queueId`, but a real
    // chat_history row has NO queueId (the column was dropped in the queue
    // refactor and ChatMessage has no such field). So the guard was NEVER
    // released for a direct send. The bubble then hit the in-flight branch,
    // which keeps it even though the authoritative snapshot already carries the
    // same numeric id — and the DB row was appended as well → two bubbles.
    trackInFlightSend('pending-msg2')
    // Direct send to an idle session: the POST returned, so the optimistic
    // bubble adopted its numeric DB id (optimistic_adopt_id) and kept the
    // string queueId as the in-flight key.
    const state: any[] = [
      u(1, 'msg1'),
      a(2, 'reply1'),
      u(3, 'msg2', { queueId: 'pending-msg2' }),
    ]
    // Authoritative snapshot containing the very same row.
    const db: any[] = [u(1, 'msg1'), a(2, 'reply1'), u(3, 'msg2')]
    const merged = rebuildFromDb(state, db, false)
    const msg2 = merged.filter((m: any) => m.role === 'user' && messageText(m) === 'msg2')
    expect(msg2).toHaveLength(1)
    // The single copy is the authoritative DB row (guard released), not the
    // stale optimistic object.
    expect(msg2[0].queueId).toBeUndefined()
    expect(isInFlightSend('pending-msg2')).toBe(false)
  })

  it('untrackInFlightSend releases the guard on send failure', () => {
    trackInFlightSend('pending-msg2')
    untrackInFlightSend('pending-msg2')
    const state: any[] = [
      u(1, 'msg1'),
      u('pending-msg2', 'msg2', { seq: 99, queueId: 'pending-msg2' }),
    ]
    const staleDb: any[] = [u(1, 'msg1')]
    const merged = rebuildFromDb(state, staleDb)
    expect(merged.filter((m: any) => m.role === 'user' && m.content === 'msg2')).toHaveLength(0)
  })

  it('the in-flight guard is keyed by queueId even when the id is already numeric', () => {
    // An ENQUEUED message never enters the messages array at all (it lives in
    // the queue store), so rebuildFromDb has no queued-bubble branch any more.
    // The remaining guard covers a DIRECT send whose bubble adopted its DB id
    // from the POST response but whose row a stale snapshot still lacks: the
    // queueId (not the numeric id) is the in-flight key.
    trackInFlightSend('pending-msg2')
    const state: any[] = [
      u(1, 'msg1'),
      a(2, 'reply1'),
      u(3, 'msg2', { queueId: 'pending-msg2' }),
    ]
    const staleDb: any[] = [u(1, 'msg1'), a(2, 'reply1')]
    const merged = rebuildFromDb(state, staleDb)
    const msg2 = merged.filter((m: any) => m.role === 'user' && messageText(m) === 'msg2')
    expect(msg2).toHaveLength(1)
    expect(msg2[0].id).toBe(3)
    // A STALE snapshot must NOT release the guard — that is the whole point of
    // it (the row exists; this GET just predates it).
    expect(isInFlightSend('pending-msg2')).toBe(true)

    // A FRESH snapshot that carries the row does release it, so a later stale
    // rebuild drops the bubble as usual instead of resurrecting it. The row has
    // no queueId (real rows never do) — the release keys off the numeric id.
    rebuildFromDb(state, [u(1, 'msg1'), a(2, 'reply1'), u(3, 'msg2')])
    expect(isInFlightSend('pending-msg2')).toBe(false)
  })

  // A queued message that was just DRAINED is announced with a user_message
  // event AFTER its row commits, and the frontend renders it as a _remote
  // bubble. removeQueued releases its in-flight guard at that moment, so
  // nothing else protects it from a stale snapshot — which is exactly how the
  // user's own queued message disappeared while the assistant reply stayed
  // ("只出现助手消息" until the whole turn finished).
  describe('announced (user_message) bubbles survive a stale snapshot', () => {
    it('keeps a numeric-id _remote user bubble while the session is running', () => {
      const state: any[] = [
        u(1, 'msg1'),
        a(2, 'reply1'),
        u(3, 'drained', { _remote: true }),
        a(4, 'reply2', { streaming: true }),
      ]
      // A GET issued before the drain committed rows 3/4.
      const staleDb: any[] = [u(1, 'msg1'), a(2, 'reply1')]
      const merged = rebuildFromDb(state, staleDb, true)
      expect(merged.filter((m: any) => m.role === 'user' && messageText(m) === 'drained')).toHaveLength(1)
    })

    it('drops it once the run is over, so a rewind still converges', () => {
      // Rewind cancels the run first, so sessionRunning is false by the time it
      // reloads — the bubble must NOT survive the truncation.
      const state: any[] = [u(1, 'msg1'), a(2, 'reply1'), u(3, 'drained', { _remote: true })]
      const afterRewind: any[] = [u(1, 'msg1'), a(2, 'reply1')]
      const merged = rebuildFromDb(state, afterRewind, false)
      expect(merged.filter((m: any) => m.role === 'user' && messageText(m) === 'drained')).toHaveLength(0)
    })

    it('does not duplicate the bubble when the snapshot DOES carry the row', () => {
      const state: any[] = [u(1, 'msg1'), u(3, 'drained', { _remote: true })]
      const freshDb: any[] = [u(1, 'msg1'), u(3, 'drained')]
      const merged = rebuildFromDb(state, freshDb, true)
      expect(merged.filter((m: any) => m.role === 'user' && String(m.id) === '3')).toHaveLength(1)
    })
  })
})

describe('sub-agent parent grouping (reducer)', () => {
  const streamingMsg = (): any => ({
    id: 1,
    role: 'assistant',
    content: '',
    blocks: [],
    streaming: true,
    createdAt: '2026-01-01T00:00:00Z',
  })

  it('ws_content with parentToolCallId tags the block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_content', text: 'child', parentToolCallId: 'call_p' })
    expect(s[0].blocks![0]).toMatchObject({ type: 'text', text: 'child', parent_tool_call_id: 'call_p' })
  })

  it('ws_content top-level has no parent field', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_content', text: 'parent' })
    expect(s[0].blocks![0].parent_tool_call_id).toBeUndefined()
  })

  it('parent and child text do not merge into one block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_content', text: 'parent ' })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'child', parentToolCallId: 'call_p' })
    s = chatMessageReducer(s, { type: 'ws_content', text: ' parent2' })
    // The resumed parent text coalesces back into the PARENT's own block (the
    // interleaved child block is another parent, so it is stepped over, not a
    // boundary). Parent and child still never share a block.
    const texts = s[0].blocks!.filter((b: any) => b.type === 'text')
    expect(texts.length).toBe(2)
    expect(texts[0]).toMatchObject({ text: 'parent  parent2' })
    expect(texts[0].parent_tool_call_id).toBeUndefined()
    expect(texts[1]).toMatchObject({ text: 'child', parent_tool_call_id: 'call_p' })
  })

  it('interleaved sub-agent thinking coalesces per parent', () => {
    let s = [streamingMsg()]
    // Two sub-agents stream concurrently; each one's reasoning is continuous.
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'Let', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'I will inspect the handler', parentToolCallId: 'call_b' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: ' me look at the key files', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: ' then the reducer', parentToolCallId: 'call_b' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: '.ts, ContentBlocks.vue.', parentToolCallId: 'call_a' })

    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(2)
    expect(thinks[0]).toMatchObject({
      text: 'Let me look at the key files.ts, ContentBlocks.vue.',
      parent_tool_call_id: 'call_a',
    })
    expect(thinks[1]).toMatchObject({
      text: 'I will inspect the handler then the reducer',
      parent_tool_call_id: 'call_b',
    })
  })

  it('own tool_use still separates that parent\'s thinking', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'before', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_tool_use', data: { id: 't1', name: 'Read', parent_tool_call_id: 'call_a' } as any })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'after', parentToolCallId: 'call_a' })
    // A foreign agent's interleaved thinking must not resurrect the merge.
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'other', parentToolCallId: 'call_b' })

    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(3)
    expect(thinks[0].text).toBe('before')
    expect(thinks[1].text).toBe('after')
    expect(thinks[2]).toMatchObject({ text: 'other', parent_tool_call_id: 'call_b' })
  })

  it('ws_thinking with parentToolCallId tags the block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'reason', key: 'k1', parentToolCallId: 'call_p' })
    expect(s[0].blocks![0]).toMatchObject({ type: 'thinking', text: 'reason', parent_tool_call_id: 'call_p' })
  })

  it('child thinking does not merge into parent thinking', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'pt' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'ct', parentToolCallId: 'call_p' })
    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(2)
    expect(thinks[0].text).toBe('pt')
    expect(thinks[1]).toMatchObject({ text: 'ct', parent_tool_call_id: 'call_p' })
  })

  it('ws_tool_use marks a waiting call queued, and clears it when it starts', () => {
    // A sequential batch announces every call with its arguments. The waiting
    // cards must read as waiting, and the frame that starts a call must clear
    // the flag — otherwise the running card keeps claiming it is queued.
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_tool_use', data: { id: 't1', name: 'Bash', input: { command: 'make' }, done: false, queued: true } as any })
    expect(s[0].blocks![0]).toMatchObject({ type: 'tool_use', id: 't1', queued: true, done: false })

    s = chatMessageReducer(s, { type: 'ws_tool_use', data: { id: 't1', name: 'Bash', input: { command: 'make' }, done: false, queued: false } as any })
    expect(s[0].blocks![0].queued).toBe(false)
  })

  it('ws_tool_use records parent_tool_call_id', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_tool_use', data: { id: 't1', name: 'Read', parent_tool_call_id: 'call_p' } as any })
    expect(s[0].blocks![0]).toMatchObject({ type: 'tool_use', id: 't1', parent_tool_call_id: 'call_p' })
  })

  it('ws_tool_use records Agent Team member attribution', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, {
      type: 'ws_tool_use',
      data: { id: 'call_a', name: 'Agent', member_name: 'probe-alpha', member_color: 'blue' } as any,
    })
    expect(s[0].blocks![0]).toMatchObject({
      type: 'tool_use',
      id: 'call_a',
      member_name: 'probe-alpha',
      member_color: 'blue',
    })
  })

  it('ws_content records Agent Team member attribution on the new text block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, {
      type: 'ws_content',
      text: 'hello',
      parentToolCallId: 'call_a',
      memberName: 'probe-alpha',
      memberColor: 'blue',
    })
    expect(s[0].blocks![0]).toMatchObject({
      type: 'text',
      text: 'hello',
      parent_tool_call_id: 'call_a',
      member_name: 'probe-alpha',
      member_color: 'blue',
    })
  })

  it('ws_content backfills a member name that arrives on a later delta of the same block', () => {
    // The block can open on a frame that lost the member name (resumed session
    // replay) while a later delta of the SAME block carries it. Mirrors the
    // backend's late-attribution rule; without it the live block stays
    // unattributed while the reloaded one is attributed.
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_content', text: '接下来', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, {
      type: 'ws_content',
      text: '修改 store.ts。',
      parentToolCallId: 'call_a',
      memberName: 'probe-alpha',
      memberColor: 'blue',
    })
    expect(s[0].blocks).toHaveLength(1)
    expect(s[0].blocks![0]).toMatchObject({
      text: '接下来修改 store.ts。',
      member_name: 'probe-alpha',
      member_color: 'blue',
    })
  })

  it('ws_thinking backfills a member name that arrives on a later delta', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'reasoning', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, {
      type: 'ws_thinking',
      text: ' more',
      parentToolCallId: 'call_a',
      memberName: 'probe-alpha',
      memberColor: 'blue',
    })
    expect(s[0].blocks).toHaveLength(1)
    expect(s[0].blocks![0]).toMatchObject({
      text: 'reasoning more',
      member_name: 'probe-alpha',
      member_color: 'blue',
    })
  })
})

describe('sub-agent thinking_done', () => {
  const streamingMsg = (): any => ({
    id: 1, role: 'assistant', content: '', blocks: [], streaming: true, createdAt: '2026-01-01T00:00:00Z',
  })

  it('marks a sub-agent thinking block done when done carries its parent', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'child thought', parentToolCallId: 'call_p' })
    s = chatMessageReducer(s, { type: 'ws_thinking_done', parentToolCallId: 'call_p' })
    const think = s[0].blocks!.find((b: any) => b.type === 'thinking')!
    expect(think.done).toBe(true)
    expect(think.parent_tool_call_id).toBe('call_p')
  })

  it('thinking_done is parent-scoped (closes its own agent, not the last block)', () => {
    let s = [streamingMsg()]
    // A starts, B interleaves, A emits one more delta, then A finishes. The
    // LAST block belongs to B, so an unfiltered done would wrongly close B.
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'A reasoning', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'B reasoning', parentToolCallId: 'call_b' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: ' more A', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_thinking_done', parentToolCallId: 'call_a' })
    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(2)
    expect(thinks[0]).toMatchObject({ parent_tool_call_id: 'call_a', done: true })
    expect(thinks[1]).toMatchObject({ parent_tool_call_id: 'call_b' })
    expect(thinks[1].done).toBeFalsy()
  })

  it('top-level thinking_done does not close a sub-agent block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'child', parentToolCallId: 'call_p' })
    s = chatMessageReducer(s, { type: 'ws_thinking_done' })
    const think = s[0].blocks!.find((b: any) => b.type === 'thinking')!
    expect(think.done).toBeFalsy()
  })

  it('empty ws_thinking does not open a block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: '', parentToolCallId: 'call_a' })
    expect(s[0].blocks!.filter((b: any) => b.type === 'thinking').length).toBe(0)
    // A real delta afterwards still creates the block normally.
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'real', parentToolCallId: 'call_a' })
    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(1)
    expect(thinks[0].text).toBe('real')
  })

  // Models emit lone space tokens between reasoning runs. With nothing to merge
  // into (a tool call closed the previous block) the space used to OPEN a block
  // whose entire content it was — an expandable 「深度思考」chip holding nothing.
  it('whitespace-only ws_thinking does not open a block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'real reasoning', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_tool_use', data: { id: 't1', name: 'Bash', parent_tool_call_id: 'call_a' } as any })
    for (const ws of [' ', '  ', '\n', '\t']) {
      s = chatMessageReducer(s, { type: 'ws_thinking', text: ws, parentToolCallId: 'call_a' })
    }
    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(1)
    expect(thinks[0].text).toBe('real reasoning')
    // A real delta afterwards still opens one.
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'next', parentToolCallId: 'call_a' })
    expect(s[0].blocks!.filter((b: any) => b.type === 'thinking').length).toBe(2)
  })

  // The other half of the rule: a space BETWEEN two words must survive, or they
  // glue together ("letme" instead of "let me"). Only opening is refused.
  it('whitespace ws_thinking still appends to an open block', () => {
    let s = [streamingMsg()]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'let', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: ' ', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'me', parentToolCallId: 'call_a' })
    const thinks = s[0].blocks!.filter((b: any) => b.type === 'thinking')
    expect(thinks.length).toBe(1)
    expect(thinks[0].text).toBe('let me')
  })
})

// ---------------------------------------------------------------------------
// In-progress thinking markers (A-plan): a still-streaming thinking block is
// represented in the streaming row as {think_id, in_progress:true}. Without it
// a session switch lost the already-emitted prefix and the next delta opened a
// second, done-less block that spun forever.
// ---------------------------------------------------------------------------
describe('in-progress thinking marker (switch-back losslessness)', () => {
  const streamingMsg = (blocks: any[]): any => ({
    role: 'assistant', id: 42, content: '', blocks, streaming: true, parentQueueId: '1',
  })

  it('adopts the in_progress marker think_id onto the live streaming block', () => {
    // The live block was built from deltas and has no think_id; the DB row has
    // an in_progress marker for the same block. Adoption links the two so the
    // render layer can lazy-load the prefix.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([{ type: 'thinking', text: 'deltas after switch' }]),
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      {
        role: 'assistant', id: 42, content: '', streaming: true,
        blocks: [{ type: 'thinking', think_id: 'th_live', in_progress: true }],
      },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    const thinks = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinks).toHaveLength(1, 'marker must be adopted, not duplicated')
    expect(thinks[0].think_id).toBe('th_live')
    expect(thinks[0].in_progress).toBe(true)
    expect(thinks[0].text).toBe('deltas after switch', 'live deltas must survive')
  })

  it('is idempotent: a second db_load does not re-target an earlier finished block', () => {
    // The scan picks "the last think_id-less block of this parent". After the
    // first adoption the streaming block HAS an id, so a second db_load (which
    // happens routinely mid-stream: panel open, foreground resync, WS reconnect)
    // would skip it and land on an earlier, already-finished block — giving two
    // blocks the same think_id. That collides in the v-for key and makes the
    // finished block lazy-load the streaming block's prefix.
    const live = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([
        { type: 'thinking', text: 'X reasoning', done: true },
        { type: 'tool_use', name: 'Read', id: 'call_t', done: true },
        { type: 'thinking', text: 'Z deltas' },
      ]),
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      {
        role: 'assistant', id: 42, content: '', streaming: true,
        blocks: [
          { type: 'thinking', think_id: 'th_x', done: true },
          { type: 'tool_use', name: 'Read', id: 'call_t', done: true },
          { type: 'thinking', think_id: 'th_z', in_progress: true },
        ],
      },
    ]

    let merged = rebuildFromDb(live, dbMsgs as any)
    merged = rebuildFromDb(merged, dbMsgs as any)

    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    const thinks = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    const ids = thinks.map((b: any) => b.think_id).filter(Boolean)
    expect(new Set(ids).size, 'think_id must not repeat (v-for key collision)').toBe(ids.length)
    expect(thinks[0].think_id, 'the finished block must not be mis-adopted').toBeUndefined()
    expect(thinks[1].think_id).toBe('th_z')
    expect(thinks[1].in_progress).toBe(true)
  })

  it('keys a thinking block with the think_id the backend sent', () => {
    // The backend mints a block's identity when it opens and puts it on the WS
    // event, so the client knows it from birth. Before this, the block had no
    // id until a DB snapshot arrived and the client matched them up by
    // POSITION — which mispaired blocks across a session switch (the reported
    // "top block spins forever with its text frozen").
    let s = [streamingMsg([])]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'first', thinkId: 'th_abc' } as any)

    // Assert on the OPENING delta. A later delta would take the coalescing
    // branch, whose backfill would supply the id even if the push had not —
    // masking a regression in exactly the line under test.
    expect(s[0].blocks![0].think_id, 'id set by the push that opened the block').toBe('th_abc')

    s = chatMessageReducer(s, { type: 'ws_thinking', text: ' second', thinkId: 'th_abc' } as any)
    const blocks = s[0].blocks!
    expect(blocks, 'one block, coalesced').toHaveLength(1)
    expect(blocks[0].think_id, 'carries the backend identity').toBe('th_abc')
    expect(blocks[0].text).toBe('first second')
  })

  it('still works when the server sends no think_id (older server)', () => {
    // Version-skew guard: the payload may lack think_id. The block must still be
    // created and still get a usable key from _key, so a new client against an
    // old server behaves exactly as before.
    const s = chatMessageReducer([streamingMsg([])], { type: 'ws_thinking', text: 'reasoning', key: 'thinking-0' })
    const blocks = s[0].blocks!
    expect(blocks).toHaveLength(1)
    expect(blocks[0].think_id, 'no id invented').toBeUndefined()
    expect(blocks[0]._key, 'the fallback key survives').toBe('thinking-0')
    expect(blocks[0].text).toBe('reasoning')
  })

  it('backfills a missing think_id on a later delta', () => {
    // VERSION-SKEW GUARD, not coverage of the live path. With a current server
    // every block carries its id from the opening delta, so this branch never
    // fires; with an old server the payload has no id, so it also never fires.
    // It covers a block that got an id-less start and later receives an id.
    let s = [streamingMsg([])]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'a', key: 'thinking-0' })
    expect(s[0].blocks![0].think_id, 'no id yet').toBeUndefined()

    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'b', thinkId: 'th_first' } as any)
    const blocks = s[0].blocks!
    expect(blocks, 'still one block').toHaveLength(1)
    expect(blocks[0].think_id, 'backfilled from the delta').toBe('th_first')
    expect(blocks[0].text).toBe('ab')
  })

  it('findThinkingTarget prefers the wire id over position (shared by both streams)', () => {
    // Both the chat reducer and the task-execution stream call this, so the two
    // cannot diverge again. The id lookup must win even when the positional scan
    // would stop short at a tool_use boundary.
    const blocks: any[] = [
      { type: 'thinking', think_id: 'th_X', text: 'TOP' },
      { type: 'tool_use', name: 'Bash', id: 'sub1', done: true },
    ]
    // A positional scan that stops at the tool_use boundary (the real
    // findLastBlockOfType behaviour) finds nothing...
    const positionalStopsAtToolUse = () => {
      for (let i = blocks.length - 1; i >= 0; i--) {
        if (blocks[i].type === 'thinking') return blocks[i]
        if (blocks[i].type === 'tool_use') return undefined
      }
      return undefined
    }
    expect(positionalStopsAtToolUse()).toBeUndefined()
    // ...but the id lookup finds the block, so the caller extends it.
    expect(findThinkingTarget(blocks, 'th_X', positionalStopsAtToolUse)).toBe(blocks[0])
  })

  it('findThinkingTarget refuses a DIFFERENT id but allows an id-less block', () => {
    const other: any[] = [{ type: 'thinking', think_id: 'th_A', text: 'a' }]
    // Different id → must not be extended (would merge two blocks under one key).
    expect(findThinkingTarget(other, 'th_B', () => other[0])).toBeUndefined()

    const idless: any[] = [{ type: 'thinking', text: 'a' }]
    // No id on the block → positional match is all there is (old-server path).
    expect(findThinkingTarget(idless, 'th_B', () => idless[0])).toBe(idless[0])
  })

  it('appends to its own block even when a tool_use sits after it', () => {
    // The reported "top thinking block frozen forever". After a switch-back,
    // mergeStreamBlocks splices the DB flush's blocks in, so a FINISHED tool_use
    // can land right after the live thinking block. A later delta of that same
    // block then hits the tool_use boundary in findBlockByTypeBackward, finds
    // nothing, and used to open a SECOND block — while stamping it with the same
    // think_id. Two blocks, one v-for key: the head one kept its stale text and
    // spun while the new one took the stream.
    //
    // Observed live: block[0] and block[15] both th_2ddda639, textLen frozen at
    // 100 vs growing 55→929→2028→3161.
    const msg: any = {
      role: 'assistant', id: 54910, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_2ddda639', in_progress: true, text: 'x'.repeat(100) },
        { type: 'tool_use', name: 'Bash', id: 'call_00_Ldy5', done: true },
        { type: 'text', text: 'db tail' },
      ],
    }
    let s = [msg]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'y'.repeat(55), thinkId: 'th_2ddda639' } as any)

    const blocks = s[0].blocks as any[]
    const thinks = blocks.filter((b: any) => b.type === 'thinking')
    expect(thinks, 'the delta extends the existing block, it does not open another').toHaveLength(1)
    expect(thinks[0].text, 'stale head text + new delta').toBe('x'.repeat(100) + 'y'.repeat(55))

    const ids = thinks.map((b: any) => b.think_id)
    expect(new Set(ids).size, 'think_id must not repeat (v-for key collision)').toBe(ids.length)

    // The tool_use and text blocks keep their places.
    expect(blocks.map((b: any) => b.type)).toEqual(['thinking', 'tool_use', 'text'])
  })

  it('starts a NEW block when the delta carries a different think_id', () => {
    // A different think_id means the backend considers it a different block —
    // appending would merge two blocks' text under one v-for key. The reducer
    // must use the wire identity, not just position, to decide its target.
    let s = [streamingMsg([])]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'first block', thinkId: 'th_one' } as any)
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'second block', thinkId: 'th_two' } as any)
    const blocks = s[0].blocks!
    expect(blocks, 'two distinct blocks').toHaveLength(2)
    expect(blocks[0]).toMatchObject({ think_id: 'th_one', text: 'first block' })
    expect(blocks[1]).toMatchObject({ think_id: 'th_two', text: 'second block' })
    // Distinct keys — no v-for collision.
    expect(new Set(blocks.map((b: any) => b.think_id)).size).toBe(2)

    // A further delta of the NEWEST block still appends to it.
    s = chatMessageReducer(s, { type: 'ws_thinking', text: '+more', thinkId: 'th_two' } as any)
    const after = s[0].blocks!
    expect(after).toHaveLength(2)
    expect(after[0]).toMatchObject({ think_id: 'th_one', text: 'first block' })
    expect(after[1]).toMatchObject({ think_id: 'th_two', text: 'second block+more' })
  })

  it('keeps appending by position when ids are absent (old server)', () => {
    // No ids on the wire: position is the only signal, and the old behaviour
    // must be preserved exactly.
    let s = [streamingMsg([])]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'a' })
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'b' })
    const blocks = s[0].blocks!
    expect(blocks, 'one coalesced block').toHaveLength(1)
    expect(blocks[0].text).toBe('ab')
  })

  it('does NOT re-open a finished live block with an in_progress marker', () => {
    // The reported "top of the assistant message, never finishes, text never
    // grows" (msgId=54716). block[0] had already finished normally
    // (done=true, 66 chars — it IS the DB's short block th_fe1c10f0). On the
    // 09:56:05 switch-back, adoptThinkingMarkers handed it the in_progress
    // marker of a DIFFERENT block (th_a14f9884, 174512 chars) and forced
    // in_progress back on: `tid=th_a14f9884 inprog=true textLen=66`, spinning
    // forever while the real streaming block opened separately.
    //
    // A block's `done` came from a real thinking_done for that very block, so it
    // must not be undone by a marker belonging to another one.
    const live: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 54716, content: '', streaming: true, blocks: [
        { type: 'thinking', text: 'finished thought', done: true },
        { type: 'tool_use', name: 'Bash', id: 'b1', done: true },
      ] },
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 54716, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_short', done: true },
        { type: 'tool_use', name: 'Bash', id: 'b1', done: true },
        { type: 'thinking', think_id: 'th_long', in_progress: true },
      ] },
    ]
    const merged = rebuildFromDb(live, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.streaming)!
    const finished = (reply.blocks || []).find(
      (b: any) => b.type === 'thinking' && b.text === 'finished thought',
    )
    expect(finished, 'the finished block survives').toBeDefined()
    expect(finished.done, 'it stays finished').toBe(true)
    expect(finished.in_progress, 'and is NOT re-opened as streaming').toBeUndefined()
    expect(finished.think_id, 'nor given another block identity').toBeUndefined()
  })

  it('adopts a done marker onto an unfinished live block, keeping its text', () => {
    // This test previously asserted the opposite (think_id stays undefined),
    // on the premise that "a done marker is handled by the liveHasThinking
    // dedup". That premise was the bug: the dedup DROPS the DB block but never
    // gives the live block its identity or its `done` — so a block whose turn
    // moved on while the client was away stayed an anonymous perpetual spinner.
    //
    // Reported shape: switch away mid-turn, switch back, and a block sits stuck
    // at the TOP of the assistant message, its text never growing while the rest
    // of the reply streams (observed three times as
    // `stall block[0]: done=undefined in_progress=undefined think_id=-`).
    //
    // Adoption must NOT overwrite the live text with the DB marker's stale
    // prefix — the marker has no text at all. Only identity + done are taken.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([{ type: 'thinking', text: 'reasoned' }]),
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      {
        role: 'assistant', id: 42, content: '', streaming: true,
        blocks: [{ type: 'thinking', think_id: 'th_done', done: true }],
      },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    const thinks = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinks, 'no duplicate chip').toHaveLength(1)
    expect(thinks[0].think_id, 'the live block adopts the DB identity').toBe('th_done')
    expect(thinks[0].done, 'and is closed out, so the spinner stops').toBe(true)
    expect(thinks[0].text, 'its own text is preserved').toBe('reasoned')
  })

  it('leaves a live block that is already done alone', () => {
    // The guard that keeps the continuous-stream case working: a live block
    // with done=true renders as a finished chip, so it must not be rewritten
    // (adopting a marker would replace its full text with the DB's stale
    // prefix).
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([{ type: 'thinking', text: 'reasoned', done: true }]),
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      {
        role: 'assistant', id: 42, content: '', streaming: true,
        blocks: [{ type: 'thinking', think_id: 'th_done', done: true }],
      },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    const thinks = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinks).toHaveLength(1)
    expect(thinks[0].think_id, 'an already-finished live block is not rewritten').toBeUndefined()
    expect(thinks[0].text).toBe('reasoned')
  })

  it('skips adoption when a parent has two in_progress markers (ambiguous)', () => {
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([{ type: 'thinking', text: 'live' }]),
    ]
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      {
        role: 'assistant', id: 42, content: '', streaming: true,
        blocks: [
          { type: 'thinking', think_id: 'th_a', in_progress: true },
          { type: 'thinking', think_id: 'th_b', in_progress: true },
        ],
      },
    ]
    const merged = rebuildFromDb(messages, dbMsgs as any)
    const reply = merged.find((m: any) => m.role === 'assistant' && m.id === 42)
    const thinks = (reply.blocks || []).filter((b: any) => b.type === 'thinking')
    expect(thinks.some((b: any) => b.think_id), 'ambiguous parent must not be guessed').toBe(false)
  })

  it('ws_thinking appends to a marker block without writing the literal "undefined"', () => {
    // A marker adopted from the DB has no text; a delta arriving afterwards must
    // seed an empty string rather than concatenating onto undefined.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([{ type: 'thinking', think_id: 'th_live', in_progress: true }]),
    ]
    const next = chatMessageReducer(messages, { type: 'ws_thinking', text: 'delta' })
    const think = (next.find((m: any) => m.id === 42)!.blocks || []).find((b: any) => b.type === 'thinking')!
    expect(think.text).toBe('delta')
    expect(think.text).not.toContain('undefined')
  })

  it('ws_thinking_done clears in_progress and marks the block done', () => {
    const messages: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      streamingMsg([{ type: 'thinking', think_id: 'th_live', in_progress: true, text: 'partial' }]),
    ]
    const next = chatMessageReducer(messages, { type: 'ws_thinking_done' })
    const think = (next.find((m: any) => m.id === 42)!.blocks || []).find((b: any) => b.type === 'thinking')!
    expect(think.done).toBe(true)
    expect(think.in_progress).toBeUndefined()
  })

  it('ws_thinking_done finds the block across a same-parent tool_use', () => {
    // Mirrors the backend's AccumulateBlock, which has NO tool_use boundary.
    // The ACP think-tool path emits thinking_done once when the ToolCall
    // arrives and AGAIN when the think tool completes — by then its tool_use is
    // already in the array. A boundary would stop the scan short and leave the
    // block spinning for the rest of the turn.
    let s = [streamingMsg([])]
    s = chatMessageReducer(s, { type: 'ws_thinking', text: 'A reasoning', parentToolCallId: 'call_a' })
    s = chatMessageReducer(s, {
      type: 'ws_tool_use',
      data: { id: 'call_think', name: 'DeepThink', input: {}, done: false, parent_tool_call_id: 'call_a' } as any,
    })
    s = chatMessageReducer(s, { type: 'ws_thinking_done', parentToolCallId: 'call_a' })
    const think = (s[0].blocks || []).find((b: any) => b.type === 'thinking')!
    expect(think.done).toBe(true)
  })
})

// ---------------------------------------------------------------------------
// mergeThinkingPrefix: stitching a lazy-loaded prefix with live deltas.
// ---------------------------------------------------------------------------
describe('mergeThinkingPrefix', () => {
  it('concatenates when the two halves are disjoint', () => {
    expect(mergeThinkingPrefix('prefix ', 'live')).toBe('prefix live')
  })

  it('returns live when it already covers the prefix', () => {
    expect(mergeThinkingPrefix('prefix', 'prefix and more')).toBe('prefix and more')
  })

  it('returns the prefix when live is a stale subset', () => {
    expect(mergeThinkingPrefix('prefix and more', 'prefix')).toBe('prefix and more')
  })

  it('trims the overlap at the seam', () => {
    // DB prefix ends with "world"; live restarts at "world" (a boundary both
    // paths emitted).
    expect(mergeThinkingPrefix('hello world', 'world and beyond')).toBe('hello world and beyond')
  })

  it('returns live when there is no prefix', () => {
    expect(mergeThinkingPrefix(undefined, 'live')).toBe('live')
    expect(mergeThinkingPrefix('', 'live')).toBe('live')
  })

  it('returns the prefix when live is empty', () => {
    expect(mergeThinkingPrefix('prefix', '')).toBe('prefix')
  })
})

// ---------------------------------------------------------------------------
// thinkingRenderSource: the ONE string both render paths must agree on.
//
// The template path (getThinkingHtml) and the throttled batch path
// (flushBlockHtml) render the same block. When flushBlockHtml rendered
// `block.text` alone, a block carrying a lazy-loaded prefix lost it for one
// frame and got it back the next — alternating every ~300ms, which the user saw
// as the block blanking and refilling ("flashes every few seconds, looks like it
// clears and reloads").
// ---------------------------------------------------------------------------
describe('thinkingRenderSource', () => {
  it('stitches the cached prefix onto live deltas', () => {
    // The reported shape: prefix in chat_thinking, deltas arrived after.
    expect(thinkingRenderSource({ type: 'thinking', think_id: 'th_1', text: 'deltas' }, 'PREFIX '))
      .toBe('PREFIX deltas')
  })

  it('renders the prefix alone when no deltas arrived yet', () => {
    expect(thinkingRenderSource({ type: 'thinking', think_id: 'th_1' }, 'PREFIX ')).toBe('PREFIX ')
  })

  it('renders deltas alone while the prefix is still loading', () => {
    expect(thinkingRenderSource({ type: 'thinking', think_id: 'th_1', text: 'deltas' }, undefined))
      .toBe('deltas')
  })

  it('trims the overlap when both sides emitted the seam', () => {
    expect(thinkingRenderSource({ type: 'thinking', think_id: 'th_1', text: 'world end' }, 'hello world'))
      .toBe('hello world end')
  })

  it('is text-only for a block without a think_id', () => {
    expect(thinkingRenderSource({ type: 'thinking', text: 'plain' }, 'IGNORED')).toBe('plain')
  })

  it('is empty for a block with nothing to show', () => {
    expect(thinkingRenderSource({ type: 'thinking', think_id: 'th_1' })).toBe('')
    expect(thinkingRenderSource(undefined)).toBe('')
  })
})

// ---------------------------------------------------------------------------
// Mid-turn injection (steer) — the message joined the running turn instead of
// being queued, so it must never wait for a drain event that will not arrive.
// ---------------------------------------------------------------------------
describe('mid-turn injection (steer) — no pending chrome on chat messages', () => {
  it('optimistic_adopt_id adopts the DB id for an injected message', () => {
    // An injected message's user_message event lands it in the conversation with
    // its committed DB id, and the optimistic bubble pushed for it adopts that
    // id. There is no `pending` marker to clear any more: a queued message never
    // enters this array (it lives in the queue store until dequeued or injected),
    // and its queue entry is dropped by removeQueued (useMessageQueue) when the
    // backend reports the injection succeeded — see handlePendingAction.
    const messages: any[] = [
      { role: 'user', id: 'pending-1', queueId: 'pending-1', content: 'steered', blocks: [{ type: 'text', text: 'steered' }], seq: nextClientSeq() },
    ]
    const next = chatMessageReducer(messages, {
      type: 'optimistic_adopt_id', id: 'pending-1', dbId: 7,
    })
    const m = next.find((x: any) => x.content === 'steered')!
    expect(m.id).toBe(7)
    expect(m.queueId).toBe('pending-1')
    expect(m.seq).toBeUndefined()
  })

  // DELETED: 'optimistic_adopt_id keeps a queued bubble pending by default'.
  // The premise is inverted by the queue-store refactor: a queued message is not
  // in the conversation array at all, so there is no "queued bubble" here to keep
  // pending — and optimistic_adopt_id adopts the DB id unconditionally instead of
  // leaving a queued bubble's string id in place.

  // DELETED: 'clear_queued_pending drops the pending marker for the injected
  // message'. The `clear_queued_pending` action no longer exists: removing a
  // queue entry is removeQueued(sessionId, queueId) in useMessageQueue.ts
  // (covered by useMessageQueue.test.ts and useSessionManager's
  // handlePendingAction), and a chat message carries no pending marker.

  it('ws_user_message lands an injected message as a normal committed bubble', () => {
    // Cross-device: an injected message is a committed chat_history row, so the
    // receiving device renders it as an ordinary remote bubble with no queue
    // chrome (the reducer has no pending/queued state to set).
    const next = chatMessageReducer([], {
      type: 'ws_user_message',
      data: { messageId: 11, content: 'remote injected', queueId: 'r-1', senderClientId: 'other-device' },
    } as any)
    const m = next[0] as any
    expect(m.id).toBe(11)
    expect(m._remote).toBe(true)
    expect(m._remoteQueueId).toBe('r-1')
    expect(m.pending).toBeUndefined()
    expect(m.queued).toBeUndefined()
  })
})

// ---------------------------------------------------------------------------
// Mid-turn split — the assistant reply is cut in two at the injection point so
// the injected question renders BETWEEN the halves instead of below a reply
// that is still streaming.
// ---------------------------------------------------------------------------
describe('ws_stream_split (mid-turn assistant split)', () => {
  it('finalizes the current bubble and opens a new streaming one at its DB id', () => {
    // Live state: Q1, the streaming reply, and the just-injected Q2. The
    // injected question was materialized into chat_history before the "after"
    // row, so the DB ids already encode the conversational order — no anchor
    // field (the removed parentQueueId) is needed.
    const messages: any[] = [
      { role: 'user', id: 1, content: 'Q1', blocks: [{ type: 'text', text: 'Q1' }] },
      { role: 'assistant', id: 2, content: '', blocks: [{ type: 'text', text: 'before half' }], streaming: true },
      { role: 'user', id: 3, content: 'Q2', blocks: [{ type: 'text', text: 'Q2' }] },
    ]

    const next = chatMessageReducer(messages, {
      type: 'ws_stream_split', messageId: 4,
    })

    const before = next.find((m: any) => m.id === 2)!
    expect(before.streaming).toBeUndefined()
    expect(before.blocks[0].text).toBe('before half')

    const after = next.find((m: any) => m.id === 4)!
    expect(after.role).toBe('assistant')
    expect(after.streaming).toBe(true)
    // No anchor field on the new half — ordering is the DB id alone.
    expect(after.parentQueueId).toBeUndefined()
    expect(after.blocks).toEqual([])

    // The injected question sorts BETWEEN the halves by DB id.
    const ids = next.map((m: any) => m.id)
    expect(ids).toEqual([1, 2, 3, 4])
  })

  it('marks unfinished tool blocks done on the before-half', () => {
    const messages: any[] = [
      { role: 'assistant', id: 2, content: '', streaming: true, blocks: [
        { type: 'tool_use', name: 'Bash', id: 't1', done: false, output: '}' },
      ] },
    ]
    const next = chatMessageReducer(messages, { type: 'ws_stream_split', messageId: 5 })
    const before = next.find((m: any) => m.id === 2)!
    expect(before.blocks[0].done).toBe(true)
    expect(before.blocks[0].output).toBe('')          // garbage output cleared
  })

  it('is idempotent — a replayed split does not push a second bubble', () => {
    const messages: any[] = [
      { role: 'assistant', id: 2, content: '', streaming: true, blocks: [] },
    ]
    const once = chatMessageReducer(messages, { type: 'ws_stream_split', messageId: 6 })
    const twice = chatMessageReducer(once, { type: 'ws_stream_split', messageId: 6 })
    expect(twice.filter((m: any) => m.role === 'assistant')).toHaveLength(2)
  })

  it('ws_stream_start does not rename a bubble that already holds a DB id', () => {
    // Regression guard for the split: after the split the new "after" bubble
    // carries its own numeric id. A stale/duplicate stream_start for the FIRST
    // row must not overwrite it, or the two messages collapse back into one.
    const messages: any[] = [
      { role: 'assistant', id: 7, content: '', streaming: true, blocks: [] },
    ]
    const next = chatMessageReducer(messages, { type: 'ws_stream_start', messageId: 99 })
    expect(next[0].id).toBe(7)
  })

  it('ws_stream_start still adopts an id for a placeholder without one', () => {
    const messages: any[] = [
      { role: 'assistant', id: 'drain-abc', content: '', streaming: true, blocks: [] },
    ]
    const next = chatMessageReducer(messages, { type: 'ws_stream_start', messageId: 99 })
    expect(next[0].id).toBe(99)
  })
})

// ---------------------------------------------------------------------------
// Queued-message action: "insert into the current reply" / "interrupt and send"
//
// Both actions now live OUTSIDE this reducer. The queue entry is removed by
// removeQueued(sessionId, queueId) in useMessageQueue.ts, driven by
// useSessionManager.handlePendingAction (insert) and the queue_inject /
// queue_drain / queue_cancel WS handlers in useChatStream.ts. A chat message
// carries no pending/queued state, so the old clear_queued_pending action — and
// the pending-marker assertions built on it — have no reducer-level equivalent.
// removeQueued is covered by useMessageQueue.test.ts.
// ---------------------------------------------------------------------------
describe('queued message action (insert / interrupt) — reducer boundary', () => {
  // DELETED: 'clear_queued_pending clears pending without removing the bubble'.
  // The action no longer exists; the equivalent behavior is the queue entry
  // being dropped by removeQueued, asserted in useMessageQueue.test.ts.

  // DELETED: 'clear_queued_pending leaves other queued bubbles alone'.
  // Same reason: removeQueued only drops the named queueId, covered in
  // useMessageQueue.test.ts ('removeQueued' describe).

  // DELETED: 'clear_queued_pending clears a cross-device bubble via
  // _remoteQueueId'. There is no pending marker on a cross-device bubble any
  // more — its user_message event lands it as a committed row, and the queue
  // entry is keyed by queueId in the store.

  it('ws_queue_drain finalizes the streaming reply in place without pushing a new assistant', () => {
    // A drained message starts its OWN turn, but the reducer only owns the turn
    // BOUNDARY: it finalizes the reply that was streaming (the backend emits
    // `done` only when the whole drain loop exits). The next turn's placeholder
    // is created by the following stream_start event — or by
    // ensureStreamingPlaceholder in useChatStream when that event is lost.
    const base: any[] = [
      { role: 'assistant', id: 2, content: '', blocks: [], streaming: true },
    ]
    const afterDrain = chatMessageReducer(base.map((m) => ({ ...m })), { type: 'ws_queue_drain' })

    expect(afterDrain.filter((m: any) => m.role === 'assistant')).toHaveLength(1)
    expect(afterDrain[0].id).toBe(2)
    expect(afterDrain[0].streaming).toBeUndefined()
  })
})

  it('a remote attachment-only message is not swallowed by a local empty-content message', () => {
    // Cross-device case: this device already sent an attachment-only message
    // (empty content, adopted DB id, neither pending nor _remote), and another
    // device then sends a different file. The content-dedup rule matches on
    // content === "" and would drop the second message entirely, so the user
    // would never see the file sent from the other device.
    let s: any[] = [
      {
        role: 'user',
        id: 10,
        content: '',
        blocks: [],
        files: [{ path: '.clawbench/uploads/local.pdf', isDir: false }],
        createdAt: new Date().toISOString(),
      },
    ]

    s = chatMessageReducer(s, {
      type: 'ws_user_message',
      data: { messageId: 11, content: '', files: [{ path: '.clawbench/uploads/remote.pdf', isDir: false }] },
    } as any)

    const userBubbles = s.filter((m: any) => m.role === 'user')
    expect(userBubbles).toHaveLength(2, 'the remote file must render as its own bubble')
    expect(userBubbles.map((m: any) => m.files[0].path)).toContain('.clawbench/uploads/remote.pdf')
  })

// ── Live placeholder ↔ streaming DB row matching ──
//
// Regression: a running sub-agent's Agent pill showed its green check while the
// sub-agent was still producing output, and it recovered only on a later
// refresh. The DB row of a streaming turn carries the CURRENT tool status, so
// when the live placeholder failed to adopt the DB id — ws_stream_start is
// dropped routinely — the parsed DB row replaced the live blocks and its
// `done: true` (forced by parseAssistantContent on historical rows) won.
//
// The placeholder must instead be recognised as THIS turn's row even without an
// id match, so the live block flags survive.
describe('rebuildFromDb: a live thinking block keeps its DB position', () => {
  it('anchors by think_id instead of being pinned to index 0', () => {
    // The reported "a thinking block still streaming at the TOP while the rest
    // of the reply below it is already finished". Observed msgId=54774: the
    // live placeholder held ONE block (already adopted to th_03725d47), and the
    // merge rendered it at index 0 while its DB position was 46 of 114 — every
    // DB-only block was spliced AFTER it.
    //
    // Cause: dbAnchorOfLiveBlock returned -1 for thinking (it only knew
    // tool_use), so all extras were inserted after the live block. Anchoring on
    // the exact think_id places it where the DB says it belongs.
    const live: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 54774, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_mid', in_progress: true, text: 'deltas' },
      ] },
    ]
    const db: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 54774, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_a', done: true },
        { type: 'text', text: 'earlier text' },
        { type: 'thinking', think_id: 'th_mid', in_progress: true },
        { type: 'tool_use', name: 'Bash', id: 't1', done: true },
        { type: 'text', text: 'later text' },
      ] },
    ]
    const merged = rebuildFromDb(live, db)
    const blocks = merged.find((m) => m.role === 'assistant' && m.streaming)!.blocks as any[]

    // Assert the FULL sequence, not just one index: the bug was an ordering
    // inversion, and a single-index check can pass for the wrong reason.
    expect(blocks.map((b: any) => b.type)).toEqual(['text', 'thinking', 'tool_use', 'text'])
    const iThink = blocks.findIndex((b: any) => b.think_id === 'th_mid')
    const iTool = blocks.findIndex((b: any) => b.type === 'tool_use' && b.id === 't1')
    const iEarlier = blocks.findIndex((b: any) => b.type === 'text' && b.text === 'earlier text')
    // The streaming block sits where the DB puts it: after the earlier text,
    // before the tool that follows it. Before the fix it was at index 0, i.e.
    // BEFORE the earlier text.
    expect(iEarlier).toBeLessThan(iThink)
    expect(iThink).toBeLessThan(iTool)

    // Still exactly one block per think_id (no v-for key collision).
    const ids = blocks.filter((b: any) => b.type === 'thinking' && b.think_id).map((b: any) => b.think_id)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('leaves a thinking block with no DB counterpart at the end', () => {
    // A genuinely new block the flush has not written yet has no anchor (-1);
    // it must keep the previous behaviour and not be forced into the middle.
    const live: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 9, content: '', streaming: true, blocks: [
        { type: 'thinking', think_id: 'th_brand_new', in_progress: true, text: 'x' },
      ] },
    ]
    const db: any[] = [
      { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
      { role: 'assistant', id: 9, content: '', streaming: true, blocks: [
        { type: 'text', text: 'db text' },
      ] },
    ]
    const merged = rebuildFromDb(live, db)
    const blocks = merged.find((m) => m.role === 'assistant' && m.streaming)!.blocks as any[]
    expect(blocks.some((b: any) => b.think_id === 'th_brand_new')).toBe(true)
  })
})

describe('rebuildFromDb: live placeholder matching without an adopted id', () => {
  const streamingRow = (id: number) => ({
    role: 'assistant',
    id,
    content: '',
    blocks: [
      { type: 'text', text: 'text so far' },
      // Still running: the backend writes done only when the tool completes.
      { type: 'tool_use', name: 'Agent', id: 'call_agent', input: {}, done: false },
    ],
    streaming: true,
    createdAt: '2026-09-25T10:17:36Z',
  })

  const livePlaceholder = () => ({
    role: 'assistant',
    id: 'drain-1758000000000-abc', // never adopted the DB id (stream_start dropped)
    content: '',
    blocks: [
      { type: 'text', text: 'text so far' },
      { type: 'tool_use', name: 'Agent', id: 'call_agent', input: {}, done: false },
    ],
    streaming: true,
    createdAt: '2026-09-25T10:17:36Z',
    seq: 1,
  })

  it('keeps the live object and its running Agent block when the snapshot has one streaming row', () => {
    const live = livePlaceholder()
    const merged = rebuildFromDb([live] as any, [streamingRow(53240)] as any, true)
    expect(merged).toHaveLength(1)
    expect(merged[0]).toBe(live)
    const agent = (merged[0].blocks || []).find((b: any) => b.id === 'call_agent') as any
    expect(agent.done).toBe(false)
  })

  it('adopts the DB id onto the live object (stable v-for key, clickable tool)', () => {
    const live = livePlaceholder()
    const merged = rebuildFromDb([live] as any, [streamingRow(53240)] as any, true)
    expect(merged[0].id).toBe(53240)
    expect((merged[0] as any).seq).toBeUndefined()
  })

  it('declines when TWO streaming rows exist (cannot tell which is ours)', () => {
    // Two streaming rows cannot happen for one session (the backend allows a
    // single turn), but if a snapshot ever carried two, guessing would render
    // our placeholder beside an unrelated row — so we must not guess.
    const live = livePlaceholder()
    const merged = rebuildFromDb([live] as any, [streamingRow(53240), streamingRow(53241)] as any, true)
    expect(merged.some((m: any) => m === live)).toBe(false)
  })

  it('does not adopt a FINALIZED row via the streaming-row channel', () => {
    // A finalized row is not evidence of a running turn, so the fallback must
    // not claim it: the placeholder keeps its own id instead of silently taking
    // the id of a finished reply.
    const live = livePlaceholder()
    const finalized = { ...streamingRow(53240), streaming: false }
    const merged = rebuildFromDb([live] as any, [finalized] as any, true)
    const kept = merged.find((m: any) => m === live) as any
    expect(kept?.id).toBe('drain-1758000000000-abc')
  })

  it('does not adopt the streaming row when the session is not running', () => {
    // Not running → the DB is final, so the stale streaming flag must not be
    // honoured: the placeholder is not matched to the row (it is dropped, and
    // the DB row is rendered as the authoritative record).
    const live = livePlaceholder()
    const merged = rebuildFromDb([live] as any, [streamingRow(53240)] as any, false)
    expect(merged.some((m: any) => m === live)).toBe(false)
    expect(merged).toHaveLength(1)
    expect(merged[0].id).toBe(53240)
  })
})

// A turn whose terminal event never reached this client (dropped by the hub
// with reason=no_subscribers because the client was unsubscribed when it
// finished) leaves the bubble holding a stale prefix — typically cut at the
// last tool call. The DB row is the complete copy. When that row was also
// summarized (content replaced by `{"blocks":[]}`), keeping the prefix
// suppressed BOTH the summary and the lazy-original fetch, so the reply
// rendered truncated until a session switch rebuilt the array from the DB.
describe('rebuildFromDb: an incomplete live prefix yields to the DB row', () => {
  const truncatedLive = () => ({
    role: 'assistant',
    id: 64071,
    content: '',
    blocks: [
      { type: 'text', text: 'partial' },
      { type: 'tool_use', name: 'Bash', id: 'c1', done: true },
    ],
    createdAt: '2026-10-21T07:32:55Z',
  })

  it('drops the truncated prefix when it is not marked locally complete', () => {
    // What the safety net / reconnect cleanup now produces: streaming cleared
    // but NO _finalizedLocally claim.
    const live = truncatedLive()
    const merged = rebuildFromDb([live] as any, [{
      role: 'assistant', id: 64071, content: '', blocks: [], streaming: false,
      summary: 'the full conclusion', createdAt: '2026-10-21T07:32:55Z',
    }] as any, false)

    expect(merged).toHaveLength(1)
    expect(merged[0]).not.toBe(live)
    // Empty blocks + a summary is exactly the state that renders the summary
    // and triggers the lazy original fetch.
    expect(merged[0].blocks).toEqual([])
    expect(merged[0].summary).toBe('the full conclusion')
  })

  it('still keeps a locally-complete bubble (the terminal-event path)', () => {
    // Mirror case: the client watched the turn end, so its object holds the
    // whole reply and the summary-stripped row carries no extra information.
    const live = { ...truncatedLive(), _finalizedLocally: true }
    const merged = rebuildFromDb([live] as any, [{
      role: 'assistant', id: 64071, content: '', blocks: [], streaming: false,
      summary: 'x', createdAt: '2026-10-21T07:32:55Z',
    }] as any, false)

    expect(merged[0]).toBe(live)
    expect((merged[0].blocks || []).length).toBe(2)
  })
})

// The cancelled badge is persisted only in the DB row (`cancelled:true`); the
// terminal stream event carries no flag and is routinely dropped by the hub
// (the client unsubscribes while cancelling, so `cancelled` has no subscriber).
// rebuildFromDb keeps the LIVE placeholder object for the just-finished row, so
// unless it adopts the flag the badge appears only after a refresh / session
// switch rebuilds the array from the DB.
describe('rebuildFromDb: adopts the cancelled flag from the DB row', () => {
  const liveRow = () => ({
    role: 'assistant',
    id: 64004,
    content: '',
    blocks: [{ type: 'text', text: 'partial answer' }],
    createdAt: '2026-10-21T03:41:10Z',
    // Finalized by forceCleanupStreamingState before the reload — the terminal
    // stream event never arrived, so no `cancelled` flag was set locally.
    _finalizedLocally: true,
  })
  const dbRow = (extra: Record<string, unknown> = {}) => ({
    role: 'assistant',
    id: 64004,
    content: '',
    blocks: [{ type: 'text', text: 'partial answer' }],
    streaming: false,
    createdAt: '2026-10-21T03:41:10Z',
    ...extra,
  })

  it('stamps cancelled on the preserved live bubble', () => {
    const live = liveRow()
    const merged = rebuildFromDb([live] as any, [dbRow({ cancelled: true })] as any, false)
    expect(merged).toHaveLength(1)
    // Same object preserved (stable v-for key) AND the badge now visible.
    expect(merged[0]).toBe(live)
    expect(merged[0].cancelled).toBe(true)
  })

  it('does not stamp cancelled when the DB row has no flag', () => {
    const live = liveRow()
    const merged = rebuildFromDb([live] as any, [dbRow()] as any, false)
    expect(merged[0].cancelled).toBeUndefined()
  })

  it('does not stamp cancelled from a still-streaming row', () => {
    // A running turn cannot be cancelled; a stale flag on a streaming row must
    // not surface a badge over a live reply.
    const live = { ...liveRow(), streaming: true }
    const merged = rebuildFromDb([live] as any, [dbRow({ streaming: true, cancelled: true })] as any, true)
    expect(merged[0].cancelled).toBeUndefined()
  })
})

// "Stopped this member" is DB-only state too, but the client also sets it
// optimistically when the stop request succeeds (the row only carries it once
// that member finalized, and a group turn reloads history at the END of the
// round). rebuildFromDb must therefore both adopt AND invalidate it.
describe('rebuildFromDb: reconciles the stopped flag with the DB row', () => {
  const liveRow = (extra: Record<string, unknown> = {}) => ({
    role: 'assistant',
    id: 64005,
    content: '',
    blocks: [{ type: 'text', text: '说了一半' }],
    createdAt: '2026-11-09T03:41:10Z',
    _finalizedLocally: true,
    ...extra,
  })
  const dbRow = (extra: Record<string, unknown> = {}) => ({
    role: 'assistant',
    id: 64005,
    content: '',
    blocks: [{ type: 'text', text: '说了一半' }],
    streaming: false,
    createdAt: '2026-11-09T03:41:10Z',
    ...extra,
  })

  it('adopts stopped from a finalized row', () => {
    const live = liveRow()
    const merged = rebuildFromDb([live] as any, [dbRow({ stopped: true })] as any, false)
    expect(merged[0]).toBe(live)
    expect(merged[0].stopped).toBe(true)
  })

  // The optimistic flag must not survive a row that says the speech was NOT
  // stopped: the click landed just as the member finished on its own.
  it('clears an optimistic stopped flag when the row does not carry it', () => {
    const live = liveRow({ stopped: true })
    const merged = rebuildFromDb([live] as any, [dbRow()] as any, false)
    expect(merged[0].stopped).toBeUndefined()
  })

  it('keeps the optimistic flag while the row is still streaming', () => {
    const live = liveRow({ stopped: true, streaming: true })
    const merged = rebuildFromDb([live] as any, [dbRow({ streaming: true })] as any, true)
    expect(merged[0].stopped).toBe(true)
  })
})

// A finished row whose converted `card` block the client never received (the
// `final_blocks` frame is dropped when the client is unsubscribed at turn end).
// The live bubble still holds the raw ```cb-card fence in its text; the DB row
// has the fence cut out and a `card` block in its place. Reconciling the two
// shapes by text kept BOTH — the fence text and the card — so the question
// rendered as a code block until a session switch rebuilt the array from the DB.
describe('rebuildFromDb: a finalized DB row with a card block wins over live fence text', () => {
  const fence = '```cb-card\n{"card":"ask","data":{"questions":[{"id":"q1","question":"继续吗？"}]}}\n```'
  const liveRow = () => ({
    role: 'assistant',
    id: 64100,
    content: '',
    blocks: [{ type: 'text', text: '先说结论。\n' + fence + '\n后面还有正文。' }],
    _finalizedLocally: true,
  })
  const dbRow = () => ({
    role: 'assistant',
    id: 64100,
    content: '',
    streaming: false,
    blocks: [
      { type: 'text', text: '先说结论。' },
      { type: 'card', id: 'card-64100-1', name: 'ask', input: { questions: [{ id: 'q1', question: '继续吗？' }] }, text: '等待你的回答', done: true },
      { type: 'text', text: '后面还有正文。' },
    ],
  })

  it('adopts the DB blocks and drops the raw fence', () => {
    const live = liveRow()
    const merged = rebuildFromDb([live] as any, [dbRow()] as any, false)
    expect(merged[0]).toBe(live)
    const types = merged[0].blocks!.map((b) => b.type)
    expect(types).toEqual(['text', 'card', 'text'])
    expect(merged[0].blocks!.some((b) => (b.text || '').includes('cb-card'))).toBe(false)
  })
})

// Group chat: each member turn is a SEPARATE assistant message. The backend
// emits stream_start (with the member's row id) then stream_finalize at the end
// of THAT member's turn. Regression for the reported "other agents don't stream
// at all until you switch sessions": without the per-member finalize, the first
// member's bubble stayed streaming, so the next member's stream_start found an
// existing streaming message and never opened a new bubble — every member's
// content piled into the first bubble.
describe('group chat: per-member stream lifecycle', () => {
  const aMsg = (id: unknown, content: string, extra: Record<string, unknown> = {}): any =>
    ({ role: 'assistant', id, content: '', blocks: content ? [{ type: 'text', text: content }] : [], createdAt: '2026-01-01T00:00:01Z', ...extra })

  it('opens a new bubble per member when stream_finalize precedes each stream_start', () => {
    let s: any[] = []

    // Member A: stream_start (id 10) → content → stream_finalize(10).
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg(10, '', { streaming: true, agentId: 'member-A', seq: 1 }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'A says' })
    s = chatMessageReducer(s, { type: 'stream_finalize' })

    // Member B: stream_start (id 11) → content → stream_finalize(11).
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg(11, '', { streaming: true, agentId: 'member-B', seq: 2 }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'B says' })
    s = chatMessageReducer(s, { type: 'stream_finalize' })

    const assistants = s.filter((m) => m.role === 'assistant')
    expect(assistants).toHaveLength(2)
    expect(assistants[0].agentId).toBe('member-A')
    expect(assistants[1].agentId).toBe('member-B')
    expect(assistants.every((m) => !m.streaming)).toBe(true)
    // Each bubble holds ONLY its own member's content (no cross-contamination).
    expect(assistants[0].blocks?.[0]?.text).toBe('A says')
    expect(assistants[1].blocks?.[0]?.text).toBe('B says')
  })

  it('content after stream_start lands on the newest member bubble, not the previous one', () => {
    let s: any[] = []
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg(20, '', { streaming: true, agentId: 'member-A', seq: 1 }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'A1' })
    s = chatMessageReducer(s, { type: 'stream_finalize' })
    s = chatMessageReducer(s, { type: 'stream_placeholder', msg: aMsg(21, '', { streaming: true, agentId: 'member-B', seq: 2 }) })
    s = chatMessageReducer(s, { type: 'ws_content', text: 'B1' })

    const a = s.find((m) => m.id === 20)
    const b = s.find((m) => m.id === 21)
    expect(a.blocks?.[0]?.text).toBe('A1')
    expect(b.blocks?.[0]?.text).toBe('B1')
    // Only the newest bubble is still streaming.
    expect(a.streaming).toBeFalsy()
    expect(b.streaming).toBe(true)
  })
})

// ── final_blocks handover ──
//
// The backend hands the client a finished turn's FINAL blocks right after it
// persists the row. The client adopts them and must NOT reconcile the live copy
// against the DB snapshot afterwards: the live copy and the row are the same
// reply in different shapes (the live one still carries the raw
// <clawbench-ask-question> span), and the old text comparison could conclude
// "unrelated" and prepend the whole DB copy — the reply rendered twice.
describe('final_blocks handover', () => {
  const converted = [
    { type: 'text', text: '先说结论。' },
    {
      type: 'tool_use',
      name: 'AskUserQuestion',
      id: 'ask-1',
      input: { questions: [{ header: '确认', question: '继续吗？', options: [{ label: '继续' }] }] },
      done: true,
    },
    { type: 'text', text: '后面还有正文。' },
  ]

  it('adopts the server blocks wholesale and keeps client-side error banners', () => {
    const state: any[] = [
      {
        role: 'assistant',
        id: 42,
        content: '',
        streaming: true,
        blocks: [
          { type: 'text', text: '先说结论。\n<clawbench-ask-question>x</clawbench-ask-question>\n后面还有正文。' },
          { type: 'error', text: '连接已断开' },
        ],
      },
    ]

    chatMessageReducer(state, { type: 'ws_final_blocks', messageId: 42, blocks: converted as any })

    const blocks = state[0].blocks as any[]
    expect(blocks.filter((b) => b.type === 'text').map((b) => b.text))
      .toEqual(['先说结论。', '后面还有正文。'])
    expect(blocks.some((b) => b.type === 'tool_use' && b.name === 'AskUserQuestion')).toBe(true)
    expect(blocks[blocks.length - 1]).toMatchObject({ type: 'error', text: '连接已断开' })
  })

  it('a following DB rebuild adopts the finalized DB row (single source of truth)', () => {
    const live: any[] = [
      { role: 'user', id: 1, content: 'go', blocks: [{ type: 'text', text: 'go' }] },
      {
        role: 'assistant',
        id: 42,
        content: '',
        streaming: true,
        blocks: [{ type: 'text', text: '先说结论。\n<clawbench-ask-question>x</clawbench-ask-question>\n后面还有正文。' }],
      },
    ]
    chatMessageReducer(live, { type: 'ws_final_blocks', messageId: 42, blocks: converted as any })

    // The row is finalized (streaming=0 in the DB, recorded by parseMessages as
    // `_dbStreaming: false`): the persisted row IS the reply, so the rebuild
    // takes its blocks — no text reconciliation, no second copy.
    const dbMsgs: any[] = [
      { role: 'user', id: 1, content: 'go', blocks: [{ type: 'text', text: 'go' }] },
      {
        role: 'assistant',
        id: 42,
        content: '',
        _dbStreaming: false,
        blocks: [
          { type: 'text', text: '先说结论。' },
          { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', input: {}, done: true },
          { type: 'text', text: '后面还有正文。' },
        ],
      },
    ]

    const merged = rebuildFromDb(live, dbMsgs)
    const reply = merged.find((m) => m.role === 'assistant') as any
    const text = (reply.blocks || [])
      .filter((b: any) => b.type === 'text')
      .map((b: any) => b.text)
      .join('')
    expect(text).toBe('先说结论。后面还有正文。')
    expect((reply.blocks || []).filter((b: any) => b.type === 'tool_use')).toHaveLength(1)
  })
})

// 定稿后一律以数据库为准：数据库那一行 streaming=0（已定稿）时，气泡的块
// 整份采用数据库的；还在跑（streaming=1，或读快照时还是 1 的中途快照）才
// 走 mergeStreamBlocks 合并。
describe('rebuildFromDb: a finalized DB row is the single source of truth', () => {
  const user = { role: 'user', id: 1, content: 'Q', blocks: [{ type: 'text', text: 'Q' }] }

  it('adopts the finalized DB blocks wholesale and keeps client-side error banners', () => {
    const live: any = {
      role: 'assistant',
      id: 50,
      content: '',
      streaming: true,
      blocks: [
        { type: 'text', text: 'partial live tail' },
        { type: 'error', text: '连接已断开' },
      ],
    }
    const db: any = {
      role: 'assistant',
      id: 50,
      content: '',
      streaming: false,
      _dbStreaming: false,
      blocks: [
        { type: 'text', text: '完整正文。' },
        { type: 'card', id: 'card-50-1', name: 'ask', input: { questions: [] }, text: '等待你的回答', done: true },
      ],
    }
    const merged = rebuildFromDb([user, live] as any, [user, db] as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant') as any
    expect(reply.blocks.map((b: any) => b.type)).toEqual(['text', 'card', 'error'])
    expect(reply.blocks[0].text).toBe('完整正文。')
    expect(reply.blocks[2].text).toBe('连接已断开')
  })

  it('still merges when the snapshot was taken mid-finalize (raw DB said streaming=1)', () => {
    // parseMessages strips `streaming` when the session is idle, so a snapshot
    // read before the turn ended arrives looking finalized while holding only
    // the last rate-limited flush. `_dbStreaming: true` says the ROW was still
    // streaming when read — the live tail is newer and must win.
    const live: any = {
      role: 'assistant',
      id: 51,
      content: '',
      streaming: true,
      blocks: [{ type: 'text', text: 'Let me check the tail' }],
    }
    const db: any = {
      role: 'assistant',
      id: 51,
      content: '',
      _dbStreaming: true,
      blocks: [{ type: 'text', text: 'Let me ch' }],
    }
    const merged = rebuildFromDb([user, live] as any, [user, db] as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant') as any
    expect(reply.blocks[0].text).toBe('Let me check the tail')
  })

  it('does not wipe the live content with an empty finalized row (summary-stripped)', () => {
    // A summarized row carries `blocks: []`; adopting it would blank the bubble
    // and suppress the summary path, so an empty block list falls through.
    const live: any = {
      role: 'assistant',
      id: 52,
      content: '',
      streaming: true,
      _finalizedLocally: true,
      blocks: [{ type: 'text', text: 'the whole reply' }],
    }
    const db: any = {
      role: 'assistant',
      id: 52,
      content: '',
      streaming: false,
      _dbStreaming: false,
      blocks: [],
      summary: 'x',
    }
    const merged = rebuildFromDb([user, live] as any, [user, db] as any, false)
    const reply = merged.find((m: any) => m.role === 'assistant') as any
    expect(reply.blocks).toHaveLength(1)
    expect(reply.blocks[0].text).toBe('the whole reply')
  })
})

describe('ws_card reducer', () => {
  const state = (): any[] => [{
    role: 'assistant', id: 7, content: '', streaming: true,
    blocks: [{ type: 'text', text: 'hi' }],
  }]

  it('appends a planted card block to the streaming message', () => {
    const block = { type: 'card', id: 'elic_1', name: 'ask', presentation: 'dialog' }
    const out = chatMessageReducer(state(), { type: 'ws_card', messageId: 7, block } as any)
    expect(out[0].blocks.map((b: any) => b.type)).toEqual(['text', 'card'])
    expect(out[0].blocks[1].id).toBe('elic_1')
  })

  it('replaces the block with the same id instead of adding a second copy', () => {
    const first = { type: 'card', id: 'elic_1', name: 'ask', text: 'a' }
    const second = { type: 'card', id: 'elic_1', name: 'ask', text: 'b' }
    let st = chatMessageReducer(state(), { type: 'ws_card', messageId: 7, block: first } as any)
    st = chatMessageReducer(st, { type: 'ws_card', messageId: 7, block: second } as any)
    const cards = st[0].blocks.filter((b: any) => b.type === 'card')
    expect(cards).toHaveLength(1)
    expect(cards[0].text).toBe('b')
  })
})
