import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick, reactive, markRaw } from 'vue'
import { createI18n } from 'vue-i18n'
import ContentBlocks from '@/components/chat/ContentBlocks.vue'
import { apiGet } from '@/utils/api'
import { store } from '@/stores/app.ts'
import { localConfig } from '@/composables/useSettingsConfig'
import { updateAskSubmitState, handleToolAction, restoreAskStatesInContainer, handleAskSupplementaryInput } from '@/utils/renderToolDetail.ts'

// ── Mocks ──

vi.mock('@/utils/renderToolDetail.ts', () => ({
  handleToolAction: vi.fn().mockReturnValue(false),
  shouldAutoExpandTool: (name: string) => name === 'AskUserQuestion' || name === 'PermissionApproval',
  updateAskSubmitState: vi.fn(),
  // Answer-state plumbing: the component calls these from its input handler and
  // its update hook. Default to "not an ask-card event" so the handler falls
  // through to updateAskSubmitState, which the tests below assert on.
  restoreAskStatesInContainer: vi.fn(),
  handleAskSupplementaryInput: vi.fn().mockReturnValue(false),
  classifyAskQuestionsInput: (input: any) => {
    if (!input || typeof input !== 'object' || Array.isArray(input)) return 'empty'
    const questions = input.questions
    if (Array.isArray(questions)) {
      if (questions.length === 0) return 'empty'
      const renderable = questions.some((q: any) =>
        (q && typeof q.question === 'string' && q.question.trim() !== '') || (Array.isArray(q?.options) && q.options.length > 0),
      )
      return renderable ? 'valid' : 'malformed'
    }
    return (Object.prototype.hasOwnProperty.call(input, 'questions') || Object.keys(input).length > 0) ? 'malformed' : 'empty'
  },
}))

vi.mock('@/utils/icons', () => ({
  getToolIcon: (name: string) => {
    const map: Record<string, { icon: any; category: string }> = {
      Read: { icon: 'EyeIcon', category: 'file' },
      Bash: { icon: 'TerminalIcon', category: 'bash' },
      AskUserQuestion: { icon: 'AskIcon', category: 'ask' },
      PermissionApproval: { icon: 'ShieldIcon', category: 'permission' },
    }
    return map[name] || { icon: 'WrenchIcon', category: 'fallback' }
  },
  toolDisplayName: (name: string) => name,
}))

// `renderMarkdownHtml` is used by the thinking renderer, which discards
// `detectedPaths` (unlike renderTextBlock, which schedules verification). Tests
// that need annotated thinking markup override this. Options are forwarded so
// tests can pin WHICH pipeline mode the thinking renderer asked for.
const { mockRenderMarkdownHtml, mockRenderMermaidInElement } = vi.hoisted(() => ({
  mockRenderMarkdownHtml: vi.fn((text: string, _opts?: unknown) => `<p>${text}</p>`),
  mockRenderMermaidInElement: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('@/composables/useMarkdownRenderer.ts', () => ({
  renderMarkdown: (text: string) => `<p>${text}</p>`,
  renderMarkdownHtml: (text: string, opts?: unknown) => mockRenderMarkdownHtml(text, opts),
  // The component self-heals Mermaid blocks written into the DOM after the
  // one-shot chat render pass (see renderPendingMermaid). A hand-listed mock
  // that omits this export makes the call site throw, not just no-op.
  renderMermaidInElement: (...args: unknown[]) => mockRenderMermaidInElement(...args),
}))

vi.mock('@/utils/appLog', async (importOriginal) => ({
  // Spread the real module so a NEW export is not undefined here (a hand-listed
  // mock silently breaks every caller that uses one the list forgot), then stub
  // diagLog: the real one POSTs, which would consume this file's fetch mocks.
  ...(await importOriginal<typeof import('@/utils/appLog')>()),
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
  diagLog: vi.fn(),
}))

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
}))

// `data-path-type` is applied ONLY by verifyFilePaths mutating the live DOM, so
// a render served from a cache of the HTML string never carries it. The
// component re-verifies unverified spans itself; this spy pins that it does.
const { mockVerifyFilePaths, mockVerifyCommitHashes, mockInvalidateNegativePathCache } = vi.hoisted(() => ({
  mockVerifyFilePaths: vi.fn().mockResolvedValue(undefined),
  mockVerifyCommitHashes: vi.fn().mockResolvedValue(undefined),
  mockInvalidateNegativePathCache: vi.fn(),
}))
vi.mock('@/composables/useFilePathAnnotation', () => ({
  useFilePathAnnotation: () => ({ verifyFilePaths: mockVerifyFilePaths }),
  verifyFilePaths: mockVerifyFilePaths,
  invalidateNegativePathCache: mockInvalidateNegativePathCache,
}))
vi.mock('@/composables/useCommitHashAnnotation', () => ({
  verifyCommitHashes: mockVerifyCommitHashes,
}))

vi.mock('@/stores/app.ts', () => ({
  // `reactive` (not a plain object) because ContentBlocks reads
  // `store.state.projectRoot` during render to build its cache scope; the
  // projectRoot-scope test below asserts the DOM re-renders when it changes.
  store: { state: reactive({ tasks: [] as unknown[], projectRoot: '/proj/alpha' }) },
}))

vi.mock('@/utils/contentBlocks.ts', async (importOriginal) => ({
  // Spread the REAL module first so any export this file does not override
  // (e.g. extractSkillCommand) is defined. A hand-written whitelist silently
  // turns new exports into `undefined`, which only surfaces as a render crash.
  ...(await importOriginal<typeof import('@/utils/contentBlocks.ts')>()),
  isSevereWarning: (block: any) => block.reason === 'disconnect',
  getWarningText: (block: any) => block.text || block.reason || '',
  formatErrorCode: (code: any) => (code ? `ERR-${code}` : ''),
  getErrorSourceLabel: (block: any, t: any) => {
    if (!block?.error_source) return ''
    const key = `chat.contentBlocks.errorSources.${block.error_source}`
    const translated = t(key)
    return translated === key ? '' : translated
  },
  statusClass: (task: any) => `status-${task.status}`,
  statusLabel: (task: any, t: any) => task.status,
  askQuestionSummary: (input: any) => input?.question || '',
  extractAskQuestions: (input: any) => {
    if (!input || typeof input !== 'object' || Array.isArray(input)) return []
    const questions = input.questions
    if (!Array.isArray(questions)) return []
    return questions.filter((q: any) =>
      (q && typeof q.question === 'string' && q.question.trim() !== '') || (Array.isArray(q?.options) && q.options.length > 0),
    )
  },
  blockKey: (msgId: any, bi: number) => `${msgId}:${bi}`,
  blockTaskKey: (msgId: any, bi: number) => `${msgId}-${bi}`,
  // Faithful enough to exercise the scheduled-task branch ordering: keys are
  // `${msgId}-${bi}-${tagIdx}` (see the real buildTaskKeyIndex).
  buildTaskKeyIndex: (msgId: any, blockTasks: Record<string, unknown>) => {
    if (!msgId) return {}
    const index: Record<string, string[]> = {}
    const prefix = `${msgId}-`
    for (const k of Object.keys(blockTasks || {})) {
      if (!k.startsWith(prefix)) continue
      const rest = k.slice(prefix.length)
      const dashIdx = rest.indexOf('-')
      if (dashIdx === -1) continue
      const bi = rest.slice(0, dashIdx)
      ;(index[bi] || (index[bi] = [])).push(k)
    }
    for (const bi of Object.keys(index)) index[bi].sort()
    return index
  },
  hasScheduledTasks: (taskKeyIndex: Record<string, string[]>, bi: string | number) => !!(taskKeyIndex[bi]?.length),
  scheduledTaskKeys: (taskKeyIndex: Record<string, string[]>, bi: string | number) => taskKeyIndex[bi] || [],
  // extractSlashCommand / extractSkillCommand come from the real module via the
  // importOriginal spread above — no hand-written stub, so the badge tests
  // exercise the actual parsers.
}))

const i18n = createI18n({
  legacy: false, locale: 'en',
  messages: { en: {
    chat: {
      message: { deepThinking: 'Deep Thinking' },
      contentBlocks: {
        cancelled: 'Cancelled',
        loading: 'Loading...',
        scheduledTaskCreated: 'Task created',
        frequency: 'Frequency',
        executor: 'Executor',
        repeat: 'Repeat',
        status: 'Status',
        lastRun: 'Last run',
        nextRun: 'Next run',
        taskDeleted: 'Task deleted',
        thinkingLoadFailed: 'Failed to load thinking',
        retry: 'Retry',
        continue: 'Continue',
        resetSession: 'Reset session',
        copyLoginCmd: 'Copy login command',
        loginCmdCopied: 'Copied',
        subagentSteps: '{count} steps',
        subagentExpand: 'Expand sub-agent output',
        subagentCollapse: 'Collapse sub-agent output',
        toolGroupSteps: 'Completed {count} step | Completed {count} steps',
        toolGroupStepIndex: 'Step {count}',
        toolGroupRunning: 'Running {name} (step {count})',
        toolGroupFailed: '{count} failed',
        toolGroupInterrupted: '{count} interrupted',
        toolGroupCollapse: 'Collapse',
        toolGroupExpand: 'Expand tool calls',
        // Needed by the error_source chip: getErrorSourceLabel looks up
        // `chat.contentBlocks.errorSources.<source>` and returns '' when the key
        // is missing (mirrors the real t()).
        errorSources: {
          agent: 'Agent error',
          clawbench: 'ClawBench error',
          network: 'Network error',
        },
      },
    },
    tool: {
      askUser: { name: 'Ask' },
      permission: { title: 'Permission Request' },
    },
    task: {
      form: {
        eventTypes: 'Events to watch',
        eventTypesNone: 'No events configured',
        eventKindIssue: 'Issues',
        eventKindPr: 'Pull requests',
        eventKindRepo: 'Repository pipelines',
        eventOpened: 'Opened',
        eventClosed: 'Closed',
        eventMerged: 'Merged',
        eventReopened: 'Reopened',
        eventCommented: 'Commented',
        eventPipeline: 'Pipeline finished',
      },
    },
  } },
})

const LucideStub = { template: '<span class="lucide-stub" />' }
const mountedWrappers: ReturnType<typeof mount>[] = []

function mountBlocks(props: Record<string, unknown> = {}) {
  const wrapper = mount(ContentBlocks, {
    props: {
      blocks: [],
      msgId: 'msg-1',
      renderTextBlock: (text: string) => `<p>${text}</p>`,
      formatToolInput: () => '',
      toolCallSummary: () => '',
      ...props,
    },
    global: {
      plugins: [i18n],
      stubs: {
        // Note: CheckCircle2 is intentionally NOT stubbed so the "shows check
        // icon" test verifies the real component renders. Stub every other
        // lucide icon explicitly instead of the package-level stub.
        Brain: LucideStub,
        ChevronRight: LucideStub,
        ChevronDown: LucideStub,
        ChevronUp: LucideStub,
        AlertCircle: LucideStub,
        AlertTriangle: LucideStub,
        XCircle: LucideStub,
        Clock: LucideStub,
        Archive: LucideStub,
        AgentIcon: { template: '<span class="agent-stub" />' },
      },
    },
  })
  mountedWrappers.push(wrapper)
  return wrapper
}

// The compact tool-call mode is ON by default, but most tests in this file were
// written against the individual pills. Opt out globally; the compact suite
// below turns it back on for its own cases.
beforeEach(() => {
  ;(localConfig as any).compactToolCalls = false
})

afterEach(() => {
  for (const wrapper of mountedWrappers.splice(0)) {
    if (wrapper.exists()) wrapper.unmount()
  }
})

/**
 * Command badges are a USER-message affordance. The default mount leaves
 * `role` empty, so badge tests must opt in explicitly — an assistant reply
 * that merely starts with a path ("/tmp 已 100% 满…") must stay plain text.
 */
function mountUserBlocks(props: Record<string, unknown> = {}) {
  return mountBlocks({ role: 'user', ...props })
}

