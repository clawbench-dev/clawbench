import { describe, expect, it, vi } from 'vitest'
// Loads the built-in declarations: the tool-specific summary rules
// (AskUserQuestion / PermissionApproval / TaskUpdate) are declared there and
// reach toolCallSummary through the leaf shell-metadata table.
import '@/utils/renderModule'
import {
  parseAssistantContent,
  toolCallSummary,
  hasImagesInContent,
  formatDetailTime,
  truncate,
} from '@/utils/chatBlocks.ts'
import {
  humanizeCron,
  repeatLabel,
} from '@/utils/format.ts'

// Mock i18n to return the key for predictable assertions
vi.mock('@/i18n', () => ({
  default: {
    global: {
      locale: { value: 'en' },
      t: vi.fn((key: string, params?: Record<string, unknown>) => {
        // Return a predictable string based on key + params
        if (params) {
          const parts = Object.entries(params).map(([k, v]) => `${k}=${v}`)
          return `${key}:${parts.join(',')}`
        }
        return key
      }),
    },
  },
  // Importing the render declarations transitively reaches useSettingsConfig,
  // which imports these two from i18n.
  STORAGE_KEY: 'clawbench-locale',
  setLocaleCookie: vi.fn(),
}))

vi.mock('@/composables/useLocale', () => ({
  gt: vi.fn((key: string, params?: Record<string, unknown>) => {
    if (params) {
      const parts = Object.entries(params).map(([k, v]) => `${k}=${v}`)
      return `${key}:${parts.join(',')}`
    }
    return key
  }),
}))

// ── parseAssistantContent ──

