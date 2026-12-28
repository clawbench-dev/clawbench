import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
// vue-i18n tries to install its devtools plugin in dev builds; the rejection is
// unrelated to these assertions and leaks into the NEXT test file in the same
// worker (vitest then reports a file-level failure with zero failing tests).
// This suite does not use <i18n-t>, so skipping the full install is safe.
;(globalThis as { __VUE_I18N_FULL_INSTALL__?: boolean }).__VUE_I18N_FULL_INSTALL__ = false
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import ChatMessageItem from '@/components/chat/ChatMessageItem.vue'

// Mocks for composables and stores used by ChatMessageItem
vi.mock('@/composables/useMarkdownRenderer.ts', () => ({
  renderMarkdownHtml: (text: string) => `<p>${text}</p>`,
}))

vi.mock('@/composables/useDoubleClickCopy', () => ({
  useDoubleClickCopy: () => ({ handleDblClick: vi.fn() }),
}))

vi.mock('@/composables/useFilePathAnnotation', () => ({
  registerWorktreeCacheClearter: () => {},
  useFilePathAnnotation: () => ({ openFilePath: vi.fn() }),
  openFilePath: vi.fn(),
}))

vi.mock('@/composables/useLocalhostAnnotation', () => ({
  useLocalhostUrlClickHandler: () => ({ handleLocalhostUrlClick: vi.fn() }),
}))

vi.mock('@/composables/useAutoSpeech', () => ({
  extractSpeakableText: (blocks: any[]) => {
    if (!blocks || blocks.length === 0) return ''
    const parts: string[] = []
    for (const b of blocks) {
      if (b.type === 'text' && b.text?.trim()) parts.push(b.text.trim())
    }
    return parts.join('\n')
  },
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: vi.fn() }),
}))

vi.mock('@/utils/chatStreamUtils', () => ({
  extractFileChanges: (blocks: any[]) => {
    const created = new Map<string, { path: string; toolIds: string[] }>()
    const modified = new Map<string, { path: string; toolIds: string[] }>()
    const push = (map: Map<string, any>, filePath: string, id?: string) => {
      let fc = map.get(filePath)
      if (!fc) { fc = { path: filePath, toolIds: [] }; map.set(filePath, fc) }
      if (id && !fc.toolIds.includes(id)) fc.toolIds.push(id)
    }
    for (const block of blocks || []) {
      if (block.type !== 'tool_use' || !block.done) continue
      const filePath = block.file_path || block.input?.file_path
      if (!filePath) continue
      if (block.name === 'Write') push(created, filePath, block.id)
      else if (block.name === 'Edit') push(modified, filePath, block.id)
    }
    return { created: [...created.values()], modified: [...modified.values()] }
  },
}))

vi.mock('@/utils/format', () => ({
  formatDuration: (ms: number) => `${ms}ms`,
  // Mirror the real formatRelativeTime contract: '' for missing dates and for
  // Go zero-value timestamps (year 0001), otherwise a relative label.
  formatRelativeTime: (date: string) =>
    !date || date.startsWith('0001-01-01') ? '' : '3 min ago',
}))

vi.mock('@/utils/clipboard', () => ({
  copyText: vi.fn((_text: string, cb?: () => void) => cb?.()),
}))

// 截图入口：只断言它被调到了这条消息的根元素上；像素/剪贴板由各自的测试覆盖。
const { copyElementAsImage } = vi.hoisted(() => ({ copyElementAsImage: vi.fn() }))
vi.mock('@/utils/blockImageCopy', () => ({
  copyElementAsImage,
}))

vi.mock('@/stores/app', () => ({
  store: { state: { projectRoot: '/home/user/project' } },
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  localConfig: {},
}))

const { drawerMocks } = vi.hoisted(() => ({
  drawerMocks: [] as Array<{ effectiveOpen: { value: boolean }; isOpen: { value: boolean }; open: ReturnType<typeof vi.fn>; close: ReturnType<typeof vi.fn>; toggle: ReturnType<typeof vi.fn> }>,
}))
vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => {
    const inst = { effectiveOpen: { value: false }, isOpen: { value: false }, open: vi.fn(), close: vi.fn(), toggle: vi.fn() }
    drawerMocks.push(inst)
    return inst
  },
}))

// Mock child components that have complex props/dependencies
vi.mock('@/components/chat/ContentBlocks.vue', () => ({
  default: {
    name: 'ContentBlocks',
    props: ['msgId', 'readOnly', 'sessionId'],
    template: '<div class="content-blocks-stub" :data-session-id="sessionId" />',
  },
}))
vi.mock('@/components/chat/FileAttachmentList.vue', () => ({
  default: { name: 'FileAttachmentList', template: '<div class="file-attachment-list-stub" />' },
}))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { name: 'LoadingIndicator', props: ['size', 'inline'], template: '<span class="loading-indicator-stub" />' },
}))
vi.mock('@/components/chat/FileChangesDrawer.vue', () => ({
  default: { name: 'FileChangesDrawer', template: '<div class="file-changes-drawer-stub" />' },
}))
vi.mock('@/components/chat/FileDiffsDrawer.vue', () => ({
  default: { name: 'FileDiffsDrawer', template: '<div class="file-diffs-drawer-stub" />' },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      delegate: { resultSource: '委派结果已回传' },
      chat: {
        message: {
          expandFull: '展开',
          collapse: '收起',
          copy: '复制',
          copyAsText: '复制为文本',
          copyAsImage: '复制为截图',
          readAloud: '朗读',
          speaking: '正在朗读',
          viewDetails: '详情',
          creditUsed: '本次消耗 {value} 积分',
          costUsed: '本次花费 {value}',
          tokenUsed: '输入 {input} / 输出 {output}',
        },
        contentBlocks: { cancelled: '已中断' },
        pending: { queuing: '排队中', mergedIntoPrev: '回复已并入上一轮' },
        fileChanges: { title: '文件变更' },
        speech: { summarizing: '总结中', synthesizing: '合成中' },
        busy: { forking: '正在分叉会话…', syncing: '正在同步原生会话…', elapsed: '{elapsed}s' },
      },
      common: { remove: '移除', copy: '复制' },
      kb: {
        locationPage: '第 {n} 页',
        locationSlide: '幻灯片 {n}',
        locationSheetRow: '工作表 {name} 第 {n} 行',
        locationSheetRows: '工作表 {name} 第 {start}–{end} 行',
        locationLines: '第 {start}–{end} 行',
        locationLine: '第 {n} 行',
        locationParagraphs: '第 {start}–{end} 段',
        locationParagraph: '第 {n} 段',
        locationTitle: '标题',
      },
    },
  },
})

function createWrapper(props = {}, provideOverrides: Record<string, unknown> = {}) {
  return mount(ChatMessageItem, {
    global: {
      plugins: [i18n],
      provide: {
        autoSpeech: {
          isActive: vi.fn(() => false),
          isGeneratingText: vi.fn(() => false),
          isPlayingAudio: vi.fn(() => false),
          playAudio: vi.fn(),
          stopAudio: vi.fn(),
          speakText: vi.fn(),
          getSummary: vi.fn(() => null),
          getPhaseLabel: vi.fn(() => ''),
        },
        chatRender: {
          renderTextBlock: vi.fn(),
          toolCallSummary: vi.fn(),
          formatToolInput: vi.fn(),
          humanizeCron: vi.fn(),
          repeatLabel: vi.fn(),
          truncate: vi.fn(),
          hasImagesInContent: vi.fn(() => false),
        },
        chatSession: {
          getAgentBackend: vi.fn(() => ''),
          getAgentName: vi.fn(() => ''),
          getAgentAvatar: vi.fn(() => ''),
        },
        ...provideOverrides,
      },
    },
    props: {
      msg: { id: '1', role: 'user', content: 'hello', blocks: [] },
      index: 0,
      active: true,
      ...props,
    },
  })
}

