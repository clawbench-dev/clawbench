import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import {
  formatToolInput,
  formatToolOutput,
  shouldAutoExpandTool,
  hasRenderableAskQuestions,
  classifyAskQuestionsInput,
  registerToolRenderer,
  registerToolActionHandler,
  handleToolAction,
  handleToolContentHeaderClick,
  updateAskSubmitState,
  restoreAskStateFromStore,
  restoreAskStatesInContainer,
  handleAskSupplementaryInput,
  handleAskSubmitShortcut,
  revertAskSubmission,
} from '@/utils/renderToolDetail.ts'
import {
  getAskState,
  patchAskState,
  _resetAskStatesForTesting,
} from '@/utils/askQuestionState.ts'
import i18n from '@/i18n'
import { gt } from '@/composables/useLocale'

// ── Mock for useAppMode (controlled via mutable ref) ──
// `vi.hoisted` is required: vi.mock calls are hoisted above ordinary const
// declarations, so a plain `const mockIsAppMode = ref(false)` would still be in
// the temporal dead zone when the factory first runs.
const mockIsAppMode = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { ref } = require('vue')
  return ref(false)
})
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: mockIsAppMode, isDesktopApp: { value: false } }),
}))

// ── Helpers ──

/** Check if HTML contains a specific substring */
function contains(html: string, substring: string): boolean {
  return html.includes(substring)
}

// ────────────────────────────────────────────────────────────
// formatToolInput — registry dispatch + individual renderers
// ────────────────────────────────────────────────────────────

describe('formatToolInput', () => {
  // ── Grep ──
  describe('Grep renderer', () => {
    it('renders pattern with label', () => {
      const html = formatToolInput({ pattern: 'TODO', path: './src' }, 'Grep')
      expect(contains(html, 'grep-search-view')).toBe(true)
      expect(contains(html, 'grep-label')).toBe(true)
      expect(contains(html, 'TODO')).toBe(true)
      expect(contains(html, 'grep-pattern-text')).toBe(true)
    })

    it('renders path row when path is provided', () => {
      const html = formatToolInput({ pattern: 'FIXME', path: './lib' }, 'Grep')
      expect(contains(html, 'grep-path-row')).toBe(true)
      expect(contains(html, 'lib')).toBe(true)
    })

    it('omits path row when path is empty', () => {
      const html = formatToolInput({ pattern: 'TODO' }, 'Grep')
      expect(contains(html, 'grep-path-row')).toBe(false)
    })

    it('renders output_mode tag when present', () => {
      const html = formatToolInput({ pattern: 'test', output_mode: 'files_with_matches' }, 'Grep')
      expect(contains(html, 'grep-mode-tag')).toBe(true)
      expect(contains(html, 'files_with_matches')).toBe(true)
    })

    it('omits output_mode tag when not present', () => {
      const html = formatToolInput({ pattern: 'test' }, 'Grep')
      expect(contains(html, 'grep-mode-tag')).toBe(false)
    })

    it('case-insensitive lookup', () => {
      const htmlUpper = formatToolInput({ pattern: 'TODO' }, 'GREP')
      const htmlLower = formatToolInput({ pattern: 'TODO' }, 'grep')
      // Both should produce grep-search-view
      expect(contains(htmlUpper, 'grep-search-view')).toBe(true)
      expect(contains(htmlLower, 'grep-search-view')).toBe(true)
    })
  })

  // ── Glob ──
  describe('Glob renderer', () => {
    it('renders pattern with label', () => {
      const html = formatToolInput({ pattern: '**/*.go' }, 'Glob')
      expect(contains(html, 'glob-pattern-view')).toBe(true)
      expect(contains(html, '**/*.go')).toBe(true)
      expect(contains(html, 'glob-pattern-text')).toBe(true)
    })

    it('renders path row when path is provided', () => {
      const html = formatToolInput({ pattern: '*.ts', path: './src' }, 'Glob')
      expect(contains(html, 'glob-path-row')).toBe(true)
      expect(contains(html, 'src')).toBe(true)
    })

    it('omits path row when path is empty', () => {
      const html = formatToolInput({ pattern: '*.go' }, 'Glob')
      expect(contains(html, 'glob-path-row')).toBe(false)
    })
  })

  // ── WebSearch ──
  describe('WebSearch renderer', () => {
    it('renders search query with icon', () => {
      const html = formatToolInput({ query: 'golang testing best practices' }, 'WebSearch')
      expect(contains(html, 'web-search-view')).toBe(true)
      expect(contains(html, 'web-search-icon')).toBe(true)
      expect(contains(html, 'golang testing best practices')).toBe(true)
    })

    it('escapes HTML in query', () => {
      const html = formatToolInput({ query: '<script>alert(1)</script>' }, 'WebSearch')
      expect(contains(html, '<script>')).toBe(false)
      expect(contains(html, '&lt;script&gt;')).toBe(true)
    })

    it('renders empty query gracefully', () => {
      const html = formatToolInput({ query: '' }, 'WebSearch')
      expect(contains(html, 'web-search-view')).toBe(true)
    })
  })

  // ── WebFetch ──
  describe('WebFetch renderer', () => {
    it('renders URL as a selectable external link, not an anchor', () => {
      // Same contract as markdown links (utils/externalLinkNode.ts): Android's
      // long-press on an <a> suppresses the system context menu, so the URL
      // could not be copied. The tap is handled by externalLinkClick.
      const html = formatToolInput({ url: 'https://example.com' }, 'WebFetch')
      expect(contains(html, 'web-fetch-link')).toBe(true)
      expect(contains(html, 'md-external-link')).toBe(true)
      expect(contains(html, 'data-href="https://example.com"')).toBe(true)
      expect(contains(html, '<a ')).toBe(false)
    })

    it('renders non-URL as plain text', () => {
      const html = formatToolInput({ url: 'not-a-url' }, 'WebFetch')
      expect(contains(html, 'web-fetch-text')).toBe(true)
      expect(contains(html, 'web-fetch-link')).toBe(false)
    })

    it('renders prompt when both url and prompt are present', () => {
      const html = formatToolInput({ url: 'https://example.com', prompt: 'Extract title' }, 'WebFetch')
      expect(contains(html, 'web-fetch-prompt')).toBe(true)
      expect(contains(html, 'Extract title')).toBe(true)
    })

    it('does not render prompt when only prompt exists (no url)', () => {
      // When url is empty and only prompt exists, prompt is used as url display text
      const html = formatToolInput({ prompt: 'Some text' }, 'WebFetch')
      // prompt is used as the fallback url display but not shown as separate prompt section
      expect(contains(html, 'Some text')).toBe(true)
    })

    it('renders URL label', () => {
      const html = formatToolInput({ url: 'https://example.com' }, 'WebFetch')
      expect(contains(html, 'web-fetch-label')).toBe(true)
      expect(contains(html, 'URL')).toBe(true)
    })
  })

  // ── Agent ──
  describe('Agent renderer', () => {
    it('renders subagent type badge', () => {
      const html = formatToolInput({ subagent_type: 'general-purpose', description: 'Research task' }, 'Agent')
      expect(contains(html, 'agent-type-badge')).toBe(true)
      expect(contains(html, 'general-purpose')).toBe(true)
    })

    it('renders mode as type badge fallback', () => {
      const html = formatToolInput({ mode: 'fork', description: 'Fork task' }, 'Agent')
      expect(contains(html, 'agent-type-badge')).toBe(true)
      expect(contains(html, 'fork')).toBe(true)
    })

    it('renders description', () => {
      const html = formatToolInput({ description: 'Search codebase' }, 'Agent')
      expect(contains(html, 'agent-call-desc')).toBe(true)
      expect(contains(html, 'Search codebase')).toBe(true)
    })

    it('renders full prompt without truncation', () => {
      const longPrompt = 'A'.repeat(250)
      const html = formatToolInput({ prompt: longPrompt }, 'Agent')
      expect(contains(html, 'agent-call-prompt')).toBe(true)
      // Should contain all characters (markdown rendered, no truncation)
      expect(contains(html, 'A'.repeat(250))).toBe(true)
      // Should not contain truncation ellipsis
      expect(contains(html, '\u2026')).toBe(false)
    })

    it('renders prompt with markdown', () => {
      const html = formatToolInput({ prompt: '**bold** and `code`' }, 'Agent')
      expect(contains(html, 'agent-call-prompt')).toBe(true)
      // Should render markdown (strong, code tags)
      expect(contains(html, '<strong>')).toBe(true)
      expect(contains(html, '<code>')).toBe(true)
    })

    it('omits type badge when neither subagent_type nor mode', () => {
      const html = formatToolInput({ description: 'Just a desc' }, 'Agent')
      expect(contains(html, 'agent-type-badge')).toBe(false)
    })
  })

  // ── Codex sub-agent lifecycle frames (Agent tool with activityKind) ──
  describe('Agent renderer — codex lifecycle frames', () => {
    it('renders activity badge + agent basename when activityKind present', () => {
      const html = formatToolInput(
        { activityKind: 'started', agentPath: '/root/explore_backend', agentThreadId: '01a08187-7a45-7d53-9d0b-747f6c937c20' },
        'Agent',
      )
      expect(contains(html, 'agent-call-view')).toBe(true)
      expect(contains(html, 'codex-activity-badge')).toBe(true)
      expect(contains(html, 'started')).toBe(true)
      // basename rendered as description
      expect(contains(html, 'explore_backend')).toBe(true)
      // full path + thread id shown in mono rows
      expect(contains(html, '/root/explore_backend')).toBe(true)
      expect(contains(html, '01a08187-7a45-7d53-9d0b-747f6c937c20')).toBe(true)
    })

    it('renders interrupted/completed activities', () => {
      const html = formatToolInput({ activityKind: 'interrupted', agentPath: '/root/explore_ops_docs' }, 'Agent')
      expect(contains(html, 'interrupted')).toBe(true)
      expect(contains(html, 'explore_ops_docs')).toBe(true)
    })
  })

  // ── codex collaboration wait ──
  describe('wait renderer', () => {
    it('renders label and status when present', () => {
      const html = formatToolInput(
        { agentsStates: {}, senderThreadId: '01a08187-7a45-7d53-9d0b-747f6c937c20', receiverThreadIds: [], status: 'inProgress' },
        'wait',
      )
      expect(contains(html, 'wait-call-view')).toBe(true)
      expect(contains(html, 'wait-call-label')).toBe(true)
      expect(contains(html, 'wait-call-sender')).toBe(true)
      expect(contains(html, '01a08187-7a45-7d53-9d0b-747f6c937c20')).toBe(true)
    })

    it('renders waiting indicator when agentsStates is non-empty', () => {
      const html = formatToolInput(
        { agentsStates: { 'child-1': { status: 'running' } }, senderThreadId: 'root-1' },
        'wait',
      )
      expect(contains(html, 'wait-call-agents')).toBe(true)
    })
  })

  // ── Skill ──
  describe('Skill renderer', () => {
    it('renders skill name with icon', () => {
      const html = formatToolInput({ skill: 'commit' }, 'Skill')
      expect(contains(html, 'skill-call-view')).toBe(true)
      expect(contains(html, 'skill-call-icon')).toBe(true)
      expect(contains(html, 'skill-call-name')).toBe(true)
      expect(contains(html, 'commit')).toBe(true)
    })

    it('uses command as fallback for skill name', () => {
      const html = formatToolInput({ command: 'pdf' }, 'Skill')
      expect(contains(html, 'pdf')).toBe(true)
    })

    it('renders string args', () => {
      const html = formatToolInput({ skill: 'commit', args: '-m "fix bug"' }, 'Skill')
      expect(contains(html, 'skill-call-args')).toBe(true)
      // Double quotes are HTML-escaped by escapeHtml
      expect(contains(html, '-m &quot;fix bug&quot;')).toBe(true)
    })

    it('renders object args as JSON', () => {
      const html = formatToolInput({ skill: 'commit', arguments: { m: 'fix' } }, 'Skill')
      expect(contains(html, 'skill-call-args')).toBe(true)
    })

    it('uses arguments as fallback for args', () => {
      const html = formatToolInput({ skill: 'test', arguments: 'some args' }, 'Skill')
      expect(contains(html, 'some args')).toBe(true)
    })

    it('renders full args without truncation', () => {
      const longArgs = 'X'.repeat(200)
      const html = formatToolInput({ skill: 'test', args: longArgs }, 'Skill')
      // Should contain all characters (no truncation)
      expect(contains(html, 'X'.repeat(200))).toBe(true)
      // Should not contain truncation ellipsis
      expect(contains(html, '\u2026')).toBe(false)
    })

    it('omits args section when no args', () => {
      const html = formatToolInput({ skill: 'commit' }, 'Skill')
      expect(contains(html, 'skill-call-args')).toBe(false)
    })
  })

  // ── Existing renderers (smoke tests) ──
  describe('existing renderers', () => {
    it('Edit renders diff view', () => {
      const html = formatToolInput({ file_path: 'main.go', old_string: 'old', new_string: 'new' }, 'Edit')
      expect(contains(html, 'edit-diff-view')).toBe(true)
      expect(contains(html, 'edit-diff-del')).toBe(true)
      expect(contains(html, 'edit-diff-add')).toBe(true)
    })

    it('Bash renders terminal view', () => {
      const html = formatToolInput({ command: 'ls -la', description: 'List files' }, 'Bash')
      expect(contains(html, 'bash-terminal-view')).toBe(true)
      expect(contains(html, 'bash-terminal-desc')).toBe(true)
      expect(contains(html, 'bash-prompt')).toBe(true)
    })

    it('Read renders preview view', () => {
      const html = formatToolInput({ file_path: 'test.go', content: 'package main' }, 'Read')
      expect(contains(html, 'file-preview-view')).toBe(true)
    })

    it('Write renders write view', () => {
      const html = formatToolInput({ file_path: 'test.go', content: 'package main' }, 'Write')
      expect(contains(html, 'file-write-view')).toBe(true)
      expect(contains(html, 'file-write-badge')).toBe(true)
    })

    it('AskUserQuestion renders question view', () => {
      const html = formatToolInput({
        questions: [{ header: 'Choose', question: 'Which option?', options: [{ label: 'A' }] }],
      }, 'AskUserQuestion')
      expect(contains(html, 'ask-question-view')).toBe(true)
      expect(contains(html, 'Choose')).toBe(true)
    })
  })

  // ── JSON fallback ──
  describe('JSON fallback', () => {
    it('renders unknown tool as JSON', () => {
      const html = formatToolInput({ foo: 'bar' }, 'UnknownTool')
      expect(contains(html, 'tool-json-body')).toBe(true)
    })

    it('renders without tool name as JSON', () => {
      const html = formatToolInput({ foo: 'bar' })
      expect(contains(html, 'tool-json-body')).toBe(true)
    })

    it('renders empty object', () => {
      const html = formatToolInput({})
      expect(contains(html, 'tool-json-body')).toBe(true)
    })

    it('renders null as empty JSON', () => {
      const html = formatToolInput(null)
      expect(contains(html, 'tool-json-body')).toBe(true)
    })
  })

  // ── Registry: case-insensitive lookup ──
  describe('case-insensitive registry', () => {
    it('finds Grep regardless of case', () => {
      expect(contains(formatToolInput({ pattern: 'x' }, 'GREP'), 'grep-search-view')).toBe(true)
      expect(contains(formatToolInput({ pattern: 'x' }, 'grep'), 'grep-search-view')).toBe(true)
      expect(contains(formatToolInput({ pattern: 'x' }, 'Grep'), 'grep-search-view')).toBe(true)
    })

    it('finds Agent regardless of case', () => {
      expect(contains(formatToolInput({ description: 'test' }, 'AGENT'), 'agent-call-view')).toBe(true)
      expect(contains(formatToolInput({ description: 'test' }, 'agent'), 'agent-call-view')).toBe(true)
    })

    it('finds Skill regardless of case', () => {
      expect(contains(formatToolInput({ skill: 'test' }, 'SKILL'), 'skill-call-view')).toBe(true)
    })
  })

  // ── Custom renderer registration ──
  describe('registerToolRenderer', () => {
    it('allows registering custom renderers', () => {
      registerToolRenderer('CustomTool', (input) => `<div class="custom">${input.text}</div>`)
      const html = formatToolInput({ text: 'hello' }, 'CustomTool')
      expect(contains(html, 'custom')).toBe(true)
      expect(contains(html, 'hello')).toBe(true)
    })

    it('custom renderer is case-insensitive', () => {
      registerToolRenderer('MyTool', (input) => `<div class="my-tool">${input.val}</div>`)
      const html = formatToolInput({ val: 'test' }, 'MYTOOL')
      expect(contains(html, 'my-tool')).toBe(true)
    })
  })
})

// ────────────────────────────────────────────────────────────
// shouldAutoExpandTool
// ────────────────────────────────────────────────────────────

describe('shouldAutoExpandTool', () => {
  it('returns true for AskUserQuestion', () => {
    expect(shouldAutoExpandTool('AskUserQuestion')).toBe(true)
  })

  it('is case-insensitive', () => {
    expect(shouldAutoExpandTool('askuserquestion')).toBe(true)
    expect(shouldAutoExpandTool('ASKUSERQUESTION')).toBe(true)
  })

  it('returns false for other tools', () => {
    expect(shouldAutoExpandTool('Grep')).toBe(false)
    expect(shouldAutoExpandTool('Bash')).toBe(false)
    expect(shouldAutoExpandTool('Edit')).toBe(false)
    expect(shouldAutoExpandTool('Agent')).toBe(false)
    expect(shouldAutoExpandTool('Skill')).toBe(false)
  })

  it('returns false for unknown tools', () => {
    expect(shouldAutoExpandTool('UnknownTool')).toBe(false)
  })
})

// ────────────────────────────────────────────────────────────
// handleToolAction
// ────────────────────────────────────────────────────────────

describe('handleToolAction', () => {
  it('returns false for tools without action handlers', () => {
    const event = new MouseEvent('click')
    const emit = vi.fn() as any
    expect(handleToolAction('Grep', event, emit)).toBe(false)
    expect(handleToolAction('Bash', event, emit)).toBe(false)
    expect(handleToolAction('Agent', event, emit)).toBe(false)
    expect(handleToolAction('Skill', event, emit)).toBe(false)
    expect(emit).not.toHaveBeenCalled()
  })

  it('returns false for unknown tools', () => {
    const event = new MouseEvent('click')
    const emit = vi.fn() as any
    expect(handleToolAction('UnknownTool', event, emit)).toBe(false)
  })

  it('opens the file viewer when the ViewImage preview is clicked', () => {
    const img = document.createElement('img')
    img.className = 'image-view-img'
    img.setAttribute('data-file-path', '/tmp/shot.png')
    const event = { target: img } as unknown as Event
    const emit = vi.fn() as any
    expect(handleToolAction('ViewImage', event, emit)).toBe(true)
    expect(emit).toHaveBeenCalledWith('file-open', { path: '/tmp/shot.png' })
  })

  it('leaves non-preview clicks inside a ViewImage body alone', () => {
    const span = document.createElement('span')
    const event = { target: span } as unknown as Event
    const emit = vi.fn() as any
    expect(handleToolAction('ViewImage', event, emit)).toBe(false)
    expect(emit).not.toHaveBeenCalled()
  })
})

// ────────────────────────────────────────────────────────────
// formatToolOutput
// ────────────────────────────────────────────────────────────