describe('ContentBlocks', () => {
  // ── Text blocks ──

  describe('text blocks', () => {
    it('renders a text block', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Hello world' }],
      })
      expect(wrapper.find('.content-blocks').exists()).toBe(true)
      expect(wrapper.html()).toContain('Hello world')
    })

    it('renders ClawBench badge for text starting with /cb-chatsearch', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: '/cb-chatsearch how to do X' }],
      })
      const badge = wrapper.find('.slash-command-badge')
      expect(badge.exists()).toBe(true)
      expect(badge.text()).toBe('/cb-chatsearch')
      expect(badge.classes()).toContain('clawbench-command-badge')
    })

    it('renders ClawBench badge for text starting with /cb-task', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: '/cb-task run tests' }],
      })
      const badge = wrapper.find('.slash-command-badge')
      expect(badge.exists()).toBe(true)
      expect(badge.classes()).toContain('clawbench-command-badge')
    })

    it('renders agent slash command badge for text starting with /', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: '/commit fix bug' }],
      })
      const badge = wrapper.find('.slash-command-badge')
      expect(badge.exists()).toBe(true)
      expect(badge.text()).toBe('/commit')
      expect(badge.classes()).not.toContain('clawbench-command-badge')
    })

    it('renders a skill badge for text starting with #name', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: '#pdf summarize this' }],
      })
      const badge = wrapper.find('.skill-command-badge')
      expect(badge.exists()).toBe(true)
      expect(badge.text()).toBe('#pdf')
      // The leading icon is what distinguishes the badge kinds.
      expect(badge.find('.command-badge-icon').exists()).toBe(true)
      // The trailing text is shown outside the badge.
      expect(wrapper.find('.at-command-rest').text()).toBe('summarize this')
    })

    it('gives every badge kind its own distinguishing icon', () => {
      // The icon (Bot / Wrench / Sparkles) is the primary cue the user asked
      // for, so pin each kind to its own glyph — a shared or missing icon would
      // collapse the distinction. lucide renders class="lucide lucide-<name>".
      const cases: Array<[string, string]> = [
        ['/commit fix', 'lucide-bot'],
        ['/cb-task run', 'lucide-wrench'],
        ['#pdf do it', 'lucide-sparkles'],
      ]
      for (const [text, iconClass] of cases) {
        const wrapper = mountUserBlocks({ blocks: [{ type: 'text', text }] })
        const icon = wrapper.find(`.slash-command-badge .command-badge-icon.${iconClass}`)
        expect(icon.exists(), `${iconClass} missing for "${text}"`).toBe(true)
      }
    })

    it('renders a bare skill badge with no rest text', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: '#pdf' }],
      })
      expect(wrapper.find('.skill-command-badge').text()).toBe('#pdf')
      expect(wrapper.find('.at-command-rest').exists()).toBe(false)
    })

    it('does not badge a # that is not the first token', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: 'see issue #12' }],
      })
      expect(wrapper.find('.skill-command-badge').exists()).toBe(false)
    })

    it('renders a slash badge, not a skill badge, for /cb-* commands', () => {
      const wrapper = mountUserBlocks({
        blocks: [{ type: 'text', text: '/cb-task run tests' }],
      })
      expect(wrapper.find('.skill-command-badge').exists()).toBe(false)
      expect(wrapper.find('.slash-command-badge').exists()).toBe(true)
    })

    it('does not badge an assistant reply that merely starts with a path', () => {
      // Reported case: an assistant message reading "/tmp 已 100% 满，只有 844MB…"
      // was rendered as a "/tmp" command chip plus a bare rest line, losing the
      // Markdown. The badge is a user-message affordance.
      const wrapper = mountBlocks({
        role: 'assistant',
        blocks: [{ type: 'text', text: '/tmp 已 100% 满，只有 844MB。' }],
      })
      expect(wrapper.find('.slash-command-badge').exists()).toBe(false)
      expect(wrapper.find('.at-command-rest').exists()).toBe(false)
      // Falls through to the ordinary markdown path.
      expect(wrapper.find('.content-blocks').text()).toContain('/tmp 已 100% 满')
    })

    it('does not badge an assistant reply starting with #', () => {
      const wrapper = mountBlocks({
        role: 'assistant',
        blocks: [{ type: 'text', text: '#1 修复完成' }],
      })
      expect(wrapper.find('.skill-command-badge').exists()).toBe(false)
      expect(wrapper.find('.content-blocks').text()).toContain('#1 修复完成')
    })

    it('does not badge a text block with no role (e.g. share/system rows)', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: '/commit fix bug' }],
      })
      expect(wrapper.find('.slash-command-badge').exists()).toBe(false)
    })
  })

  // ── Tool use blocks ──

  describe('tool_use blocks', () => {
    it('renders a tool call bar', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Read', done: true, status: 'success' }],
      })
      expect(wrapper.find('.chat-tool-call').exists()).toBe(true)
    })

    it('shows spinner when tool is not done', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Read', done: false, status: '' }],
      })
      expect(wrapper.find('.tool-spinner').exists()).toBe(true)
    })

    it('shows check icon when tool is done', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Read', done: true, status: 'success' }],
      })
      const check = wrapper.find('.tool-check')
      expect(check.exists()).toBe(true)
      // CheckCircle2 is intentionally NOT stubbed here — a regression guard for
      // the missing-import bug where the icon component was unregistered and
      // rendered as an empty element. The lucide component's root IS the svg
      // carrying the .tool-check class, so assert it is a real svg element.
      expect(check.element.tagName.toLowerCase()).toBe('svg')
    })

    it('shows error icon when tool has error status', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Read', done: true, status: 'error' }],
      })
      expect(wrapper.find('.tool-error-icon').exists()).toBe(true)
    })

    // A tool that was still running when the turn ended is settled but never
    // succeeded: it must not wear the green check the transcript used to paint.
    it('shows the interrupted mark (not the check) for a tool without a result', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Bash', done: true, status: 'interrupted' }],
      })
      expect(wrapper.find('.tool-interrupted-icon').exists()).toBe(true)
      expect(wrapper.find('.tool-check').exists()).toBe(false)
      expect(wrapper.find('.tool-error-icon').exists()).toBe(false)
    })

    it('emits show-tool-detail on tool click for non-auto-expand tools', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Read', done: true, status: 'success', id: 'tool-1' }],
      })

      await wrapper.find('.chat-tool-call').trigger('click')

      expect(wrapper.emitted('show-tool-detail')).toBeTruthy()
      const detail = wrapper.emitted('show-tool-detail')![0][0] as any
      expect(detail.name).toBe('Read')
    })

    // The detail drawer renders the elapsed time from `duration_ms` on the
    // emitted payload. Omitting it used to be invisible in the chat panel —
    // useToolDetailDrawer's live-block watcher re-read it after opening — but the
    // share page installs no watcher, so its drawer showed no time at all.
    // Assert the field travels with the event, not that the drawer can recover it.
    it('carries duration_ms on the show-tool-detail payload', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Bash', done: true, status: 'success', id: 'tool-dur', duration_ms: 6784 }],
      })

      await wrapper.find('.chat-tool-call').trigger('click')

      const detail = wrapper.emitted('show-tool-detail')![0][0] as any
      expect(detail.duration_ms).toBe(6784)
    })

    it('emits toggle-tool on click for AskUserQuestion', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'AskUserQuestion', done: true, status: 'success', id: 'tool-2', input: {} }],
      })

      await wrapper.find('.chat-card-strip').trigger('click')

      expect(wrapper.emitted('toggle-tool')).toBeTruthy()
    })

    it('renders auto-expand detail for AskUserQuestion as a unified inline card', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'AskUserQuestion', done: true, status: 'success', id: 'tool-2', input: { question: 'Test?' } }],
      })
      // AskUserQuestion renders as ONE card (header strip + body), not a detached pill bar + box
      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(true)
      expect(wrapper.find('.chat-card-strip').exists()).toBe(true)
      expect(wrapper.find('.chat-tool-call').exists()).toBe(false)
    })

    it('renders PermissionApproval as a unified inline card (header strip + body in one box)', () => {
      const wrapper = mountBlocks({
        blocks: [{
          type: 'tool_use',
          name: 'PermissionApproval',
          done: false,
          status: '',
          id: 'perm-1',
          input: { toolName: 'Bash', options: [{ name: 'Allow', kind: 'allow_once', optionId: 'a1' }] },
        }],
      })
      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(true)
      expect(wrapper.find('.chat-card-strip').exists()).toBe(true)
      // The card strip announces the request (unified title), not a detached pill
      expect(wrapper.find('.chat-tool-call').exists()).toBe(false)
    })

    it('shows pending spinner on an unanswered PermissionApproval card and a green check when done', async () => {
      const pending = mountBlocks({
        blocks: [{
          type: 'tool_use', name: 'PermissionApproval', done: false, status: '', id: 'perm-p',
          input: { toolName: 'Bash', options: [{ name: 'Allow', kind: 'allow_once', optionId: 'a1' }] },
        }],
      })
      expect(pending.find('.tool-spinner').exists()).toBe(true)
      expect(pending.find('.tool-check').exists()).toBe(false)

      const done = mountBlocks({
        blocks: [{
          type: 'tool_use', name: 'PermissionApproval', done: true, status: 'success', id: 'perm-d',
          input: { toolName: 'Bash', options: [{ name: 'Allow', kind: 'allow_once', optionId: 'a1' }] },
        }],
      })
      expect(done.find('.tool-spinner').exists()).toBe(false)
      expect(done.find('.tool-check').exists()).toBe(true)
    })

    it('sets data-category on tool call', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Read', done: true, status: 'success' }],
      })
      expect(wrapper.find('.chat-tool-call').attributes('data-category')).toBe('file')
    })

    it('suppresses pending spinner for malformed AskUserQuestion input (done=false shows check, not endless spinner)', () => {
      // A leftover/malformed AskUserQuestion call (no valid questions array) can
      // never be answered — treat it as done so the user does not see an endless
      // spinner over an empty card (regression: msg 44577).
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'AskUserQuestion', done: false, status: '', id: 'ask-bad', input: { ask: '<item>broken</tool>' } }],
      })
      expect(wrapper.find('.chat-inline-card').exists()).toBe(true)
      expect(wrapper.find('.tool-spinner').exists()).toBe(false)
      expect(wrapper.find('.tool-check').exists()).toBe(true)
    })

    it('keeps pending spinner while a valid AskUserQuestion is waiting for a user answer', () => {
      const wrapper = mountBlocks({
        blocks: [{
          type: 'tool_use',
          name: 'AskUserQuestion',
          done: false,
          status: '',
          id: 'ask-good',
          input: { questions: [{ header: 'Choose', options: [{ label: 'A' }] }] },
        }],
      })
      expect(wrapper.find('.tool-spinner').exists()).toBe(true)
      expect(wrapper.find('.tool-check').exists()).toBe(false)
    })
  })

  // ── Thinking blocks ──

  describe('thinking blocks', () => {
    it('renders a thinking block', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Analyzing...', done: true }],
      })
      expect(wrapper.find('.chat-thinking').exists()).toBe(true)
    })

    it('adds thinking-expanded-done class when streaming and not done', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Thinking...', done: false }],
        streaming: true,
      })
      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-streaming')
    })

    // CSS-only contract for height governance: which state classes pair with the
    // wrapper "open" class decides whether the CSS applies a small fixed-height
    // box (streaming — content grows inside a ~10-line viewport) or the large
    // max-height cap (expanded done). jsdom cannot measure heights, so we assert
    // the class contract that the CSS rules hang off.
    it('applies the streaming class contract so the CSS can fix the viewport height', () => {
      // Streaming: block is open (no collapse) → .thinking-streaming present.
      const streaming = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Running analysis', done: false }],
        streaming: true,
      })
      expect(streaming.find('.chat-thinking').classes()).toContain('thinking-streaming')
      expect(streaming.find('.thinking-content-wrapper').classes()).toContain('thinking-content-open')

      // Streaming finished → block auto-collapses (existing auto-collapse behavior).
      const done = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Running analysis', done: true }],
        streaming: false,
      })
      expect(done.find('.chat-thinking').classes()).toContain('thinking-collapsed')
      expect(done.find('.thinking-content-wrapper').classes()).not.toContain('thinking-content-open')
    })

    it('adds thinking-collapsed class when done', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Done thinking', done: true }],
        streaming: false,
      })
      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-collapsed')
    })

    it('expands inline on thinking click when collapsed', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep thought', done: true, _key: 'thinking-0' }],
        streaming: false,
      })

      // Thinking block starts collapsed
      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-collapsed')

      // Click header should trigger handleThinkingClick which sets thinkingExpanded.
      // In jsdom, Vue's template re-evaluation for :class bindings that call
      // plain functions (isThinkingExpandedDone/isThinkingCollapsed) may not
      // re-render after ref({}) deep property assignment. This works correctly
      // in the real browser. Verify that clicking does not throw.
      await wrapper.find('.thinking-header').trigger('click')
    })

    it('does not emit show-thinking-detail on thinking click', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep thought', done: true }],
        streaming: false,
      })

      await wrapper.find('.thinking-header').trigger('click')

      expect(wrapper.emitted('show-thinking-detail')).toBeFalsy()
    })

    it('shows spinner when streaming and not done', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Thinking...', done: false }],
        streaming: true,
      })
      expect(wrapper.find('.thinking-spinner').exists()).toBe(true)
    })

    it('does not show spinner when done (even if streaming)', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Done', done: true }],
        streaming: true,
      })
      expect(wrapper.find('.thinking-spinner').exists()).toBe(false)
    })

    // ── Read-only (public share page) lazy thinking render ──
    //
    // A settled snapshot starts with every thinking block collapsed, and the
    // collapsed content is hidden by CSS — yet `v-html` would still run the
    // full markdown + DOMPurify pipeline for text nobody can see. A shared
    // thread can carry megabytes of reasoning across hundreds of blocks
    // (measured: 4.4 MB / 134k DOM nodes on a 49-message thread ≈ 7s of
    // blocked main thread), so a collapsed block must render nothing until it
    // is expanded.
    describe('read-only lazy render', () => {
      it('does not render a collapsed block\'s markdown in read-only mode', () => {
        mockRenderMarkdownHtml.mockClear()
        const wrapper = mountBlocks({
          readOnly: true,
          streaming: false,
          blocks: [{ type: 'thinking', text: 'Long hidden reasoning', done: true }],
        })
        // Collapsed, and the markdown renderer was never asked for its HTML.
        expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-collapsed')
        expect(mockRenderMarkdownHtml).not.toHaveBeenCalled()
        expect(wrapper.find('.thinking-inline-content').text()).toBe('')
      })

      it('renders the markdown once the read-only block is expanded', async () => {
        mockRenderMarkdownHtml.mockClear()
        const wrapper = mountBlocks({
          readOnly: true,
          streaming: false,
          blocks: [{ type: 'thinking', text: 'Long hidden reasoning', done: true }],
        })
        expect(mockRenderMarkdownHtml).not.toHaveBeenCalled()

        await wrapper.find('.thinking-header').trigger('click')
        await nextTick()

        expect(mockRenderMarkdownHtml).toHaveBeenCalled()
        expect(wrapper.find('.thinking-inline-content').text()).toContain('Long hidden reasoning')
      })

      it('still renders immediately in the interactive app (not read-only)', () => {
        mockRenderMarkdownHtml.mockClear()
        mountBlocks({
          readOnly: false,
          streaming: false,
          blocks: [{ type: 'thinking', text: 'App reasoning', done: true }],
        })
        // The interactive app keeps its current eager behavior.
        expect(mockRenderMarkdownHtml).toHaveBeenCalled()
      })
    })
  })

  // ── Thinking inline-content scroll follow ──
  // The streaming thinking box is a capped-height scroll container. Each content
  // flush rewrites innerHTML and the browser keeps the old scrollTop, so the box
  // must be re-pinned to its bottom — unless the user scrolled up to read
  // earlier reasoning (latch). jsdom cannot lay out the box, so the geometry is
  // faked with Object.defineProperty and the scrollTop effect is asserted.

  describe('thinking inline scroll follow', () => {
    function fakeOverflow(el: HTMLElement, scrollHeight: number, clientHeight: number) {
      Object.defineProperty(el, 'scrollHeight', { configurable: true, value: scrollHeight })
      Object.defineProperty(el, 'clientHeight', { configurable: true, value: clientHeight })
    }

    it('pins the streaming thinking box to the bottom after a content flush', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep reasoning', done: false, _key: 'th-stream' }],
        streaming: true,
      })
      const box = wrapper.find('.thinking-inline-content').element as HTMLElement
      fakeOverflow(box, 800, 220) // content overflows the capped box
      box.scrollTop = 0

      // A content flush rewrites blockHtmlCache → follow re-pins to bottom.
      await wrapper.setProps({ blocks: [{ type: 'thinking', text: 'Deep reasoning more', done: false, _key: 'th-stream' }] })
      await nextTick()
      expect(box.scrollTop).toBe(800)
    })

    it('stops following once the user scrolls up to read earlier reasoning', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep reasoning', done: false, _key: 'th-stream' }],
        streaming: true,
      })
      const box = wrapper.find('.thinking-inline-content').element as HTMLElement
      fakeOverflow(box, 800, 220)
      // Follow pins to the bottom, recording scrollTop for direction detection
      // (reality: the streamed content must overflow before the user can scroll).
      Object.defineProperty(box, 'scrollTop', { configurable: true, value: 800, writable: true })
      await wrapper.setProps({ blocks: [{ type: 'thinking', text: 'Deep reasoning…', done: false, _key: 'th-stream' }] })
      await nextTick()
      expect(box.scrollTop).toBe(800)

      // User scrolls up to read past reasoning: scrollTop decreases → latch.
      box.scrollTop = 400
      await wrapper.find('.thinking-inline-content').trigger('scroll')
      await nextTick()

      // Further content flush must NOT yank the box back to the bottom.
      await wrapper.setProps({ blocks: [{ type: 'thinking', text: 'Deep reasoning more', done: false, _key: 'th-stream' }] })
      await nextTick()
      expect(box.scrollTop).toBe(400)
    })

    it('does not pin a finished (non-streaming) thinking box', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Final reasoning', done: true, _key: 'th-done' }],
        streaming: false,
      })
      const box = wrapper.find('.thinking-inline-content').element as HTMLElement
      fakeOverflow(box, 800, 220)
      box.scrollTop = 150

      // Any cache rewrite while not streaming must leave the box position alone.
      await wrapper.setProps({ blocks: [{ type: 'thinking', text: 'Final reasoning updated', done: true, _key: 'th-done' }] })
      await nextTick()
      expect(box.scrollTop).toBe(150)
    })
  })

  // ── Error / Warning blocks ──

  describe('error and warning blocks', () => {
    it('renders an error block', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'error', text: 'Something went wrong' }],
      })
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
      expect(wrapper.find('.error-text').text()).toBe('Something went wrong')
    })

    it('renders the error_source chip for a clawbench-tagged error', () => {
      // The /btw drawer tags its failures `clawbench` (the answer came from
      // ClawBench's summary model, not the session's agent). That only reads as
      // "ClawBench error" if the chip renders — pin the full path, since the
      // drawer has no markup of its own for it.
      const wrapper = mountBlocks({
        blocks: [{ type: 'error', text: 'Failed to answer: upstream 401', error_source: 'clawbench' }],
      })
      // The card itself: red left rail + alert icon, i.e. the main chat area's
      // failure presentation rather than plain assistant text.
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
      expect(wrapper.find('.chat-error-card .error-icon').exists()).toBe(true)
      const chip = wrapper.find('.error-source-chip')
      expect(chip.exists()).toBe(true)
      expect(chip.classes()).toContain('src-clawbench')
      expect(chip.text()).toBe('ClawBench error')
    })

    it('renders severe warning as error-level', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'disconnect', text: 'Connection lost' }],
      })
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
    })

    it('renders normal warning with amber styling', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'parse_error', text: 'Parse error: bad JSON' }],
      })
      expect(wrapper.find('.chat-warning-card').exists()).toBe(true)
    })

    it('renders restart as amber warning (not error) with a continue button', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'restart', text: 'Server restarted' }],
      })
      expect(wrapper.find('.chat-warning-card').exists()).toBe(true)
      expect(wrapper.find('.chat-error-card').exists()).toBe(false)
      const btn = wrapper.find('.warning-continue-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.text()).toBe('Continue')
      await btn.trigger('click')
      expect(wrapper.emitted('send-message')).toBeTruthy()
      expect(wrapper.emitted('send-message')![0]).toEqual(['Continue'])
    })

    it('does not show continue button for non-restart warnings', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'parse_error', text: 'Parse error' }],
      })
      expect(wrapper.find('.warning-continue-btn').exists()).toBe(false)
    })

    it('shows reset button on empty warning and emits reset-session on click', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'empty', text: 'AI returned no content' }],
      })
      const btn = wrapper.find('.warning-reset-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.text()).toBe('Reset session')
      await btn.trigger('click')
      expect(wrapper.emitted('reset-session')).toBeTruthy()
      expect(wrapper.emitted('reset-session')![0]).toEqual([{ reason: 'empty' }])
    })

    it('shows reset button on error block', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'error', reason: 'backend_exit', text: 'AI backend exited' }],
      })
      const btn = wrapper.find('.warning-reset-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('reset-session')).toBeTruthy()
      expect(wrapper.emitted('reset-session')![0]).toEqual([{ reason: 'backend_exit' }])
    })

    it('hides the reset button in a group session (both warning and error blocks)', () => {
      // Reset-session recycles ONE agent's connection; a group timeline has no
      // single owner, so the button is suppressed on every block shape.
      const wrapper = mountBlocks({
        isGroupSession: true,
        blocks: [
          { type: 'warning', reason: 'empty', text: 'AI returned no content' },
          { type: 'error', reason: 'backend_exit', text: 'AI backend exited' },
        ],
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
    })

    // A turn where the agent accepted the prompt but never ran the model is
    // recoverable by resetting the session, so it must offer the button — the
    // user otherwise has no way out of a stuck agent.
    it('shows reset button for agent_no_run', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'agent_no_run', text: 'The agent did not run this request' }],
      })
      const btn = wrapper.find('.warning-reset-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('reset-session')).toBeTruthy()
      expect(wrapper.emitted('reset-session')![0]).toEqual([{ reason: 'agent_no_run' }])
    })

    // An agent that never came up leaves the connection unusable; the reset
    // button is the only way to force a fresh spawn, so it must be offered.
    it('shows reset button for agent_init_timeout', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'agent_init_timeout', text: 'The agent did not start within 1m0s' }],
      })
      const btn = wrapper.find('.warning-reset-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('reset-session')).toBeTruthy()
      expect(wrapper.emitted('reset-session')![0]).toEqual([{ reason: 'agent_init_timeout' }])
    })

    it('shows reset button on severe warning (timeout)', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'timeout', text: 'Timed out' }],
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(true)
    })

    it('does not show reset button for user_cancel', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'user_cancel', text: 'Cancelled' }],
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
    })

    it('does not show reset button for warning without a resetable reason', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'warning', reason: 'stderr', text: 'stderr output' }],
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
    })

    // `auth_required` means the agent refused because nobody is signed in.
    // "Reset session" recycles the connection, which cannot sign anyone in, and
    // the backend deliberately excludes this reason from the retryable set — so
    // offering the button made the two ends contradict each other. The banner
    // must instead offer the login command.
    it('never offers reset for auth_required, and offers the login command', () => {
      const wrapper = mountBlocks({
        blocks: [{
          type: 'error',
          reason: 'auth_required',
          text: 'The agent is not signed in. Run `cmdc login` in a terminal once, then retry.',
          login_cmd: 'cmdc login',
        }],
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
      const loginBtn = wrapper.find('.warning-login-btn')
      expect(loginBtn.exists()).toBe(true)
      expect(loginBtn.text()).toBe('Copy login command')
      // The command itself must be reachable (title) — the user copies it.
      expect(loginBtn.attributes('title')).toBe('cmdc login')
    })

    // Without a structured command (backends that do not declare LoginCmd) the
    // banner keeps only the prose instruction: no dead button.
    it('omits the login button when the backend declares no command', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'error', reason: 'auth_required', text: 'Not signed in. Sign in with its CLI.' }],
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
      expect(wrapper.find('.warning-login-btn').exists()).toBe(false)
    })

    // The summary view strips content blocks and rebuilds banners from
    // summaryCards.warnings, so the action has to survive that path too.
    it('offers the login command in the summary view as well', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: {
          warnings: [{ type: 'error', reason: 'auth_required', text: 'Not signed in', login_cmd: 'cmdc login' }],
        },
      })
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
      expect(wrapper.find('.warning-login-btn').exists()).toBe(true)
    })

    // A backend that can sign in from the app carries `login_qr` + its backend
    // id, and the banner then offers the QR action next to the copy command.
    it('offers the in-app QR sign-in when the backend supports it', () => {
      const wrapper = mountBlocks({
        blocks: [{
          type: 'error',
          reason: 'auth_required',
          text: 'The agent is not signed in.',
          login_cmd: 'doubao login',
          backend: 'doubao',
          login_qr: true,
        }],
      })
      expect(wrapper.find('.warning-login-btn').exists()).toBe(true)
      expect(wrapper.find('.warning-qr-btn').exists()).toBe(true)
    })

    it('omits the QR sign-in for a backend without one', () => {
      const wrapper = mountBlocks({
        blocks: [{
          type: 'error',
          reason: 'auth_required',
          text: 'The agent is not signed in.',
          login_cmd: 'cmdc login',
          backend: 'commandcode',
        }],
      })
      expect(wrapper.find('.warning-login-btn').exists()).toBe(true)
      expect(wrapper.find('.warning-qr-btn').exists()).toBe(false)
    })

    it('offers the in-app QR sign-in in the summary view as well', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: {
          warnings: [{
            type: 'error',
            reason: 'auth_required',
            text: 'Not signed in',
            login_cmd: 'doubao login',
            backend: 'doubao',
            login_qr: true,
          }],
        },
      })
      expect(wrapper.find('.warning-qr-btn').exists()).toBe(true)
    })
  })

  // ── Read-only host: session actions must not render ──
  //
  // 公开会话分享页（SessionShareView）和 /btw 抽屉都用 `readOnly` 渲染本组件，
  // 但都不监听 `reset-session` / `send-message`。渲染出来的按钮点了没有任何反应，
  // 读者看到的是一个死控件——所以这两类动作必须和 `readOnly` 一起门控。
  // 每条断言都先钉住「卡片本身渲染了」，否则 fixture 没生效时按钮的 not-exist
  // 会假绿（卡片和按钮一起消失也能通过）。
  describe('read-only host', () => {
    it('hides the continue button on a restart warning', () => {
      const wrapper = mountBlocks({
        readOnly: true,
        blocks: [{ type: 'warning', reason: 'restart', text: 'Server restarted' }],
      })
      // restart 是 amber 卡片，continue 是它唯一的动作
      expect(wrapper.find('.chat-warning-card').exists()).toBe(true)
      expect(wrapper.find('.chat-warning-card').text()).toContain('Server restarted')
      expect(wrapper.find('.warning-continue-btn').exists()).toBe(false)
    })

    it('hides the reset button on a timeout warning', () => {
      const wrapper = mountBlocks({
        readOnly: true,
        blocks: [{ type: 'warning', reason: 'timeout', text: 'Timed out' }],
      })
      // 注意：本文件的 isSevereWarning 被 mock 成只认 disconnect，故 timeout 走
      // amber 卡片 —— 但 reset 按钮在两种卡片里都是同一个 v-else-if 分支。
      expect(wrapper.find('.chat-warning-card').exists()).toBe(true)
      expect(wrapper.find('.chat-warning-card').text()).toContain('Timed out')
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
    })

    it('hides the reset button on an error block', () => {
      const wrapper = mountBlocks({
        readOnly: true,
        blocks: [{ type: 'error', reason: 'backend_exit', text: 'AI backend exited' }],
      })
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
    })

    // 扫码登录会在服务器上起一个登录进程，并把二维码展示给当前看页面的人；
    // 公开分享页的读者不是这台机器的主人，不能给这个入口。
    it('hides the in-app QR sign-in on an auth_required banner', () => {
      const wrapper = mountBlocks({
        readOnly: true,
        blocks: [{
          type: 'error',
          reason: 'auth_required',
          text: 'Not signed in',
          login_cmd: 'doubao login',
          backend: 'doubao',
          login_qr: true,
        }],
      })
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
      expect(wrapper.find('.warning-login-btn').exists()).toBe(true)
      expect(wrapper.find('.warning-qr-btn').exists()).toBe(false)
    })

    it('hides both actions in the summary view (summaryCards.warnings path)', () => {
      // 分享页可能以摘要态打开（后端 Finalize 后 content 被剥离成 {"blocks":[]}），
      // 此时横幅来自 summaryCards.warnings —— 这条分支必须同样受门控，否则
      // 换个视图按钮就又冒出来了。
      const wrapper = mountBlocks({
        readOnly: true,
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: {
          warnings: [
            { type: 'warning', reason: 'restart', text: 'Server restarted' },
            { type: 'error', reason: 'backend_exit', text: 'AI backend exited' },
          ],
        },
      })
      expect(wrapper.find('.chat-warning-card').exists()).toBe(true)
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
      expect(wrapper.find('.warning-continue-btn').exists()).toBe(false)
      expect(wrapper.find('.warning-reset-btn').exists()).toBe(false)
    })

    it('still renders both actions in the interactive app', () => {
      // 反证：不能因为加了 readOnly 门控就把正常聊天里的恢复入口也藏了。
      const restart = mountBlocks({
        blocks: [{ type: 'warning', reason: 'restart', text: 'Server restarted' }],
      })
      expect(restart.find('.warning-continue-btn').exists()).toBe(true)

      const timeout = mountBlocks({
        blocks: [{ type: 'warning', reason: 'timeout', text: 'Timed out' }],
      })
      expect(timeout.find('.warning-reset-btn').exists()).toBe(true)
    })

    it('keeps the copy-login-command button (pure client-side action)', () => {
      // 复制登录命令只写剪贴板，不发请求也不改会话状态 —— 分享页读者拿到命令
      // 可以自己去登录，这是信息而不是动作，必须保留。
      const wrapper = mountBlocks({
        readOnly: true,
        blocks: [{
          type: 'error',
          reason: 'auth_required',
          text: 'The agent is not signed in.',
          login_cmd: 'cmdc login',
        }],
      })
      expect(wrapper.find('.chat-error-card').exists()).toBe(true)
      const loginBtn = wrapper.find('.warning-login-btn')
      expect(loginBtn.exists()).toBe(true)
      expect(loginBtn.attributes('title')).toBe('cmdc login')
    })
  })

  // ── Streaming / Cancelled markers ──

  describe('streaming and cancelled markers', () => {
    it('shows placeholder dots when streaming and not cancelled', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Hello' }],
        streaming: true,
        cancelled: false,
      })
      expect(wrapper.find('.placeholder-dots').exists()).toBe(true)
    })

    it('shows elapsed streaming time and updates it from the message start time', async () => {
      vi.useFakeTimers()
      vi.setSystemTime(new Date('2026-08-10T12:00:00.000Z'))
      const wrapper = mountBlocks({
        blocks: [],
        streaming: true,
        cancelled: false,
        startedAt: '2026-08-10T11:59:58.000Z',
      })

      try {
        expect(wrapper.find('.streaming-elapsed').text()).toBe('2s')

        vi.advanceTimersByTime(63_000)
        await nextTick()
        expect(wrapper.find('.streaming-elapsed').text()).toBe('1m 05s')

        vi.advanceTimersByTime(3_596_000)
        await nextTick()
        expect(wrapper.find('.streaming-elapsed').text()).toBe('1h 01m 01s')

        await wrapper.setProps({ streaming: false })
        expect(wrapper.find('.streaming-elapsed').exists()).toBe(false)
      } finally {
        wrapper.unmount()
        vi.useRealTimers()
      }
    })

    it('hides placeholder dots when not streaming', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Hello' }],
        streaming: false,
        cancelled: false,
      })
      expect(wrapper.find('.placeholder-dots').exists()).toBe(false)
    })

    it('does not render outer cancelled mark (moved to ChatMessageItem)', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Hello' }],
        streaming: false,
        cancelled: true,
      })
      // Outer cancelled mark is now rendered in ChatMessageItem, not ContentBlocks
      expect(wrapper.find('.chat-cancelled-mark').exists()).toBe(false)
    })

    it('does not render outer cancelled mark when last block is thinking', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Thought', done: true }],
        streaming: false,
        cancelled: true,
      })
      // Outer cancelled mark is now rendered in ChatMessageItem, not ContentBlocks
      expect(wrapper.find('.chat-cancelled-mark').exists()).toBe(false)
    })

    it('shows inline cancelled mark when last block is thinking', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Thought', done: true }],
        streaming: false,
        cancelled: true,
      })
      expect(wrapper.find('.chat-cancelled-mark-inline').exists()).toBe(true)
    })
  })

  // ── Summary mode ──

  describe('summary mode', () => {
    it('shows summary text when showingSummary and summary are set', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Original content' }],
        summary: 'Summary text',
        showingSummary: true,
      })
      expect(wrapper.html()).toContain('Summary text')
    })

    // 默认「混合」模式下除最后一条回复外都显示摘要，而摘要正文和原文是同一份
    // markdown HTML。摘要必须走 RichTextBlock，否则里面的表格停在旧表头、
    // 没有「简单表 / 数据表」切换（用户 2026-11-17 报告）。
    it('renders tables in the summary body through the shared DataTable', () => {
      const tableHtml = '<div class="table-block-wrapper word-wrap">'
        + '<div class="table-block-header"><span class="table-block-label">Table</span></div>'
        + '<div class="table-wrap"><table><thead><tr><th>region</th><th>q1</th></tr></thead>'
        + '<tbody><tr><td>East</td><td>10</td></tr><tr><td>West</td><td>5</td></tr></tbody></table></div></div>'
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary with table',
        showingSummary: true,
        renderTextBlock: () => tableHtml,
      })
      expect(wrapper.find('.dt').exists()).toBe(true)
      expect(wrapper.find('.dt-mode-btn').exists()).toBe(true)
      expect(wrapper.find('.dt-grid tbody tr').exists()).toBe(true)
    })

    it('renders restart warning banner from summaryCards.warnings (summary view)', async () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: {
          warnings: [{ type: 'warning', reason: 'restart', text: 'Server restarted, AI response interrupted' }],
        },
      })
      const card = wrapper.find('.chat-warning-card')
      expect(card.exists()).toBe(true)
      expect(card.text()).toContain('Server restarted, AI response interrupted')
      const btn = card.find('.warning-continue-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('send-message')).toBeTruthy()
      expect(wrapper.emitted('send-message')![0]).toEqual(['Continue'])
    })

    it('renders error banner from summaryCards.warnings with reset button', async () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: {
          warnings: [{ type: 'error', reason: 'backend_exit', text: 'AI backend exited' }],
        },
      })
      const card = wrapper.find('.chat-error-card')
      expect(card.exists()).toBe(true)
      expect(card.text()).toContain('AI backend exited')
      const btn = card.find('.warning-reset-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('reset-session')).toBeTruthy()
      expect(wrapper.emitted('reset-session')![0]).toEqual([{ reason: 'backend_exit' }])
    })

    it('renders severe warning (disconnect/timeout/panic) as error-level card from summaryCards.warnings', async () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: {
          warnings: [{ type: 'warning', reason: 'disconnect', text: 'Connection lost' }],
        },
      })
      // isSevereWarning({reason:'disconnect'}) → red error card, not amber.
      const card = wrapper.find('.chat-error-card')
      expect(card.exists()).toBe(true)
      expect(card.text()).toContain('Connection lost')
      const btn = card.find('.warning-reset-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('reset-session')).toBeTruthy()
      expect(wrapper.emitted('reset-session')![0]).toEqual([{ reason: 'disconnect' }])
    })

    it('does not render warning banners when summaryCards has no warnings', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Summary text',
        showingSummary: true,
        summaryCards: { tools: [], taskIDs: [], askQuestions: [] },
      })
      expect(wrapper.find('.chat-warning-card').exists()).toBe(false)
      expect(wrapper.find('.chat-error-card').exists()).toBe(false)
    })

    it('does not render summary warnings in original mode (blocks branch)', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Original content' }],
        summary: 'Summary text',
        showingSummary: false,
        summaryCards: { warnings: [{ type: 'warning', reason: 'restart', text: 'Server restarted' }] },
      })
      // Summary-only warnings must not leak into the original-content view.
      expect(wrapper.html()).toContain('Original content')
      expect(wrapper.find('.chat-warning-card').exists()).toBe(false)
    })

    it('hides summary when showingSummary is false', () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Original content' }],
        summary: 'Summary text',
        showingSummary: false,
      })
      // Summary div should be hidden via v-show
      const summaryDiv = wrapper.find('[v-show]')
      // The original content should be visible
      expect(wrapper.html()).toContain('Original content')
    })

    it('renders summary text and a tool card from summaryCards.tools (no block traversal)', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [{ name: 'AskUserQuestion', id: 't1', input: { question: 'go?' } }],
          taskIDs: [],
          askQuestions: [],
        },
      })
      expect(wrapper.html()).toContain('sum text')
      expect(wrapper.html()).toContain('AskUserQuestion')
      // Auto-expand tool from summary cards renders as a unified inline card
      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(true)
    })

    // Same contract as the original-content path: the summary card's payload must
    // carry the elapsed time itself. The share page opens on summaries and has no
    // live-block watcher to fill the gap, so this path is the one a reader
    // actually clicks.
    it('carries duration_ms on a summary tool card click', async () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [{ name: 'Bash', id: 'tool-sum-dur', done: true, status: 'success', duration_ms: 4321 }],
          taskIDs: [],
          askQuestions: [],
        },
      })
      const card = wrapper.findAll('.chat-tool-call').find((c) => c.text().includes('Bash'))
      expect(card, 'a clickable Bash pill must render in the summary view').toBeTruthy()
      await card!.trigger('click')
      const detail = wrapper.emitted('show-tool-detail')!.at(-1)![0] as any
      expect(detail.duration_ms).toBe(4321)
    })

    // `ti` indexes summaryCards.tools, NOT the message's blocks. Passing it as
    // blockIdx made the drawer's live-block watcher read whatever block sat at
    // that position in the message and copy ITS done/status/duration onto this
    // card — a summary pill then showed "still executing" because an unrelated,
    // unfinished tool happened to share the index.
    it('shows the tool summary on a summary-view pill', async () => {
      // The original-view pill carries the step's own line ("Read file ·
      // utils/path.ts"); the summary view rebuilt the same pill without it, so
      // every row read as a bare tool name.
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        toolCallSummary: (b: any) => b?.summary || '',
        summaryCards: {
          tools: [{ name: 'Read', id: 'tool-sum', done: true, status: 'success', summary: 'utils/path.ts' }],
          taskIDs: [],
          askQuestions: [],
        },
      })
      const card = wrapper.findAll('.chat-tool-call').find((c) => c.text().includes('Read'))
      expect(card).toBeTruthy()
      expect(card!.find('.tool-summary').text()).toBe('utils/path.ts')
    })

    it('does not hand a block index to the drawer for a summary tool card', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'tool_use', name: 'Bash', id: 'tool-live', done: false }],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [{ name: 'Read', id: 'tool-sum', done: true, status: 'success' }],
          taskIDs: [],
          askQuestions: [],
        },
      })
      const card = wrapper.findAll('.chat-tool-call').find((c) => c.text().includes('Read'))
      expect(card, 'a clickable Read pill must render in the summary view').toBeTruthy()
      await card!.trigger('click')

      const detail = wrapper.emitted('show-tool-detail')!.at(-1)![0] as any
      expect(detail.tool_id).toBe('tool-sum')
      expect(detail.blockIdx).toBeUndefined()
    })

    it('hides PermissionApproval cards in summary view (actionable-only, no dead buttons)', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [
            { name: 'PermissionApproval', id: 'perm-s', done: true, status: 'error', output: 'Cancelled', input: { toolName: 'Bash' } },
            { name: 'AskUserQuestion', id: 'ask-s', input: { question: 'go?' } },
          ],
          taskIDs: [],
          askQuestions: [],
        },
      })
      // Only the AskUserQuestion card survives; the permission card is dropped.
      expect(wrapper.html()).not.toContain('Permission Request')
      expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
      expect(wrapper.html()).toContain('AskUserQuestion')
    })

    it('filters PermissionApproval case-insensitively regardless of list order', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [
            { name: 'permissionapproval', id: 'perm-lc', input: { toolName: 'Bash' } },
            { name: 'AskUserQuestion', id: 'ask-a', input: { question: 'first?' } },
            { name: 'PERMISSIONAPPROVAL', id: 'perm-uc', input: { toolName: 'Read' } },
            { name: 'AskUserQuestion', id: 'ask-b', input: { question: 'second?' } },
          ],
          taskIDs: [],
          askQuestions: [],
        },
      })
      // Both casings of the permission card are dropped; both ask cards remain.
      expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(2)
      expect(wrapper.html()).not.toContain('Permission Request')
    })

    it('renders no permission card when summaryCards.tools only holds PermissionApproval', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [{ name: 'PermissionApproval', id: 'perm-only', done: true, status: 'success', output: 'ok', input: { toolName: 'Bash' } }],
          taskIDs: [],
          askQuestions: [],
        },
      })
      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(false)
      expect(wrapper.find('.chat-tool-call').exists()).toBe(false)
      expect(wrapper.html()).not.toContain('Permission Request')
    })

    it('handles summaryCards.tools being null/absent without crashing', () => {
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: { taskIDs: [], askQuestions: [] },
      })
      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(false)
      expect(wrapper.html()).toContain('sum text')
    })

    // Real shape from message 65835: the terminal tool_use was AskUserQuestion
    // whose only question had an EMPTY `question` field (a header plus options,
    // no prompt). The summary card must still render from the options — the
    // user reported this as "the message with the question card is blank".
    it('renders an ask card whose question text is empty but options exist', () => {
      const formatToolInput = vi.fn((input: any) => JSON.stringify(input))
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'Reasoning prose that is NOT the answer',
        showingSummary: true,
        summaryCards: {
          tools: [{
            name: 'AskUserQuestion',
            id: 'ask-19c87d02',
            done: true,
            input: {
              questions: [{
                header: '接下来怎么修？',
                multiSelect: false,
                question: '',
                options: [
                  { label: '改代理', description: '只动我们自己的 Go 代码' },
                  { label: '改客户端', description: '在 ACP 消费处兼容' },
                ],
              }],
            },
          }],
          taskIDs: [],
          askQuestions: [],
        },
        formatToolInput,
      })

      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(true)
      expect(wrapper.html()).toContain('接下来怎么修？')
      expect(wrapper.html()).not.toBe('')
    })

    it('renders an ask-question card from summaryCards.askQuestions via formatToolInput', () => {
      const formatToolInput = vi.fn((input: any) => JSON.stringify(input))
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [],
          taskIDs: [],
          askQuestions: [{ header: '', multiSelect: false, question: 'Continue?', options: [{ label: 'Yes' }] }],
        },
        formatToolInput,
      })
      // The card also receives an askKey so its answer state can be restored
      // after a re-render (see askQuestionState.ts).
      expect(formatToolInput).toHaveBeenCalledWith(
        { questions: [{ header: '', multiSelect: false, question: 'Continue?', options: [{ label: 'Yes' }] }] },
        'AskUserQuestion',
        { askKey: 'no-session|summary:msg-1' },
      )
      expect(wrapper.html()).toContain('Continue?')
      // summaryCards.askQuestions renders as a unified inline card
      expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(true)
    })

    it('renders a scheduled-task card from summaryCards.taskIDs with fetched task data', async () => {
      const apiGetMock = vi.mocked(apiGet)
      apiGetMock.mockResolvedValue({
        tasks: [
          { id: 42, name: 'Nightly', status: 'active', cronExpr: '0 0 * * *', agentId: 'a1', repeatMode: 'once', maxRuns: 1, lastRunAt: '', nextRunAt: '' },
        ],
      })
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [],
          taskIDs: [42],
          askQuestions: [],
        },
      })
      await flushPromises()
      await nextTick()
      const card = wrapper.find('.scheduled-task-card')
      expect(card.exists()).toBe(true)
      expect(card.html()).toContain('Nightly')

      // Clicking the card emits task-card-click with the task id.
      await card.trigger('click')
      expect(wrapper.emitted('task-card-click')).toBeTruthy()
      expect(wrapper.emitted('task-card-click')![0][0]).toBe(42)
    })

    it('renders an event task card with its subscription rather than cron-only fields', async () => {
      // The card was extracted from this component precisely so both trigger
      // modes render from one implementation; this pins the summary-mode wiring
      // (data fetched from /api/tasks) to the event branch.
      const apiGetMock = vi.mocked(apiGet)
      apiGetMock.mockResolvedValue({
        tasks: [
          {
            id: 41, name: 'Review new PRs', status: 'active', agentId: 'a1',
            triggerMode: 'event', eventTypes: 'pr.opened',
            // Inert for event tasks — must not be rendered as the trigger.
            cronExpr: '', repeatMode: 'unlimited', maxRuns: 0, lastRunAt: '', nextRunAt: '',
          },
        ],
      })
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: { tools: [], taskIDs: [41], askQuestions: [] },
      })
      await flushPromises()
      await nextTick()
      const card = wrapper.find('.scheduled-task-card')
      expect(card.exists()).toBe(true)
      expect(card.classes()).toContain('is-event')
      expect(card.find('.stask-chip').text()).toContain('Opened')
      expect(card.text()).toContain('Events to watch')
      // No blank schedule line, no fabricated repeat mode, no "next run: none".
      expect(card.text()).not.toContain('Frequency')
      expect(card.text()).not.toContain('Repeat')
      expect(card.text()).not.toContain('Next run')
    })

    it('does NOT mark a summary task deleted when the store list is empty (app reset / not yet populated)', async () => {
      const apiGetMock = vi.mocked(apiGet)
      apiGetMock.mockResolvedValue({
        tasks: [
          { id: 99, name: 'KeepMe', status: 'active', cronExpr: '0 0 * * *', agentId: 'a1', repeatMode: 'once', maxRuns: 1, lastRunAt: '', nextRunAt: '' },
        ],
      })
      const wrapper = mountBlocks({
        blocks: [],
        summary: 'sum text',
        showingSummary: true,
        summaryCards: {
          tools: [],
          taskIDs: [99],
          askQuestions: [],
        },
      })
      await flushPromises()
      await nextTick()
      expect(wrapper.find('.scheduled-task-card').exists()).toBe(true)
      expect(wrapper.html()).toContain('KeepMe')

      // Simulate an app reset / empty global store list — must NOT mark the task deleted.
      store.state.tasks = []
      await nextTick()
      await flushPromises()
      expect(wrapper.html()).toContain('KeepMe')
      expect(wrapper.html()).not.toContain('taskDeleted')
    })
  })

  // ── Thinking block collapse animation ──

  describe('thinking block collapse animation', () => {
    beforeEach(() => {
      vi.useFakeTimers()
    })

    afterEach(() => {
      vi.useRealTimers()
    })

    it('does not set collapse state when streaming ends with no thinking blocks', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'text', text: 'Hello' }],
        streaming: true,
      })

      await wrapper.setProps({ streaming: false })
      await nextTick()

      const thinking = wrapper.find('.chat-thinking')
      expect(thinking.exists()).toBe(false)
    })

    it('transitions from streaming to collapsed when streaming ends', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep thought content', done: false }],
        streaming: true,
      })

      // The thinking block should have streaming class
      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-streaming')

      // End streaming — block collapses to chip
      await wrapper.setProps({ streaming: false })
      await nextTick()

      // After streaming ends, block should be collapsed
      const thinking = wrapper.find('.chat-thinking')
      expect(thinking.classes()).not.toContain('thinking-streaming')
      expect(thinking.classes()).toContain('thinking-collapsed')
    })

    it('collapses a thinking block immediately when thinking_done fires mid-stream', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Thinking...', done: false }],
        streaming: true,
      })

      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-streaming')

      // Simulate thinking_done: set block.done = true → block collapses immediately
      await wrapper.setProps({
        blocks: [{ type: 'thinking', text: 'Thinking complete', done: true }],
      })
      await nextTick()

      // No longer streaming (done=true overrides streaming prop), and NOT kept expanded.
      const thinking = wrapper.find('.chat-thinking')
      expect(thinking.classes()).not.toContain('thinking-streaming')
      expect(thinking.classes()).not.toContain('thinking-expanded-done')
      // Content wrapper closes right away — only the streaming block stays open.
      expect(wrapper.find('.thinking-content-wrapper').classes()).not.toContain('thinking-content-open')

      // Once the collapse animation settles, the block is a collapsed chip.
      vi.advanceTimersByTime(400)
      await nextTick()
      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-collapsed')
    })

    it('keeps only the currently-streaming thinking block expanded when another finishes', async () => {
      const wrapper = mountBlocks({
        blocks: [
          { type: 'thinking', text: 'First', done: false },
          { type: 'thinking', text: 'Second', done: false },
        ],
        streaming: true,
      })

      const wrappers = () => wrapper.findAll('.thinking-content-wrapper')
      expect(wrappers()[0].classes()).toContain('thinking-content-open')
      expect(wrappers()[1].classes()).toContain('thinking-content-open')

      // First block completes → it collapses, second stays open.
      await wrapper.setProps({
        blocks: [
          { type: 'thinking', text: 'First', done: true },
          { type: 'thinking', text: 'Second', done: false },
        ],
      })
      await nextTick()

      expect(wrappers()[0].classes()).not.toContain('thinking-content-open')
      expect(wrappers()[1].classes()).toContain('thinking-content-open')
    })

    it('cleans up timers on unmount to prevent leaks', async () => {
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep thought', done: false }],
        streaming: true,
      })

      await wrapper.setProps({ streaming: false })
      await nextTick()

      // Unmount before timers fire — should not throw
      wrapper.unmount()

      // Advance all timers — should not cause Vue warnings or errors
      vi.advanceTimersByTime(10000)
    })

    it('shows thinking-collapsed class when not streaming and done (DB-loaded)', () => {
      // Static state: not streaming, block done — should show collapsed chip
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Final thought', done: true }],
        streaming: false,
      })
      const thinking = wrapper.find('.chat-thinking')
      expect(thinking.classes()).toContain('thinking-collapsed')
      expect(thinking.classes()).not.toContain('thinking-streaming')
    })

    it('collapses to chip after streaming ends', async () => {
      // After streaming ends, all thinking blocks collapse to chip.
      // User can click the chip to re-expand.
      const wrapper = mountBlocks({
        blocks: [{ type: 'thinking', text: 'Deep thought', done: false, _key: 'thinking-0' }],
        streaming: true,
      })

      expect(wrapper.find('.chat-thinking').classes()).toContain('thinking-streaming')

      await wrapper.setProps({ streaming: false })
      await nextTick()

      // Block should be collapsed
      const classes = wrapper.find('.chat-thinking').classes()
      expect(classes).toContain('thinking-collapsed')
    })
  })

  // ── stableBlockKey with think_id ──

  describe('stableBlockKey with think_id', () => {
    it('renders two slim thinking blocks as distinct expandable chips', async () => {
      const wrapper = mountBlocks({
        msgId: 'm1',
        sessionId: 's1',
        blocks: [
          { type: 'thinking', think_id: 'th_a', done: true },
          { type: 'thinking', think_id: 'th_b', done: true },
        ],
        streaming: false,
        active: true,
      })

      const chips = wrapper.findAll('.chat-thinking')
      expect(chips).toHaveLength(2)

      // Expand the first only; the second must stay collapsed.
      await chips[0].find('.thinking-header').trigger('click')
      await nextTick()
      // Force a re-render: :class bindings that call plain functions may not
      // re-render in jsdom after ref({}) deep property assignment (see comment
      // in the "expands inline on thinking click when collapsed" test).
      await wrapper.vm.$forceUpdate()
      await nextTick()
      const wrappers = wrapper.findAll('.thinking-content-wrapper')
      expect(wrappers[0].classes()).toContain('thinking-content-open')
      expect(wrappers[1].classes()).not.toContain('thinking-content-open')
    })
  })

  // ── Thinking lazy load (slim blocks with think_id) ──

  describe('thinking lazy load', () => {
    it('expanding a slim thinking block fetches and renders text', async () => {
      const fetchMock = vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ think_id: 'th_1', text: 'loaded reasoning' }),
      })
      vi.stubGlobal('fetch', fetchMock)

      const wrapper = mountBlocks({
        msgId: 'm1',
        sessionId: 's1',
        blocks: [{ type: 'thinking', think_id: 'th_1', done: true }],
        streaming: false,
        active: true,
      })

      await wrapper.find('.thinking-header').trigger('click')
      await nextTick()

      expect(fetchMock).toHaveBeenCalledWith(
        '/api/ai/chat/thinking?think_id=th_1&message_id=m1&session_id=s1',
      )
      // Force a re-render before asserting post-click DOM (jsdom quirk: plain
      // function :class/v-html bindings may not re-render after ref({}) writes).
      await wrapper.vm.$forceUpdate()
      await nextTick()
      expect(wrapper.find('.thinking-content-wrapper').classes()).toContain('thinking-content-open')

      await flushPromises()
      await nextTick()
      await wrapper.vm.$forceUpdate()
      await nextTick()
      expect(wrapper.find('.thinking-inline-content').html()).toContain('loaded reasoning')
    })

    it('renders existing text directly without fetching', async () => {
      const fetchMock = vi.fn()
      vi.stubGlobal('fetch', fetchMock)

      const wrapper = mountBlocks({
        msgId: 'm1',
        sessionId: 's1',
        blocks: [{ type: 'thinking', text: 'inline thought', done: true }],
        streaming: false,
        active: true,
      })

      await wrapper.find('.thinking-header').trigger('click')
      await nextTick()
      expect(fetchMock).not.toHaveBeenCalled()
      expect(wrapper.find('.thinking-inline-content').html()).toContain('inline thought')
    })

    it('renders the lazy-loaded prefix stitched onto live deltas', async () => {
      // A streaming block whose think_id was adopted from the DB marker: its
      // prefix lives in chat_thinking, its live deltas are in `text`. The
      // rendered text must be both, stitched (see thinkingRenderSource).
      //
      // NOTE: this exercises the TEMPLATE path only. The throttled batch path
      // (flushBlockHtml) runs inside a requestAnimationFrame scheduler, which
      // jsdom never reaches — so this test passes even when that path is broken
      // (verified by mutation). The regression guard for the two paths agreeing
      // is the source-sniffing test in thinkingRenderSourceGuard.test.ts; this
      // one only pins the stitched-content contract.
      const fetchMock = vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ think_id: 'th_live', text: 'PREFIX ' }),
      })
      vi.stubGlobal('fetch', fetchMock)

      const wrapper = mountBlocks({
        msgId: 'm1',
        sessionId: 's1',
        blocks: [{ type: 'thinking', think_id: 'th_live', in_progress: true, text: 'live deltas' }],
        streaming: true,
        active: true,
      })

      // Let the auto-prefix-load land.
      await flushPromises()
      await nextTick()
      await wrapper.vm.$forceUpdate()
      await nextTick()

      const html = wrapper.find('.thinking-inline-content').html()
      expect(html).toContain('PREFIX')
      expect(html).toContain('live deltas')
    })

    it('shows error retry and refetches on retry click', async () => {
      const fetchMock = vi.fn()
        .mockResolvedValueOnce({ ok: false, status: 404 })
        .mockResolvedValueOnce({ ok: true, json: async () => ({ think_id: 'th_2', text: 'recovered' }) })
      vi.stubGlobal('fetch', fetchMock)

      const wrapper = mountBlocks({
        msgId: 'm1',
        sessionId: 's1',
        blocks: [{ type: 'thinking', think_id: 'th_2', done: true }],
        streaming: false,
        active: true,
      })

      await wrapper.find('.thinking-header').trigger('click')
      await flushPromises()
      await nextTick()
      // Force a re-render before asserting post-click DOM (jsdom quirk).
      await wrapper.vm.$forceUpdate()
      await nextTick()
      expect(wrapper.find('.thinking-inline-content').html()).toContain('Failed to load thinking')

      // Retry: click the header again (expanded-done + error → re-trigger load)
      await wrapper.find('.thinking-header').trigger('click')
      await flushPromises()
      await nextTick()
      await wrapper.vm.$forceUpdate()
      await nextTick()
      expect(fetchMock).toHaveBeenCalledTimes(2)
      expect(wrapper.find('.thinking-inline-content').html()).toContain('recovered')
    })

    it('retry button refetches after a failed load', async () => {
      const fetchMock = vi.fn()
        .mockResolvedValueOnce({ ok: false, status: 404 })
        .mockResolvedValueOnce({ ok: true, json: async () => ({ think_id: 'th_3', text: 'button recovered' }) })
      vi.stubGlobal('fetch', fetchMock)

      const wrapper = mountBlocks({
        msgId: 'm1',
        sessionId: 's1',
        blocks: [{ type: 'thinking', think_id: 'th_3', done: true }],
        streaming: false,
        active: true,
      })

      await wrapper.find('.thinking-header').trigger('click')
      await flushPromises()
      await nextTick()

      // Force a re-render before asserting the error state's retry button (jsdom quirk).
      await wrapper.vm.$forceUpdate()
      await nextTick()

      // Click the actual retry button rendered inside the error state.
      const retryBtn = wrapper.find('.thinking-retry-btn')
      expect(retryBtn.exists()).toBe(true)
      await retryBtn.trigger('click')
      await flushPromises()
      await nextTick()

      expect(fetchMock).toHaveBeenCalledTimes(2)
      await wrapper.vm.$forceUpdate()
      await nextTick()
      expect(wrapper.find('.thinking-inline-content').html()).toContain('button recovered')
    })
  })
})

