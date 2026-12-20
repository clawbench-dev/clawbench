import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'

// ── Mocks ──
//
// This file exists to pin ONE behavior: the public share page must not fire the
// auth-protected /api/tasks request. The share page renders through the same
// chat pipeline as the app, so a shared conversation containing a task card
// used to make the render pipeline call fetchBatchTaskData → apiGet('/api/tasks')
// with no cookie: a 401 per card, and the card sat as a permanent loading
// skeleton. useChatRender had no isShareMode guard even though the file-path /
// commit / worktree checks all have one.
//
// The trigger is the scheduled-task CARD block now (the id used to be scraped
// out of the block text by a tag regex); the guard itself is unchanged.

const fetchBatchData = vi.fn()
vi.mock('@/utils/taskBlockStore', () => ({
  createTaskBlockStore: () => ({ blocks: {}, fetchBatchData }),
}))

vi.mock('@/composables/useMarkdownRenderer', () => ({
  renderMarkdown: vi.fn(({ text }: { text: string }) => ({
    html: `<p>${text}</p>`,
    detectedPaths: [],
    detectedSHAs: [],
  })),
  renderMarkdownHtml: vi.fn((text: string) => `<p>${text}</p>`),
  renderMermaidInElement: vi.fn(() => Promise.resolve()),
}))

vi.mock('@/composables/useFilePathAnnotation', () => ({
  registerWorktreeCacheClearter: () => {},
  useFilePathAnnotation: () => ({ verifyFilePaths: vi.fn() }),
}))
vi.mock('@/composables/useCommitHashAnnotation', () => ({
  useCommitHashAnnotation: () => ({ verifyCommitHashes: vi.fn() }),
}))
vi.mock('@/composables/useThinkingContent', () => ({ clearThinkingCache: vi.fn() }))
vi.mock('@/stores/app', () => ({ store: { state: { tasks: [] } } }))
vi.mock('@/utils/api', () => ({ apiGet: vi.fn() }))
vi.mock('@/utils/renderToolDetail', () => ({ formatToolInput: vi.fn() }))
vi.mock('@/utils/streamPerf', () => ({
  detectAskQuestion: vi.fn(() => ({ found: false, matches: [], items: [], reasons: [] })),
  stripAskQuestionTag: vi.fn((t: string) => t),
  taskChanged: vi.fn(() => false),
  StaticBlockCache: class {
    deferredCount = 0
    setUpgradeFn() {}
    clear() {}
    set() {}
    isDeferred() { return false }
    markUpgraded() {}
    scheduleUpgrade() {}
  },
}))

// The guard under test. A mutable flag so each test can flip share mode.
let shareMode = false
vi.mock('@/share/shareMode', () => ({
  isShareMode: () => shareMode,
  shareApiUrl: (p: string) => `/api/share/tok/${p}`,
}))

import { useChatRender } from '@/composables/useChatRender'

function createRender() {
  return useChatRender({
    messages: { value: [] },
    theme: ref('dark'),
    currentSessionId: ref('test-session'),
  })
}

/** One settled assistant message holding a scheduled-task card block. */
const messagesWithTaskCard = () => [
  {
    id: 7,
    role: 'assistant',
    blocks: [
      { type: 'card', id: 'card-1', name: 'scheduled-task', input: { id: 7 }, text: '已创建定时任务 #7' },
    ],
  },
]

describe('useChatRender — share mode must not fetch task data', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    shareMode = false
  })

  it('fetches task data normally outside share mode', async () => {
    const render = createRender()
    render.extractScheduledTasks(messagesWithTaskCard())
    await Promise.resolve()

    expect(fetchBatchData).toHaveBeenCalledTimes(1)
    expect(fetchBatchData).toHaveBeenCalledWith([{ key: '7-0-0', taskId: 7 }])
  })

  it('does NOT fetch task data on the public share page', async () => {
    shareMode = true
    const render = createRender()
    render.extractScheduledTasks(messagesWithTaskCard())
    await Promise.resolve()

    expect(fetchBatchData).not.toHaveBeenCalled()
  })

  it('renders the text block normally on the share page (no task data needed)', () => {
    shareMode = true
    const render = createRender()
    const html = render.renderTextBlock('see the task card', 'm1', 0)

    expect(html).toBeTruthy()
  })
})