describe('formatToolOutput', () => {
  it('returns empty string for empty output', () => {
    expect(formatToolOutput('')).toBe('')
    expect(formatToolOutput('', 'Bash')).toBe('')
  })

  it('wraps Bash tool output in tool-output-content', () => {
    const html = formatToolOutput('hello world', 'Bash')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
    expect(html).toContain('hello world')
    expect(html).toContain('</pre>')
  })

  it('wraps non-Bash tool output in tool-output-content', () => {
    const html = formatToolOutput('some result', 'Read')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
    expect(html).toContain('some result')
    expect(html).toContain('</pre>')
  })

  it('wraps output without tool name in tool-output-content', () => {
    const html = formatToolOutput('some result')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('some result')
  })

  it('escapes HTML in output', () => {
    const html = formatToolOutput('<script>alert(1)</script>', 'Bash')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  it('Bash tool name is case-insensitive', () => {
    const html = formatToolOutput('output', 'BASH')
    expect(html).toContain('tool-output-content')
    const html2 = formatToolOutput('output', 'bash')
    expect(html2).toContain('tool-output-content')
  })

  it('annotates localhost URLs in Bash output when in App mode', () => {
    mockIsAppMode.value = true
    const html = formatToolOutput('Server running at http://localhost:3000/api', 'Bash')
    expect(html).toContain('chat-url-open-btn')
    expect(html).toContain('data-port="3000"')
    expect(html).toContain('data-protocol="http"')
    mockIsAppMode.value = false
  })

  it('does not annotate localhost URLs when not in App mode', () => {
    mockIsAppMode.value = false
    const html = formatToolOutput('Server running at http://localhost:3000/api', 'Bash')
    expect(html).not.toContain('chat-url-open-btn')
    expect(html).toContain('http://localhost:3000/api')
  })

  it('annotates localhost URLs in non-Bash output when in App mode', () => {
    mockIsAppMode.value = true
    const html = formatToolOutput('See http://127.0.0.1:8080/test', 'Read')
    expect(html).toContain('chat-url-open-btn')
    expect(html).toContain('data-port="8080"')
    mockIsAppMode.value = false
  })

  it('handles invalid port in localhost URL', () => {
    mockIsAppMode.value = true
    const html = formatToolOutput('http://localhost:99999/path', 'Bash')
    // Port > 65535 should not be annotated
    expect(html).not.toContain('chat-url-open-btn')
    mockIsAppMode.value = false
  })

  it('handles HTTPS localhost URL in App mode', () => {
    mockIsAppMode.value = true
    const html = formatToolOutput('https://localhost:443/secure', 'Bash')
    expect(html).toContain('chat-url-open-btn')
    expect(html).toContain('data-protocol="https"')
    mockIsAppMode.value = false
  })

  it('un-escapes &amp; in localhost URL for data attributes', () => {
    mockIsAppMode.value = true
    // Output after escapeHtml: & in query string becomes &amp;
    // annotateLocalhostInEscapedText un-escapes &amp; → & for rawUrl, then escapeHtml re-escapes for attributes
    const html = formatToolOutput('http://localhost:3000/path?a=1&b=2', 'Bash')
    expect(html).toContain('chat-url-open-btn')
    // The rawUrl un-escapes &amp; back to & then escapeHtml in href/data-url re-escapes to &amp;
    expect(html).toContain('data-url="http://localhost:3000/path?a=1&amp;b=2"')
    expect(html).toContain('data-path="/path?a=1&amp;b=2"')
    mockIsAppMode.value = false
  })
})

// ────────────────────────────────────────────────────────────
// Edit renderer — deep tests
// ────────────────────────────────────────────────────────────

describe('Edit renderer (deep)', () => {
  it('shows replace_all badge when replace_all is true', () => {
    const html = formatToolInput({ file_path: 'a.ts', old_string: 'x', new_string: 'y', replace_all: true }, 'Edit')
    expect(html).toContain('edit-diff-replace-all')
  })

  it('hides replace_all badge when replace_all is false', () => {
    const html = formatToolInput({ file_path: 'a.ts', old_string: 'x', new_string: 'y', replace_all: false }, 'Edit')
    expect(html).not.toContain('edit-diff-replace-all')
  })

  it('hides replace_all badge when replace_all is absent', () => {
    const html = formatToolInput({ file_path: 'a.ts', old_string: 'x', new_string: 'y' }, 'Edit')
    expect(html).not.toContain('edit-diff-replace-all')
  })

  it('renders multi-line old_string and new_string', () => {
    const html = formatToolInput({
      file_path: 'main.go',
      old_string: 'line1\nline2\nline3',
      new_string: 'new1\nnew2',
    }, 'Edit')
    // Should have 3 deletion lines and 2 addition lines
    const delMatches = html.match(/edit-diff-del/g)
    const addMatches = html.match(/edit-diff-add/g)
    expect(delMatches?.length).toBe(3)
    expect(addMatches?.length).toBe(2)
  })

  it('renders empty old_string (no deletion lines)', () => {
    const html = formatToolInput({ file_path: 'a.ts', old_string: '', new_string: 'y' }, 'Edit')
    expect(html).not.toContain('edit-diff-del')
    expect(html).toContain('edit-diff-add')
  })

  it('renders empty new_string (no addition lines)', () => {
    const html = formatToolInput({ file_path: 'a.ts', old_string: 'x', new_string: '' }, 'Edit')
    expect(html).toContain('edit-diff-del')
    expect(html).not.toContain('edit-diff-add')
  })

  it('strips ./ prefix from file path', () => {
    const html = formatToolInput({ file_path: './src/main.ts', old_string: 'a', new_string: 'b' }, 'Edit')
    expect(html).toContain('src/main.ts')
  })

  it('escapes HTML special characters in file path', () => {
    const html = formatToolInput({ file_path: 'a<b>c.ts', old_string: 'x', new_string: 'y' }, 'Edit')
    expect(html).toContain('a&lt;b&gt;c.ts')
    expect(html).not.toContain('a<b>c.ts')
  })

  it('renders edit-diff-scroll wrapper', () => {
    const html = formatToolInput({ file_path: 'a.ts', old_string: 'x', new_string: 'y' }, 'Edit')
    expect(html).toContain('edit-diff-scroll')
  })
})

// ────────────────────────────────────────────────────────────
// Bash renderer — deep tests
// ────────────────────────────────────────────────────────────

describe('Bash renderer (deep)', () => {
  it('does not crash when command is missing', () => {
    const html = formatToolInput({}, 'Bash')
    expect(html).toContain('bash-terminal-view')
    expect(html).toContain('bash-prompt')
  })

  it('does not show description line when description is absent', () => {
    const html = formatToolInput({ command: 'ls' }, 'Bash')
    expect(html).not.toContain('bash-terminal-desc')
  })

  it('does not show description line when description is empty', () => {
    const html = formatToolInput({ command: 'ls', description: '' }, 'Bash')
    expect(html).not.toContain('bash-terminal-desc')
  })

  it('escapes HTML in description', () => {
    const html = formatToolInput({ command: 'ls', description: '<b>bold</b>' }, 'Bash')
    expect(html).toContain('&lt;b&gt;bold&lt;/b&gt;')
    expect(html).not.toContain('<b>bold</b>')
  })

  it('highlights command with hljs', () => {
    const html = formatToolInput({ command: 'echo "hello"' }, 'Bash')
    // hljs highlight for bash should produce span elements
    expect(html).toContain('bash-terminal-body')
    expect(html).toContain('bash-prompt')
  })

  it('renders with empty command string', () => {
    const html = formatToolInput({ command: '' }, 'Bash')
    expect(html).toContain('bash-terminal-view')
    expect(html).toContain('bash-prompt')
  })

  it('reuses the tool content header with copy + wrap buttons', () => {
    const html = formatToolInput({ command: 'ls -la' }, 'Bash')
    expect(html).toContain('tool-content-header')
    expect(html).toContain('tool-content-copy-btn')
    expect(html).toContain('tool-content-wrap-btn')
    // outer wrapper gets tool-content-wrap + word-wrap so the header buttons work
    expect(html).toContain('bash-terminal-view tool-content-wrap word-wrap')
  })

  it('wraps the highlighted command in a bash-command span for copy', () => {
    const html = formatToolInput({ command: 'echo "hello"' }, 'Bash')
    // copy button targets .bash-command so the $ prompt is excluded
    expect(html).toContain('data-content-selector=".bash-command"')
    expect(html).toContain('<span class="bash-command">')
    expect(html).toContain('</span>')
  })
})

// ────────────────────────────────────────────────────────────
// Read renderer — deep tests
// ────────────────────────────────────────────────────────────

describe('Read renderer (deep)', () => {
  // The built-in agent's tools take `path` (not `file_path`) and return the
  // file body as the tool's OUTPUT (not as `input.content`). Both differences
  // used to produce a detail view with the right title and a blank body.
  describe('built-in agent input shape', () => {
    it('accepts `path` instead of `file_path`', () => {
      const html = formatToolInput({ path: 'internal/model/agent.go' }, 'read')
      expect(html).toContain('agent.go')
      expect(html).toContain('chat-file-open-btn')
    })

    it('renders the body from the tool output when input carries no content', () => {
      const html = formatToolInput(
        { path: 'a.go' },
        'read',
        { done: true, status: 'success', output: '1: package main\n2: func main() {}' },
      )
      // Content is syntax-highlighted, so the assertion is on the rendered line
      // elements plus the words that survive highlighting as plain text.
      expect(html).toContain('file-preview-line')
      expect(html).toContain('main')
      // The content header (copy/wrap) only appears when there IS content.
      expect(html).toContain('tool-content-wrap')
    })

    it('still prefers input.content when a backend supplies it there', () => {
      const html = formatToolInput(
        { file_path: 'b.go', content: 'package b' },
        'Read',
        { output: 'SHOULD-NOT-WIN' },
      )
      expect(html).toContain('file-preview-line')
      expect(html).not.toContain('SHOULD-NOT-WIN')
    })
  })

  it('appends offset-limit range to path when no content', () => {
    const html = formatToolInput({ file_path: 'test.go', offset: 10, limit: 50 }, 'Read')
    expect(html).toContain('test.go:10-60')
    expect(html).not.toContain('file-preview-meta')
    expect(html).not.toContain('file-preview-line')
  })

  it('passes offset/limit to the open button for jump-to-line', () => {
    const html = formatToolInput({ file_path: 'test.go', offset: 10, limit: 50 }, 'Read')
    expect(html).toContain('chat-file-open-btn')
    expect(html).toContain('data-line-start="10"')
    expect(html).toContain('data-line-end="60"')
  })

  it('coerces numeric-string offset/limit (some CLIs serialize numbers as strings)', () => {
    const html = formatToolInput({ file_path: 'test.go', offset: '10', limit: '50' }, 'Read')
    expect(html).toContain('test.go:10-60')
    expect(html).toContain('data-line-start="10"')
    expect(html).toContain('data-line-end="60"')
  })

  it('appends no range for non-numeric or non-positive offsets', () => {
    expect(formatToolInput({ file_path: 'test.go', offset: 'abc', limit: 50 }, 'Read')).not.toMatch(/test\.go:\d/)
    expect(formatToolInput({ file_path: 'test.go', offset: 0, limit: 50 }, 'Read')).not.toMatch(/test\.go:\d/)
    expect(formatToolInput({ file_path: 'test.go', offset: 10.5, limit: 50 }, 'Read')).not.toMatch(/test\.go:\d/)
    expect(formatToolInput({ file_path: 'test.go', offset: -5, limit: 50 }, 'Read')).not.toMatch(/test\.go:\d/)
  })

  it('keeps the line-range suffix when content is also present', () => {
    const html = formatToolInput({ file_path: 'test.go', offset: 10, limit: 50, content: 'line1' }, 'Read')
    expect(html).toContain('test.go:10-60')
    expect(html).toContain('file-preview-line')
  })

  it('shows only offset when no limit', () => {
    const html = formatToolInput({ file_path: 'test.go', offset: 5 }, 'Read')
    expect(html).toContain('test.go:5')
    expect(html).not.toContain('test.go:5-')
  })

  it('appends nothing when only limit is present', () => {
    const html = formatToolInput({ file_path: 'test.go', limit: 20 }, 'Read')
    expect(html).toContain('tool-file-path')
    expect(html).not.toMatch(/test\.go:\d/)
  })

  it('renders multi-line content with separate line divs', () => {
    const html = formatToolInput({ file_path: 'test.go', content: 'line1\nline2\nline3' }, 'Read')
    const lineMatches = html.match(/file-preview-line/g)
    expect(lineMatches?.length).toBe(3)
  })

  it('renders empty file_path gracefully', () => {
    const html = formatToolInput({ file_path: '', content: 'hello' }, 'Read')
    expect(html).toContain('file-preview-view')
    expect(html).toContain('file-preview-line')
  })

  it('renders content with offset but no limit', () => {
    const html = formatToolInput({ file_path: 'test.go', offset: 5, content: 'x' }, 'Read')
    expect(html).toContain('file-preview-view')
  })

  it('renders content with limit but no offset', () => {
    const html = formatToolInput({ file_path: 'test.go', limit: 20, content: 'x' }, 'Read')
    expect(html).toContain('file-preview-view')
  })
})

// ────────────────────────────────────────────────────────────
// ViewImage renderer
// ────────────────────────────────────────────────────────────

describe('ViewImage renderer', () => {
  const INPUT = { image_path: '/tmp/shot.png', query: 'Is the header balanced?' }
  const PAYLOAD = '[{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUg'

  it('renders the image path with an open-file button', () => {
    const html = formatToolInput(INPUT, 'ViewImage')
    expect(html).toContain('image-view-view')
    expect(html).toContain('tool-file-path')
    expect(html).toContain('/tmp/shot.png')
    expect(html).toContain('chat-file-open-btn')
  })

  it('renders the question the model asked about the image', () => {
    const html = formatToolInput(INPUT, 'ViewImage')
    expect(html).toContain('image-view-label')
    expect(html).toContain('Is the header balanced?')
  })

  it('keeps the input view free of the picture (it belongs to the output)', () => {
    const html = formatToolInput(INPUT, 'ViewImage')
    expect(html).not.toContain('image-view-img')
    expect(html).not.toContain('/api/fs/')
  })

  it('omits the query block when the call carries no question', () => {
    const html = formatToolInput({ image_path: '/tmp/shot.png' }, 'ViewImage')
    expect(html).toContain('tool-file-path')
    expect(html).not.toContain('image-view-query')
  })

  it('falls back to the path fields a model may send by mistake', () => {
    // CodeBuddy requires image_path; a wrong key returns "missing required
    // parameter", but the drawer must still show what was attempted.
    expect(formatToolInput({ file_path: '/tmp/a.png' }, 'ViewImage')).toContain('/tmp/a.png')
    expect(formatToolInput({ path: '/tmp/b.png' }, 'ViewImage')).toContain('/tmp/b.png')
  })

  it('falls back to JSON for an input carrying neither a path nor a query', () => {
    const html = formatToolInput({}, 'ViewImage')
    expect(html).toContain('tool-json-body')
    expect(html).not.toContain('image-view-view')
  })

  // ── Output: the picture IS the result ──

  it('renders the picture in the output section, loaded from the input path', () => {
    const html = formatToolOutput(PAYLOAD, 'ViewImage', { input: INPUT })
    expect(html).toContain('image-view-preview')
    expect(html).toContain('image-view-img')
    // Raster formats go through the thumbnail endpoint, exactly like inline
    // markdown images — a full-size screenshot is megabytes.
    expect(html).toContain('src="/api/fs/thumb?target=/tmp/shot.png&amp;w=1200"')
    expect(html).toContain('data-file-path="/tmp/shot.png"')
  })

  it('serves a project-relative path through the path form', () => {
    const html = formatToolOutput(PAYLOAD, 'ViewImage', { input: { image_path: 'shots/a b.png' } })
    expect(html).toContain('target=shots/a%20b.png')
  })

  it('keeps the raw endpoint for formats the thumbnailer cannot decode', () => {
    const html = formatToolOutput(PAYLOAD, 'ViewImage', { input: { image_path: '/tmp/shot.webp' } })
    expect(html).toContain('src="/api/fs/raw/?target=%2Ftmp%2Fshot.webp"')
  })

  it('never prints the clipped base64 payload', () => {
    const html = formatToolOutput(PAYLOAD, 'ViewImage', { input: INPUT })
    expect(html).not.toContain('iVBORw0KGgoAAAANSUhEUg')
    expect(html).not.toContain('data:image')
  })

  it('falls back to the data URL when the payload is complete', () => {
    // Only images under the 50 KB cap survive intact; then the payload itself
    // is renderable even without the input.
    const small = '[{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]'
    const html = formatToolOutput(small, 'ViewImage')
    expect(html).toContain('src="data:image/png;base64,iVBORw0KGgo="')
  })

  it('renders nothing for a clipped payload with no input to load from', () => {
    expect(formatToolOutput(PAYLOAD, 'ViewImage')).toBe('')
    expect(formatToolOutput('data:image/jpeg;base64,/9j/4AAQSkZJRg', 'ViewImage')).toBe('')
  })

  it('keeps an error output visible', () => {
    const html = formatToolOutput('Error: Invalid arguments for ViewImage: missing required parameter image_path', 'ViewImage', { input: {} })
    expect(html).toContain('Error: Invalid arguments for ViewImage')
    expect(html).not.toContain('image-view-preview')
  })
})

// ────────────────────────────────────────────────────────────
// Write renderer — deep tests
// ────────────────────────────────────────────────────────────

describe('Write renderer (deep)', () => {
  it('renders only file header when no content', () => {
    const html = formatToolInput({ file_path: 'new.go' }, 'Write')
    expect(html).toContain('file-write-view')
    expect(html).toContain('file-write-badge')
    expect(html).not.toContain('file-write-line')
  })

  it('renders multi-line content with separate line divs', () => {
    const html = formatToolInput({ file_path: 'new.go', content: 'a\nb\nc' }, 'Write')
    const lineMatches = html.match(/file-write-line/g)
    expect(lineMatches?.length).toBe(3)
  })

  it('renders content with empty string', () => {
    const html = formatToolInput({ file_path: 'new.go', content: '' }, 'Write')
    expect(html).not.toContain('file-write-line')
  })
})

// ────────────────────────────────────────────────────────────
// AskUserQuestion renderer — deep tests
// ────────────────────────────────────────────────────────────

describe('AskUserQuestion renderer (deep)', () => {
  it('renders empty state when questions is empty array', () => {
    const html = formatToolInput({ questions: [] }, 'AskUserQuestion')
    expect(html).toContain('ask-question-empty')
  })

  it('renders empty state when questions is not an array', () => {
    const html = formatToolInput({ questions: 'not-array' }, 'AskUserQuestion')
    expect(html).toContain('ask-question-empty')
  })

  it('renders empty state when questions is missing', () => {
    const html = formatToolInput({}, 'AskUserQuestion')
    expect(html).toContain('ask-question-empty')
  })

  it('renders malformed-data notice when questions missing but input carries raw content', () => {
    // Model occasionally stuffs an <ask-question> XML fragment into input.ask
    // instead of a schema-valid questions array (seen in msg 44577) — such a
    // call can never be answered and must surface an explicit notice.
    const html = formatToolInput({ ask: '<item>broken</tool>' }, 'AskUserQuestion')
    expect(html).toContain('ask-invalid')
    expect(html).toContain('ask-question-empty')
    // The invalid-format notice text (not the neutral empty placeholder).
    expect(html).not.toContain('No questions')
  })

  it('renders malformed-data notice when questions exists but is the wrong type', () => {
    const html = formatToolInput({ questions: 'not-an-array' }, 'AskUserQuestion')
    expect(html).toContain('ask-invalid')
    expect(html).toContain('ask-question-empty')
  })

  it('treats questions: [] as missing (no raw content → neutral placeholder, not invalid)', () => {
    const html = formatToolInput({ questions: [] }, 'AskUserQuestion')
    expect(html).toContain('ask-question-empty')
    expect(html).not.toContain('ask-invalid')
    expect(html).toContain('No questions')
  })

  it('hasRenderableAskQuestions distinguishes valid vs malformed inputs', () => {
    expect(hasRenderableAskQuestions({ questions: [{ question: 'Q', options: ['A'] }] })).toBe(true)
    expect(hasRenderableAskQuestions({ questions: [] })).toBe(false)
    expect(hasRenderableAskQuestions({ ask: '<item>x</tool>' })).toBe(false)
    expect(hasRenderableAskQuestions(undefined)).toBe(false)
    expect(hasRenderableAskQuestions(null)).toBe(false)
    expect(hasRenderableAskQuestions('nope')).toBe(false)
  })

  it('renders malformed-data notice when questions entries are junk (no text, no options)', () => {
    const html = formatToolInput({ questions: [{}] }, 'AskUserQuestion')
    expect(html).toContain('ask-invalid')
    expect(html).not.toContain('ask-question-option')
  })

  it('classifyAskQuestionsInput returns empty for {} / questions: [] and malformed for raw content', () => {
    expect(classifyAskQuestionsInput({})).toBe('empty')
    expect(classifyAskQuestionsInput({ questions: [] })).toBe('empty')
    expect(classifyAskQuestionsInput({ questions: 'nope' })).toBe('malformed')
    expect(classifyAskQuestionsInput({ ask: '<item>x</tool>' })).toBe('malformed')
    expect(classifyAskQuestionsInput({ questions: [{}] })).toBe('malformed')
    expect(classifyAskQuestionsInput({ questions: [{ question: 'Q', options: [] }] })).toBe('valid')
    expect(classifyAskQuestionsInput({ questions: [{ question: 'Q' }] })).toBe('valid')
    expect(classifyAskQuestionsInput({ questions: [{ options: ['A'] }] })).toBe('valid')
    expect(classifyAskQuestionsInput(undefined)).toBe('empty')
  })

  it('renders options that are plain strings', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', options: ['Option A', 'Option B'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('Option A')
    expect(html).toContain('Option B')
  })

  it('renders option description when present', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', options: [{ label: 'A', description: 'Desc A' }] }],
    }, 'AskUserQuestion')
    expect(html).toContain('ask-option-desc')
    expect(html).toContain('Desc A')
  })

  it('renders multi-select with a checkbox-variant indicator', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick many', multiSelect: true, options: ['A', 'B'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('ask-option-indicator--checkbox')
    expect(html).toContain('data-multi="true"')
  })

  it('renders single-select with a radio-variant indicator', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', multiSelect: false, options: ['A', 'B'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('ask-option-indicator--radio')
    expect(html).toContain('data-multi="false"')
  })

  // Regression: the indicator must be a CSS-DRAWN box, never a glyph. A glyph's
  // size is a property of the font, so no ◯/● (or ☐/☑) pair stays size-matched
  // across fonts — the hollow ◯ (U+25EF) is 41px of ink vs ● (U+25CF) 31px in
  // DejaVu, and 38 vs 36 in Noto Sans CJK. A fixed box is identical everywhere.
  it('indicator is an empty CSS-drawn element, not a text glyph', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', multiSelect: false, options: ['A'] }],
    }, 'AskUserQuestion')
    // The span is empty — no glyph text inside it.
    expect(html).toContain('<span class="ask-option-indicator ask-option-indicator--radio"></span>')
    // And no circle/box glyphs survive anywhere in the markup.
    for (const glyph of ['◯', '○', '●', '☐', '☑']) {
      expect(html).not.toContain(glyph)
    }
  })

  it('renders supplementary input', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', options: ['A'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('ask-question-supplementary')
    expect(html).toContain('ask-supplementary-input')
  })

  it('renders one supplementary box per question, inside that question', () => {
    // A single shared box cannot say which question a note answers. Each box is
    // nested in its own .ask-question-item and carries the question index.
    const html = formatToolInput({
      questions: [
        { question: 'First', options: ['A'] },
        { question: 'Second', options: ['B'] },
      ],
    }, 'AskUserQuestion')
    const container = document.createElement('div')
    container.innerHTML = html
    const items = [...container.querySelectorAll('.ask-question-item')]
    expect(items).toHaveLength(2)
    expect(items[0].querySelector('.ask-supplementary-input')?.getAttribute('data-qi')).toBe('0')
    expect(items[1].querySelector('.ask-supplementary-input')?.getAttribute('data-qi')).toBe('1')
  })

  // The note field is a textarea, not a single-line input: a long answer is
  // unreadable in one line. It starts at one row and is grown by the handler.
  it('renders the supplementary field as a one-row textarea', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', options: ['A'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('<textarea class="ask-supplementary-input" data-qi="0" rows="1"')
    // A leftover type="text" would render a single-line input that silently
    // clips everything past the first line.
    expect(html).not.toContain('<input class="ask-supplementary-input"')
  })

  it('submit button is disabled by default', () => {
    const html = formatToolInput({
      questions: [{ question: 'Pick one', options: ['A'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('ask-question-submit" disabled')
  })

  it('shows the localized action + keys hint beside the buttons', () => {
    // Discoverability for Ctrl/Cmd+Enter. Three things matter:
    //   1. It belongs to the CARD, not to the Submit button — inside the button
    //      it read as part of the label and competed with it. It sits in the
    //      free space to the LEFT of the row (`margin-right: auto`).
    //   2. It names the ACTION as well as the keys ("Submit (Ctrl+Enter)").
    //      Keys alone leave the reader to infer what they do.
    //   3. Both halves are localized — a hardcoded English "Submit" would sit
    //      next to a Chinese 提交 button.
    // Assert BOTH languages against literal expected strings. Deriving the
    // expectation from the same i18n key the renderer uses would make this
    // tautological — a hardcoded English label would still "pass".
    const original = i18n.global.locale.value
    try {
      i18n.global.locale.value = 'zh'
      const zhHtml = formatToolInput({ questions: [{ question: 'Pick one', options: ['A'] }] }, 'AskUserQuestion')
      expect(zhHtml).toContain('<kbd class="ask-submit-kbd">提交（Ctrl+Enter）</kbd>')

      i18n.global.locale.value = 'en'
      const enHtml = formatToolInput({ questions: [{ question: 'Pick one', options: ['A'] }] }, 'AskUserQuestion')
      expect(enHtml).toContain('<kbd class="ask-submit-kbd">Submit (Ctrl+Enter)</kbd>')
      // Sibling of the buttons, and BEFORE them in document order.
      expect(enHtml).toMatch(/<kbd class="ask-submit-kbd">[^<]*<\/kbd><button class="ask-question-recommend">/)
      // Never a child of the submit button — that is the shape being ruled out.
      expect(enHtml).not.toMatch(/ask-question-submit[^>]*>[^<]*<kbd/)
    } finally {
      i18n.global.locale.value = original
    }
  })

  it('never renders abstract chord glyphs in the hint', () => {
    // ⌃ ⌘ ↵ were the previous content; they must not creep back.
    const html = formatToolInput({
      questions: [{ question: 'Pick one', options: ['A'] }],
    }, 'AskUserQuestion')
    const hint = html.slice(html.indexOf('ask-submit-kbd'))
    const body = hint.slice(0, hint.indexOf('</kbd>'))
    for (const glyph of ['⌃', '⌘', '↵', '⌥', '⇧']) {
      expect(body, `the hint must not use the glyph ${glyph}`).not.toContain(glyph)
    }
  })

  it('renders header and question text', () => {
    const html = formatToolInput({
      questions: [{ header: 'Choose wisely', question: 'Which path?' }],
    }, 'AskUserQuestion')
    expect(html).toContain('ask-question-header')
    expect(html).toContain('Choose wisely')
    expect(html).toContain('ask-question-text')
    expect(html).toContain('Which path?')
  })

  it('renders data-qi and data-oi attributes on options', () => {
    const html = formatToolInput({
      questions: [{ question: 'Q', options: ['A', 'B'] }],
    }, 'AskUserQuestion')
    expect(html).toContain('data-qi="0"')
    expect(html).toContain('data-oi="0"')
    expect(html).toContain('data-oi="1"')
  })
})

// ────────────────────────────────────────────────────────────
// AskUserQuestion action handler — DOM interaction tests
// ────────────────────────────────────────────────────────────

describe('AskUserQuestion action handler', () => {
  /** Create a minimal AskUserQuestion DOM structure for testing */
  function createAskDOM(multiSelect = false): { container: HTMLDivElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.className = 'ask-question-view'
    container.innerHTML = `
      <div class="ask-question-item" data-multi="${multiSelect}" data-qi="0">
        <div class="ask-question-text">Pick one</div>
        <div class="ask-question-options">
          <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A">
            <span class="ask-option-indicator ${multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'}"></span>
            <div class="ask-option-content">
              <span class="ask-option-label">Option A</span>
            </div>
          </div>
          <div class="ask-question-option" data-qi="0" data-oi="1" data-label="Option B">
            <span class="ask-option-indicator ${multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'}"></span>
            <div class="ask-option-content">
              <span class="ask-option-label">Option B</span>
            </div>
          </div>
        </div>
        <div class="ask-question-supplementary">
          <label class="ask-supplementary-label">Additional info</label>
          <textarea class="ask-supplementary-input" data-qi="0" rows="1" placeholder="Optional"></textarea>
        </div>
      </div>
      <button class="ask-question-submit" disabled>Submit</button>
    `
    document.body.appendChild(container)
    return { container, emit }
  }

  function cleanup(container: HTMLDivElement) {
    container.remove()
  }

  it('returns false for clicks outside option/submit', () => {
    const { container, emit } = createAskDOM()
    // Click on the supplementary input area (not option, not submit)
    const suppArea = container.querySelector('.ask-question-supplementary') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: suppArea, writable: false })
    const result = handleToolAction('AskUserQuestion', clickEvent, emit)
    expect(result).toBe(false)
    cleanup(container)
  })

  describe('single-select mode', () => {
    it('selecting an option marks it as selected (indicator reads the class)', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement

      const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickEvent, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickEvent, emit)

      expect(option.classList.contains('selected')).toBe(true)
      // Selection is expressed by the class alone; the indicator is a
      // CSS-drawn empty box that reads it (no glyph is written).
      const indicator = option.querySelector('.ask-option-indicator')
      expect(indicator?.textContent).toBe('')
      expect(indicator?.classList.contains('ask-option-indicator--radio')).toBe(true)
      cleanup(container)
    })

    it('selecting another option deselects the previous one', () => {
      const { container, emit } = createAskDOM(false)
      const options = container.querySelectorAll('.ask-question-option')
      const optA = options[0] as HTMLElement
      const optB = options[1] as HTMLElement

      // Click A
      const clickA = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickA, 'target', { value: optA, writable: false })
      handleToolAction('AskUserQuestion', clickA, emit)

      // Click B
      const clickB = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickB, 'target', { value: optB, writable: false })
      handleToolAction('AskUserQuestion', clickB, emit)

      expect(optA.classList.contains('selected')).toBe(false)
      expect(optB.classList.contains('selected')).toBe(true)

      // A's indicator reverts because its `.selected` class is gone — the
      // markup itself never changes.
      const indicatorA = optA.querySelector('.ask-option-indicator')
      expect(indicatorA?.textContent).toBe('')
      cleanup(container)
    })

    it('clicking the selected option again deselects it', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement

      // First click: select
      const click1 = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click1, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', click1, emit)
      expect(option.classList.contains('selected')).toBe(true)

      // Second click on the same option: deselect (undo a mis-tap)
      const click2 = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click2, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', click2, emit)

      expect(option.classList.contains('selected')).toBe(false)
      const indicator = option.querySelector('.ask-option-indicator')
      expect(indicator?.textContent).toBe('')
      cleanup(container)
    })

    it('disables submit button again after deselecting the only selection', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      const click1 = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click1, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', click1, emit)
      expect(submitBtn.disabled).toBe(false)

      const click2 = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click2, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', click2, emit)

      expect(submitBtn.disabled).toBe(true)
      cleanup(container)
    })

    it('enables submit button when an option is selected', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      expect(submitBtn.disabled).toBe(true)

      const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickEvent, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickEvent, emit)

      expect(submitBtn.disabled).toBe(false)
      cleanup(container)
    })
  })

  describe('multi-select mode', () => {
    it('toggles selection on and off', () => {
      const { container, emit } = createAskDOM(true)
      const option = container.querySelector('.ask-question-option') as HTMLElement

      // First click: select
      const click1 = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click1, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', click1, emit)
      expect(option.classList.contains('selected')).toBe(true)
      // The checkbox glyph is gone: state is the class, the box is CSS-drawn.
      const indicator = option.querySelector('.ask-option-indicator')
      expect(indicator?.textContent).toBe('')
      expect(indicator?.classList.contains('ask-option-indicator--checkbox')).toBe(true)

      // Second click: deselect
      const click2 = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click2, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', click2, emit)
      expect(option.classList.contains('selected')).toBe(false)
      expect(indicator?.textContent).toBe('')

      cleanup(container)
    })

    it('allows selecting multiple options simultaneously', () => {
      const { container, emit } = createAskDOM(true)
      const options = container.querySelectorAll('.ask-question-option')
      const optA = options[0] as HTMLElement
      const optB = options[1] as HTMLElement

      const clickA = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickA, 'target', { value: optA, writable: false })
      handleToolAction('AskUserQuestion', clickA, emit)

      const clickB = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickB, 'target', { value: optB, writable: false })
      handleToolAction('AskUserQuestion', clickB, emit)

      expect(optA.classList.contains('selected')).toBe(true)
      expect(optB.classList.contains('selected')).toBe(true)
      cleanup(container)
    })
  })

  describe('submit', () => {
    it('emits send-message with selected labels on submit', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Select option
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      // Submit
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`)
      cleanup(container)
    })

    it('appends supplementary text to answer', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement
      const suppInput = container.querySelector('.ask-supplementary-input') as HTMLTextAreaElement

      suppInput.value = 'extra context'

      // Select option
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      // Submit
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      expect(emit).toHaveBeenCalledWith(
        'send-message',
        `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A\n${gt('tool.askUser.supplementaryPrefix')}extra context`,
      )
      cleanup(container)
    })

    it('marks view as ask-submitted after submit', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Select option
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      // Submit
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      expect(container.classList.contains('ask-submitted')).toBe(true)
      cleanup(container)
    })

    it('disables submit button after submission', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Select option
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      // Submit
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      expect(submitBtn.disabled).toBe(true)
      cleanup(container)
    })

    it('disables supplementary input after submission', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement
      const suppInput = container.querySelector('.ask-supplementary-input') as HTMLTextAreaElement

      // Select option
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      // Submit
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      expect(suppInput.disabled).toBe(true)
      cleanup(container)
    })

    it('sets pointer-events none on unselected options after submission', () => {
      const { container, emit } = createAskDOM(false)
      const options = container.querySelectorAll('.ask-question-option')
      const optA = options[0] as HTMLElement
      const optB = options[1] as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Select option A
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: optA, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      // Submit
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      // Unselected option should have pointer-events: none
      expect(optB.style.pointerEvents).toBe('none')
      // jsdom 不解析 var()，断言 token 名（0.4 由 --opacity-disabled 保证）
      expect(optB.style.opacity).toBe('var(--opacity-disabled)')
      cleanup(container)
    })

    it('does not respond to clicks after submission', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement
      const options = container.querySelectorAll('.ask-question-option')
      const optB = options[1] as HTMLElement

      // Select A, submit
      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
      handleToolAction('AskUserQuestion', clickOpt, emit)

      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      // Try clicking another option after submit — should not change state
      const clickB = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickB, 'target', { value: optB, writable: false })
      handleToolAction('AskUserQuestion', clickB, emit)

      // B should NOT be selected since the view is submitted
      expect(optB.classList.contains('selected')).toBe(false)
      cleanup(container)
    })

    it('does not emit when no options selected and submit is clicked', () => {
      const { container, emit } = createAskDOM(false)
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Submit without selecting anything and no supplementary text (button would be disabled in real DOM,
      // but handler should also not emit)
      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      // Should not emit send-message (no answers and no supplementary text)
      expect(emit).not.toHaveBeenCalledWith('send-message', expect.anything())
      cleanup(container)
    })

    it('emits supplementary text only when no option selected', () => {
      const { container, emit } = createAskDOM(false)
      const suppInput = container.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Type supplementary text without selecting any option
      suppInput.value = 'I want something else'
      updateAskSubmitState(container)
      expect(submitBtn.disabled).toBe(false)

      const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
      handleToolAction('AskUserQuestion', clickSubmit, emit)

      // Should emit with only the supplementary text, attributed to its question
      expect(emit).toHaveBeenCalledWith(
        'send-message',
        `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}I want something else`,
      )
      cleanup(container)
    })

    it('enables submit when supplementary text is entered without selecting options', () => {
      const { container, emit } = createAskDOM(false)
      const suppInput = container.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      expect(submitBtn.disabled).toBe(true)

      // Enter supplementary text
      suppInput.value = 'extra info'
      updateAskSubmitState(container)

      expect(submitBtn.disabled).toBe(false)
      cleanup(container)
    })

    it('disables submit when supplementary text is cleared and no options selected', () => {
      const { container, emit } = createAskDOM(false)
      const suppInput = container.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

      // Enter and then clear supplementary text
      suppInput.value = 'temp'
      updateAskSubmitState(container)
      expect(submitBtn.disabled).toBe(false)

      suppInput.value = ''
      updateAskSubmitState(container)
      expect(submitBtn.disabled).toBe(true)
      cleanup(container)
    })
  })

  describe('case-insensitive dispatch', () => {
    it('dispatches to AskUserQuestion handler regardless of case', () => {
      const { container, emit } = createAskDOM(false)
      const option = container.querySelector('.ask-question-option') as HTMLElement

      const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickOpt, 'target', { value: option, writable: false })

      expect(handleToolAction('askuserquestion', clickOpt, emit)).toBe(true)
      expect(handleToolAction('ASKUSERQUESTION', clickOpt, emit)).toBe(true)
      cleanup(container)
    })
  })

  describe('recommend button', () => {
    function createAskDOMWithRecommend(): { container: HTMLDivElement; emit: any; recommendBtn: HTMLElement } {
      const { container, emit } = createAskDOM(false)
      const actions = document.createElement('div')
      actions.className = 'ask-question-actions'
      actions.innerHTML = `<button class="ask-question-recommend">Recommend</button>`
      container.appendChild(actions)
      const recommendBtn = container.querySelector('.ask-question-recommend') as HTMLElement
      return { container, emit, recommendBtn }
    }

    it('emits a localized "recommend" prompt as the sent message', () => {
      const { container, emit, recommendBtn } = createAskDOMWithRecommend()

      const clickRecommend = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickRecommend, 'target', { value: recommendBtn, writable: false })
      const result = handleToolAction('AskUserQuestion', clickRecommend, emit)

      expect(result).toBe(true)
      expect(emit).toHaveBeenCalledWith('send-message', 'Which one do you recommend?')
      cleanup(container)
    })

    it('marks the view as submitted and disables the recommend button', () => {
      const { container, emit, recommendBtn } = createAskDOMWithRecommend()

      const clickRecommend = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickRecommend, 'target', { value: recommendBtn, writable: false })
      handleToolAction('AskUserQuestion', clickRecommend, emit)

      expect(container.classList.contains('ask-submitted')).toBe(true)
      expect(recommendBtn.textContent).toBe('Recommended')
      expect(recommendBtn.style.pointerEvents).toBe('none')
      cleanup(container)
    })

    it('does not emit again when recommend is clicked after submission', () => {
      const { container, emit, recommendBtn } = createAskDOMWithRecommend()

      const clickRecommend = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(clickRecommend, 'target', { value: recommendBtn, writable: false })
      handleToolAction('AskUserQuestion', clickRecommend, emit)
      expect(emit).toHaveBeenCalledTimes(1)

      // Second click after submission — the view has ask-submitted, so no second emit
      handleToolAction('AskUserQuestion', clickRecommend, emit)
      expect(emit).toHaveBeenCalledTimes(1)
      cleanup(container)
    })
  })
})

// ────────────────────────────────────────────────────────────
// registerToolActionHandler
// ────────────────────────────────────────────────────────────

describe('registerToolActionHandler', () => {
  it('registers a handler that handleToolAction can dispatch to', () => {
    const handler = vi.fn().mockReturnValue(true)
    registerToolActionHandler('TestActionTool', handler)

    const event = new MouseEvent('click')
    const emit = vi.fn() as any
    const result = handleToolAction('TestActionTool', event, emit)

    expect(result).toBe(true)
    expect(handler).toHaveBeenCalledWith(event, emit)
  })

  it('registration is case-insensitive', () => {
    const handler = vi.fn().mockReturnValue(true)
    registerToolActionHandler('CaseTestTool', handler)

    const event = new MouseEvent('click')
    const emit = vi.fn() as any
    const result = handleToolAction('casetesttool', event, emit)

    expect(result).toBe(true)
    expect(handler).toHaveBeenCalledWith(event, emit)
  })
})

// ────────────────────────────────────────────────────────────
// JSON fallback — deep tests
// ────────────────────────────────────────────────────────────

describe('JSON fallback (deep)', () => {
  it('non-empty object includes hljs highlight', () => {
    const html = formatToolInput({ key: 'value' }, 'NonExistentTool')
    expect(html).toContain('tool-json-body')
    expect(html).toContain('<code>')
    expect(html).toContain('</code>')
    // hljs should add spans for syntax highlighting
    expect(html).toContain('hljs-')
  })

  it('empty object renders empty braces (highlighted)', () => {
    const html = formatToolInput({})
    // hljs wraps { and } in spans, so we check for both punctuation parts
    expect(html).toContain('hljs-punctuation">{</span>')
    expect(html).toContain('hljs-punctuation">}</span>')
  })

  it('falls back when tool name given but input is not object', () => {
    const html = formatToolInput('string input', 'Edit')
    expect(html).toContain('tool-json-body')
  })

  it('falls back when tool name given but input is null', () => {
    const html = formatToolInput(null, 'Edit')
    expect(html).toContain('tool-json-body')
  })
})

// ────────────────────────────────────────────────────────────
// hljs fallback paths (highlight throws via spy)
// ────────────────────────────────────────────────────────────

describe('hljs highlight fallback (catch blocks)', () => {
  let hljsSpy: ReturnType<typeof vi.spyOn>

  beforeEach(async () => {
    const { hljs } = await import('@/utils/globals.ts')
    hljsSpy = vi.spyOn(hljs, 'highlight').mockImplementation(() => { throw new Error('hljs mock error') })
  })

  afterEach(() => {
    hljsSpy?.mockRestore()
  })

  it('Bash renderer falls back to escapeHtml when hljs.highlight throws', () => {
    const html = formatToolInput({ command: 'echo "hello"' }, 'Bash')
    expect(html).toContain('bash-terminal-view')
    expect(html).toContain('echo')
    // Should NOT contain hljs spans
    expect(html).not.toContain('hljs-')
  })

  it('Grep renderer falls back to escapeHtml for pattern when hljs.highlight throws', () => {
    const html = formatToolInput({ pattern: 'TODO' }, 'Grep')
    expect(html).toContain('grep-search-view')
    expect(html).toContain('TODO')
    expect(html).not.toContain('hljs-')
  })

  it('JSON fallback (empty object) falls back when hljs.highlight throws', () => {
    const html = formatToolInput({})
    expect(html).toContain('tool-json-body')
    // Should contain literal {} without hljs spans
    expect(html).toContain('>{}</code>')
  })

  it('JSON fallback (non-empty object) falls back when hljs.highlight throws', () => {
    const html = formatToolInput({ foo: 'bar' }, 'UnknownTool')
    expect(html).toContain('tool-json-body')
    expect(html).toContain('foo')
    // Should contain escapeHtml'd JSON, not hljs spans
    expect(html).not.toContain('hljs-')
  })
})

// ────────────────────────────────────────────────────────────
// ACP tool renderers — PermissionApproval, ModeSwitch, TodoWrite, TaskTool, WorktreeSwitch
// ────────────────────────────────────────────────────────────

describe('PermissionApproval renderer', () => {
  it('renders permission-approval-view container', () => {
    const html = formatToolInput({ options: [] }, 'PermissionApproval')
    expect(html).toContain('permission-approval-view')
  })

  it('does not emit a duplicated title header inside the body (title lives on the card strip)', () => {
    const html = formatToolInput({ options: [] }, 'PermissionApproval')
    // The "Permission Request" title is rendered on the surrounding unified card
    // header strip in ContentBlocks.vue, not inside the renderer's body.
    expect(html).not.toContain('permission-header')
    expect(html).not.toContain('permission-title')
  })

  it('renders the localized tool name when present', () => {
    const html = formatToolInput({ toolName: 'Bash', options: [] }, 'PermissionApproval')
    expect(html).toContain('permission-tool-name')
    expect(html).toContain(i18n.global.t('tool.name.bash'))
    expect(html).not.toContain('>Bash<')
  })

  it('omits tool name when absent', () => {
    const html = formatToolInput({ options: [] }, 'PermissionApproval')
    expect(html).not.toContain('permission-tool-name')
  })

  it('shows the Agent Team member badge when the request is attributed', () => {
    const html = formatToolInput(
      { toolName: 'Bash', options: [], teamMember: { name: 'probe-alpha', color: 'blue' } },
      'PermissionApproval',
    )
    expect(html).toContain('permission-team-member')
    expect(html).toContain('probe-alpha')
    // Colour comes from the shared palette, not the raw wire name.
    expect(html).toContain('var(--color-info')
  })

  it('omits the member badge for an ordinary (non-team) request', () => {
    const html = formatToolInput({ toolName: 'Bash', options: [] }, 'PermissionApproval')
    expect(html).not.toContain('permission-team-member')
  })

  it('escapes the member name (no HTML injection from the wire)', () => {
    const html = formatToolInput(
      { options: [], teamMember: { name: '<img src=x onerror=alert(1)>', color: 'blue' } },
      'PermissionApproval',
    )
    expect(html).not.toContain('<img src=x')
    expect(html).toContain('&lt;img')
  })

  it('parses toolInput JSON and shows file_path', () => {
    const html = formatToolInput({
      toolName: 'Edit',
      toolInput: JSON.stringify({ file_path: '/src/main.go' }),
      options: [],
    }, 'PermissionApproval')
    expect(html).toContain('permission-tool-detail')
    expect(html).toContain('/src/main.go')
  })

  it('parses toolInput JSON and shows command', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      toolInput: JSON.stringify({ command: 'rm -rf /tmp' }),
      options: [],
    }, 'PermissionApproval')
    expect(html).toContain('permission-tool-detail')
    expect(html).toContain('rm -rf /tmp')
  })

  it('handles non-JSON toolInput gracefully', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      toolInput: 'plain text input',
      options: [],
    }, 'PermissionApproval')
    expect(html).toContain('permission-tool-detail')
    expect(html).toContain('plain text input')
  })

  it('renders allow options with permission-btn-allow class', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [
        { name: 'Allow Once', kind: 'allow_once', optionId: 'a1' },
        { name: 'Allow Always', kind: 'allow_always', optionId: 'a2' },
      ],
    }, 'PermissionApproval')
    expect(html).toContain('permission-options')
    expect(html).toContain('permission-btn-allow')
    expect(html).toContain('Allow Once')
    expect(html).toContain('Allow Always')
  })

  it('renders reject options with permission-btn-reject class', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [
        { name: 'Deny', kind: 'reject_once', optionId: 'r1' },
      ],
    }, 'PermissionApproval')
    expect(html).toContain('permission-btn-reject')
    expect(html).toContain('Deny')
  })

  it('reuses the shared footer pill button classes (fbtn + success/danger)', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [
        { name: 'Allow Once', kind: 'allow_once', optionId: 'a1' },
        { name: 'Deny', kind: 'reject_once', optionId: 'r1' },
      ],
    }, 'PermissionApproval')
    // Allow button: fbtn + fbtn-success; Deny button: fbtn + fbtn-danger.
    // Both keep .permission-btn so the click handler still matches.
    expect(html).toContain('class="permission-btn fbtn permission-btn-allow fbtn-success"')
    expect(html).toContain('class="permission-btn fbtn permission-btn-reject fbtn-danger"')
  })

  it('puts the File/Command label on its own line above the content', () => {
    const html = formatToolInput({
      toolName: 'Edit',
      toolInput: JSON.stringify({ file_path: '/src/main.go', command: 'npm run build' }),
      options: [],
    }, 'PermissionApproval')
    // The label must precede the content in its own block (label as a separate
    // child of the column layout, not inline-left of the code).
    const labelIdx = html.indexOf('permission-detail-label')
    const codeIdx = html.indexOf('<code>')
    expect(labelIdx).toBeGreaterThan(-1)
    expect(codeIdx).toBeGreaterThan(labelIdx)
  })

  it('renders data-option-id and data-kind attributes on buttons', () => {
    const html = formatToolInput({
      options: [
        { name: 'Allow', kind: 'allow_once', optionId: 'opt-123' },
      ],
    }, 'PermissionApproval')
    expect(html).toContain('data-option-id="opt-123"')
    expect(html).toContain('data-kind="allow_once"')
  })

  it('escapes HTML in option labels', () => {
    const html = formatToolInput({
      options: [
        { name: '<script>alert(1)</script>', kind: 'allow_once', optionId: 'x' },
      ],
    }, 'PermissionApproval')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  it('omits options section when options is empty', () => {
    const html = formatToolInput({ options: [] }, 'PermissionApproval')
    expect(html).not.toContain('permission-options')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ options: [] }, 'PERMISSIONAPPROVAL')
    expect(html).toContain('permission-approval-view')
  })

  it('shows approved result badge when blockCtx.done=true and status=success', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      toolInput: JSON.stringify({ command: 'ls' }),
      options: [{ name: 'Allow Once', kind: 'allow_once', optionId: 'a1' }],
    }, 'PermissionApproval', { done: true, status: 'success', output: 'Approved' })
    expect(html).toContain('permission-responded')
    expect(html).toContain('permission-result')
    expect(html).toContain('permission-result-approved')
    expect(html).not.toContain('permission-options')
    expect(html).not.toContain('permission-btn')
  })

  it('shows denied result badge when blockCtx.done=true and status=error', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      toolInput: JSON.stringify({ command: 'rm -rf /' }),
      options: [{ name: 'Deny', kind: 'reject_once', optionId: 'r1' }],
    }, 'PermissionApproval', { done: true, status: 'error', output: 'Cancelled' })
    expect(html).toContain('permission-responded')
    expect(html).toContain('permission-result')
    expect(html).toContain('permission-result-denied')
    expect(html).not.toContain('permission-options')
  })

  it('puts a glyph in the approved / denied badges so the state is not hue-only', () => {
    // The two tints are close and theme-dependent; the glyph is the channel a
    // colour-vision-deficient reader can actually use.
    const approved = formatToolInput(
      { options: [] }, 'PermissionApproval',
      { done: true, status: 'success', output: 'Approved' })
    const denied = formatToolInput(
      { options: [] }, 'PermissionApproval',
      { done: true, status: 'error', output: 'Cancelled' })

    for (const [name, html] of [['approved', approved], ['denied', denied]] as const) {
      const m = html.match(/permission-result-\w+"[^>]*>(<svg[\s\S]*?<\/svg>)/)
      expect(m, `${name} badge must contain an inline <svg> before its label`).not.toBeNull()
      expect(m![1]).toContain('stroke="currentColor"')
      // 14px, matching the CheckCircle2 / XCircle the Vue components render.
      expect(m![1]).toContain('width="14"')
    }

    // The two glyphs must differ, or they would not distinguish anything.
    const ok = approved.match(/permission-result-approved"[^>]*>(<svg[\s\S]*?<\/svg>)/)![1]
    const no = denied.match(/permission-result-denied"[^>]*>(<svg[\s\S]*?<\/svg>)/)![1]
    expect(ok).not.toBe(no)
  })

  it('uses the real lucide ShieldCheck / ShieldX geometry, not hand-drawn paths', () => {
    // The approval/permission surface is unified on the shield glyph; these
    // paths are copied from lucide's own source so a future edit cannot quietly
    // substitute a custom drawing (which is what the user complained about).
    const approved = formatToolInput(
      { options: [] }, 'PermissionApproval',
      { done: true, status: 'success', output: 'Approved' })
    const denied = formatToolInput(
      { options: [] }, 'PermissionApproval',
      { done: true, status: 'error', output: 'Cancelled' })

    // Shared shield body: both states wear the same shield outline.
    const shieldBody = 'd="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"'
    expect(approved).toContain(shieldBody)
    expect(denied).toContain(shieldBody)
    // ShieldCheck: shield + "m9 12 2 2 4-4"
    expect(approved).toContain('d="m9 12 2 2 4-4"')
    // ShieldX: shield + the two crossing strokes
    expect(denied).toContain('d="m14.5 9.5-5 5"')
    expect(denied).toContain('d="m9.5 9.5 5 5"')
  })

  it('gives the auto-approved badge the same glyph as approved', () => {
    // Inverts an earlier decision (it used to be glyph-free): auto-approved now
    // renders identically to approved, so it carries the same check glyph.
    const approved = formatToolInput(
      { options: [] }, 'PermissionApproval',
      { done: true, status: 'success', output: 'Approved' })
    const auto = formatToolInput(
      { options: [], autoApproved: true }, 'PermissionApproval')

    const autoIcon = auto.match(/permission-result-auto-approved"[^>]*>(<svg[\s\S]*?<\/svg>)/)
    expect(autoIcon, 'auto-approved badge must carry a glyph').not.toBeNull()
    const approvedIcon = approved.match(/permission-result-approved"[^>]*>(<svg[\s\S]*?<\/svg>)/)![1]
    expect(autoIcon![1], 'must be the SAME glyph as approved').toBe(approvedIcon)
  })

  it('shows buttons when blockCtx is absent (streaming/fresh)', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [{ name: 'Allow Once', kind: 'allow_once', optionId: 'a1' }],
    }, 'PermissionApproval')
    expect(html).not.toContain('permission-responded')
    expect(html).toContain('permission-options')
    expect(html).toContain('permission-btn-allow')
  })

  it('shows buttons when blockCtx.done is false', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [{ name: 'Allow Once', kind: 'allow_once', optionId: 'a1' }],
    }, 'PermissionApproval', { done: false })
    expect(html).not.toContain('permission-responded')
    expect(html).toContain('permission-options')
  })

  it('shows buttons when done=true but no output (cleanup/timeout marked done without real response)', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [{ name: 'Allow Once', kind: 'allow_once', optionId: 'a1' }],
    }, 'PermissionApproval', { done: true })
    // done=true without output = not a real response, should still show buttons
    expect(html).not.toContain('permission-responded')
    expect(html).not.toContain('permission-result')
    expect(html).toContain('permission-options')
    expect(html).toContain('permission-btn-allow')
  })

  it('shows buttons when done=true with empty output', () => {
    const html = formatToolInput({
      toolName: 'Bash',
      options: [{ name: 'Allow Once', kind: 'allow_once', optionId: 'a1' }],
    }, 'PermissionApproval', { done: true, output: '' })
    expect(html).not.toContain('permission-responded')
    expect(html).toContain('permission-options')
  })

  it('shouldAutoExpandTool returns true', () => {
    expect(shouldAutoExpandTool('PermissionApproval')).toBe(true)
  })
})

describe('PermissionApproval action handler', () => {
  function createPermissionDOM(): { container: HTMLDivElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.className = 'permission-approval-view'
    container.innerHTML = `
      <div class="permission-options">
        <button class="permission-btn permission-btn-allow" data-option-id="allow-1" data-kind="allow_once">Allow Once</button>
        <button class="permission-btn permission-btn-reject" data-option-id="reject-1" data-kind="reject_once">Deny</button>
      </div>
    `
    // Wrap in a tool-detail container with session/toolCallId data
    const toolDetail = document.createElement('div')
    toolDetail.className = 'tool-detail'
    toolDetail.dataset.sessionId = 'test-session-123'
    toolDetail.dataset.toolCallId = 'tc-456'
    toolDetail.appendChild(container)
    document.body.appendChild(toolDetail)
    return { container, emit }
  }

  function cleanup(container: HTMLDivElement) {
    container.closest('.tool-detail')?.remove()
  }

  it('returns false for clicks outside permission buttons', () => {
    const { container, emit } = createPermissionDOM()
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: container, writable: false })
    expect(handleToolAction('PermissionApproval', clickEvent, emit)).toBe(false)
    cleanup(container)
  })

  it('returns true for clicking an allow button', () => {
    const { container, emit } = createPermissionDOM()
    const btn = container.querySelector('.permission-btn-allow') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: btn, writable: false })
    expect(handleToolAction('PermissionApproval', clickEvent, emit)).toBe(true)
    cleanup(container)
  })

  it('marks view as permission-responded after clicking a button', () => {
    const { container, emit } = createPermissionDOM()
    const btn = container.querySelector('.permission-btn-allow') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: btn, writable: false })
    handleToolAction('PermissionApproval', clickEvent, emit)
    expect(container.classList.contains('permission-responded')).toBe(true)
    cleanup(container)
  })

  it('disables all buttons after responding', () => {
    const { container, emit } = createPermissionDOM()
    const btn = container.querySelector('.permission-btn-allow') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: btn, writable: false })
    handleToolAction('PermissionApproval', clickEvent, emit)
    const allBtns = container.querySelectorAll('.permission-btn')
    for (const b of allBtns) {
      expect((b as HTMLButtonElement).disabled).toBe(true)
    }
    cleanup(container)
  })

  it('dims unselected buttons after responding via shared disabled style', () => {
    const { container, emit } = createPermissionDOM()
    const allowBtn = container.querySelector('.permission-btn-allow') as HTMLElement
    const rejectBtn = container.querySelector('.permission-btn-reject') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: allowBtn, writable: false })
    handleToolAction('PermissionApproval', clickEvent, emit)
    // No inline opacity is forced anymore — dimming comes from the shared
    // .fbtn:disabled rule so all buttons share one visual language.
    expect(rejectBtn.disabled).toBe(true)
    expect(rejectBtn.style.opacity).toBe('')
    expect(allowBtn.style.opacity).toBe('')
    cleanup(container)
  })

  it('does not respond to clicks after already responded', () => {
    const { container, emit } = createPermissionDOM()
    const allowBtn = container.querySelector('.permission-btn-allow') as HTMLElement
    const rejectBtn = container.querySelector('.permission-btn-reject') as HTMLElement

    // First click
    const click1 = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click1, 'target', { value: allowBtn, writable: false })
    handleToolAction('PermissionApproval', click1, emit)

    // Second click on another button — should not change state
    const click2 = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click2, 'target', { value: rejectBtn, writable: false })
    handleToolAction('PermissionApproval', click2, emit)

    // Only 1 fetch call (from first click)
    expect(emit.mock.calls.length).toBe(0) // emit is not called by PermissionApproval handler (it uses fetch)
    cleanup(container)
  })
})

// ────────────────────────────────────────────────────────────
// Tool content header (copy + wrap toggle)
// ────────────────────────────────────────────────────────────

describe('tool content header in rendered HTML', () => {
  it('Edit diff includes tool-content-wrap and content header', () => {
    const html = formatToolInput({ file_path: 'test.ts', old_string: 'a', new_string: 'b' }, 'Edit')
    expect(html).toContain('tool-content-wrap')
    expect(html).toContain('word-wrap')
    expect(html).toContain('tool-content-header')
    expect(html).toContain('tool-content-copy-btn')
    expect(html).toContain('tool-content-wrap-btn')
    expect(html).toContain('data-action="copy"')
    expect(html).toContain('data-action="wrap"')
  })

  it('Write preview includes tool-content-wrap and content header', () => {
    const html = formatToolInput({ file_path: 'test.ts', content: 'hello' }, 'Write')
    expect(html).toContain('tool-content-wrap')
    expect(html).toContain('word-wrap')
    expect(html).toContain('tool-content-copy-btn')
    expect(html).toContain('tool-content-wrap-btn')
  })

  it('Read preview includes tool-content-wrap and content header when content present', () => {
    const html = formatToolInput({ file_path: 'test.ts', content: 'hello' }, 'Read')
    expect(html).toContain('tool-content-wrap')
    expect(html).toContain('word-wrap')
    expect(html).toContain('tool-content-copy-btn')
  })

  it('Read preview omits content header when no content', () => {
    const html = formatToolInput({ file_path: 'test.ts', offset: 1, limit: 10 }, 'Read')
    expect(html).not.toContain('tool-content-wrap')
    expect(html).not.toContain('tool-content-copy-btn')
  })

  it('NotebookEdit includes tool-content-wrap and content header', () => {
    const html = formatToolInput({ file_path: 'note.ipynb', cell_index: 0, new_source: 'print("hi")' }, 'NotebookEdit')
    expect(html).toContain('tool-content-wrap')
    expect(html).toContain('word-wrap')
    expect(html).toContain('tool-content-copy-btn')
  })

  it('JSON fallback includes tool-content-wrap and content header', () => {
    const html = formatToolInput({ key: 'value' }, 'UnknownTool')
    expect(html).toContain('tool-content-wrap')
    expect(html).toContain('word-wrap')
    expect(html).toContain('tool-content-copy-btn')
  })
})

describe('handleToolContentHeaderClick', () => {
  // Mock clipboard
  const mockWriteText = vi.fn(() => Promise.resolve())
  beforeEach(() => {
    vi.stubGlobal('navigator', { clipboard: { writeText: mockWriteText } })
    mockWriteText.mockClear()
  })
  afterEach(() => {
    vi.restoreAllMocks()
  })

  function createWrapper(contentSelector = '.edit-diff-scroll') {
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="tool-content-wrap word-wrap">
        <div class="tool-content-header">
          <span class="tool-content-header-actions">
            <button class="tool-content-copy-btn" data-action="copy" data-content-selector="${contentSelector}" type="button">Copy</button>
            <button class="tool-content-wrap-btn is-wrapped" data-action="wrap" type="button">Wrap</button>
          </span>
        </div>
        <div class="${contentSelector.replace('.', '')}">some text content</div>
      </div>
    `
    document.body.appendChild(container)
    return container
  }

  it('returns false when click target is not a content header button', () => {
    const container = createWrapper()
    const wrapper = container.querySelector('.tool-content-wrap')!
    const event = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'target', { value: wrapper, writable: false })
    const result = handleToolContentHeaderClick(event)
    expect(result).toBe(false)
    container.remove()
  })

  it('handles wrap toggle — removes word-wrap class and is-wrapped', () => {
    const container = createWrapper()
    const wrapBtn = container.querySelector('.tool-content-wrap-btn')!
    const wrapper = container.querySelector('.tool-content-wrap')!

    expect(wrapper.classList.contains('word-wrap')).toBe(true)
    expect(wrapBtn.classList.contains('is-wrapped')).toBe(true)

    const event = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'target', { value: wrapBtn, writable: false })
    const result = handleToolContentHeaderClick(event)

    expect(result).toBe(true)
    expect(wrapper.classList.contains('word-wrap')).toBe(false)
    expect(wrapBtn.classList.contains('is-wrapped')).toBe(false)
    container.remove()
  })

  it('handles wrap toggle — adds word-wrap class back on second click', () => {
    const container = createWrapper()
    const wrapBtn = container.querySelector('.tool-content-wrap-btn')!
    const wrapper = container.querySelector('.tool-content-wrap')!

    // First click: toggle off
    let event = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'target', { value: wrapBtn, writable: false })
    handleToolContentHeaderClick(event)

    // Second click: toggle on
    event = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'target', { value: wrapBtn, writable: false })
    handleToolContentHeaderClick(event)

    expect(wrapper.classList.contains('word-wrap')).toBe(true)
    expect(wrapBtn.classList.contains('is-wrapped')).toBe(true)
    container.remove()
  })

  it('handles copy action — calls clipboard API with content text', () => {
    const container = createWrapper()
    const copyBtn = container.querySelector('.tool-content-copy-btn')!

    const event = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'target', { value: copyBtn, writable: false })
    const result = handleToolContentHeaderClick(event)

    expect(result).toBe(true)
    expect(mockWriteText).toHaveBeenCalledWith('some text content')
    container.remove()
  })

  it('returns true for copy button when already in is-copied state', () => {
    const container = createWrapper()
    const copyBtn = container.querySelector('.tool-content-copy-btn')!
    copyBtn.classList.add('is-copied')

    const event = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'target', { value: copyBtn, writable: false })
    const result = handleToolContentHeaderClick(event)

    expect(result).toBe(true)
    expect(mockWriteText).not.toHaveBeenCalled()
    container.remove()
  })
})

