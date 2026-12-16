import { describe, expect, it, vi } from 'vitest'
import {
  isFileModifyingTool,
  findLastBlockOfType,
  forceCleanupStreamingState,
} from '@/utils/chatStreamUtils.ts'

describe('isFileModifyingTool', () => {
  it('accepts the PascalCase names ACP backends report', () => {
    expect(isFileModifyingTool('Write')).toBe(true)
    expect(isFileModifyingTool('Edit')).toBe(true)
  })

  it('accepts the bare lowercase names the builtin agent reports', () => {
    expect(isFileModifyingTool('write')).toBe(true)
    expect(isFileModifyingTool('edit')).toBe(true)
  })

  it('accepts any other casing', () => {
    expect(isFileModifyingTool('WRITE')).toBe(true)
    expect(isFileModifyingTool('eDiT')).toBe(true)
  })

  it('rejects tools that do not modify files', () => {
    for (const name of ['Read', 'bash', 'Grep', 'Glob', 'Task']) {
      expect(isFileModifyingTool(name)).toBe(false)
    }
  })

  it('rejects missing names', () => {
    expect(isFileModifyingTool(undefined)).toBe(false)
    expect(isFileModifyingTool('')).toBe(false)
  })
})

describe('findLastBlockOfType (coalescing logic)', () => {
  it('finds last text block', () => {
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

  it('returns undefined when no matching block', () => {
    const blocks = [{ type: 'text', text: 'hello' }]
    expect(findLastBlockOfType(blocks, 'thinking')).toBeUndefined()
  })

  it('returns undefined for empty blocks array', () => {
    expect(findLastBlockOfType([], 'text')).toBeUndefined()
  })

  it('does not cross tool_use boundary', () => {
    const blocks = [
      { type: 'text', text: 'before' },
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
      { type: 'text', text: 'after' },
    ]
    expect(findLastBlockOfType(blocks, 'text')!.text).toBe('after')
  })

  it('returns undefined when only tool_use is before matching type', () => {
    const blocks = [
      { type: 'thinking', text: 'think1' },
      { type: 'tool_use', name: 'Read', id: '1', input: {} },
    ]
    expect(findLastBlockOfType(blocks, 'thinking')).toBeUndefined()
  })

  it('finds block when tool_use is after matching type', () => {
    const blocks = [
      { type: 'thinking', text: 'think1' },
    ]
    expect(findLastBlockOfType(blocks, 'thinking')!.text).toBe('think1')
  })

  it('handles interleaved text and thinking blocks', () => {
    const blocks = [
      { type: 'text', text: 'text1' },
      { type: 'thinking', text: 'think1' },
      { type: 'text', text: 'text2' },
    ]
    expect(findLastBlockOfType(blocks, 'text')!.text).toBe('text2')
    expect(findLastBlockOfType(blocks, 'thinking')!.text).toBe('think1')
  })

  it('returns undefined when tool_use is the only block', () => {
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
})

describe('forceCleanupStreamingState', () => {
  it('removes empty streaming assistant message (no content, no blocks)', () => {
    const messages = [
      { role: 'assistant', content: '', blocks: [], streaming: true },
    ]
    const onRenderNeeded = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded })
    expect(messages).toHaveLength(0)
  })

  it('keeps streaming assistant message with content', () => {
    const messages = [
      { role: 'assistant', content: 'hello', blocks: [], streaming: true },
    ]
    const onRenderNeeded = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded })
    expect(messages).toHaveLength(1)
    expect(messages[0].streaming).toBeUndefined()
  })

  it('marks unfinished tool_use blocks as done', () => {
    const messages = [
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
    forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(messages[0].blocks[0].done).toBe(true)
    expect(messages[0].blocks[1].done).toBe(true)
  })

  it('calls onRenderNeeded with forceFull=true', () => {
    const onRenderNeeded = vi.fn()
    forceCleanupStreamingState([], { onRenderNeeded })
    expect(onRenderNeeded).toHaveBeenCalledWith(true)
  })

  it('does nothing to messages if no streaming message exists', () => {
    const messages = [
      { role: 'user', content: 'hello' },
    ]
    const onRenderNeeded = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded })
    expect(onRenderNeeded).toHaveBeenCalled()
    expect(messages[0].content).toBe('hello')
  })

  it('calls onExtractScheduledTasks when provided', () => {
    const messages = [
      { role: 'assistant', content: '', blocks: [], streaming: true },
    ]
    const onRenderNeeded = vi.fn()
    const onExtractScheduledTasks = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded, onExtractScheduledTasks })
    expect(onExtractScheduledTasks).toHaveBeenCalledWith(messages)
  })

  it('does not call onExtractScheduledTasks when no streaming message', () => {
    const messages = [
      { role: 'user', content: 'hello' },
    ]
    const onRenderNeeded = vi.fn()
    const onExtractScheduledTasks = vi.fn()
    forceCleanupStreamingState(messages, { onRenderNeeded, onExtractScheduledTasks })
    expect(onExtractScheduledTasks).not.toHaveBeenCalled()
  })

  it('returns the streaming message when found', () => {
    const messages = [
      { role: 'assistant', content: 'test', blocks: [], streaming: true },
    ]
    const result = forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(result).toBe(messages[0])
  })

  it('returns undefined when no streaming message found', () => {
    const messages = [
      { role: 'user', content: 'hello' },
    ]
    const result = forceCleanupStreamingState(messages, { onRenderNeeded: vi.fn() })
    expect(result).toBeUndefined()
  })
})