describe('parseAssistantContent', () => {
  it('handles null content', () => {
    expect(parseAssistantContent(null as any)).toEqual({ blocks: [], metadata: null })
  })

  it('handles undefined content', () => {
    expect(parseAssistantContent(undefined as any)).toEqual({ blocks: [], metadata: null })
  })

  it('handles empty string', () => {
    expect(parseAssistantContent('')).toEqual({ blocks: [], metadata: null })
  })

  it('falls back to text block for non-JSON', () => {
    expect(parseAssistantContent('hello world')).toEqual({
      blocks: [{ type: 'text', text: 'hello world' }],
      metadata: null,
    })
  })

  it('falls back to text block for JSON without blocks', () => {
    const content = JSON.stringify({ error: 'not blocks' })
    const result = parseAssistantContent(content)
    expect(result.blocks[0].type).toBe('text')
  })

  it('parses blocks with metadata', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'text', text: 'hi' }],
      metadata: { tokens: 100, model: 'gpt-4' },
    })
    const result = parseAssistantContent(content)
    expect(result.metadata).toEqual({ tokens: 100, model: 'gpt-4' })
  })

  it('parses cancelled flag', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'text', text: 'partial' }],
      cancelled: true,
    })
    expect(parseAssistantContent(content).cancelled).toBe(true)
  })

  it('defaults cancelled to false', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'text', text: 'done' }],
    })
    expect(parseAssistantContent(content).cancelled).toBe(false)
  })

  // A group member the user stopped on purpose ("stop this member") is a
  // DIFFERENT state from a cancelled turn: the bubble must be able to say
  // 「已停止发言」 rather than 「已取消」, so the flag has to survive parsing.
  it('parses the stopped flag', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'text', text: '说了一半' }],
      stopped: true,
    })
    const result = parseAssistantContent(content)
    expect(result.stopped).toBe(true)
    expect(result.cancelled).toBe(false)
  })

  it('defaults stopped to false', () => {
    const content = JSON.stringify({ blocks: [{ type: 'text', text: 'done' }] })
    expect(parseAssistantContent(content).stopped).toBe(false)
  })

  // A text block with empty content is persisted WITHOUT a `text` key:
  // ContentBlock.Text is `omitempty` in Go. The parser must normalize it to a
  // string so no downstream consumer (render cache key, mention-chip rewrite,
  // markdown pipeline) receives undefined. Message 65835 carried 15 such blocks
  // and rendered as a completely blank bubble.
  it('normalizes a text block with no text key to an empty string', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'text' }, { type: 'text', text: 'visible' }],
    })
    const { blocks } = parseAssistantContent(content)
    expect(blocks[0].type).toBe('text')
    expect(blocks[0].text).toBe('')
    expect(blocks[1].text).toBe('visible')
  })

  it('normalizes a text block with an explicit null text to an empty string', () => {
    const content = JSON.stringify({ blocks: [{ type: 'text', text: null }] })
    expect(parseAssistantContent(content).blocks[0].text).toBe('')
  })

  it('marks tool_use as done when missing', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'tool_use', name: 'Read', id: '1', input: {} }],
    })
    expect(parseAssistantContent(content).blocks[0].done).toBe(true)
  })

  it('marks tool_use as done when false', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'tool_use', name: 'Read', id: '1', input: {}, done: false }],
    })
    expect(parseAssistantContent(content).blocks[0].done).toBe(true)
  })

  it('preserves done=true', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'tool_use', name: 'Read', id: '1', input: {}, done: true }],
    })
    expect(parseAssistantContent(content).blocks[0].done).toBe(true)
  })

  // ── liveStreaming: a row of a turn that is STILL RUNNING ──
  //
  // Regression: a running sub-agent's Agent pill showed its green check while
  // the sub-agent was still producing output. The DB row of a streaming turn
  // carries the real, current tool status (the backend flips `done` only when
  // the tool actually completes), so it must NOT be defaulted to "finished".
  describe('liveStreaming', () => {
    it('preserves done=false on a live row (running sub-agent keeps its spinner)', () => {
      const content = JSON.stringify({
        blocks: [
          { type: 'tool_use', name: 'Agent', id: 'call_agent', input: {}, done: false, status: '' },
          { type: 'tool_use', name: 'Read', id: 'call_child', input: {}, done: false, parent_tool_call_id: 'call_agent' },
        ],
      })
      const result = parseAssistantContent(content, { liveStreaming: true })
      expect(result.blocks[0].done).toBe(false)
      expect(result.blocks[1].done).toBe(false)
    })

    it('still preserves done=true on a live row (finished tool stays finished)', () => {
      const content = JSON.stringify({
        blocks: [{ type: 'tool_use', name: 'Read', id: '1', input: {}, done: true, status: 'success' }],
      })
      expect(parseAssistantContent(content, { liveStreaming: true }).blocks[0].done).toBe(true)
    })

    it('does NOT default a live row missing done to true', () => {
      const content = JSON.stringify({
        blocks: [{ type: 'tool_use', name: 'Agent', id: 'call_agent', input: {} }],
      })
      expect(parseAssistantContent(content, { liveStreaming: true }).blocks[0].done).toBe(undefined)
    })

    it('keeps in_progress on a live row (the block is still streaming)', () => {
      // The render layer reads this flag to decide "lazy-load the prefix and
      // keep appending" rather than "finished chip".
      const content = JSON.stringify({
        blocks: [{ type: 'thinking', think_id: 'th_1', in_progress: true }],
      })
      const result = parseAssistantContent(content, { liveStreaming: true })
      expect(result.blocks[0].in_progress).toBe(true)
    })

    it('clears in_progress on a non-live row (the turn is over)', () => {
      // A snapshot read mid-finalize can still carry the flag, and the flag only
      // means anything while deltas are still arriving. Left set, it would keep
      // a finished block in its "still writing" render state forever.
      const content = JSON.stringify({
        blocks: [{ type: 'thinking', think_id: 'th_1', in_progress: true }],
      })
      const result = parseAssistantContent(content)
      expect(result.blocks[0].in_progress).toBeUndefined()
    })

    it('is opt-in: the default (historical) path still forces done=true', () => {
      const content = JSON.stringify({
        blocks: [{ type: 'tool_use', name: 'Agent', id: 'call_agent', input: {}, done: false }],
      })
      expect(parseAssistantContent(content).blocks[0].done).toBe(true)
      expect(parseAssistantContent(content, { liveStreaming: false }).blocks[0].done).toBe(true)
    })

    // A settled row that still says done=false is NOT the same as an old row
    // with no `done` field at all: the backend knew the tool never finished
    // (turn cancelled / agent crashed / reply split). It is settled — no
    // spinner — but it must not wear a success check either.
    it('marks a settled-but-unfinished tool as interrupted', () => {
      const content = JSON.stringify({
        blocks: [{ type: 'tool_use', name: 'Bash', id: 'call_sleep', input: { command: 'sleep 60' }, done: false, status: '' }],
      })
      const block = parseAssistantContent(content).blocks[0]
      expect(block.done).toBe(true)
      expect(block.status).toBe('interrupted')
    })

    it('keeps a verdict the row already carries', () => {
      const content = JSON.stringify({
        blocks: [{ type: 'tool_use', name: 'Bash', id: 'call_sleep', input: {}, done: false, status: 'error' }],
      })
      expect(parseAssistantContent(content).blocks[0].status).toBe('error')
    })

    it('does not invent a verdict for old rows that simply lack `done`', () => {
      const content = JSON.stringify({
        blocks: [{ type: 'tool_use', name: 'Read', id: 'old', input: {} }],
      })
      const block = parseAssistantContent(content).blocks[0]
      expect(block.done).toBe(true)
      expect(block.status).toBeUndefined()
    })
  })

  it('migrates input.output to output field (Codex backward compat)', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'tool_use', name: 'Bash', id: '1', input: { command: 'ls', output: 'file.go' }, done: true }],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks[0].output).toBe('file.go')
    expect(result.blocks[0].input.output).toBeUndefined()
  })

  it('does not overwrite existing output with input.output', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'tool_use', name: 'Bash', id: '1', input: { command: 'ls', output: 'legacy' }, done: true, output: 'modern' }],
    })
    expect(parseAssistantContent(content).blocks[0].output).toBe('modern')
  })

  // ── Deduplication ──

  it('deduplicates tool_use by id - keeps richer input', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'tool_use', name: 'Read', id: '1', input: {} },
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/test.go' } },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks).toHaveLength(1)
    expect(result.blocks[0].input).toEqual({ file_path: '/test.go' })
  })

  it('deduplicates - keeps previous when current is empty', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/test.go' } },
        { type: 'tool_use', name: 'Read', id: '1', input: {} },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks).toHaveLength(1)
    expect(result.blocks[0].input).toEqual({ file_path: '/test.go' })
  })

  it('merges tool_use when both have input', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/old.go' }, done: false },
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/new.go' }, done: true },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks).toHaveLength(1)
    expect(result.blocks[0].input).toEqual({ file_path: '/new.go' })
    expect(result.blocks[0].done).toBe(true)
  })

  it('preserves output and status during dedup', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/a.go' }, done: true },
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/a.go' }, done: true, output: 'contents', status: 'success' },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks[0].output).toBe('contents')
    expect(result.blocks[0].status).toBe('success')
  })

  it('handles tool_use without id (no dedup)', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'tool_use', name: 'Bash', input: { command: 'ls' } },
        { type: 'tool_use', name: 'Bash', input: { command: 'pwd' } },
      ],
    })
    expect(parseAssistantContent(content).blocks).toHaveLength(2)
  })

  it('handles text blocks interleaved with tool_use', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'text', text: 'Starting...' },
        { type: 'tool_use', name: 'Read', id: '1', input: { file_path: '/a.go' } },
        { type: 'text', text: 'Result:' },
        { type: 'tool_use', name: 'Grep', id: '2', input: { pattern: 'TODO' } },
      ],
    })
    expect(parseAssistantContent(content).blocks).toHaveLength(4)
  })

  // ── {"blocks":null} guard (fcfb228c regression test) ──

  it('treats {"blocks":null} as empty blocks instead of rendering as text', () => {
    const result = parseAssistantContent('{"blocks":null}')
    expect(result.blocks).toEqual([])
    expect(result.metadata).toBeNull()
  })

  it('preserves metadata when blocks is null', () => {
    const result = parseAssistantContent('{"blocks":null,"metadata":{"model":"gpt-4"}}')
    expect(result.blocks).toEqual([])
    expect(result.metadata).toEqual({ model: 'gpt-4' })
  })

  it('preserves cancelled flag when blocks is null', () => {
    const result = parseAssistantContent('{"blocks":null,"cancelled":true}')
    expect(result.blocks).toEqual([])
    expect(result.cancelled).toBe(true)
  })

  it('preserves both metadata and cancelled when blocks is null', () => {
    const result = parseAssistantContent('{"blocks":null,"metadata":{"wallMs":100},"cancelled":true}')
    expect(result.blocks).toEqual([])
    expect(result.metadata).toEqual({ wallMs: 100 })
    expect(result.cancelled).toBe(true)
  })

  // ── Thinking block _key assignment ──

  it('does not invent a _key for DB thinking blocks', () => {
    // DB content carries the block's real identity (think_id) — that is what
    // keys it. A synthetic _key was only ever a stand-in for live blocks whose
    // payload had no id, and inventing one here shadowed nothing useful.
    //
    // The renderer's index fallback (`thinking-<absIdx>`) is stable for these:
    // a legacy block without a think_id is only ever relocated by a merge that
    // ALSO has a live thinking block — and in that case liveHasThinking drops
    // every DB thinking block, so the legacy one is removed rather than moved
    // (verified). Measured on real data: of 310,391 persisted thinking blocks,
    // the 245 without a think_id all carry their full text and done=true, so
    // they need no id to render or lazy-load.
    const content = JSON.stringify({
      blocks: [
        { type: 'thinking', text: 'first thought' },
        { type: 'tool_use', name: 'Read', id: '1', input: {} },
        { type: 'thinking', text: 'second thought' },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks[0]._key).toBeUndefined()
    expect(result.blocks[2]._key).toBeUndefined()
    // The blocks themselves survive intact.
    expect(result.blocks[0].text).toBe('first thought')
    expect(result.blocks[2].text).toBe('second thought')
  })

  it('preserves a think_id that the persisted content carries', () => {
    // The real identity must round-trip: it is the v-for key and the key into
    // chat_thinking for the lazy-loaded prefix.
    const content = JSON.stringify({
      blocks: [
        { type: 'thinking', think_id: 'th_abc', done: true },
        { type: 'thinking', think_id: 'th_def', done: true },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks[0].think_id).toBe('th_abc')
    expect(result.blocks[1].think_id).toBe('th_def')
  })

  it('does not overwrite a _key already present on a DB block', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'thinking', text: 'thought', _key: 'thinking-5' },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks[0]._key).toBe('thinking-5')
  })

  it('does not assign _key to non-thinking blocks', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'text', text: 'hello' },
        { type: 'tool_use', name: 'Read', id: '1', input: {} },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks[0]._key).toBeUndefined()
    expect(result.blocks[1]._key).toBeUndefined()
  })

  it('keeps interleaved thinking blocks distinct without inventing keys', () => {
    // Each block stays its own object at its own index, which is what the
    // renderer's index fallback keys on. Interleaved tools must not merge them.
    const content = JSON.stringify({
      blocks: [
        { type: 'thinking', text: 'think1' },
        { type: 'tool_use', name: 'Read', id: 'r1', input: {} },
        { type: 'thinking', text: 'think2' },
        { type: 'tool_use', name: 'Write', id: 'w1', input: {} },
        { type: 'thinking', text: 'think3' },
      ],
    })
    const result = parseAssistantContent(content)
    expect(result.blocks).toHaveLength(5)
    expect(result.blocks[0].text).toBe('think1')
    expect(result.blocks[2].text).toBe('think2')
    expect(result.blocks[4].text).toBe('think3')
    expect(result.blocks[0]._key).toBeUndefined()
    expect(result.blocks[2]._key).toBeUndefined()
    expect(result.blocks[4]._key).toBeUndefined()
  })
})