describe('ChatMessageItem', () => {
  it('marks only user messages from delegation results', () => {
    const user = createWrapper({ msg: { id: '1', role: 'user', source: 'delegate', content: 'result', blocks: [] } })
    expect(user.find('.chat-system-row').text()).toBe('委派结果已回传')
    expect(user.text()).not.toContain('result')
    const normal = createWrapper()
    expect(normal.find('.chat-source-mark').exists()).toBe(false)
    const assistant = createWrapper({ msg: { id: '2', role: 'assistant', source: 'delegate', content: 'result', blocks: [] } })
    expect(assistant.find('.chat-source-mark').exists()).toBe(false)
    user.unmount()
    normal.unmount()
    assistant.unmount()
  })
  it('renders user message with wrapper', () => {
    const wrapper = createWrapper()
    expect(wrapper.find('.msg-content-wrapper').exists()).toBe(true)
    expect(wrapper.find('.chat-message').classes()).toContain('user')
  })

  it('renders assistant message', () => {
    const wrapper = createWrapper({
      msg: { id: '2', role: 'assistant', content: 'response', blocks: [] },
    })
    expect(wrapper.find('.chat-message').classes()).toContain('assistant')
  })

  it('shows the merge-into-previous-reply hint only on an injected user bubble', () => {
    // A merge-only injection (claude/codex) marks the bubble so it does not read
    // as "sent but ignored". A normal user message must NOT show it, and an
    // assistant row never carries it (it is a user-only provenance flag).
    const injected = createWrapper({
      msg: { id: '10', role: 'user', content: 'merged', blocks: [], injected: true },
    })
    const mark = injected.find('.chat-injected-mark')
    expect(mark.exists()).toBe(true)
    expect(mark.text()).toContain('回复已并入上一轮')

    const normal = createWrapper({
      msg: { id: '11', role: 'user', content: 'normal', blocks: [] },
    })
    expect(normal.find('.chat-injected-mark').exists()).toBe(false)

    const assistant = createWrapper({
      msg: { id: '12', role: 'assistant', content: 'reply', blocks: [], injected: true },
    })
    expect(assistant.find('.chat-injected-mark').exists()).toBe(false)
  })

  // The old 'shows pending hint for pending messages' / 'applies pending class'
  // tests asserted a `pending` marker that no longer exists on a chat message:
  // a queued message is NOT a chat message any more, it lives in the queue store
  // and is rendered by QueuedMessageBar.vue (which owns the spinner, the
  // insert/interrupt action and the × control — see QueuedMessageBar.test.ts).
  // Pin the replacement invariant instead: the queue chrome must never leak into
  // the message list, even when a stale `pending` field is present on the row.
  it('never renders queue-panel chrome, even for a row carrying a stale pending flag', () => {
    const wrapper = createWrapper({
      msg: { id: '3', role: 'user', content: 'hello', blocks: [], pending: true },
    })
    expect(wrapper.find('.pending-hint').exists()).toBe(false)
    expect(wrapper.find('.pending-remove').exists()).toBe(false)
    expect(wrapper.find('.pending-action').exists()).toBe(false)
    expect(wrapper.find('.queued-bar').exists()).toBe(false)
    expect(wrapper.find('.chat-message').classes()).not.toContain('pending')
  })

  it('renders meta bar for non-streaming assistant message with content', () => {
    const wrapper = createWrapper({
      msg: { id: '5', role: 'assistant', content: 'response', blocks: [{ type: 'text', text: 'Hello world' }] },
    })
    expect(wrapper.find('.chat-meta-bar').exists()).toBe(true)
  })

  it('renders the assistant meta bar outside the bubble card', () => {
    // The meta row must not be clipped by the bubble (background, radius,
    // overflow: hidden) — it is a sibling of .msg-card, not a child.
    const wrapper = createWrapper({
      msg: { id: '5b', role: 'assistant', content: 'response', blocks: [{ type: 'text', text: 'Hello world' }] },
    })
    expect(wrapper.find('.msg-card .chat-meta-bar').exists()).toBe(false)
    expect(wrapper.find('.chat-message > .chat-meta-bar').exists()).toBe(true)
  })

  it('renders the meta bar for a streaming assistant message without a status hint', () => {
    // The bar mounts mid-turn so whatever already exists (duration, the details
    // entry) is reachable — no "still running" copy sits in the row.
    const wrapper = createWrapper({
      msg: { id: '6', role: 'assistant', content: '...', blocks: [{ type: 'text', text: '...' }], streaming: true },
    })
    expect(wrapper.find('.chat-meta-bar').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('本轮进行中')
    expect(wrapper.text()).not.toContain('still running')
  })

  it('exposes the details button while streaming', () => {
    const wrapper = createWrapper({
      msg: { id: '6b', role: 'assistant', content: '...', blocks: [{ type: 'text', text: '...' }], streaming: true },
    })
    const actions = wrapper.findAll('.chat-meta-actions button')
    const labels = actions.map((b) => b.attributes('title') ?? b.attributes('aria-label') ?? '')
    expect(labels.some((l) => l.includes('详情') || l.includes('Details'))).toBe(true)
  })

  it('shows the read-aloud button while the reply is still streaming', () => {
    // 回复还在输出时点朗读，怎么读由「朗读时机」决定（等结束 / 立刻边输出边读），
    // 所以按钮必须看得见、点得到。
    const wrapper = createWrapper({
      msg: { id: 'sp-stream', role: 'assistant', content: 'partial', blocks: [{ type: 'text', text: 'partial' }], streaming: true },
    })
    expect(wrapper.find('.chat-speak-btn').exists()).toBe(true)
  })

  it('shows the read-aloud button before any prose has arrived', () => {
    // 回复还在输出但还没吐字（模型在思考 / 调工具）时也给按钮：用户想边输出边读，
    // 只能在这一刻点 —— 等正文出来再点，开头已经念不着了。
    const wrapper = createWrapper(
      { msg: { id: 'sp-thinking', role: 'assistant', content: '', blocks: [{ type: 'thinking', text: '...' }], streaming: true } },
      { chatSpeech: { isPending: () => false, toggleWhileStreaming: vi.fn() } },
    )
    expect(wrapper.find('.chat-speak-btn').exists()).toBe(true)
  })

  it('hands the pre-prose read-aloud click to the timing controller too', async () => {
    // 点了要有反应：拦在「没有可朗读文本」上会让按钮成为死控件。
    const toggleWhileStreaming = vi.fn()
    const wrapper = createWrapper(
      { msg: { id: 'sp-thinking-click', role: 'assistant', content: '', blocks: [], streaming: true } },
      {
        chatSpeech: { isPending: () => false, toggleWhileStreaming },
        autoSpeech: {
          isActive: () => false,
          isGeneratingText: () => false,
          isPlayingAudio: () => false,
          playAudio: vi.fn(),
          stopAudio: vi.fn(),
          speakText: vi.fn(),
          getSummary: () => null,
          getPhaseLabel: () => '',
        },
      },
    )
    await wrapper.find('.chat-speak-btn').trigger('click')
    expect(toggleWhileStreaming).toHaveBeenCalledWith('sp-thinking-click')
  })

  it('hides the read-aloud button on a streaming bubble when no timing controller is provided', () => {
    // 分享页 / 任务详情渲染气泡时没有面板控制器，点了没人接 —— 不给按钮。
    const wrapper = createWrapper({
      msg: { id: 'sp-no-ctrl', role: 'assistant', content: '', blocks: [], streaming: true },
    })
    expect(wrapper.find('.chat-speak-btn').exists()).toBe(false)
  })

  it('keeps the read-aloud button lit through the silent gap between segments', () => {
    // 朗读按句排队：上一句念完、下一句还没来，中间有一段安静（模型在思考/调工具
    // 时更长）。这期间播放器是闲的，但这条回复仍在被朗读 —— 按钮必须还是「在读」
    // 的样子，否则高亮熄灭，用户会以为朗读被关掉了。
    const wrapper = createWrapper(
      { msg: { id: 'sp-gap', role: 'assistant', content: 'partial', blocks: [{ type: 'text', text: 'partial' }], streaming: true } },
      {
        autoSpeech: {
          // 播放器闲着：既不在出声，也不在合成。
          isActive: (id: string) => id === 'sp-gap',
          isGeneratingText: () => false,
          isPlayingAudio: () => false,
          playAudio: vi.fn(),
          stopAudio: vi.fn(),
          speakText: vi.fn(),
          getSummary: () => null,
          getPhaseLabel: () => '',
        },
      },
    )
    const btn = wrapper.find('.chat-speak-btn')
    expect(btn.classes(), '空档里也要高亮').toContain('active')
    expect(btn.attributes('title'), '标签不能说成「朗读」—— 点它仍然是停下').toBe('正在朗读')
  })

  it('hands a streaming read-aloud click to the timing controller', async () => {
    // 点的是输出中的回复：气泡不能自己决定怎么读，要交给面板按朗读时机分流。
    const toggleWhileStreaming = vi.fn()
    const speakText = vi.fn()
    const wrapper = createWrapper(
      { msg: { id: 'sp-click', role: 'assistant', content: 'partial', blocks: [{ type: 'text', text: 'partial' }], streaming: true } },
      {
        chatSpeech: { isPending: () => false, toggleWhileStreaming },
        autoSpeech: {
          isActive: () => false,
          isGeneratingText: () => false,
          isPlayingAudio: () => false,
          playAudio: vi.fn(),
          stopAudio: vi.fn(),
          speakText,
          getSummary: () => null,
          getPhaseLabel: () => '',
        },
      },
    )
    await wrapper.find('.chat-speak-btn').trigger('click')
    expect(toggleWhileStreaming).toHaveBeenCalledWith('sp-click')
    expect(speakText).not.toHaveBeenCalled()
  })

  it('reads a settled reply directly, ignoring the timing controller', async () => {
    const toggleWhileStreaming = vi.fn()
    const speakText = vi.fn()
    const wrapper = createWrapper(
      { msg: { id: 'sp-done', role: 'assistant', content: 'done', blocks: [{ type: 'text', text: 'done' }], streaming: false } },
      {
        chatSpeech: { isPending: () => false, toggleWhileStreaming },
        autoSpeech: {
          isActive: () => false,
          isGeneratingText: () => false,
          isPlayingAudio: () => false,
          playAudio: vi.fn(),
          stopAudio: vi.fn(),
          speakText,
          getSummary: () => null,
          getPhaseLabel: () => '',
        },
      },
    )
    await wrapper.find('.chat-speak-btn').trigger('click')
    expect(speakText).toHaveBeenCalledWith('sp-done', 'done')
    expect(toggleWhileStreaming).not.toHaveBeenCalled()
  })

  it('keeps the read-aloud button on a streaming reply that is being read aloud', () => {
    // 「输出过程中朗读」在回复还没写完时就开始念了：那段时间这个按钮是唯一的
    // 「停下」控件，藏起来听众就只能去关掉自动朗读。
    const wrapper = createWrapper(
      { msg: { id: 'sp-live', role: 'assistant', content: 'partial', blocks: [{ type: 'text', text: 'partial' }], streaming: true } },
      {
        autoSpeech: {
          isActive: () => true,
          isGeneratingText: () => false,
          isPlayingAudio: () => true,
          playAudio: vi.fn(),
          stopAudio: vi.fn(),
          speakText: vi.fn(),
          getSummary: () => null,
          getPhaseLabel: () => 'playing',
        },
      },
    )
    expect(wrapper.find('.chat-speak-btn').exists()).toBe(true)
  })

  it('keeps the read-aloud button after streaming ends', async () => {
    const wrapper = createWrapper({
      msg: { id: 'sp-settled', role: 'assistant', content: 'done', blocks: [{ type: 'text', text: 'done' }], streaming: true },
    })
    expect(wrapper.find('.chat-speak-btn').exists()).toBe(true)
    await wrapper.setProps({
      msg: { id: 'sp-settled', role: 'assistant', content: 'done', blocks: [{ type: 'text', text: 'done' }], streaming: false },
    })
    expect(wrapper.find('.chat-speak-btn').exists()).toBe(true)
  })

  it('applies has-metadata class when assistant message has metadata', () => {
    const wrapper = createWrapper({
      msg: { id: '7', role: 'assistant', content: 'response', blocks: [], metadata: { wallMs: 100 } },
    })
    expect(wrapper.find('.chat-message').classes()).toContain('has-metadata')
  })

  it('renders a relative time next to the duration in the meta bar', () => {
    const wrapper = createWrapper({
      msg: {
        id: '9', role: 'assistant', content: 'response',
        blocks: [{ type: 'text', text: 'response' }],
        metadata: { wallMs: 100 },
        createdAt: '2026-01-01T00:00:00Z',
      },
    })
    const duration = wrapper.find('.chat-meta-duration')
    const time = wrapper.find('.chat-meta-time')
    expect(duration.exists()).toBe(true)
    expect(time.exists()).toBe(true)
    expect(time.text()).toBe('3 min ago')
    // Separator middot only when both duration and time are present.
    expect(time.classes()).toContain('chat-meta-sep')
  })

  it('omits the separator when no duration is present', () => {
    const wrapper = createWrapper({
      msg: {
        id: '10', role: 'assistant', content: 'response',
        blocks: [{ type: 'text', text: 'response' }],
        createdAt: '2026-01-01T00:00:00Z',
      },
    })
    expect(wrapper.find('.chat-meta-duration').exists()).toBe(false)
    expect(wrapper.find('.chat-meta-time').classes()).not.toContain('chat-meta-sep')
  })

  it('hides the relative time entirely for a Go zero-value timestamp', () => {
    // Backend zero-value times serialize as year 0001. formatRelativeTime returns
    // '' for these, so neither the label nor its separator should render.
    const wrapper = createWrapper({
      msg: {
        id: '11', role: 'assistant', content: 'response',
        blocks: [{ type: 'text', text: 'response' }],
        metadata: { wallMs: 100 },
        createdAt: '0001-01-01T00:00:00Z',
      },
    })
    expect(wrapper.find('.chat-meta-duration').exists()).toBe(true)
    expect(wrapper.find('.chat-meta-time').exists()).toBe(false)
  })

  it('hides the relative time when createdAt is missing', () => {
    const wrapper = createWrapper({
      msg: {
        id: '12', role: 'assistant', content: 'response',
        blocks: [{ type: 'text', text: 'response' }],
      },
    })
    expect(wrapper.find('.chat-meta-time').exists()).toBe(false)
  })

  describe('this-turn consumption tail', () => {
    it('renders credit and token counts when the turn was billed in credits', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'c1', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { wallMs: 100, credit: 2.79, inputTokens: 255_244, outputTokens: 945 },
        },
      })
      const tail = wrapper.find('.chat-usage-inline')
      expect(tail.exists()).toBe(true)
      // K/M/B compaction, same thresholds as the stats page.
      expect(tail.find('.chat-usage-tokens').text()).toContain('255.2K')
      expect(tail.find('.chat-usage-tokens').text()).toContain('945')
      // The direction markers are ICONS (not ↑/↓ text), one per token figure.
      expect(tail.findAll('.chat-usage-arrow').length).toBe(2)
      // Credit keeps its decimals (a turn is routinely fractional) and carries
      // the coin glyph rather than the word "积分".
      const credit = tail.find('.chat-usage-money')
      expect(credit.text()).toBe('2.79')
      expect(credit.find('svg').exists()).toBe(true)
    })

    it('renders the figures INSIDE the bubble, not in the row below it', () => {
      // The whole point of moving them: the row below the reply is the action
      // toolbar's, so the figures must not compete with it for width.
      const wrapper = createWrapper({
        msg: {
          id: 'c0', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { wallMs: 100, credit: 1.5, inputTokens: 2000, outputTokens: 30 },
        },
      })
      expect(wrapper.find('.msg-card .chat-usage-inline').exists()).toBe(true)
      expect(wrapper.find('.chat-meta-bar .chat-usage-inline').exists()).toBe(false)
    })

    it('falls back to the dollar cost when the backend does not bill in credits', () => {
      // Every non-CodeBuddy backend reports a monetary costUsd instead of
      // credit. The tail still shows what the turn cost — just in dollars, with
      // no coin glyph, so the two units can never be confused for each other.
      const wrapper = createWrapper({
        msg: {
          id: 'c2', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { wallMs: 100, costUsd: 0.42, inputTokens: 1000, outputTokens: 20 },
        },
      })
      const tail = wrapper.find('.chat-usage-inline')
      expect(tail.exists()).toBe(true)
      expect(tail.find('.chat-usage-tokens').text()).toContain('1.0K')
      expect(tail.find('.chat-usage-tokens').text()).toContain('20')
      const money = tail.find('.chat-usage-money')
      expect(money.text()).toBe('$0.42')
      // No coin glyph: the $ prefix already says which unit this is.
      expect(money.find('svg').exists()).toBe(false)
      expect(tail.attributes('title')).toContain('$0.42')
      expect(tail.attributes('title')).toContain('1,000')
      // The pre-existing meta items are untouched.
      expect(wrapper.find('.chat-meta-duration').exists()).toBe(true)
    })

    it('prefers credit over the dollar cost when both are reported', () => {
      // One money figure only — otherwise the row would show two currencies for
      // the same turn.
      const wrapper = createWrapper({
        msg: {
          id: 'c2c', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { credit: 1.5, costUsd: 0.42, inputTokens: 1000, outputTokens: 20 },
        },
      })
      const money = wrapper.find('.chat-usage-money')
      expect(money.text()).toBe('1.5')
      expect(money.text()).not.toContain('$')
      expect(money.find('svg').exists()).toBe(true)
      expect(wrapper.find('.chat-usage-inline').attributes('title')).toContain('1.5')
    })

    it('renders nothing at all when the turn reported no money and no tokens', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'c2b', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { wallMs: 100, credit: 0, costUsd: 0 },
        },
      })
      expect(wrapper.find('.chat-usage-inline').exists()).toBe(false)
      expect(wrapper.find('.chat-meta-duration').exists()).toBe(true)
    })

    it('compacts large credit figures with the same K/M/B tiers as tokens', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'c3', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { credit: 14_965.51, inputTokens: 6_822_722, outputTokens: 26_174 },
        },
      })
      const tail = wrapper.find('.chat-usage-inline')
      expect(tail.find('.chat-usage-money').text()).toBe('15.0K')
      expect(tail.find('.chat-usage-tokens').text()).toContain('6.8M')
      expect(tail.find('.chat-usage-tokens').text()).toContain('26.2K')
    })

    it('omits a token side the backend did not report', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'c4', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { credit: 0.5, inputTokens: 1200 },
        },
      })
      const tokens = wrapper.find('.chat-usage-tokens')
      expect(tokens.text()).toContain('1.2K')
      // Exactly one direction icon: the output side was not reported, so its
      // icon and figure must both be absent.
      expect(tokens.findAll('.chat-usage-arrow').length).toBe(1)
    })

    it('carries the exact figures in the tooltip, since the row shows compacted ones', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'c5', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { credit: 2.79, inputTokens: 255_244, outputTokens: 945 },
        },
      })
      const title = wrapper.find('.chat-usage-inline').attributes('title')
      expect(title).toContain('2.79')
      expect(title).toContain('255,244')
      expect(title).toContain('945')
    })

    it('never renders the tail on a user message', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'c6', role: 'user', content: 'hello', blocks: [],
          metadata: { credit: 1.5, inputTokens: 100, outputTokens: 10 },
        },
      })
      expect(wrapper.find('.chat-usage-inline').exists()).toBe(false)
    })

    it('shows the model that produced the reply, before the figures', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'm1', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { model: 'claude-sonnet-4-6', credit: 0.5, inputTokens: 1200, outputTokens: 80 },
        },
      })
      const tail = wrapper.find('.chat-usage-inline')
      expect(tail.find('.chat-usage-model').text()).toBe('claude-sonnet-4-6')
      // DOM order IS the left-to-right order: model first, figures after it.
      expect(tail.element.firstElementChild?.classList.contains('chat-usage-model')).toBe(true)
      // The full id stays reachable when the row ellipsizes it.
      expect(tail.find('.chat-usage-model').attributes('title')).toBe('claude-sonnet-4-6')
    })

    it('renders a provider/model pair readably instead of the raw JSON id', () => {
      const wrapper = createWrapper({
        msg: {
          id: 'm2', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { model: '["deepseek-official","deepseek-v4-pro"]', inputTokens: 10 },
        },
      })
      expect(wrapper.find('.chat-usage-model').text()).toBe('deepseek-official/deepseek-v4-pro')
    })

    it('shows the model even when the turn reported no money and no tokens', () => {
      // The model is a per-reply fact, so it must not depend on usage figures
      // being present — otherwise single-chat replies that report neither would
      // silently lose their attribution.
      const wrapper = createWrapper({
        msg: {
          id: 'm3', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { model: 'gpt-5-codex' },
        },
      })
      const tail = wrapper.find('.chat-usage-inline')
      expect(tail.exists()).toBe(true)
      expect(tail.find('.chat-usage-model').text()).toBe('gpt-5-codex')
      expect(tail.find('.chat-usage-tokens').exists()).toBe(false)
      expect(tail.find('.chat-usage-money').exists()).toBe(false)
    })

    it('omits the model span when the backend reported none', () => {
      // No fallback to the session's current model: that would relabel old
      // replies after a mid-session switch, which is the bug being avoided.
      const wrapper = createWrapper({
        msg: {
          id: 'm4', role: 'assistant', content: 'response',
          blocks: [{ type: 'text', text: 'response' }],
          metadata: { credit: 1, inputTokens: 10 },
        },
      })
      expect(wrapper.find('.chat-usage-inline').exists()).toBe(true)
      expect(wrapper.find('.chat-usage-model').exists()).toBe(false)
    })
  })

  // DELETED (queue-store refactor): 'emits remove-pending when pending remove
  // button is clicked'. ChatMessageItem no longer renders a `.pending-remove`
  // button nor declares a `remove-pending` emit — removing a queued entry is the
  // × button in QueuedMessageBar.vue, which emits `remove` (covered by
  // QueuedMessageBar.test.ts and wired to handleRemovePending in ChatPanelContent).

  it('renders data-msg-key attribute with msg id', () => {
    const wrapper = createWrapper({
      msg: { id: 'test-id-42', role: 'user', content: 'hello', blocks: [] },
    })
    expect(wrapper.find('.chat-message').attributes('data-msg-key')).toBe('db-test-id-42')
  })

  describe('copy message button', () => {
    beforeEach(async () => {
      const { copyText } = await import('@/utils/clipboard')
      copyText.mockClear()
      copyElementAsImage.mockClear()
    })

    /** The menu is a PopupMenu (teleported to <body>), so it is not in the wrapper. */
    function menuItem(action: string): HTMLElement | null {
      return document.body.querySelector<HTMLElement>(`.chat-copy-menu-item[data-action="${action}"]`)
    }

    it('opens a menu instead of copying on the first click', async () => {
      const { copyText } = await import('@/utils/clipboard')
      const wrapper = createWrapper({
        msg: { id: 'cm1', role: 'assistant', content: '', blocks: [{ type: 'text', text: 'Copy me' }], streaming: false },
      })
      await wrapper.find('button[aria-label="复制"]').trigger('click')
      // Opening the menu is NOT a copy any more.
      expect(copyText).not.toHaveBeenCalled()
      expect(menuItem('copy-text')).not.toBeNull()
      expect(menuItem('copy-image')).not.toBeNull()
      wrapper.unmount()
    })

    it('copies the full speakable text from the copy-as-text item', async () => {
      const { copyText } = await import('@/utils/clipboard')
      const wrapper = createWrapper({
        msg: {
          id: 'cp1',
          role: 'assistant',
          content: '',
          streaming: false,
          blocks: [
            { type: 'text', text: 'First paragraph' },
            { type: 'tool_use', name: 'Write', done: true, file_path: '/a.ts' },
            { type: 'text', text: 'Conclusion' },
          ],
        },
      })
      await wrapper.find('button[aria-label="复制"]').trigger('click')
      menuItem('copy-text')!.click()
      await wrapper.vm.$nextTick()
      expect(copyText).toHaveBeenCalledWith('First paragraph\nConclusion', expect.any(Function))
      wrapper.unmount()
    })

    it('captures this message from the copy-as-image item', async () => {
      const wrapper = createWrapper({
        msg: { id: 'ci1', role: 'assistant', content: '', blocks: [{ type: 'text', text: 'Shot me' }], streaming: false },
      })
      await wrapper.find('button[aria-label="复制"]').trigger('click')
      menuItem('copy-image')!.click()
      await wrapper.vm.$nextTick()
      expect(copyElementAsImage).toHaveBeenCalledTimes(1)
      const [el, kind] = copyElementAsImage.mock.calls[0]
      expect((el as HTMLElement).classList.contains('chat-message')).toBe(true)
      expect(kind).toBe('message')
      wrapper.unmount()
    })

    it('does not copy and shows no copied state when there is no copyable text', async () => {
      const { copyText } = await import('@/utils/clipboard')
      const wrapper = createWrapper({
        msg: { id: 'cp3', role: 'assistant', content: '', blocks: [{ type: 'thinking', text: 'thought', done: true }], streaming: false },
      })
      // An assistant row always keeps the button (the screenshot item is still
      // useful); the TEXT item must not copy an empty payload or flash a check.
      const btn = wrapper.find('button[aria-label="复制"]')
      await btn.trigger('click')
      menuItem('copy-text')!.click()
      await wrapper.vm.$nextTick()
      expect(copyText).not.toHaveBeenCalled()
      expect(btn.classes()).not.toContain('is-copied')
      wrapper.unmount()
    })
  })

  describe('cancelled marker', () => {
    it('shows cancelled mark when cancelled and last block is not thinking', () => {
      const wrapper = createWrapper({
        msg: { id: 'c1', role: 'assistant', content: '', blocks: [{ type: 'text', text: 'Hello' }], cancelled: true },
      })
      expect(wrapper.find('.chat-cancelled-mark').exists()).toBe(true)
    })

    it('hides cancelled mark when last block is thinking', () => {
      const wrapper = createWrapper({
        msg: { id: 'c2', role: 'assistant', content: '', blocks: [{ type: 'thinking', text: 'Thought', done: true }], cancelled: true },
      })
      expect(wrapper.find('.chat-cancelled-mark').exists()).toBe(false)
    })

    it('hides cancelled mark when not cancelled', () => {
      const wrapper = createWrapper({
        msg: { id: 'c3', role: 'assistant', content: '', blocks: [{ type: 'text', text: 'Hello' }], cancelled: false },
      })
      expect(wrapper.find('.chat-cancelled-mark').exists()).toBe(false)
    })

    it('renders cancelled mark after file changes banner', () => {
      const wrapper = createWrapper({
        msg: { id: 'c4', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/foo.ts' }, { type: 'text', text: 'Done' }], cancelled: true, streaming: false },
      })
      const banner = wrapper.find('.chat-file-changes-banner')
      const mark = wrapper.find('.chat-cancelled-mark')
      // Both should exist
      expect(banner.exists()).toBe(true)
      expect(mark.exists()).toBe(true)
      // Cancelled mark should come after banner in DOM order
      const allElements = wrapper.findAll('.chat-file-changes-banner, .chat-cancelled-mark')
      expect(allElements[0].classes()).toContain('chat-file-changes-banner')
      expect(allElements[1].classes()).toContain('chat-cancelled-mark')
    })
  })

  describe('file diffs drill-down', () => {
    it('opens the file diffs drawer with the selected file when a file is selected', async () => {
      const wrapper = createWrapper({
        msg: { id: 'fd1', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/new.ts' }], streaming: false },
      })
      const fc = wrapper.findComponent({ name: 'FileChangesDrawer' })
      fc.vm.$emit('select-file', { path: '/new.ts', toolName: 'Write' })
      await wrapper.vm.$nextTick()
      const fd = wrapper.findComponent({ name: 'FileDiffsDrawer' })
      expect(fd.attributes('file-path')).toBe('/new.ts')
      expect(fd.attributes('tool-name')).toBe('Write')
    })

    it('strips projectRoot prefix when opening a file from the diffs drawer', async () => {
      const { openFilePath } = await import('@/composables/useFilePathAnnotation')
      const wrapper = createWrapper({
        msg: { id: 'fd2', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Edit', done: true, file_path: '/home/user/project/a.ts' }], streaming: false },
      })
      const fd = wrapper.findComponent({ name: 'FileDiffsDrawer' })
      fd.vm.$emit('file-open', { path: '/home/user/project/a.ts', lineStart: 3 })
      await wrapper.vm.$nextTick()
      expect(openFilePath).toHaveBeenCalledWith('a.ts', 3, undefined, 'chat')
    })

    it('opens a plain string file path (no line range) from the file changes drawer', async () => {
      const { openFilePath } = await import('@/composables/useFilePathAnnotation')
      openFilePath.mockClear()
      const wrapper = createWrapper({
        msg: { id: 'fd3', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/new.ts' }], streaming: false },
      })
      const fc = wrapper.findComponent({ name: 'FileChangesDrawer' })
      fc.vm.$emit('open-file', '/home/user/project/plain.ts')
      await wrapper.vm.$nextTick()
      expect(openFilePath).toHaveBeenCalledWith('plain.ts', undefined, undefined, 'chat')
    })

    it('returns from the diffs drawer back to the file changes drawer', async () => {
      const before = drawerMocks.length
      const wrapper = createWrapper({
        msg: { id: 'fd4', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/new.ts' }], streaming: false },
      })
      // fileChangesDrawer then fileDiffsDrawer (setup order) are the last two instances
      const fc = drawerMocks[before]
      const fd = drawerMocks[before + 1]
      expect(fd).toBeDefined()
      // select a file to open the diffs drawer
      wrapper.findComponent({ name: 'FileChangesDrawer' }).vm.$emit('select-file', { path: '/new.ts', toolName: 'Write' })
      await wrapper.vm.$nextTick()
      expect(fd.open).toHaveBeenCalled()
      expect(fc.close).toHaveBeenCalled()
      fc.open.mockClear()
      fd.close.mockClear()
      wrapper.findComponent({ name: 'FileDiffsDrawer' }).vm.$emit('back')
      await wrapper.vm.$nextTick()
      expect(fd.close).toHaveBeenCalled()
      expect(fc.open).toHaveBeenCalled()
    })
  })

  describe('speak-button generating motion (source contract)', () => {
    // jsdom has no CSS engine, so the animation itself is pinned at the source
    // level (the pattern BusyBar.test.ts uses).
    const src = readFileSync(resolve(__dirname, '../ChatMessageItem.vue'), 'utf8')
    const css = src
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '')

    it('breathes the summarizing glyph and keeps the animation', () => {
      // Asserting only the absence of the media query below would also pass if
      // someone deleted the animation entirely, leaving a dead glyph.
      expect(css).toMatch(/animation:\s*speak-breathe/)
      expect(css).toMatch(/@keyframes\s+speak-breathe/)
    })

    it('has no prefers-reduced-motion opt-out (the motion is the only phase cue)', () => {
      // Same deliberate exception as BusyBar / the session status slot: the
      // breathe is the ONLY thing separating "summarizing" from "synthesizing".
      // Freezing it would merge the two states.
      expect(css).not.toMatch(/prefers-reduced-motion/)
    })

    it('leaves no dead spinner keyframes behind', () => {
      // The old Clock glyph rotated via speak-spin; that glyph is gone.
      expect(css).not.toMatch(/@keyframes\s+speak-spin\b/)
      expect(css).not.toContain('speak-spinner')
    })
  })

  describe('copy feedback state', () => {
    it('shows copied state after copying the text, then resets after timeout', async () => {
      vi.useFakeTimers()
      const wrapper = createWrapper({
        msg: { id: 'cf1', role: 'assistant', content: '', blocks: [{ type: 'text', text: 'Copy me' }], streaming: false },
      })
      const btn = wrapper.find('button[aria-label="复制"]')
      await btn.trigger('click')
      document.body.querySelector<HTMLElement>('.chat-copy-menu-item[data-action="copy-text"]')!.click()
      await wrapper.vm.$nextTick()
      expect(btn.classes()).toContain('is-copied')
      // Feedback is a glyph swap (shared CopyButton), never a text label —
      // a label would widen the button inside the fixed meta bar.
      expect(btn.find('.lucide-check').exists()).toBe(true)
      expect(btn.text()).toBe('')
      vi.advanceTimersByTime(1500)
      await wrapper.vm.$nextTick()
      expect(btn.classes()).not.toContain('is-copied')
      expect(btn.find('.lucide-copy').exists()).toBe(true)
      wrapper.unmount()
      vi.useRealTimers()
    })
  })




  describe('file attachment and action buttons', () => {
    it('renders FileAttachmentList for user message with files when content has no images', () => {
      const wrapper = createWrapper({
        msg: { id: 'att1', role: 'user', content: 'with files', blocks: [], files: [{ name: 'a.ts' }] },
      })
      expect(wrapper.findComponent({ name: 'FileAttachmentList' }).exists()).toBe(true)
    })


    it('does not render FileAttachmentList for messages without files', () => {
      const wrapper = createWrapper()
      expect(wrapper.findComponent({ name: 'FileAttachmentList' }).exists()).toBe(false)
    })

    it('emits fork-from-message when fork button is clicked', async () => {
      const msg = { id: 'fk1', role: 'assistant', content: 'x', blocks: [{ type: 'text', text: 'x' }], streaming: false }
      const wrapper = createWrapper({ msg })
      await wrapper.find('button[title="chat.actions.forkSession"]').trigger('click')
      expect(wrapper.emitted('fork-from-message')).toBeTruthy()
      expect(wrapper.emitted('fork-from-message')![0]).toEqual([msg])
    })

    it('emits rewind-from-message when rewind button is clicked', async () => {
      const msg = { id: 'rw1', role: 'assistant', content: 'x', blocks: [{ type: 'text', text: 'x' }], streaming: false }
      const wrapper = createWrapper({ msg })
      await wrapper.find('button[title="chat.actions.rewindSession"]').trigger('click')
      expect(wrapper.emitted('rewind-from-message')).toBeTruthy()
      expect(wrapper.emitted('rewind-from-message')![0]).toEqual([msg])
    })

    it('disables rewind button for the last message (nothing to truncate)', async () => {
      const msg = { id: 'rw-last', role: 'assistant', content: 'x', blocks: [{ type: 'text', text: 'x' }], streaming: false }
      const wrapper = createWrapper({ msg, isLastMessage: true })
      const btn = wrapper.find('button[title="chat.session.nothingToRewind"]')
      expect(btn.exists()).toBe(true)
      expect((btn.element as HTMLButtonElement).disabled).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('rewind-from-message')).toBeFalsy()
    })

    it('does not emit rewind-from-message for streaming assistant messages', () => {
      const msg = { id: 'rw2', role: 'assistant', content: 'x', blocks: [{ type: 'text', text: 'x' }], streaming: true }
      const wrapper = createWrapper({ msg })
      expect(wrapper.find('button[title="chat.actions.rewindSession"]').exists()).toBe(false)
    })

    it('emits show-metadata when info button is clicked', async () => {
      const msg = { id: 'mi1', role: 'assistant', content: 'x', blocks: [{ type: 'text', text: 'x' }], streaming: false }
      const wrapper = createWrapper({ msg })
      await wrapper.find('button[title="详情"]').trigger('click')
      expect(wrapper.emitted('show-metadata')).toBeTruthy()
      expect(wrapper.emitted('show-metadata')![0]).toEqual([msg])
    })

    it('opens the file changes drawer when the banner is clicked', async () => {
      const wrapper = createWrapper({
        msg: { id: 'fb1', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/a.ts' }], streaming: false },
      })
      await wrapper.find('.chat-file-changes-banner').trigger('click')
      // No crash and banner remains present — open() is mocked in useTabDrawer
      expect(wrapper.find('.chat-file-changes-banner').exists()).toBe(true)
    })


    it('closes the file changes and file diffs drawers via their close events', async () => {
      const before = drawerMocks.length
      const wrapper = createWrapper({
        msg: { id: 'cl1', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/a.ts' }], streaming: false },
      })
      const fc = drawerMocks[before]
      const fd = drawerMocks[before + 1]
      wrapper.findComponent({ name: 'FileChangesDrawer' }).vm.$emit('close')
      await wrapper.vm.$nextTick()
      expect(fc.close).toHaveBeenCalled()
      wrapper.findComponent({ name: 'FileDiffsDrawer' }).vm.$emit('close')
      await wrapper.vm.$nextTick()
      expect(fd.close).toHaveBeenCalled()
    })
  })

  describe('streaming and computed edge cases', () => {
    it('suppresses file changes banner for streaming assistant messages', () => {
      const wrapper = createWrapper({
        msg: { id: 'sm1', role: 'assistant', content: '', blocks: [{ type: 'tool_use', name: 'Write', done: true, file_path: '/a.ts' }], streaming: true },
      })
      expect(wrapper.find('.chat-file-changes-banner').exists()).toBe(false)
    })

    it('shows cancelled mark for cancelled assistant message with empty blocks', () => {
      const wrapper = createWrapper({
        msg: { id: 'cm1', role: 'assistant', content: '', blocks: [], cancelled: true },
      })
      expect(wrapper.find('.chat-cancelled-mark').exists()).toBe(true)
    })


    // The old 'omits the user meta bar while the message is still queued' test
    // gated the meta bar on `!msg.pending`. That gate is gone: a queued message
    // is not in this list at all (it lives in the queue store / QueuedMessageBar),
    // so a user row's meta bar now depends only on having a timestamp or
    // copyable text. Pin that the old pending gate cannot suppress it.
    it('renders the user meta bar for a content row regardless of a stale pending flag', () => {
      const wrapper = createWrapper({
        msg: { id: 'um2', role: 'user', content: 'hi', blocks: [{ type: 'text', text: 'hi' }], pending: true },
      })
      expect(wrapper.find('.chat-meta-bar').exists()).toBe(true)
    })

    it('renders the user meta bar outside the bubble card', () => {
      // The requirement is that the meta row sits on the panel background, not
      // inside the coloured bubble — assert the DOM containment, not just class names.
      const wrapper = createWrapper({ msg: { id: 'um3', role: 'user', content: 'hi', blocks: [{ type: 'text', text: 'hi' }] } })
      const card = wrapper.find('.msg-card')
      expect(card.exists()).toBe(true)
      expect(card.find('.chat-meta-bar').exists()).toBe(false)
      expect(wrapper.find('.chat-message > .chat-meta-bar').exists()).toBe(true)
    })

    it('copies the user message content, not the meta-bar timestamp', async () => {
      // Regression: the copy handler read msgText, which is assistant-only
      // (returns '' for user rows) — so the user bar's copy button copied
      // nothing. The timestamp sits in the same row, so a "copies the date"
      // mix-up is the visible failure mode this pins down.
      const { copyText } = await import('@/utils/clipboard')
      copyText.mockClear()
      const wrapper = createWrapper({
        msg: {
          id: 'uc1', role: 'user',
          content: 'the actual message body',
          blocks: [{ type: 'text', text: 'the actual message body' }],
          createdAt: '2026-01-01T00:00:00Z',
        },
      })
      await wrapper.find('button[aria-label="复制"]').trigger('click')
      document.body.querySelector<HTMLElement>('.chat-copy-menu-item[data-action="copy-text"]')!.click()
      await wrapper.vm.$nextTick()
      expect(copyText).toHaveBeenCalledWith('the actual message body', expect.any(Function))
      // The friendly time is rendered right next to the button — it must never
      // be the copied payload.
      expect(wrapper.find('.chat-meta-time').text()).toBe('3 min ago')
    })

  })

  // Read-only hosts (task execution detail) hide only the fork/rewind pair:
  // branching or truncating a finished execution record has no session to act
  // on. The rest of the bar (speak, copy, details) stays.
  describe('hideSessionActions', () => {
    const assistantMsg = { id: 'hm1', role: 'assistant', content: 'response', blocks: [{ type: 'text', text: 'Hello world' }] }

    it('hides the fork and rewind buttons when hideSessionActions is set', () => {
      const wrapper = createWrapper({ msg: assistantMsg, hideSessionActions: true })
      expect(wrapper.find('button[title="chat.actions.forkSession"]').exists()).toBe(false)
      expect(wrapper.find('button[title="chat.actions.rewindSession"]').exists()).toBe(false)
    })


    it('still renders both session actions by default (chat host unaffected)', () => {
      const wrapper = createWrapper({ msg: assistantMsg })
      expect(wrapper.find('button[title="chat.actions.forkSession"]').exists()).toBe(true)
      expect(wrapper.find('button[title="chat.actions.rewindSession"]').exists()).toBe(true)
    })

    it('also drops the quote button — a workflow run session has no composer to quote into', () => {
      const wrapper = createWrapper({ msg: assistantMsg, hideSessionActions: true })
      expect(wrapper.find('[data-action="quote-message"]').exists()).toBe(false)

      const def = createWrapper({ msg: assistantMsg })
      expect(def.find('[data-action="quote-message"]').exists()).toBe(true)
    })

    it('offers fork but keeps rewind hidden when allowFork is set (workflow node view)', () => {
      const wrapper = createWrapper({ msg: assistantMsg, hideSessionActions: true, allowFork: true })
      expect(wrapper.find('button[title="chat.actions.forkSession"]').exists()).toBe(true)
      expect(wrapper.find('button[title="chat.actions.rewindSession"]').exists()).toBe(false)
    })
  })

  // In-flight fork: the POST can take seconds (it copies the whole history), so
  // the clicked button must show that it registered. The id match is what keeps
  // the spinner on the message that was actually forked.
  describe('forking busy state', () => {
    const assistantMsg = { id: 'fk1', role: 'assistant', content: 'response', blocks: [{ type: 'text', text: 'Hello world' }] }

    it('shows a spinner and disables the fork button for the matching message', () => {
      const wrapper = createWrapper({ msg: assistantMsg, forkingMessageId: 'fk1' })
      const btn = wrapper.find('button[title="正在分叉会话…"]')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeDefined()
      expect(btn.find('.loading-indicator-stub').exists()).toBe(true)
      // The Split glyph is swapped out — a spinner AND the fork icon would read
      // as two states at once.
      expect(btn.find('svg').exists()).toBe(false)
    })

    it('matches numeric ids against string markers (ids cross a JSON boundary)', () => {
      // The parent stores the id it forked; message ids may be numbers while the
      // marker round-trips as a string. A strict === would leave the spinner off.
      const wrapper = createWrapper({ msg: { ...assistantMsg, id: 42 }, forkingMessageId: '42' })
      expect(wrapper.find('button[title="正在分叉会话…"]').exists()).toBe(true)
    })

    it('leaves OTHER messages untouched while one is forking', () => {
      const wrapper = createWrapper({ msg: assistantMsg, forkingMessageId: 'some-other-id' })
      expect(wrapper.find('button[title="正在分叉会话…"]').exists()).toBe(false)
      const btn = wrapper.find('button[title="chat.actions.forkSession"]')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
      expect(btn.find('svg').exists()).toBe(true)
    })

    it('renders the normal fork button when no fork is in flight', () => {
      const wrapper = createWrapper({ msg: assistantMsg, forkingMessageId: null })
      expect(wrapper.find('button[title="chat.actions.forkSession"]').exists()).toBe(true)
      expect(wrapper.find('button[title="正在分叉会话…"]').exists()).toBe(false)
    })
  })

})

// ── Ask-card keys must be session-scoped ──
//
// ContentBlocks derives the ask-card key from its sessionId prop, and that key
// scopes the answer-state store so a session's cards can be swept when it is
// archived/destroyed. ChatMessageItem renders ContentBlocks WITHOUT passing
// sessionId, so every card in every session keyed under the 'no-session'
// fallback: the per-session sweep matched nothing, and answers leaked across
// sessions for the lifetime of the page.
//
// Found by end-to-end testing: the app fetched history with a real session id
// while the rendered card's data-ask-key said 'no-session|...'.
describe('ChatMessageItem — readOnly (public share page)', () => {
  const assistantMsg = {
    id: 'r1',
    role: 'assistant',
    content: 'answer',
    blocks: [{ type: 'text', text: 'answer' }],
  }

  it("hides the copy and view-details buttons", () => {
    const wrapper = createWrapper({ msg: assistantMsg, readOnly: true })
    const actions = wrapper.find('.chat-meta-actions')
    // No action button of any kind: speak / copy / fork / rewind / details are
    // all suppressed in readOnly.
    expect(actions.find('.chat-action-btn').exists()).toBe(false)
  })




  it("shows the same buttons when readOnly is off (normal chat is unaffected)", () => {
    const wrapper = createWrapper({ msg: assistantMsg })
    expect(wrapper.find('.chat-meta-actions .chat-action-btn').exists()).toBe(true)
  })
})

// A share page keeps the actions that need NEITHER auth NOR a live session.
// `allowLocalActions` is deliberately separate from `readOnly` so the other
// read-only hosts (btw drawer, task execution detail) are untouched.
describe('ChatMessageItem — readOnly + allowLocalActions (share page)', () => {
  const assistantMsg = {
    id: 'l1',
    role: 'assistant',
    content: 'answer',
    blocks: [{ type: 'text', text: 'answer' }],
  }

  it('keeps copy and view-details', () => {
    const wrapper = createWrapper({ msg: assistantMsg, readOnly: true, allowLocalActions: true })
    const actions = wrapper.findAll('.chat-meta-actions button')
    const labels = actions.map((b) => b.attributes('title') ?? b.attributes('aria-label') ?? '')
    expect(labels.some((l) => l.includes('Copy') || l.includes('复制'))).toBe(true)
    expect(labels.some((l) => l.includes('Details') || l.includes('详情'))).toBe(true)
  })


  // Quote needs a composer, speak needs the authenticated TTS endpoints, and
  // fork/rewind need a live session — all stay hidden.
  it('hides quote, speak, fork and rewind', () => {
    const wrapper = createWrapper({ msg: assistantMsg, readOnly: true, allowLocalActions: true })
    const titles = wrapper.findAll('.chat-meta-actions button').map((b) => b.attributes('title') ?? '')
    expect(titles.some((t) => t.includes('Quote') || t.includes('引用'))).toBe(false)
    expect(titles.some((t) => t.includes('Read aloud') || t.includes('朗读'))).toBe(false)
    expect(titles.some((t) => t.includes('Fork') || t.includes('分叉') || t.includes('分支'))).toBe(false)
    expect(titles.some((t) => t.includes('Rewind') || t.includes('回溯'))).toBe(false)
  })





})
describe('ChatMessageItem — sessionId reaches ContentBlocks', () => {
  async function source(): Promise<string> {
    const mod = await import('@/components/chat/ChatMessageItem.vue?raw')
    return typeof mod.default === 'string' ? mod.default : ''
  }

  it('passes sessionId down to ContentBlocks', async () => {
    const src = await source()
    const start = src.indexOf('<ContentBlocks')
    expect(start).toBeGreaterThan(-1)
    // Slice to the end of that element's attribute list.
    const region = src.slice(start, src.indexOf('>', src.indexOf(':staticBlockCache', start)))
    // camelCase, matching the neighbouring props in this file.
    expect(region).toMatch(/:sessionId="sessionId"/)
  })

  it('prefers the message own sessionId over the outer chat session (workflow node sessions)', () => {
    const wrapper = createWrapper(
      {
        msg: { id: 'n1', role: 'assistant', content: 'ask', sessionId: 'node-session', blocks: [{ type: 'text', text: 'ask' }] },
      },
      { chatSession: {
        sessionId: () => 'run-session',
        getAgentBackend: vi.fn(() => ''),
        getAgentName: vi.fn(() => ''),
        getAgentAvatar: vi.fn(() => ''),
      } },
    )
    expect(wrapper.find('.content-blocks-stub').attributes('data-session-id')).toBe('node-session')
  })

  it('falls back to the outer chat session when the message carries no sessionId', () => {
    const wrapper = createWrapper(
      { msg: { id: 'n2', role: 'assistant', content: 'hi', blocks: [{ type: 'text', text: 'hi' }] } },
      { chatSession: {
        sessionId: () => 'current-session',
        getAgentBackend: vi.fn(() => ''),
        getAgentName: vi.fn(() => ''),
        getAgentAvatar: vi.fn(() => ''),
      } },
    )
    expect(wrapper.find('.content-blocks-stub').attributes('data-session-id')).toBe('current-session')
  })

  it('passes the message role down to ContentBlocks', async () => {
    // Command badges (slash / #skill) are gated on role inside ContentBlocks.
    // Without this prop the gate is always false and the badges vanish; with it
    // dropped for assistant messages, prose like "/tmp 已 100% 满" renders as a
    // bogus command chip.
    const src = await source()
    const start = src.indexOf('<ContentBlocks')
    expect(start).toBeGreaterThan(-1)
    const region = src.slice(start, src.indexOf('>', src.indexOf(':staticBlockCache', start)))
    expect(region).toMatch(/:role="msg\.role"/)
  })
})

/**
 * `content-visibility: auto` on .chat-message was removed (16382ef31 added it,
 * reverted after a scroll-flicker regression).
 *
 * Why it must not come back: with `contain-intrinsic-size: auto 240px`, an
 * offscreen message's height is a GUESS (240px) until the browser measures it
 * once, and that measurement is remembered per ELEMENT. ChatMessageList
 * remounts the whole list whenever `listKey` changes (a row replaced / the list
 * shrank — and, before the row key became stable across id adoption, EVERY
 * send). Fresh elements lose the remembered heights, scrollHeight collapses to
 * the 240px estimate, the browser clamps
 * scrollTop up to the shrunken maximum, followToBottom pins against that wrong
 * height, and the ResizeObserver backstop re-pins once the real heights land —
 * two instant jumps, i.e. the "flicker to the middle then to the bottom" report.
 *
 * Measured on a real 20-message / 12.7MB session: scrollTop 5018 → 4050 → 5710.
 * Isolated to this rule: with no remount, or with the rule removed, 0px.
 *
 * NOTE: jsdom has no layout engine, so the scroll consequence cannot be
 * asserted behaviourally here — this guards the declaration's absence, and the
 * pixel-level evidence lives in the comment in ChatMessageItem.vue.
 */
describe('ChatMessageItem — .chat-message must not use content-visibility', () => {
  async function source(): Promise<string> {
    const mod = await import('@/components/chat/ChatMessageItem.vue?raw')
    return typeof mod.default === 'string' ? mod.default : ''
  }

  it('does not declare content-visibility or contain-intrinsic-size', async () => {
    const src = await source()
    // Match the declaration, not the prose in the explanatory comment above it
    // (which deliberately names the property to explain why it is banned).
    expect(src).not.toMatch(/^\s*content-visibility\s*:/m)
    expect(src).not.toMatch(/^\s*contain-intrinsic-size\s*:/m)
  })

  it('keeps the explanatory comment so the ban is discoverable', async () => {
    const src = await source()
    expect(src).toContain('DO NOT reintroduce `content-visibility: auto`')
  })
})

describe('ChatMessageItem — quote message button', () => {
  const assistantMsg = {
    id: 42, role: 'assistant', streaming: false,
    blocks: [{ type: 'text', text: 'the assistant reply' }],
  }
  const userMsg = {
    id: 7, role: 'user', streaming: false,
    blocks: [{ type: 'text', text: 'the user question' }],
  }

  it('shows the quote button on an assistant message with text', () => {
    const wrapper = createWrapper({ msg: assistantMsg, index: 0, active: true })
    const btn = wrapper.findAll('button').find(b => b.attributes('aria-label') === 'quoteBar.quoteMessage')
    expect(btn).toBeDefined()
  })

  it('shows the quote button on a user message too', () => {
    // Quoting your own earlier question (to re-ask about it) is as useful.
    const wrapper = createWrapper({ msg: userMsg, index: 0, active: true })
    const btn = wrapper.findAll('button').find(b => b.attributes('aria-label') === 'quoteBar.quoteMessage')
    expect(btn).toBeDefined()
  })

  it('emits quote-message with the message when clicked', async () => {
    const wrapper = createWrapper({ msg: assistantMsg, index: 0, active: true })
    const btn = wrapper.findAll('button').find(b => b.attributes('aria-label') === 'quoteBar.quoteMessage')!

    await btn.trigger('click')

    expect(wrapper.emitted('quote-message')![0][0]).toMatchObject({ id: 42, role: 'assistant' })
  })

  it('passes the pressed button as the second argument so the bar can anchor to it', async () => {
    // The floating quote bar parks at the top of the page when it has no anchor,
    // which for a message at the bottom of a long transcript is nowhere near the
    // button that was pressed. The element travels with the event so the bar can
    // open next to it.
    const wrapper = createWrapper({ msg: assistantMsg, index: 0, active: true })
    const btn = wrapper.findAll('button').find(b => b.attributes('aria-label') === 'quoteBar.quoteMessage')!

    await btn.trigger('click')

    const emitted = wrapper.emitted('quote-message')!
    expect(emitted[0][1]).toBe(btn.element)
  })

  it('hides the quote button while streaming', () => {
    const wrapper = createWrapper({
      msg: { ...assistantMsg, streaming: true },
      index: 0,
      active: true,
    })
    const btn = wrapper.findAll('button').find(b => b.attributes('aria-label') === 'quoteBar.quoteMessage')
    expect(btn).toBeUndefined()
  })

  // DELETED (queue-store refactor): 'hides the quote button on a queued
  // (pending) bubble'. There is no queued bubble in the message list any more —
  // a queued message lives in the queue store and renders in QueuedMessageBar
  // (which has no quote action), so the `!msg.pending` gate this pinned is gone.
  // The remaining gate (`!msg.streaming`) is already covered by the test above.

  it('hides the quote button when there is no text to quote', () => {
    const wrapper = createWrapper({
      msg: { id: 9, role: 'assistant', streaming: false, blocks: [] },
      index: 0,
      active: true,
    })
    const btn = wrapper.findAll('button').find(b => b.attributes('aria-label') === 'quoteBar.quoteMessage')
    expect(btn).toBeUndefined()
  })
})
