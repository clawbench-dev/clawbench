import { describe, it, expect, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import TaskExecDetail from '../TaskExecDetail.vue'

/**
 * A run that is still going but has not produced anything visible yet shows a
 * skeleton placeholder, not a lone centred sentence.
 *
 * A single line of text said "waiting" but nothing about what was coming, and
 * the page collapsed to one glyph in the middle of the panel. The placeholder
 * previews the shape of the reply and keeps the layout in place, while the same
 * sentence survives as its announced label (the blocks are aria-hidden, so that
 * label is all a screen reader gets).
 *
 * The condition is NOT "is there a message". A running run always gets one — an
 * empty synthetic message, deliberately, so the live indicator can draw — and a
 * row can carry blocks that render as nothing (`{type:'text'}` with no text).
 * The tests below pin the distinction from both sides, plus the two states that
 * must never shimmer: a finished run with no text is a real "no output", and a
 * cancelled run is a deliberate outcome — an animation there would promise
 * content that is never arriving.
 */

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

vi.mock('@/i18n', () => ({
  default: { global: { t: (key: string) => key, locale: { value: 'en' } } },
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({
    name,
    props: { size: Number },
    template: `<svg :data-icon="'${name}'" />`,
  })
  return {
    MessageSquare: stub('MessageSquare'),
    Square: stub('Square'),
    Zap: stub('Zap'),
    ExternalLink: stub('ExternalLink'),
    ChevronDown: stub('ChevronDown'),
  }
})

vi.mock('@/composables/useTaskTab.ts', () => ({
  useTaskTab: () => ({ refreshExecDetail: vi.fn() }),
}))
vi.mock('@/composables/useSessionIdentity.ts', () => ({
  useSessionIdentity: () => ({ continueFromExecution: vi.fn() }),
}))
vi.mock('@/composables/useFilePathAnnotation.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFilePathAnnotation.ts')>()
  return {
    ...actual,
    useFilePathAnnotation: () => ({ openFilePath: vi.fn(), verifyFilePaths: vi.fn(), readLineTargetFromEl: () => ({}) }),
  }
})
vi.mock('@/composables/useCodeLinkPreview.ts', () => ({
  useCodeLinkPreview: () => ({ enabled: { value: false }, close: vi.fn() }),
  handleVerifiedFilePathClick: () => false,
}))
vi.mock('@/composables/useLocalhostAnnotation.ts', () => ({
  useLocalhostUrlClickHandler: () => ({ handleLocalhostUrlClick: () => false }),
}))
vi.mock('@/composables/useCodeBlockHeader.ts', () => ({
  handleCodeBlockClick: () => false,
  handleTableBlockClick: () => false,
}))
vi.mock('@/composables/useTableRowExpand.ts', () => ({
  useTableRowExpand: () => ({
    tableRowModal: {},
    closeTableRowModal: vi.fn(),
    tableRowPrev: vi.fn(),
    tableRowNext: vi.fn(),
    handleTableRowClick: () => false,
    onTableMouseDown: vi.fn(),
    onTableTouchStart: vi.fn(),
  }),
}))
vi.mock('@/composables/useAutoSpeech.ts', () => ({ useAutoSpeech: () => ({}) }))
vi.mock('@/composables/useToolDetailDrawer.ts', () => ({
  useToolDetailDrawer: () => ({
    drawer: { effectiveOpen: { value: false } },
    isOpen: { value: false },
    toolDetailOverlay: {},
    toolDetailData: { value: {} },
    activeToolOverlay: { value: null },
    handleShowToolDetail: vi.fn(),
    handleOverlayRetryClick: vi.fn(),
    handleFileOpenInOverlay: vi.fn(),
    fetchToolCallDetail: vi.fn(),
    closeOverlay: vi.fn(),
  }),
}))
vi.mock('@/composables/useTaskExecStream.ts', () => ({
  useTaskExecStream: () => ({
    isStreaming: { value: false },
    streamingMsg: { value: null },
    startPreview: vi.fn(),
    stopPreview: vi.fn(),
  }),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ getAgentBackend: () => 'acp', getAgentName: () => 'agent' }),
}))
vi.mock('@/stores/app.ts', () => ({
  store: { state: {}, loadGitBranch: vi.fn() },
}))
vi.mock('@/utils/taskExecUtils.ts', () => ({ terminateExecution: vi.fn() }))
vi.mock('@/utils/renderToolDetail.ts', () => ({ formatToolOutput: vi.fn() }))

vi.mock('@/composables/useChatRender.ts', async () => {
  const { parseAssistantContent } = await import('@/utils/chatBlocks.ts')
  return {
    useChatRender: () => ({
      renderTextBlock: vi.fn(),
      toolCallSummary: vi.fn(),
      formatToolInput: vi.fn(),
      humanizeCron: vi.fn(),
      repeatLabel: vi.fn(),
      truncate: vi.fn(),
      hasImagesInContent: () => false,
      parseAssistantContent,
      formatDetailTime: vi.fn(),
    }),
  }
})