// ── toolCallSummary ──

describe('toolCallSummary', () => {
  it('returns empty for null input', () => {
    expect(toolCallSummary({ input: null })).toBe('')
  })

  it('returns empty for undefined input', () => {
    expect(toolCallSummary({ input: undefined })).toBe('')
  })

  it('returns empty for empty input object', () => {
    expect(toolCallSummary({ input: {} })).toBe('')
  })

  it('shows header for AskUserQuestion', () => {
    expect(toolCallSummary({
      name: 'AskUserQuestion',
      input: { questions: [{ header: 'Pick', question: 'Which?' }] },
    })).toBe('Pick')
  })

  it('shows question when header is empty', () => {
    expect(toolCallSummary({
      name: 'AskUserQuestion',
      input: { questions: [{ question: 'Which one?' }] },
    })).toBe('Which one?')
  })

  it('shows full AskUserQuestion text without truncation', () => {
    const long = 'A'.repeat(70)
    const result = toolCallSummary({
      name: 'AskUserQuestion',
      input: { questions: [{ question: long }] },
    })
    expect(result).toBe(long)
  })

  it('prefers description over file_path', () => {
    expect(toolCallSummary({
      input: { description: 'Fix bug', file_path: '/test.go' },
    })).toBe('Fix bug')
  })

  it('keeps the last two segments of file_path', () => {
    expect(toolCallSummary({
      input: { file_path: '/home/user/main.go' },
    })).toBe('user/main.go')
  })

  it('disambiguates same-named files by their parent directory', () => {
    expect(toolCallSummary({ name: 'Edit', input: { file_path: '/p/internal/agentcore/run.go' } }))
      .toBe('agentcore/run.go')
    expect(toolCallSummary({ name: 'Edit', input: { file_path: '/p/internal/model/run.go' } }))
      .toBe('model/run.go')
  })

  it('shows full command without truncation', () => {
    const result = toolCallSummary({ input: { command: 'npx '.repeat(20) } })
    expect(result).toBe('npx '.repeat(20))
  })

  it('shows pattern for Grep', () => {
    expect(toolCallSummary({ name: 'Grep', input: { pattern: 'TODO' } })).toBe('TODO')
  })

  it('shows query for WebSearch', () => {
    expect(toolCallSummary({ name: 'WebSearch', input: { query: 'golang test' } })).toBe('golang test')
  })

  it('shows url for WebFetch', () => {
    expect(toolCallSummary({ name: 'WebFetch', input: { url: 'https://example.com' } })).toBe('https://example.com')
  })

  it('shows skill name', () => {
    expect(toolCallSummary({ input: { skill: 'commit' } })).toBe('commit')
  })

  it('shows prompt for Agent tool', () => {
    expect(toolCallSummary({ name: 'Agent', input: { prompt: 'Research this' } })).toBe('Research this')
  })

  it('keeps the last two segments of path', () => {
    expect(toolCallSummary({ input: { path: '/home/user/src' } })).toBe('user/src')
  })

  it('shows src → dst for move, with parent dirs when they differ', () => {
    expect(toolCallSummary({
      input: { src_path: '/old/file.go', dst_path: '/new/file.go' },
    })).toBe('old/file.go → new/file.go')
  })


  it('uses first string value as fallback', () => {
    expect(toolCallSummary({ input: { custom: 'hello' } })).toBe('hello')
  })

  it('uses lexicographically first key for deterministic fallback', () => {
    expect(toolCallSummary({ input: { zeta: 'last', alpha: 'first' } })).toBe('first')
  })

  it('shows #taskId · status for TaskUpdate default input', () => {
    expect(toolCallSummary({ name: 'TaskUpdate', input: { status: 'in_progress', taskId: '3' } })).toBe('#3 · in_progress')
  })

  it('PermissionApproval summarizes to the requested command', () => {
    expect(toolCallSummary({
      name: 'PermissionApproval',
      input: {
        toolName: 'Bash',
        toolInput: JSON.stringify({ command: 'rm -rf /tmp/cache' }),
        options: [],
      },
    })).toBe('rm -rf /tmp/cache')
  })

  it('PermissionApproval summarizes to the requested file', () => {
    expect(toolCallSummary({
      name: 'PermissionApproval',
      input: {
        toolName: 'Edit',
        toolInput: JSON.stringify({ file_path: '/home/user/project/main.go' }),
        options: [],
      },
    })).toBe('project/main.go')
  })

  it('PermissionApproval falls back to the requesting tool name', () => {
    expect(toolCallSummary({
      name: 'PermissionApproval',
      input: { toolName: 'Bash', toolInput: 'not-json', options: [] },
    })).toBe('Bash')
    expect(toolCallSummary({
      name: 'PermissionApproval',
      input: { toolName: 'Bash', options: [] },
    })).toBe('Bash')
  })

  it('PermissionApproval returns empty when nothing to summarize', () => {
    expect(toolCallSummary({ name: 'PermissionApproval', input: {} })).toBe('')
  })

  it('shows TaskUpdate completed deterministically', () => {
    expect(toolCallSummary({ name: 'TaskUpdate', input: { status: 'completed', taskId: '14' } })).toBe('#14 · completed')
  })

  it('shows #taskId only when TaskUpdate status missing', () => {
    expect(toolCallSummary({ name: 'TaskUpdate', input: { taskId: '7' } })).toBe('#7')
  })

  it('TaskUpdate is case-insensitive', () => {
    expect(toolCallSummary({ name: 'taskupdate', input: { status: 'in_progress', taskId: '3' } })).toBe('#3 · in_progress')
  })

  it('TaskUpdate subject override wins over derived form', () => {
    expect(toolCallSummary({
      name: 'TaskUpdate',
      input: { subject: 'Fix auth bug', status: 'in_progress', taskId: '3' },
    })).toBe('Fix auth bug')
  })

  it('TaskUpdate description override wins over derived form', () => {
    expect(toolCallSummary({
      name: 'TaskUpdate',
      input: { description: 'Roll back config', status: 'completed', taskId: '9' },
    })).toBe('Roll back config')
  })

  it('TaskUpdate with no taskId falls through to generic fallback', () => {
    expect(toolCallSummary({ name: 'TaskUpdate', input: { foo: 'bar' } })).toBe('bar')
  })

  it('declared TaskUpdate summary outranks a stored block.summary (覆盖顺序)', () => {
    // 覆盖顺序 (design 「覆盖顺序」): the declaration's summary rule runs BEFORE
    // block.summary. Tools without a declared rule still keep the stored value.
    expect(toolCallSummary({
      name: 'TaskUpdate',
      summary: 'in_progress',
      input: { status: 'in_progress', taskId: '3' },
    })).toBe('#3 · in_progress')
    expect(toolCallSummary({
      name: 'TaskUpdate',
      summary: '3',
      input: { status: 'in_progress', taskId: '3' },
    })).toBe('#3 · in_progress')
    expect(toolCallSummary({
      name: 'Bash',
      summary: 'stored summary',
      input: { command: 'ls' },
    })).toBe('stored summary')
  })

  it('shows first value regardless of length', () => {
    expect(toolCallSummary({ input: { data: 'X'.repeat(80) } })).toBe('X'.repeat(80))
  })

  it('ignores non-string first value', () => {
    expect(toolCallSummary({ input: { count: 42 } })).toBe('')
  })

  it('returns empty when input is a string (partial JSON from streaming)', () => {
    expect(toolCallSummary({ input: '{' })).toBe('')
    expect(toolCallSummary({ input: '{"command":"ls"}' })).toBe('')
  })

  it('returns empty when input is an array', () => {
    expect(toolCallSummary({ input: ['a', 'b'] })).toBe('')
  })

  // Slim format: block.summary takes priority over computing from input
  it('prefers block.summary over input-derived summary', () => {
    expect(toolCallSummary({
      summary: 'pre-extracted summary',
      input: { description: 'input description', file_path: '/test.go' },
    })).toBe('pre-extracted summary')
  })

  it('falls back to input when summary is empty string', () => {
    expect(toolCallSummary({
      summary: '',
      input: { file_path: '/main.go' },
    })).toBe('main.go')
  })
})