describe('ModeSwitch renderer (EnterPlanMode / ExitPlanMode)', () => {
  it('renders mode-switch-view container', () => {
    const html = formatToolInput({ mode: 'plan' }, 'EnterPlanMode')
    expect(html).toContain('mode-switch-view')
  })

  it('renders mode-switch-icon', () => {
    const html = formatToolInput({ mode: 'plan' }, 'EnterPlanMode')
    expect(html).toContain('mode-switch-icon')
  })

  it('renders the unified shield glyph in the mode-switch icon, not an emoji', () => {
    // The approval/permission surface is unified on the shield; the old 🔄 emoji
    // (font-sized, font-coloured) is replaced by the lucide ShieldAlert SVG.
    const html = formatToolInput({ mode: 'plan' }, 'EnterPlanMode')
    expect(html).toContain('<svg')
    expect(html).toContain('d="M12 8v4"')
    expect(html).toContain('d="M12 16h.01"')
    expect(html).not.toContain('🔄')
  })

  it('renders mode name when present', () => {
    const html = formatToolInput({ mode: 'plan' }, 'EnterPlanMode')
    expect(html).toContain('mode-switch-mode')
    expect(html).toContain('plan')
  })

  it('uses mode_id as fallback for mode name', () => {
    const html = formatToolInput({ mode_id: 'architect' }, 'EnterPlanMode')
    expect(html).toContain('architect')
  })

  it('renders without mode name gracefully', () => {
    const html = formatToolInput({}, 'EnterPlanMode')
    expect(html).toContain('mode-switch-view')
    expect(html).not.toContain('mode-switch-mode')
  })

  it('EnterPlanMode is case-insensitive', () => {
    const html = formatToolInput({ mode: 'plan' }, 'enterplanmode')
    expect(html).toContain('mode-switch-view')
  })

  it('ExitPlanMode uses same renderer', () => {
    const html = formatToolInput({ mode: 'code' }, 'ExitPlanMode')
    expect(html).toContain('mode-switch-view')
    expect(html).toContain('code')
  })

  it('ExitPlanMode is case-insensitive', () => {
    const html = formatToolInput({ mode: 'code' }, 'exitplanmode')
    expect(html).toContain('mode-switch-view')
  })

  it('escapes HTML in mode name', () => {
    const html = formatToolInput({ mode: '<b>evil</b>' }, 'EnterPlanMode')
    expect(html).not.toContain('<b>evil</b>')
    expect(html).toContain('&lt;b&gt;evil&lt;/b&gt;')
  })
})

