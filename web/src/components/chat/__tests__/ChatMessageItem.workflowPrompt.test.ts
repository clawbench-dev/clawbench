import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'

// vue-i18n 的 devtools 插件在 dev 构建里会挂一个永远 pending 的 Promise，
// 泄漏到下一个测试文件（同 ChatMessageItem.test.ts 的说明）。
;(globalThis as { __VUE_I18N_FULL_INSTALL__?: boolean }).__VUE_I18N_FULL_INSTALL__ = false

// 工作流节点提示词那一行的渲染：折成系统样式的一行、点开模态框看全文。
// 模态框本身用轻量替身（真正的 ModalDialog 依赖 teleport / 返回键注册），
// 这里只断言「点开以后正文进了同一个 ContentBlocks 渲染管线」。
vi.mock('@/composables/useDoubleClickCopy', () => ({ useDoubleClickCopy: () => ({ handleDblClick: vi.fn() }) }))
vi.mock('@/composables/useFilePathAnnotation', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFilePathAnnotation')>()
  return {
    ...actual,
    useFilePathAnnotation: () => ({ openFilePath: vi.fn(), readLineTargetFromEl: vi.fn() }),
    openFilePath: vi.fn(),
  }
})
vi.mock('@/composables/useLocalhostAnnotation', () => ({ useLocalhostUrlClickHandler: () => ({ handleLocalhostUrlClick: vi.fn() }) }))
vi.mock('@/composables/useAutoSpeech', () => ({
  extractSpeakableText: (blocks: Array<{ type: string; text?: string }>) =>
    (blocks || []).filter(b => b.type === 'text' && b.text).map(b => b.text).join('\n'),
}))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: vi.fn() }) }))
vi.mock('@/utils/chatStreamUtils', () => ({
  extractFileChanges: () => ({ created: [], modified: [] }),
  getAgentSvg: () => '',
  shouldShowSummary: () => false,
  stripBlockForSummary: (b: unknown) => b,
}))
vi.mock('@/utils/format', () => ({ formatDuration: (ms: number) => `${ms}ms`, formatRelativeTime: () => 'now' }))
vi.mock('@/utils/clipboard', () => ({ copyText: vi.fn() }))
vi.mock('@/stores/app', () => ({ store: { state: { projectRoot: '/p' } } }))
vi.mock('@/composables/useTabDrawer', () => ({ useTabDrawer: () => ({ open: vi.fn(), close: vi.fn(), isOpen: { value: false }, effectiveOpen: { value: false } }) }))
vi.mock('@/composables/useFileChanges', () => ({ useFileChanges: () => ({ open: vi.fn() }) }))

vi.mock('@/components/chat/ContentBlocks.vue', () => ({
  default: {
    name: 'ContentBlocks',
    props: ['blocks', 'role', 'readOnly'],
    template: '<div class="cb-stub" :data-role="role" :data-read-only="String(readOnly)" />',
  },
}))
vi.mock('@/components/common/AgentIcon.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/components/common/CopyButton.vue', () => ({ default: { props: ['text'], template: '<button class="copy-stub" :data-text="text" />' } }))
vi.mock('@/components/chat/FileAttachmentList.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/components/chat/FileChangesDrawer.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/components/chat/FileDiffsDrawer.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open'],
    emits: ['close'],
    template: '<div v-if="open" class="modal-dialog"><slot name="header" /><slot /><slot name="footer" /></div>',
  },
}))

import ChatMessageItem from '@/components/chat/ChatMessageItem.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      chat: {
        message: {
          promptDetailRow: 'This step’s prompt · {count} chars',
          promptDetailTitle: 'This step’s prompt',
          promptDetailHint: 'Click to view the full prompt',
        },
        contentBlocks: { cancelled: 'cancelled', stopped: 'Speech stopped' },
        fileChanges: { title: 'Files' },
        pending: {},
        speech: {},
        busy: {},
      },
      group: { host: 'Host', realAgent: 'Agent', you: 'you', goalSatisfied: 'Done', bcc: { title: 'Private note', to: 'To', toYou: 'Private note to you' } },
      session: { configAgent: 'Agent settings' },
      common: { listSeparator: ', ', close: 'Close', copy: 'Copy', copied: 'Copied' },
    },
  },
})