// ── hasImagesInContent ──

describe('hasImagesInContent', () => {
  it('detects markdown image', () => {
    expect(hasImagesInContent('![alt](url)')).toBe(true)
  })

  it('returns false for plain text', () => {
    expect(hasImagesInContent('hello world')).toBe(false)
  })

  it('returns false for empty string', () => {
    expect(hasImagesInContent('')).toBe(false)
  })

  it('returns false for null', () => {
    expect(hasImagesInContent(null)).toBe(false)
  })

  it('returns false for undefined', () => {
    expect(hasImagesInContent(undefined)).toBe(false)
  })

  it('detects multiple images', () => {
    expect(hasImagesInContent('![a](b) and ![c](d)')).toBe(true)
  })

  it('detects reference-style image', () => {
    expect(hasImagesInContent('![alt][ref]')).toBe(true)
  })
})

// ── formatDetailTime ──

describe('formatDetailTime', () => {
  it('formats to YYYY-MM-DD HH:mm:ss', () => {
    const result = formatDetailTime('2026-01-15T14:30:45.000Z')
    expect(result).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
  })

  it('zero-pads components', () => {
    const result = formatDetailTime('2026-03-05T09:05:03.000Z')
    expect(result).toContain('03')
    expect(result).toContain('05')
  })
})