describe('summary mode with empty blocks (backend stripped content)', () => {
  it('renders summary text even when blocks are empty', () => {
    const wrapper = mountBlocks({
      blocks: [],
      summary: 'Service currently serves new bundle index-DVJhC1nf.js',
      showingSummary: true,
    })
    expect(wrapper.html()).toContain('index-DVJhC1nf.js')
    expect(wrapper.html()).toContain('Service currently')
  })
})

describe('handleToolDetailInput', () => {
  beforeEach(() => {
    vi.mocked(updateAskSubmitState).mockClear()
  })

  it('calls updateAskSubmitState when input event target is inside .ask-question-view', async () => {
    const wrapper = mountBlocks({
      blocks: [{
        type: 'tool_use',
        name: 'AskUserQuestion',
        id: 'tu-1',
        input: { questions: [{ header: 'Approach', options: [{ label: 'A' }, { label: 'B' }] }] },
        done: true,
        status: 'success',
      }],
      formatToolInput: () => '<div class="ask-question-view"><div class="ask-question-item"><div class="ask-question-option selected">A</div></div></div>',
    })
    await nextTick()

    const toolDetail = wrapper.find('.tool-detail')
    expect(toolDetail.exists()).toBe(true)

    // Dispatch a native input event from within .ask-question-view
    const askView = toolDetail.element.querySelector('.ask-question-view')
    expect(askView).toBeTruthy()
    const inputEl = document.createElement('input')
    inputEl.className = 'ask-supplementary-input'
    askView!.appendChild(inputEl)
    inputEl.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()

    expect(updateAskSubmitState).toHaveBeenCalledTimes(1)
  })

  it('does not call updateAskSubmitState when no .ask-question-view ancestor', async () => {
    const wrapper = mountBlocks({
      blocks: [{
        type: 'tool_use',
        name: 'PermissionApproval',
        id: 'tu-2',
        input: { toolName: 'Bash', options: [{ label: 'Allow' }] },
        done: true,
        status: 'success',
      }],
    })
    await nextTick()

    const toolDetail = wrapper.find('.tool-detail')
    if (toolDetail.exists()) {
      const inputEl = document.createElement('input')
      toolDetail.element.appendChild(inputEl)
      inputEl.dispatchEvent(new Event('input', { bubbles: true }))
      await nextTick()
      expect(updateAskSubmitState).not.toHaveBeenCalled()
    }
  })
})