vi.mock('@/components/task/TaskBreadcrumb.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/common/RefreshButton.vue', () => ({ default: { template: '<button />' } }))
vi.mock('@/components/chat/ChatMessageItem.vue', () => ({
  default: { name: 'ChatMessageItem', props: { msg: Object }, template: '<div class="msg-stub" />' },
}))
vi.mock('@/components/chat/ToolDetailDrawer.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/chat/ChatMetadataModal.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/common/SummaryToggle.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/common/TableRowModal.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/file/CodeLinkPreview.vue', () => ({ default: { template: '<div />' } }))

async function mountWith(exec: Record<string, unknown>) {
  const wrapper = mount(TaskExecDetail, { props: { execDetail: exec, taskId: 2 } })
  await flushPromises()
  return wrapper
}

/** A run row with no reply attached — this is the state the skeleton fills. */
const emptyRun = (status: string) => ({
  id: 90,
  status,
  createdAt: '2026-11-20T09:00:00Z',
  sessionId: 's-90',
  content: '',
})

/** A running run whose reply has an empty block list. */
const emptyReply = () => ({
  id: 91,
  status: 'running',
  createdAt: '2026-11-20T09:00:00Z',
  sessionId: 's-91',
  messageId: 901,
  content: JSON.stringify({ blocks: [] }),
})

describe('TaskExecDetail loading skeleton', () => {
  it('shows a skeleton for a running run with an empty reply', async () => {
    const wrapper = await mountWith(emptyReply())

    expect(wrapper.find('.panel-skeleton').exists()).toBe(true)
    // The placeholder message the component builds for a live run is still
    // rendered underneath — it carries the live indicator — but it is empty.
    expect(wrapper.find('.exec-detail-empty').exists()).toBe(false)
  })

  it('keeps the connecting wording as the announced label of the skeleton', async () => {
    const wrapper = await mountWith(emptyReply())

    const label = wrapper.find('.panel-skeleton-sr')
    expect(label.exists()).toBe(true)
    expect(label.text()).toBe('task.exec.startingPreview')
    expect(label.attributes('role')).toBe('status')
  })

  it('keeps the skeleton while the only block is an empty text block', async () => {
    // Go's `ContentBlock.Text` is `omitempty`, so a text block that has not been
    // filled in yet round-trips as `{type:'text'}` with no text at all. That
    // renders as nothing — the skeleton must stay until real characters arrive.
    const wrapper = await mountWith({
      ...emptyReply(),
      content: JSON.stringify({ blocks: [{ type: 'text' }] }),
    })

    expect(wrapper.find('.panel-skeleton').exists()).toBe(true)
  })

  it('drops the skeleton once the first text arrives', async () => {
    const wrapper = await mountWith({
      ...emptyReply(),
      content: JSON.stringify({ blocks: [{ type: 'text', text: 'first token' }] }),
    })

    expect(wrapper.find('.panel-skeleton').exists()).toBe(false)
    expect(wrapper.find('.msg-stub').exists()).toBe(true)
  })

  it('drops the skeleton for a tool call with no text around it', async () => {
    // A run that opens with a tool call is producing output the user can see.
    const wrapper = await mountWith({
      ...emptyReply(),
      content: JSON.stringify({ blocks: [{ type: 'tool_use', name: 'Bash', input: { command: 'ls' }, done: false }] }),
    })

    expect(wrapper.find('.panel-skeleton').exists()).toBe(false)
  })

  it('swaps the skeleton for the reply when the first block arrives', async () => {
    const wrapper = await mountWith(emptyReply())
    expect(wrapper.find('.panel-skeleton').exists()).toBe(true)

    await wrapper.setProps({
      execDetail: {
        ...emptyReply(),
        content: JSON.stringify({ blocks: [{ type: 'text', text: 'hello' }] }),
      },
    })

    expect(wrapper.find('.panel-skeleton').exists()).toBe(false)
  })

  it('does not shimmer for a finished run that produced no text', async () => {
    // Nothing is arriving — promising content with an animation would be a lie.
    const wrapper = await mountWith(emptyRun('completed'))

    expect(wrapper.find('.panel-skeleton').exists()).toBe(false)
    expect(wrapper.find('.exec-detail-empty').text()).toBe('task.exec.noTextOutput')
  })

  it('does not show "no text output" under a finished run that has a reply', async () => {
    // The empty state must be the MESSAGE CARD's fallback, not the notices'.
    // Chained off the cancelled/skipped notices instead, its condition ("not
    // cancelled, not skipped, not running") held for every completed run, so
    // the reply rendered with "无文本输出" printed underneath it.
    const wrapper = await mountWith({
      ...emptyRun('completed'),
      messageId: 902,
      content: JSON.stringify({ blocks: [{ type: 'text', text: '有内容的回复' }] }),
    })

    expect(wrapper.find('.msg-stub').exists()).toBe(true)
    expect(wrapper.find('.exec-detail-empty').exists()).toBe(false)
  })

  it('never shimmers for a cancelled run, even when its reply is empty', async () => {
    const wrapper = await mountWith(emptyRun('cancelled'))

    expect(wrapper.find('.panel-skeleton').exists()).toBe(false)
    expect(wrapper.find('.exec-cancelled-notice').exists()).toBe(true)
  })
})