// ── humanizeCron ──

describe('humanizeCron', () => {
  it('returns expression as-is for non-5-part cron', () => {
    expect(humanizeCron('invalid')).toBe('invalid')
  })

  it('returns expression for 4-part cron', () => {
    expect(humanizeCron('* * * *')).toBe('* * * *')
  })

  it('returns expression for 6-part cron', () => {
    expect(humanizeCron('* * * * * *')).toBe('* * * * * *')
  })

  it('returns expression for empty string', () => {
    expect(humanizeCron('')).toBe('')
  })

  it('renders "every N minutes" for */N * * * *', () => {
    const result = humanizeCron('*/5 * * * *')
    expect(result).toContain('cron.everyMinutes')
    expect(result).toContain('count=5')
  })

  it('renders "every N hours" for 0 */N * * *', () => {
    const result = humanizeCron('0 */2 * * *')
    expect(result).toContain('cron.everyHours')
    expect(result).toContain('count=2')
  })

  it('renders "daily at HH:00" for 0 HH * * *', () => {
    const result = humanizeCron('0 9 * * *')
    expect(result).toContain('cron.daily')
    expect(result).toContain('9:00')
  })

  it('renders "weekdays at HH:00" for 0 HH * * 1-5', () => {
    const result = humanizeCron('0 8 * * 1-5')
    expect(result).toContain('cron.weekdays')
    expect(result).toContain('8:00')
  })

  it('returns expression for patterns not matching any known format', () => {
    expect(humanizeCron('30 4 1 1 *')).toBe('30 4 1 1 *')
  })

  it('renders "every 1 minutes" for */1 * * * *', () => {
    const result = humanizeCron('*/1 * * * *')
    expect(result).toContain('cron.everyMinutes')
    expect(result).toContain('count=1')
  })

  it('renders "every 1 hours" for 0 */1 * * *', () => {
    const result = humanizeCron('0 */1 * * *')
    expect(result).toContain('cron.everyHours')
    expect(result).toContain('count=1')
  })
})