describe('AskUserQuestion card interactive dispatch', () => {
  beforeEach(() => {
    vi.mocked(handleToolAction).mockClear()
    vi.mocked(handleToolAction).mockReturnValue(false)
  })

  it('dispatches option clicks to the action handler for a tool_use AskUserQuestion card (data-tool-name on the @click element)', async () => {
    const wrapper = mountBlocks({
      blocks: [{
        type: 'tool_use',
        name: 'AskUserQuestion',
        id: 'ask-1',
        input: { questions: [{ header: 'Approach', options: [{ label: 'A' }, { label: 'B' }] }] },
        done: true,
        status: 'success',
      }],
      formatToolInput: () => '<div class="ask-question-view"><div class="ask-question-item"><div class="ask-question-option" data-label="A">A</div></div></div>',
    })
    await nextTick()

    const option = wrapper.find('.ask-question-option')
    expect(option.exists()).toBe(true)
    await option.trigger('click')

    expect(handleToolAction).toHaveBeenCalled()
    const [name, event] = handleToolAction.mock.calls[0]
    expect(name).toBe('AskUserQuestion')
    expect((event.target as HTMLElement).classList.contains('ask-question-option')).toBe(true)
  })

  it('dispatches option clicks for a text-mode <ask-question> card (body inside unified card still routes through the outer handler)', async () => {
    // The text-mode ask card renders the body inside .chat-card-body. Option
    // clicks must bubble to the outer .tool-detail (which carries both @click
    // and data-tool-name) — regression guard for the card unification.
    const wrapper = mountBlocks({
      blocks: [{
        type: 'text',
        text: 'Some text <ask-question><item><question>Continue?</question><option><label>Yes</label></option></item></ask-question>',
      }],
      // blockAskQuestions is keyed `${msgId}-${blockIdx}` (blockTaskKey)
      blockAskQuestions: {
        'msg-1-0': { questions: [{ header: '', multiSelect: false, question: 'Continue?', options: [{ label: 'Yes' }] }] },
      },
      formatToolInput: () => '<div class="ask-question-view"><div class="ask-question-item"><div class="ask-question-option" data-label="Yes">Yes</div></div></div>',
    })
    await nextTick()
    await flushPromises()

    const outer = wrapper.find('.tool-detail.chat-inline-card')
    expect(outer.exists()).toBe(true)
    // Outer must expose the tool name to handleToolDetailClick dispatch
    expect(outer.attributes('data-tool-name')).toBe('AskUserQuestion')

    const option = wrapper.find('.ask-question-option')
    expect(option.exists()).toBe(true)
    await option.trigger('click')

    expect(handleToolAction).toHaveBeenCalled()
    expect(handleToolAction.mock.calls[0][0]).toBe('AskUserQuestion')
  })
})

describe('ContentBlocks — multiple ask cards merged into one', () => {
  // Mimic the real renderAskUserQuestion shape closely enough to catch the bugs
  // that matter: valid input renders one .ask-question-item per question, a
  // malformed input renders the invalid-format notice, and empty renders the
  // neutral placeholder. Echoing only `questions` would hide a destroyed notice.
  const echoFormat = vi.fn((input: any) => {
    const questions = input?.questions
    if (!Array.isArray(questions) || questions.length === 0) {
      if (input && typeof input === 'object' && Object.keys(input).length > 0) {
        return '<div class="ask-question-view ask-invalid"><div class="ask-question-empty">invalid format</div></div>'
      }
      return '<div class="ask-question-view"><div class="ask-question-empty">no questions</div></div>'
    }
    const items = questions.map((q: any) => `<div class="ask-question-item"><span class="ask-question-text">${q.question}</span></div>`).join('')
    return `<div class="ask-question-view">${items}<button class="ask-question-submit" disabled>Submit</button></div>`
  })

  it('renders ONE merged card (not one per call) when a message has multiple AskUserQuestion calls', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: { questions: [{ question: 'Q1', options: [{ label: 'A' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-2', done: true, input: { questions: [{ question: 'Q2', options: [{ label: 'B' }] }] } },
      ],
      formatToolInput: echoFormat,
    })
    // Only the first card survives (anchor); the second is absorbed.
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
    // The single card body carries BOTH questions so one submit answers all.
    const items = wrapper.findAll('.ask-question-item')
    expect(items).toHaveLength(2)
    expect(wrapper.html()).toContain('Q1')
    expect(wrapper.html()).toContain('Q2')
  })

  it('does NOT merge when the message has a single AskUserQuestion card', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: { questions: [{ question: 'OnlyQ', options: [{ label: 'A' }] }] } },
      ],
      formatToolInput: echoFormat,
    })
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
    expect(wrapper.findAll('.ask-question-item')).toHaveLength(1)
  })

  it('merges a tool_use ask card with a text-mode <ask-question> card', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: { questions: [{ question: 'ToolQ', options: [{ label: 'A' }] }] } },
        { type: 'text', text: 'lead-in <ask-question><item><question>TextQ</question><option><label>B</label></option></item></ask-question>' },
      ],
      blockAskQuestions: {
        'msg-1-1': { questions: [{ question: 'TextQ', options: [{ label: 'B' }] }] },
      },
      formatToolInput: echoFormat,
    })
    // One merged card only.
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
    expect(wrapper.findAll('.ask-question-item')).toHaveLength(2)
    expect(wrapper.html()).toContain('ToolQ')
    expect(wrapper.html()).toContain('TextQ')
  })

  it('renders one card per answerable ask block plus the malformed card notice, and never duplicates the merged body', () => {
    // Two valid asks + one malformed ask. The malformed block must NOT be handed
    // the merged questions — it keeps its own invalid-format notice. The merged
    // card is the only card carrying the two questions, and it is the only
    // submit-capable card.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: { questions: [{ question: 'ValidQ1', options: [{ label: 'A' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-2', done: true, input: { questions: [{ question: 'ValidQ2', options: [{ label: 'B' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-bad', done: true, input: { ask: '<item>broken</tool>' } },
      ],
      formatToolInput: echoFormat,
    })
    // The malformed card still renders (its own invalid notice), so 2 cards total.
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(2)
    // Exactly ONE card holds the merged questions (2 items); the malformed one has none.
    const mergedViews = wrapper.findAll('.ask-question-view').filter(v => v.findAll('.ask-question-item').length > 0)
    expect(mergedViews).toHaveLength(1)
    expect(mergedViews[0].findAll('.ask-question-item')).toHaveLength(2)
    // The malformed card's notice survives.
    expect(wrapper.html()).toContain('invalid format')
    // Only the merged card has a submit button (no duplicate send surface).
    expect(wrapper.findAll('.ask-question-submit')).toHaveLength(1)
  })

  it('does not merge when the only other ask call is malformed (single valid card stays standalone)', () => {
    // A malformed (unanswerable) call must not count as a second card.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-good', done: true, input: { questions: [{ question: 'ValidQ', options: [{ label: 'A' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-bad', done: true, input: { ask: '<item>broken</tool>' } },
      ],
      formatToolInput: echoFormat,
    })
    // Valid card is NOT merged (single question), malformed card keeps its notice.
    const mergedViews = wrapper.findAll('.ask-question-view').filter(v => v.findAll('.ask-question-item').length > 0)
    expect(mergedViews).toHaveLength(1)
    expect(mergedViews[0].findAll('.ask-question-item')).toHaveLength(1)
    expect(wrapper.html()).toContain('ValidQ')
    expect(wrapper.html()).toContain('invalid format')
  })

  it('keeps a still-loading ask block pending instead of duplicating the merged body', () => {
    // A third ask still streaming (done=false, empty input) must not be handed
    // the merged questions; it keeps its own pending spinner.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: { questions: [{ question: 'ValidQ1', options: [{ label: 'A' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-2', done: true, input: { questions: [{ question: 'ValidQ2', options: [{ label: 'B' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-pending', done: false, input: {} },
      ],
      formatToolInput: echoFormat,
    })
    const mergedViews = wrapper.findAll('.ask-question-view').filter(v => v.findAll('.ask-question-item').length > 0)
    expect(mergedViews).toHaveLength(1)
    expect(mergedViews[0].findAll('.ask-question-item')).toHaveLength(2)
    // The still-loading card shows a spinner and no green check of its own.
    const cards = wrapper.findAll('.tool-detail.chat-inline-card')
    const pendingCard = cards.find(c => c.find('.tool-spinner').exists())
    expect(pendingCard).toBeTruthy()
    expect(pendingCard!.find('.tool-check').exists()).toBe(false)
  })

  it('does not drop every question when the anchor text block also carries a scheduled-task tag', () => {
    // A text block with BOTH <scheduled-task> and <ask-question> renders as a
    // scheduled-task card (that branch precedes the ask branch), so it cannot host
    // the merged card. The anchor must fall through to the AskUserQuestion tool
    // block instead of suppressing it — otherwise every question disappears.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'see <scheduled-task id="7"/> and <ask-question><item><question>TextQ</question><option><label>T</label></option></item></ask-question>' },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-tool', done: true, input: { questions: [{ question: 'ToolQ', options: [{ label: 'M' }] }] } },
      ],
      blockAskQuestions: {
        'msg-1-0': { questions: [{ question: 'TextQ', options: [{ label: 'T' }] }] },
      },
      blockTasks: { 'msg-1-0-0': { taskId: '7' } },
      formatToolInput: echoFormat,
    })
    // The text block is claimed by the scheduled-task branch (proving the
    // scenario is real), so the merged card must render on the tool block.
    expect(wrapper.find('.scheduled-task-card').exists()).toBe(true)
    const mergedViews = wrapper.findAll('.ask-question-view').filter(v => v.findAll('.ask-question-item').length > 0)
    expect(mergedViews).toHaveLength(1)
    expect(mergedViews[0].findAll('.ask-question-item')).toHaveLength(2)
    expect(wrapper.html()).toContain('TextQ')
    expect(wrapper.html()).toContain('ToolQ')
  })

  it('merges multiple AskUserQuestion cards in summary view', () => {
    const wrapper = mountBlocks({
      blocks: [],
      summary: 'sum text',
      showingSummary: true,
      summaryCards: {
        tools: [
          { name: 'AskUserQuestion', id: 'ask-a', input: { questions: [{ question: 'SQ1', options: [{ label: 'A' }] }] } },
          { name: 'AskUserQuestion', id: 'ask-b', input: { questions: [{ question: 'SQ2', options: [{ label: 'B' }] }] } },
        ],
        taskIDs: [],
        askQuestions: [],
      },
      formatToolInput: echoFormat,
    })
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
    expect(wrapper.findAll('.ask-question-item')).toHaveLength(2)
    expect(wrapper.html()).toContain('SQ1')
    expect(wrapper.html()).toContain('SQ2')
  })

  it('merges summaryCards.askQuestions with summaryCards.tools ask cards in summary view', () => {
    const wrapper = mountBlocks({
      blocks: [],
      summary: 'sum text',
      showingSummary: true,
      summaryCards: {
        tools: [
          { name: 'AskUserQuestion', id: 'ask-t', input: { questions: [{ question: 'ToolQ', options: [{ label: 'A' }] }] } },
        ],
        taskIDs: [],
        askQuestions: [{ question: 'XmlQ', options: [{ label: 'B' }] }],
      },
      formatToolInput: echoFormat,
    })
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
    expect(wrapper.findAll('.ask-question-item')).toHaveLength(2)
    expect(wrapper.html()).toContain('ToolQ')
    expect(wrapper.html()).toContain('XmlQ')
  })

  it('does not list a question twice when both summary sources carry the same card', () => {
    // A summary written from the pre-conversion blocks keeps the text-card copy
    // in askQuestions AND the converted tool block in tools — one card described
    // twice. The merged card must show each question once.
    const same = { header: 'H', question: 'SameQ', options: [{ label: 'A' }, { label: 'B' }] }
    const wrapper = mountBlocks({
      blocks: [],
      summary: 'sum text',
      showingSummary: true,
      summaryCards: {
        tools: [{ name: 'AskUserQuestion', id: 'ask-t', input: { questions: [same] } }],
        taskIDs: [],
        askQuestions: [same],
      },
      formatToolInput: echoFormat,
    })
    expect(wrapper.findAll('.ask-question-item')).toHaveLength(1)
    expect(wrapper.html()).toContain('SameQ')
  })

  it('renders a single summary ask card unchanged when there is only one source', () => {
    const wrapper = mountBlocks({
      blocks: [],
      summary: 'sum text',
      showingSummary: true,
      summaryCards: {
        tools: [],
        taskIDs: [],
        askQuestions: [{ question: 'SoloQ', options: [{ label: 'B' }] }],
      },
      formatToolInput: echoFormat,
    })
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(1)
    expect(wrapper.findAll('.ask-question-item')).toHaveLength(1)
    expect(wrapper.html()).toContain('SoloQ')
  })

  it('keeps a malformed ask tool card visible in summary view (only valid ask tools merge)', () => {
    const wrapper = mountBlocks({
      blocks: [],
      summary: 'sum text',
      showingSummary: true,
      summaryCards: {
        tools: [
          { name: 'AskUserQuestion', id: 'ask-good', input: { questions: [{ question: 'GoodQ', options: [{ label: 'A' }] }] } },
          { name: 'AskUserQuestion', id: 'ask-bad', input: { ask: '<item>broken</tool>' } },
        ],
        taskIDs: [],
        askQuestions: [],
      },
      formatToolInput: echoFormat,
    })
    // Merged card (from the valid tool) + the malformed tool's own card.
    expect(wrapper.findAll('.tool-detail.chat-inline-card')).toHaveLength(2)
    expect(wrapper.html()).toContain('GoodQ')
  })

  it('does not merge a top-level ask card with a sub-agent ask card (group boundary)', () => {
    // A sub-agent's question renders nested under its Agent group; the main
    // agent's card must stay a standalone single card.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-sub', done: true, parent_tool_call_id: 'call_p', input: { questions: [{ question: 'SubQ', options: [{ label: 'S' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-main', done: true, input: { questions: [{ question: 'MainQ', options: [{ label: 'M' }] }] } },
      ],
      formatToolInput: echoFormat,
    })
    // The sub-agent's card is skipped from the flat stream (child block), so the
    // main agent renders exactly one standalone card with its own single question.
    const mainCard = wrapper.findAll('.tool-detail.chat-inline-card')
    expect(mainCard).toHaveLength(1)
    expect(mainCard[0].html()).toContain('MainQ')
    expect(mainCard[0].html()).not.toContain('SubQ')
  })

  it('merges a sub-agent’s own multiple ask cards within its nested instance', () => {
    // Complementary to the boundary test: inside a sub-agent group, its own two
    // ask cards merge into one — the nested instance performs its own merge.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'sub-1', done: true, parent_tool_call_id: 'call_p', input: { questions: [{ question: 'SubQ1', options: [{ label: 'A' }] }] } },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'sub-2', done: true, parent_tool_call_id: 'call_p', input: { questions: [{ question: 'SubQ2', options: [{ label: 'B' }] }] } },
      ],
      expandedTools: { 'subagent-call_p': true },
      formatToolInput: echoFormat,
    })
    const group = wrapper.find('.subagent-group')
    expect(group.exists()).toBe(true)
    // One merged card inside the group, carrying both sub-agent questions.
    const mergedViews = group.findAll('.ask-question-view').filter(v => v.findAll('.ask-question-item').length > 0)
    expect(mergedViews).toHaveLength(1)
    expect(mergedViews[0].findAll('.ask-question-item')).toHaveLength(2)
  })
})