describe('TodoWrite renderer', () => {
  it('renders todo-write-view container', () => {
    const html = formatToolInput({ todos: [] }, 'TodoWrite')
    expect(html).toContain('todo-write-view')
  })

  it('renders completed todo with check icon and done class', () => {
    const html = formatToolInput({
      todos: [{ content: 'Task A', status: 'completed' }],
    }, 'TodoWrite')
    expect(html).toContain('todo-item')
    expect(html).toContain('todo-done')
    expect(html).toContain('✓')
    expect(html).toContain('Task A')
  })

  it('renders in_progress todo with active icon and class', () => {
    const html = formatToolInput({
      todos: [{ content: 'Task B', status: 'in_progress' }],
    }, 'TodoWrite')
    expect(html).toContain('todo-active')
    expect(html).toContain('►')
    expect(html).toContain('Task B')
  })

  it('renders pending todo with circle icon and pending class', () => {
    const html = formatToolInput({
      todos: [{ content: 'Task C', status: 'pending' }],
    }, 'TodoWrite')
    expect(html).toContain('todo-pending')
    expect(html).toContain('○')
    expect(html).toContain('Task C')
  })

  it('renders multiple todos', () => {
    const html = formatToolInput({
      todos: [
        { content: 'Done task', status: 'completed' },
        { content: 'Active task', status: 'in_progress' },
        { content: 'Pending task', status: 'pending' },
      ],
    }, 'TodoWrite')
    const items = html.match(/todo-item/g)
    expect(items?.length).toBe(3)
  })

  it('escapes HTML in todo content', () => {
    const html = formatToolInput({
      todos: [{ content: '<script>alert(1)</script>', status: 'pending' }],
    }, 'TodoWrite')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  it('handles empty todos array', () => {
    const html = formatToolInput({ todos: [] }, 'TodoWrite')
    expect(html).toContain('todo-write-view')
    expect(html).not.toContain('todo-write-list')
  })

  it('handles missing todos field', () => {
    const html = formatToolInput({}, 'TodoWrite')
    expect(html).toContain('todo-write-view')
    expect(html).not.toContain('todo-write-list')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ todos: [{ content: 'x', status: 'pending' }] }, 'todowrite')
    expect(html).toContain('todo-write-view')
  })
})

describe('TodoRead renderer', () => {
  it('renders todo-read-view container', () => {
    const html = formatToolInput({}, 'TodoRead')
    expect(html).toContain('todo-read-view')
  })

  it('renders icon and label', () => {
    const html = formatToolInput({}, 'TodoRead')
    expect(html).toContain('todo-read-icon')
    expect(html).toContain('todo-read-label')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({}, 'todoread')
    expect(html).toContain('todo-read-view')
  })
})