// ── repeatLabel ──

describe('repeatLabel', () => {
  it('renders "once" mode', () => {
    const result = repeatLabel('once', 1)
    expect(result).toContain('task.repeat.once')
  })

  it('renders "limited" mode with count', () => {
    const result = repeatLabel('limited', 5)
    expect(result).toContain('task.repeat.times')
    expect(result).toContain('count=5')
  })

  it('renders "unlimited" mode (default)', () => {
    const result = repeatLabel('unlimited', 0)
    expect(result).toContain('task.repeat.unlimited')
  })

  it('renders unknown mode as unlimited fallback', () => {
    const result = repeatLabel('unknown', 0)
    expect(result).toContain('task.repeat.unlimited')
  })

  it('renders limited mode with count=1', () => {
    const result = repeatLabel('limited', 1)
    expect(result).toContain('task.repeat.times')
    expect(result).toContain('count=1')
  })
})

// ── truncate ──

describe('truncate', () => {
  it('returns empty for null', () => {
    expect(truncate(null, 10)).toBe('')
  })

  it('returns empty for undefined', () => {
    expect(truncate(undefined, 10)).toBe('')
  })

  it('returns empty for empty string', () => {
    expect(truncate('', 10)).toBe('')
  })

  it('returns string unchanged when shorter', () => {
    expect(truncate('hello', 10)).toBe('hello')
  })

  it('truncates and adds ellipsis', () => {
    expect(truncate('hello world', 5)).toBe('hello...')
  })

  it('handles exact length', () => {
    expect(truncate('hello', 5)).toBe('hello')
  })

  it('handles Unicode/emoji', () => {
    expect(truncate('🎉🎊🎁', 2)).toBe('🎉🎊...')
  })

  it('handles limit of 0', () => {
    expect(truncate('hello', 0)).toBe('...')
  })

  it('handles single character', () => {
    expect(truncate('ab', 1)).toBe('a...')
  })

  it('handles Chinese characters', () => {
    expect(truncate('你好世界再见', 3)).toBe('你好世...')
  })

  it('does not break surrogate pairs', () => {
    const emoji = '👨‍👩‍👧‍👦👨‍👩‍👧‍👦'
    const result = truncate(emoji, 1)
    // Should truncate at codepoint boundary, not in the middle of a grapheme
    expect(result.endsWith('...')).toBe(true)
  })
})