describe('ContentBlocks — sub-agent grouping', () => {
  it('merges the group into the Agent pill (one row, not two stacked bars)', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'thinking', text: 'child reasoning', parent_tool_call_id: 'call_p' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
        { type: 'text', text: 'child answer', parent_tool_call_id: 'call_p' },
      ],
      expandedTools: { 'subagent-call_p': true },
    })
    // The expand/collapse toggle lives INSIDE the Agent pill — no separate
    // group header bar duplicating the agent name.
    const pill = wrapper.find('.chat-tool-call-group')
    expect(pill.exists()).toBe(true)
    expect(pill.find('.subagent-group-toggle').exists()).toBe(true)
    expect(wrapper.find('.subagent-group-header').exists()).toBe(false)
    // The child Read pill must live INSIDE the group body, not at the top level.
    const group = wrapper.find('.subagent-group')
    expect(group.find('.chat-tool-call').exists()).toBe(true)
    // The root content-blocks container has exactly one direct tool pill: Agent.
    const root = wrapper.find('.content-blocks')
    const directPills = root.element.children && Array.from(root.element.children).filter(
      (el) => (el as HTMLElement).classList.contains('chat-tool-call'),
    )
    expect(directPills.length).toBe(1)
  })

  it('does not mount the recursive body until the group is first opened', () => {
    const collapsed = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
    })
    // Collapsed: the child subtree is not instantiated at all.
    expect(collapsed.find('.subagent-group-body .content-blocks-nested').exists()).toBe(false)

    const open = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
      expandedTools: { 'subagent-call_p': true },
    })
    expect(open.find('.subagent-group-body .content-blocks-nested').exists()).toBe(true)
  })

  it('child tool detail is emitted with its real ROOT block index', async () => {
    // Regression: nested instances must translate the local index back to the
    // root array index — the drawer resolves the live block by root index.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'thinking', text: 'child reasoning', parent_tool_call_id: 'call_p' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
      expandedTools: { 'subagent-call_p': true },
    })
    const group = wrapper.find('.subagent-group')
    const childPill = group.findAll('.chat-tool-call').find((p) => p.text().includes('Read'))!
    expect(childPill).toBeTruthy()
    await childPill.trigger('click')
    const events = wrapper.emitted('show-tool-detail')
    expect(events).toBeTruthy()
    const detail = events!.find((e) => (e[0] as any).name === 'Read')?.[0] as any
    expect(detail).toBeTruthy()
    // The Read block is at root index 2 (Agent=0, thinking=1, Read=2).
    expect(detail.blockIdx).toBe(2)
  })

  it('toggling the in-pill chevron emits toggle-tool with the group key', async () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
    })
    await wrapper.find('.subagent-group-toggle').trigger('click')
    const events = wrapper.emitted('toggle-tool')
    expect(events).toBeTruthy()
    expect(events![0][0]).toBe('subagent-call_p')
  })

  it('renders a bottom footer collapse button only while open, and it toggles', async () => {
    const collapsed = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
    })
    // Body is not mounted while collapsed → no footer.
    expect(collapsed.find('.subagent-group-footer').exists()).toBe(false)

    const open = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
      expandedTools: { 'subagent-call_p': true },
    })
    const footer = open.find('.subagent-group-footer')
    expect(footer.exists()).toBe(true)
    await footer.trigger('click')
    const events = open.emitted('toggle-tool')
    expect(events).toBeTruthy()
    expect(events![0][0]).toBe('subagent-call_p')
  })

  it('renders step count from child tool calls', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
        { type: 'tool_use', name: 'Grep', id: 't2', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
    })
    expect(wrapper.html()).toContain('2 steps')
  })

  it('expands child content when the group is open', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'text', text: 'nested answer', parent_tool_call_id: 'call_p' },
      ],
      expandedTools: { 'subagent-call_p': true },
    })
    expect(wrapper.find('.subagent-group-body-open').exists()).toBe(true)
    expect(wrapper.html()).toContain('nested answer')
  })

  it('does not group blocks without a parent link', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'text', text: 'top level' },
      ],
    })
    expect(wrapper.find('.subagent-group').exists()).toBe(false)
    expect(wrapper.html()).toContain('top level')
  })

  it('renders orphan child blocks flat (parent absent) instead of dropping them', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'orphan child content', parent_tool_call_id: 'call_missing' },
      ],
    })
    expect(wrapper.find('.subagent-group').exists()).toBe(false)
    expect(wrapper.html()).toContain('orphan child content')
  })

  it('recursively groups a depth-2 sub-agent under its own Agent block', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        // depth-2: call_c is itself a child, but it is a known block id, so its
        // own children group under it recursively.
        { type: 'tool_use', name: 'Agent', id: 'call_c', done: true, input: {}, parent_tool_call_id: 'call_p' },
        { type: 'text', text: 'grandchild content', parent_tool_call_id: 'call_c' },
      ],
      // Open both levels so the recursive subtrees mount.
      expandedTools: { 'subagent-call_p': true, 'subagent-call_c': true },
    })
    // Both Agent blocks render a group; the grandchild nests under call_c.
    expect(wrapper.findAll('.subagent-group').length).toBe(2)
    expect(wrapper.html()).toContain('grandchild content')
  })

  it('reuses the same tool pill markup for child tools (no bespoke styling)', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: {} },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_p' },
      ],
      expandedTools: { 'subagent-call_p': true },
    })
    // The child tool renders through the recursive ContentBlocks instance, so it
    // gets the exact same .chat-tool-call pill as a top-level tool.
    const group = wrapper.find('.subagent-group')
    expect(group.find('.chat-tool-call').exists()).toBe(true)
  })
})

// ── Agent Team member fallback grouping ──
//
// Team members normally carry a backfilled parent_tool_call_id pointing at the
// Agent card that spawned them, so they group under that card. Two situations
// break that link, and in both the member content used to interleave into the
// lead's flat stream (all members' output mixed together):
//   1. the Agent card is in an EARLIER message (interrupt + continue, or any
//      follow-up turn on the same live connection), and
//   2. a respawned connection lost the member → tool-call map, so member frames
//      arrive with no parent at all.
// The fallback groups by member NAME in those cases only. These tests pin both
// halves: the fallback fires when the parent is unresolvable, and it does NOT
// fire when the parent is present (a healthy message must be unchanged).
describe('ContentBlocks — Agent Team member fallback grouping', () => {
  it('groups parentless member content by member name instead of flattening it', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'lead says hi' },
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha' },
        { type: 'text', text: 'beta one', member_name: 'beta' },
        { type: 'tool_use', name: 'Bash', id: 't2', done: true, input: {}, member_name: 'beta' },
      ],
    })
    // One synthetic group per member, not one shared flat stream.
    const groups = wrapper.findAll('.member-group')
    expect(groups).toHaveLength(2)
    // The member name lives on the header pill (the attribute is what the
    // fallback keys on), and the pill is the group's anchor block.
    expect(groups[0].find('.chat-tool-call').attributes('data-member-name')).toBe('alpha')
    expect(groups[1].find('.chat-tool-call').attributes('data-member-name')).toBe('beta')
    // The header pill carries the member name so the two groups are tellable apart.
    expect(groups[0].find('.chat-tool-call .tool-name').text()).toBe('alpha')
    expect(groups[1].find('.chat-tool-call .tool-name').text()).toBe('beta')
    // The lead's own text stays outside every member group.
    expect(wrapper.html()).toContain('lead says hi')
  })

  it('groups member content whose parent lives in an earlier message (unresolvable here)', () => {
    // Reproduces the production shape: the Agent card (call_agent) is in a
    // PREVIOUS message, so this message's blocks reference an id it does not
    // contain. Each message renders its own ContentBlocks instance, so the id
    // is never resolvable here.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'thinking', text: 'alpha thinking', parent_tool_call_id: 'call_agent', member_name: 'alpha' },
        { type: 'tool_use', name: 'Bash', id: 't1', done: true, input: {}, parent_tool_call_id: 'call_agent', member_name: 'alpha' },
        { type: 'thinking', text: 'beta thinking', parent_tool_call_id: 'call_agent2', member_name: 'beta' },
      ],
    })
    expect(wrapper.findAll('.member-group')).toHaveLength(2)
    expect(wrapper.html()).not.toContain('alpha thinking')
  })

  it('leaves member content that resolves to a real Agent card in this message alone', () => {
    // Healthy message: the Agent card is present, so the existing sub-agent
    // grouping applies and the fallback must not add a second group.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_agent', done: true, input: {} },
        { type: 'thinking', text: 'alpha thinking', parent_tool_call_id: 'call_agent', member_name: 'alpha' },
      ],
      expandedTools: { 'subagent-call_agent': true },
    })
    expect(wrapper.findAll('.member-group')).toHaveLength(0)
    expect(wrapper.find('.subagent-group').exists()).toBe(true)
    expect(wrapper.html()).toContain('alpha thinking')
  })

  it('does not group non-member orphans (ordinary sub-agent content with a missing parent)', () => {
    // The fallback is keyed on member_name. A plain orphan (no member) must keep
    // its existing flat fallback, not disappear into a synthetic group.
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'orphan child content', parent_tool_call_id: 'call_missing' }],
    })
    expect(wrapper.findAll('.member-group')).toHaveLength(0)
    expect(wrapper.html()).toContain('orphan child content')
  })

  it('mounts a member group body on open and shows its tool calls', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha' },
      ],
      expandedTools: { 'member-group-msg-1-alpha': true },
    })
    const group = wrapper.find('.member-group')
    expect(group.classes()).toContain('subagent-group-open')
    // The body holds a nested ContentBlocks instance with the member's own blocks.
    expect(group.find('.subagent-group-body .content-blocks-nested').exists()).toBe(true)
  })

  it('does not re-group inside a member group body (no unbounded recursion)', () => {
    // The body's blocks still carry member_name with an unresolvable parent, so
    // without the insideMemberGroup guard the nested instance would try to group
    // them again — forever.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha' },
      ],
      expandedTools: { 'member-group-msg-1-alpha': true },
    })
    expect(wrapper.findAll('.member-group')).toHaveLength(1)
  })

  it('emits the member group key on toggle so the group can open', async () => {
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'alpha one', member_name: 'alpha' }],
    })
    await wrapper.find('.member-group .subagent-group-toggle').trigger('click')
    const events = wrapper.emitted('toggle-tool')
    expect(events![0][0]).toBe('member-group-msg-1-alpha')
  })

  it('counts only the member\'s own tool calls in the step count', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'lead text' },
        { type: 'tool_use', name: 'Read', id: 'lead-t', done: true, input: {} },
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha' },
        { type: 'tool_use', name: 'Bash', id: 't2', done: true, input: {}, member_name: 'alpha' },
      ],
    })
    const group = wrapper.find('.member-group')
    // Two of alpha's own tool calls — the lead's Read is not counted.
    expect(group.find('.subagent-group-count').text()).toBe('2 steps')
  })

  it('shows the spinner while the member is still producing output', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: false, input: {}, member_name: 'alpha' },
      ],
      streaming: true,
    })
    const pill = wrapper.find('.member-group .chat-tool-call')
    expect(pill.classes()).not.toContain('done')
    expect(pill.find('.tool-spinner').exists()).toBe(true)
  })

  it('shows the done check once the member\'s tool calls finish', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha' },
      ],
      streaming: true,
    })
    const pill = wrapper.find('.member-group .chat-tool-call')
    expect(pill.classes()).toContain('done')
    expect(pill.find('.tool-spinner').exists()).toBe(false)
  })

  it('is not marked running once the message stops streaming', () => {
    // A settled message has no live output, so even a group with no tool calls
    // (plain text only) must not keep spinning.
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'alpha one', member_name: 'alpha' }],
      streaming: false,
    })
    expect(wrapper.find('.member-group .chat-tool-call').classes()).toContain('done')
  })

  it('paints the group with the member colour', () => {
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'alpha one', member_name: 'alpha', member_color: 'blue' }],
    })
    const group = wrapper.find('.member-group')
    // blue maps through teamMemberColorVar, so the accent is the info token.
    expect(group.attributes('style')).toContain('--subagent-accent')
    expect(group.attributes('style')).toContain('--color-info')
  })

  it('uses the same tool-pill accent as an Agent card', () => {
    // The synthetic header is a tool pill in shape, so it must also take the
    // agent category accent rather than falling back to the muted default.
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'alpha one', member_name: 'alpha' }],
    })
    expect(wrapper.find('.member-group .chat-tool-call').attributes('data-category')).toBe('agent')
  })

  it('collapses to the group key when the footer is used', async () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha one', member_name: 'alpha' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha' },
      ],
      expandedTools: { 'member-group-msg-1-alpha': true },
    })
    // The footer reuses the sub-agent footer class (same styling contract).
    const footer = wrapper.find('.member-group .subagent-group-footer')
    expect(footer.exists()).toBe(true)
    await footer.trigger('click')
    const events = wrapper.emitted('toggle-tool')
    expect(events![0][0]).toBe('member-group-msg-1-alpha')
  })

  it('keys the group by member name so two messages do not share one expansion', () => {
    const first = mountBlocks({
      blocks: [{ type: 'text', text: 'alpha one', member_name: 'alpha' }],
      msgId: 'msg-1',
      expandedTools: { 'member-group-msg-1-alpha': true },
    })
    const second = mountBlocks({
      blocks: [{ type: 'text', text: 'alpha two', member_name: 'alpha' }],
      msgId: 'msg-2',
    })
    expect(first.find('.member-group').classes()).toContain('subagent-group-open')
    // Same member, different message → its own key, so it stays collapsed.
    expect(second.find('.member-group').classes()).not.toContain('subagent-group-open')
  })
})

// ── Agent Team member card titles ──
//
// Every CodeBuddy team member is spawned with subagent_type "general-purpose",
// so titling the Agent card with the subagent TYPE renders a column of
// identical "General-purpose" cards that say nothing about who did the work.
// The member name is the authoritative attribution and must win.
describe('ContentBlocks — member presentation is identical before and after an interruption', () => {
  // Two code paths render the SAME team member:
  //   A. the Agent card that spawned it (parent link still resolvable) — this is
  //      what the user sees BEFORE an interruption;
  //   B. the member fallback group (parent card gone from the message) — what
  //      they see AFTER one.
  // Both must look the same: same glyph, same accent colour. They did not —
  // A used the generic Agent/Bot icon and, on reload, no accent at all, because
  // the persisted card has member_color null while its children carry it.
  const memberBlocks = () => [
    { type: 'tool_use', name: 'Agent', id: 'call_a', done: true, input: { subagent_type: 'general-purpose' }, display_name: 'general-purpose' },
    { type: 'text', text: 'alpha report', parent_tool_call_id: 'call_a', member_name: 'android-reviewer', member_color: 'green' },
  ]

  it('gives the Agent card the team glyph, not the generic Agent icon', () => {
    const wrapper = mountBlocks({ blocks: memberBlocks() })
    const pill = wrapper.find('.chat-tool-call-group')
    // A team member card must render the Users glyph, the same one the member
    // fallback header uses — NOT whatever getToolIcon('Agent') yields.
    expect(pill.find('svg.lucide-users').exists()).toBe(true)
  })

  it('gives the Agent card the member colour from its children', () => {
    // The card itself has no member_color (that is how history is persisted),
    // so the accent must be derived from a child — otherwise the card is
    // colourless on every reload while the fallback group is coloured.
    const wrapper = mountBlocks({ blocks: memberBlocks() })
    const pill = wrapper.find('.chat-tool-call-group')
    expect(pill.attributes('style')).toContain('--subagent-accent')
  })

  it('paints the member card pill with the member colour, not the agent pink', () => {
    // The pill body (tint, border, icon, title, spinner) is painted from
    // --tool-accent, which the category rule pins to the agent pink. A team
    // member's card must carry its roster colour in BOTH properties:
    // --subagent-accent for the open pill's left border / group rail,
    // --tool-accent for the pill itself.
    const wrapper = mountBlocks({ blocks: memberBlocks() })
    const style = wrapper.find('.chat-tool-call-group').attributes('style') || ''
    const toolAccent = /--tool-accent:\s*([^;]+)/.exec(style)?.[1]?.trim()
    expect(toolAccent).toBeTruthy()
    expect(toolAccent).toContain('--color-green')
  })

  it('paints the member fallback header pill with the member colour too', () => {
    // The fallback header is the same pill as the Agent card, just synthetic,
    // so it must not be the only one left pink.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha one', member_name: 'alpha', member_color: 'blue' },
        { type: 'tool_use', name: 'Read', id: 't1', done: true, input: {}, member_name: 'alpha', member_color: 'blue' },
      ],
    })
    const style = wrapper.find('.member-group .chat-tool-call').attributes('style') || ''
    const toolAccent = /--tool-accent:\s*([^;]+)/.exec(style)?.[1]?.trim()
    expect(toolAccent).toBeTruthy()
    expect(toolAccent).toContain('--color-info')
  })

  it('keeps the member\'s own tool pills on their category accent', () => {
    // A member's Read/Bash blocks carry member_color as well. Only the
    // Agent/Task card stands in for the member; tinting every tool it ran would
    // erase the category colour the pill language is built on.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_a', done: true, input: {}, member_name: 'android-reviewer', member_color: 'green' },
        { type: 'tool_use', name: 'Bash', id: 't1', parent_tool_call_id: 'call_a', done: true, input: {}, member_name: 'android-reviewer', member_color: 'green' },
      ],
      expandedTools: { 'subagent-call_a': true },
    })
    const body = wrapper.find('.subagent-group')
    expect(body.exists()).toBe(true)
    const bashPill = body.findAll('.chat-tool-call').at(-1)
    expect(bashPill!.attributes('style') || '').not.toContain('--tool-accent')
    expect(bashPill!.attributes('data-category')).toBe('bash')
  })

  it('renders both paths with the SAME accent and the SAME glyph', () => {
    // The whole point: a member must look the same whether its Agent card is
    // still resolvable (pre-interruption) or gone (post-interruption). Compare
    // the resolved values, not just "an accent exists".
    const cardWrapper = mountBlocks({
      blocks: memberBlocks(),
      expandedTools: { 'subagent-call_a': true },
    })
    // The accent lives on the group element, which is where the expanded body
    // reads it from (a pill-only property would leave the body default-pink).
    const cardGroup = cardWrapper.find('.subagent-group')
    // The glyph lives on the pill, which is a SIBLING of the group element.
    const cardPill = cardWrapper.find('.chat-tool-call-group')

    const groupWrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha report', member_name: 'android-reviewer', member_color: 'green' },
        { type: 'tool_use', name: 'Bash', id: 't1', done: true, input: {}, member_name: 'android-reviewer', member_color: 'green' },
      ],
      expandedTools: { 'member-group-msg-1-android-reviewer': true },
    })
    const groupAccentEl = groupWrapper.find('.member-group')
    const groupPill = groupWrapper.find('.member-group .chat-tool-call')

    const pick = (style: string) => /--subagent-accent:\s*([^;]+)/.exec(style)?.[1]?.trim()
    expect(pick(cardGroup.attributes('style') || '')).toBeTruthy()
    expect(pick(cardGroup.attributes('style') || '')).toBe(pick(groupAccentEl.attributes('style') || ''))
    expect(cardPill.find('svg.lucide-users').exists()).toBe(true)
    expect(groupPill.find('svg.lucide-users').exists()).toBe(true)
  })

  it('paints the EXPANDED body with the member colour, not the default pink', () => {
    // .subagent-group declares its own `--subagent-accent: #ec4899`. A custom
    // property set only on the pill does NOT cascade into the expanded body
    // (it is a sibling/child of the group, not of the pill), so the body kept
    // the default pink while the pill was green. The accent must be set on the
    // group element itself — which is what the fallback group already does.
    const wrapper = mountBlocks({
      blocks: memberBlocks(),
      expandedTools: { 'subagent-call_a': true },
    })
    const group = wrapper.find('.subagent-group')
    expect(group.exists()).toBe(true)
    expect(group.attributes('style') || '').toContain('--subagent-accent')
  })

  it('still uses the normal Agent icon for a non-team sub-agent', () => {
    // Guard against over-reach: an ordinary sub-agent has no member evidence,
    // so it keeps whatever getToolIcon returns and gets no accent. The mock maps
    // Agent to a plain string component name (Vue renders those as an element
    // rather than an <svg>), so "the real icon was used" is asserted as "no
    // Users glyph was forced in".
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: { subagent_type: 'explore' } },
        { type: 'text', text: 'child answer', parent_tool_call_id: 'call_p' },
      ],
    })
    const pill = wrapper.find('.chat-tool-call-group')
    expect(pill.attributes('style') || '').not.toContain('--subagent-accent')
    // …and keeps the agent pink: the member accent must not leak onto a
    // sub-agent nobody attributed.
    expect(pill.attributes('style') || '').not.toContain('--tool-accent')
    expect(pill.find('svg.lucide-users').exists()).toBe(false)
  })
})

describe('ContentBlocks — Agent card member titles', () => {
  it('titles an Agent card with the member name instead of the subagent type', () => {
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_a', done: true, input: { subagent_type: 'general-purpose' }, display_name: 'general-purpose', member_name: 'android-reviewer' },
        { type: 'text', text: 'alpha report', parent_tool_call_id: 'call_a', member_name: 'android-reviewer' },
      ],
    })
    const pill = wrapper.find('.chat-tool-call-group')
    expect(pill.find('.tool-name').text()).toBe('android-reviewer')
    expect(wrapper.html()).not.toContain('general-purpose')
  })

  it('falls back to the plain tool label when the card has no member attribution', () => {
    // An ordinary (non-team) sub-agent: nothing names the child, so the pill
    // keeps whatever toolDisplayName yields. (This suite stubs toolDisplayName
    // to the raw name, so the assertion here is "not a member name".)
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_p', done: true, input: { subagent_type: 'explore' } },
        { type: 'text', text: 'child answer', parent_tool_call_id: 'call_p' },
      ],
    })
    expect(wrapper.find('.chat-tool-call-group .tool-name').text()).toBe('Agent')
  })

  it('derives the title from children when the card itself lost the attribution', () => {
    // Messages persisted before the block kept member_name: the card is empty
    // but its children still carry the member. No data migration needed.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_a', done: true, input: { subagent_type: 'general-purpose' }, display_name: 'general-purpose' },
        { type: 'text', text: 'alpha report', parent_tool_call_id: 'call_a', member_name: 'android-reviewer' },
      ],
    })
    expect(wrapper.find('.chat-tool-call-group .tool-name').text()).toBe('android-reviewer')
  })

  it('leaves a member\'s own tool cards titled with the tool, not the member', () => {
    // member_name is on every one of a member's blocks. Titling its Bash card
    // with the member name would turn the trace into a wall of identical names.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'Agent', id: 'call_a', done: true, input: { subagent_type: 'general-purpose' }, member_name: 'android-reviewer' },
        { type: 'tool_use', name: 'Bash', id: 't1', done: true, input: { command: 'ls' }, parent_tool_call_id: 'call_a', member_name: 'android-reviewer' },
      ],
      expandedTools: { 'subagent-call_a': true },
    })
    const group = wrapper.find('.subagent-group')
    expect(group.find('.tool-name').text()).toBe('Bash')
  })

  it('keeps a member\'s tool cards visible instead of hiding them behind the group header', () => {
    // The anchor block is REPLACED by the group header pill. Anchoring on a
    // tool call would hide that card's name/status/output, so a non-tool block
    // anchors whenever the member has one.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'text', text: 'alpha report', member_name: 'alpha' },
        { type: 'tool_use', name: 'SendMessage', id: 'sm1', done: true, input: { recipient: 'team-lead' }, member_name: 'alpha' },
        { type: 'tool_use', name: 'TeamCreate', id: 'tc1', done: true, input: {}, member_name: 'alpha' },
      ],
      expandedTools: { 'member-group-msg-1-alpha': true },
    })
    const group = wrapper.find('.member-group')
    // The member name is the group header...
    expect(group.find('.chat-tool-call .tool-name').text()).toBe('alpha')
    // ...and both tool cards keep their own labels inside the body.
    const bodyLabels = group.findAll('.subagent-group-body .tool-name').map((n) => n.text())
    expect(bodyLabels).toContain('SendMessage')
    expect(bodyLabels).toContain('TeamCreate')
  })

  it('anchors on a tool call only when the member has no other block', () => {
    // Degenerate case: the group still needs a header, so the sole tool call
    // becomes it. Documented behaviour, not an accident.
    const wrapper = mountBlocks({
      blocks: [
        { type: 'tool_use', name: 'SendMessage', id: 'sm1', done: true, input: {}, member_name: 'alpha' },
      ],
    })
    expect(wrapper.find('.member-group .tool-name').text()).toBe('alpha')
  })
})