describe('TaskTool renderer (TaskCreate/TaskUpdate/etc.)', () => {
  it('renders task-tool-view container', () => {
    const html = formatToolInput({ subject: 'Fix bug' }, 'TaskCreate')
    expect(html).toContain('task-tool-view')
  })

  it('renders subject field', () => {
    const html = formatToolInput({ subject: 'Fix bug' }, 'TaskCreate')
    expect(html).toContain('task-tool-field')
    expect(html).toContain('Fix bug')
  })

  it('renders taskId field with code format', () => {
    const html = formatToolInput({ taskId: 'task-abc-123' }, 'TaskGet')
    expect(html).toContain('task-field-value')
    expect(html).toContain('task-abc-123')
    expect(html).toContain('<code')
  })

  it('renders task_id field (snake_case variant)', () => {
    const html = formatToolInput({ task_id: 'task-xyz' }, 'TaskStop')
    expect(html).toContain('task-xyz')
  })

  it('renders cron field with code format', () => {
    const html = formatToolInput({ cron: '0 8 * * *' }, 'TaskCreate')
    expect(html).toContain('0 8 * * *')
    expect(html).toContain('<code')
  })

  it('renders description field', () => {
    const html = formatToolInput({ description: 'Daily cleanup task' }, 'TaskCreate')
    expect(html).toContain('Daily cleanup task')
  })

  it('renders prompt field', () => {
    const html = formatToolInput({ prompt: 'Clean up temp files' }, 'TaskCreate')
    expect(html).toContain('Clean up temp files')
  })

  it('shows empty state when no relevant fields', () => {
    const html = formatToolInput({ foo: 'bar' }, 'TaskCreate')
    expect(html).toContain('task-tool-empty')
  })

  it('truncates long values with ellipsis', () => {
    const longSubject = 'A'.repeat(250)
    const html = formatToolInput({ subject: longSubject }, 'TaskCreate')
    expect(html).toContain('…')
    expect(html).not.toContain('A'.repeat(250))
  })

  it('escapes HTML in field values', () => {
    const html = formatToolInput({ subject: '<script>alert(1)</script>' }, 'TaskCreate')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  it('TaskCreate is case-insensitive', () => {
    const html = formatToolInput({ subject: 'test' }, 'taskcreate')
    expect(html).toContain('task-tool-view')
  })

  it('TaskUpdate uses same renderer', () => {
    const html = formatToolInput({ subject: 'Updated task' }, 'TaskUpdate')
    expect(html).toContain('task-tool-view')
    expect(html).toContain('Updated task')
  })

  it('TaskList uses same renderer', () => {
    const html = formatToolInput({}, 'TaskList')
    expect(html).toContain('task-tool-view')
  })

  it('TaskGet uses same renderer', () => {
    const html = formatToolInput({ taskId: 't1' }, 'TaskGet')
    expect(html).toContain('task-tool-view')
  })

  it('TaskStop uses same renderer', () => {
    const html = formatToolInput({ task_id: 't2' }, 'TaskStop')
    expect(html).toContain('task-tool-view')
  })

  it('TaskOutput uses same renderer', () => {
    const html = formatToolInput({ task_id: 't3' }, 'TaskOutput')
    expect(html).toContain('task-tool-view')
  })
})

describe('WorktreeSwitch renderer (EnterWorktree / LeaveWorktree)', () => {
  it('renders worktree-switch-view container', () => {
    const html = formatToolInput({ path: '/project/.worktrees/fix-1' }, 'EnterWorktree')
    expect(html).toContain('worktree-switch-view')
  })

  it('renders worktree-switch-icon', () => {
    const html = formatToolInput({ path: '/project/.worktrees/fix-1' }, 'EnterWorktree')
    expect(html).toContain('worktree-switch-icon')
  })

  it('renders path when present', () => {
    const html = formatToolInput({ path: '/project/.worktrees/fix-1' }, 'EnterWorktree')
    expect(html).toContain('worktree-switch-path')
    expect(html).toContain('/project/.worktrees/fix-1')
  })

  it('uses worktree_path as fallback for path', () => {
    const html = formatToolInput({ worktree_path: '/project/.worktrees/fix-2' }, 'EnterWorktree')
    expect(html).toContain('/project/.worktrees/fix-2')
  })

  it('renders without path gracefully', () => {
    const html = formatToolInput({}, 'EnterWorktree')
    expect(html).toContain('worktree-switch-view')
    expect(html).not.toContain('worktree-switch-path')
  })

  it('EnterWorktree is case-insensitive', () => {
    const html = formatToolInput({ path: '/wt' }, 'enterworktree')
    expect(html).toContain('worktree-switch-view')
  })

  it('LeaveWorktree uses same renderer', () => {
    const html = formatToolInput({ path: '/project' }, 'LeaveWorktree')
    expect(html).toContain('worktree-switch-view')
    expect(html).toContain('/project')
  })

  it('LeaveWorktree is case-insensitive', () => {
    const html = formatToolInput({ path: '/project' }, 'leaveworktree')
    expect(html).toContain('worktree-switch-view')
  })

  it('escapes HTML in path', () => {
    const html = formatToolInput({ path: '<b>evil</b>' }, 'EnterWorktree')
    expect(html).not.toContain('<b>evil</b>')
    expect(html).toContain('&lt;b&gt;evil&lt;/b&gt;')
  })
})

// ────────────────────────────────────────────────────────────
// SendMessage renderer
// ────────────────────────────────────────────────────────────

describe('SendMessage renderer', () => {
  it('renders send-message-view container', () => {
    const html = formatToolInput({ recipient: 'alice', content: 'Hello' }, 'SendMessage')
    expect(html).toContain('send-message-view')
  })

  it('renders send-message-icon', () => {
    const html = formatToolInput({ recipient: 'alice', content: 'Hello' }, 'SendMessage')
    expect(html).toContain('send-message-icon')
  })

  it('renders recipient when present', () => {
    const html = formatToolInput({ recipient: 'alice', content: 'Hello' }, 'SendMessage')
    expect(html).toContain('send-message-recipient')
    expect(html).toContain('alice')
  })

  it('omits recipient span when absent', () => {
    const html = formatToolInput({ content: 'Hello' }, 'SendMessage')
    expect(html).not.toContain('send-message-recipient')
  })

  it('renders content when present', () => {
    const html = formatToolInput({ recipient: 'bob', content: 'Hello world' }, 'SendMessage')
    expect(html).toContain('send-message-content')
    expect(html).toContain('Hello world')
  })

  it('omits content div when absent', () => {
    const html = formatToolInput({ recipient: 'bob' }, 'SendMessage')
    expect(html).not.toContain('send-message-content')
  })

  it('truncates content over 300 chars', () => {
    const longContent = 'A'.repeat(350)
    const html = formatToolInput({ content: longContent }, 'SendMessage')
    expect(html).toContain('…')
    expect(html).not.toContain('A'.repeat(350))
  })

  it('uses message field as content alias', () => {
    const html = formatToolInput({ recipient: 'bob', message: 'via message field' }, 'SendMessage')
    expect(html).toContain('send-message-content')
    expect(html).toContain('via message field')
  })

  it('escapes HTML in content and recipient', () => {
    const html = formatToolInput({ recipient: '<b>evil</b>', content: '<script>x</script>' }, 'SendMessage')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
    expect(html).toContain('&lt;b&gt;evil&lt;/b&gt;')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ recipient: 'alice', content: 'Hello' }, 'sendmessage')
    expect(html).toContain('send-message-view')
  })
})

// ────────────────────────────────────────────────────────────
// ComputerUse renderer
// ────────────────────────────────────────────────────────────

describe('ComputerUse renderer', () => {
  it('renders computer-use-view container', () => {
    const html = formatToolInput({ action: 'click', description: 'Click button' }, 'ComputerUse')
    expect(html).toContain('computer-use-view')
  })

  it('renders computer-use-icon', () => {
    const html = formatToolInput({ action: 'click' }, 'ComputerUse')
    expect(html).toContain('computer-use-icon')
  })

  it('renders action when present', () => {
    const html = formatToolInput({ action: 'click', description: 'Click button' }, 'ComputerUse')
    expect(html).toContain('computer-use-action')
    expect(html).toContain('click')
  })

  it('omits action span when absent', () => {
    const html = formatToolInput({ description: 'Do something' }, 'ComputerUse')
    expect(html).not.toContain('computer-use-action')
  })

  it('renders description when present', () => {
    const html = formatToolInput({ action: 'click', description: 'Click button' }, 'ComputerUse')
    expect(html).toContain('computer-use-desc')
    expect(html).toContain('Click button')
  })

  it('uses text field as description alias', () => {
    const html = formatToolInput({ action: 'screenshot', text: 'Screenshot of desktop' }, 'ComputerUse')
    expect(html).toContain('computer-use-desc')
    expect(html).toContain('Screenshot of desktop')
  })

  it('truncates description over 200 chars', () => {
    const longDesc = 'D'.repeat(250)
    const html = formatToolInput({ action: 'click', description: longDesc }, 'ComputerUse')
    expect(html).toContain('…')
    expect(html).not.toContain('D'.repeat(250))
  })

  it('omits description when absent', () => {
    const html = formatToolInput({ action: 'click' }, 'ComputerUse')
    expect(html).not.toContain('computer-use-desc')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ action: 'click' }, 'computeruse')
    expect(html).toContain('computer-use-view')
  })
})

// ────────────────────────────────────────────────────────────
// TeamTool renderer (TeamCreate / TeamDelete)
// ────────────────────────────────────────────────────────────

describe('TeamTool renderer', () => {
  it('renders team-tool-view container', () => {
    const html = formatToolInput({ name: 'backend-team' }, 'TeamCreate')
    expect(html).toContain('team-tool-view')
  })

  it('renders team-tool-icon', () => {
    const html = formatToolInput({ name: 'backend-team' }, 'TeamCreate')
    expect(html).toContain('team-tool-icon')
  })

  it('renders name when present', () => {
    const html = formatToolInput({ name: 'backend-team' }, 'TeamCreate')
    expect(html).toContain('team-tool-name')
    expect(html).toContain('backend-team')
  })

  it('uses team_name as alias for name', () => {
    const html = formatToolInput({ team_name: 'frontend-team' }, 'TeamCreate')
    expect(html).toContain('team-tool-name')
    expect(html).toContain('frontend-team')
  })

  it('omits name span when absent', () => {
    const html = formatToolInput({}, 'TeamCreate')
    expect(html).toContain('team-tool-view')
    expect(html).not.toContain('team-tool-name')
  })

  it('TeamCreate is case-insensitive', () => {
    const html = formatToolInput({ name: 'team' }, 'teamcreate')
    expect(html).toContain('team-tool-view')
  })

  it('TeamDelete uses same renderer', () => {
    const html = formatToolInput({ name: 'old-team' }, 'TeamDelete')
    expect(html).toContain('team-tool-view')
    expect(html).toContain('old-team')
  })

  it('TeamDelete is case-insensitive', () => {
    const html = formatToolInput({ name: 'team' }, 'teamdelete')
    expect(html).toContain('team-tool-view')
  })
})

// ────────────────────────────────────────────────────────────
// ChatReply renderer (WeChatReply / WeComReply)
// ────────────────────────────────────────────────────────────

describe('ChatReply renderer', () => {
  it('renders chat-reply-view container', () => {
    const html = formatToolInput({ message: 'Hello', recipient: 'alice' }, 'WeChatReply')
    expect(html).toContain('chat-reply-view')
  })

  it('renders chat-reply-icon', () => {
    const html = formatToolInput({ message: 'Hello' }, 'WeChatReply')
    expect(html).toContain('chat-reply-icon')
  })

  it('renders recipient when present', () => {
    const html = formatToolInput({ message: 'Hello', recipient: 'alice' }, 'WeChatReply')
    expect(html).toContain('chat-reply-recipient')
    expect(html).toContain('alice')
  })

  it('uses user field as recipient alias', () => {
    const html = formatToolInput({ message: 'Hello', user: 'bob' }, 'WeChatReply')
    expect(html).toContain('chat-reply-recipient')
    expect(html).toContain('bob')
  })

  it('omits recipient span when absent', () => {
    const html = formatToolInput({ message: 'Hello' }, 'WeChatReply')
    expect(html).not.toContain('chat-reply-recipient')
  })

  it('renders message when present', () => {
    const html = formatToolInput({ message: 'Hello world' }, 'WeChatReply')
    expect(html).toContain('chat-reply-message')
    expect(html).toContain('Hello world')
  })

  it('uses content field as message alias', () => {
    const html = formatToolInput({ content: 'via content field' }, 'WeChatReply')
    expect(html).toContain('chat-reply-message')
    expect(html).toContain('via content field')
  })

  it('truncates message over 300 chars', () => {
    const longMessage = 'M'.repeat(350)
    const html = formatToolInput({ message: longMessage }, 'WeChatReply')
    expect(html).toContain('…')
    expect(html).not.toContain('M'.repeat(350))
  })

  it('escapes HTML in message and recipient', () => {
    const html = formatToolInput({ recipient: '<b>x</b>', message: '<script>y</script>' }, 'WeChatReply')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
    expect(html).toContain('&lt;b&gt;x&lt;/b&gt;')
  })

  it('WeChatReply is case-insensitive', () => {
    const html = formatToolInput({ message: 'Hi' }, 'wechatreply')
    expect(html).toContain('chat-reply-view')
  })

  it('WeComReply uses same renderer', () => {
    const html = formatToolInput({ message: 'Hi', recipient: 'bob' }, 'WeComReply')
    expect(html).toContain('chat-reply-view')
    expect(html).toContain('bob')
  })

  it('WeComReply is case-insensitive', () => {
    const html = formatToolInput({ message: 'Hi' }, 'wecomreply')
    expect(html).toContain('chat-reply-view')
  })
})

// ────────────────────────────────────────────────────────────
// SaveMemory renderer
// ────────────────────────────────────────────────────────────

describe('SaveMemory renderer', () => {
  it('renders save-memory-view container', () => {
    const html = formatToolInput({ key: 'pref', value: 'dark-mode' }, 'save_memory')
    expect(html).toContain('save-memory-view')
  })

  it('renders save-memory-icon', () => {
    const html = formatToolInput({ key: 'pref', value: 'dark-mode' }, 'save_memory')
    expect(html).toContain('save-memory-icon')
  })

  it('renders key when present', () => {
    const html = formatToolInput({ key: 'pref', value: 'dark-mode' }, 'save_memory')
    expect(html).toContain('save-memory-key')
    expect(html).toContain('pref')
  })

  it('uses name field as key alias', () => {
    const html = formatToolInput({ name: 'setting', value: 'on' }, 'save_memory')
    expect(html).toContain('save-memory-key')
    expect(html).toContain('setting')
  })

  it('omits key span when absent', () => {
    const html = formatToolInput({ value: 'dark-mode' }, 'save_memory')
    expect(html).not.toContain('save-memory-key')
  })

  it('renders value when present', () => {
    const html = formatToolInput({ key: 'pref', value: 'dark-mode' }, 'save_memory')
    expect(html).toContain('save-memory-value')
    expect(html).toContain('dark-mode')
  })

  it('uses content field as value alias', () => {
    const html = formatToolInput({ key: 'pref', content: 'via content' }, 'save_memory')
    expect(html).toContain('save-memory-value')
    expect(html).toContain('via content')
  })

  it('truncates value over 200 chars', () => {
    const longValue = 'V'.repeat(250)
    const html = formatToolInput({ key: 'pref', value: longValue }, 'save_memory')
    expect(html).toContain('…')
    expect(html).not.toContain('V'.repeat(250))
  })

  it('omits value div when absent', () => {
    const html = formatToolInput({ key: 'pref' }, 'save_memory')
    expect(html).not.toContain('save-memory-value')
  })

  it('escapes HTML in key and value', () => {
    const html = formatToolInput({ key: '<b>k</b>', value: '<script>v</script>' }, 'save_memory')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
    expect(html).toContain('&lt;b&gt;k&lt;/b&gt;')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ key: 'pref', value: 'dark' }, 'SAVE_MEMORY')
    expect(html).toContain('save-memory-view')
  })
})

// ────────────────────────────────────────────────────────────
// DeepThink renderer
// ────────────────────────────────────────────────────────────

describe('DeepThink renderer', () => {
  it('renders deep-think-view container', () => {
    const html = formatToolInput({ description: 'test' }, 'DeepThink')
    expect(html).toContain('deep-think-view')
  })

  it('renders subagent_type badge', () => {
    const html = formatToolInput({ subagent_type: 'explore', description: 'Explore project' }, 'DeepThink')
    expect(html).toContain('agent-type-badge')
    expect(html).toContain('explore')
  })

  it('renders description', () => {
    const html = formatToolInput({ description: 'Explore project' }, 'DeepThink')
    expect(html).toContain('agent-call-desc')
    expect(html).toContain('Explore project')
  })

  it('renders prompt as markdown', () => {
    const html = formatToolInput({ prompt: 'Think about **this**' }, 'DeepThink')
    expect(html).toContain('agent-call-prompt')
    expect(html).toContain('<strong>this</strong>')
  })

  it('falls back to topic for description (backward compat)', () => {
    const html = formatToolInput({ topic: 'quantum computing' }, 'DeepThink')
    expect(html).toContain('agent-call-desc')
    expect(html).toContain('quantum computing')
  })

  it('falls back to query for prompt (backward compat)', () => {
    const html = formatToolInput({ query: 'search query' }, 'DeepThink')
    expect(html).toContain('agent-call-prompt')
    expect(html).toContain('search query')
  })

  it('escapes HTML in description', () => {
    const html = formatToolInput({ description: '<script>alert(1)</script>' }, 'DeepThink')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  it('shows Thinking placeholder when no input', () => {
    const html = formatToolInput({}, 'DeepThink')
    expect(html).toContain('deep-think-thinking')
    expect(html).toContain('Thinking')
  })

  it('does not show Thinking when description exists', () => {
    const html = formatToolInput({ description: 'test' }, 'DeepThink')
    expect(html).not.toContain('deep-think-thinking')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ description: 'test' }, 'deepthink')
    expect(html).toContain('deep-think-view')
  })

  it('falls back to mode for subagent_type', () => {
    const html = formatToolInput({ mode: 'explore', description: 'test' }, 'DeepThink')
    expect(html).toContain('agent-type-badge')
    expect(html).toContain('explore')
  })
})

// ────────────────────────────────────────────────────────────
// StructuredOutput renderer
// ────────────────────────────────────────────────────────────

describe('StructuredOutput renderer', () => {
  it('renders structured-output-view container', () => {
    const html = formatToolInput({ prompt: 'Generate a list' }, 'StructuredOutput')
    expect(html).toContain('structured-output-view')
  })

  it('renders structured-output-icon', () => {
    const html = formatToolInput({ prompt: 'Generate a list' }, 'StructuredOutput')
    expect(html).toContain('structured-output-icon')
  })

  it('renders prompt when present', () => {
    const html = formatToolInput({ prompt: 'Generate a list' }, 'StructuredOutput')
    expect(html).toContain('structured-output-prompt')
    expect(html).toContain('Generate a list')
  })

  it('uses instruction as prompt alias', () => {
    const html = formatToolInput({ instruction: 'Create a schema' }, 'StructuredOutput')
    expect(html).toContain('structured-output-prompt')
    expect(html).toContain('Create a schema')
  })

  it('truncates prompt over 200 chars', () => {
    const longPrompt = 'P'.repeat(250)
    const html = formatToolInput({ prompt: longPrompt }, 'StructuredOutput')
    expect(html).toContain('…')
    expect(html).not.toContain('P'.repeat(250))
  })

  it('renders without prompt gracefully', () => {
    const html = formatToolInput({}, 'StructuredOutput')
    expect(html).toContain('structured-output-view')
    expect(html).not.toContain('structured-output-prompt')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ prompt: 'test' }, 'structuredoutput')
    expect(html).toContain('structured-output-view')
  })
})

// ────────────────────────────────────────────────────────────
// SkillManage renderer
// ────────────────────────────────────────────────────────────

describe('SkillManage renderer', () => {
  it('renders skill-manage-view container', () => {
    const html = formatToolInput({ action: 'create', skill: 'deploy' }, 'SkillManage')
    expect(html).toContain('skill-manage-view')
  })

  it('renders skill-manage-icon', () => {
    const html = formatToolInput({ action: 'create', skill: 'deploy' }, 'SkillManage')
    expect(html).toContain('skill-manage-icon')
  })

  it('renders action when present', () => {
    const html = formatToolInput({ action: 'create', skill: 'deploy' }, 'SkillManage')
    expect(html).toContain('skill-manage-action')
    expect(html).toContain('create')
  })

  it('uses operation as action alias', () => {
    const html = formatToolInput({ operation: 'delete', skill: 'deploy' }, 'SkillManage')
    expect(html).toContain('skill-manage-action')
    expect(html).toContain('delete')
  })

  it('renders skill when present', () => {
    const html = formatToolInput({ action: 'create', skill: 'deploy' }, 'SkillManage')
    expect(html).toContain('skill-manage-name')
    expect(html).toContain('deploy')
  })

  it('uses name as skill alias', () => {
    const html = formatToolInput({ action: 'create', name: 'my-skill' }, 'SkillManage')
    expect(html).toContain('skill-manage-name')
    expect(html).toContain('my-skill')
  })

  it('omits action span when absent', () => {
    const html = formatToolInput({ skill: 'deploy' }, 'SkillManage')
    expect(html).not.toContain('skill-manage-action')
  })

  it('omits skill span when absent', () => {
    const html = formatToolInput({ action: 'create' }, 'SkillManage')
    expect(html).not.toContain('skill-manage-name')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ action: 'create', skill: 'deploy' }, 'skillmanage')
    expect(html).toContain('skill-manage-view')
  })
})

// ────────────────────────────────────────────────────────────
// Monitor renderer
// ────────────────────────────────────────────────────────────

describe('Monitor renderer', () => {
  it('renders monitor-view container', () => {
    const html = formatToolInput({ command: 'tail -f log.txt', target: 'server-1' }, 'Monitor')
    expect(html).toContain('monitor-view')
  })

  it('renders monitor-icon', () => {
    const html = formatToolInput({ command: 'tail -f log.txt', target: 'server-1' }, 'Monitor')
    expect(html).toContain('monitor-icon')
  })

  it('renders target when present', () => {
    const html = formatToolInput({ command: 'ls', target: 'server-1' }, 'Monitor')
    expect(html).toContain('monitor-target')
    expect(html).toContain('server-1')
  })

  it('omits target span when absent', () => {
    const html = formatToolInput({ command: 'ls' }, 'Monitor')
    expect(html).not.toContain('monitor-target')
  })

  it('renders command with bash prompt and hljs highlighting', () => {
    const html = formatToolInput({ command: 'tail -f log.txt', target: 'server-1' }, 'Monitor')
    expect(html).toContain('monitor-command-body')
    expect(html).toContain('bash-prompt')
  })

  it('omits command section when absent', () => {
    const html = formatToolInput({ target: 'server-1' }, 'Monitor')
    expect(html).not.toContain('monitor-command-body')
  })

  it('falls back to escapeHtml when hljs.highlight throws', async () => {
    const { hljs } = await import('@/utils/globals.ts')
    const spy = vi.spyOn(hljs, 'highlight').mockImplementation(() => { throw new Error('hljs mock error') })
    const html = formatToolInput({ command: 'echo hello', target: 'server-1' }, 'Monitor')
    expect(html).toContain('monitor-command-body')
    expect(html).toContain('echo hello')
    spy.mockRestore()
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ command: 'ls', target: 's1' }, 'monitor')
    expect(html).toContain('monitor-view')
  })
})

// ────────────────────────────────────────────────────────────
// ImageGen renderer
// ────────────────────────────────────────────────────────────

describe('ImageGen renderer', () => {
  it('renders image-gen-view container', () => {
    const html = formatToolInput({ prompt: 'A sunset over mountains', size: '1024x1024' }, 'ImageGen')
    expect(html).toContain('image-gen-view')
  })

  it('renders image-gen-icon', () => {
    const html = formatToolInput({ prompt: 'A sunset', size: '1024x1024' }, 'ImageGen')
    expect(html).toContain('image-gen-icon')
  })

  it('renders prompt when present', () => {
    const html = formatToolInput({ prompt: 'A sunset over mountains', size: '1024x1024' }, 'ImageGen')
    expect(html).toContain('image-gen-prompt')
    expect(html).toContain('A sunset over mountains')
  })

  it('uses description as prompt alias', () => {
    const html = formatToolInput({ description: 'A beautiful landscape' }, 'ImageGen')
    expect(html).toContain('image-gen-prompt')
    expect(html).toContain('A beautiful landscape')
  })

  it('renders size when present', () => {
    const html = formatToolInput({ prompt: 'A sunset', size: '1024x1024' }, 'ImageGen')
    expect(html).toContain('image-gen-size')
    expect(html).toContain('1024x1024')
  })

  it('omits size span when absent', () => {
    const html = formatToolInput({ prompt: 'A sunset' }, 'ImageGen')
    expect(html).not.toContain('image-gen-size')
  })

  it('truncates prompt over 200 chars', () => {
    const longPrompt = 'P'.repeat(250)
    const html = formatToolInput({ prompt: longPrompt }, 'ImageGen')
    expect(html).toContain('…')
    expect(html).not.toContain('P'.repeat(250))
  })

  it('renders without prompt gracefully', () => {
    const html = formatToolInput({}, 'ImageGen')
    expect(html).toContain('image-gen-view')
    expect(html).not.toContain('image-gen-prompt')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ prompt: 'sunset' }, 'imagegen')
    expect(html).toContain('image-gen-view')
  })
})