// ── formatDetailTime (enhanced) ──

describe('formatDetailTime', () => {
  it('formats to YYYY-MM-DD HH:mm:ss', () => {
    const result = formatDetailTime('2026-01-15T14:30:45.000Z')
    expect(result).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
  })

  it('zero-pads components', () => {
    const result = formatDetailTime('2026-03-05T09:05:03.000Z')
    expect(result).toContain('03')
    expect(result).toContain('05')
  })

  it('formats midnight correctly', () => {
    // Use local time string to avoid timezone offset issues
    const result = formatDetailTime('2026-12-25T00:00:00')
    expect(result).toBe('2026-12-25 00:00:00')
  })

  it('formats end of day correctly', () => {
    const result = formatDetailTime('2026-06-30T23:59:59')
    expect(result).toBe('2026-06-30 23:59:59')
  })

  it('handles ISO date string without timezone', () => {
    const result = formatDetailTime('2026-07-01T12:30:00')
    expect(result).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
  })

  it('produces consistent format for same input', () => {
    const input = '2026-01-15T14:30:45.000Z'
    expect(formatDetailTime(input)).toBe(formatDetailTime(input))
  })
})

// ── parseAssistantContent slim thinking ──

describe('parseAssistantContent slim thinking', () => {
  it('keeps slim thinking blocks with think_id and no text', () => {
    const content = JSON.stringify({
      blocks: [
        { type: 'text', text: 'hi' },
        { type: 'thinking', think_id: 'th_01', done: true },
      ],
    })
    const { blocks } = parseAssistantContent(content)
    expect(blocks[1].type).toBe('thinking')
    expect(blocks[1].think_id).toBe('th_01')
    expect(blocks[1].text).toBeUndefined()
    // No synthetic _key: the block is keyed by its think_id.
    expect(blocks[1]._key).toBeUndefined()
  })

  it('keeps live thinking blocks with text', () => {
    const content = JSON.stringify({
      blocks: [{ type: 'thinking', text: 'live thought', done: false }],
    })
    const { blocks } = parseAssistantContent(content)
    expect(blocks[0].text).toBe('live thought')
    expect(blocks[0].think_id).toBeUndefined()
  })
})