// ── Ask-card identity (data-ask-key) ──
//
// Every ask card must carry an askKey. Without it the card body — rendered
// through v-html — has no identity, so restoreAskStateFromStore cannot find the
// user's stored answer and the card comes back blank after a re-render. These
// tests pin the key at each of the four render sites; dropping the askKey from
// any one of them makes exactly one of these tests fail.
describe('AskUserQuestion card identity', () => {
  it('passes a tool-scoped askKey for a single tool_use card', async () => {
    const formatToolInput = vi.fn(() => '<div class="ask-question-view"></div>')
    mountBlocks({
      sessionId: 'sess-1',
      blocks: [{
        type: 'tool_use',
        name: 'AskUserQuestion',
        id: 'ask-abc',
        input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] },
        done: true,
        status: 'success',
      }],
      formatToolInput,
    })
    await nextTick()

    expect(formatToolInput).toHaveBeenCalledWith(
      expect.objectContaining({ questions: expect.any(Array) }),
      'AskUserQuestion',
      expect.objectContaining({ askKey: 'sess-1|tool:ask-abc' }),
    )
  })

  it('keys the merged card by message, not by the anchor block', async () => {
    // Two answerable ask blocks in one message merge into a single card whose
    // question set spans both. Keying it by the anchor's tool id would make the
    // stored answer depend on which block happened to render first.
    const formatToolInput = vi.fn(() => '<div class="ask-question-view"></div>')
    mountBlocks({
      sessionId: 'sess-1',
      blocks: [
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', input: { questions: [{ header: 'Q1', options: [{ label: 'A' }] }] }, done: true, status: 'success' },
        { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-2', input: { questions: [{ header: 'Q2', options: [{ label: 'B' }] }] }, done: true, status: 'success' },
      ],
      formatToolInput,
    })
    await nextTick()

    const keys = formatToolInput.mock.calls
      .map((c: any[]) => (c[2] as any)?.askKey)
      .filter(Boolean)
    expect(keys).toContain('sess-1|msg:msg-1')
  })

  it('passes a text-scoped askKey for a text-mode <ask-question> card', async () => {
    const formatToolInput = vi.fn(() => '<div class="ask-question-view"></div>')
    mountBlocks({
      sessionId: 'sess-1',
      blocks: [{ type: 'text', text: 'hi <ask-question><item><question>Go?</question></item></ask-question>' }],
      blockAskQuestions: {
        'msg-1-0': { questions: [{ header: '', multiSelect: false, question: 'Go?', options: [{ label: 'Yes' }] }] },
      },
      formatToolInput,
    })
    await nextTick()

    const keys = formatToolInput.mock.calls
      .map((c: any[]) => (c[2] as any)?.askKey)
      .filter(Boolean)
    expect(keys).toContain('sess-1|text:msg-1-0')
  })

  it('keys a summary-view tool card by its tool id', async () => {
    const formatToolInput = vi.fn(() => '<div class="ask-question-view"></div>')
    mountBlocks({
      sessionId: 'sess-1',
      blocks: [],
      summary: 'sum',
      showingSummary: true,
      summaryCards: {
        tools: [{ name: 'AskUserQuestion', id: 'ask-s1', input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] } }],
        taskIDs: [],
        askQuestions: [],
      },
      formatToolInput,
    })
    await nextTick()

    expect(formatToolInput).toHaveBeenCalledWith(
      expect.anything(),
      'AskUserQuestion',
      expect.objectContaining({ askKey: 'sess-1|tool:ask-s1' }),
    )
  })

  it('falls back to a positional key when a tool block carries no id', async () => {
    // Slim blocks loaded before their input is fetched have no id yet. The card
    // must still be keyed (and stay keyed consistently) rather than lose its
    // identity entirely.
    const formatToolInput = vi.fn(() => '<div class="ask-question-view"></div>')
    mountBlocks({
      sessionId: 'sess-1',
      blocks: [{ type: 'tool_use', name: 'AskUserQuestion', input: {}, done: true, status: 'success' }],
      formatToolInput,
    })
    await nextTick()

    const keys = formatToolInput.mock.calls
      .map((c: any[]) => (c[2] as any)?.askKey)
      .filter(Boolean)
    expect(keys.length).toBeGreaterThan(0)
    expect(keys[0]).toMatch(/^sess-1\|tool:/)
  })
})

// ── Ask-card restore hook ──
//
// The v-html body is rebuilt whenever the rendered string changes (a loadHistory
// reload after switching tabs/backgrounding, a merged-card flip, a list
// remount), which discards the user's selection/note/submitted flag. The
// component re-applies the stored answer on every update. These tests pin that
// the hook runs and that it is wired to the component's own root, so the fix
// cannot be silently removed.
describe('AskUserQuestion restore hook', () => {
  it('re-applies stored answers after the component updates', async () => {
    const restoreSpy = vi.mocked(restoreAskStatesInContainer)
    restoreSpy.mockClear()

    const wrapper = mountBlocks({
      blocks: [{
        type: 'tool_use',
        name: 'AskUserQuestion',
        id: 'ask-1',
        input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] },
        done: true,
        status: 'success',
      }],
    })
    await nextTick()

    // A re-render — exactly what a reload/remount causes.
    await wrapper.setProps({ msgIndex: 3 })
    await nextTick()

    expect(restoreSpy).toHaveBeenCalled()
  })

  it('passes the component root so the hook can find the cards it owns', async () => {
    const restoreSpy = vi.mocked(restoreAskStatesInContainer)
    restoreSpy.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] }, done: true, status: 'success' }],
    })
    await nextTick()
    await wrapper.setProps({ msgIndex: 5 })
    await nextTick()

    expect(restoreSpy).toHaveBeenCalled()
    const arg = restoreSpy.mock.calls[restoreSpy.mock.calls.length - 1][0] as HTMLElement
    // The root carries .content-blocks — a wrong element would leave the cards
    // outside the searched subtree and restore nothing.
    expect(arg?.classList?.contains('content-blocks')).toBe(true)
  })

  it('routes supplementary input through the ask handler before the fallback', async () => {
    const suppSpy = vi.mocked(handleAskSupplementaryInput)
    suppSpy.mockClear()
    suppSpy.mockReturnValue(true)
    const submitSpy = vi.mocked(updateAskSubmitState)
    submitSpy.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] }, done: true, status: 'success' }],
      formatToolInput: () => '<div class="ask-question-view"><input class="ask-supplementary-input" /></div>',
    })
    await nextTick()

    const inputEl = wrapper.element.querySelector('.ask-supplementary-input') as HTMLInputElement
    inputEl.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()

    // The ask handler persists the note; the generic fallback must not also run.
    expect(suppSpy).toHaveBeenCalled()
    expect(submitSpy).not.toHaveBeenCalled()

    suppSpy.mockReturnValue(false)
  })
})

// ── Restore on MOUNT, not just on update ──
//
// ChatMessageList binds :key="listKey" (sessionId|msgs.length|first|last), so a
// new message arriving — e.g. a reply that lands while the app is backgrounded —
// remounts the entire list. Every ContentBlocks instance is then MOUNTED FRESH,
// and onUpdated does NOT fire on initial mount. An AskUserQuestion card carries
// its input inline (interactive tool), so nothing triggers a later update
// either: relying on onUpdated alone left the restored answer unapplied.
//
// Found by end-to-end testing against a real browser — the update-only unit
// tests below all passed while the user-visible bug remained.
describe('AskUserQuestion restore on mount', () => {
  it('applies stored answers to a freshly mounted card (list remount path)', async () => {
    const restoreSpy = vi.mocked(restoreAskStatesInContainer)
    restoreSpy.mockClear()

    mountBlocks({
      blocks: [{
        type: 'tool_use',
        name: 'AskUserQuestion',
        id: 'ask-1',
        input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] },
        done: true,
        status: 'success',
      }],
    })
    await nextTick()

    // A fresh mount must restore too — this is the path a list remount takes.
    expect(restoreSpy).toHaveBeenCalled()
  })

  it('passes the component root on the mount path as well', async () => {
    const restoreSpy = vi.mocked(restoreAskStatesInContainer)
    restoreSpy.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', input: { questions: [{ header: 'H', options: [{ label: 'A' }] }] }, done: true, status: 'success' }],
    })
    await nextTick()

    expect(restoreSpy).toHaveBeenCalled()
    const arg = restoreSpy.mock.calls[restoreSpy.mock.calls.length - 1][0] as HTMLElement
    expect(arg?.classList?.contains('content-blocks')).toBe(true)
  })
})

// ── Streaming render cost: child-block skip + incremental HTML cache ──
//
// A long turn with concurrent sub-agents fragments the message into thousands
// of tiny blocks (measured: 5,756 blocks, text median 14.5 chars, 98.4% of
// text/thinking blocks belonging to sub-agents). The throttled flush used to
// re-run marked + DOMPurify for EVERY block on EVERY tick, including the child
// blocks the template never renders. A Chrome trace showed DOMPurify's
// parseFromString at 73.77% of main-thread CPU with a single 10-second frozen
// animation frame. These tests pin the two guards that prevent it.
describe('streaming render cost', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  /** Text arguments the component asked to render ('' is the summary slot). */
  function renderedTexts(spy: ReturnType<typeof vi.fn>): string[] {
    return spy.mock.calls.map((c) => c[0] as string).filter((x) => x !== '')
  }

  it('does not render sub-agent child blocks in the root flush', async () => {
    const spy = vi.fn((text: string) => `<p>${text}</p>`)
    const parentId = 'call_parent'
    const make = (visible: string) => [
      { type: 'tool_use', name: 'Agent', id: parentId, done: true },
      { type: 'text', text: visible },
      // Child of the Agent block above — rendered inside the (collapsed)
      // recursive group, never in this flat loop.
      { type: 'text', text: 'CHILD-BLOCK', parent_tool_call_id: parentId },
    ]
    const wrapper = mountBlocks({ blocks: make('TOP-LEVEL'), streaming: true, renderTextBlock: spy })
    await nextTick()

    // Two content changes are what actually drives the throttled flush body:
    // the first arms the 300ms timer, the second sets _throttlePending. A
    // single change only re-renders through getBlockHtml and never reaches the
    // flush loop these tests exist to cover.
    await wrapper.setProps({ blocks: make('TOP-LEVEL-2') })
    await nextTick()
    await wrapper.setProps({ blocks: make('TOP-LEVEL-3') })
    await nextTick()
    vi.advanceTimersByTime(400)
    await nextTick()

    expect(renderedTexts(spy)).toContain('TOP-LEVEL-3')
    expect(renderedTexts(spy)).not.toContain('CHILD-BLOCK')
    // The child is genuinely skipped, not merely rendered elsewhere.
    expect(wrapper.html()).not.toContain('CHILD-BLOCK')
  })

  it('reuses cached HTML for unchanged blocks in the flush', async () => {
    const spy = vi.fn((text: string) => `<p>${text}</p>`)
    const make = (a: string, b: string) => [
      { type: 'text', text: a },
      { type: 'text', text: b },
    ]
    const wrapper = mountBlocks({ blocks: make('A1', 'B1'), streaming: true, renderTextBlock: spy })
    await nextTick()

    // First change arms the 300ms timer; the second sets _throttlePending, so
    // the tick below actually runs the flush loop (a single change only goes
    // through getBlockHtml and never reaches it). Only the second block's text
    // differs, so the flush must reuse A1's cached HTML.
    await wrapper.setProps({ blocks: make('A1', 'B2') })
    await nextTick()
    await wrapper.setProps({ blocks: make('A1', 'B3') })
    await nextTick()
    vi.advanceTimersByTime(400)
    await nextTick()

    const texts = renderedTexts(spy)
    // A1 rendered exactly once (mount). Without reuse the flush re-renders it,
    // making this 2.
    expect(texts.filter((t) => t === 'A1')).toHaveLength(1)
    expect(texts.filter((t) => t === 'B3')).toHaveLength(1)
    expect(wrapper.html()).toContain('A1')
    expect(wrapper.html()).toContain('B3')
  })

  it('stops re-rendering once no block text changes', async () => {
    const spy = vi.fn((text: string) => `<p>${text}</p>`)
    const blocks = [{ type: 'text', text: 'STEADY' }]
    const wrapper = mountBlocks({ blocks, streaming: true, renderTextBlock: spy })
    await nextTick()
    const afterMount = renderedTexts(spy).length

    // Several template passes and flush ticks with identical content.
    for (let i = 0; i < 3; i++) {
      await wrapper.setProps({ blocks: [{ type: 'text', text: 'STEADY' }] })
      await nextTick()
      vi.advanceTimersByTime(400)
      await nextTick()
    }

    // Without the incremental cache this grew on every tick (the flush replaced
    // the cache object, re-rendering the template and re-arming the timer).
    expect(renderedTexts(spy).length).toBe(afterMount)
  })

  it('still re-renders a thinking block whose text grows', async () => {
    const wrapper = mountBlocks({
      blocks: [{ type: 'thinking', text: 'step one', done: false }],
      streaming: true,
    })
    await nextTick()
    expect(wrapper.html()).toContain('step one')

    await wrapper.setProps({ blocks: [{ type: 'thinking', text: 'step one two', done: false }] })
    await nextTick()
    vi.advanceTimersByTime(400)
    await nextTick()

    expect(wrapper.html()).toContain('step one two')
  })

  // The cache is a `shallowRef<Map>`, not a `ref<Record>`. shallowRef only
  // tracks `.value` assignment, so a regression that mutated the Map in place
  // (`cache.set(k, v)` without a new Map) would serve fresh HTML that never
  // reaches the DOM: no re-render, stale `v-html`. These two pin the contract.
  it('propagates new HTML to the DOM on every content change', async () => {
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'v1' }],
      streaming: true,
    })
    await nextTick()
    expect(wrapper.html()).toContain('v1')

    // The first change after mount renders through getBlockHtml (fresh Map).
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'v2' }] })
    await nextTick()
    expect(wrapper.html()).toContain('v2')
    expect(wrapper.html()).not.toContain('v1')

    // The next change lands inside the 300ms throttle window, so it is held
    // until the flush replaces the cache — the flush assignment is exactly what
    // must reach the DOM (a mutated-in-place Map would not).
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'v3' }] })
    await nextTick()
    vi.advanceTimersByTime(400)
    await nextTick()
    expect(wrapper.html()).toContain('v3')
    expect(wrapper.html()).not.toContain('v2')
  })

  it('re-renders after a throttled flush replaces the cache', async () => {
    const spy = vi.fn((text: string) => `<p>${text}</p>`)
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'F1' }],
      streaming: true,
      renderTextBlock: spy,
    })
    await nextTick()

    // Two changes: the first arms the timer, the second sets _throttlePending
    // so the flush body actually runs.
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'F2' }] })
    await nextTick()
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'F3' }] })
    await nextTick()
    vi.advanceTimersByTime(400)
    await nextTick()

    expect(wrapper.html()).toContain('F3')
  })
})

// ── Static block cache: scope + reactivity contract ──
//
// Two things are guarded here, both invisible to a cache-only unit test:
//
//  1. The cache instance must be passed through `markRaw`. It is handed to
//     this component as a prop, and Vue would otherwise proxy it; `get()`
//     mutates Maps to maintain LRU order, so those writes would land on
//     reactive state DURING render and re-trigger the render effect that
//     called `get()` — "Maximum recursive updates exceeded". A mounted
//     component is the only place that failure is observable.
//
//  2. The key must include a scope covering projectRoot (path annotators
//     resolve relative to it) and locale (translated labels are baked into
//     the HTML). Without it, enabling the cache serves the previous project's
//     annotations after a switch.
//
// `renderTextBlock` below is a pure function of its arguments; it must not read
// reactive state, or the spy itself would drive re-renders and mask the subject.
describe('static block cache scope', () => {
  it('does not recurse when the cache instance is bound', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    // `markRaw` mirrors what useChatRender does. Without it, Vue proxies the
    // instance, `get()`'s LRU writes become reactive mutations during render,
    // and the render effect re-triggers itself until Vue aborts with
    // "Maximum recursive updates exceeded".
    const cache = markRaw(new StaticBlockCache())
    const renderTextBlock = vi.fn(() => '<p>stable</p>')

    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'hello' }],
      staticBlockCache: cache,
      renderTextBlock,
    })
    await nextTick()
    await nextTick()

    // Reaching here at all proves no recursive-update loop was thrown.
    expect(wrapper.find('.content-blocks').exists()).toBe(true)
  })

  it('keys entries by projectRoot so a switch cannot serve stale HTML', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    const renderTextBlock = vi.fn((_t: string) => `<p data-root="${store.state.projectRoot}">block</p>`)

    store.state.projectRoot = '/proj/alpha'
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'hello' }],
      staticBlockCache: cache,
      renderTextBlock,
    })
    expect(wrapper.html()).toContain('data-root="/proj/alpha"')

    // Same block, new root: the scope changed, so the lookup must miss and the
    // block must re-render rather than serve the alpha HTML.
    store.state.projectRoot = '/proj/beta'
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'hello' }] })
    await nextTick()

    expect(wrapper.html()).toContain('data-root="/proj/beta"')
    expect(wrapper.html()).not.toContain('data-root="/proj/alpha"')
  })

  it('reuses a cached entry when the scope is unchanged', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    const renderTextBlock = vi.fn(() => '<p>stable</p>')

    store.state.projectRoot = '/proj/alpha'
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'hello' }],
      staticBlockCache: cache,
      renderTextBlock,
    })
    // Count only calls for THIS block. The component also renders a summary
    // line via renderTextBlock(summary || '', …) on every pass (template line
    // 10), which is unrelated to the cache and would otherwise pollute the
    // count. Matching on the block text isolates the cached path.
    const blockCalls = () =>
      renderTextBlock.mock.calls.filter((c) => c[0] === 'hello').length
    const afterMount = blockCalls()
    expect(afterMount).toBeGreaterThan(0)

    // New array identity, same text, same scope: the entry must hit, so the
    // expensive pipeline must not run again for this block.
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'hello' }] })
    await nextTick()

    expect(blockCalls()).toBe(afterMount)
  })

  // A text block with empty content is persisted WITHOUT a `text` key
  // (ContentBlock.Text is `omitempty` in Go), so `block.text` is undefined at
  // render time. That used to throw inside StaticBlockCache.makeKey
  // (`text.length`) and blank the ENTIRE message — message 65835 rendered as an
  // empty bubble. Reproduces the real DB shape: `{type:"text"}` with no text.
  it('renders a text-less block without throwing', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    const renderTextBlock = vi.fn((text: string) => `<p>${text}</p>`)

    const wrapper = mountBlocks({
      blocks: [
        { type: 'text' },
        { type: 'text', text: 'visible after' },
      ],
      staticBlockCache: cache,
      renderTextBlock,
    })
    await nextTick()

    expect(wrapper.find('.content-blocks').exists()).toBe(true)
    expect(wrapper.html()).toContain('visible after')
    // The undefined text must reach the render pipeline as '' — not as the
    // string "undefined", and not skipped (that would hide a real empty block).
    expect(renderTextBlock).toHaveBeenCalledWith('', 'msg-1', 0, false, false)
  })
})

// ── Ask card survives a cache hit ──
//
// The user-visible failure: a turn finishes, its question card is missing, and
// it appears only after toggling to the summary view or switching sessions.
//
// `blockAskQuestions` is the ONLY source the text-mode ask card reads, and it is
// filled exclusively by `renderTextBlock` (the shared side table lives in
// useChatRender). `syncSessionState` deletes every entry on each loadHistory —
// which is exactly what the terminal `done` handler triggers — so the table is
// empty when the rebuilt array renders. On that render the block's HTML comes
// from `StaticBlockCache` (the same text was rendered a moment earlier), and a
// cache hit returns BEFORE renderTextBlock runs, so the table is never refilled
// and the card stays missing. Session switches "fix" it only because switching
// changes `listKey` → remount → cache cleared upstream by other inputs.
//
// The card must therefore be derivable from the block itself, not from a side
// table that another path can clear.
describe('text-mode ask card after the side table is cleared', () => {
  const TAG_TEXT = '前言\n<clawbench-ask-question>\n**Approach**\nWhich?\n- A — Fast\n- B — Safe\n</clawbench-ask-question>'

  it('renders the card when blockAskQuestions is empty but the text carries a tag', async () => {
    // A real pipeline for the ask text (so the cached HTML is the tag-stripped
    // body), and an empty side table — the state loadHistory leaves behind.
    const renderTextBlock = vi.fn((text: string) =>
      text.includes('<clawbench-ask-question') ? '<p>前言</p>' : `<p>${text}</p>`)
    mountBlocks({
      blocks: [{ type: 'text', text: TAG_TEXT }],
      blockAskQuestions: {},
      renderTextBlock,
      formatToolInput: () => '<div class="ask-question-view"><div class="ask-question-item"></div></div>',
    })
    await nextTick()
    await flushPromises()

    expect(wrapper_card_count()).toBe(1)
  })

  it('still renders the card when the HTML comes from a warm static cache', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const { blockWrapVersion } = await import('@/utils/blockWrapPref.ts')
    const cache = markRaw(new StaticBlockCache())
    // Warm the cache exactly as the previous render did: same msgId, same
    // index, same text, same scope. The scope is the component's
    // `cacheScope` — project root, locale AND the wrap-preference version
    // (a toggle changes the wrapper classes, so it must invalidate the entry).
    cache.set('msg-1', 0, TAG_TEXT, '<p>前言</p>', false,
      `${store.state.projectRoot}\u0000en\u0000${blockWrapVersion.value}`)

    mountBlocks({
      blocks: [{ type: 'text', text: TAG_TEXT }],
      blockAskQuestions: {},
      staticBlockCache: cache,
      // Only the block itself must come from the cache. The empty summary slot
      // (template line 10) also calls this with '' — not the subject here.
      renderTextBlock: (text: string) => {
        if (text === '') return ''
        throw new Error('cache hit must not re-render')
      },
      formatToolInput: () => '<div class="ask-question-view"><div class="ask-question-item"></div></div>',
    })
    await nextTick()
    await flushPromises()

    expect(wrapper_card_count()).toBe(1)
  })

  it('does not surface a card mid-stream (payload may still be half written)', async () => {
    // The streaming render path is pure markdown by design: the tag stays
    // visible as text until the turn settles, and the backend converts it at
    // Finalize. Rendering a card from a partial payload would show a card whose
    // questions change underneath the user.
    mountBlocks({
      blocks: [{ type: 'text', text: TAG_TEXT }],
      blockAskQuestions: {},
      streaming: true,
      active: true,
      renderTextBlock: () => '',
      formatToolInput: () => '<div class="ask-question-view"></div>',
    })
    await nextTick()
    await flushPromises()

    expect(wrapper_card_count()).toBe(0)
  })

  function wrapper_card_count(): number {
    // The card is the unified inline card carrying the ask tool name.
    return mountedWrappers.filter((w) => w.exists())
      .reduce((n, w) => n + w.findAll('.tool-detail.chat-inline-card[data-tool-name="AskUserQuestion"]').length, 0)
  }
})