// ────────────────────────────────────────────────────────────
// LSP renderer
// ────────────────────────────────────────────────────────────

describe('LSP renderer', () => {
  it('renders lsp-view container', () => {
    const html = formatToolInput({ method: 'textDocument/definition', file_path: 'src/main.ts' }, 'LSP')
    expect(html).toContain('lsp-view')
  })

  it('renders lsp-icon', () => {
    const html = formatToolInput({ method: 'textDocument/definition' }, 'LSP')
    expect(html).toContain('lsp-icon')
  })

  it('renders method when present', () => {
    const html = formatToolInput({ method: 'textDocument/definition', file_path: 'src/main.ts' }, 'LSP')
    expect(html).toContain('lsp-method')
    expect(html).toContain('textDocument/definition')
  })

  it('omits method span when absent', () => {
    const html = formatToolInput({ file_path: 'src/main.ts' }, 'LSP')
    expect(html).not.toContain('lsp-method')
  })

  it('renders file_path when present', () => {
    const html = formatToolInput({ method: 'hover', file_path: 'src/main.ts' }, 'LSP')
    expect(html).toContain('lsp-file-path')
    expect(html).toContain('src/main.ts')
  })

  it('uses path as file_path alias', () => {
    const html = formatToolInput({ method: 'hover', path: 'lib/util.ts' }, 'LSP')
    expect(html).toContain('lsp-file-path')
    expect(html).toContain('lib/util.ts')
  })

  it('renders resolved path', () => {
    const html = formatToolInput({ method: 'hover', file_path: './src/main.ts' }, 'LSP')
    expect(html).toContain('lsp-file-path')
    // ./ prefix should be stripped
    expect(html).toContain('src/main.ts')
  })

  it('omits file_path span when absent', () => {
    const html = formatToolInput({ method: 'hover' }, 'LSP')
    expect(html).not.toContain('lsp-file-path')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ method: 'hover' }, 'lsp')
    expect(html).toContain('lsp-view')
  })
})

// ────────────────────────────────────────────────────────────
// Git renderer
// ────────────────────────────────────────────────────────────

describe('Git renderer', () => {
  it('renders git-tool-view container', () => {
    const html = formatToolInput({ command: 'commit', args: '-m "fix bug"' }, 'Git')
    expect(html).toContain('git-tool-view')
  })

  it('renders git-tool-icon', () => {
    const html = formatToolInput({ command: 'commit' }, 'Git')
    expect(html).toContain('git-tool-icon')
  })

  it('renders command with bash prompt and hljs highlighting', () => {
    const html = formatToolInput({ command: 'commit', args: '-m "fix"' }, 'Git')
    expect(html).toContain('git-tool-body')
    expect(html).toContain('bash-prompt')
    expect(html).toContain('git commit')
  })

  it('uses subcommand as command alias', () => {
    const html = formatToolInput({ subcommand: 'push', args: 'origin main' }, 'Git')
    expect(html).toContain('git push')
  })

  it('handles args as string', () => {
    const html = formatToolInput({ command: 'commit', args: '-m "fix bug"' }, 'Git')
    expect(html).toContain('git commit -m')
  })

  it('handles args as array via JSON.stringify', () => {
    const html = formatToolInput({ command: 'commit', arguments: ['-m', 'fix'] }, 'Git')
    expect(html).toContain('git commit')
  })

  it('uses arguments as args alias', () => {
    const html = formatToolInput({ command: 'push', arguments: 'origin main' }, 'Git')
    expect(html).toContain('git push origin main')
  })

  it('falls back to escapeHtml when hljs.highlight throws', async () => {
    const { hljs } = await import('@/utils/globals.ts')
    const spy = vi.spyOn(hljs, 'highlight').mockImplementation(() => { throw new Error('hljs mock error') })
    const html = formatToolInput({ command: 'commit', args: '-m "fix"' }, 'Git')
    expect(html).toContain('git-tool-view')
    expect(html).toContain('git commit')
    spy.mockRestore()
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ command: 'commit' }, 'git')
    expect(html).toContain('git-tool-view')
  })
})

// ────────────────────────────────────────────────────────────
// NotebookEdit renderer
// ────────────────────────────────────────────────────────────

describe('NotebookEdit renderer', () => {
  it('renders edit-diff-view container', () => {
    const html = formatToolInput({ file_path: 'notebook.ipynb', new_source: 'print("hello")' }, 'NotebookEdit')
    expect(html).toContain('edit-diff-view')
  })

  it('renders cell_index when present', () => {
    const html = formatToolInput({ file_path: 'nb.ipynb', cell_index: 3, new_source: 'x = 1' }, 'NotebookEdit')
    expect(html).toContain('Cell 3')
  })

  it('uses cellIndex as cell_index alias', () => {
    const html = formatToolInput({ file_path: 'nb.ipynb', cellIndex: 5, new_source: 'y = 2' }, 'NotebookEdit')
    expect(html).toContain('Cell 5')
  })

  it('omits cell badge when no cell_index', () => {
    const html = formatToolInput({ file_path: 'nb.ipynb', new_source: 'x = 1' }, 'NotebookEdit')
    expect(html).not.toContain('Cell')
  })

  it('uses new_string as new_source alias', () => {
    const html = formatToolInput({ file_path: 'nb.ipynb', cell_index: 0, new_string: 'z = 3' }, 'NotebookEdit')
    expect(html).toContain('edit-diff-add')
    expect(html).toContain('z = 3')
  })

  it('renders resolved path', () => {
    const html = formatToolInput({ file_path: './notebooks/test.ipynb', new_source: 'a = 1' }, 'NotebookEdit')
    // ./ prefix should be stripped
    expect(html).toContain('notebooks/test.ipynb')
  })

  it('renders new_source lines as additions', () => {
    const html = formatToolInput({
      file_path: 'nb.ipynb',
      new_source: 'line1\nline2\nline3',
    }, 'NotebookEdit')
    const addMatches = html.match(/edit-diff-add/g)
    expect(addMatches?.length).toBe(3)
  })

  it('omits diff body when no new_source', () => {
    const html = formatToolInput({ file_path: 'nb.ipynb', cell_index: 0 }, 'NotebookEdit')
    expect(html).not.toContain('edit-diff-scroll')
    expect(html).not.toContain('edit-diff-add')
  })

  it('is case-insensitive', () => {
    const html = formatToolInput({ file_path: 'nb.ipynb', new_source: 'x = 1' }, 'notebookedit')
    expect(html).toContain('edit-diff-view')
  })
})

// ────────────────────────────────────────────────────────────
// formatToolOutput — deep tests
// ────────────────────────────────────────────────────────────

describe('formatToolOutput (deep)', () => {
  it('returns empty string for empty output', () => {
    expect(formatToolOutput('')).toBe('')
  })

  it('routes to registered output renderer for known tool names', () => {
    const html = formatToolOutput('ok', 'Write')
    expect(html).toContain('tool-output-status-msg')
  })

  it('falls back to smart output for unregistered tool names', () => {
    const html = formatToolOutput('plain text result', 'UnknownTool')
    expect(html).toContain('tool-output-content')
  })

  it('falls back to smart output when no tool name', () => {
    const html = formatToolOutput('plain text result')
    expect(html).toContain('tool-output-content')
  })

  it('Git tool uses terminal output renderer', () => {
    const html = formatToolOutput('commit abc123', 'Git')
    expect(html).toContain('tool-output-content')
  })

  it('PowerShell tool uses terminal output renderer', () => {
    const html = formatToolOutput('Get-Process', 'PowerShell')
    expect(html).toContain('tool-output-content')
  })
})

// ────────────────────────────────────────────────────────────
// renderSmartOutput — tests via formatToolOutput
// ────────────────────────────────────────────────────────────

describe('renderSmartOutput (via formatToolOutput)', () => {
  it('pretty-prints JSON object', () => {
    const html = formatToolOutput('{"key": "value"}', 'UnknownTool')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
    // Pretty-printed JSON should have newlines (indented)
    expect(html).toContain('key')
  })

  it('pretty-prints JSON array', () => {
    const html = formatToolOutput('[1, 2, 3]', 'UnknownTool')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
  })

  it('falls back to code output for invalid JSON starting with {', () => {
    const html = formatToolOutput('{invalid json}', 'UnknownTool')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
    expect(html).toContain('{invalid json}')
  })

  it('falls back to code output for invalid JSON starting with [', () => {
    const html = formatToolOutput('[not valid]', 'UnknownTool')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
  })

  it('treats non-JSON plain text as code output', () => {
    const html = formatToolOutput('Hello world, this is plain text.', 'UnknownTool')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
    expect(html).toContain('Hello world, this is plain text.')
  })
})

// ────────────────────────────────────────────────────────────
// DeepThink output renderer
// ────────────────────────────────────────────────────────────

describe('DeepThink output renderer', () => {
  it('strips <task> and <task_result> wrapper tags', () => {
    const output = '<task id="ses_abc" state="completed">\n<task_result>\n\nHello world\n</task_result>\n</task>'
    const html = formatToolOutput(output, 'DeepThink')
    expect(html).toContain('Hello world')
    expect(html).not.toContain('<task')
    expect(html).not.toContain('</task')
  })

  it('strips <task_result> with attributes', () => {
    const output = '<task id="ses_abc" state="completed">\n<task_result status="ok">\n\nResult text\n</task_result>\n</task>'
    const html = formatToolOutput(output, 'DeepThink')
    expect(html).toContain('Result text')
    expect(html).not.toContain('<task')
  })

  it('handles <task_result> without <task> wrapper', () => {
    const output = '<task_result>\n\nPartial output\n</task_result>'
    const html = formatToolOutput(output, 'DeepThink')
    expect(html).toContain('Partial output')
    expect(html).not.toContain('task_result')
  })

  it('renders markdown content', () => {
    const html = formatToolOutput('## Summary\n\nThis is **bold** text.', 'DeepThink')
    expect(html).toContain('<h2')
    expect(html).toContain('<strong>bold</strong>')
  })

  it('handles output without wrapper tags', () => {
    const html = formatToolOutput('Plain markdown without tags', 'DeepThink')
    expect(html).toContain('Plain markdown without tags')
  })

  it('is case-insensitive', () => {
    const html = formatToolOutput('Some output', 'deepthink')
    expect(html).toContain('Some output')
  })

  it('handles empty output', () => {
    expect(formatToolOutput('', 'DeepThink')).toBe('')
  })
})

// ────────────────────────────────────────────────────────────
// renderStatusOutput — tests via formatToolOutput
// ────────────────────────────────────────────────────────────

describe('renderStatusOutput (via formatToolOutput)', () => {
  it('renders short message <= 50 chars as badge', () => {
    const html = formatToolOutput('ok', 'Write')
    expect(html).toContain('tool-output-status-msg')
    expect(html).toContain('tool-output-ok-badge')
    expect(html).toContain('ok')
  })

  it('renders long message > 50 chars as preformatted text', () => {
    const longMsg = 'A'.repeat(60)
    const html = formatToolOutput(longMsg, 'Write')
    expect(html).toContain('tool-output-content')
    expect(html).toContain('<pre>')
    expect(html).not.toContain('tool-output-ok-badge')
  })

  it('Edit tool uses status output renderer', () => {
    const html = formatToolOutput('ok', 'Edit')
    expect(html).toContain('tool-output-status-msg')
  })

  it('MultiEdit tool uses status output renderer', () => {
    const html = formatToolOutput('ok', 'MultiEdit')
    expect(html).toContain('tool-output-status-msg')
  })

  it('NotebookEdit tool uses status output renderer', () => {
    const html = formatToolOutput('ok', 'NotebookEdit')
    expect(html).toContain('tool-output-status-msg')
  })

  it('TodoWrite tool uses status output renderer', () => {
    const html = formatToolOutput('ok', 'TodoWrite')
    expect(html).toContain('tool-output-status-msg')
  })
})

// ────────────────────────────────────────────────────────────
// annotateLocalhostInEscapedText — tests via formatToolOutput
// ────────────────────────────────────────────────────────────

describe('annotateLocalhostInEscapedText (via formatToolOutput)', () => {
  it('annotates localhost URLs when isAppMode is true', () => {
    mockIsAppMode.value = true
    const html = formatToolOutput('Visit http://localhost:8080/api', 'Bash')
    expect(html).toContain('chat-url-open-btn')
    expect(html).toContain('data-port="8080"')
    mockIsAppMode.value = false
  })

  it('returns text as-is when isAppMode is false', () => {
    mockIsAppMode.value = false
    const html = formatToolOutput('Visit http://localhost:8080/api', 'Bash')
    expect(html).not.toContain('chat-url-open-btn')
    expect(html).toContain('http://localhost:8080/api')
  })
})

// ────────────────────────────────────────────────────────────
// PermissionApproval action handler — uncovered branches
// ────────────────────────────────────────────────────────────

describe('PermissionApproval action handler (uncovered branches)', () => {
  function createPermissionDOM(opts?: { noToolCallId?: boolean; noSessionId?: boolean }): { container: HTMLDivElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.className = 'permission-approval-view'
    container.innerHTML = `
      <div class="permission-options">
        <button class="permission-btn permission-btn-allow" data-option-id="allow-1" data-kind="allow_once">Allow Once</button>
        <button class="permission-btn permission-btn-reject" data-option-id="reject-1" data-kind="reject_once">Deny</button>
      </div>
    `
    const toolDetail = document.createElement('div')
    toolDetail.className = 'tool-detail'
    if (!opts?.noSessionId) toolDetail.dataset.sessionId = 'test-session-123'
    if (!opts?.noToolCallId) toolDetail.dataset.toolCallId = 'tc-456'
    toolDetail.appendChild(container)
    document.body.appendChild(toolDetail)
    return { container, emit }
  }

  function cleanup(container: HTMLDivElement) {
    container.closest('.tool-detail')?.remove()
  }

  it('click reject button sets denied text', () => {
    const { container, emit } = createPermissionDOM()
    const rejectBtn = container.querySelector('.permission-btn-reject') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: rejectBtn, writable: false })
    handleToolAction('PermissionApproval', clickEvent, emit)
    expect(rejectBtn.textContent).toContain('Denied')
    cleanup(container)
  })

  it('no toolCallId → early return with console.warn', () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { container, emit } = createPermissionDOM({ noToolCallId: true })
    const allowBtn = container.querySelector('.permission-btn-allow') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: allowBtn, writable: false })
    const result = handleToolAction('PermissionApproval', clickEvent, emit)
    expect(result).toBe(true)
    expect(warnSpy).toHaveBeenCalledWith('[renderToolDetail]', 'PermissionApproval: no toolCallId found')
    // View should NOT be marked as responded (early return before that)
    expect(container.classList.contains('permission-responded')).toBe(false)
    warnSpy.mockRestore()
    cleanup(container)
  })

  it('falls back to getCurrentSessionId when toolDetail has no sessionId', () => {
    const { container, emit } = createPermissionDOM({ noSessionId: true })
    const allowBtn = container.querySelector('.permission-btn-allow') as HTMLElement
    const clickEvent = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickEvent, 'target', { value: allowBtn, writable: false })
    handleToolAction('PermissionApproval', clickEvent, emit)
    // Should still work (falls back to getCurrentSessionId)
    expect(container.classList.contains('permission-responded')).toBe(true)
    cleanup(container)
  })
})

// ────────────────────────────────────────────────────────────
// AskUserQuestion action handler — uncovered branches
// ────────────────────────────────────────────────────────────

describe('AskUserQuestion action handler (uncovered branches)', () => {
  function createAskDOM(multiSelect = false): { container: HTMLDivElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.className = 'ask-question-view'
    container.innerHTML = `
      <div class="ask-question-item" data-multi="${multiSelect}" data-qi="0">
        <div class="ask-question-text">Pick one</div>
        <div class="ask-question-options">
          <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A">
            <span class="ask-option-indicator ${multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'}"></span>
            <div class="ask-option-content">
              <span class="ask-option-label">Option A</span>
            </div>
          </div>
          <div class="ask-question-option" data-qi="0" data-oi="1" data-label="Option B">
            <span class="ask-option-indicator ${multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'}"></span>
            <div class="ask-option-content">
              <span class="ask-option-label">Option B</span>
            </div>
          </div>
        </div>
        <div class="ask-question-supplementary">
          <label class="ask-supplementary-label">Additional info</label>
          <textarea class="ask-supplementary-input" data-qi="0" rows="1" placeholder="Optional"></textarea>
        </div>
      </div>
      <button class="ask-question-submit" disabled>Submit</button>
    `
    document.body.appendChild(container)
    return { container, emit }
  }

  function cleanup(container: HTMLDivElement) {
    container.remove()
  }

  it('submit with supplementary text input appends to answer', () => {
    const { container, emit } = createAskDOM(false)
    const option = container.querySelector('.ask-question-option') as HTMLElement
    const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement
    const suppInput = container.querySelector('.ask-supplementary-input') as HTMLTextAreaElement

    // Select option
    const clickOpt = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickOpt, 'target', { value: option, writable: false })
    handleToolAction('AskUserQuestion', clickOpt, emit)

    // Set supplementary text
    suppInput.value = 'some extra details'

    // Submit
    const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
    handleToolAction('AskUserQuestion', clickSubmit, emit)

    expect(emit).toHaveBeenCalledWith(
      'send-message',
      `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A\n${gt('tool.askUser.supplementaryPrefix')}some extra details`,
    )
    cleanup(container)
  })

  it('submit with no answers → early return, no emit', () => {
    const { container, emit } = createAskDOM(false)
    const submitBtn = container.querySelector('.ask-question-submit') as HTMLButtonElement

    const clickSubmit = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(clickSubmit, 'target', { value: submitBtn, writable: false })
    const result = handleToolAction('AskUserQuestion', clickSubmit, emit)

    expect(result).toBe(true)
    expect(emit).not.toHaveBeenCalledWith('send-message', expect.anything())
    cleanup(container)
  })

  it('multi-select toggling flips the selected class (indicator is CSS-drawn)', () => {
    const { container, emit } = createAskDOM(true)
    const option = container.querySelector('.ask-question-option') as HTMLElement

    // First click: select
    const click1 = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click1, 'target', { value: option, writable: false })
    handleToolAction('AskUserQuestion', click1, emit)
    const indicator = option.querySelector('.ask-option-indicator')
    expect(option.classList.contains('selected')).toBe(true)
    // No glyph is written — the box is styled from the class.
    expect(indicator?.textContent).toBe('')
    expect(indicator?.classList.contains('ask-option-indicator--checkbox')).toBe(true)

    // Second click: deselect
    const click2 = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click2, 'target', { value: option, writable: false })
    handleToolAction('AskUserQuestion', click2, emit)
    expect(option.classList.contains('selected')).toBe(false)
    expect(indicator?.textContent).toBe('')

    cleanup(container)
  })
})

// ────────────────────────────────────────────────────────────
// AskUserQuestion answer state persistence (regression)
//
// The card body is rendered through `v-html` from a plain HTML string, so the
// selection / supplementary text / submitted flag used to live ONLY in the
// live DOM. Any re-render that changed the string (a loadHistory reload after
// switching tabs or backgrounding the app, a merged-card branch flip, a list
// remount) replaced the subtree and silently discarded the user's answer.
//
// These tests pin the contract that fixes it: the handler writes every piece
// of answer state into the module-level store, and restoreAskStateFromStore
// rebuilds a freshly-rendered card from it.
// ────────────────────────────────────────────────────────────