function mountItem(msg: Record<string, unknown>, props: Record<string, unknown> = {}) {
  return mount(ChatMessageItem, {
    props: { msg, index: 0, ...props },
    global: {
      plugins: [i18n],
      provide: {
        autoSpeech: { isActive: () => false, isGeneratingText: () => false, isPlayingAudio: () => false, playAudio: vi.fn(), stopAudio: vi.fn(), speakText: vi.fn(), getSummary: () => null, getPhaseLabel: () => '' },
        chatRender: {
          renderTextBlock: (text: string) => renderMarkdownHtml(text || '', { skipEnhancements: true }),
          toolCallSummary: vi.fn(), formatToolInput: vi.fn(), truncate: vi.fn(), hasImagesInContent: () => false,
        },
        chatSession: { getAgentBackend: () => '', getAgentName: () => '', getAgentAvatar: () => '' },
      },
    },
  })
}

const promptMsg = {
  role: 'user',
  id: 7,
  source: 'workflow_prompt',
  content: '## 任务\n\n请把这份周报写完。',
  blocks: [{ type: 'text', text: '## 任务\n\n请把这份周报写完。' }],
}

describe('ChatMessageItem workflow prompt row', () => {
  it('folds a workflow prompt into one system-style line with its char count', () => {
    const w = mountItem(promptMsg)
    const row = w.find('.chat-system-row')
    expect(row.exists()).toBe(true)
    expect(row.classes()).toContain('chat-system-row--prompt')
    expect(row.text()).toContain('16')  // 「## 任务\n\n请把这份周报写完。」的字符数
    expect(row.text()).toContain('This step’s prompt')
    // 不再是一整块用户气泡：没有 .msg-card、没有 meta bar。
    expect(w.find('.msg-card').exists()).toBe(false)
    expect(w.find('.chat-meta-bar').exists()).toBe(false)
    // 折叠行只放摘要文字，正文（Markdown）不进 DOM。
    expect(w.find('.cb-stub').exists()).toBe(false)
  })

  it('opens the full prompt in a modal rendered as flat markdown (no bubble shell)', async () => {
    const w = mountItem(promptMsg)
    expect(w.find('.modal-dialog').exists()).toBe(false)
    await w.find('[data-action="workflow-prompt-open"]').trigger('click')
    const modal = w.find('.modal-dialog')
    expect(modal.exists()).toBe(true)
    // 正文交给 ContentBlocks（和聊天气泡同一个渲染组件），只读渲染。
    const cb = modal.find('.cb-stub')
    expect(cb.exists()).toBe(true)
    expect(cb.attributes('data-read-only')).toBe('true')
    // 平铺渲染：没有气泡壳（.msg-card / .chat-message.user），直接 .markdown-body 排版。
    expect(modal.find('.msg-card').exists()).toBe(false)
    expect(modal.find('.chat-message').exists()).toBe(false)
    expect(modal.find('.markdown-body .cb-stub').exists()).toBe(true)
    // 页脚复制拿到的是完整原文。
    expect(modal.find('.copy-stub').attributes('data-text')).toBe('## 任务\n\n请把这份周报写完。')
  })

  it('leaves a normal user message as a bubble (only workflow_prompt is folded)', () => {
    const w = mountItem({ role: 'user', id: 8, content: '我自己打的字' })
    expect(w.find('.chat-system-row').exists()).toBe(false)
    expect(w.find('.msg-card').exists()).toBe(true)
  })

  it('leaves a scheduled user message as a bubble with its source mark', () => {
    const w = mountItem({ role: 'user', id: 9, source: 'scheduled', content: '定时任务发来的' })
    expect(w.find('.chat-system-row').exists()).toBe(false)
    expect(w.find('.chat-source-mark').exists()).toBe(true)
  })

  it('renders a plain system message unchanged and without a click affordance', () => {
    const w = mountItem({ role: 'system', id: 10, content: 'Alice joined' })
    const row = w.find('.chat-system-row')
    expect(row.exists()).toBe(true)
    expect(row.classes()).not.toContain('chat-system-row--prompt')
    expect(w.find('[data-action="workflow-prompt-open"]').exists()).toBe(false)
  })
})