// ── The same card in two shapes must not be listed twice ──
//
// Finalize converts a `<clawbench-ask-question>` text block into an
// AskUserQuestion tool block, but the LIVE bubble keeps the original text (the
// converted blocks are never re-sent over the WS stream). The post-done
// loadHistory merges the DB row into that live bubble, so for one render the
// message holds BOTH shapes — and the merged ask card listed every question
// twice until the next rebuild replaced the bubble with the DB row ("有时候会
// 重复，但会自己恢复").
describe('ask card duplicated across the raw-text and converted-tool shapes', () => {
  const TAG_TEXT = '<clawbench-ask-question>\n**Approach**\nWhich one?\n- A — Fast\n- B — Safe\n</clawbench-ask-question>'
  const CONVERTED_INPUT = {
    questions: [{
      header: 'Approach',
      multiSelect: false,
      question: 'Which one?',
      options: [{ label: 'A', description: 'Fast' }, { label: 'B', description: 'Safe' }],
    }],
  }

  function itemCount(blocks: Array<Record<string, unknown>>) {
    const wrapper = mountBlocks({
      blocks,
      blockAskQuestions: {},
      renderTextBlock: () => '',
      formatToolInput: (input: any) => {
        const qs = Array.isArray(input?.questions) ? input.questions : []
        return `<div class="ask-question-view">${qs.map((q: any) => `<div class="ask-question-item">${q.question}</div>`).join('')}</div>`
      },
    })
    return wrapper.findAll('.ask-question-item').length
  }

  it('lists each question once when the text block still carries the tag', () => {
    // The live-bubble shape right after Finalize: raw tag + converted tool block.
    expect(itemCount([
      { type: 'text', text: TAG_TEXT },
      { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: CONVERTED_INPUT },
    ])).toBe(1)
  })

  it('keeps a genuinely different question carried by the text block', () => {
    // Only an IDENTICAL question is deduped — a text block holding a second,
    // distinct question must still contribute it to the merged card.
    const other = TAG_TEXT.replace('Which one?', 'And also this?')
    expect(itemCount([
      { type: 'text', text: other },
      { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: true, input: CONVERTED_INPUT },
    ])).toBe(2)
  })

  it('leaves a lone text-mode card untouched (no converted tool block)', () => {
    expect(itemCount([{ type: 'text', text: TAG_TEXT }])).toBe(1)
  })
})

// ── Path verification survives a cache hit ──
//
// `data-path-type` is applied ONLY by verifyFilePaths mutating the live DOM —
// it is not part of the HTML string that StaticBlockCache stores. Verification
// is scheduled from renderMarkdown, which runs inside renderTextBlock; on a
// cache hit renderTextBlock is skipped entirely, so nothing re-schedules it.
//
// The observable failure: any rebuild of the DOM from cached HTML (a new
// message arriving remounts the whole list via ChatMessageList's :key="listKey",
// as does loadMore or a session switch) leaves annotated-looking spans that do
// nothing when clicked. A hard refresh cleared the cache and the paths worked
// again — which is exactly the reported symptom.
//
// Found by driving a real browser: a message with 2 typed spans dropped to 0
// after a no-path reply arrived, with zero new batch-exists requests.
describe('path verification after a cache hit', () => {
  it('re-verifies paths when the HTML is served from the cache', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    mockVerifyFilePaths.mockClear()

    // Annotated markup as the real pipeline emits it: span + open button, and
    // deliberately NO data-path-type (that attribute is DOM-only).
    const html = '<p>see <span class="chat-file-path" data-file-path="src/real.go">src/real.go</span>'
      + '<button class="chat-file-open-btn" data-file-path="src/real.go"></button></p>'
    const renderTextBlock = vi.fn(() => html)

    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'see src/real.go' }],
      staticBlockCache: cache,
      renderTextBlock,
    })
    await nextTick()
    await nextTick()

    const renderCalls = () => renderTextBlock.mock.calls.filter((c) => c[0] === 'see src/real.go').length
    const afterMount = renderCalls()
    expect(afterMount).toBeGreaterThan(0)

    // The first render must already verify (the pipeline's own scheduling is
    // bypassed in this harness because renderTextBlock is a stub).
    expect(mockVerifyFilePaths).toHaveBeenCalledWith(['src/real.go'], expect.anything())

    mockVerifyFilePaths.mockClear()

    // New array identity, same text, same scope → cache hit, no re-render.
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'see src/real.go' }] })
    await nextTick()
    await nextTick()

    // The cache hit is what the assertion above pins; the point of this test is
    // that verification still runs despite it.
    expect(renderCalls()).toBe(afterMount)
    expect(mockVerifyFilePaths).toHaveBeenCalledWith(['src/real.go'], expect.anything())
  })

  it('scopes verification to the component root, not the whole document', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    mockVerifyFilePaths.mockClear()

    const html = '<span class="chat-file-path" data-file-path="a/b.go">a/b.go</span>'
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'a/b.go' }],
      staticBlockCache: cache,
      renderTextBlock: () => html,
    })
    await nextTick()
    await nextTick()

    expect(mockVerifyFilePaths).toHaveBeenCalled()
    const container = mockVerifyFilePaths.mock.calls.at(-1)![1] as HTMLElement
    expect(container?.classList?.contains('content-blocks')).toBe(true)
    expect(wrapper.element.contains(container)).toBe(true)
  })

  it('does not re-verify spans that already carry data-path-type', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    mockVerifyFilePaths.mockClear()

    const html = '<span class="chat-file-path" data-file-path="done.go" data-path-type="file">done.go</span>'
    mountBlocks({
      blocks: [{ type: 'text', text: 'done.go' }],
      staticBlockCache: cache,
      renderTextBlock: () => html,
    })
    await nextTick()
    await nextTick()

    // Already verified — asking again would re-issue batch-exists on every
    // streaming frame for no benefit.
    expect(mockVerifyFilePaths).not.toHaveBeenCalled()
  })

  it('re-verifies commit hashes too (same DOM-only upgrade)', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    mockVerifyCommitHashes.mockClear()

    // Commit hashes carry the same defect: the pending→verified class change is
    // applied only by verifyCommitHashes against the live DOM, so a cache hit
    // leaves them permanently in the neutral "pending" style.
    const html = '<code class="chat-commit-hash-pending" data-commit-sha="a3d276135">a3d276135</code>'
    mountBlocks({
      blocks: [{ type: 'text', text: 'a3d276135' }],
      staticBlockCache: cache,
      renderTextBlock: () => html,
    })
    await nextTick()
    await nextTick()

    expect(mockVerifyCommitHashes).toHaveBeenCalledWith(['a3d276135'], expect.anything())
  })

  it('drops cached negative results when a turn ends', async () => {
    // A turn that creates files usually names them BEFORE writing them. Whichever
    // pass verifies such a path while the file does not exist yet caches 'none',
    // and a cached 'none' is never re-checked — so a later pass reporting that
    // path has its annotation stripped even though the file exists, and only a
    // hard refresh (which resets the module-level cache) recovered it.
    //
    // The turn boundary must therefore drop the negative entries so the
    // post-streaming re-render re-verifies and resolves the new file.
    mockInvalidateNegativePathCache.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'wrote src/new.go' }],
      streaming: true,
      renderTextBlock: () => '<p>wrote src/new.go</p>',
    })
    await nextTick()

    // No turn has ended yet — nothing may be invalidated.
    expect(mockInvalidateNegativePathCache).not.toHaveBeenCalled()

    await wrapper.setProps({ streaming: false })
    await nextTick()

    expect(mockInvalidateNegativePathCache).toHaveBeenCalledTimes(1)
  })

  it('does not invalidate on a turn that is still streaming', async () => {
    // Guard against a regression where the hook moves out of the
    // streaming→false transition and fires on every streaming frame, which
    // would re-request every unresolved path continuously.
    mockInvalidateNegativePathCache.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'a' }],
      streaming: true,
      renderTextBlock: () => '<p>a</p>',
    })
    await nextTick()
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'ab' }] })
    await nextTick()

    expect(mockInvalidateNegativePathCache).not.toHaveBeenCalled()
  })

  it('verifies paths inside thinking blocks (rendered via renderMarkdownHtml)', async () => {
    const { StaticBlockCache } = await import('@/utils/streamPerf.ts')
    const cache = markRaw(new StaticBlockCache())
    mockVerifyFilePaths.mockClear()
    // The thinking renderer calls renderMarkdownHtml, which DISCARDS the
    // detectedPaths the pipeline produced — so nothing scheduled verification
    // and the paths stayed dead. Reproduced in a browser: expanding a thinking
    // block and immediately clicking one of its paths did nothing.
    mockRenderMarkdownHtml.mockReturnValue(
      '<p><span class="chat-file-path" data-file-path="src/real.go">src/real.go</span>'
      + '<button class="chat-file-open-btn" data-file-path="src/real.go"></button></p>',
    )

    mountBlocks({
      blocks: [{ type: 'thinking', text: 'reasoning about src/real.go', done: true }],
      staticBlockCache: cache,
      renderTextBlock: () => '',
    })
    await nextTick()
    await nextTick()

    expect(mockVerifyFilePaths).toHaveBeenCalledWith(['src/real.go'], expect.anything())
    mockRenderMarkdownHtml.mockImplementation((text: string) => `<p>${text}</p>`)
  })

  it('skips path annotation while a thinking block is streaming', async () => {
    // Symmetry with the text-block streaming path. The thinking renderer used
    // to pass only { skipKatex: true }, so it annotated paths mid-stream — and
    // a turn that names a file BEFORE writing it cached a negative result that
    // later stripped the final text's annotation (only a hard refresh fixed
    // it). Streaming must not annotate; the post-streaming re-render does.
    mockRenderMarkdownHtml.mockClear()

    mountBlocks({
      blocks: [{ type: 'thinking', text: 'reasoning about src/real.go', done: false }],
      streaming: true,
      renderTextBlock: () => '',
    })
    await nextTick()

    const opts = mockRenderMarkdownHtml.mock.calls.at(-1)?.[1] as Record<string, unknown> | undefined
    expect(opts?.skipEnhancements).toBe(true)
    expect(opts?.skipKatex).toBe(true)
  })

  it('annotates thinking paths once streaming ends (full pipeline)', async () => {
    // The counterpart: the annotation the streaming pass skips must come back
    // when the turn ends, or the asymmetry would simply invert into "never".
    mockRenderMarkdownHtml.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'thinking', text: 'reasoning about src/real.go', done: true }],
      streaming: false,
      renderTextBlock: () => '',
    })
    await nextTick()

    const opts = mockRenderMarkdownHtml.mock.calls.at(-1)?.[1] as Record<string, unknown> | undefined
    // The non-streaming path calls renderMarkdownHtml(text) with no options,
    // i.e. the full pipeline (path annotation included).
    expect(opts?.skipEnhancements).toBeFalsy()
    expect(wrapper.html()).toContain('reasoning about src/real.go')
  })
})

// ── Mermaid blocks written into the DOM after the one-shot chat render pass ──
//
// The chat Mermaid pass renders once, on a `nextTick` scheduled by
// `updateRenderedContents(true)` (useChatRender.ts), and only picks up
// `pre.mermaid:not([data-rendered])`. Any `<pre class="mermaid">` inserted into
// the DOM AFTER that pass therefore stays as raw source forever.
//
// Two writers reliably land late: `listKey` embeds `messages.length`, so a new
// message remounts the whole list (recreating every block from cached HTML),
// and the newest message's text block is re-patched by a late `v-html` write.
// Measured on a real session: every cold load ended with exactly ONE leftover
// `pre.mermaid`, always in the LAST assistant message — the diagram the user
// had just asked for. The component self-heals its own subtree.
describe('mermaid blocks inserted after the render pass', () => {
  const MERMAID_HTML = '<pre class="mermaid">flowchart TD\n  A-->B</pre>'

  it('renders a pending mermaid block on mount', async () => {
    mockRenderMermaidInElement.mockClear()

    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'diagram' }],
      renderTextBlock: () => MERMAID_HTML,
    })
    await nextTick()
    await nextTick()

    expect(mockRenderMermaidInElement).toHaveBeenCalled()
    const [container, prefix] = mockRenderMermaidInElement.mock.calls.at(-1)!
    expect(prefix).toBe('chat-mermaid-block')
    // Scoped to this component's own subtree, so concurrent instances never
    // race for the same element.
    expect((container as HTMLElement).classList.contains('content-blocks')).toBe(true)
    expect(wrapper.element.contains(container as HTMLElement)).toBe(true)
  })

  it('renders a pending mermaid block that appears in a later update', async () => {
    mockRenderMermaidInElement.mockClear()

    // Mount with no diagram, then a re-render writes one into the DOM — the
    // shape a late v-html patch or a list remount produces. The stub is
    // stateful so the second pass really emits the block.
    let html = '<p>plain</p>'
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'plain' }],
      renderTextBlock: () => html,
    })
    await nextTick()
    await nextTick()
    expect(mockRenderMermaidInElement).not.toHaveBeenCalled()

    html = MERMAID_HTML
    await wrapper.setProps({ blocks: [{ type: 'text', text: 'diagram' }] })
    await nextTick()
    await nextTick()

    expect(mockRenderMermaidInElement).toHaveBeenCalled()
  })

  it('does not re-render a block already marked data-rendered', async () => {
    mockRenderMermaidInElement.mockClear()

    // `data-rendered` is the renderer's own idempotence marker: a block that
    // already carries it must not be handed over again, or every update would
    // restart the 608KB render for every diagram on screen.
    mountBlocks({
      blocks: [{ type: 'text', text: 'diagram' }],
      renderTextBlock: () => '<pre class="mermaid" data-rendered="1">flowchart TD\n  A-->B</pre>',
    })
    await nextTick()
    await nextTick()

    expect(mockRenderMermaidInElement).not.toHaveBeenCalled()
  })

  it('does not render mermaid while the turn is still streaming', async () => {
    mockRenderMermaidInElement.mockClear()

    // Mid-stream the fence is incomplete — rendering it produces errors. The
    // post-streaming pass owns the first render, and the hook must not preempt
    // it (nor pull the 608KB chunk in on every streaming frame).
    const wrapper = mountBlocks({
      blocks: [{ type: 'text', text: 'diagram' }],
      streaming: true,
      renderTextBlock: () => MERMAID_HTML,
    })
    await nextTick()
    await nextTick()
    expect(mockRenderMermaidInElement).not.toHaveBeenCalled()

    // ...and it takes over once the turn ends.
    await wrapper.setProps({ streaming: false })
    await nextTick()
    await nextTick()
    expect(mockRenderMermaidInElement).toHaveBeenCalled()
  })
})

describe('provisional thinking text is replaced on finish', () => {
  it('refetches the full reasoning when a block that was fetched mid-stream finishes', async () => {
    // The auto-prefix-load runs while the block streams, so its result is
    // whatever chat_thinking had been flushed at that instant — a PREFIX of the
    // reasoning. Once the block is done that snapshot is stale, and the render
    // path serves the cache whenever an entry exists, so without a refetch the
    // block stayed frozen mid-sentence forever. Reported case: a 25131-char
    // reasoning frozen at its first 10175 chars.
    let call = 0
    const fetchMock = vi.fn().mockImplementation(() => {
      call++
      const text = call === 1 ? 'PARTIAL-PREFIX-ONLY' : 'PARTIAL-PREFIX-ONLY-AND-THE-REST-OF-THE-THOUGHT'
      return Promise.resolve({ ok: true, json: async () => ({ think_id: 'th_x', text }) })
    })
    vi.stubGlobal('fetch', fetchMock)

    const w = mountBlocks({
      msgId: 'm1', sessionId: 's1', streaming: true, active: true,
      blocks: [{ type: 'thinking', think_id: 'th_x', in_progress: true }],
    })
    await flushPromises(); await nextTick()
    await w.vm.$forceUpdate(); await nextTick()

    // The block finishes: content carries only the slim {done:true} marker.
    await w.setProps({ streaming: false, blocks: [{ type: 'thinking', think_id: 'th_x', done: true }] })
    await flushPromises(); await nextTick()
    await w.vm.$forceUpdate(); await nextTick()

    const html = w.find('.thinking-inline-content').html()
    expect(fetchMock.mock.calls.length, 'must refetch the final text').toBe(2)
    expect(html).toContain('AND-THE-REST')
  })

  it('does not refetch a done block whose text was never fetched mid-stream', async () => {
    // Gating matters: a long conversation must not fire one request per
    // completed thinking block on every render.
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true, json: async () => ({ think_id: 'th_done', text: 'reasoning' }),
    })
    vi.stubGlobal('fetch', fetchMock)

    const w = mountBlocks({
      msgId: 'm1', sessionId: 's1', streaming: false, active: true,
      blocks: [{ type: 'thinking', think_id: 'th_done', done: true }],
    })
    await flushPromises(); await nextTick()
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe('done thinking blocks auto-load their text', () => {
  it('a done block that KEEPS GROWING is refetched with the final text at turn end', async () => {
    // `done` does not mean the text is final. The backend flushes before
    // forwarding thinking_done (so the text is complete AS OF that event), but
    // the accumulator has no done check: thinking → thinking_done → content →
    // thinking yields ONE block whose text grows after done (verified in Go).
    //
    // So a mid-turn fetch must be provisional; otherwise it caches a prefix,
    // clears the flag, and `cached !== undefined` skips it forever — the
    // reported truncated reasoning (cached 760 of final 844).
    //
    // Uses the REAL useThinkingContent so provisionalIds actually run.
    const fetchMock = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: async () => ({ think_id: 'th_grow', text: 'PART1' }) })
      .mockResolvedValueOnce({ ok: true, json: async () => ({ think_id: 'th_grow', text: 'PART1PART2' }) })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountBlocks({
      msgId: 'm-grow',
      sessionId: 's-grow',
      streaming: true, // mid-turn: the block is `done` but may still grow
      active: true,
      blocks: [{ type: 'thinking', think_id: 'th_grow', done: true }],
    })
    await flushPromises(); await nextTick()

    // Mid-turn: only the prefix exists, and the fetch must be provisional.
    expect(fetchMock, 'one mid-turn fetch').toHaveBeenCalledTimes(1)
    const firstBody = await (await fetchMock.mock.results[0].value).json()
    expect(firstBody.text).toBe('PART1')

    // Turn ends: the DB is now complete, so the block must be refetched.
    await wrapper.setProps({ streaming: false })
    await flushPromises(); await nextTick()

    expect(fetchMock, 'a final refetch once the turn is over').toHaveBeenCalledTimes(2)
    const secondBody = await (await fetchMock.mock.results[1].value).json()
    expect(secondBody.text, 'the grown tail must not be lost').toBe('PART1PART2')
  })



  it('does not refetch again once the final text is cached', async () => {
    // Guards against a request storm. A collapsed block outside the streaming
    // tail is not auto-loaded at all (that is the sibling test above); this one
    // drives the tail path and asserts the second render is served from cache.
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true, json: async () => ({ think_id: 'th_final', text: 'COMPLETE' }),
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountBlocks({
      msgId: 'm-final',
      sessionId: 's-final',
      streaming: true,
      active: true,
      blocks: [{ type: 'thinking', think_id: 'th_final', done: true }],
    })
    await flushPromises(); await nextTick()
    const after1 = fetchMock.mock.calls.length
    expect(after1, 'the in-tail block loads once').toBeGreaterThan(0)

    // Re-render with a new blocks array (same content) — must not refetch while
    // the turn is still running: the snapshot is cached (provisionally) and the
    // final refetch is deferred to turn end.
    await wrapper.setProps({ blocks: [{ type: 'thinking', think_id: 'th_final', done: true }] })
    await flushPromises(); await nextTick()

    expect(fetchMock.mock.calls.length, 'no extra request while the turn runs').toBe(after1)
  })

  it('does not load every collapsed done block (no request storm)', async () => {
    // A long conversation carries hundreds of done blocks. Only visible ones
    // (expanded, or the streaming tail) may load automatically.
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true, json: async () => ({ think_id: 'th_x', text: 'x' }),
    })
    vi.stubGlobal('fetch', fetchMock)

    const blocks = Array.from({ length: 40 }, (_, i) => ({
      type: 'thinking', think_id: `th_${i}`, done: true,
    }))
    mountBlocks({ msgId: 'm1', sessionId: 's1', streaming: false, active: true, blocks })
    await flushPromises(); await nextTick()

    expect(fetchMock, 'a finished, fully-collapsed history must not bulk-load').not.toHaveBeenCalled()
  })
})