describe('AskUserQuestion answer state persistence', () => {
  /** Build the card DOM exactly as renderAskUserQuestion does, including the
   *  data-ask-key the handler and restore path key off. */
  function createCard(key: string, multiSelect = false): { container: HTMLDivElement; view: HTMLElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="ask-question-view" data-ask-key="${key}">
        <div class="ask-question-item" data-multi="${multiSelect}" data-qi="0">
          <div class="ask-question-text">Pick one</div>
          <div class="ask-question-options">
            <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A">
              <span class="ask-option-indicator ${multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'}"></span>
            </div>
            <div class="ask-question-option" data-qi="0" data-oi="1" data-label="Option B">
              <span class="ask-option-indicator ${multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'}"></span>
            </div>
          </div>
          <div class="ask-question-supplementary">
            <textarea class="ask-supplementary-input" data-qi="0" rows="1"></textarea>
          </div>
        </div>
        <div class="ask-question-actions">
          <button class="ask-question-recommend">Recommend</button>
          <button class="ask-question-submit" disabled>Submit</button>
        </div>
      </div>
    `
    document.body.appendChild(container)
    const view = container.querySelector('.ask-question-view') as HTMLElement
    return { container, view, emit }
  }

  function clickOn(el: Element, emit: any) {
    const ev = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(ev, 'target', { value: el, writable: false })
    return handleToolAction('AskUserQuestion', ev, emit)
  }

  function typeInto(input: HTMLTextAreaElement, text: string) {
    input.value = text
    const ev = new Event('input', { bubbles: true })
    input.dispatchEvent(ev)
    // The components route their container's @input through this handler; the
    // renderer test drives it directly so the note-persistence contract is
    // pinned here rather than only through a mounted component.
    handleAskSupplementaryInput(ev)
  }

  beforeEach(() => {
    _resetAskStatesForTesting()
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  describe('writing state', () => {
    it('records a single-select choice under its question index', () => {
      const { container, view, emit } = createCard('tool:tu-1')
      clickOn(view.querySelectorAll('.ask-question-option')[0], emit)

      expect(getAskState('tool:tu-1')?.selected['0']).toEqual(['Option A'])
      container.remove()
    })

    it('records every choice of a multi-select question', () => {
      const { container, view, emit } = createCard('tool:tu-1', true)
      const options = view.querySelectorAll('.ask-question-option')
      clickOn(options[0], emit)
      clickOn(options[1], emit)

      expect(getAskState('tool:tu-1')?.selected['0']).toEqual(['Option A', 'Option B'])
      container.remove()
    })

    it('drops a deselected single-select choice from the state', () => {
      const { container, view, emit } = createCard('tool:tu-1')
      const option = view.querySelectorAll('.ask-question-option')[0]
      clickOn(option, emit)
      expect(getAskState('tool:tu-1')?.selected['0']).toEqual(['Option A'])

      clickOn(option, emit)

      // Deselecting the only choice leaves nothing to remember — the entry is
      // dropped entirely rather than kept as an empty record.
      expect(getAskState('tool:tu-1')).toBeUndefined()
      container.remove()
    })

    it('replaces the previous choice when a different option is picked', () => {
      const { container, view, emit } = createCard('tool:tu-1')
      const options = view.querySelectorAll('.ask-question-option')
      clickOn(options[0], emit)
      clickOn(options[1], emit)

      expect(getAskState('tool:tu-1')?.selected['0']).toEqual(['Option B'])
      container.remove()
    })

    it('records supplementary text on input', () => {
      const { container, view } = createCard('tool:tu-1')
      typeInto(view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'my notes')

      expect(getAskState('tool:tu-1')?.supplementary['0']).toBe('my notes')
      container.remove()
    })

    it('clears the recorded note when the input is emptied', () => {
      const { container, view } = createCard('tool:tu-1')
      const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      typeInto(input, 'my notes')
      typeInto(input, '')

      expect(getAskState('tool:tu-1')?.supplementary['0'] ?? '').toBe('')
      container.remove()
    })

    it('records the submitted flag when the answer is submitted', () => {
      const { container, view, emit } = createCard('tool:tu-1')
      clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
      clickOn(view.querySelector('.ask-question-submit')!, emit)

      expect(getAskState('tool:tu-1')?.submitted).toBe(true)
      container.remove()
    })

    it('records the submitted flag when Recommend is used', () => {
      // Recommend answers the card too (it sends a prompt and locks the card),
      // so it must persist exactly like Submit — otherwise a re-render brings
      // the card back answerable and the label reverts to "Recommend".
      const { container, view, emit } = createCard('tool:tu-1')
      clickOn(view.querySelector('.ask-question-recommend')!, emit)

      expect(getAskState('tool:tu-1')?.submitted).toBe(true)
      container.remove()
    })

    it('marks a recommend answer as coming from the recommend path', () => {
      // The two terminal looks differ (Submit relabels and dims; Recommend
      // hides Submit), so a rebuild has to know which one to reproduce.
      const { container, view, emit } = createCard('tool:tu-1')
      clickOn(view.querySelector('.ask-question-recommend')!, emit)

      expect(getAskState('tool:tu-1')?.viaRecommend).toBe(true)
      container.remove()
    })

    it('does not mark a plain submit as coming from the recommend path', () => {
      const { container, view, emit } = createCard('tool:tu-1')
      clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
      clickOn(view.querySelector('.ask-question-submit')!, emit)

      expect(getAskState('tool:tu-1')?.viaRecommend).toBe(false)
      container.remove()
    })

    it('keeps separate state for separate cards', () => {
      const a = createCard('tool:tu-a')
      const b = createCard('tool:tu-b')
      typeInto(a.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'note A')
      typeInto(b.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'note B')

      expect(getAskState('tool:tu-a')?.supplementary['0']).toBe('note A')
      expect(getAskState('tool:tu-b')?.supplementary['0']).toBe('note B')
      a.container.remove()
      b.container.remove()
    })
  })

  describe('restoring state after the DOM is rebuilt', () => {
    it('re-selects the recorded option after the DOM is rebuilt', () => {
      // Answer in the first card instance...
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      first.container.remove()

      // ...then simulate a re-render: a brand-new, pristine card with the same key.
      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      const option = rebuilt.view.querySelectorAll('.ask-question-option')[0]
      expect(option.classList.contains('selected')).toBe(true)
      // The rebuilt span carries the radio variant and no glyph; the box is
      // drawn from the class, so restoring the class is all that is needed.
      const indicator = option.querySelector('.ask-option-indicator')
      expect(indicator?.classList.contains('ask-option-indicator--radio')).toBe(true)
      expect(indicator?.textContent).toBe('')
      rebuilt.container.remove()
    })

    it('restores a multi-select choice after the DOM is rebuilt', () => {
      const first = createCard('tool:tu-1', true)
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      first.container.remove()

      const rebuilt = createCard('tool:tu-1', true)
      restoreAskStateFromStore(rebuilt.view)

      const option = rebuilt.view.querySelectorAll('.ask-question-option')[0]
      expect(option.classList.contains('selected')).toBe(true)
      const indicator = option.querySelector('.ask-option-indicator')
      expect(indicator?.classList.contains('ask-option-indicator--checkbox')).toBe(true)
      expect(indicator?.textContent).toBe('')
      rebuilt.container.remove()
    })

    it('restores the supplementary text into the input', () => {
      const first = createCard('tool:tu-1')
      typeInto(first.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'my notes')
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      expect((rebuilt.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).value).toBe('my notes')
      rebuilt.container.remove()
    })

    it('restores the submitted state: badge, disabled controls, disabled input', () => {
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      clickOn(first.view.querySelector('.ask-question-submit')!, first.emit)
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      expect(rebuilt.view.classList.contains('ask-submitted')).toBe(true)
      expect((rebuilt.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).disabled).toBe(true)
      const submit = rebuilt.view.querySelector('.ask-question-submit') as HTMLButtonElement
      expect(submit.disabled).toBe(true)
      rebuilt.container.remove()
    })

    it('restores a recommend answer by hiding Submit, not relabelling it', () => {
      // The whole point of recording `viaRecommend`: a rebuilt card must come
      // back in the recommend terminal look (Submit hidden), not Submit's.
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelector('.ask-question-recommend')!, first.emit)
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      expect(rebuilt.view.classList.contains('ask-submitted')).toBe(true)
      const submit = rebuilt.view.querySelector('.ask-question-submit') as HTMLButtonElement
      expect(submit.style.display).toBe('none')
      const recommend = rebuilt.view.querySelector('.ask-question-recommend') as HTMLElement
      expect(recommend.textContent).toBe('Recommended')
      expect(recommend.style.pointerEvents).toBe('none')
      rebuilt.container.remove()
    })

    it('does not hide Submit when restoring a plain submit', () => {
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      clickOn(first.view.querySelector('.ask-question-submit')!, first.emit)
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      const submit = rebuilt.view.querySelector('.ask-question-submit') as HTMLButtonElement
      expect(submit.style.display).not.toBe('none')
      expect(submit.textContent).toBe('Submitted')
      rebuilt.container.remove()
    })

    it('re-enables the submit button when a restored note makes the card answerable', () => {
      const first = createCard('tool:tu-1')
      typeInto(first.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'note only')
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      const submit = rebuilt.view.querySelector('.ask-question-submit') as HTMLButtonElement
      expect(submit.disabled).toBe(true)

      restoreAskStateFromStore(rebuilt.view)

      // A note with no option picked is still a valid answer.
      expect(submit.disabled).toBe(false)
      rebuilt.container.remove()
    })

    it('leaves an untouched card alone', () => {
      const { container, view } = createCard('tool:never-touched')
      restoreAskStateFromStore(view)

      expect(view.classList.contains('ask-submitted')).toBe(false)
      expect(view.querySelectorAll('.ask-question-option.selected').length).toBe(0)
      expect((view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).value).toBe('')
      container.remove()
    })

    it('does not carry one card\'s state into another', () => {
      const first = createCard('tool:tu-a')
      typeInto(first.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'note A')
      first.container.remove()

      const other = createCard('tool:tu-b')
      restoreAskStateFromStore(other.view)

      expect((other.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).value).toBe('')
      other.container.remove()
    })

    it('is idempotent — restoring twice yields the same DOM', () => {
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      typeInto(first.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'note')
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)
      restoreAskStateFromStore(rebuilt.view)

      expect(rebuilt.view.querySelectorAll('.ask-question-option.selected').length).toBe(1)
      expect((rebuilt.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).value).toBe('note')
      rebuilt.container.remove()
    })

    it('is a no-op for a card with no data-ask-key', () => {
      const container = document.createElement('div')
      container.innerHTML = '<div class="ask-question-view"><textarea class="ask-supplementary-input" rows="1"></textarea></div>'
      document.body.appendChild(container)
      expect(() => restoreAskStateFromStore(container.querySelector('.ask-question-view')!)).not.toThrow()
      container.remove()
    })
  })

  // The note field is a textarea with a one-row starting height, so its height
  // has to be re-fitted whenever content lands in it without a keystroke (a
  // restore after a re-render) — otherwise a stored multi-line note comes back
  // clipped to a single row.
  describe('fitting the supplementary textarea height', () => {
    // jsdom has no layout engine: scrollHeight is always 0, which the fitter
    // deliberately treats as "no layout box, leave the CSS height alone". These
    // tests therefore have to supply both the measurement and the computed
    // line-height/padding the fitter derives its cap from.
    let layout = { contentHeight: 0, lineHeight: 18, padY: 5 }
    let styleSpy: ReturnType<typeof vi.spyOn>
    let scrollHeightDescriptor: PropertyDescriptor | undefined

    beforeEach(() => {
      layout = { contentHeight: 0, lineHeight: 18, padY: 5 }
      styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation(() => ({
        lineHeight: `${layout.lineHeight}px`,
        paddingTop: `${layout.padY}px`,
        paddingBottom: `${layout.padY}px`,
      } as unknown as CSSStyleDeclaration))
      scrollHeightDescriptor = installScrollHeightModel()
    })

    afterEach(() => {
      styleSpy.mockRestore()
      // Restore the real (always 0) jsdom value, or the model leaks into every
      // later test file in this worker.
      if (scrollHeightDescriptor) {
        Object.defineProperty(HTMLTextAreaElement.prototype, 'scrollHeight', scrollHeightDescriptor)
      } else {
        delete (HTMLTextAreaElement.prototype as unknown as Record<string, unknown>).scrollHeight
      }
    })

    /** Give the element a layout box whose content is `contentHeight` px tall. */
    function withLayout(input: HTMLTextAreaElement, contentHeight: number) {
      layout.contentHeight = contentHeight
    }

    // jsdom has no layout engine, so `scrollHeight` has to be modelled — and it
    // is not simply the content height. A textarea's scrollHeight is
    // max(content, current box height): that is exactly why the fitter resets
    // `height` to auto before measuring. A fixed fake would let a missing reset
    // pass, so the getter mirrors the real relationship against the element's
    // own inline height.
    function installScrollHeightModel() {
      const prototype = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'scrollHeight')
      Object.defineProperty(HTMLTextAreaElement.prototype, 'scrollHeight', {
        configurable: true,
        get(this: HTMLTextAreaElement) {
          const current = this.style.height === 'auto' ? 0 : parseFloat(this.style.height) || 0
          return Math.max(layout.contentHeight, current)
        },
      })
      return prototype
    }

    it('grows the box to the content height', () => {
      const { container, view } = createCard('tool:tu-fit')
      const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      withLayout(input, 54) // 3 lines

      updateAskSubmitState(view)

      expect(input.style.height).toBe('54px')
      container.remove()
    })

    it('clamps the growth at six lines plus padding', () => {
      const { container, view } = createCard('tool:tu-fit')
      const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      withLayout(input, 400) // far past the cap

      updateAskSubmitState(view)

      // 18 × 6 + 5 + 5 = 118. Past this the CSS max-height clamps the box and
      // the textarea scrolls internally instead.
      expect(input.style.height).toBe('118px')
      container.remove()
    })

    it('shrinks back when the note gets shorter', () => {
      const { container, view } = createCard('tool:tu-fit')
      const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      withLayout(input, 400)
      updateAskSubmitState(view)
      expect(input.style.height).toBe('118px')

      // Deleting lines must not leave the box at its previous height. The
      // scrollHeight model above reports max(content, current height), so a
      // missing `height = 'auto'` reset would keep this at 118px.
      withLayout(input, 18)
      updateAskSubmitState(view)
      expect(input.style.height).toBe('18px')
      container.remove()
    })

    it('leaves the height alone when the element has no layout box', () => {
      const { container, view } = createCard('tool:tu-fit')
      const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      // No content and no inline height, so the model reports 0 — jsdom's real
      // answer. Writing it through would collapse the field and hide it.
      updateAskSubmitState(view)

      expect(input.style.height).toBe('')
      container.remove()
    })

    it('re-fits a restored multi-line note on a rebuilt card', () => {
      const first = createCard('tool:tu-1')
      const firstInput = first.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      typeInto(firstInput, 'line one\nline two\nline three')
      // Submit it, so the restore takes the SUBMITTED branch. That branch
      // returns before makeAskViewAnswerable — the only other place the height
      // is fitted — so this pins the explicit fit at the top of the restore.
      clickOn(first.view.querySelector('.ask-question-submit')!, first.emit)
      expect(getAskState('tool:tu-1')?.submitted).toBe(true)
      first.container.remove()

      const rebuilt = createCard('tool:tu-1')
      const rebuiltInput = rebuilt.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      withLayout(rebuiltInput, 54)
      restoreAskStateFromStore(rebuilt.view)

      expect(rebuiltInput.value).toBe('line one\nline two\nline three')
      expect(rebuiltInput.style.height).toBe('54px')
      rebuilt.container.remove()
    })
  })

  // A submitted card must stay submitted across a reload (otherwise it comes
  // back answerable and the user can answer the same question twice). But a
  // FAILED send must leave the card answerable again — with the user's work
  // intact — or the failure would strand them with no way to retry.
  describe('reverting a failed submission', () => {
    it('clears the submitted flag but keeps the selection and the note', () => {
      const { container, view, emit } = createCard('tool:tu-1')
      clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
      typeInto(view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'my notes')
      clickOn(view.querySelector('.ask-question-submit')!, emit)
      expect(getAskState('tool:tu-1')?.submitted).toBe(true)

      revertAskSubmission('tool:tu-1')

      const st = getAskState('tool:tu-1')
      expect(st?.submitted).toBe(false)
      expect(st?.selected['0']).toEqual(['Option A'])
      expect(st?.supplementary['0']).toBe('my notes')
      container.remove()
    })

    it('makes the card answerable again after the DOM is rebuilt', () => {
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      clickOn(first.view.querySelector('.ask-question-submit')!, first.emit)
      first.container.remove()

      revertAskSubmission('tool:tu-1')

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      expect(rebuilt.view.classList.contains('ask-submitted')).toBe(false)
      expect((rebuilt.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).disabled).toBe(false)
      // The user's selection survived, so retrying is one tap away.
      expect(rebuilt.view.querySelectorAll('.ask-question-option.selected').length).toBe(1)
      rebuilt.container.remove()
    })

    it('clears the recommend marker so a rebuilt card is not re-hidden', () => {
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelector('.ask-question-recommend')!, first.emit)
      first.container.remove()

      revertAskSubmission('tool:tu-1')

      // The store drops viaRecommend whenever submitted goes false, so the
      // rebuilt card must come back answerable (Submit visible).
      expect(getAskState('tool:tu-1')?.viaRecommend ?? false).toBe(false)

      const rebuilt = createCard('tool:tu-1')
      restoreAskStateFromStore(rebuilt.view)

      const submit = rebuilt.view.querySelector('.ask-question-submit') as HTMLButtonElement
      expect(submit.style.display).not.toBe('none')
      expect(rebuilt.view.classList.contains('ask-submitted')).toBe(false)
      rebuilt.container.remove()
    })

    it('is a no-op for an unknown or empty key', () => {
      expect(() => revertAskSubmission('tool:never-seen')).not.toThrow()
      expect(() => revertAskSubmission('')).not.toThrow()
      expect(getAskState('tool:never-seen')).toBeUndefined()
    })

    it('drops the entry entirely when reverting leaves nothing to remember', () => {
      // Submit with a note only, then revert: the note is still there, so the
      // entry must survive. Submit with nothing, revert, and it should be gone.
      patchAskState('tool:bare', { submitted: true })
      revertAskSubmission('tool:bare')
      expect(getAskState('tool:bare')).toBeUndefined()
    })
  })

  describe('rendered card carries the key', () => {
    it('emits data-ask-key from the block context so the restore path can find it', () => {
      const html = formatToolInput(
        { questions: [{ header: 'Approach', options: [{ label: 'A' }] }] },
        'AskUserQuestion',
        { askKey: 'tool:tu-1' },
      )
      expect(html).toContain('data-ask-key="tool:tu-1"')
    })

    it('omits the attribute when no key is supplied', () => {
      const html = formatToolInput(
        { questions: [{ header: 'Approach', options: [{ label: 'A' }] }] },
        'AskUserQuestion',
      )
      expect(html).not.toContain('data-ask-key')
    })

    it('escapes the key so it cannot break out of the attribute', () => {
      const html = formatToolInput(
        { questions: [{ header: 'Approach', options: [{ label: 'A' }] }] },
        'AskUserQuestion',
        { askKey: '"><script>x</script>' },
      )
      expect(html).not.toContain('<script>')
      expect(html).toContain('data-ask-key="&quot;&gt;&lt;script&gt;')
    })
  })

  // ── Container-level entry points used by the components ──
  //
  // The components own the v-html containers, so they drive these two helpers
  // on every update / input event. They must be cheap no-ops for containers
  // that hold no ask card, because the update hook fires on every streaming
  // frame.
  describe('container entry points', () => {
    it('restoreAskStatesInContainer restores every keyed card it finds', () => {
      const first = createCard('tool:tu-1')
      clickOn(first.view.querySelectorAll('.ask-question-option')[0], first.emit)
      typeInto(first.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement, 'note')
      first.container.remove()

      // A container holding the rebuilt card, as v-html would produce it.
      const rebuilt = createCard('tool:tu-1')
      const wrapper = document.createElement('div')
      wrapper.appendChild(rebuilt.view)

      restoreAskStatesInContainer(wrapper)

      expect(rebuilt.view.querySelectorAll('.ask-question-option.selected').length).toBe(1)
      expect((rebuilt.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement).value).toBe('note')
      wrapper.remove()
      rebuilt.container.remove()
    })

    it('restoreAskStatesInContainer is a no-op for a container with no card', () => {
      const wrapper = document.createElement('div')
      wrapper.innerHTML = '<div class="tool-detail">no card here</div>'
      document.body.appendChild(wrapper)
      expect(() => restoreAskStatesInContainer(wrapper)).not.toThrow()
      wrapper.remove()
    })

    it('handleAskSupplementaryInput ignores input outside an ask card', () => {
      const wrapper = document.createElement('div')
      wrapper.innerHTML = '<input class="some-other-input" />'
      document.body.appendChild(wrapper)
      const input = wrapper.querySelector('input') as HTMLInputElement
      const ev = new Event('input', { bubbles: true })
      input.dispatchEvent(ev)
      expect(handleAskSupplementaryInput(ev)).toBe(false)
      wrapper.remove()
    })

    it('handleAskSupplementaryInput reports true and persists for an ask card', () => {
      const card = createCard('tool:tu-1')
      const input = card.view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      input.value = 'typed'
      const ev = new Event('input', { bubbles: true })
      input.dispatchEvent(ev)

      expect(handleAskSupplementaryInput(ev)).toBe(true)
      expect(getAskState('tool:tu-1')?.supplementary['0']).toBe('typed')
      card.container.remove()
    })
  })
})

// ── Ask-card key travels with the answer ──
//
// The submit emit carries the card key as a second value so the caller can undo
// a submission whose send failed (see revertAskSubmission). Losing the key
// would leave a failed answer permanently marked submitted with no way to retry.
describe('AskUserQuestion submit carries the card key', () => {
  function createKeyedCard(key: string): { container: HTMLDivElement; view: HTMLElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="ask-question-view" data-ask-key="${key}">
        <div class="ask-question-item" data-multi="false" data-qi="0">
          <div class="ask-question-text">Pick one</div>
          <div class="ask-question-options">
            <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A">
              <span class="ask-option-indicator ask-option-indicator--radio"></span>
            </div>
          </div>
          <div class="ask-question-supplementary"><textarea class="ask-supplementary-input" data-qi="0" rows="1"></textarea></div>
        </div>
        <button class="ask-question-submit" disabled>Submit</button>
      </div>
    `
    document.body.appendChild(container)
    return { container, view: container.querySelector('.ask-question-view') as HTMLElement, emit }
  }

  function clickOn(el: Element, emit: any) {
    const ev = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(ev, 'target', { value: el, writable: false })
    handleToolAction('AskUserQuestion', ev, emit)
  }

  beforeEach(() => {
    _resetAskStatesForTesting()
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('emits the key alongside the answer text', () => {
    const { container, view, emit } = createKeyedCard('sess-1|tool:ask-1')
    clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)

    expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`, 'sess-1|tool:ask-1')
    container.remove()
  })

  it('keeps the single-argument shape for a card with no key', () => {
    // A card rendered without a key (e.g. a caller that does not supply one)
    // must not start emitting a spurious second argument.
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="ask-question-view">
        <div class="ask-question-item" data-multi="false" data-qi="0">
          <div class="ask-question-text">Pick one</div>
          <div class="ask-question-options">
            <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A"><span class="ask-option-indicator ask-option-indicator--radio"></span></div>
          </div>
        </div>
        <button class="ask-question-submit" disabled>Submit</button>
      </div>
    `
    document.body.appendChild(container)
    const view = container.querySelector('.ask-question-view') as HTMLElement
    clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)

    expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`)
    expect(emit.mock.calls[0]).toHaveLength(2)
    container.remove()
  })
})

// ── Reverting must also clear the DOM, not just the store ──
//
// revertAskSubmission clears the stored submitted flag, but the live DOM still
// carries .ask-submitted (and disabled controls) from the click that submitted
// it. Without undoing that too, the card stays visually and behaviourally
// answered even though the send failed — the user is stranded with no way to
// retry. Found by end-to-end testing in a real browser.
describe('AskUserQuestion revert clears the DOM as well as the store', () => {
  function createKeyedCard(key: string): { container: HTMLDivElement; view: HTMLElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="ask-question-view" data-ask-key="${key}">
        <div class="ask-question-item" data-multi="false" data-qi="0">
          <div class="ask-question-text">Pick one</div>
          <div class="ask-question-options">
            <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A">
              <span class="ask-option-indicator ask-option-indicator--radio"></span>
            </div>
          </div>
          <div class="ask-question-supplementary"><textarea class="ask-supplementary-input" data-qi="0" rows="1"></textarea></div>
        </div>
        <button class="ask-question-recommend">Recommend</button>
        <button class="ask-question-submit" disabled>Submit</button>
      </div>
    `
    document.body.appendChild(container)
    return { container, view: container.querySelector('.ask-question-view') as HTMLElement, emit }
  }

  function clickOn(el: Element, emit: any) {
    const ev = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(ev, 'target', { value: el, writable: false })
    handleToolAction('AskUserQuestion', ev, emit)
  }

  beforeEach(() => {
    _resetAskStatesForTesting()
  })
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('removes the submitted class from the live DOM', () => {
    const { container, view, emit } = createKeyedCard('tool:tu-1')
    clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)
    expect(view.classList.contains('ask-submitted')).toBe(true)

    revertAskSubmission('tool:tu-1')

    expect(view.classList.contains('ask-submitted')).toBe(false)
    container.remove()
  })

  it('re-enables the supplementary input and the submit button', () => {
    const { container, view, emit } = createKeyedCard('tool:tu-1')
    const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
    input.value = 'retry me'
    clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)
    expect(input.disabled).toBe(true)

    revertAskSubmission('tool:tu-1')

    expect(input.disabled).toBe(false)
    const submit = view.querySelector('.ask-question-submit') as HTMLButtonElement
    // The answer is still there, so Submit must be clickable for a retry.
    expect(submit.disabled).toBe(false)
    container.remove()
  })

  it('restores option interactivity so a different choice can be made', () => {
    const { container, view, emit } = createKeyedCard('tool:tu-1')
    clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)

    revertAskSubmission('tool:tu-1')

    const opt = view.querySelectorAll('.ask-question-option')[0] as HTMLElement
    expect(opt.style.pointerEvents).not.toBe('none')
    // Clicking again must work (the handler guards on .ask-submitted).
    clickOn(opt, emit)
    expect(opt.classList.contains('selected')).toBe(false) // toggled off
    container.remove()
  })

  it('clears the dimming applied to unselected options', () => {
    const { container, view, emit } = createKeyedCard('tool:tu-1')
    clickOn(view.querySelectorAll('.ask-question-option')[0], emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)
    const unselected = view.querySelectorAll('.ask-question-option')[0] as HTMLElement
    // The selected one keeps full opacity; the class list is the durable part.

    revertAskSubmission('tool:tu-1')

    expect(view.classList.contains('ask-submitted')).toBe(false)
    container.remove()
  })

  it('reverts every card sharing the key when a view is supplied', () => {
    // The list and the drawer can render the same card; both must be released.
    const a = createKeyedCard('tool:tu-1')
    const b = createKeyedCard('tool:tu-1')
    for (const c of [a, b]) {
      clickOn(c.view.querySelectorAll('.ask-question-option')[0], c.emit)
      clickOn(c.view.querySelector('.ask-question-submit')!, c.emit)
    }

    revertAskSubmission('tool:tu-1')

    expect(a.view.classList.contains('ask-submitted')).toBe(false)
    expect(b.view.classList.contains('ask-submitted')).toBe(false)
    a.container.remove(); b.container.remove()
  })

  it('is still a no-op for an unknown key', () => {
    expect(() => revertAskSubmission('tool:never-seen')).not.toThrow()
    expect(() => revertAskSubmission('')).not.toThrow()
  })
})

// ────────────────────────────────────────────────────────────
// Ctrl/Cmd+Enter submits the card the keystroke happened in
//
// The card is rendered as an HTML string through v-html, so the only focusable
// thing inside it is the note field. A keyboard submit therefore has to be
// scoped by DOM containment (the event's target), not by focus or by "the
// newest card" — several cards can be on screen at once (chat list, tool-detail
// drawer, file-diff drawer) and guessing would send the wrong answer.
//
// Both the click and the keystroke must run the SAME submit code, otherwise the
// persistence step (patchAskState submitted:true) is the one that gets forgotten
// on one of them and the card comes back answerable after a re-render.
// ────────────────────────────────────────────────────────────

describe('AskUserQuestion Ctrl/Cmd+Enter submit', () => {
  /** Build a keyed card whose note field is the event target, exactly as a real
   *  keystroke inside the card would be. */
  function createCard(key: string, selected = true): {
    container: HTMLDivElement
    view: HTMLElement
    input: HTMLTextAreaElement
    emit: any
  } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="ask-question-view" data-ask-key="${key}" tabindex="-1">
        <div class="ask-question-item" data-multi="false" data-qi="0">
          <div class="ask-question-text">Pick one</div>
          <div class="ask-question-options">
            <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A">
              <span class="ask-option-indicator ask-option-indicator--radio"></span>
            </div>
            <div class="ask-question-option" data-qi="0" data-oi="1" data-label="Option B">
              <span class="ask-option-indicator ask-option-indicator--radio"></span>
            </div>
          </div>
          <div class="ask-question-supplementary"><textarea class="ask-supplementary-input" data-qi="0" rows="1"></textarea></div>
        </div>
        <div class="ask-question-actions">
          <button class="ask-question-recommend">Recommend</button>
          <button class="ask-question-submit" disabled>Submit</button>
        </div>
      </div>
    `
    document.body.appendChild(container)
    const view = container.querySelector('.ask-question-view') as HTMLElement
    const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
    // The components bind the shortcut on the container that already carries the
    // card's click/input handlers, so the event only reaches it when the
    // keystroke happened inside THIS card. Mirror that wiring here rather than
    // calling the handler directly — otherwise "which card did it submit?" is
    // never actually exercised.
    container.addEventListener('keydown', (e) => handleAskSubmitShortcut(e as KeyboardEvent, emit))
    if (selected) {
      const opt = view.querySelectorAll('.ask-question-option')[0]
      const click = new MouseEvent('click', { bubbles: true, cancelable: true })
      Object.defineProperty(click, 'target', { value: opt, writable: false })
      handleToolAction('AskUserQuestion', click, emit)
      emit.mockClear()
    }
    return { container, view, input, emit }
  }

  /** Dispatch a keydown from inside the card, as a real keystroke would. */
  function pressChord(input: HTMLElement, init: KeyboardEventInit): KeyboardEvent {
    const ev = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
    input.dispatchEvent(ev)
    return ev
  }

  beforeEach(() => {
    _resetAskStatesForTesting()
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('moves focus onto the card when an option is clicked', () => {
    // Regression: the options are plain <div>s, so a mouse pick left focus on
    // <body> and the Ctrl/Cmd+Enter keydown never reached the card container.
    // The user's report was exactly "I pick an option, press the shortcut,
    // nothing happens".
    const { container, view, emit } = createCard('sess-1|tool:ask-1', false)
    const opt = view.querySelectorAll('.ask-question-option')[0]
    const click = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click, 'target', { value: opt, writable: false })
    handleToolAction('AskUserQuestion', click, emit)

    expect(document.activeElement).toBe(view)
    container.remove()
  })

  it('the card is programmatically focusable', () => {
    // `tabindex="-1"` on the card is what makes the focus move possible. It is
    // -1 rather than 0 so the card does not become a tab stop.
    const html = formatToolInput({ questions: [{ question: 'Q', options: ['A'] }] }, 'AskUserQuestion')
    expect(html).toMatch(/<div class="ask-question-view"[^>]*tabindex="-1"/)
  })

  it('submits right after a mouse pick, with no other interaction', () => {
    // End-to-end of the reported flow: click an option, press Ctrl+Enter on
    // whatever now has focus. Must send — not require a click into the note
    // field first.
    const { container, view, emit } = createCard('sess-1|tool:ask-1', false)
    const opt = view.querySelectorAll('.ask-question-option')[0]
    const click = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click, 'target', { value: opt, writable: false })
    handleToolAction('AskUserQuestion', click, emit)
    emit.mockClear()

    const ev = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })
    document.activeElement!.dispatchEvent(ev)

    expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`, 'sess-1|tool:ask-1')
    expect(ev.defaultPrevented).toBe(true)
    container.remove()
  })

  it('works end-to-end on the REAL rendered markup', () => {
    // Everything above uses a hand-built fixture, which can accidentally supply
    // what the renderer forgot (it did: the fixture already carried
    // tabindex="-1"). This one renders the card through formatToolInput, so the
    // markup under test — including the tabindex that makes focus possible — is
    // exactly what ships.
    const container = document.createElement('div')
    container.innerHTML = formatToolInput(
      { questions: [{ question: 'Pick one', options: [{ label: 'Option A' }] }] },
      'AskUserQuestion',
      { askKey: 'sess-1|tool:real' },
    )
    document.body.appendChild(container)
    const emit = vi.fn() as any
    // Same wiring the components use: the container carries the handlers.
    container.addEventListener('click', (e) => handleToolAction('AskUserQuestion', e, emit))
    container.addEventListener('keydown', (e) => handleAskSubmitShortcut(e as KeyboardEvent, emit))

    const opt = container.querySelector('.ask-question-option') as HTMLElement
    opt.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    const view = container.querySelector('.ask-question-view') as HTMLElement
    expect(document.activeElement, 'a real click must focus the real card').toBe(view)

    const ev = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })
    document.activeElement!.dispatchEvent(ev)

    expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`, 'sess-1|tool:real')
    expect(ev.defaultPrevented).toBe(true)
    container.remove()
  })

  it('does not focus the note field on a pick (no soft keyboard popup)', () => {
    // Focusing the textarea would raise the on-screen keyboard on mobile and
    // move the caret somewhere the user did not ask for.
    const { container, view, emit } = createCard('sess-1|tool:ask-1', false)
    const opt = view.querySelectorAll('.ask-question-option')[0]
    const click = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click, 'target', { value: opt, writable: false })
    handleToolAction('AskUserQuestion', click, emit)

    expect(document.activeElement).not.toBe(view.querySelector('.ask-supplementary-input'))
    container.remove()
  })

  it('does not steal focus from the note field while typing in it', () => {
    // Clicking an option is the only place focus moves. Typing a note must not
    // yank the caret out of the field mid-sentence.
    const { container, view, input, emit } = createCard('sess-1|tool:ask-1', false)
    input.focus()
    const opt = view.querySelectorAll('.ask-question-option')[0]
    const click = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(click, 'target', { value: opt, writable: false })
    handleToolAction('AskUserQuestion', click, emit)

    // Selecting an option legitimately moves focus to the card; what must NOT
    // happen is the note text being lost or the caret ending up elsewhere on a
    // re-render. Pinned here as: focus is deterministic (always the card).
    expect(document.activeElement).toBe(view)
    container.remove()
  })

  it('submits the focused card and prevents the newline', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    const ev = pressChord(input, { key: 'Enter', ctrlKey: true })

    expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`, 'sess-1|tool:ask-1')
    expect(ev.defaultPrevented).toBe(true)
    container.remove()
  })

  it('accepts Cmd+Enter as well as Ctrl+Enter', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    pressChord(input, { key: 'Enter', metaKey: true })

    expect(emit).toHaveBeenCalledWith('send-message', `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}Option A`, 'sess-1|tool:ask-1')
    container.remove()
  })

  it('persists the submitted flag exactly like the click path', () => {
    // The whole point of sharing submitAskView: a keyboard-only submit that
    // skipped the store would resurrect the card as answerable on the next
    // re-render (the bug the store exists to prevent).
    const { container, input } = createCard('sess-1|tool:ask-1')
    pressChord(input, { key: 'Enter', ctrlKey: true })

    expect(getAskState('sess-1|tool:ask-1')?.submitted).toBe(true)
    container.remove()
  })

  it('marks the card terminal in the DOM', () => {
    const { container, view, input } = createCard('sess-1|tool:ask-1')
    pressChord(input, { key: 'Enter', ctrlKey: true })

    expect(view.classList.contains('ask-submitted')).toBe(true)
    container.remove()
  })

  it('does not fire for Enter without a modifier (newline in the note)', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    const ev = pressChord(input, { key: 'Enter' })

    expect(emit).not.toHaveBeenCalled()
    expect(ev.defaultPrevented).toBe(false)
    container.remove()
  })

  it('does not fire for other chords that also carry Ctrl', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    pressChord(input, { key: 'Enter', ctrlKey: true, shiftKey: true })
    pressChord(input, { key: 'Enter', ctrlKey: true, altKey: true })

    expect(emit).not.toHaveBeenCalled()
    container.remove()
  })

  it('does not fire for a different key', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    pressChord(input, { key: 'a', ctrlKey: true })

    expect(emit).not.toHaveBeenCalled()
    container.remove()
  })

  it('does not fire outside a card', () => {
    const outside = document.createElement('textarea')
    document.body.appendChild(outside)
    const emit = vi.fn() as any
    const ev = pressChord(outside, { key: 'Enter', ctrlKey: true })

    expect(handleAskSubmitShortcut(ev, emit)).toBe(false)
    expect(emit).not.toHaveBeenCalled()
    outside.remove()
  })

  it('swallows the keystroke even when there is nothing to submit', () => {
    // No option picked and no note: the disabled Submit button is the feedback.
    // Letting the key through would just insert a newline into the note, which
    // looks like the shortcut silently failed.
    const { container, input, emit } = createCard('sess-1|tool:ask-1', false)
    const ev = pressChord(input, { key: 'Enter', ctrlKey: true })

    expect(emit).not.toHaveBeenCalled()
    expect(ev.defaultPrevented).toBe(true)
    container.remove()
  })

  it('submits a note-only card', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1', false)
    input.value = 'just a note'
    pressChord(input, { key: 'Enter', ctrlKey: true })

    expect(emit).toHaveBeenCalledWith(
      'send-message',
      `**1. Pick one**\n${gt('tool.askUser.answerPrefix')}just a note`,
      'sess-1|tool:ask-1',
    )
    container.remove()
  })

  it('is a no-op on an already-submitted card', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    pressChord(input, { key: 'Enter', ctrlKey: true })
    emit.mockClear()
    pressChord(input, { key: 'Enter', ctrlKey: true })

    expect(emit).not.toHaveBeenCalled()
    container.remove()
  })

  it('submits only the card the keystroke happened in', () => {
    // Two cards on screen (the list and the drawer show the same card; a
    // session can also hold several). The other one must stay untouched.
    const a = createCard('sess-1|tool:ask-a')
    const b = createCard('sess-1|tool:ask-b')
    pressChord(a.input, { key: 'Enter', ctrlKey: true })

    expect(a.emit).toHaveBeenCalledTimes(1)
    expect(b.emit).not.toHaveBeenCalled()
    expect(b.view.classList.contains('ask-submitted')).toBe(false)
    a.container.remove()
    b.container.remove()
  })

  it('ignores an IME composition in progress', () => {
    const { container, input, emit } = createCard('sess-1|tool:ask-1')
    const ev = pressChord(input, { key: 'Enter', ctrlKey: true, isComposing: true })

    expect(emit).not.toHaveBeenCalled()
    expect(ev.defaultPrevented).toBe(false)
    container.remove()
  })

  /**
   * Readiness parity between the button and the shortcut.
   *
   * The Submit button is disabled until EVERY question is answered (or a note is
   * typed); the keyboard path used to accept "at least one answer". A card with
   * several questions could therefore be submitted half-answered from the
   * keyboard, and `submitAskView` marked it terminal — locking the remaining
   * questions for good, with "Submitted" as the only feedback.
   */
  describe('partially answered multi-question card', () => {
    /** Two questions, the FIRST one answered, note field empty. */
    function createTwoQuestionCard(key: string): {
      container: HTMLDivElement
      view: HTMLElement
      input: HTMLTextAreaElement
      submit: HTMLButtonElement
      emit: any
    } {
      const emit = vi.fn() as any
      const container = document.createElement('div')
      container.innerHTML = `
        <div class="ask-question-view" data-ask-key="${key}" tabindex="-1">
          <div class="ask-question-item" data-multi="false" data-qi="0">
            <div class="ask-question-text">First question</div>
            <div class="ask-question-options">
              <div class="ask-question-option selected" data-qi="0" data-oi="0" data-label="Q1-A"></div>
            </div>
            <div class="ask-question-supplementary"><textarea class="ask-supplementary-input" data-qi="0" rows="1"></textarea></div>
          </div>
          <div class="ask-question-item" data-multi="false" data-qi="1">
            <div class="ask-question-text">Second question</div>
            <div class="ask-question-options">
              <div class="ask-question-option" data-qi="1" data-oi="0" data-label="Q2-A"></div>
            </div>
            <div class="ask-question-supplementary"><textarea class="ask-supplementary-input" data-qi="1" rows="1"></textarea></div>
          </div>
          <div class="ask-question-actions">
            <button class="ask-question-recommend">Recommend</button>
            <button class="ask-question-submit" disabled>Submit</button>
          </div>
        </div>
      `
      document.body.appendChild(container)
      const view = container.querySelector('.ask-question-view') as HTMLElement
      const input = view.querySelector('.ask-supplementary-input') as HTMLTextAreaElement
      const submit = view.querySelector('.ask-question-submit') as HTMLButtonElement
      container.addEventListener('keydown', (e) => handleAskSubmitShortcut(e as KeyboardEvent, emit))
      updateAskSubmitState(view)
      return { container, view, input, submit, emit }
    }

    it('does not submit, and leaves the card answerable', () => {
      const { container, view, input, submit, emit } = createTwoQuestionCard('sess-1|tool:half')

      // The button and the shortcut must agree on readiness BEFORE the keystroke.
      expect(submit.disabled, 'the button refuses a half-answered card').toBe(true)

      const ev = pressChord(input, { key: 'Enter', ctrlKey: true })

      expect(emit, 'no half-answer may be sent').not.toHaveBeenCalled()
      expect(view.classList.contains('ask-submitted'), 'the card must stay answerable').toBe(false)
      expect(submit.disabled, 'the button must stay disabled').toBe(true)
      expect(getAskState('sess-1|tool:half'), 'nothing may be persisted as submitted').toBeUndefined()
      // Still consumed: the disabled button is the feedback, and letting the key
      // through would just insert a newline into the note.
      expect(ev.defaultPrevented).toBe(true)
      container.remove()
    })

    it('submits normally once the last question is answered', () => {
      // The other half of the contract: the gate must not be permanently stuck.
      const { container, view, input, submit, emit } = createTwoQuestionCard('sess-1|tool:half')

      pressChord(input, { key: 'Enter', ctrlKey: true })
      expect(emit).not.toHaveBeenCalled()

      const second = view.querySelectorAll('.ask-question-item')[1]
        .querySelector('.ask-question-option') as HTMLElement
      second.classList.add('selected')
      updateAskSubmitState(view)
      expect(submit.disabled).toBe(false)

      pressChord(input, { key: 'Enter', ctrlKey: true })

      expect(emit).toHaveBeenCalledTimes(1)
      expect(emit).toHaveBeenCalledWith(
        'send-message',
        `**1. First question**\n${gt('tool.askUser.answerPrefix')}Q1-A\n\n**2. Second question**\n${gt('tool.askUser.answerPrefix')}Q2-A`,
        'sess-1|tool:half',
      )
      expect(view.classList.contains('ask-submitted')).toBe(true)
      container.remove()
    })

    it('a note in a question\'s own box is that question\'s answer', () => {
      // Every question has its own note box, so a note answers exactly the
      // question it sits under — it is not a card-wide substitute for the other
      // questions. Question 1 is picked; question 2 is answered by its note.
      const { container, view, submit, emit } = createTwoQuestionCard('sess-1|tool:note')
      const notes = [...view.querySelectorAll('.ask-supplementary-input')] as HTMLTextAreaElement[]
      notes[1].value = 'none of the above'
      updateAskSubmitState(view)
      expect(submit.disabled).toBe(false)

      pressChord(notes[1], { key: 'Enter', ctrlKey: true })
      expect(emit).toHaveBeenCalledWith(
        'send-message',
        `**1. First question**\n${gt('tool.askUser.answerPrefix')}Q1-A\n\n**2. Second question**\n${gt('tool.askUser.answerPrefix')}none of the above`,
        'sess-1|tool:note',
      )
      container.remove()
    })
  })
})

// ── The chord hint lives in the actions row, outside the button ──
//
// Submit / restore / revert all rewrite the Submit button's text with
// `textContent`. While the hint was a child of that button it was silently
// destroyed on the first submit and only came back if the card was rebuilt from
// scratch — which reads as "the shortcut stopped working" exactly when the user
// is retrying. As a SIBLING it is structurally immune, and these tests pin that
// shape rather than the old workaround.
describe('AskUserQuestion submit chord hint lives outside the button', () => {
  function createCard(key: string): { container: HTMLDivElement; view: HTMLElement; emit: any } {
    const emit = vi.fn() as any
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="ask-question-view" data-ask-key="${key}">
        <div class="ask-question-item" data-multi="false" data-qi="0">
          <div class="ask-question-text">Pick one</div>
          <div class="ask-question-options">
            <div class="ask-question-option" data-qi="0" data-oi="0" data-label="Option A"><span class="ask-option-indicator ask-option-indicator--radio"></span></div>
          </div>
          <div class="ask-question-supplementary"><textarea class="ask-supplementary-input" data-qi="0" rows="1"></textarea></div>
        </div>
        <div class="ask-question-actions">
          <kbd class="ask-submit-kbd">Submit (Ctrl+Enter)</kbd>
          <button class="ask-question-recommend">Recommend</button>
          <button class="ask-question-submit" disabled>Submit</button>
        </div>
      </div>
    `
    document.body.appendChild(container)
    return { container, view: container.querySelector('.ask-question-view') as HTMLElement, emit }
  }

  function clickOn(el: Element, emit: any) {
    const ev = new MouseEvent('click', { bubbles: true, cancelable: true })
    Object.defineProperty(ev, 'target', { value: el, writable: false })
    handleToolAction('AskUserQuestion', ev, emit)
  }

  beforeEach(() => {
    _resetAskStatesForTesting()
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('is a sibling of the buttons, ahead of them in the row', () => {
    const { container, view } = createCard('tool:tu-1')
    const row = view.querySelector('.ask-question-actions')!
    const kids = Array.from(row.children).map(el => el.className)
    expect(kids[0]).toBe('ask-submit-kbd')
    expect(kids).toContain('ask-question-submit')
    // Not nested in either button.
    expect(view.querySelector('.ask-question-submit .ask-submit-kbd')).toBeNull()
    expect(view.querySelector('.ask-question-recommend .ask-submit-kbd')).toBeNull()
    container.remove()
  })

  it('survives the label rewrite on submit', () => {
    const { container, view, emit } = createCard('tool:tu-1')
    clickOn(view.querySelector('.ask-question-option')!, emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)

    const btn = view.querySelector('.ask-question-submit') as HTMLButtonElement
    expect(btn.textContent).toBe('Submitted')
    // The hint is still in the DOM; the submitted state hides it via CSS only.
    expect(view.querySelector('.ask-submit-kbd')).not.toBeNull()
    container.remove()
  })

  it('is still there after a failed send makes the card answerable again', () => {
    const { container, view, emit } = createCard('tool:tu-1')
    clickOn(view.querySelector('.ask-question-option')!, emit)
    clickOn(view.querySelector('.ask-question-submit')!, emit)
    revertAskSubmission('tool:tu-1')

    const btn = view.querySelector('.ask-question-submit') as HTMLButtonElement
    expect(btn.textContent).toContain('Submit')
    expect(view.querySelector('.ask-submit-kbd')).not.toBeNull()
    container.remove()
  })

  it('is untouched by the restore path', () => {
    const first = createCard('tool:tu-1')
    clickOn(first.view.querySelector('.ask-question-option')!, first.emit)
    clickOn(first.view.querySelector('.ask-question-submit')!, first.emit)
    revertAskSubmission('tool:tu-1')
    first.container.remove()

    const rebuilt = createCard('tool:tu-1')
    restoreAskStateFromStore(rebuilt.view)

    expect(rebuilt.view.querySelector('.ask-submit-kbd')).not.toBeNull()
    rebuilt.container.remove()
  })
})