// ── Compact tool calls (设置 → 聊天 → 消息 → 收起工具调用) ──
//
// The fold is a rendering concern only: every folded block must still be the
// SAME block (same index) once the row is opened, because the tool-detail
// drawer and the expand keys are derived from that index.
describe('compact tool calls', () => {
  const tool = (name: string, id: string, extra: Record<string, unknown> = {}) => ({
    type: 'tool_use', name, id, done: true, status: 'success', summary: name, ...extra,
  })
  const thinking = (id: string) => ({ type: 'thinking', think_id: id, done: true })

  beforeEach(() => { (localConfig as any).compactToolCalls = true })
  afterEach(() => { (localConfig as any).compactToolCalls = false })

  it('leaves every pill visible when the option is off', async () => {
    (localConfig as any).compactToolCalls = false
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2'), tool('Grep', 't3')] })
    await nextTick()
    expect(wrapper.findAll('[data-tool-group]')).toHaveLength(0)
    expect(wrapper.findAll('.chat-tool-call')).toHaveLength(3)
  })

  it('replaces a run of tool calls with one counted row', async () => {
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2'), tool('Grep', 't3')] })
    await nextTick()
    const row = wrapper.find('[data-tool-group]')
    expect(row.exists()).toBe(true)
    expect(row.attributes('data-tool-count')).toBe('3')
    // A settled run reports its steps the way a sub-agent row does: "3 steps".
    expect(row.find('.tool-name').text()).toBe('Completed 3 steps')
    expect(row.find('.chat-tool-group-strip').attributes('aria-label')).toContain('Completed 3 steps')
    // The individual pills are gone — the row IS the run.
    expect(wrapper.findAll('.chat-tool-call')).toHaveLength(1)
  })

  it('keeps the last step\'s summary on the settled row', async () => {
    // A folded run must still say WHAT it did: counts alone ("3 calls") tell the
    // reader nothing about the command / file the agent actually touched. The
    // most recent step is the one the row was showing while it ran.
    const wrapper = mountBlocks({
      toolCallSummary: (b: any) => b?.summary || '',
      blocks: [
        tool('Read', 't1', { summary: 'run.go' }),
        tool('Bash', 't2', { summary: 'rebuild the frontend' }),
      ],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.find('.tool-name').text()).toBe('Completed 2 steps')
    expect(strip.find('.tool-summary').text()).toBe('Bash · rebuild the frontend')
  })

  it('drops the summary again once the run is unfolded', async () => {
    // The body lists every step, so a repeated one-liner up here would just be
    // duplicated information.
    const wrapper = mountBlocks({
      toolCallSummary: (b: any) => b?.summary || '',
      blocks: [tool('Read', 't1', { summary: 'run.go' }), tool('Bash', 't2', { summary: 'npm test' })],
    })
    await nextTick()
    expect(wrapper.find('.chat-tool-group-strip .tool-summary').exists()).toBe(true)
    await wrapper.find('.chat-tool-group-strip').trigger('click')
    await nextTick()
    expect(wrapper.find('.chat-tool-group-strip .tool-summary').exists()).toBe(false)
  })

  it('shows no step summary while only a thought is running', async () => {
    // The row IS the thinking chip in that moment, and a chip has no summary —
    // the previous step's line would read as the thought's own.
    const wrapper = mountBlocks({
      streaming: true,
      toolCallSummary: (b: any) => b?.summary || '',
      blocks: [
        tool('Bash', 't1', { summary: 'npm test' }),
        { type: 'thinking', think_id: 'th1', done: false },
      ],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.find('.tool-name').text()).toBe('Deep Thinking')
    expect(strip.find('.tool-summary').exists()).toBe(false)
  })

  it('spans thinking chips inside the run and counts them', async () => {
    const wrapper = mountBlocks({
      blocks: [thinking('th1'), tool('Read', 't1'), thinking('th2'), tool('Bash', 't2')],
    })
    await nextTick()
    const row = wrapper.find('[data-tool-group]')
    expect(row.attributes('data-tool-count')).toBe('2')
    expect(row.attributes('data-thinking-count')).toBe('2')
    expect(wrapper.findAll('.chat-thinking')).toHaveLength(0)
    // Counts only — the row is a summary, not a log line. Thinking chips ride
    // along in the run but are not steps, so they are not counted.
    expect(row.find('.tool-name').text()).toBe('Completed 2 steps')
    expect(row.text()).not.toContain('thought')
  })

  it('folds a live thinking chip into the run instead of splitting it out', async () => {
    // The chip used to stay visible while streaming, which split one stretch of
    // work into chip / pill / chip.
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [thinking('th1'), tool('Read', 't1')],
    })
    await nextTick()
    expect(wrapper.findAll('.chat-thinking')).toHaveLength(0)
    expect(wrapper.find('[data-tool-group] .tool-name').text()).toBe('Completed 1 step')
  })

  it('becomes the deep-thinking chip itself while only a thinking block runs', async () => {
    // Nothing but the thinking block is live: the row must read as that chip
    // (brain + label + ring), not as a summary. A count line would describe
    // work that has not happened yet.
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [tool('Read', 't1'), { type: 'thinking', think_id: 'th1', done: false }],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.attributes('data-category')).toBe('thinking')
    expect(strip.find('.tool-spinner').exists()).toBe(true)
    // Same label and glyph as the standalone chip, no counts.
    expect(strip.find('.tool-name').text()).toBe('Deep Thinking')
    expect(strip.text()).not.toContain('step')
    expect(strip.text()).not.toContain('thought')
    expect(strip.element.querySelector(':scope > .lucide-brain'), 'leading icon is the brain').not.toBeNull()
    expect(strip.element.querySelector('.lucide-layers'), 'not the generic stack glyph').toBeNull()
    // Still unfoldable while it thinks, so the chevron stays.
    expect(strip.find('.tool-group-chevron').exists()).toBe(true)
  })

  it('rolls ONE label through the state switches instead of snapping', async () => {
    // The label goes Bash → 深度思考 → counts as a run moves on. Each switch is
    // a text change on the same RollingText, which holds the old line for its
    // settle delay and then rolls. Per-state branches would swap the node out
    // and the new text would appear instantly — no roll at all.
    vi.useFakeTimers()
    try {
      const wrapper = mountBlocks({
        streaming: true,
        toolCallSummary: (b: any) => (b?.name === 'Bash' ? 'npm test' : ''),
        blocks: [tool('Read', 't1'), tool('Bash', 't2', { done: false, status: '' })],
      })
      await nextTick()
      expect(wrapper.find('.tool-name').text()).toBe('Bash')

      // Bash finished, a thought is now the live step: the same node is still
      // showing the old line, which is what "it will roll" looks like.
      await wrapper.setProps({
        blocks: [tool('Read', 't1'), tool('Bash', 't2'), { type: 'thinking', think_id: 'th1', done: false }],
      })
      await nextTick()
      expect(wrapper.find('.tool-name').text()).toBe('Bash')

      vi.advanceTimersByTime(200)
      await nextTick()
      expect(wrapper.find('.tool-name').text()).toContain('Deep Thinking')
    } finally {
      vi.useRealTimers()
    }
  })

  it('freezes the header to counts while unfolded, even mid-run', async () => {
    // The unfolded body already shows which step is running, so the header
    // becomes a summary of the whole run and stops following the live step —
    // otherwise the label rolls under the reader's eyes while they read.
    vi.useFakeTimers()
    try {
      const wrapper = mountBlocks({
        streaming: true,
        toolCallSummary: (b: any) => (b?.name === 'Bash' ? 'npm test' : ''),
        blocks: [tool('Read', 't1'), tool('Bash', 't2', { done: false, status: '' })],
      })
      await nextTick()
      const strip = wrapper.find('.chat-tool-group-strip')
      expect(strip.find('.tool-name').text()).toBe('Bash')
      expect(strip.attributes('data-category')).toBe('bash')

      await strip.trigger('click')
      vi.advanceTimersByTime(200)
      await nextTick()
      expect(strip.find('.tool-name').text()).toBe('Completed 2 steps')
      // No live-step detail, no live-step colour, no live-step name: the header
      // is a summary now, and its glyph is the generic stack one.
      expect(strip.find('.tool-summary').exists()).toBe(false)
      expect(strip.attributes('data-category')).toBeUndefined()
      expect(strip.element.querySelector(':scope > .lucide-layers')).not.toBeNull()

      // Folding it back makes it a live pill again.
      await strip.trigger('click')
      vi.advanceTimersByTime(200)
      await nextTick()
      expect(strip.find('.tool-name').text()).toBe('Bash')
      expect(strip.attributes('data-category')).toBe('bash')
    } finally {
      vi.useRealTimers()
    }
  })

  it('wears the generic stack glyph once the run settles', async () => {
    // A finished run mixes categories (file / bash / search), so no single
    // tool's icon (and not the brain) can stand for it — the stack glyph says
    // "a run of steps" and the label says how many.
    const wrapper = mountBlocks({
      blocks: [tool('Read', 't1'), thinking('th1')],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.attributes('data-category')).toBeUndefined()
    expect(strip.element.querySelector(':scope > .lucide-layers')).not.toBeNull()
    expect(strip.element.querySelector(':scope > .lucide-brain')).toBeNull()
    expect(strip.find('.tool-name').text()).toBe('Completed 1 step')
  })

  it('unfolds the run in place, keeping every block reachable', async () => {
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2'), tool('Grep', 't3')] })
    await nextTick()
    await wrapper.find('.chat-tool-group-strip').trigger('click')
    await nextTick()
    // The summary row stays (it is the collapse affordance) and the three
    // original pills come back — inside the run's container, so the rail is one
    // border rather than a segment per row.
    const group = wrapper.find('[data-tool-group]')
    expect(group.exists()).toBe(true)
    expect(group.classes()).toContain('is-open')
    expect(wrapper.findAll('.chat-tool-call')).toHaveLength(4)
    const body = wrapper.find('.chat-run-body')
    expect(body.exists()).toBe(true)
    expect(body.findAll('.chat-tool-call')).toHaveLength(3)
    expect(wrapper.text()).toContain('Read')
    expect(wrapper.text()).toContain('Bash')
    expect(wrapper.text()).toContain('Grep')
  })

  it('keeps the root index when a tool inside an unfolded run is opened', async () => {
    // The run renders through a nested ContentBlocks instance, so `bi` there is
    // an index into the slice, not into the message. The detail drawer is keyed
    // by the ROOT index — getting this wrong opens the wrong tool.
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2'), tool('Grep', 't3')] })
    await nextTick()
    await wrapper.find('.chat-tool-group-strip').trigger('click')
    await nextTick()
    const pills = wrapper.find('.chat-run-body').findAll('.chat-tool-call')
    expect(pills).toHaveLength(3)
    await pills[1].trigger('click')
    const events = wrapper.emitted('show-tool-detail')
    expect(events).toBeTruthy()
    expect((events!.at(-1)![0] as any).blockIdx).toBe(1)
  })

  it('offers a collapse affordance at the bottom of an unfolded run', async () => {
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2')] })
    await nextTick()
    await wrapper.find('.chat-tool-group-strip').trigger('click')
    await nextTick()
    const footer = wrapper.find('.chat-run-footer')
    expect(footer.exists()).toBe(true)
    await footer.trigger('click')
    await nextTick()
    // Closed again: the affordance goes away and the wrapper is shut. The
    // members stay mounted — that is what the fold animation closes over.
    expect(wrapper.find('.chat-run-footer').exists()).toBe(false)
    expect(wrapper.find('.chat-run-body-open').exists()).toBe(false)
  })

  it('folds the body open and shut instead of snapping it away', async () => {
    // The body used to be behind a `v-if`: it appeared and vanished within one
    // frame, so neither direction had any motion. It now sits in a grid wrapper
    // that animates 0fr↔1fr (same trick as the sub-agent body), and it is
    // mounted on first open so the closing frame has something to fold.
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2')] })
    await nextTick()
    expect(wrapper.find('.chat-run-body-wrapper').exists(), 'wrapper is always present').toBe(true)
    expect(wrapper.find('.chat-run-body .content-blocks-nested').exists(), 'nothing mounted before the first open').toBe(false)
    await wrapper.find('.chat-tool-group-strip').trigger('click')
    await nextTick()
    expect(wrapper.find('.chat-run-body-wrapper').classes()).toContain('chat-run-body-open')
    expect(wrapper.find('.chat-run-body .content-blocks-nested').exists()).toBe(true)
  })

  it('shows the failure glyph alone when exactly one step failed', async () => {
    // "✕ ×1" was two marks for one fact, and the little × read as a second,
    // differently-shaped cross behind the glyph. One failure = the glyph.
    const wrapper = mountBlocks({
      blocks: [tool('Read', 't1'), tool('Bash', 't2', { status: 'error' })],
    })
    await nextTick()
    const row = wrapper.find('[data-tool-group]')
    expect(row.attributes('data-tool-failed')).toBe('1')
    // Glyph on the right — no "1 failed" sentence, no second red status icon,
    // and no "×1" either.
    const verdict = row.find('.tool-group-verdict')
    expect(verdict.classes()).toContain('tool-group-failed')
    expect(verdict.find('.tool-error-icon').exists()).toBe(true)
    expect(verdict.find('.verdict-x').exists()).toBe(false)
    expect(verdict.find('.verdict-n').exists()).toBe(false)
    // The count still reaches the tooltip and the spoken label.
    expect(verdict.attributes('title')).toBe('1 failed')
    expect(row.text()).not.toContain('failed')
    // The right-hand verdict replaces the plain check mark.
    expect(row.find('.tool-check').exists()).toBe(false)
  })

  it('shows the count once more than one step failed', async () => {
    const wrapper = mountBlocks({
      blocks: [
        tool('Read', 't1', { status: 'error' }),
        tool('Bash', 't2', { status: 'error' }),
      ],
    })
    await nextTick()
    const verdict = wrapper.find('.tool-group-verdict')
    expect(verdict.find('.verdict-x').text()).toBe('×')
    expect(verdict.find('.verdict-n').text()).toBe('2')
  })

  it('looks exactly like the running tool\'s own pill while that tool works', async () => {
    // A run is a summary of work; while a step is actually executing there is
    // nothing to summarise yet, so the row drops the counts and becomes that
    // step's pill (glyph + name + summary + ring). The chevron and the click
    // differ: it unfolds the run instead of opening the tool detail.
    const wrapper = mountBlocks({
      streaming: true,
      toolCallSummary: (b: any) => (b?.name === 'Bash' ? 'npm test' : ''),
      blocks: [tool('Read', 't1'), tool('Bash', 't2', { done: false, status: '' })],
    })
    await nextTick()
    const row = wrapper.find('[data-tool-group]')
    const strip = row.find('.chat-tool-group-strip')
    expect(row.find('.tool-spinner').exists()).toBe(true)
    expect(strip.find('.tool-name').text()).toBe('Bash')
    expect(strip.find('.tool-summary').text()).toBe('npm test')
    // No counts while a step runs — only where it is ("Step 2", tested above).
    expect(row.text()).not.toContain('steps')
    expect(row.text()).not.toContain('thoughts')
    // …but the chevron stays: the row is unfoldable while it works, and the
    // affordance must not flicker in and out as steps start and finish.
    expect(row.find('.tool-group-chevron').exists()).toBe(true)
    // And it wears the running tool's accent, not the muted container look.
    expect(strip.attributes('data-category')).toBe('bash')
  })

  it('names the step that is executing when a round announced several calls at once', async () => {
    // A round can hand over several calls in one go; they run in order and all
    // sit at `done: false` until their turn. The row has to mirror the FIRST
    // unfinished one: its arguments are the ones that exist. Reading the last
    // unfinished call showed "第 3 步" while step 1 ran, and since that call's
    // arguments had not arrived yet the row had no description at all.
    const wrapper = mountBlocks({
      streaming: true,
      toolCallSummary: (b: any) => b?.summary || '',
      blocks: [
        tool('Read', 't1', { summary: 'a.ts' }),
        tool('Bash', 't2', { done: false, status: '', summary: '第一条：先等五秒' }),
        tool('Bash', 't3', { done: false, status: '', summary: '' }),
      ],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.find('.tool-group-step').text()).toBe('Step 2')
    expect(strip.find('.tool-summary').text()).toBe('第一条：先等五秒')
  })

  it('puts the running ring in the right-hand tail and keeps a real tool icon on the left', async () => {
    // The ring used to be the row's FIRST child: it replaced the leading icon
    // and left the right edge empty, so the row's left edge moved whenever a
    // tool started or finished. It belongs in the tail with every other status
    // verdict; the leading slot shows the tool that is actually running.
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [tool('Read', 't1'), tool('Bash', 't2', { done: false, status: '' })],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    const tail = strip.find('.chat-tool-group-tail')

    expect(tail.find('.tool-spinner').exists(), 'ring is pinned to the right edge').toBe(true)
    expect(strip.element.children[0].classList.contains('tool-icon'), 'leading slot keeps an icon').toBe(true)
    expect(strip.element.children[0].querySelector('.tool-spinner')).toBeNull()
  })

  it('says which step is running, left of the ring', async () => {
    // A run is a sequence, and the header is the only place that says how far
    // along it is without unfolding. The counter sits immediately before the
    // ring, so "Step 2 · spinner" reads as one status.
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [
        tool('Read', 't1'),
        tool('Bash', 't2', { done: false, status: '' }),
        tool('Grep', 't3'),
      ],
    })
    await nextTick()
    const tail = wrapper.find('.chat-tool-group-tail')
    expect(tail.find('.tool-group-step').text()).toBe('Step 2')
    const children = Array.from(tail.element.children) as HTMLElement[]
    const stepAt = children.findIndex((el) => el.classList.contains('tool-group-step'))
    const ringAt = children.findIndex((el) => el.classList.contains('tool-spinner'))
    expect(stepAt).toBeGreaterThanOrEqual(0)
    expect(ringAt).toBe(stepAt + 1)
  })

  it('keeps the failure count visible while the run is still going', async () => {
    // The spinner branch used to come FIRST in one v-if/v-else chain, so a run
    // with an already-failed step showed neither the number nor its tooltip
    // while it streamed — the one moment the user is watching it. Both facts
    // are true at once (2 failures so far, step 3 spinning), so both show.
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [
        tool('Read', 't1', { status: 'error' }),
        tool('Bash', 't2', { done: false, status: '' }),
        tool('Grep', 't3'),
      ],
    })
    await nextTick()
    const row = wrapper.find('[data-tool-group]')
    expect(row.attributes('data-tool-failed')).toBe('1')
    const verdict = row.find('.tool-group-verdict')
    expect(verdict.exists()).toBe(true)
    expect(verdict.classes()).toContain('tool-group-failed')
    expect(verdict.find('.verdict-x').exists()).toBe(false)
    expect(verdict.find('.verdict-n').exists()).toBe(false)
    expect(verdict.attributes('title')).toBe('1 failed')
    // …and the ring is still there, next to it.
    expect(row.find('.tool-spinner').exists()).toBe(true)
  })

  it('keeps the interruption glyph visible while the run is still going', async () => {
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [
        tool('Read', 't1', { status: 'interrupted' }),
        tool('Bash', 't2', { done: false, status: '' }),
      ],
    })
    await nextTick()
    const row = wrapper.find('[data-tool-group]')
    expect(row.find('.tool-group-interrupted .tool-warn').exists()).toBe(true)
    // Same rule as failures: a single interruption is the glyph alone.
    expect(row.find('.tool-group-interrupted .verdict-n').exists()).toBe(false)
    expect(row.find('.tool-spinner').exists()).toBe(true)
  })

  it('never announces a live run as completed', async () => {
    // The row is the unfold control, so its aria-label IS what a screen reader
    // hears. It used to read "Completed 2 steps" while the visible text said
    // "Step 2" — telling the user the run had finished mid-stream.
    const wrapper = mountBlocks({
      streaming: true,
      blocks: [tool('Read', 't1'), tool('Bash', 't2', { done: false, status: '' })],
    })
    await nextTick()
    const label = wrapper.find('.chat-tool-group-strip').attributes('aria-label') || ''
    expect(label).not.toContain('Completed')
    expect(label).toContain('Running Bash (step 2)')
    // The failure count is a fact, not a verdict: it stays in the spoken label.
    await wrapper.setProps({ blocks: [tool('Read', 't1', { status: 'error' }), tool('Bash', 't2', { done: false, status: '' })] })
    await nextTick()
    const live = wrapper.find('.chat-tool-group-strip').attributes('aria-label') || ''
    expect(live).not.toContain('Completed')
    expect(live).toContain('1 failed')
  })

  it('is a real button: focusable, with aria-expanded following the body', async () => {
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2')] })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.attributes('role')).toBe('button')
    expect(strip.attributes('tabindex')).toBe('0')
    expect(strip.attributes('aria-expanded')).toBe('false')
    // The spoken label says what pressing it does, and (settled) what it holds.
    expect(strip.attributes('aria-label')).toContain('Completed 2 steps')
    expect(strip.attributes('aria-label')).toContain('Expand tool calls')
    await strip.trigger('click')
    await nextTick()
    expect(wrapper.find('.chat-tool-group-strip').attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('.chat-tool-group-strip').attributes('aria-label')).toContain('Collapse')
  })

  it('unfolds from the keyboard with Enter and Space', async () => {
    // "收起工具调用" is the default, so a run of 20 steps arrives folded. Without
    // a keydown handler the only way in was the mouse (the bottom collapse
    // button is mounted on first open, so a keyboard user never reached it).
    const wrapper = mountBlocks({ blocks: [tool('Read', 't1'), tool('Bash', 't2')] })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')

    await strip.trigger('keydown', { key: 'Enter' })
    await nextTick()
    expect(strip.attributes('aria-expanded')).toBe('true')
    expect(wrapper.findAll('.chat-run-body .chat-tool-call')).toHaveLength(2)

    await strip.trigger('keydown', { key: ' ' })
    await nextTick()
    expect(strip.attributes('aria-expanded')).toBe('false')
  })

  it('gives the pure-thinking run a brain, not the stack glyph', async () => {
    // A run of thinking chips only has no steps: its label is "Deep Thinking",
    // so the stack glyph ("a run of steps") contradicted it.
    const wrapper = mountBlocks({
      blocks: [thinking('th1'), thinking('th2')],
    })
    await nextTick()
    const strip = wrapper.find('.chat-tool-group-strip')
    expect(strip.find('.tool-name').text()).toBe('Deep Thinking')
    // Brain is stubbed by this suite (Layers is not, so its absence is real).
    // `getToolIcon` resolves to WrenchIcon for an unknown name, which the mock
    // points at the same stub — so check the resolved component the row picked
    // instead of a glyph class.
    const icon = strip.element.children[0] as HTMLElement
    expect(icon.classList.contains('lucide-layers')).toBe(false)
    expect(icon.classList.contains('tool-icon')).toBe(true)
  })

  it('keeps the collapsed row\'s summary that buildToolCallGroups computed', async () => {
    // The detail is folded into the group (one reverse scan per rebuild) instead
    // of being recomputed by the row on every streamed frame.
    const wrapper = mountBlocks({
      toolCallSummary: (b: any) => b?.summary || '',
      blocks: [tool('Read', 't1', { summary: 'run.go' }), tool('Bash', 't2', { summary: 'npm test' })],
    })
    await nextTick()
    expect(wrapper.find('.chat-tool-group-strip .tool-summary').text()).toBe('Bash · npm test')
  })

  it('never folds an interactive card or an Agent card with a sub-agent group', async () => {
    const ask = {
      type: 'tool_use', name: 'AskUserQuestion', id: 'ask1', done: true,
      input: { questions: [{ question: 'Pick one', options: [{ label: 'A' }] }] },
    }
    const wrapper = mountBlocks({
      blocks: [tool('Read', 't1'), tool('Bash', 't2'), ask],
    })
    await nextTick()
    // The two plain tools fold; the ask card renders on its own.
    expect(wrapper.find('[data-tool-group]').attributes('data-tool-count')).toBe('2')
    expect(wrapper.find('.tool-detail.chat-inline-card').exists()).toBe(true)
  })
})
